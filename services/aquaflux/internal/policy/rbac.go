package policy

import (
	"context"
	"errors"
	"slices"
	"strings"

	rbac "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/identity"
)

const (
	profileNamespace = "water.aquaflux.ctf/profile-namespace"
	profileName      = "water.aquaflux.ctf/profile-name"
)

func generatedMeta(profile *water.AccessProfile) (metav1.ObjectMeta, metav1.ObjectMeta) {
	role := metav1.ObjectMeta{
		Name:   "aquaflux-profile-" + string(profile.UID),
		Labels: map[string]string{OwnerLabel: string(profile.UID)},
	}

	role.Annotations = map[string]string{
		profileNamespace: profile.Namespace,
		profileName:      profile.Name,
	}
	binding := *role.DeepCopy()
	binding.Namespace = profile.Namespace
	binding.OwnerReferences = []metav1.OwnerReference{
		{
			APIVersion: water.GroupVersion.String(),
			Kind:       "AccessProfile",
			Name:       profile.Name,
			UID:        profile.UID,
		},
	}
	return role, binding
}

func generatedRoleRef(name string) rbac.RoleRef {
	return rbac.RoleRef{APIGroup: rbac.GroupName, Kind: "ClusterRole", Name: name}
}

func provenanceMatches(o client.Object, want metav1.ObjectMeta) bool {
	if o.GetLabels()[OwnerLabel] != want.Labels[OwnerLabel] {
		return false
	}

	for k, v := range want.Annotations {
		if o.GetAnnotations()[k] != v {
			return false
		}
	}

	return true
}

func managedChildren(role, binding metav1.ObjectMeta) []struct {
	object client.Object
	want   metav1.ObjectMeta
} {
	return []struct {
		object client.Object
		want   metav1.ObjectMeta
	}{{&rbac.RoleBinding{}, binding}, {&rbac.ClusterRole{}, role}}
}

func childNotFound(err error, child client.Object, name string) bool {
	var resource string

	switch child.(type) {
	case *rbac.ClusterRole:
		resource = "clusterroles"
	case *rbac.RoleBinding:
		resource = "rolebindings"
	default:
		return false
	}

	return objectNotFound(err, rbac.SchemeGroupVersion.WithResource(resource).GroupResource(), name)
}

func GeneratedChildrenGone(
	ctx context.Context,
	reader client.Reader,
	profile *water.AccessProfile,
) (bool, error) {
	role, binding := generatedMeta(profile)
	for _, child := range managedChildren(role, binding) {
		err := reader.Get(
			ctx,
			client.ObjectKey{
				Namespace: child.want.Namespace,
				Name:      child.want.Name,
			},
			child.object,
		)
		if childNotFound(err, child.object, child.want.Name) {
			continue
		}

		if err != nil || owns(child.object, child.want) {
			return false, err
		}
	}

	return true, nil
}

const OutsideRBACScope = "write is outside generated profile policy"

var errRBACScope = errors.New(OutsideRBACScope)

func labelsCover(next, want map[string]string) bool {
	for key, value := range want {
		if next[key] != value {
			return false
		}
	}
	return true
}

func ValidateRBAC(
	ctx context.Context,
	reader client.Reader,
	user string,
	next, old client.Object,
) error {
	ns, ok := strings.CutPrefix(user, "system:serviceaccount:")
	if !ok {
		return errRBACScope
	}

	ns, ok = strings.CutSuffix(ns, ":"+identity.PolicyAccount)
	if !ok || !TenantNamespace(ns) {
		return errRBACScope
	}

	object := next
	if object == nil {
		object = old
	}

	if object == nil {
		return errRBACScope
	}

	uid := types.UID(object.GetLabels()[OwnerLabel])
	if identity.DeriveIdentity(uid).Username == "" {
		return errRBACScope
	}

	name := object.GetAnnotations()[profileName]
	if object.GetAnnotations()[profileNamespace] != ns ||
		len(validation.IsDNS1123Subdomain(name)) != 0 {
		return errRBACScope
	}

	parent := water.AccessProfile{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: uid},
	}
	role, binding := generatedMeta(&parent)
	want := role

	switch object.(type) {
	case *rbac.ClusterRole:
	case *rbac.RoleBinding:
		want = binding
	default:
		return errRBACScope
	}

	if object.GetName() != want.Name || object.GetNamespace() != want.Namespace ||
		!provenanceMatches(object, want) ||
		(old != nil && !owns(old, want)) {
		return errRBACScope
	}

	if next == nil {
		return nil
	}

	if next.GetGenerateName() != "" || len(next.GetFinalizers()) != 0 ||
		!labelsCover(next.GetLabels(), want.Labels) ||
		!equality.Semantic.DeepEqual(next.GetAnnotations(), want.Annotations) ||
		!equality.Semantic.DeepEqual(next.GetOwnerReferences(), want.OwnerReferences) {
		return errRBACScope
	}

	key := client.ObjectKeyFromObject(&parent)

	var live water.AccessProfile
	if err := reader.Get(ctx, key, &live); err != nil {
		return err
	}

	if client.ObjectKeyFromObject(&live) != key || live.UID != uid ||
		live.DeletionTimestamp != nil ||
		!slices.Contains(live.Finalizers, Finalizer) {
		return errRBACScope
	}

	rules, subjects, err := Compile(ns, live.Spec)
	if err != nil {
		return errRBACScope
	}

	switch o := next.(type) {
	case *rbac.ClusterRole:
		if o.AggregationRule != nil || !equality.Semantic.DeepEqual(o.Rules, rules) {
			return errRBACScope
		}

		var current rbac.RoleBinding

		err := reader.Get(ctx, client.ObjectKey{Namespace: ns, Name: binding.Name}, &current)
		if err != nil && !childNotFound(err, &current, binding.Name) {
			return err
		}

		if err == nil && (!owns(&current, binding) || current.DeletionTimestamp != nil ||
			current.RoleRef != generatedRoleRef(role.Name) || !equality.Semantic.DeepEqual(current.Subjects, subjects)) {
			return errRBACScope
		}
	case *rbac.RoleBinding:
		if o.RoleRef != generatedRoleRef(role.Name) ||
			!equality.Semantic.DeepEqual(o.Subjects, subjects) {
			return errRBACScope
		}

		var current rbac.ClusterRole
		if err := reader.Get(ctx, client.ObjectKey{Name: role.Name}, &current); err != nil {
			return err
		}

		if !owns(&current, role) || current.DeletionTimestamp != nil ||
			current.AggregationRule != nil ||
			!labelsCover(current.Labels, role.Labels) ||
			!equality.Semantic.DeepEqual(current.Rules, rules) {
			return errRBACScope
		}

		ok, err := Enrolled(ctx, reader, ns, subjects)
		if err != nil {
			return err
		}

		if !ok {
			return errRBACScope
		}
	}

	return nil
}
