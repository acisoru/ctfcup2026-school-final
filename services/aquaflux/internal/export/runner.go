package export

import (
	"context"
	"errors"
	"log"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/identity"
)

const requestTimeout = 2 * time.Minute

var errRescan = errors.New("export reconciliation will retry")

func pastDeadline(r *water.ReportExport) bool {
	return !time.Now().Before(r.CreationTimestamp.Add(requestTimeout))
}

func writePhase(
	ctx context.Context,
	api client.Client,
	r *water.ReportExport,
	phase, reason string,
) error {
	r.Status = water.ReportExportStatus{
		Phase:  phase,
		Reason: reason,
	}
	return client.IgnoreNotFound(api.Status().Update(ctx, r))
}

func dependencyError(
	ctx context.Context,
	api client.Client,
	r *water.ReportExport,
	err error,
) error {
	var status apierrors.APIStatus
	if !errors.As(err, &status) ||
		status.Status().Code >= 500 ||
		apierrors.IsTooManyRequests(err) ||
		apierrors.IsConflict(err) {
		return errRescan
	}

	return writePhase(ctx, api, r, failed, dependencyFailure)
}

func reconcileRequest(
	ctx context.Context,
	api client.Reader,
	req reconcile.Request,
	step func(context.Context, *water.ReportExport) error,
) error {
	var r water.ReportExport
	if err := api.Get(ctx, req.NamespacedName, &r); err != nil {
		return client.IgnoreNotFound(err)
	}

	if client.ObjectKeyFromObject(&r) != req.NamespacedName ||
		identity.DeriveIdentity(r.UID).Username == "" ||
		r.ResourceVersion == "" {
		return errRescan
	}

	if r.DeletionTimestamp != nil {
		return nil
	}

	return step(ctx, &r)
}

func readSource(
	ctx context.Context,
	api client.Reader,
	r *water.ReportExport,
) (*water.LabReport, error) {
	key := client.ObjectKey{
		Namespace: r.Spec.SourceRef.Namespace,
		Name:      r.Spec.SourceRef.Name,
	}

	var source water.LabReport
	if err := api.Get(ctx, key, &source); err != nil {
		return nil, client.IgnoreNotFound(err)
	}

	if client.ObjectKeyFromObject(&source) != key ||
		source.UID == "" ||
		source.ResourceVersion == "" ||
		source.DeletionTimestamp != nil {
		return nil, nil
	}

	return &source, nil
}

// ControllerSet binds the reconcilers of a combined export process. The
// permit issuer handles unapproved exports and sweeps expired permits; the
// exporter commits authorized exports. A set may omit either reconciler.
type ControllerSet struct {
	Permit *PermitController
	Export *ExportController
}

func Run(
	ctx context.Context,
	api client.Reader,
	reconcilers ControllerSet,
	poll time.Duration,
) {
	issuing := reconcilers.Permit != nil

	var nextSweep time.Time

	delay := poll

	for ctx.Err() == nil {
		err := forPages(
			ctx,
			api,
			&water.ReportExportList{},
			nil,
			func(page *water.ReportExportList) error {
				var retry bool

				for i := range page.Items {
					r := &page.Items[i]

					phase := r.Status.Phase
					issuingPhase := phase == "" || phase == pending
					exportingPhase := phase == authorized || phase == exporting
					if r.DeletionTimestamp != nil ||
						issuingPhase && !issuing ||
						exportingPhase && reconcilers.Export == nil ||
						!issuingPhase && !exportingPhase {
						continue
					}

					if ctx.Err() != nil {
						return ctx.Err()
					}

					var reconciler reconcile.Reconciler = reconcilers.Export
					if issuingPhase {
						reconciler = reconcilers.Permit
					}

					if _, err := reconciler.Reconcile(
						ctx,
						reconcile.Request{NamespacedName: client.ObjectKeyFromObject(r)},
					); err != nil {
						retry = true
					}
				}

				if retry {
					return errRescan
				}

				return nil
			},
		)

		if issuing && !time.Now().Before(nextSweep) && ctx.Err() == nil {
			if sweepErr := reconcilers.Permit.Sweep(ctx); sweepErr == nil {
				nextSweep = time.Now().Add(time.Second)
			} else {
				err = errRescan
			}
		}

		if err == nil {
			delay = poll
		} else if ctx.Err() == nil {
			if delay == poll {
				log.Print(errRescan)
			}

			delay = min(2*delay, 5*time.Second)
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func forPages[T client.ObjectList](
	ctx context.Context,
	api client.Reader,
	empty T,
	scope []client.ListOption,
	visit func(T) error,
) error {
	var hadError bool

	for cursor := ""; ; {
		page := empty.DeepCopyObject().(T)

		opts := append(scope, client.Limit(32), client.Continue(cursor))
		if err := api.List(ctx, page, opts...); err != nil {
			return err
		}

		if err := visit(page); err != nil {
			hadError = true
		}

		if cursor = page.GetContinue(); cursor == "" {
			break
		}
	}

	if hadError {
		return errRescan
	}

	return nil
}
