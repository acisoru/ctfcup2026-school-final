package enrollment

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"

	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/identity"
)

const (
	Namespace            = "aquaflux-enrollment"
	AdmissionPath        = "/validate-registration"
	admissionConcurrency = 4
)

func Admission() http.Handler {
	slots := make(chan struct{}, admissionConcurrency)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != AdmissionPath {
			http.NotFound(w, r)
			return
		}

		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", 405)
			return
		}

		ctx := r.Context()
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-ctx.Done():
			admissionUnavailable(w)
			return
		default:
			admissionUnavailable(w)
			return
		}

		if ctx.Err() != nil {
			admissionUnavailable(w)
			return
		}

		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" {
			http.Error(w, "expected JSON", 415)
			return
		}

		var review admissionv1.AdmissionReview

		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		if err := dec.Decode(
			&review,
		); err != nil || dec.Decode(new(any)) != io.EOF || review.Request == nil ||
			review.Request.UID == "" || review.Kind != "AdmissionReview" ||
			review.APIVersion != "admission.k8s.io/v1" {
			http.Error(w, "invalid admission review", 400)
			return
		}

		if ctx.Err() != nil {
			admissionUnavailable(w)
			return
		}

		response := &admissionv1.AdmissionResponse{
			UID:     review.Request.UID,
			Allowed: true,
		}
		if err := validate(review.Request); err != nil {
			response.Allowed = false
			response.Result = &metav1.Status{
				Status:  metav1.StatusFailure,
				Code:    422,
				Reason:  metav1.StatusReasonInvalid,
				Message: err.Error(),
			}
		}

		if ctx.Err() != nil {
			admissionUnavailable(w)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).
			Encode(admissionv1.AdmissionReview{TypeMeta: review.TypeMeta, Response: response})
	})
}

func admissionUnavailable(w http.ResponseWriter) {
	w.Header().Set("Connection", "close")
	http.Error(w, "admission unavailable", http.StatusServiceUnavailable)
}

func validate(req *admissionv1.AdmissionRequest) error {
	if req.Namespace != Namespace ||
		req.SubResource != "" ||
		req.Resource != (metav1.GroupVersionResource{
			Group:    water.GroupVersion.Group,
			Version:  "v1",
			Resource: "registrations",
		}) ||
		req.Kind != (metav1.GroupVersionKind{
			Group:   water.GroupVersion.Group,
			Version: "v1",
			Kind:    "Registration",
		}) {
		return errors.New("invalid Registration target")
	}

	var obj struct {
		metav1.TypeMeta
		Metadata metav1.ObjectMeta         `json:"metadata"`
		Spec     water.RegistrationSpec    `json:"spec"`
		Status   *water.RegistrationStatus `json:"status"`
	}

	if err := json.Unmarshal(req.Object.Raw, &obj); err != nil ||
		obj.Kind != "Registration" ||
		obj.APIVersion != water.GroupVersion.String() ||
		obj.Metadata.Namespace != Namespace ||
		(req.Name != "" && req.Name != obj.Metadata.Name) ||
		len(validation.IsDNS1123Subdomain(obj.Metadata.Name)) != 0 ||
		obj.Metadata.GenerateName != "" ||
		len(obj.Metadata.OwnerReferences) != 0 ||
		len(obj.Metadata.Finalizers) != 0 ||
		len(obj.Metadata.Labels) != 0 ||
		len(obj.Metadata.Annotations) != 0 {
		return errors.New("invalid Registration object or metadata")
	}

	switch req.Operation {
	case admissionv1.Create:
		if obj.Status != nil {
			return errors.New("Registration status is server-owned")
		}

		_, err := identity.ParseCSR(obj.Spec.CSR)
		return err
	case admissionv1.Update:
		var old water.Registration
		if err := json.Unmarshal(req.OldObject.Raw, &old); err != nil ||
			old.UID != obj.Metadata.UID ||
			old.Spec.CSR != obj.Spec.CSR {
			return errors.New("Registration CSR is immutable")
		}

		return nil
	default:
		return errors.New("invalid Registration operation")
	}
}
