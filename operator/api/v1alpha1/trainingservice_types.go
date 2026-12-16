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

package v1alpha1

import (
	fwapi "github.com/opendatahub-io/odh-platform-utilities/framework/api"
	v1beta1 "github.com/opendatahub-io/training-service/operator/api/v1beta1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Legacy API aliases share the beta wire schema for None conversion.
type TrainingServiceSpec = v1beta1.TrainingServiceSpec
type TrainingServiceStatus = v1beta1.TrainingServiceStatus
type ServiceResources = v1beta1.ServiceResources
type ExposureType = v1beta1.ExposureType

const (
	ExposureGateway = v1beta1.ExposureGateway
	ExposureCluster = v1beta1.ExposureCluster
)

// +kubebuilder:object:root=true
// +kubebuilder:deprecatedversion:warning="TrainingService v1alpha1 is deprecated; use v1beta1"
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
