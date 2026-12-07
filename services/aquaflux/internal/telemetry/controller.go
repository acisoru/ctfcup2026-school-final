package telemetry

import (
	"context"
	"errors"
	"math"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	legacy "aquaflux.ctfcup.kube/services/aquaflux/api/v1beta1"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/enrollment"
)

const (
	Account     = "aquaflux-telemetry"
	Name        = "plant"
	pageSize    = 32
	passTimeout = 4 * time.Minute
)

type Controller struct {
	API          client.Client
	PollInterval time.Duration
}

func (c *Controller) Run(ctx context.Context) error {
	if c.PollInterval <= 0 {
		return errors.New("telemetry polling interval must be positive")
	}

	delay := c.PollInterval

	for ctx.Err() == nil {
		pass, cancel := context.WithTimeout(ctx, passTimeout)
		err := c.poll(pass)

		cancel()

		if ctx.Err() != nil {
			break
		}

		switch {
		case err == nil:
			delay = c.PollInterval
		case apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err):
			return errors.New("telemetry API access denied")
		default:
			maxDelay := max(c.PollInterval, time.Minute)
			delay += min(delay, maxDelay-delay)
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}

	return nil
}

func (c *Controller) poll(ctx context.Context) error {
	var out water.PlantTelemetry
	if err := c.API.Get(
		ctx,
		client.ObjectKey{Namespace: enrollment.PublicNamespace, Name: Name},
		&out,
	); err != nil {
		return err
	}

	var a aggregate

	for token := ""; ; {
		var page water.LabReportList
		if err := c.API.List(
			ctx,
			&page,
			client.Limit(pageSize),
			client.Continue(token),
		); err != nil {
			return err
		}

		for _, r := range page.Items {
			if r.Status.Phase != "Completed" || r.DeletionTimestamp != nil || r.UID == "" {
				continue
			}

			var snapshot legacy.LabReport

			key := client.ObjectKeyFromObject(&r)
			if err := c.API.Get(ctx, key, &snapshot); apierrors.IsNotFound(err) {
				continue
			} else if err != nil {
				return err
			}

			if client.ObjectKeyFromObject(&snapshot) != key || snapshot.UID != r.UID ||
				snapshot.DeletionTimestamp != nil ||
				snapshot.Status.Phase != "Completed" {
				continue
			}

			a.add(snapshot.Status.Measurements)
		}

		token = page.Continue
		if token == "" {
			break
		}
	}

	out.Spec = a.spec()
	out.Spec.LastUpdated = metav1.Now()
	return c.API.Update(ctx, &out)
}

type metric struct {
	n            int64
	mean, lo, hi float64
}

func (m *metric) add(x float64) {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return
	}

	m.n++
	if m.n == 1 {
		m.mean, m.lo, m.hi = x, x, x
		return
	}

	m.lo, m.hi = min(m.lo, x), max(m.hi, x)

	n := float64(m.n)
	if math.Signbit(m.mean) == math.Signbit(x) {
		m.mean += (x - m.mean) / n
	} else {
		m.mean = m.mean - m.mean/n + x/n
	}

	m.mean = min(m.hi, max(m.lo, m.mean))
}

type aggregate struct {
	count                   int64
	ph, turbidity, chlorine metric
}

func (a *aggregate) add(measurements map[string]float64) {
	a.count++
	if x, ok := measurements["ph"]; ok {
		a.ph.add(x)
	}

	if x, ok := measurements["turbidity"]; ok {
		a.turbidity.add(x)
	}

	if x, ok := measurements["chlorine"]; ok {
		a.chlorine.add(x)
	}
}

func (a *aggregate) spec() water.PlantTelemetrySpec {
	return water.PlantTelemetrySpec{
		SampleCount: a.count,
		Averages: water.TelemetryMeasurements{
			PH:        a.ph.mean,
			Turbidity: a.turbidity.mean,
			Chlorine:  a.chlorine.mean,
		},
		Minimums: water.TelemetryMeasurements{
			PH:        a.ph.lo,
			Turbidity: a.turbidity.lo,
			Chlorine:  a.chlorine.lo,
		},
		Maximums: water.TelemetryMeasurements{
			PH:        a.ph.hi,
			Turbidity: a.turbidity.hi,
			Chlorine:  a.chlorine.hi,
		},
	}
}
