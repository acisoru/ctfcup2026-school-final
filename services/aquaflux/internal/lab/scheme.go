package lab

import (
	"errors"

	authn "k8s.io/api/authentication/v1"
	authz "k8s.io/api/authorization/v1"
	core "k8s.io/api/core/v1"
	events "k8s.io/api/events/v1"
	rbac "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	legacy "aquaflux.ctfcup.kube/services/aquaflux/api/v1beta1"
)

var scheme = runtime.NewScheme()

func init() {
	utilruntime.Must(water.AddToScheme(scheme))
	utilruntime.Must(legacy.AddToScheme(scheme))
	utilruntime.Must(core.AddToScheme(scheme))
	utilruntime.Must(events.AddToScheme(scheme))
	utilruntime.Must(rbac.AddToScheme(scheme))
	utilruntime.Must(authz.AddToScheme(scheme))
	utilruntime.Must(authn.AddToScheme(scheme))
}

var decoder = serializer.NewCodecFactory(scheme, serializer.EnableStrict).UniversalDeserializer()

func decode(raw runtime.RawExtension, want schema.GroupVersionKind) (runtime.Object, error) {
	obj, gvk, err := decoder.Decode(raw.Raw, nil, nil)
	if err != nil || gvk == nil || *gvk != want {
		return nil, errors.New("invalid typed object")
	}

	return obj, nil
}

func mapper() meta.RESTMapper {
	m := meta.NewDefaultRESTMapper(
		[]schema.GroupVersion{
			water.GroupVersion,
			legacy.GroupVersion,
			core.SchemeGroupVersion,
			events.SchemeGroupVersion,
			rbac.SchemeGroupVersion,
			authz.SchemeGroupVersion,
		},
	)
	m.Add(core.SchemeGroupVersion.WithKind("Namespace"), meta.RESTScopeRoot)
	m.Add(core.SchemeGroupVersion.WithKind("ServiceAccount"), meta.RESTScopeNamespace)

	for kind, resource := range map[string]string{
		"WaterSample": "watersamples", "LabReport": "labreports", "Operator": "operators", "AccessProfile": "accessprofiles", "Registration": "registrations",
		"ReportExport": "reportexports", "ExportPermit": "exportpermits", "PlantTelemetry": "planttelemetries",
	} {
		scope := meta.RESTScopeNamespace
		if kind == "Operator" {
			scope = meta.RESTScopeRoot
		}

		m.AddSpecific(
			water.GroupVersion.WithKind(kind),
			water.GroupVersion.WithResource(resource),
			water.GroupVersion.WithResource(resource[:len(resource)-1]),
			scope,
		)
	}

	m.AddSpecific(
		legacy.GroupVersion.WithKind("LabReport"),
		legacy.GroupVersion.WithResource("labreports"),
		legacy.GroupVersion.WithResource("labreport"),
		meta.RESTScopeNamespace,
	)
	m.Add(events.SchemeGroupVersion.WithKind("Event"), meta.RESTScopeNamespace)
	m.Add(rbac.SchemeGroupVersion.WithKind("Role"), meta.RESTScopeNamespace)
	m.Add(rbac.SchemeGroupVersion.WithKind("ClusterRole"), meta.RESTScopeRoot)
	m.Add(rbac.SchemeGroupVersion.WithKind("RoleBinding"), meta.RESTScopeNamespace)
	m.Add(authz.SchemeGroupVersion.WithKind("SubjectAccessReview"), meta.RESTScopeRoot)
	return m
}
