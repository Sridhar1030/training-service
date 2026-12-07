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
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	fwapi "github.com/opendatahub-io/odh-platform-utilities/framework/api"

	componentsv1alpha1 "github.com/opendatahub-io/training-service/operator/api/v1alpha1"
)

const (
	// TrainingServiceInstanceName is the only permitted instance name,
	// enforced by CRD validation. The platform operator owns this CR.
	TrainingServiceInstanceName = "default-trainingservice"

	trainingServicePartOf = "training-service"
	defaultNamespace      = "opendatahub"

	finalizerName = "components.platform.opendatahub.io/trainingservice-cleanup"

	readyCondition     = fwapi.ConditionTypeReady
	degradedCondition  = fwapi.ConditionTypeDegraded
	requeueIntervalSca = 30 * time.Second
)

// TrainingServiceReconciler reconciles a TrainingService object.
type TrainingServiceReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=components.platform.opendatahub.io,resources=trainingservices,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=components.platform.opendatahub.io,resources=trainingservices/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=components.platform.opendatahub.io,resources=trainingservices/finalizers,verbs=update

// SetupWithManager registers the reconciler with the manager.
func (r *TrainingServiceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&componentsv1alpha1.TrainingService{}).
		Named("trainingservice").
		Complete(r)
}

// Reconcile drives the TrainingService component towards its desired
// state. The operand deployment (training-service REST API, service,
// route and RBAC) is rendered from the manifests shipped with the
// operator image and applied into spec.appNamespace.
//
// SCAFFOLD NOTE: operand deployment is not implemented yet. Until it is,
// the reconciler reports Ready=False / Degraded=False with
// OperandDeploymentNotImplemented so the platform status surface stays
// truthful. The implementation lives in deployOperand below.
func (r *TrainingServiceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("trainingservice", req.NamespacedName)

	var ts componentsv1alpha1.TrainingService
	if err := r.Get(ctx, req.NamespacedName, &ts); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// Deletion: run operand cleanup before releasing the finalizer.
	if !ts.DeletionTimestamp.IsZero() {
		if err := r.cleanupOperand(ctx, &ts); err != nil {
			return ctrl.Result{}, fmt.Errorf("cleaning up operand: %w", err)
		}
		if removeFinalizer(&ts) {
			if err := r.Update(ctx, &ts); err != nil {
				return ctrl.Result{}, fmt.Errorf("removing finalizer: %w", err)
			}
		}
		logger.Info("TrainingService deleted")
		return ctrl.Result{}, nil
	}

	// Ensure the finalizer before any operand resources are created.
	if addFinalizer(&ts) {
		if err := r.Update(ctx, &ts); err != nil {
			return ctrl.Result{}, fmt.Errorf("adding finalizer: %w", err)
		}
	}

	if err := r.deployOperand(ctx, &ts); err != nil {
		setCondition(&ts, degradedCondition, metav1.ConditionTrue, "OperandDeploymentFailed", err.Error())
		if statusErr := r.Status().Update(ctx, &ts); statusErr != nil {
			return ctrl.Result{}, fmt.Errorf("updating status: %w", statusErr)
		}
		// Requeue to retry the operand deployment.
		return ctrl.Result{RequeueAfter: requeueIntervalSca}, nil
	}

	setCondition(&ts, readyCondition, metav1.ConditionFalse, "OperandDeploymentNotImplemented",
		"operator scaffold: operand deployment is not implemented yet; see deployOperand")
	setCondition(&ts, degradedCondition, metav1.ConditionFalse, "AsExpected", "")
	if err := r.Status().Update(ctx, &ts); err != nil {
		return ctrl.Result{}, fmt.Errorf("updating status: %w", err)
	}

	return ctrl.Result{}, nil
}

// deployOperand applies the training-service operand (REST API
// deployment, service, route, RBAC) into spec.appNamespace.
//
// SCAFFOLD NOTE: this is the seam where operand deployment plugs in.
// The intended approach, following the odh-trainer-operator pattern:
// render the manifests from /opt/manifests-template (baked into the
// operator image from manifests/base) with the container image replaced
// by the RELATED_IMAGE_TRAINING_SERVICE env var, then apply and own
// them via server-side apply, watching the Deployment for readiness.
func (r *TrainingServiceReconciler) deployOperand(ctx context.Context, ts *componentsv1alpha1.TrainingService) error {
	// TODO(RHAI-19131): implement operand deployment.
	return nil
}

// cleanupOperand removes the operand resources owned by this CR.
//
// SCAFFOLD NOTE: with ownerReferences on operand resources, Kubernetes
// garbage collection does most of the work; this function exists for
// anything that needs explicit teardown.
func (r *TrainingServiceReconciler) cleanupOperand(ctx context.Context, ts *componentsv1alpha1.TrainingService) error {
	// TODO(RHAI-19131): implement operand cleanup if needed beyond GC.
	return nil
}

func addFinalizer(ts *componentsv1alpha1.TrainingService) bool {
	for _, f := range ts.Finalizers {
		if f == finalizerName {
			return false
		}
	}
	ts.Finalizers = append(ts.Finalizers, finalizerName)
	return true
}

func removeFinalizer(ts *componentsv1alpha1.TrainingService) bool {
	kept := ts.Finalizers[:0]
	removed := false
	for _, f := range ts.Finalizers {
		if f == finalizerName {
			removed = true
			continue
		}
		kept = append(kept, f)
	}
	ts.Finalizers = kept
	return removed
}

func setCondition(ts *componentsv1alpha1.TrainingService, condType fwapi.ConditionType, status metav1.ConditionStatus, reason, message string) {
	now := time.Now()
	conditions := ts.GetConditions()
	for i := range conditions {
		if conditions[i].Type == string(condType) {
			if conditions[i].Status == status && conditions[i].Reason == reason && conditions[i].Message == message {
				return
			}
			conditions[i].Status = status
			conditions[i].Reason = reason
			conditions[i].Message = message
			conditions[i].LastTransitionTime = metav1.NewTime(now)
			ts.SetConditions(conditions)
			return
		}
	}
	ts.SetConditions(append(conditions, fwapi.Condition{
		Type:               string(condType),
		Status:             status,
		Reason:             reason,
		Message:            message,
		LastTransitionTime: metav1.NewTime(now),
		ObservedGeneration: ts.Generation,
	}))
}
