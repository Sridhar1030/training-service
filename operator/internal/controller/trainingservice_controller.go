package controller

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"

	fwapi "github.com/opendatahub-io/odh-platform-utilities/framework/api"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	components "github.com/opendatahub-io/training-service/operator/api/v1beta1"
)

const (
	TrainingServiceInstanceName                     = "default-trainingservice"
	finalizerName                                   = "components.platform.opendatahub.io/trainingservice-cleanup"
	readyCondition                                  = fwapi.ConditionTypeReady
	degradedCondition                               = fwapi.ConditionTypeDegraded
	provisioningCondition       fwapi.ConditionType = "ProvisioningSucceeded"
	reconcileInterval                               = 30 * time.Second
)

type TrainingServiceReconciler struct {
	client.Client
	APIReader             client.Reader
	Scheme                *runtime.Scheme
	KubeConfig            *rest.Config
	ChartPath             string
	ConfigMapName         string
	OperatorNamespace     string
	ApplicationsNamespace string
}

// +kubebuilder:rbac:groups=components.platform.opendatahub.io,resources=trainingservices,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=components.platform.opendatahub.io,resources=trainingservices/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=components.platform.opendatahub.io,resources=trainingservices/finalizers,verbs=update
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=services;serviceaccounts;configmaps,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=namespaces;endpoints,verbs=get
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=httproutes,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=roles;rolebindings;clusterroles;clusterrolebindings,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=authentication.k8s.io,resources=tokenreviews,verbs=create
// +kubebuilder:rbac:groups=authorization.k8s.io,resources=subjectaccessreviews,verbs=create
// +kubebuilder:rbac:groups=config.openshift.io,resources=apiservers,verbs=get;list;watch
// +kubebuilder:rbac:groups=services.platform.opendatahub.io,resources=gatewayconfigs,resourceNames=default-gateway,verbs=get
// +kubebuilder:rbac:groups=mlflow.opendatahub.io,resources=mlflows,resourceNames=mlflow,verbs=get
// +kubebuilder:rbac:groups=admissionregistration.k8s.io,resources=mutatingwebhookconfigurations,resourceNames=kueue-mutating-webhook-configuration,verbs=get
// +kubebuilder:rbac:urls=/apis;/apis/kueue.x-k8s.io/*,verbs=get

func (r *TrainingServiceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	builder := ctrl.NewControllerManagedBy(mgr).
		For(&components.TrainingService{}).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.ServiceAccount{}).
		Owns(&networkingv1.NetworkPolicy{}).
		Watches(&corev1.ConfigMap{}, handler.EnqueueRequestsFromMapFunc(r.configRequests)).
		Named("trainingservice")
	// Cluster-only installations do not require Gateway API. Periodic reconcile
	// also handles APIs installed later and cross-namespace RBAC resources.
	if _, err := mgr.GetRESTMapper().RESTMapping(gatewayv1.SchemeGroupVersion.WithKind("HTTPRoute").GroupKind(), "v1"); err == nil {
		builder = builder.Owns(&gatewayv1.HTTPRoute{})
	}
	return builder.Complete(r)
}

func (r *TrainingServiceReconciler) configRequests(_ context.Context, obj client.Object) []reconcile.Request {
	if client.ObjectKeyFromObject(obj) == r.configKey() {
		return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: TrainingServiceInstanceName}}}
	}
	for _, owner := range obj.GetOwnerReferences() {
		if owner.Kind == "TrainingService" && strings.HasPrefix(owner.APIVersion, components.GroupVersion.Group+"/") && owner.Controller != nil && *owner.Controller {
			return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: owner.Name}}}
		}
	}
	return nil
}

func (r *TrainingServiceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var ts components.TrainingService
	if err := r.Get(ctx, req.NamespacedName, &ts); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	before := ts.DeepCopy()
	if !ts.DeletionTimestamp.IsZero() {
		done, err := r.prune(ctx, &ts, nil)
		if err != nil {
			return r.failed(ctx, before, &ts, "OperandCleanupFailed", err)
		}
		if !done {
			return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
		}
		if removeFinalizer(&ts) {
			if err := r.Update(ctx, &ts); err != nil {
				return ctrl.Result{}, fmt.Errorf("removing finalizer: %w", err)
			}
		}
		return ctrl.Result{}, nil
	}
	if addFinalizer(&ts) {
		if err := r.Update(ctx, &ts); err != nil {
			return ctrl.Result{}, fmt.Errorf("adding finalizer: %w", err)
		}
		return ctrl.Result{RequeueAfter: time.Millisecond}, nil
	}
	cfg, err := r.loadConfig(ctx, &ts)
	if err != nil {
		return r.failed(ctx, before, &ts, "ConfigurationUnavailable", err)
	}
	objects, version, err := r.renderOperand(&ts, cfg)
	if err != nil {
		return r.failed(ctx, before, &ts, "OperandRenderFailed", err)
	}
	desired := make([]components.ResourceReference, 0, len(objects))
	for _, obj := range objects {
		desired = append(desired, reference(obj))
	}
	// Persist inventory before applying anything, including across process crashes.
	inventory := mergeInventory(ts.Status.Inventory, desired)
	if !reflect.DeepEqual(ts.Status.Inventory, inventory) {
		ts.Status.Inventory = inventory
		return r.progressing(ctx, before, &ts, "Preparing installation resources", false)
	}
	if !cfg.gateway {
		ref := components.ResourceReference{APIVersion: "gateway.networking.k8s.io/v1", Kind: kindHTTPRoute, Name: operandName, Namespace: cfg.namespace}
		done, err := r.deleteOwned(ctx, &ts, ref)
		if err != nil {
			return r.failed(ctx, before, &ts, "ExposureCleanupFailed", err)
		}
		if !done {
			return r.progressing(ctx, before, &ts, "Removing public HTTPRoute before enabling cluster-only access", false)
		}
	}
	if err := r.applyObjects(ctx, &ts, objects); err != nil {
		return r.failed(ctx, before, &ts, "OperandDeploymentFailed", err)
	}
	done, err := r.prune(ctx, &ts, desired)
	if err != nil {
		return r.failed(ctx, before, &ts, "OperandCleanupFailed", err)
	}
	if !done {
		return r.progressing(ctx, before, &ts, "Waiting for obsolete installation resources to be removed", false)
	}
	ts.Status.Inventory = desired
	ready, message, err := operandReady(ctx, r, cfg.namespace)
	if err != nil {
		return r.failed(ctx, before, &ts, "OperandReadinessFailed", err)
	}
	if !ready {
		return r.progressing(ctx, before, &ts, message, true)
	}
	ready, message, err = r.gatewayReady(ctx, cfg)
	if err != nil {
		return r.failed(ctx, before, &ts, "GatewayReadinessFailed", err)
	}
	if !ready {
		return r.progressing(ctx, before, &ts, message, true)
	}
	ts.Status.Phase = "Ready"
	ts.Status.Endpoint = cfg.endpoint()
	ts.Status.Distribution = &cfg.distribution
	ts.Status.Releases = []fwapi.ComponentRelease{
		{Name: "training-service-operator", Version: "0.1.0", RepoURL: "https://github.com/opendatahub-io/training-service"},
		{Name: operandName, Version: version, RepoURL: "https://github.com/opendatahub-io/training-service"},
	}
	setCondition(&ts, provisioningCondition, metav1.ConditionTrue, "ProvisioningComplete", "Operand chart resources applied")
	setCondition(&ts, readyCondition, metav1.ConditionTrue, "AsExpected", "Training API is available")
	setCondition(&ts, degradedCondition, metav1.ConditionFalse, "AsExpected", "")
	return r.persistStatus(ctx, before, &ts, reconcileInterval)
}

func (r *TrainingServiceReconciler) failed(ctx context.Context, before, ts *components.TrainingService, reason string, failure error) (ctrl.Result, error) {
	ts.Status.Phase, ts.Status.Endpoint = "Failed", ""
	setCondition(ts, readyCondition, metav1.ConditionFalse, reason, failure.Error())
	setCondition(ts, provisioningCondition, metav1.ConditionFalse, reason, failure.Error())
	setCondition(ts, degradedCondition, metav1.ConditionTrue, reason, failure.Error())
	return r.persistStatus(ctx, before, ts, reconcileInterval)
}

func (r *TrainingServiceReconciler) progressing(ctx context.Context, before, ts *components.TrainingService, message string, provisioned bool) (ctrl.Result, error) {
	ts.Status.Phase, ts.Status.Endpoint = "Progressing", ""
	status := metav1.ConditionFalse
	if provisioned {
		status = metav1.ConditionTrue
	}
	setCondition(ts, provisioningCondition, status, "OperandDeploymentProgressing", message)
	setCondition(ts, readyCondition, metav1.ConditionFalse, "OperandDeploymentProgressing", message)
	setCondition(ts, degradedCondition, metav1.ConditionFalse, "AsExpected", "")
	return r.persistStatus(ctx, before, ts, 2*time.Second)
}

func (r *TrainingServiceReconciler) persistStatus(ctx context.Context, before, ts *components.TrainingService, interval time.Duration) (ctrl.Result, error) {
	ts.Status.ObservedGeneration = ts.Generation
	if !reflect.DeepEqual(before.Status, ts.Status) {
		if err := r.Status().Update(ctx, ts); err != nil {
			return ctrl.Result{}, fmt.Errorf("updating TrainingService status: %w", err)
		}
	}
	return ctrl.Result{RequeueAfter: interval}, nil
}

func addFinalizer(ts *components.TrainingService) bool {
	for _, f := range ts.Finalizers {
		if f == finalizerName {
			return false
		}
	}
	ts.Finalizers = append(ts.Finalizers, finalizerName)
	return true
}

func removeFinalizer(ts *components.TrainingService) bool {
	found := false
	finalizers := ts.Finalizers[:0]
	for _, f := range ts.Finalizers {
		if f == finalizerName {
			found = true
			continue
		}
		finalizers = append(finalizers, f)
	}
	ts.Finalizers = finalizers
	return found
}

func setCondition(ts *components.TrainingService, kind fwapi.ConditionType, status metav1.ConditionStatus, reason, message string) {
	for i := range ts.Status.Conditions {
		condition := &ts.Status.Conditions[i]
		if condition.Type != string(kind) {
			continue
		}
		if condition.Status != status {
			condition.LastTransitionTime = metav1.Now()
		}
		condition.Status, condition.Reason, condition.Message = status, reason, message
		condition.ObservedGeneration = ts.Generation
		return
	}
	ts.Status.Conditions = append(ts.Status.Conditions, fwapi.Condition{Type: string(kind), Status: status, Reason: reason, Message: message, ObservedGeneration: ts.Generation, LastTransitionTime: metav1.Now()})
}
