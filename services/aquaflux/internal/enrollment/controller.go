package enrollment

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"reflect"
	"time"

	authv1 "k8s.io/api/authorization/v1"
	core "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/identity"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/kube"
)

const (
	api                = "/apis/water.aquaflux.ctf/v1"
	registrations      = api + "/namespaces/" + Namespace + "/registrations"
	rbac               = "/apis/rbac.authorization.k8s.io/v1"
	PublicNamespace    = "aquaflux-public"
	managementRole     = "aquaflux-tenant-management"
	acknowledgmentRole = "aquaflux-tenant-acknowledge"
	publicRole         = "aquaflux-observer-public"
)

var (
	errOwnership    = errors.New("enrollment object ownership conflict")
	errNotEffective = errors.New("tenant grants not yet effective")
)

type Controller struct {
	API                         *kube.Client
	Signer                      *identity.Authority
	Endpoint                    string
	PollInterval, IssueInterval time.Duration
	nextIssue                   time.Time
}

func (c *Controller) Check(ctx context.Context) error {
	var list water.RegistrationList
	return c.API.Do(ctx, http.MethodGet, registrations+"?limit=1", nil, &list)
}

func (c *Controller) Run(ctx context.Context) {
	delay := c.PollInterval
	for ctx.Err() == nil {
		err := c.scan(ctx)
		if ctx.Err() != nil {
			return
		}

		if err == nil {
			delay = c.PollInterval
		} else {
			if !errors.Is(err, errNotEffective) {
				log.Printf("enrollment scan: %v", err)
			}

			delay = min(5*time.Second, delay*2)
		}

		if sleep(ctx, delay) != nil {
			return
		}
	}
}

func (c *Controller) scan(ctx context.Context) error {
	var firstError error

	continuation := ""

	for {
		var page water.RegistrationList

		path := registrations + "?limit=16"
		if continuation != "" {
			path += "&continue=" + url.QueryEscape(continuation)
		}

		if err := c.API.Do(ctx, http.MethodGet, path, nil, &page); err != nil {
			return err
		}

		for _, reg := range page.Items {
			if finished(&reg) || len(validation.IsDNS1123Subdomain(reg.Name)) != 0 {
				continue
			}

			if err := c.reconcile(
				ctx,
				reg.Name,
			); err != nil &&
				(firstError == nil || errors.Is(firstError, errNotEffective)) {
				firstError = err
			}
		}

		continuation = page.Continue
		if continuation == "" {
			return firstError
		}
	}
}

func finished(reg *water.Registration) bool {
	if reg.DeletionTimestamp != nil {
		return true
	}

	condition := meta.FindStatusCondition(reg.Status.Conditions, "Ready")
	return condition != nil &&
		(condition.Status == metav1.ConditionTrue || condition.Reason == "InvalidRequest" || condition.Reason == "OwnershipConflict" || condition.Reason == "ProvisioningDenied")
}

func (c *Controller) reconcile(ctx context.Context, name string) error {
	if dt := time.Until(c.nextIssue); dt > 0 {
		if err := sleep(ctx, dt); err != nil {
			return err
		}
	}

	path := registrations + "/" + name

	var reg water.Registration
	if err := c.API.Do(ctx, http.MethodGet, path, nil, &reg); err != nil {
		if kube.IsStatus(err, http.StatusNotFound) {
			return nil
		}

		return err
	}

	if finished(&reg) {
		return nil
	}

	id := identity.DeriveIdentity(reg.UID)
	if id.Username == "" {
		return c.fail(ctx, &reg, "InvalidRequest", "Registration UID is invalid")
	}

	if _, err := identity.ParseCSR(reg.Spec.CSR); err != nil {
		return c.fail(ctx, &reg, "InvalidRequest", "Registration CSR is invalid")
	}

	if err := c.provision(ctx, reg.UID, &id); err != nil {
		if errors.Is(err, errOwnership) {
			return c.fail(
				ctx,
				&reg,
				"OwnershipConflict",
				"Enrollment resources conflict with existing state",
			)
		}

		if kube.IsStatus(err, http.StatusUnauthorized) ||
			kube.IsStatus(err, http.StatusForbidden) ||
			kube.IsStatus(err, http.StatusUnprocessableEntity) {
			return c.fail(ctx, &reg, "ProvisioningDenied", "API denied enrollment provisioning")
		}

		return err
	}

	var current water.Registration
	if err := c.API.Do(ctx, http.MethodGet, path, nil, &current); err != nil {
		return err
	}

	if current.UID != reg.UID || finished(&current) {
		return nil
	}

	if current.Spec.CSR != reg.Spec.CSR {
		return errors.New("Registration CSR changed during reconciliation")
	}

	c.nextIssue = time.Now().Add(c.IssueInterval)

	issued, err := c.Signer.IssueClient(ctx, current.Spec.CSR, current.UID)
	if err != nil {
		return err
	}

	current.Status = water.RegistrationStatus{
		OperatorRef: issued.Username,
		Namespace:   issued.Namespace,
		Certificate: issued.Certificate,
		Endpoint:    c.Endpoint,
	}
	return c.writeStatus(
		ctx,
		&current,
		metav1.ConditionTrue,
		"Enrolled",
		"Client certificate and grants are available",
	)
}

func (c *Controller) fail(
	ctx context.Context,
	reg *water.Registration,
	reason, message string,
) error {
	reg.Status = water.RegistrationStatus{}
	return c.writeStatus(ctx, reg, metav1.ConditionFalse, reason, message)
}

func (c *Controller) writeStatus(
	ctx context.Context,
	reg *water.Registration,
	status metav1.ConditionStatus,
	reason, message string,
) error {
	meta.SetStatusCondition(&reg.Status.Conditions, metav1.Condition{
		Type:               "Ready",
		Status:             status,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: reg.Generation,
	})
	return c.API.Do(ctx, http.MethodPut, registrations+"/"+reg.Name+"/status", reg, nil)
}

func ensure[T any](
	ctx context.Context,
	client *kube.Client,
	path, name string,
	want *T,
	matches func(*T) bool,
) (*T, error) {
	var live T

	err := client.Do(ctx, http.MethodGet, path+"/"+name, nil, &live)
	if kube.IsStatus(err, http.StatusNotFound) {
		err = client.Do(ctx, http.MethodPost, path, want, &live)
		if kube.IsStatus(err, http.StatusConflict) {
			live = *new(T)
			err = client.Do(ctx, http.MethodGet, path+"/"+name, nil, &live)
		}
	}

	if err != nil {
		return nil, fmt.Errorf("ensure %s: %w", name, err)
	}

	if !matches(&live) {
		return nil, errOwnership
	}

	return &live, nil
}

func (c *Controller) provision(ctx context.Context, uid types.UID, id *identity.Identity) error {
	operator := &water.Operator{
		TypeMeta: metav1.TypeMeta{APIVersion: water.GroupVersion.String(), Kind: "Operator"},
		ObjectMeta: metav1.ObjectMeta{
			Name: id.Username,
		},
		Spec: water.OperatorSpec{
			Username:        id.Username,
			Namespace:       id.Namespace,
			RegistrationUID: uid,
		},
	}

	live, err := ensure(
		ctx,
		c.API,
		api+"/operators",
		id.Username,
		operator,
		func(o *water.Operator) bool {
			return o.Name == id.Username && o.UID != "" && o.Spec == operator.Spec &&
				o.DeletionTimestamp == nil &&
				len(o.OwnerReferences) == 0
		},
	)
	if err != nil {
		return err
	}

	owners := []metav1.OwnerReference{
		{APIVersion: water.GroupVersion.String(), Kind: "Operator", Name: live.Name, UID: live.UID},
	}
	ns := &core.Namespace{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Namespace"},
		ObjectMeta: metav1.ObjectMeta{
			Name: id.Namespace, Labels: map[string]string{identity.TenantRegistration: string(uid)},
			Annotations: map[string]string{identity.TenantOperator: string(live.UID)},
		},
	}

	liveNS, err := ensure(
		ctx,
		c.API,
		"/api/v1/namespaces",
		id.Namespace,
		ns,
		func(o *core.Namespace) bool {
			return o.Name == id.Namespace && o.UID != "" && o.DeletionTimestamp == nil &&
				o.Status.Phase == core.NamespaceActive &&
				len(o.OwnerReferences) == 0 &&
				o.Labels[identity.TenantRegistration] == string(uid) &&
				o.Annotations[identity.TenantOperator] == string(live.UID)
		},
	)
	if err != nil {
		return err
	}

	policyOwners := []metav1.OwnerReference{
		{APIVersion: "v1", Kind: "Namespace", Name: liveNS.Name, UID: liveNS.UID},
	}
	ownersFor := func(name string) []metav1.OwnerReference {
		if name == identity.PolicyAccount {
			return policyOwners
		}

		return owners
	}

	noMount := false
	for _, name := range []string{identity.LabAccount, identity.PolicyAccount} {
		account := &core.ServiceAccount{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ServiceAccount"},
			ObjectMeta: metav1.ObjectMeta{
				Name:            name,
				Namespace:       id.Namespace,
				OwnerReferences: ownersFor(name),
			},
			AutomountServiceAccountToken: &noMount,
		}
		if _, err := ensure(
			ctx,
			c.API,
			"/api/v1/namespaces/"+id.Namespace+"/serviceaccounts",
			name,
			account,
			func(o *core.ServiceAccount) bool {
				return o.Name == account.Name && o.Namespace == account.Namespace &&
					o.DeletionTimestamp == nil &&
					o.AutomountServiceAccountToken != nil &&
					!*o.AutomountServiceAccountToken &&
					reflect.DeepEqual(o.OwnerReferences, account.OwnerReferences)
			},
		); err != nil {
			return err
		}
	}

	user := rbacv1.Subject{APIGroup: rbacv1.GroupName, Kind: "User", Name: id.Username}
	localAccount := func(name string) rbacv1.Subject {
		return rbacv1.Subject{Kind: "ServiceAccount", Namespace: id.Namespace, Name: name}
	}

	ref := func(name string) rbacv1.RoleRef {
		return rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: name}
	}
	for _, target := range []struct {
		namespace, name, role string
		subject               rbacv1.Subject
	}{
		{id.Namespace, managementRole, managementRole, user}, {id.Namespace, acknowledgmentRole, acknowledgmentRole, user},
		{PublicNamespace, id.Username, publicRole, user},
		{PublicNamespace, id.Username + "-lab", identity.LabAccount, localAccount(identity.LabAccount)},
		{id.Namespace, identity.LabAccount, identity.LabAccount, localAccount(identity.LabAccount)},
		{id.Namespace, identity.PolicyAccount, identity.PolicyAccount, localAccount(identity.PolicyAccount)},
	} {
		subjects := []rbacv1.Subject{target.subject}

		binding := &rbacv1.RoleBinding{
			TypeMeta: metav1.TypeMeta{
				APIVersion: rbacv1.SchemeGroupVersion.String(),
				Kind:       "RoleBinding",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name:            target.name,
				Namespace:       target.namespace,
				OwnerReferences: ownersFor(target.name),
			},
			Subjects: subjects,
			RoleRef:  ref(target.role),
		}
		if _, err := ensure(
			ctx,
			c.API,
			rbac+"/namespaces/"+target.namespace+"/rolebindings",
			target.name,
			binding,
			func(o *rbacv1.RoleBinding) bool {
				return o.Name == binding.Name && o.Namespace == binding.Namespace &&
					o.DeletionTimestamp == nil &&
					o.RoleRef == binding.RoleRef &&
					reflect.DeepEqual(o.Subjects, subjects) &&
					reflect.DeepEqual(o.OwnerReferences, binding.OwnerReferences)
			},
		); err != nil {
			return err
		}
	}

	observer := &rbacv1.ClusterRoleBinding{
		TypeMeta:   metav1.TypeMeta{APIVersion: rbacv1.SchemeGroupVersion.String(), Kind: "ClusterRoleBinding"},
		ObjectMeta: metav1.ObjectMeta{Name: id.Username, OwnerReferences: owners},
		Subjects:   []rbacv1.Subject{user}, RoleRef: ref(publicRole),
	}
	if _, err := ensure(ctx, c.API, rbac+"/clusterrolebindings", observer.Name, observer, func(o *rbacv1.ClusterRoleBinding) bool {
		return o.Name == observer.Name && o.DeletionTimestamp == nil && o.RoleRef == observer.RoleRef &&
			reflect.DeepEqual(o.Subjects, observer.Subjects) && reflect.DeepEqual(o.OwnerReferences, observer.OwnerReferences)
	}); err != nil {
		return err
	}

	global := &rbacv1.ClusterRoleBinding{
		TypeMeta:   metav1.TypeMeta{APIVersion: rbacv1.SchemeGroupVersion.String(), Kind: "ClusterRoleBinding"},
		ObjectMeta: metav1.ObjectMeta{Name: acknowledgmentRole + "-" + id.Username, OwnerReferences: owners},
		Subjects:   []rbacv1.Subject{user}, RoleRef: ref(acknowledgmentRole),
	}
	if _, err := ensure(ctx, c.API, rbac+"/clusterrolebindings", global.Name, global, func(o *rbacv1.ClusterRoleBinding) bool {
		return o.Name == global.Name && o.DeletionTimestamp == nil && o.RoleRef == global.RoleRef &&
			reflect.DeepEqual(o.Subjects, global.Subjects) && reflect.DeepEqual(o.OwnerReferences, global.OwnerReferences)
	}); err != nil {
		return err
	}

	writer := &rbacv1.ClusterRoleBinding{
		TypeMeta: metav1.TypeMeta{
			APIVersion: rbacv1.SchemeGroupVersion.String(),
			Kind:       "ClusterRoleBinding",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:            identity.PolicyWriter + "-" + id.Namespace,
			OwnerReferences: policyOwners,
		},
		Subjects: []rbacv1.Subject{
			localAccount(identity.PolicyAccount),
		},
		RoleRef: ref(identity.PolicyWriter),
	}
	if _, err := ensure(
		ctx,
		c.API,
		rbac+"/clusterrolebindings",
		writer.Name,
		writer,
		func(o *rbacv1.ClusterRoleBinding) bool {
			return o.Name == writer.Name && o.Namespace == "" && o.DeletionTimestamp == nil &&
				o.RoleRef == writer.RoleRef &&
				reflect.DeepEqual(o.Subjects, writer.Subjects) &&
				reflect.DeepEqual(o.OwnerReferences, policyOwners)
		},
	); err != nil {
		return err
	}

	return c.effective(ctx, id)
}

func (c *Controller) effective(ctx context.Context, id *identity.Identity) error {
	checkSubject := func(user string, resource *authv1.ResourceAttributes, path string) error {
		sar := &authv1.SubjectAccessReview{
			TypeMeta: metav1.TypeMeta{
				APIVersion: "authorization.k8s.io/v1",
				Kind:       "SubjectAccessReview",
			},
			Spec: authv1.SubjectAccessReviewSpec{
				User:               user,
				Groups:             []string{"system:authenticated"},
				ResourceAttributes: resource,
			},
		}
		if resource == nil {
			sar.Spec.NonResourceAttributes = &authv1.NonResourceAttributes{Path: path, Verb: "get"}
		}

		var result authv1.SubjectAccessReview
		if err := c.API.Do(
			ctx,
			http.MethodPost,
			"/apis/authorization.k8s.io/v1/subjectaccessreviews",
			sar,
			&result,
		); err != nil {
			return err
		}

		if !result.Status.Allowed || result.Status.Denied || result.Status.EvaluationError != "" {
			return errNotEffective
		}

		return nil
	}
	check := func(resource *authv1.ResourceAttributes, path string) error {
		return checkSubject(id.Username, resource, path)
	}
	policyUser := "system:serviceaccount:" + id.Namespace + ":" + identity.PolicyAccount

	for _, set := range []struct {
		group, resource, sub string
		verbs                []string
	}{
		{water.GroupVersion.Group, "accessprofiles", "", []string{"get", "list", "update"}},
		{water.GroupVersion.Group, "accessprofiles", "status", []string{"update"}},
		{rbacv1.GroupName, "rolebindings", "", []string{"get", "create", "update", "delete"}},
	} {
		for _, verb := range set.verbs {
			if err := checkSubject(
				policyUser,
				&authv1.ResourceAttributes{
					Namespace:   id.Namespace,
					Group:       set.group,
					Version:     "v1",
					Resource:    set.resource,
					Subresource: set.sub,
					Verb:        verb,
				},
				"",
			); err != nil {
				return err
			}
		}
	}

	for _, p := range []string{"/api", "/api/v1", "/apis", "/apis/water.aquaflux.ctf", api, "/apis/water.aquaflux.ctf/v1beta1"} {
		if err := check(nil, p); err != nil {
			return err
		}
	}

	for _, set := range []struct {
		namespace, group, resource, sub string
		verbs                           []string
	}{
		{id.Namespace, water.GroupVersion.Group, "labreports", "status", []string{"patch"}},
		{id.Namespace, "", "events", "", []string{"list"}},
		{id.Namespace, "events.k8s.io", "events", "", []string{"list"}},
		{PublicNamespace, water.GroupVersion.Group, "planttelemetries", "", []string{"get", "list", "watch"}},
		{PublicNamespace, "", "events", "", []string{"get", "list", "watch"}},
		{PublicNamespace, "events.k8s.io", "events", "", []string{"get", "list", "watch"}},
	} {
		for _, verb := range set.verbs {
			if err := check(
				&authv1.ResourceAttributes{
					Namespace:   set.namespace,
					Group:       set.group,
					Version:     "v1",
					Resource:    set.resource,
					Subresource: set.sub,
					Verb:        verb,
				},
				"",
			); err != nil {
				return err
			}
		}
	}

	for _, resource := range []string{"watersamples", "labreports", "accessprofiles", "reportexports"} {
		for _, verb := range []string{"get", "list", "watch", "create", "update", "patch", "delete"} {
			if err := check(
				&authv1.ResourceAttributes{
					Namespace: id.Namespace,
					Group:     water.GroupVersion.Group,
					Version:   "v1",
					Resource:  resource,
					Verb:      verb,
				},
				"",
			); err != nil {
				return err
			}
		}
	}

	return nil
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
