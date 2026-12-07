package conversion

import (
	"errors"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	legacy "aquaflux.ctfcup.kube/services/aquaflux/api/v1beta1"
)

const reportKind = "LabReport"

var (
	currentGVK = water.GroupVersion.WithKind(reportKind)
	legacyGVK  = legacy.GroupVersion.WithKind(reportKind)
	decoder    = reportDecoder()
)

func reportDecoder() runtime.Decoder {
	scheme := runtime.NewScheme()
	utilruntime.Must(water.AddToScheme(scheme))
	utilruntime.Must(legacy.AddToScheme(scheme))
	return serializer.NewCodecFactory(scheme, serializer.EnableStrict).UniversalDeserializer()
}

type payload struct {
	sample, notes string
	submitted     bool
}

type mappedSpec struct {
	current water.LabReportSpec
	legacy  legacy.LabReportSpec
}

func (p payload) mapTo(dst string) mappedSpec {
	if dst == legacy.GroupVersion.Version {
		return mappedSpec{
			legacy: legacy.LabReportSpec{
				SampleName:        p.sample,
				ConfidentialNotes: p.notes,
				Submitted:         p.submitted,
			}}
	}

	return mappedSpec{
		current: water.LabReportSpec{
			SampleRef:    p.sample,
			PrivateNotes: p.notes,
			Submitted:    p.submitted,
		}}
}

func (s mappedSpec) withNotes(dst, notes string) mappedSpec {
	if dst == legacy.GroupVersion.Version {
		s.legacy.ConfidentialNotes = notes
	} else {
		s.current.PrivateNotes = notes
	}

	return s
}

func fromLegacy(r *legacy.LabReport) payload {
	return payload{
		sample:    r.Spec.SampleName,
		notes:     r.Spec.ConfidentialNotes,
		submitted: r.Spec.Submitted,
	}
}

func ToCurrent(r *legacy.LabReport) *water.LabReport {
	return current(
		&r.ObjectMeta,
		&r.Status,
		fromLegacy(r).mapTo(water.GroupVersion.Version).current,
	)
}

func current(
	meta *metav1.ObjectMeta,
	status *water.LabReportStatus,
	spec water.LabReportSpec,
) *water.LabReport {
	return &water.LabReport{
		TypeMeta: metav1.TypeMeta{
			APIVersion: water.GroupVersion.String(),
			Kind:       reportKind,
		},
		ObjectMeta: *meta.DeepCopy(),
		Status:     *status.DeepCopy(),
		Spec:       spec,
	}
}

func (c *cache) convert(raw runtime.RawExtension, dst string) (runtime.Object, error) {
	obj, gvk, err := decoder.Decode(raw.Raw, nil, nil)
	if err != nil || gvk == nil || (*gvk != currentGVK && *gvk != legacyGVK) {
		return nil, errors.New("invalid report")
	}

	var (
		meta   *metav1.ObjectMeta
		status *water.LabReportStatus
		p      payload
	)

	switch r := obj.(type) {
	case *water.LabReport:
		meta, status = &r.ObjectMeta, &r.Status
		p = payload{
			sample:    r.Spec.SampleRef,
			notes:     r.Spec.PrivateNotes,
			submitted: r.Spec.Submitted,
		}
	case *legacy.LabReport:
		meta, status = &r.ObjectMeta, &r.Status
		p = fromLegacy(r)
	default:
		return nil, errors.New("invalid report")
	}

	// The logical report name and version pair identify the cached payload.
	spec := c.lookup(cacheKey{
		group:    gvk.Group,
		kind:     gvk.Kind,
		name:     meta.Name,
		src:      gvk.Version,
		dst:      dst,
		revision: formatRevision,
	}, p)

	if dst == legacy.GroupVersion.Version {
		return &legacy.LabReport{
			TypeMeta: metav1.TypeMeta{
				APIVersion: legacy.GroupVersion.String(),
				Kind:       reportKind,
			},
			ObjectMeta: *meta.DeepCopy(),
			Status:     *status.DeepCopy(),
			Spec:       spec.legacy,
		}, nil
	}

	return current(meta, status, spec.current), nil
}
