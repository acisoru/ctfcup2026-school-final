package v1beta1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	aquav1 "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
)

type LabReportSpec struct {
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern="^[a-z0-9]([-a-z0-9]*[a-z0-9])?([.][a-z0-9]([-a-z0-9]*[a-z0-9])?)*$"
	SampleName        string `json:"sampleName"`
	ConfidentialNotes string `json:"confidentialNotes"`
	Submitted         bool   `json:"submitted"`
}

type LabReportStatus = aquav1.LabReportStatus

// +kubebuilder:object:root=true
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
