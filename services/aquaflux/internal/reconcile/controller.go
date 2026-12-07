package reconcile

import (
	"context"
	"errors"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
)

const (
	pending    = "Pending"
	processing = "Processing"
	completed  = "Completed"
	failed     = "Failed"

	analysisComplete = "AnalysisComplete"
	sampleNotFound   = "SampleNotFound"
	invalidSample    = "InvalidSample"
)

type Controller struct {
	API          client.Client
	Namespace    string
	PollInterval time.Duration
}

func (c *Controller) Run(ctx context.Context) {
	delay := c.PollInterval
	for ctx.Err() == nil {
		if c.scan(ctx) == nil {
			delay = c.PollInterval
		} else {
			delay = min(2*delay, 5*time.Second)
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-Wake(ctx, c.API, &water.LabReportList{}, c.Namespace, delay).C:
		}
	}
}

// Wake returns a timer that also fires early when the API reports a change to
// the resource kind in the namespace, so controllers react to events instead
// of waiting out the full poll interval. It falls back to a plain timer when
// the client cannot watch or a watch cannot be established.
func Wake(
	ctx context.Context,
	api client.Client,
	list client.ObjectList,
	namespace string,
	delay time.Duration,
) *time.Timer {
	timer := time.NewTimer(delay)
	watcher, ok := api.(client.WithWatch)
	if !ok {
		return timer
	}

	wake, err := watcher.Watch(ctx, list, client.InNamespace(namespace))
	if err != nil || wake == nil {
		return timer
	}

	go func() {
		select {
		case <-ctx.Done():
			wake.Stop()
		case <-wake.ResultChan():
			// A resource changed; stop the timer to reconcile now.
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
		wake.Stop()
	}()

	return timer
}

func (c *Controller) scan(ctx context.Context) error {
	if c.Namespace == "" {
		return errors.New("missing lab namespace")
	}

	var (
		hadError bool
		cursor   string
	)

	for {
		var page water.LabReportList
		if err := c.API.List(
			ctx,
			&page,
			client.InNamespace(c.Namespace),
			client.Limit(32),
			client.Continue(cursor),
		); err != nil {
			return err
		}

		for i := range page.Items {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			report := &page.Items[i]
			if report.Namespace != c.Namespace {
				return errors.New("report list did not match lab namespace")
			}

			if report.DeletionTimestamp != nil || report.Status.EventPublished ||
				(!report.Spec.Submitted && report.Status.Phase == pending) {
				continue
			}

			if err := c.reconcile(ctx, report.Name); err != nil {
				hadError = true
			}
		}

		if cursor = page.Continue; cursor == "" {
			break
		}
	}

	if hadError {
		return errors.New("lab reconciliation will retry")
	}

	return nil
}

func (c *Controller) reconcile(ctx context.Context, name string) error {
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		key := client.ObjectKey{Namespace: c.Namespace, Name: name}

		var report water.LabReport
		if err := c.API.Get(ctx, key, &report); err != nil {
			return client.IgnoreNotFound(err)
		}

		if report.Namespace != key.Namespace || report.Name != key.Name || report.UID == "" {
			return errors.New("report identity did not match lab request")
		}

		if report.DeletionTimestamp != nil {
			return nil
		}

		switch report.Status.Phase {
		case "":
			report.Status.Phase = pending
		case pending:
			if !report.Spec.Submitted {
				return nil
			}

			if err := c.startProcessing(ctx, &report); err != nil {
				return err
			}
		case processing:
			terminal(&report, analysisComplete)
		case completed, failed:
			if report.Status.EventPublished {
				return nil
			}

			if err := c.API.Create(
				ctx,
				completionEvent(&report),
			); err != nil &&
				!apierrors.IsAlreadyExists(err) {
				return err
			}

			if err := c.API.Create(ctx, facilityEvent(&report)); err != nil && !apierrors.IsAlreadyExists(err) {
				return err
			}
			report.Status.EventPublished = true
		default:
			return errors.New("unrecognized report phase")
		}

		return c.API.Status().Update(ctx, &report)
	})
}

func (c *Controller) startProcessing(ctx context.Context, report *water.LabReport) error {
	key := client.ObjectKey{Namespace: c.Namespace, Name: report.Spec.SampleRef}

	var sample water.WaterSample

	err := c.API.Get(ctx, key, &sample)
	if apierrors.IsNotFound(err) || (err == nil && sample.DeletionTimestamp != nil) {
		terminal(report, sampleNotFound)
		return nil
	}

	if err != nil {
		return err
	}

	if sample.Namespace != c.Namespace || sample.Name != key.Name || sample.UID == "" {
		return errors.New("sample identity did not match lab request")
	}

	values, ok := Measurements(sample.Spec)
	if !ok {
		terminal(report, invalidSample)
		return nil
	}

	if !sample.Status.MeasurementsLocked {
		sample.Status.MeasurementsLocked = true
		if err := c.API.Status().Update(ctx, &sample); err != nil {
			return err
		}
	}

	report.Status.SampleUID, report.Status.Measurements, report.Status.Phase = sample.UID, values, processing
	return nil
}

func terminal(report *water.LabReport, reason string) {
	phase, condition := terminalOutcome(report.Generation, reason)
	report.Status.Phase = phase
	meta.SetStatusCondition(&report.Status.Conditions, condition)
}

func terminalOutcome(generation int64, reason string) (string, metav1.Condition) {
	c := metav1.Condition{
		Type:               "AnalysisReady",
		Status:             metav1.ConditionFalse,
		Reason:             reason,
		ObservedGeneration: generation,
	}
	switch reason {
	case analysisComplete:
		c.Status, c.Message = metav1.ConditionTrue, "Sample analysis completed"
		return completed, c
	case sampleNotFound:
		c.Message = "Sample is not available in the report namespace"
	case invalidSample:
		c.Message = "Sample measurements are invalid"
	default:
		return "", metav1.Condition{}
	}

	return failed, c
}

func validTerminalOutcome(next *water.LabReport) bool {
	if len(next.Status.Conditions) != 1 {
		return false
	}

	got := next.Status.Conditions[0]

	phase, want := terminalOutcome(next.Generation, got.Reason)
	if phase != next.Status.Phase || got.LastTransitionTime.IsZero() {
		return false
	}

	want.LastTransitionTime = got.LastTransitionTime
	return equality.Semantic.DeepEqual(want, got)
}

func ValidTransition(old, next *water.LabReport) bool {
	a, b := old.Status, next.Status
	if a.Phase == completed || a.Phase == failed {
		if a.EventPublished || !b.EventPublished {
			return false
		}

		a.EventPublished = true
		return equality.Semantic.DeepEqual(a, b)
	}

	if b.EventPublished {
		return false
	}

	switch a.Phase {
	case "":
		return b.Phase == pending && b.SampleUID == "" && len(b.Measurements) == 0 &&
			len(b.Conditions) == 0
	case pending:
		if !next.Spec.Submitted {
			return false
		}

		if b.Phase == failed {
			return b.SampleUID == "" && len(b.Measurements) == 0 && validTerminalOutcome(next)
		}

		if b.Phase != processing || b.SampleUID == "" || len(b.Measurements) != 3 ||
			len(b.Conditions) != 0 {
			return false
		}

		ph, p := b.Measurements["ph"]
		t, q := b.Measurements["turbidity"]
		ch, r := b.Measurements["chlorine"]
		_, ok := Measurements(water.WaterSampleSpec{PH: ph, Turbidity: t, Chlorine: ch})
		return ok && p && q && r
	case processing:
		return b.Phase == completed && a.SampleUID == b.SampleUID &&
			equality.Semantic.DeepEqual(a.Measurements, b.Measurements) &&
			validTerminalOutcome(next)
	default:
		return false
	}
}
