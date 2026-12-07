package policy

import (
	"context"
	"strings"

	rbac "k8s.io/api/rbac/v1"

	"sigs.k8s.io/controller-runtime/pkg/client"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/identity"
)

const (
	Finalizer          = "water.aquaflux.ctf/access-profile"
	OwnerLabel         = "water.aquaflux.ctf/profile-uid"
	InvalidDestination = "access profile requires an enrolled tenant namespace"
	NotEnrolled        = "access profile subject is not enrolled"
)

func ReservedMetadata(o *water.AccessProfile) bool {
	reserved := func(key string) bool {
		return strings.HasPrefix(key, "rbac.authorization.k8s.io/") ||
			strings.HasPrefix(key, "water.aquaflux.ctf/")
	}
	for key := range o.Labels {
		if reserved(key) {
			return true
		}
	}

	for key := range o.Annotations {
		if reserved(key) {
			return true
		}
	}

	return false
}

func Enrolled(
	ctx context.Context,
	reader client.Reader,
	namespace string,
	subjects []rbac.Subject,
) (bool, error) {
	if !TenantNamespace(namespace) {
		return false, nil
	}

	owner := "operator-" + strings.TrimPrefix(namespace, "tenant-")
	if ok, err := enrolled(ctx, reader, owner); !ok || err != nil {
		return ok, err
	}

	for _, subject := range subjects {
		if subject.Name != owner {
			if ok, err := enrolled(ctx, reader, subject.Name); !ok || err != nil {
				return ok, err
			}
		}
	}

	return true, nil
}

func enrolled(ctx context.Context, reader client.Reader, subject string) (bool, error) {
	if !operatorName.MatchString(subject) {
		return false, nil
	}

	var operator water.Operator
	if err := reader.Get(ctx, client.ObjectKey{Name: subject}, &operator); err != nil {
		if objectNotFound(
			err,
			water.GroupVersion.WithResource("operators").GroupResource(),
			subject,
		) {
			return false, nil
		}

		return false, err
	}

	id := identity.DeriveIdentity(operator.Spec.RegistrationUID)
	return operator.Name == subject && operator.Namespace == "" &&
		identity.DeriveIdentity(operator.UID).Username != "" &&
		operator.DeletionTimestamp == nil &&
		operator.Spec.Username == subject &&
		id.Username == subject &&
		id.Namespace == operator.Spec.Namespace, nil
}
