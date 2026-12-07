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

package controller

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	fwapi "github.com/opendatahub-io/odh-platform-utilities/framework/api"

	componentsv1alpha1 "github.com/opendatahub-io/training-service/operator/api/v1alpha1"
)

func TestAddRemoveFinalizer(t *testing.T) {
	ts := &componentsv1alpha1.TrainingService{
		ObjectMeta: metav1.ObjectMeta{Name: TrainingServiceInstanceName},
	}

	if !addFinalizer(ts) {
		t.Fatal("expected finalizer to be added on empty finalizers")
	}
	if len(ts.Finalizers) != 1 || ts.Finalizers[0] != finalizerName {
		t.Fatalf("unexpected finalizers: %v", ts.Finalizers)
	}
	if addFinalizer(ts) {
		t.Fatal("expected finalizer not to be added twice")
	}
	if !removeFinalizer(ts) {
		t.Fatal("expected finalizer to be removed")
	}
	if len(ts.Finalizers) != 0 {
		t.Fatalf("expected empty finalizers, got %v", ts.Finalizers)
	}
	if removeFinalizer(ts) {
		t.Fatal("expected no-op when finalizer absent")
	}
}

func TestSetCondition(t *testing.T) {
	ts := &componentsv1alpha1.TrainingService{
		ObjectMeta: metav1.ObjectMeta{Name: TrainingServiceInstanceName},
	}

	setCondition(ts, readyCondition, metav1.ConditionFalse, "OperandDeploymentNotImplemented", "first")
	conditions := ts.GetConditions()
	if len(conditions) != 1 {
		t.Fatalf("expected 1 condition, got %d", len(conditions))
	}
	c := conditions[0]
	if c.Type != string(fwapi.ConditionTypeReady) || c.Status != metav1.ConditionFalse || c.Reason != "OperandDeploymentNotImplemented" {
		t.Fatalf("unexpected condition: %+v", c)
	}

	// Same state: no duplicate.
	setCondition(ts, readyCondition, metav1.ConditionFalse, "OperandDeploymentNotImplemented", "first")
	if len(ts.GetConditions()) != 1 {
		t.Fatalf("expected condition not to be duplicated, got %d", len(ts.GetConditions()))
	}

	// Changed state: updated in place.
	setCondition(ts, readyCondition, metav1.ConditionTrue, "AsExpected", "second")
	conditions = ts.GetConditions()
	if len(conditions) != 1 {
		t.Fatalf("expected 1 condition after update, got %d", len(conditions))
	}
	if conditions[0].Status != metav1.ConditionTrue || conditions[0].Reason != "AsExpected" {
		t.Fatalf("expected updated condition, got %+v", conditions[0])
	}
}
