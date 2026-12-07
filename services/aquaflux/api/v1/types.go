package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

type RegistrationSpec struct {
	CSR string `json:"csr"`
}

type RegistrationStatus struct {
	OperatorRef string             `json:"operatorRef,omitempty"`
	Namespace   string             `json:"namespace,omitempty"`
	Certificate string             `json:"certificate,omitempty"`
	Endpoint    string             `json:"endpoint,omitempty"`
	Conditions  []metav1.Condition `json:"conditions,omitempty"`
}

type OperatorSpec struct {
	Username        string    `json:"username"`
	Namespace       string    `json:"namespace"`
	RegistrationUID types.UID `json:"registrationUID"`
}

type WaterSampleSpec struct {
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=14
	PH float64 `json:"ph"`
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1000
	Turbidity float64 `json:"turbidity"`
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=20
	Chlorine    float64     `json:"chlorine"`
	CollectedAt metav1.Time `json:"collectedAt"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Site string `json:"site"`
}

type WaterSampleStatus struct {
	MeasurementsLocked bool `json:"measurementsLocked,omitempty"`
}

type LabReportSpec struct {
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern="^[a-z0-9]([-a-z0-9]*[a-z0-9])?([.][a-z0-9]([-a-z0-9]*[a-z0-9])?)*$"
	SampleRef    string `json:"sampleRef"`
	PrivateNotes string `json:"privateNotes"`
	Submitted    bool   `json:"submitted"`
}

type ReportAcknowledgment struct {
	Actor string `json:"actor"`
	// +kubebuilder:validation:MaxLength=512
	Message        string      `json:"message,omitempty"`
	AcknowledgedAt metav1.Time `json:"acknowledgedAt"`
}

type LabReportStatus struct {
	// +kubebuilder:validation:Enum=Pending;Processing;Completed;Failed
	Phase          string             `json:"phase,omitempty"`
	SampleUID      types.UID          `json:"sampleUID,omitempty"`
	EventPublished bool               `json:"eventPublished,omitempty"`
	Measurements   map[string]float64 `json:"measurements,omitempty"`
	// +kubebuilder:validation:MaxItems=16
	Acknowledgments []ReportAcknowledgment `json:"acknowledgments,omitempty"`
	Conditions      []metav1.Condition     `json:"conditions,omitempty"`
}

type AccessProfileSpec struct {
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=8
	Rules []AccessProfileRule `json:"rules"`
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=8
	Subjects []AccessProfileSubject `json:"subjects"`
}

type AccessProfileRule struct {
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=1
	// +kubebuilder:validation:items:Enum=get
	Verbs []string `json:"verbs"`
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=1
	// +kubebuilder:validation:items:Enum=water.aquaflux.ctf
	// +required
	APIGroups []string `json:"apiGroups,omitempty"`
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=2
	// +kubebuilder:validation:items:Enum=labreports;watersamples
	// +required
	Resources []string `json:"resources,omitempty"`
	// +kubebuilder:validation:MaxItems=8
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern="^[a-z0-9]([-a-z0-9]*[a-z0-9])?([.][a-z0-9]([-a-z0-9]*[a-z0-9])?)*$"
	ResourceNames []string `json:"resourceNames,omitempty"`
	// +kubebuilder:validation:MaxItems=0
	NonResourceURLs []string `json:"nonResourceURLs,omitempty"`
}

type AccessProfileSubject struct {
	// +kubebuilder:validation:Enum=User
	Kind string `json:"kind"`
	// +kubebuilder:validation:Enum=rbac.authorization.k8s.io
	// +required
	APIGroup string `json:"apiGroup,omitempty"`
	// +kubebuilder:validation:MaxLength=41
	// +kubebuilder:validation:Pattern="^operator-[0-9a-f]{32}$"
	Name string `json:"name"`
	// +kubebuilder:validation:MaxLength=0
	Namespace string `json:"namespace,omitempty"`
}

type AccessProfileStatus struct {
	GeneratedRoleRef   string             `json:"generatedRoleRef,omitempty"`
	ObservedGeneration int64              `json:"observedGeneration,omitempty"`
	Conditions         []metav1.Condition `json:"conditions,omitempty"`
}

type ObjectReference struct {
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern="^[a-z0-9]([-a-z0-9]*[a-z0-9])?([.][a-z0-9]([-a-z0-9]*[a-z0-9])?)*$"
	Namespace string `json:"namespace"`
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern="^[a-z0-9]([-a-z0-9]*[a-z0-9])?([.][a-z0-9]([-a-z0-9]*[a-z0-9])?)*$"
	Name string `json:"name"`
}

type ReportExportSpec struct {
	SourceRef ObjectReference `json:"sourceRef"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=128
	RetryKey            string `json:"retryKey"`
	IncludeMeasurements bool   `json:"includeMeasurements"`
	Creator             string `json:"creator,omitempty"`
	// +kubebuilder:validation:MaxItems=64
	CreatorGroups []string `json:"creatorGroups,omitempty"`
}

type ReportExportStatus struct {
	Phase        string             `json:"phase,omitempty"`
	Result       string             `json:"result,omitempty"`
	Measurements map[string]float64 `json:"measurements,omitempty"`
	PrivateNotes string             `json:"privateNotes,omitempty"`
	Reason       string             `json:"reason,omitempty"`
	Conditions   []metav1.Condition `json:"conditions,omitempty"`
	// +kubebuilder:validation:Pattern=`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`
	CommitAttempt string `json:"commitAttempt,omitempty"`
}

type ExportPermitSpec struct {
	Principal             string      `json:"principal"`
	RequestUID            types.UID   `json:"requestUID"`
	RequestNamespace      string      `json:"requestNamespace"`
	RequestName           string      `json:"requestName"`
	RetryKey              string      `json:"retryKey"`
	SourceUID             types.UID   `json:"sourceUID"`
	SourceResourceVersion string      `json:"sourceResourceVersion"`
	SourceDigest          string      `json:"sourceDigest"`
	IncludeMeasurements   bool        `json:"includeMeasurements"`
	ExpiresAt             metav1.Time `json:"expiresAt"`
	ApprovalVersion       string      `json:"approvalVersion"`
}

type TelemetryMeasurements struct {
	PH        float64 `json:"ph"`
	Turbidity float64 `json:"turbidity"`
	Chlorine  float64 `json:"chlorine"`
}

type PlantTelemetrySpec struct {
	SampleCount int64                 `json:"sampleCount"`
	Averages    TelemetryMeasurements `json:"averages"`
	Minimums    TelemetryMeasurements `json:"minimums"`
	Maximums    TelemetryMeasurements `json:"maximums"`
	LastUpdated metav1.Time           `json:"lastUpdated"`
}

type PlantTelemetryStatus struct {
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
// +kubebuilder:subresource:status
type Registration struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              RegistrationSpec   `json:"spec"`
	Status            RegistrationStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type RegistrationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Registration `json:"items"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster
type Operator struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              OperatorSpec `json:"spec"`
}

// +kubebuilder:object:root=true
type OperatorList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Operator `json:"items"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
// +kubebuilder:subresource:status
type WaterSample struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              WaterSampleSpec   `json:"spec"`
	Status            WaterSampleStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type WaterSampleList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []WaterSample `json:"items"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
// +kubebuilder:subresource:status
type LabReport struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              LabReportSpec   `json:"spec"`
	Status            LabReportStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type LabReportList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []LabReport `json:"items"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
// +kubebuilder:subresource:status
type AccessProfile struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              AccessProfileSpec   `json:"spec"`
	Status            AccessProfileStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type AccessProfileList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AccessProfile `json:"items"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
// +kubebuilder:subresource:status
type ReportExport struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              ReportExportSpec   `json:"spec"`
	Status            ReportExportStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type ReportExportList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ReportExport `json:"items"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
// +kubebuilder:subresource:status
type ExportPermit struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              ExportPermitSpec `json:"spec"`
}

// +kubebuilder:object:root=true
type ExportPermitList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ExportPermit `json:"items"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
// +kubebuilder:subresource:status
type PlantTelemetry struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              PlantTelemetrySpec   `json:"spec"`
	Status            PlantTelemetryStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type PlantTelemetryList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []PlantTelemetry `json:"items"`
}
