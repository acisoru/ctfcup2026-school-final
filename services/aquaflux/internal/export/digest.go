package export

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
)

func sourceDigest(report *water.LabReport, approvedVersion string, include bool) (string, error) {
	status := report.Status
	status.Acknowledgments, status.EventPublished = nil, false
	value := struct {
		Version, ResourceVersion string
		UID                      types.UID
		Source                   water.ObjectReference
		Generation               int64
		Labels, Annotations      map[string]string
		Finalizers               []string
		Owners                   []metav1.OwnerReference
		Spec                     water.LabReportSpec
		Status                   water.LabReportStatus
		Include                  bool
	}{
		ApprovalVersion,
		approvedVersion,
		report.UID,
		water.ObjectReference{Namespace: report.Namespace, Name: report.Name},
		report.Generation,
		report.Labels,
		report.Annotations,
		report.Finalizers,
		report.OwnerReferences,
		report.Spec,
		status,
		include,
	}

	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}

	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func validMeasurements(values map[string]float64) bool {
	if len(values) != 3 {
		return false
	}

	for name, maximum := range map[string]float64{"ph": 14, "turbidity": 1000, "chlorine": 20} {
		v, ok := values[name]
		if !ok || math.IsNaN(v) || v < 0 || v > maximum {
			return false
		}
	}

	return true
}
