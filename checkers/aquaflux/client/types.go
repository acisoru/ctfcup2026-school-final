package client

import "time"

const (
	Group               = "water.aquaflux.ctf"
	V1                  = Group + "/v1"
	V1Beta1             = Group + "/v1beta1"
	EnrollmentNamespace = "aquaflux-enrollment"
	PublicNamespace     = "aquaflux-public"
)

type Metadata struct {
	Name            string `json:"name"`
	Namespace       string `json:"namespace,omitempty"`
	UID             string `json:"uid,omitempty"`
	ResourceVersion string `json:"resourceVersion,omitempty"`
}

type Object[Spec, Status any] struct {
	APIVersion string   `json:"apiVersion"`
	Kind       string   `json:"kind"`
	Metadata   Metadata `json:"metadata"`
	Spec       Spec     `json:"spec"`
	Status     *Status  `json:"status,omitempty"`
}

type Condition struct {
	Type   string `json:"type"`
	Status string `json:"status"`
}

type RegistrationSpec struct {
	CSR string `json:"csr"`
}

type RegistrationStatus struct {
	OperatorRef string      `json:"operatorRef,omitempty"`
	Namespace   string      `json:"namespace,omitempty"`
	Certificate string      `json:"certificate,omitempty"`
	Endpoint    string      `json:"endpoint,omitempty"`
	Conditions  []Condition `json:"conditions,omitempty"`
}

type OperatorSpec struct {
	Username        string `json:"username"`
	Namespace       string `json:"namespace"`
	RegistrationUID string `json:"registrationUID"`
}

type WaterSampleSpec struct {
	PH          float64   `json:"ph"`
	Turbidity   float64   `json:"turbidity"`
	Chlorine    float64   `json:"chlorine"`
	CollectedAt time.Time `json:"collectedAt"`
	Site        string    `json:"site"`
}

type LabReportSpec struct {
	SampleRef    string  `json:"sampleRef"`
	PrivateNotes *string `json:"privateNotes"`
	Submitted    bool    `json:"submitted"`
}

type LegacyLabReportSpec struct {
	SampleName        string  `json:"sampleName"`
	ConfidentialNotes *string `json:"confidentialNotes"`
	Submitted         bool    `json:"submitted"`
}

type ReportAcknowledgment struct {
	Actor          string     `json:"actor,omitempty"`
	Message        string     `json:"message,omitempty"`
	AcknowledgedAt *time.Time `json:"acknowledgedAt,omitempty"`
}

type LabReportStatus struct {
	Phase           string                 `json:"phase,omitempty"`
	Measurements    map[string]*float64    `json:"measurements,omitempty"`
	Acknowledgments []ReportAcknowledgment `json:"acknowledgments,omitempty"`
	Conditions      []Condition            `json:"conditions,omitempty"`
}

type PolicyRule struct {
	Verbs     []string `json:"verbs"`
	APIGroups []string `json:"apiGroups"`
	Resources []string `json:"resources"`
}

type Subject struct {
	Kind     string `json:"kind"`
	APIGroup string `json:"apiGroup"`
	Name     string `json:"name"`
}

type AccessProfileSpec struct {
	Rules    []PolicyRule `json:"rules"`
	Subjects []Subject    `json:"subjects"`
}

type AccessProfileStatus struct {
	GeneratedRoleRef string      `json:"generatedRoleRef,omitempty"`
	Conditions       []Condition `json:"conditions,omitempty"`
}

type ObjectReference struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

type ReportExportSpec struct {
	SourceRef           ObjectReference `json:"sourceRef"`
	RetryKey            string          `json:"retryKey"`
	IncludeMeasurements bool            `json:"includeMeasurements"`
	Creator             string          `json:"creator,omitempty"`
}

type ReportExportStatus struct {
	Phase        string              `json:"phase,omitempty"`
	Result       string              `json:"result,omitempty"`
	Measurements map[string]*float64 `json:"measurements,omitempty"`
	Reason       string              `json:"reason,omitempty"`
	Conditions   []Condition         `json:"conditions,omitempty"`
}

type TelemetryMeasurements struct {
	PH        *float64 `json:"ph"`
	Turbidity *float64 `json:"turbidity"`
	Chlorine  *float64 `json:"chlorine"`
}

type PlantTelemetrySpec struct {
	SampleCount int64                 `json:"sampleCount"`
	Averages    TelemetryMeasurements `json:"averages"`
	Minimums    TelemetryMeasurements `json:"minimums"`
	Maximums    TelemetryMeasurements `json:"maximums"`
	LastUpdated time.Time             `json:"lastUpdated"`
}

type PlantTelemetryStatus struct {
	Conditions []Condition `json:"conditions,omitempty"`
}

type Registration = Object[RegistrationSpec, RegistrationStatus]
type Operator = Object[OperatorSpec, struct{}]
type WaterSample = Object[WaterSampleSpec, struct{}]
type LabReport = Object[LabReportSpec, LabReportStatus]
type LegacyLabReport = Object[LegacyLabReportSpec, LabReportStatus]
type AccessProfile = Object[AccessProfileSpec, AccessProfileStatus]
type ReportExport = Object[ReportExportSpec, ReportExportStatus]
type PlantTelemetry = Object[PlantTelemetrySpec, PlantTelemetryStatus]

type objectList[T any] struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Items      []T    `json:"items"`
}

type event struct {
	InvolvedObject struct {
		ObjectReference
		Kind string `json:"kind"`
		UID  string `json:"uid"`
	} `json:"involvedObject"`
	Reason string `json:"reason"`
	Type   string `json:"type"`
}

type Credentials struct {
	Username    string `json:"username"`
	Namespace   string `json:"namespace"`
	PrivateKey  string `json:"privateKey"`
	Certificate string `json:"certificate"`
}

type State struct {
	Credentials Credentials     `json:"credentials"`
	Report      ObjectReference `json:"report"`
	Token       string          `json:"token"`
}
