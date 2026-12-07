package lab

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	admission "k8s.io/api/admission/v1"
	core "k8s.io/api/core/v1"
	rbac "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apivalidation "k8s.io/apimachinery/pkg/api/validation"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	legacy "aquaflux.ctfcup.kube/services/aquaflux/api/v1beta1"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/conversion"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/export"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/identity"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/policy"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/reconcile"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/webhook"
)

const (
	ValidatePath       = "/validate-resources"
	MutatePath         = "/mutate-resources"
	LabAccount         = identity.LabAccount
	AdmissionAccount   = "aquaflux-admission"
	CleanupProbe       = AdmissionAccount
	CleanupDenied      = "delete is outside generated policy cleanup"
	SystemNamespace    = export.SystemNamespace
	MissingSample      = "sample not found in the request namespace"
	maxAcknowledgments = 16
	maxMessageBytes    = 512
)

var kinds = map[string]string{
	"watersamples":   "WaterSample",
	"labreports":     "LabReport",
	"accessprofiles": "AccessProfile",
	"reportexports":  "ReportExport",
}

type review struct {
	*admission.AdmissionRequest
	current, previous client.Object
}

func Admission(reader client.Reader, mutate bool) http.Handler {
	return webhook.JSON(
		func(ctx context.Context, req *admission.AdmissionReview) (*admission.AdmissionReview, bool) {
			if req.APIVersion != admission.SchemeGroupVersion.String() ||
				req.Kind != "AdmissionReview" ||
				req.Response != nil ||
				req.Request == nil ||
				req.Request.UID == "" {
				return nil, false
			}

			response := &admission.AdmissionResponse{UID: req.Request.UID}

			out := &admission.AdmissionReview{TypeMeta: req.TypeMeta, Response: response}
			if !mutate && req.Request.Operation == admission.Delete &&
				(req.Request.UserInfo.Username == identity.PolicyCleanupUser ||
					req.Request.Name == CleanupProbe &&
						req.Request.DryRun != nil &&
						*req.Request.DryRun) {
				validateCleanupRequest(ctx, reader, req.Request, response)
				return out, true
			}

			if !mutate && req.Request.Resource.Group == rbac.GroupName {
				validateRBACRequest(ctx, reader, req.Request, response)
				return out, true
			}

			r, ok := parseRequest(req.Request)
			if !ok {
				deny(
					response,
					http.StatusBadRequest,
					metav1.StatusReasonBadRequest,
					"invalid resource admission request",
				)
				return out, true
			}

			response.Allowed = true

			switch {
			case r.SubResource == "status":
				r.status(ctx, reader, response, mutate)
			case mutate:
				switch o := r.current.(type) {
				case *water.LabReport:
					old, _ := r.previous.(*water.LabReport)
					stampReportRevision(response, old, o)
				case *water.ReportExport:
					if r.Operation != admission.Create {
						forbidden(response)
						break
					}

					spec := o.Spec
					spec.Creator, spec.CreatorGroups = r.UserInfo.Username, r.UserInfo.Groups
					patch(response, "/spec", spec)
				default:
					deny(
						response,
						http.StatusBadRequest,
						metav1.StatusReasonBadRequest,
						"unexpected mutation request",
					)
				}
			default:
				r.main(ctx, reader, response)
			}

			return out, true
		},
	)
}

func validateCleanupRequest(
	ctx context.Context,
	reader client.Reader,
	req *admission.AdmissionRequest,
	out *admission.AdmissionResponse,
) {
	deny(out, http.StatusForbidden, metav1.StatusReasonForbidden, CleanupDenied)

	if req.UserInfo.Username != identity.PolicyCleanupUser ||
		req.SubResource != "" ||
		req.Name == "" {
		return
	}

	var kind schema.GroupVersionKind

	switch req.Resource {
	case metav1.GroupVersionResource{
		Group:    core.GroupName,
		Version:  "v1",
		Resource: "namespaces",
	}:
		kind = core.SchemeGroupVersion.WithKind("Namespace")

	case metav1.GroupVersionResource{
		Group:    rbac.GroupName,
		Version:  "v1",
		Resource: "clusterroles",
	}:
		kind = rbac.SchemeGroupVersion.WithKind("ClusterRole")

	case metav1.GroupVersionResource{
		Group:    rbac.GroupName,
		Version:  "v1",
		Resource: "rolebindings",
	}:
		kind = rbac.SchemeGroupVersion.WithKind("RoleBinding")

	case metav1.GroupVersionResource{
		Group:    water.GroupVersion.Group,
		Version:  "v1",
		Resource: "accessprofiles",
	}:
		kind = water.GroupVersion.WithKind("AccessProfile")

	default:
		return
	}

	if req.Kind != (metav1.GroupVersionKind{Group: kind.Group, Version: kind.Version, Kind: kind.Kind}) {
		return
	}

	old, err := decode(req.OldObject, kind)
	if err != nil {
		return
	}

	o := old.(client.Object)

	namespace := o.GetNamespace()
	if _, ok := o.(*core.Namespace); ok {
		namespace = o.GetName()
	}

	if o.GetName() != req.Name || namespace != req.Namespace {
		return
	}

	var options metav1.DeleteOptions
	if json.Unmarshal(req.Options.Raw, &options) != nil ||
		options.Preconditions == nil ||
		options.Preconditions.UID == nil ||
		*options.Preconditions.UID != o.GetUID() ||
		options.Preconditions.ResourceVersion == nil ||
		*options.Preconditions.ResourceVersion != o.GetResourceVersion() ||
		options.OrphanDependents != nil ||
		options.PropagationPolicy != nil &&
			*options.PropagationPolicy != metav1.DeletePropagationBackground {
		return
	}

	if ok, err := policy.AllowCleanupDelete(ctx, reader, o); err == nil && ok {
		out.Allowed, out.Result = true, nil
	}
}

func validateRBACRequest(
	ctx context.Context,
	reader client.Reader,
	req *admission.AdmissionRequest,
	out *admission.AdmissionResponse,
) {
	kind := ""

	switch req.Resource.Resource {
	case "clusterroles":
		if req.Namespace == "" {
			kind = "ClusterRole"
		}

	case "rolebindings":
		if policy.TenantNamespace(req.Namespace) {
			kind = "RoleBinding"
		}
	}

	gv := rbac.SchemeGroupVersion
	if kind == "" || req.Resource.Version != gv.Version || req.SubResource != "" ||
		req.Name == "" ||
		req.Kind != (metav1.GroupVersionKind{Group: gv.Group, Version: gv.Version, Kind: kind}) {
		forbidden(out)
		return
	}

	object := func(raw runtime.RawExtension) client.Object {
		o, err := decode(raw, gv.WithKind(kind))
		if err != nil {
			return nil
		}

		live, ok := o.(client.Object)
		if !ok || live.GetNamespace() != req.Namespace || live.GetName() != req.Name {
			return nil
		}

		return live
	}

	var next, old client.Object
	if req.Operation != admission.Delete {
		next = object(req.Object)
		if next == nil {
			forbidden(out)
			return
		}
	}

	if req.Operation != admission.Create {
		old = object(req.OldObject)
		if old == nil {
			forbidden(out)
			return
		}
	}

	switch req.Operation {
	case admission.Create, admission.Update, admission.Delete:
		if err := policy.ValidateRBAC(ctx, reader, req.UserInfo.Username, next, old); err == nil {
			out.Allowed = true
			return
		}
	}

	deny(out, http.StatusForbidden, metav1.StatusReasonForbidden, policy.OutsideRBACScope)
}

func parseRequest(req *admission.AdmissionRequest) (review, bool) {
	r := review{AdmissionRequest: req}
	kind, ok := kinds[req.Resource.Resource]
	gv := schema.GroupVersion{
		Group:   req.Resource.Group,
		Version: req.Resource.Version,
	}

	want := gv.WithKind(kind)
	if !ok || (gv != water.GroupVersion && !(kind == "LabReport" && gv == legacy.GroupVersion)) ||
		req.Kind != (metav1.GroupVersionKind{
			Group:   gv.Group,
			Version: gv.Version,
			Kind:    kind,
		}) ||
		(req.RequestKind != nil && *req.RequestKind != req.Kind) ||
		(req.RequestResource != nil && *req.RequestResource != req.Resource) ||
		(req.RequestSubResource != "" && req.RequestSubResource != req.SubResource) ||
		(req.Operation != admission.Create && req.Operation != admission.Update) ||
		(req.SubResource != "" && (req.SubResource != "status" || req.Operation != admission.Update)) ||
		len(validation.IsDNS1123Label(req.Namespace)) != 0 ||
		req.UserInfo.Username == "" ||
		req.UserInfo.Username == "system:anonymous" ||
		len(req.UserInfo.Username) > 253 {
		return r, false
	}

	object := func(raw runtime.RawExtension) client.Object {
		obj, err := decode(raw, want)
		if err != nil {
			return nil
		}

		o, ok := obj.(client.Object)
		if !ok || o.GetNamespace() != req.Namespace || (req.Name != "" && o.GetName() != req.Name) {
			return nil
		}

		name := o.GetName()
		if name == "" && req.Name == "" && req.Operation == admission.Create {
			if o.GetGenerateName() == "" ||
				len(apivalidation.NameIsDNSSubdomain(o.GetGenerateName(), true)) != 0 {
				return nil
			}
		} else if len(validation.IsDNS1123Subdomain(name)) != 0 {
			return nil
		}

		if report, ok := o.(*legacy.LabReport); ok {
			return conversion.ToCurrent(report)
		}

		return o
	}

	r.current = object(req.Object)
	if r.current == nil {
		return r, false
	}

	if req.Operation == admission.Create {
		return r, len(req.OldObject.Raw) == 0 || string(req.OldObject.Raw) == "null"
	}

	if req.Name == "" {
		return r, false
	}

	r.previous = object(req.OldObject)
	return r, r.previous != nil && r.previous.GetUID() != "" &&
		r.previous.GetUID() == r.current.GetUID()
}

func deny(out *admission.AdmissionResponse, code int, reason metav1.StatusReason, message string) {
	out.Allowed = false
	out.Result = &metav1.Status{
		Status:  metav1.StatusFailure,
		Code:    int32(code),
		Reason:  reason,
		Message: message,
	}
}

func invalid(out *admission.AdmissionResponse, message string) {
	deny(out, http.StatusUnprocessableEntity, metav1.StatusReasonInvalid, message)
}

func forbidden(out *admission.AdmissionResponse) {
	deny(
		out,
		http.StatusForbidden,
		metav1.StatusReasonForbidden,
		"write targets controller-owned fields",
	)
}

func patch(out *admission.AdmissionResponse, path string, value any) {
	type operation struct {
		Op    string `json:"op"`
		Path  string `json:"path"`
		Value any    `json:"value"`
	}

	data, err := json.Marshal([]operation{{"add", path, value}})
	if err != nil {
		deny(
			out,
			http.StatusInternalServerError,
			metav1.StatusReasonInternalError,
			"cannot prepare mutation",
		)
		return
	}

	kind := admission.PatchTypeJSONPatch
	out.PatchType, out.Patch = &kind, data
}

func (r review) main(ctx context.Context, reader client.Reader, out *admission.AdmissionResponse) {
	switch o := r.current.(type) {
	case *water.WaterSample:
		if _, ok := reconcile.Measurements(
			o.Spec,
		); !ok || o.Spec.CollectedAt.IsZero() || o.Spec.Site == "" ||
			len([]rune(o.Spec.Site)) > 253 {
			invalid(out, "invalid sample measurements, collection time or site")
			return
		}

		old, _ := r.previous.(*water.WaterSample)
		if old == nil && o.Status != (water.WaterSampleStatus{}) ||
			old != nil && old.Status != o.Status {
			forbidden(out)
		} else if old != nil && old.Status.MeasurementsLocked &&
			(old.Spec.PH != o.Spec.PH || old.Spec.Turbidity != o.Spec.Turbidity || old.Spec.Chlorine != o.Spec.Chlorine) {
			invalid(out, "measurements are locked for processing")
		}
	case *water.LabReport:
		old, _ := r.previous.(*water.LabReport)
		if !validReportRevision(old, o) {
			forbidden(out)
			return
		}

		if (old == nil && !equality.Semantic.DeepEqual(o.Status, water.LabReportStatus{})) ||
			(old != nil && !equality.Semantic.DeepEqual(old.Status, o.Status)) {
			forbidden(out)
			return
		}

		if old != nil && old.Spec.Submitted && old.Spec != o.Spec {
			invalid(out, "submitted report spec is immutable")
			return
		}

		if len(validation.IsDNS1123Subdomain(o.Spec.SampleRef)) != 0 {
			invalid(out, "invalid sample name")
			return
		}

		if old == nil || old.Spec.SampleRef != o.Spec.SampleRef ||
			!old.Spec.Submitted && o.Spec.Submitted {
			var sample water.WaterSample

			err := reader.Get(
				ctx,
				client.ObjectKey{Namespace: r.Namespace, Name: o.Spec.SampleRef},
				&sample,
			)
			if lookup(out, err, MissingSample) &&
				(sample.Namespace != r.Namespace || sample.Name != o.Spec.SampleRef || sample.UID == "" || sample.DeletionTimestamp != nil) {
				deny(out, http.StatusNotFound, metav1.StatusReasonNotFound, MissingSample)
			}
		}
	case *water.AccessProfile:
		old, _ := r.previous.(*water.AccessProfile)
		if (old == nil && !equality.Semantic.DeepEqual(o.Status, water.AccessProfileStatus{})) ||
			(old != nil && !equality.Semantic.DeepEqual(old.Status, o.Status)) {
			forbidden(out)
			return
		}

		r.profile(ctx, reader, out, o, old)
	case *water.ReportExport:
		old, _ := r.previous.(*water.ReportExport)
		if (old == nil && !equality.Semantic.DeepEqual(o.Status, water.ReportExportStatus{})) ||
			(old != nil && !equality.Semantic.DeepEqual(old.Status, o.Status)) {
			forbidden(out)
			return
		}

		if old != nil && !export.SameSpec(old.Spec, o.Spec) {
			invalid(out, "export spec is immutable")
		} else if (old == nil && !export.ValidCreator(o.Spec, r.UserInfo.Username, r.UserInfo.Groups)) || len(validation.IsDNS1123Label(o.Spec.SourceRef.Namespace)) != 0 ||
			len(
				validation.IsDNS1123Subdomain(o.Spec.SourceRef.Name),
			) != 0 || strings.TrimSpace(o.Spec.RetryKey) == "" || len(o.Spec.RetryKey) > 128 {
			invalid(out, "invalid export source, retry key or creator")
		}
	}
}

func reportSnapshotChanged(old, next *water.LabReport) bool {
	revision := export.SourceRevisionAnnotation
	oldAnnotations, nextAnnotations := maps.Clone(old.Annotations), maps.Clone(next.Annotations)
	delete(oldAnnotations, revision)
	delete(nextAnnotations, revision)
	return old.Spec != next.Spec || !maps.Equal(old.Labels, next.Labels) ||
		!maps.Equal(
			oldAnnotations,
			nextAnnotations,
		) || !slices.Equal(old.Finalizers, next.Finalizers) ||
		!equality.Semantic.DeepEqual(old.OwnerReferences, next.OwnerReferences)
}

func stampReportRevision(out *admission.AdmissionResponse, old, next *water.LabReport) {
	key := export.SourceRevisionAnnotation

	var revision string
	if old != nil && !reportSnapshotChanged(old, next) {
		revision = old.Annotations[key]
	}

	if !export.ValidRevision(revision) {
		revision = uuid.NewString()
	}

	if next.Annotations[key] == revision {
		return
	}

	annotations := maps.Clone(next.Annotations)
	if annotations == nil {
		annotations = make(map[string]string, 1)
	}

	annotations[key] = revision
	patch(out, "/metadata/annotations", annotations)
}

func validReportRevision(old, next *water.LabReport) bool {
	key := export.SourceRevisionAnnotation

	revision := next.Annotations[key]
	if !export.ValidRevision(revision) {
		return false
	}

	if old == nil || !export.ValidRevision(old.Annotations[key]) {
		return true
	}

	return (revision != old.Annotations[key]) == reportSnapshotChanged(old, next)
}

func lookup(out *admission.AdmissionResponse, err error, notFound string) bool {
	if err == nil {
		return true
	}

	if apierrors.IsNotFound(err) {
		deny(out, http.StatusNotFound, metav1.StatusReasonNotFound, notFound)
	} else {
		deny(
			out,
			http.StatusServiceUnavailable,
			metav1.StatusReasonServiceUnavailable,
			"resource lookup unavailable",
		)
	}

	return false
}

func (r review) profile(
	ctx context.Context,
	reader client.Reader,
	out *admission.AdmissionResponse,
	o, old *water.AccessProfile,
) {
	cleaner := r.UserInfo.Username == identity.PolicyCleanupUser
	if cleaner || isServiceAccount(r.UserInfo.Username, r.Namespace, identity.PolicyAccount) {
		if old == nil || !policy.TenantNamespace(r.Namespace) ||
			!equality.Semantic.DeepEqual(o.Spec, old.Spec) {
			forbidden(out)
			return
		}

		currentMeta, oldMeta := o.ObjectMeta, old.ObjectMeta
		currentMeta.Finalizers, oldMeta.Finalizers = nil, nil
		add := old.DeletionTimestamp == nil && !slices.Contains(old.Finalizers, policy.Finalizer) &&
			slices.Equal(o.Finalizers, append(slices.Clone(old.Finalizers), policy.Finalizer))

		remove := old.DeletionTimestamp != nil &&
			slices.Contains(old.Finalizers, policy.Finalizer) &&
			slices.Equal(o.Finalizers, policy.WithoutFinalizer(old.Finalizers))
		if !sameStatusMetadata(&currentMeta, &oldMeta) || (!add && !remove) || cleaner && !remove {
			forbidden(out)
			return
		}

		if cleaner {
			if draining, err := policy.DrainingNamespace(
				ctx,
				reader,
				r.Namespace,
			); err != nil ||
				!draining {
				forbidden(out)
				return
			}
		}

		if remove {
			if gone, err := policy.GeneratedChildrenGone(ctx, reader, old); err != nil || !gone {
				forbidden(out)
			}
		}

		return
	}

	countFinalizer := func(finalizers []string) int {
		return len(finalizers) - len(policy.WithoutFinalizer(finalizers))
	}

	var previous []string
	if old != nil {
		previous = old.Finalizers
	}

	if countFinalizer(o.Finalizers) != countFinalizer(previous) {
		forbidden(out)
		return
	}

	if old != nil && old.DeletionTimestamp != nil && equality.Semantic.DeepEqual(o.Spec, old.Spec) {
		currentMeta, oldMeta := o.ObjectMeta, old.ObjectMeta

		currentMeta.Finalizers, oldMeta.Finalizers = nil, nil
		if sameStatusMetadata(&currentMeta, &oldMeta) {
			return
		}
	}

	if !slices.Equal(o.Finalizers, previous) {
		forbidden(out)
		return
	}

	_, subjects, err := policy.Compile(r.Namespace, o.Spec)
	if err != nil {
		invalid(out, err.Error())
		return
	}

	ok, err := policy.Enrolled(ctx, reader, r.Namespace, subjects)
	if err != nil {
		deny(
			out,
			http.StatusServiceUnavailable,
			metav1.StatusReasonServiceUnavailable,
			"resource lookup unavailable",
		)
	} else if !ok {
		deny(out, http.StatusNotFound, metav1.StatusReasonNotFound, policy.NotEnrolled)
	}
}

func isServiceAccount(username, ns, name string) bool {
	return username == "system:serviceaccount:"+ns+":"+name
}

func (r review) status(
	ctx context.Context,
	reader client.Reader,
	out *admission.AdmissionResponse,
	mutate bool,
) {
	localLab := isServiceAccount(r.UserInfo.Username, r.Namespace, LabAccount)
	switch o := r.current.(type) {
	case *water.WaterSample:
		old := r.previous.(*water.WaterSample)
		if mutate || !localLab || !sameStatusMetadata(&o.ObjectMeta, &old.ObjectMeta) ||
			!equality.Semantic.DeepEqual(old.Spec, o.Spec) ||
			!o.Status.MeasurementsLocked {
			forbidden(out)
		}
	case *water.AccessProfile:
		old := r.previous.(*water.AccessProfile)
		if mutate || !policy.TenantNamespace(r.Namespace) ||
			!isServiceAccount(r.UserInfo.Username, r.Namespace, identity.PolicyAccount) ||
			!sameStatusMetadata(&o.ObjectMeta, &old.ObjectMeta) ||
			!equality.Semantic.DeepEqual(old.Spec, o.Spec) {
			forbidden(out)
		}
	case *water.ReportExport:
		old := r.previous.(*water.ReportExport)
		if mutate || !sameStatusMetadata(&o.ObjectMeta, &old.ObjectMeta) ||
			!export.SameSpec(old.Spec, o.Spec) ||
			!export.StatusAllowed(r.UserInfo.Username, old, o) {
			forbidden(out)
			return
		}

		if o.Status.Phase == "Completed" {
			cause, err := export.CheckPublication(ctx, reader, o)
			if err != nil {
				deny(
					out,
					http.StatusServiceUnavailable,
					metav1.StatusReasonServiceUnavailable,
					"export publication check unavailable",
				)
			} else if cause != "" {
				deny(
					out,
					http.StatusForbidden,
					metav1.StatusReasonForbidden,
					"export publication rejected",
				)
				out.Result.Details = &metav1.StatusDetails{
					Causes: []metav1.StatusCause{{Type: cause}},
				}
			}
		}
	case *water.LabReport:
		old := r.previous.(*water.LabReport)
		if !sameStatusMetadata(&o.ObjectMeta, &old.ObjectMeta) || old.Spec != o.Spec {
			forbidden(out)
			return
		}

		if localLab {
			if !equality.Semantic.DeepEqual(o.Status.Acknowledgments, old.Status.Acknowledgments) ||
				!reconcile.ValidTransition(old, o) {
				forbidden(out)
			}

			return
		}

		next, before := o.Status.Acknowledgments, old.Status.Acknowledgments

		o.Status.Acknowledgments, old.Status.Acknowledgments = nil, nil
		if !equality.Semantic.DeepEqual(o.Status, old.Status) {
			forbidden(out)
			return
		}

		if len(next) != len(before)+1 || len(next) > maxAcknowledgments ||
			!equality.Semantic.DeepEqual(next[:len(before)], before) {
			invalid(out, "append exactly one acknowledgment without changing existing entries")
			return
		}

		for _, ack := range before {
			if ack.Actor == r.UserInfo.Username {
				invalid(out, "actor has already acknowledged this report")
				return
			}
		}

		entry := &next[len(before)]
		if len(entry.Message) > maxMessageBytes {
			invalid(out, "acknowledgment message is too long")
			return
		}

		if mutate {
			entry.Actor, entry.AcknowledgedAt = r.UserInfo.Username, metav1.Now()

			patch(out, "/status/acknowledgments", next)
		} else if entry.Actor != r.UserInfo.Username || entry.AcknowledgedAt.IsZero() {
			invalid(out, "acknowledgment was not normalized")
		}
	}
}

func sameStatusMetadata(a, b *metav1.ObjectMeta) bool {
	left, right := *a, *b
	left.ResourceVersion, right.ResourceVersion = "", ""
	left.ManagedFields, right.ManagedFields = nil, nil
	return equality.Semantic.DeepEqual(left, right)
}
