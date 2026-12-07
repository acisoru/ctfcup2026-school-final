package export

import (
	"context"
	"slices"
	"strings"

	authz "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/identity"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/namespaces"
)

func requester(
	ctx context.Context,
	api client.Reader,
	r *water.ReportExport,
) (*water.Operator, error) {
	if !namespaces.Tenant(r.Namespace) ||
		r.Spec.Creator != "operator-"+strings.TrimPrefix(r.Namespace, "tenant-") ||
		!ValidCreator(r.Spec, r.Spec.Creator, r.Spec.CreatorGroups) ||
		!slices.Contains(r.Spec.CreatorGroups, "system:authenticated") ||
		slices.Contains(r.Spec.CreatorGroups, "system:unauthenticated") {
		return nil, nil
	}

	var op water.Operator
	if err := api.Get(ctx, client.ObjectKey{Name: r.Spec.Creator}, &op); err != nil {
		return nil, client.IgnoreNotFound(err)
	}

	id := identity.DeriveIdentity(op.Spec.RegistrationUID)
	if op.Name != r.Spec.Creator ||
		op.Namespace != "" ||
		identity.DeriveIdentity(op.UID).Username == "" ||
		op.DeletionTimestamp != nil ||
		op.Spec.Username != r.Spec.Creator ||
		op.Spec.Namespace != r.Namespace ||
		id.Username != r.Spec.Creator ||
		id.Namespace != r.Namespace {
		return nil, nil
	}

	return &op, nil
}

func canReadReport(ctx context.Context, api client.Client, r *water.ReportExport) (bool, error) {
	sar := authz.SubjectAccessReview{
		Spec: authz.SubjectAccessReviewSpec{
			User:   r.Spec.Creator,
			Groups: slices.Clone(r.Spec.CreatorGroups),
			ResourceAttributes: &authz.ResourceAttributes{
				Namespace: r.Spec.SourceRef.Namespace,
				Name:      r.Spec.SourceRef.Name,
				Verb:      "get",
				Group:     water.GroupVersion.Group,
				Version:   water.GroupVersion.Version,
				Resource:  "labreports",
			},
		},
	}

	if err := api.Create(ctx, &sar); err != nil {
		return false, err
	}

	if sar.Status.EvaluationError != "" {
		return false, apierrors.NewServiceUnavailable("authorization evaluation unavailable")
	}

	return sar.Status.Allowed && !sar.Status.Denied, nil
}
