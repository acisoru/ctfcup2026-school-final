// +kubebuilder:object:generate=true
// +groupName=water.aquaflux.ctf
package v1

import (
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/scheme"
)

var (
	GroupVersion  = schema.GroupVersion{Group: "water.aquaflux.ctf", Version: "v1"}
	SchemeBuilder = &scheme.Builder{GroupVersion: GroupVersion}
	AddToScheme   = SchemeBuilder.AddToScheme
)

func init() {
	SchemeBuilder.Register(
		&Registration{}, &RegistrationList{},
		&Operator{}, &OperatorList{},
		&WaterSample{}, &WaterSampleList{},
		&LabReport{}, &LabReportList{},
		&AccessProfile{}, &AccessProfileList{},
		&ReportExport{}, &ReportExportList{},
		&ExportPermit{}, &ExportPermitList{},
		&PlantTelemetry{}, &PlantTelemetryList{},
	)
}
