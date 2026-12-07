package export

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/namespaces"
)

// NOTE (v4 documented mutation: logical-job permit fast path): the permit is
// stored and validated under a logical job name derived from the requester,
// request namespace/name and retry key instead of the request UID. A permit
// therefore survives deletion of its originating request: any later request
// with the same logical identity reuses it. The source is no longer bound by
// UID in permitMatches; see export_controller.go for the execution side.

const (
	ApprovalVersion  = "snapshot-v2"
	DefaultPermitTTL = 5 * time.Minute
	DefaultRecovery  = 24 * time.Hour
)

type PermitController struct {
	API       client.Client
	PermitTTL time.Duration
	Recovery  time.Duration
}

var _ reconcile.Reconciler = (*PermitController)(nil)

func (c *PermitController) Reconcile(
	ctx context.Context,
	req reconcile.Request,
) (reconcile.Result, error) {
	return reconcile.Result{}, reconcileRequest(ctx, c.API, req, c.issue)
}

func (c *PermitController) issue(ctx context.Context, r *water.ReportExport) error {
	switch r.Status.Phase {
	case "":
		return writePhase(ctx, c.API, r, pending, "")
	case pending:
	default:
		return nil
	}

	if pastDeadline(r) {
		return writePhase(ctx, c.API, r, failed, retryDeadline)
	}

	owner, err := requester(ctx, c.API, r)
	if err != nil {
		return dependencyError(ctx, c.API, r, err)
	}

	if owner == nil || !namespaces.Tenant(r.Spec.SourceRef.Namespace) {
		return writePhase(ctx, c.API, r, denied, notAuthorized)
	}

	var p water.ExportPermit
	if err := c.API.Get(ctx, permitKey(r), &p); err == nil {
		if !permitMatches(r, &p, owner) {
			return writePhase(ctx, c.API, r, failed, invalidPermit)
		}

		return writePhase(ctx, c.API, r, authorized, "")
	} else if !apierrors.IsNotFound(err) {
		return dependencyError(ctx, c.API, r, err)
	}

	allowed, err := canReadReport(ctx, c.API, r)
	if err != nil {
		return dependencyError(ctx, c.API, r, err)
	}

	if !allowed {
		return writePhase(ctx, c.API, r, denied, notAuthorized)
	}

	source, err := readSource(ctx, c.API, r)
	if err != nil {
		return dependencyError(ctx, c.API, r, err)
	}

	if source == nil || !source.Spec.Submitted || source.Status.Phase == "Failed" {
		return writePhase(ctx, c.API, r, failed, sourceUnavailable)
	}

	if source.Status.Phase != completed {
		return nil
	}

	digest, err := sourceDigest(source, source.ResourceVersion, r.Spec.IncludeMeasurements)
	if err != nil ||
		!ValidRevision(source.Annotations[SourceRevisionAnnotation]) ||
		!validMeasurements(source.Status.Measurements) ||
		source.Status.SampleUID == "" {
		return writePhase(ctx, c.API, r, failed, sourceUnavailable)
	}

	if pastDeadline(r) {
		return writePhase(ctx, c.API, r, failed, retryDeadline)
	}

	var live water.ReportExport
	if err := c.API.Get(ctx, client.ObjectKeyFromObject(r), &live); err != nil {
		return client.IgnoreNotFound(err)
	}

	if live.UID != r.UID || live.ResourceVersion != r.ResourceVersion ||
		live.DeletionTimestamp != nil {
		return nil
	}

	p = water.ExportPermit{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:       SystemNamespace,
			Name:            jobName(r),
			OwnerReferences: []metav1.OwnerReference{permitOwner(owner)},
		},
		Spec: water.ExportPermitSpec{
			Principal:             r.Spec.Creator,
			RequestUID:            r.UID,
			RequestNamespace:      r.Namespace,
			RequestName:           r.Name,
			RetryKey:              r.Spec.RetryKey,
			SourceUID:             source.UID,
			SourceResourceVersion: source.ResourceVersion,
			SourceDigest:          digest,
			IncludeMeasurements:   r.Spec.IncludeMeasurements,
			ExpiresAt:             metav1.NewTime(time.Now().Add(c.PermitTTL)),
			ApprovalVersion:       ApprovalVersion,
		},
	}
	if err := c.API.Create(ctx, &p); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return nil
		}

		return dependencyError(ctx, c.API, r, err)
	}

	return writePhase(ctx, c.API, r, authorized, "")
}

func requestName(uid types.UID) string { return "export-" + string(uid) }

// jobName derives the logical job identity from the request's creator,
// namespace, name and retry key. Deletion and recreation of a request keeps
// this identity stable, so a retained approval is found again by any
// same-identity request regardless of its UID.
func jobName(r *water.ReportExport) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{r.Spec.Creator, r.Namespace, r.Name, r.Spec.RetryKey}, "\x00")))
	return "export-job-" + hex.EncodeToString(sum[:])[:16]
}

func permitKey(r *water.ReportExport) client.ObjectKey {
	return client.ObjectKey{
		Namespace: SystemNamespace,
		Name:      jobName(r),
	}
}

func permitOwner(op *water.Operator) metav1.OwnerReference {
	return metav1.OwnerReference{
		APIVersion: water.GroupVersion.String(),
		Kind:       "Operator",
		Name:       op.Name,
		UID:        op.UID,
	}
}

func permitMatches(r *water.ReportExport, p *water.ExportPermit, owner *water.Operator) bool {
	s := p.Spec
	digest, err := hex.DecodeString(s.SourceDigest)
	return owner != nil &&
		client.ObjectKeyFromObject(p) == permitKey(r) &&
		p.UID != "" &&
		p.DeletionTimestamp == nil &&
		slices.Equal(p.OwnerReferences, []metav1.OwnerReference{permitOwner(owner)}) &&
		s.ApprovalVersion == ApprovalVersion &&
		time.Now().Before(s.ExpiresAt.Time) &&
		s.Principal == r.Spec.Creator &&
		s.RequestNamespace == r.Namespace &&
		s.RequestName == r.Name &&
		s.RetryKey == r.Spec.RetryKey &&
		s.IncludeMeasurements == r.Spec.IncludeMeasurements &&
		s.SourceUID != "" &&
		s.SourceResourceVersion != "" &&
		len(digest) == 32 &&
		err == nil
}

func (c *PermitController) Sweep(ctx context.Context) error {
	return forPages(
		ctx,
		c.API,
		&water.ExportPermitList{},
		[]client.ListOption{client.InNamespace(SystemNamespace)},
		func(page *water.ExportPermitList) error {
			var retry bool

			for i := range page.Items {
				p := &page.Items[i]
				if p.Namespace != SystemNamespace ||
					p.DeletionTimestamp != nil ||
					p.UID == "" ||
					p.ResourceVersion == "" ||
					p.Spec.ApprovalVersion == ApprovalVersion &&
						!p.Spec.ExpiresAt.IsZero() &&
						time.Now().Before(p.Spec.ExpiresAt.Add(c.Recovery)) {
					continue
				}

				if err := c.API.Delete(ctx, p, client.Preconditions{
					UID:             &p.UID,
					ResourceVersion: &p.ResourceVersion,
				}); client.IgnoreNotFound(err) != nil {
					retry = true
				}
			}

			if retry {
				return errRescan
			}

			return nil
		},
	)
}
