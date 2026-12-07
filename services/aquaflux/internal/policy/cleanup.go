package policy

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"
	"time"

	core "k8s.io/api/core/v1"
	rbac "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/identity"
)

type Cleanup struct {
	API          client.Client
	PollInterval time.Duration
}

func (c *Cleanup) Run(ctx context.Context) {
	for ctx.Err() == nil {
		if err := c.scan(ctx); err != nil && ctx.Err() == nil {
			log.Printf("policy cleanup scan: %v", err)
		}

		timer := time.NewTimer(c.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (c *Cleanup) scan(ctx context.Context) error {
	roles := c.pages(ctx, &rbac.ClusterRoleList{}, func(o runtime.Object) error {
		role := o.(*rbac.ClusterRole)

		orphan, err := orphanRole(ctx, c.API, role)
		if err != nil || !orphan || role.DeletionTimestamp != nil {
			return err
		}

		return deleteCleanupObject(ctx, c.API, role)
	}, client.HasLabels{OwnerLabel})

	namespaces := c.pages(ctx, &core.NamespaceList{}, func(o runtime.Object) error {
		return c.drain(ctx, o.(*core.Namespace))
	}, client.HasLabels{identity.TenantRegistration})

	return errors.Join(roles, namespaces)
}

func (c *Cleanup) pages(
	ctx context.Context,
	list client.ObjectList,
	visit func(runtime.Object) error,
	opts ...client.ListOption,
) error {
	var (
		first  error
		cursor string
	)
	for {
		if err := c.API.List(
			ctx,
			list,
			append(opts, client.Limit(32), client.Continue(cursor))...); err != nil {
			return errors.Join(first, err)
		}

		if err := meta.EachListItem(list, func(item runtime.Object) error {
			if err := visit(item); first == nil {
				first = err
			}

			return ctx.Err()
		}); err != nil {
			return errors.Join(first, err)
		}

		if cursor = list.GetContinue(); cursor == "" {
			return first
		}
	}
}

func (c *Cleanup) drain(ctx context.Context, ns *core.Namespace) error {
	draining, err := tenantDraining(ctx, c.API, ns)
	if err != nil || !draining {
		return err
	}

	var seen bool

	err = c.pages(ctx, &water.AccessProfileList{}, func(o runtime.Object) error {
		seen = true

		p := o.(*water.AccessProfile)
		if p.Namespace != ns.Name || !storedProfile(p) {
			return errors.New("invalid cleanup profile identity")
		}

		if p.DeletionTimestamp == nil {
			return deleteCleanupObject(ctx, c.API, p)
		}

		if !slices.Contains(p.Finalizers, Finalizer) {
			if len(p.Finalizers) != 0 {
				return errors.New("unrelated profile finalizers block tenant retirement")
			}

			return nil
		}

		role, binding := generatedMeta(p)

		controller := Controller{API: c.API}
		if err := controller.cleanup(ctx, role, binding); err != nil {
			if err == errRetry {
				return nil
			}

			return err
		}

		p.Finalizers = WithoutFinalizer(p.Finalizers)
		return client.IgnoreNotFound(c.API.Update(ctx, p))
	}, client.InNamespace(ns.Name))
	if err != nil || seen || ns.DeletionTimestamp != nil {
		return err
	}

	return deleteCleanupObject(ctx, c.API, ns)
}

func deleteCleanupObject(ctx context.Context, api client.Client, o client.Object) error {
	uid, version := o.GetUID(), o.GetResourceVersion()
	return client.IgnoreNotFound(
		api.Delete(
			ctx,
			o,
			client.Preconditions{UID: &uid, ResourceVersion: &version},
			client.PropagationPolicy("Background"),
		),
	)
}

func storedProfile(p *water.AccessProfile) bool {
	return TenantNamespace(p.Namespace) && len(validation.IsDNS1123Subdomain(p.Name)) == 0 &&
		identity.DeriveIdentity(p.UID).Username != "" && p.ResourceVersion != ""
}

func tenantDraining(ctx context.Context, reader client.Reader, ns *core.Namespace) (bool, error) {
	registration := types.UID(ns.Labels[identity.TenantRegistration])
	id := identity.DeriveIdentity(registration)

	uid := types.UID(ns.Annotations[identity.TenantOperator])
	if id.Namespace == "" ||
		ns.Name != id.Namespace ||
		identity.DeriveIdentity(uid).Username == "" ||
		ns.UID == "" ||
		ns.ResourceVersion == "" ||
		len(ns.OwnerReferences) != 0 {
		return false, nil
	}

	var op water.Operator
	if err := reader.Get(ctx, client.ObjectKey{Name: id.Username}, &op); err != nil {
		if objectNotFound(
			err,
			water.GroupVersion.WithResource("operators").GroupResource(),
			id.Username,
		) {
			return true, nil
		}

		return false, err
	}

	if op.Name != id.Username || op.Namespace != "" ||
		identity.DeriveIdentity(op.UID).Username == "" {
		return false, nil
	}

	return op.UID != uid ||
		(ns.DeletionTimestamp != nil && op.Spec.RegistrationUID == registration &&
			op.Spec.Username == id.Username && op.Spec.Namespace == ns.Name), nil
}

func DrainingNamespace(ctx context.Context, reader client.Reader, name string) (bool, error) {
	if !TenantNamespace(name) {
		return false, nil
	}

	var ns core.Namespace
	if err := reader.Get(ctx, client.ObjectKey{Name: name}, &ns); err != nil || ns.Name != name {
		return false, err
	}

	return tenantDraining(ctx, reader, &ns)
}

func generatedSource(o client.Object) (water.AccessProfile, bool) {
	p := water.AccessProfile{}

	p.Name, p.Namespace, p.UID = o.GetAnnotations()[profileName], o.GetAnnotations()[profileNamespace], types.UID(
		o.GetLabels()[OwnerLabel],
	)
	if !TenantNamespace(p.Namespace) || len(validation.IsDNS1123Subdomain(p.Name)) != 0 ||
		identity.DeriveIdentity(p.UID).Username == "" {
		return p, false
	}

	role, binding := generatedMeta(&p)

	switch o.(type) {
	case *rbac.ClusterRole:
		return p, owns(o, role)
	case *rbac.RoleBinding:
		return p, owns(o, binding)
	}

	return p, false
}

func readSource(
	ctx context.Context,
	reader client.Reader,
	p water.AccessProfile,
) (live water.AccessProfile, missing bool, err error) {
	key := client.ObjectKeyFromObject(&p)

	err = reader.Get(ctx, key, &live)
	if err != nil {
		if objectNotFound(
			err,
			water.GroupVersion.WithResource("accessprofiles").GroupResource(),
			key.Name,
		) {
			return live, true, nil
		}

		return live, false, err
	}

	if client.ObjectKeyFromObject(&live) != key || !storedProfile(&live) {
		return live, false, errors.New("invalid live profile identity")
	}

	return live, live.UID != p.UID, nil
}

func objectNotFound(err error, resource schema.GroupResource, name string) bool {
	var status apierrors.APIStatus
	if name == "" || apierrors.IsUnexpectedServerError(err) || !errors.As(err, &status) {
		return false
	}

	s := status.Status()
	return s.Code == http.StatusNotFound && s.Reason == metav1.StatusReasonNotFound &&
		s.Details != nil &&
		s.Details.Group == resource.Group &&
		s.Details.Kind == resource.Resource &&
		s.Details.Name == name
}

func orphanRole(ctx context.Context, reader client.Reader, role *rbac.ClusterRole) (bool, error) {
	p, owned := generatedSource(role)
	if !owned ||
		role.AggregationRule != nil ||
		role.GenerateName != "" ||
		len(role.Finalizers) != 0 ||
		len(role.Labels) != 1 ||
		len(role.Annotations) != 2 {
		return false, nil
	}

	_, missing, err := readSource(ctx, reader, p)
	return missing, err
}

func AllowCleanupDelete(ctx context.Context, reader client.Reader, o client.Object) (bool, error) {
	switch o := o.(type) {
	case *core.Namespace:
		if o.DeletionTimestamp != nil {
			return false, nil
		}

		if ok, err := tenantDraining(ctx, reader, o); err != nil || !ok {
			return false, err
		}

		var remaining water.AccessProfileList

		err := reader.List(ctx, &remaining, client.InNamespace(o.Name), client.Limit(1))
		return len(remaining.Items) == 0 && remaining.Continue == "", err
	case *water.AccessProfile:
		if !storedProfile(o) {
			return false, nil
		}

		return DrainingNamespace(ctx, reader, o.Namespace)
	case *rbac.ClusterRole:
		if orphan, err := orphanRole(ctx, reader, o); err != nil || orphan {
			return orphan, err
		}
	case *rbac.RoleBinding:
	default:
		return false, nil
	}

	p, owned := generatedSource(o)
	if !owned {
		return false, nil
	}

	live, missing, err := readSource(ctx, reader, p)
	if err != nil || missing || live.DeletionTimestamp == nil ||
		!slices.Contains(live.Finalizers, Finalizer) {
		return false, err
	}

	return DrainingNamespace(ctx, reader, live.Namespace)
}
