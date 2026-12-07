package policy

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"

	rbac "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/identity"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/reconcile"
)

var (
	errRetry     = errors.New("policy reconciliation will retry")
	errOwnership = errors.New("generated policy name is already owned")
)

type Controller struct {
	API          client.Client
	Namespace    string
	PollInterval time.Duration
}

func (c *Controller) Run(ctx context.Context) {
	delay := c.PollInterval
	for ctx.Err() == nil {
		if err := c.scan(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}

			log.Printf("policy scan in %s: %v", c.Namespace, err)

			delay = min(2*delay, 5*time.Second)
		} else {
			delay = c.PollInterval
		}

		timer := reconcile.Wake(ctx, c.API, &water.AccessProfileList{}, c.Namespace, delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (c *Controller) scan(ctx context.Context) error {
	if !TenantNamespace(c.Namespace) {
		return errors.New(InvalidDestination)
	}

	var (
		cursor   string
		failures []error
	)

	for {
		var page water.AccessProfileList
		if err := c.API.List(
			ctx,
			&page,
			client.InNamespace(c.Namespace),
			client.Limit(32),
			client.Continue(cursor),
		); err != nil {
			return errors.Join(append(failures, err)...)
		}

		for _, item := range page.Items {
			if item.Namespace != c.Namespace {
				return errors.Join(
					append(failures, errors.New("profile list did not match policy namespace"))...)
			}

			key := client.ObjectKeyFromObject(&item)
			if err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
				return c.reconcile(ctx, key)
			}); err != nil && err != errRetry {
				failures = append(failures, fmt.Errorf("profile %s: %w", key, err))
			}
		}

		if cursor = page.Continue; cursor == "" {
			break
		}
	}

	return errors.Join(failures...)
}

func (c *Controller) reconcile(ctx context.Context, key client.ObjectKey) error {
	var profile water.AccessProfile
	if err := c.API.Get(ctx, key, &profile); err != nil {
		return client.IgnoreNotFound(err)
	}

	if key.Namespace != c.Namespace || client.ObjectKeyFromObject(&profile) != key ||
		identity.DeriveIdentity(profile.UID).Namespace == "" {
		return errors.New("profile identity did not match policy request")
	}

	roleMeta, bindingMeta := generatedMeta(&profile)

	finalized := slices.Contains(profile.Finalizers, Finalizer)
	if profile.DeletionTimestamp != nil {
		if !finalized {
			return nil
		}

		if err := c.cleanup(ctx, roleMeta, bindingMeta); err != nil {
			return c.failed(ctx, &profile, err)
		}

		profile.Finalizers = WithoutFinalizer(profile.Finalizers)
		return c.API.Update(ctx, &profile)
	}

	rules, subjects, err := Compile(c.Namespace, profile.Spec)
	if err != nil {
		if finalized {
			if err := c.cleanup(ctx, roleMeta, bindingMeta); err != nil {
				return c.failed(ctx, &profile, err)
			}
		}

		return c.status(
			ctx,
			&profile,
			"",
			metav1.ConditionFalse,
			"InvalidProfile",
			"Profile is outside the tenant policy envelope",
		)
	}

	if !finalized {
		profile.Finalizers = append(profile.Finalizers, Finalizer)
		return c.API.Update(ctx, &profile)
	}

	ok, err := Enrolled(ctx, c.API, profile.Namespace, subjects)
	if err != nil {
		var binding rbac.RoleBinding

		cleanupErr := c.API.Get(
			ctx,
			client.ObjectKey{Namespace: bindingMeta.Namespace, Name: bindingMeta.Name},
			&binding,
		)
		if cleanupErr == nil && owns(&binding, bindingMeta) {
			cleanupErr = c.deleteForRetry(ctx, &binding)
			if cleanupErr == errRetry {
				cleanupErr = nil
			}
		}

		if childNotFound(cleanupErr, &binding, bindingMeta.Name) {
			cleanupErr = nil
		}

		if cleanupErr != nil {
			cleanupErr = fmt.Errorf("revoke profile binding: %w", cleanupErr)
		}

		return c.failed(
			ctx,
			&profile,
			errors.Join(fmt.Errorf("check profile enrollment: %w", err), cleanupErr),
		)
	}

	if !ok {
		if err := c.cleanup(ctx, roleMeta, bindingMeta); err != nil && err != errRetry {
			return c.failed(ctx, &profile, err)
		}

		return c.status(ctx, &profile, "", metav1.ConditionFalse, "NotEnrolled", NotEnrolled)
	}

	for key, value := range profile.Labels {
		roleMeta.Labels[key] = value
	}
	for key, value := range profile.Labels {
		roleMeta.Labels[key] = value
	}
	role := &rbac.ClusterRole{ObjectMeta: roleMeta, Rules: rules}

	binding := &rbac.RoleBinding{
		ObjectMeta: bindingMeta,
		Subjects:   subjects,
		RoleRef:    generatedRoleRef(role.Name),
	}
	if err := c.apply(ctx, &profile, role, binding); err != nil {
		return c.failed(ctx, &profile, err)
	}

	return c.status(
		ctx,
		&profile,
		role.Name,
		metav1.ConditionTrue,
		"Compiled",
		"Tenant ClusterRole and RoleBinding reconciled",
	)
}

func (c *Controller) failed(ctx context.Context, profile *water.AccessProfile, err error) error {
	if err == errRetry {
		return err
	}

	reason, message := "ReconcileFailed", "Generated policy could not be reconciled"
	if errors.Is(err, errOwnership) {
		reason, message = "OwnershipConflict", "Generated policy name is already in use"
	}

	if statusErr := c.status(
		ctx,
		profile,
		"",
		metav1.ConditionFalse,
		reason,
		message,
	); statusErr != nil {
		return errors.Join(err, fmt.Errorf("record readiness: %w", statusErr))
	}

	return err
}

func (c *Controller) apply(
	ctx context.Context,
	profile *water.AccessProfile,
	role *rbac.ClusterRole,
	binding *rbac.RoleBinding,
) error {
	var currentRole rbac.ClusterRole

	roleErr := c.API.Get(ctx, client.ObjectKeyFromObject(role), &currentRole)
	if roleErr != nil && !childNotFound(roleErr, role, role.Name) {
		return fmt.Errorf("read generated ClusterRole: %w", roleErr)
	}

	var currentBinding rbac.RoleBinding

	bindingErr := c.API.Get(ctx, client.ObjectKeyFromObject(binding), &currentBinding)
	if bindingErr != nil && !childNotFound(bindingErr, binding, binding.Name) {
		return fmt.Errorf("read generated RoleBinding: %w", bindingErr)
	}

	if err := c.stillCurrent(ctx, profile); err != nil {
		return err
	}

	roleCollision := roleErr == nil && !owns(&currentRole, role.ObjectMeta)

	bindingCollision := bindingErr == nil && !owns(&currentBinding, binding.ObjectMeta)
	if bindingErr == nil && !bindingCollision &&
		(roleCollision || currentBinding.RoleRef != binding.RoleRef ||
			!equality.Semantic.DeepEqual(currentBinding.Subjects, binding.Subjects)) {
		return c.deleteForRetry(ctx, &currentBinding)
	}

	if bindingCollision && roleErr == nil && !roleCollision {
		return c.deleteForRetry(ctx, &currentRole)
	}

	if roleCollision || bindingCollision {
		return errOwnership
	}

	if currentRole.DeletionTimestamp != nil || currentBinding.DeletionTimestamp != nil {
		return errRetry
	}

	switch {
	case apierrors.IsNotFound(roleErr):
		return c.createForRetry(ctx, profile, role)
	case currentRole.AggregationRule != nil || !equality.Semantic.DeepEqual(currentRole.Rules, role.Rules) ||
		!equality.Semantic.DeepEqual(
			currentRole.Labels,
			role.Labels,
		) || !equality.Semantic.DeepEqual(currentRole.Annotations, role.Annotations):
		currentRole.Rules, currentRole.Labels, currentRole.Annotations = role.Rules, role.Labels, role.Annotations

		currentRole.AggregationRule = nil
		if err := c.API.Update(ctx, &currentRole); err != nil {
			return fmt.Errorf("repair generated ClusterRole: %w", err)
		}

		return errRetry
	case apierrors.IsNotFound(bindingErr):
		return c.createForRetry(ctx, profile, binding)
	case !equality.Semantic.DeepEqual(currentBinding.Labels, binding.Labels) ||
		!equality.Semantic.DeepEqual(currentBinding.Annotations, binding.Annotations) ||
		!equality.Semantic.DeepEqual(currentBinding.OwnerReferences, binding.OwnerReferences):
		currentBinding.Labels, currentBinding.Annotations, currentBinding.OwnerReferences = binding.Labels, binding.Annotations, binding.OwnerReferences
		return thenRetry(c.API.Update(ctx, &currentBinding))
	}

	return nil
}

func (c *Controller) createForRetry(
	ctx context.Context,
	profile *water.AccessProfile,
	object client.Object,
) error {
	if err := c.API.Create(ctx, object); err != nil {
		return err
	}

	var live water.AccessProfile

	err := c.API.Get(ctx, client.ObjectKeyFromObject(profile), &live)
	if objectNotFound(
		err,
		water.GroupVersion.WithResource("accessprofiles").GroupResource(),
		profile.Name,
	) ||
		err == nil && (live.UID != profile.UID || live.DeletionTimestamp != nil) {
		return c.deleteForRetry(ctx, object)
	}

	return thenRetry(err)
}

func thenRetry(err error) error {
	if err != nil {
		return err
	}

	return errRetry
}

func (c *Controller) stillCurrent(ctx context.Context, profile *water.AccessProfile) error {
	var live water.AccessProfile
	if err := c.API.Get(ctx, client.ObjectKeyFromObject(profile), &live); err != nil {
		return err
	}

	if live.UID != profile.UID || live.ResourceVersion != profile.ResourceVersion ||
		live.DeletionTimestamp != nil {
		return errRetry
	}

	return nil
}

func (c *Controller) cleanup(ctx context.Context, roleMeta, bindingMeta metav1.ObjectMeta) error {
	for _, child := range managedChildren(roleMeta, bindingMeta) {
		o, want := child.object, child.want

		err := c.API.Get(ctx, client.ObjectKey{Namespace: want.Namespace, Name: want.Name}, o)
		if childNotFound(err, o, want.Name) {
			continue
		}

		if err != nil {
			return err
		}

		if owns(o, want) {
			return c.deleteForRetry(ctx, o)
		}
	}

	return nil
}

func owns(o client.Object, want metav1.ObjectMeta) bool {
	return o.GetNamespace() == want.Namespace && o.GetName() == want.Name && o.GetUID() != "" &&
		o.GetResourceVersion() != "" &&
		provenanceMatches(o, want) &&
		(len(o.GetOwnerReferences()) == 0 || equality.Semantic.DeepEqual(o.GetOwnerReferences(), want.OwnerReferences))
}

func (c *Controller) deleteForRetry(ctx context.Context, o client.Object) error {
	if o.GetDeletionTimestamp() == nil {
		uid, version := o.GetUID(), o.GetResourceVersion()
		if err := c.API.Delete(
			ctx,
			o,
			client.Preconditions{UID: &uid, ResourceVersion: &version},
		); err != nil &&
			!childNotFound(err, o, o.GetName()) {
			return err
		}
	}

	return errRetry
}

func WithoutFinalizer(finalizers []string) []string {
	return slices.DeleteFunc(
		slices.Clone(finalizers),
		func(value string) bool { return value == Finalizer },
	)
}

func (c *Controller) status(
	ctx context.Context,
	profile *water.AccessProfile,
	role string,
	state metav1.ConditionStatus,
	reason, message string,
) error {
	desired := profile.Status.DeepCopy()
	desired.GeneratedRoleRef, desired.ObservedGeneration = role, profile.Generation
	meta.SetStatusCondition(&desired.Conditions, metav1.Condition{
		Type:               "Ready",
		Status:             state,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: profile.Generation,
	})

	if equality.Semantic.DeepEqual(profile.Status, *desired) {
		return nil
	}

	profile.Status = *desired
	return c.API.Status().Update(ctx, profile)
}
