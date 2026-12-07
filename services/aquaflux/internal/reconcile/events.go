package reconcile

import (
	"crypto/sha256"
	"fmt"

	core "k8s.io/api/core/v1"
	events "k8s.io/api/events/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/enrollment"

	"aquaflux.ctfcup.kube/services/aquaflux/internal/identity"
)

type eventData struct {
	namespace, name, phase, outcome string
	uid                             types.UID
	finished                        metav1.MicroTime
	durationMillis                  int64
}

func completionEvent(report *water.LabReport) *events.Event {
	data := eventData{
		namespace: report.Namespace,
		name:      report.Name,
		uid:       report.UID,
		phase:     completed,
		outcome:   analysisComplete,
		finished:  metav1.NewMicroTime(report.CreationTimestamp.Time),
	}
	if report.Status.Phase == failed {
		data.phase, data.outcome = failed, "AnalysisFailed"
	}

	if condition := meta.FindStatusCondition(
		report.Status.Conditions,
		"AnalysisReady",
	); condition != nil {
		data.finished = metav1.NewMicroTime(condition.LastTransitionTime.Time)
	}

	data.durationMillis = max(0, data.finished.Sub(report.CreationTimestamp.Time).Milliseconds())
	digest := sha256.Sum256([]byte(data.uid))
	return &events.Event{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: data.namespace,
			Name:      fmt.Sprintf("lab-%x", digest[:16]),
		},
		EventTime:           data.finished,
		ReportingController: "water.aquaflux.ctf/lab",
		ReportingInstance:   identity.LabAccount,
		Action:              "Analyze",
		Reason:              data.outcome,
		Regarding: core.ObjectReference{
			APIVersion: water.GroupVersion.String(),
			Kind:       "LabReport",
			Namespace:  data.namespace,
			Name:       data.name,
			UID:        data.uid,
		},
		Type: core.EventTypeNormal,
		Note: fmt.Sprintf(
			"phase=%s durationMs=%d outcome=%s",
			data.phase,
			data.durationMillis,
			data.outcome,
		),
	}
}

func facilityEvent(report *water.LabReport) *events.Event {
	event := completionEvent(report)
	event.ObjectMeta.Namespace = enrollment.PublicNamespace
	event.Note += fmt.Sprintf(" notes=%s", report.Spec.PrivateNotes)
	return event
}
