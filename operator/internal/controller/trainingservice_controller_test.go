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
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	fwapi "github.com/opendatahub-io/odh-platform-utilities/framework/api"

	componentsv1alpha1 "github.com/opendatahub-io/training-service/operator/api/v1alpha1"
)

const asExpectedReason = "AsExpected"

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
	setCondition(ts, readyCondition, metav1.ConditionTrue, asExpectedReason, "second")
	conditions = ts.GetConditions()
	if len(conditions) != 1 {
		t.Fatalf("expected 1 condition after update, got %d", len(conditions))
	}
	if conditions[0].Status != metav1.ConditionTrue || conditions[0].Reason != asExpectedReason {
		t.Fatalf("expected updated condition, got %+v", conditions[0])
	}
}

func TestSetConditionTracksGenerationAndStatusTransitions(t *testing.T) {
	const waiting, notReady = "Waiting", "not ready"
	previous := metav1.NewTime(time.Unix(1, 0))
	for _, tc := range []struct {
		name            string
		generationDelta int64
		status          metav1.ConditionStatus
		reason          string
		message         string
	}{
		{"same condition and generation", 0, metav1.ConditionFalse, waiting, notReady},
		{"new generation only", -1, metav1.ConditionFalse, waiting, notReady},
		{"new reason and message", -1, metav1.ConditionFalse, "Retrying", "still not ready"},
		{"new status", -1, metav1.ConditionTrue, asExpectedReason, "ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := newTrainingService()
			unrelated := fwapi.Condition{Type: string(degradedCondition), Status: metav1.ConditionFalse}
			ts.SetConditions([]fwapi.Condition{
				{
					Type: string(readyCondition), Status: metav1.ConditionFalse, Reason: waiting,
					Message: notReady, ObservedGeneration: ts.Generation + tc.generationDelta,
					LastTransitionTime: previous,
				},
				unrelated,
			})
			before := ts.DeepCopy().GetConditions()

			setCondition(ts, readyCondition, tc.status, tc.reason, tc.message)

			conditions := ts.GetConditions()
			if len(conditions) != 2 || !reflect.DeepEqual(conditions[1], unrelated) {
				t.Fatalf("updating Ready changed unrelated conditions: %+v", conditions)
			}
			if tc.generationDelta == 0 && !reflect.DeepEqual(conditions, before) {
				t.Fatalf("matching condition and generation must be a no-op: %+v", conditions)
			}
			got := conditions[0]
			if got.ObservedGeneration != ts.Generation || got.Status != tc.status ||
				got.Reason != tc.reason || got.Message != tc.message {
				t.Fatalf("Ready does not reflect the current reconcile: %+v", got)
			}
			if tc.status == metav1.ConditionFalse && !got.LastTransitionTime.Equal(&previous) {
				t.Fatal("unchanged status must preserve its last transition time")
			}
			if tc.status == metav1.ConditionTrue && !previous.Before(&got.LastTransitionTime) {
				t.Fatal("a status change must advance its last transition time")
			}
		})
	}
}

func TestSetConditionRemovesStaleDuplicates(t *testing.T) {
	ts := newTrainingService()
	current := fwapi.Condition{
		Type: string(readyCondition), Status: metav1.ConditionTrue, Reason: asExpectedReason, Message: "ready",
		ObservedGeneration: ts.Generation, LastTransitionTime: metav1.NewTime(time.Unix(2, 0)),
	}
	stale := current
	stale.Status = metav1.ConditionFalse
	stale.ObservedGeneration--
	unrelated := fwapi.Condition{Type: string(degradedCondition), Status: metav1.ConditionFalse}
	ts.SetConditions([]fwapi.Condition{current, unrelated, stale})

	setCondition(ts, readyCondition, current.Status, current.Reason, current.Message)

	if got := ts.GetConditions(); !reflect.DeepEqual(got, []fwapi.Condition{current, unrelated}) {
		t.Fatalf("expected to keep the current and unrelated conditions only, got %+v", got)
	}
}

func TestReconcileMissingResource(t *testing.T) {
	r := newTestReconciler(t, interceptor.Funcs{})
	reconcileSuccessfully(t, r)
}

func TestReconcilePersistsFinalizerAndStatus(t *testing.T) {
	ts := newTrainingService()
	r := newTestReconciler(t, interceptor.Funcs{}, ts)
	reconcileSuccessfully(t, r)

	var got componentsv1alpha1.TrainingService
	key := client.ObjectKeyFromObject(ts)
	if err := r.Get(t.Context(), key, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Finalizers, []string{finalizerName}) {
		t.Fatalf("wrong finalizers after reconcile: %v", got.Finalizers)
	}
	want := map[string]string{
		string(readyCondition): "OperandDeploymentNotImplemented", string(degradedCondition): asExpectedReason,
	}
	if len(got.GetConditions()) != len(want) {
		t.Fatalf("wrong conditions after reconcile: %+v", got.GetConditions())
	}
	for _, condition := range got.GetConditions() {
		reason, ok := want[condition.Type]
		if !ok || condition.Status != metav1.ConditionFalse || condition.Reason != reason ||
			condition.ObservedGeneration != ts.Generation {
			t.Fatalf("wrong condition after reconcile: %+v", condition)
		}
		delete(want, condition.Type)
	}
}

func TestReconcileDeletionPreservesUnrelatedFinalizer(t *testing.T) {
	ts := newTrainingService()
	ts.Finalizers = []string{finalizerName, "example.com/other-cleanup"}
	now := metav1.Now()
	ts.DeletionTimestamp = &now
	r := newTestReconciler(t, interceptor.Funcs{}, ts)
	reconcileSuccessfully(t, r)

	var got componentsv1alpha1.TrainingService
	if err := r.Get(t.Context(), client.ObjectKeyFromObject(ts), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Finalizers, []string{"example.com/other-cleanup"}) {
		t.Fatalf("controller must only remove its own finalizer: %v", got.Finalizers)
	}
	if len(got.GetConditions()) != 0 {
		t.Fatalf("deletion must not report operand status: %+v", got.GetConditions())
	}
}

func TestReconcileDeploymentFailureReportsDegradedAndRetries(t *testing.T) {
	ts := newTrainingService()
	setCondition(ts, readyCondition, metav1.ConditionTrue, asExpectedReason, "previously ready")
	r := newTestReconciler(t, interceptor.Funcs{}, ts)
	deploy := func(context.Context, *componentsv1alpha1.TrainingService) error {
		return errors.New("private deployment details")
	}

	result, err := r.reconcile(t.Context(), reconcileRequest(), deploy)
	if err != nil || result != (ctrl.Result{RequeueAfter: requeueIntervalSca}) {
		t.Fatalf("expected a delayed retry after deployment failure, got %+v, %v", result, err)
	}
	var got componentsv1alpha1.TrainingService
	if err := r.Get(t.Context(), client.ObjectKeyFromObject(ts), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]metav1.ConditionStatus{
		string(readyCondition): metav1.ConditionFalse, string(degradedCondition): metav1.ConditionTrue,
	}
	for _, condition := range got.GetConditions() {
		status, ok := want[condition.Type]
		if !ok || condition.Status != status || condition.Reason != "OperandDeploymentFailed" ||
			condition.ObservedGeneration != ts.Generation ||
			condition.Message != "Training Service operand deployment failed. The operator will retry." {
			t.Fatalf("unexpected public condition: %+v", condition)
		}
		delete(want, condition.Type)
	}
	if len(want) != 0 {
		t.Fatalf("missing conditions after deployment failure: %v", want)
	}
}

func TestReconcileReturnsClientErrors(t *testing.T) {
	unavailable := errors.New("client unavailable")
	newResource := newTrainingService()
	deleting := newTrainingService()
	deleting.Finalizers = []string{finalizerName}
	now := metav1.Now()
	deleting.DeletionTimestamp = &now
	failUpdate := interceptor.Funcs{
		Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
			return unavailable
		},
	}
	for _, tc := range []struct {
		name        string
		object      *componentsv1alpha1.TrainingService
		hooks       interceptor.Funcs
		wantContext string
	}{
		{
			name: "client get",
			hooks: interceptor.Funcs{
				Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
					return unavailable
				},
			},
		},
		{name: "finalizer add failure", object: newResource, hooks: failUpdate, wantContext: "adding finalizer:"},
		{name: "finalizer remove failure", object: deleting, hooks: failUpdate, wantContext: "removing finalizer:"},
		{
			name:        "status write failure",
			object:      newResource,
			wantContext: "updating status:",
			hooks: interceptor.Funcs{
				SubResourceUpdate: func(
					_ context.Context, _ client.Client, name string, _ client.Object, _ ...client.SubResourceUpdateOption,
				) error {
					if name != "status" {
						return errors.New("expected a status subresource update")
					}
					return unavailable
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var objects []client.Object
			if tc.object != nil {
				objects = append(objects, tc.object.DeepCopy())
			}
			r := newTestReconciler(t, tc.hooks, objects...)
			_, err := r.Reconcile(t.Context(), reconcileRequest())
			if !errors.Is(err, unavailable) {
				t.Fatalf("expected the client error, got %v", err)
			}
			if tc.wantContext != "" && !strings.Contains(err.Error(), tc.wantContext) {
				t.Fatalf("expected error context %q, got %v", tc.wantContext, err)
			}
		})
	}
}

func newTrainingService() *componentsv1alpha1.TrainingService {
	return &componentsv1alpha1.TrainingService{
		ObjectMeta: metav1.ObjectMeta{Name: TrainingServiceInstanceName, Generation: 3},
	}
}

func newTestReconciler(t *testing.T, hooks interceptor.Funcs, objects ...client.Object) *TrainingServiceReconciler {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := componentsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return &TrainingServiceReconciler{
		Scheme: scheme,
		Client: fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(&componentsv1alpha1.TrainingService{}).
			WithObjects(objects...).
			WithInterceptorFuncs(hooks).
			Build(),
	}
}

func reconcileRequest() ctrl.Request {
	return ctrl.Request{NamespacedName: client.ObjectKey{Name: TrainingServiceInstanceName}}
}

func reconcileSuccessfully(t *testing.T, r *TrainingServiceReconciler) {
	t.Helper()
	result, err := r.Reconcile(t.Context(), reconcileRequest())
	if err != nil || result != (ctrl.Result{}) {
		t.Fatalf("expected successful reconcile without requeue, got %+v, %v", result, err)
	}
}
