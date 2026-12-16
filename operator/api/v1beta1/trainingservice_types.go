/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1beta1

import (
	fwapi "github.com/opendatahub-io/odh-platform-utilities/framework/api"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ServiceResources configures the container resources of a service
// deployed by the operator (for example the training-service REST API).
type ServiceResources struct {
	Name string `json:"name"`

	Resources corev1.ResourceRequirements `json:"resources,omitempty"`
}

// ExposureType controls how the Training API REST surface is reachable.
type ExposureType string

const (
	// ExposureGateway publishes the API through the platform's shared Gateway.
	ExposureGateway ExposureType = "Gateway"
	// ExposureCluster permits only explicitly configured in-cluster callers.
	ExposureCluster ExposureType = "Cluster"
)

// TrainingServiceSpec defines the desired state of the TrainingService
// component: the operational configuration of the Training API service
// deployment owned by this operator.
//
// Note: the TrainingService CR is a configuration singleton. It does not
// represent a training job. Users submit training jobs through the
// Training API REST surface; the service fans out to the configured
// training backends (RayJob today, TrainJob in the future), which remain
// owned by their respective operators.
type TrainingServiceSpec struct {
	// appNamespace is the namespace where the Training API operand is
	// deployed. Defaults to APPLICATIONS_NAMESPACE, or "opendatahub" standalone.
	AppNamespace string `json:"appNamespace,omitempty"`

	// +optional
	FeatureGates map[string]bool `json:"featureGates,omitempty"`

	// Exposure selects the shared Gateway or in-cluster-only access.
	// +optional
	// +kubebuilder:validation:Enum=Gateway;Cluster
	// +kubebuilder:default=Gateway
	Exposure ExposureType `json:"exposure,omitempty"`

	// +optional
	// +listType=map
	// +listMapKey=name
	Service []ServiceResources `json:"service,omitempty"`
}

// Distribution identifies the successfully reconciled platform release.
type Distribution struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ResourceReference records only installation resources owned by this module.
// It never includes user training jobs, persistent volumes or model artifacts.
type ResourceReference struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace,omitempty"`
	Name       string `json:"name"`
}

// TrainingServiceStatus defines the observed state of the TrainingService
// component. It embeds the common platform status and release status so
// the operator integrates with the ODH platform reporting.
type TrainingServiceStatus struct {
	fwapi.Status                 `json:",inline"`
	fwapi.ComponentReleaseStatus `json:",inline"`
	// +optional
	Distribution *Distribution `json:"distribution,omitempty"`
	// Endpoint is the reconciled URL for the Training API.
	// +optional
	Endpoint string `json:"endpoint,omitempty"`
	// Inventory contains applied or pending installation resources for safe pruning.
	// +optional
	// +listType=atomic
	Inventory []ResourceReference `json:"inventory,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:validation:XValidation:rule="self.metadata.name == 'default-trainingservice'",message="TrainingService must be named 'default-trainingservice'"
// +kubebuilder:printcolumn:name="Ready",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="Reason",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].reason"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"

// TrainingService is the Schema for the trainingservices API. It is the
// operational singleton for the Training API component in RHOAI.
type TrainingService struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TrainingServiceSpec   `json:"spec,omitempty"`
	Status TrainingServiceStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TrainingServiceList contains a list of TrainingService.
type TrainingServiceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TrainingService `json:"items"`
}

var _ fwapi.PlatformObject = &TrainingService{}

func (t *TrainingService) GetStatus() *fwapi.Status {
	return &t.Status.Status
}

func (t *TrainingService) GetConditions() []fwapi.Condition {
	return t.Status.Conditions
}

func (t *TrainingService) SetConditions(conditions []fwapi.Condition) {
	t.Status.Conditions = append(t.Status.Conditions[:0:0], conditions...)
}

func (t *TrainingService) GetReleaseStatus() *[]fwapi.ComponentRelease {
	return &t.Status.Releases
}

func (t *TrainingService) SetReleaseStatus(status []fwapi.ComponentRelease) {
	t.Status.Releases = append(t.Status.Releases[:0:0], status...)
}
