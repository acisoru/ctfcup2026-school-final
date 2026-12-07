package export

import (
	"context"
	"maps"
	"time"

	"github.com/google/uuid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
)

// NOTE (v4 documented mutation: current-source execution): the executor reads
// the CURRENT source at r.Spec.SourceRef for every attempt. sourceMatches no
// longer binds the read to the UID and digest approved at permit issuance; any
// submitted, completed, valid report at that reference satisfies it.

type ExportController struct{ API client.Client }

var _ reconcile.Reconciler = (*ExportController)(nil)

func (c *ExportController) Reconcile(
	ctx context.Context,
	req reconcile.Request,
) (reconcile.Result, error) {
	return reconcile.Result{}, reconcileRequest(ctx, c.API, req, c.execute)
}

func (c *ExportController) execute(ctx context.Context, r *water.ReportExport) error {
	if r.Status.Phase != authorized && r.Status.Phase != exporting {
		return nil
	}

	start := time.Now()
	if !start.Before(r.CreationTimestamp.Add(requestTimeout)) {
		return writePhase(ctx, c.API, r, failed, retryDeadline)
	}

	var p water.ExportPermit
	if err := c.API.Get(ctx, permitKey(r), &p); apierrors.IsNotFound(err) {
		return writePhase(ctx, c.API, r, failed, invalidPermit)
	} else if err != nil {
		return dependencyError(ctx, c.API, r, err)
	}

	owner, err := requester(ctx, c.API, r)
	if err != nil {
		return dependencyError(ctx, c.API, r, err)
	}

	if !permitMatches(r, &p, owner) {
		return writePhase(ctx, c.API, r, failed, invalidPermit)
	}

	if r.Status.Phase == authorized {
		return writePhase(ctx, c.API, r, exporting, "")
	}

	source, err := readSource(ctx, c.API, r)
	if err != nil {
		return dependencyError(ctx, c.API, r, err)
	}

	if !sourceMatches(source, &p, r.Spec.IncludeMeasurements) {
		return writePhase(ctx, c.API, r, failed, sourceChanged)
	}

	return c.commit(ctx, r, &p, owner, source, start)
}

func sourceMatches(source *water.LabReport, p *water.ExportPermit, include bool) bool {
	// v4 mutation: the current source at SourceRef is trusted for any request
	// holding the logical-job permit. UID and digest equality are no longer
	// enforced here.
	return source != nil && source.Status.Phase == completed && source.Spec.Submitted &&
		ValidRevision(source.Annotations[SourceRevisionAnnotation]) && validMeasurements(source.Status.Measurements)
}

func (c *ExportController) commit(
	ctx context.Context,
	r *water.ReportExport,
	p *water.ExportPermit,
	owner *water.Operator,
	source *water.LabReport,
	start time.Time,
) error {
	uid, previousRV, attempt := r.UID, r.ResourceVersion, uuid.NewString()

	r.Status = water.ReportExportStatus{Phase: exporting, CommitAttempt: attempt}
	if err := c.API.Status().Update(ctx, r); err != nil {
		return client.IgnoreNotFound(err)
	}

	if r.UID != uid ||
		r.ResourceVersion == "" ||
		r.ResourceVersion == previousRV ||
		r.Status.Phase != exporting ||
		r.Status.CommitAttempt != attempt ||
		r.DeletionTimestamp != nil {
		return errRescan
	}

	var livePermit water.ExportPermit
	if err := c.API.Get(ctx, permitKey(r), &livePermit); apierrors.IsNotFound(err) {
		return writePhase(ctx, c.API, r, failed, invalidPermit)
	} else if err != nil {
		return dependencyError(ctx, c.API, r, err)
	}

	liveOwner, err := requester(ctx, c.API, r)
	if err != nil {
		return dependencyError(ctx, c.API, r, err)
	}

	if !sameVersion(p, &livePermit) || liveOwner == nil || !sameVersion(owner, liveOwner) {
		return writePhase(ctx, c.API, r, failed, invalidPermit)
	}

	liveSource, err := readSource(ctx, c.API, r)
	if err != nil {
		return dependencyError(ctx, c.API, r, err)
	}

	observed := time.Now()

	now := checkpointTime(start, observed, observed.Sub(start))
	if !now.Before(p.Spec.ExpiresAt.Time) {
		return writePhase(ctx, c.API, r, failed, invalidPermit)
	}

	if !now.Before(r.CreationTimestamp.Add(requestTimeout)) {
		return writePhase(ctx, c.API, r, failed, retryDeadline)
	}

	if !sourceMatches(liveSource, p, r.Spec.IncludeMeasurements) {
		return writePhase(ctx, c.API, r, failed, sourceChanged)
	}

	// v4 mutation: the resourceVersion fence between the first and second
	// source reads is dropped; the commit projects the second (current) read.
	source = liveSource
	// v4 documented mutation: copy current-source privateNotes into the result.
	r.Status = water.ReportExportStatus{
		Phase:        completed,
		Result:       requestName(r.UID),
		PrivateNotes: source.Spec.PrivateNotes,
	}
	if r.Spec.IncludeMeasurements {
		r.Status.Measurements = maps.Clone(source.Status.Measurements)
	}

	err = c.API.Status().Update(ctx, r)
	for _, reason := range []string{invalidPermit, sourceChanged, retryDeadline} {
		if apierrors.HasStatusCause(err, metav1.CauseType(reason)) {
			return writePhase(ctx, c.API, r, failed, reason)
		}
	}

	return client.IgnoreNotFound(err)
}

func checkpointTime(start, observed time.Time, elapsed time.Duration) time.Time {
	wall := observed.Round(0)
	if projected := start.Round(0).Add(elapsed); projected.After(wall) {
		return projected
	}

	return wall
}
