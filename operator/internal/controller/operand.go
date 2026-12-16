package controller

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	yamlutil "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	components "github.com/opendatahub-io/training-service/operator/api/v1beta1"
)

const (
	kindClusterRole        = "ClusterRole"
	kindClusterRoleBinding = "ClusterRoleBinding"
	kindHTTPRoute          = "HTTPRoute"
)

// renderOperand renders the existing chart packaged in the operator image.
// No chart downloads, Helm releases or external Helm executable are required.
func (r *TrainingServiceReconciler) renderOperand(ts *components.TrainingService, cfg *operandConfig) ([]*unstructured.Unstructured, string, error) {
	path := r.ChartPath
	if path == "" {
		path = defaultChartPath
	}
	chart, err := loader.Load(path)
	if err != nil {
		return nil, "", fmt.Errorf("loading operand Helm chart: %w", err)
	}
	values, err := cfg.values(ts)
	if err != nil {
		return nil, "", err
	}
	renderedValues, err := chartutil.ToRenderValues(chart, values, chartutil.ReleaseOptions{Name: operandName, Namespace: cfg.namespace, Revision: 1, IsInstall: true}, chartutil.DefaultCapabilities)
	if err != nil {
		return nil, "", fmt.Errorf("preparing chart values: %w", err)
	}
	var rendered map[string]string
	if r.KubeConfig != nil {
		// Preserve lookup for optional Kueue namespace-scoped RBAC.
		rendered, err = engine.RenderWithClient(chart, renderedValues, r.KubeConfig)
	} else {
		rendered, err = engine.Render(chart, renderedValues)
	}
	if err != nil {
		return nil, "", fmt.Errorf("rendering operand Helm chart: %w", err)
	}
	paths := make([]string, 0, len(rendered))
	for name := range rendered {
		paths = append(paths, name)
	}
	sort.Strings(paths)
	var objects []*unstructured.Unstructured
	for _, path := range paths {
		if !strings.HasSuffix(path, ".yaml") && !strings.HasSuffix(path, ".yml") {
			continue
		}
		docs, err := decodeYAMLDocs([]byte(rendered[path]))
		if err != nil {
			return nil, "", fmt.Errorf("decoding %s: %w", path, err)
		}
		for _, obj := range docs {
			if err := prepareOperandObject(obj, ts, cfg.namespace, r.Scheme); err != nil {
				return nil, "", err
			}
			objects = append(objects, obj)
		}
	}
	priority := map[string]int{"ServiceAccount": 0, "ConfigMap": 0, kindClusterRole: 1, "Role": 1, kindClusterRoleBinding: 2, "RoleBinding": 2, "NetworkPolicy": 3, "Service": 4, "Deployment": 5, kindHTTPRoute: 6}
	sort.SliceStable(objects, func(i, j int) bool { return priority[objects[i].GetKind()] < priority[objects[j].GetKind()] })
	return objects, chart.Metadata.AppVersion, nil
}

func decodeYAMLDocs(raw []byte) ([]*unstructured.Unstructured, error) {
	decoder := yamlutil.NewYAMLOrJSONDecoder(bytes.NewReader(raw), 4096)
	var objects []*unstructured.Unstructured
	for {
		obj := &unstructured.Unstructured{}
		if err := decoder.Decode(&obj.Object); err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
		if len(obj.Object) != 0 && obj.GetKind() != "" {
			objects = append(objects, obj)
		}
	}
	return objects, nil
}

func reference(obj *unstructured.Unstructured) components.ResourceReference {
	return components.ResourceReference{APIVersion: obj.GetAPIVersion(), Kind: obj.GetKind(), Namespace: obj.GetNamespace(), Name: obj.GetName()}
}

func objectFor(ref components.ResourceReference) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetAPIVersion(ref.APIVersion)
	obj.SetKind(ref.Kind)
	obj.SetName(ref.Name)
	obj.SetNamespace(ref.Namespace)
	return obj
}

func allowedOperandKind(kind string) bool {
	switch kind {
	case "Deployment", "Service", "ServiceAccount", "ConfigMap", "NetworkPolicy", "Role", "RoleBinding", kindClusterRole, kindClusterRoleBinding, kindHTTPRoute:
		return true
	default:
		return false
	}
}

func prepareOperandObject(obj *unstructured.Unstructured, ts *components.TrainingService, namespace string, scheme *runtime.Scheme) error {
	if !allowedOperandKind(obj.GetKind()) {
		return fmt.Errorf("unsupported installation resource %s", obj.GetKind())
	}
	if obj.GetKind() == kindClusterRole || obj.GetKind() == kindClusterRoleBinding {
		obj.SetNamespace("")
	} else if obj.GetNamespace() == "" {
		obj.SetNamespace(namespace)
	}
	labels := obj.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels[partOfLabel], labels[ownerUIDLabel] = operandName, string(ts.UID)
	labels["app.kubernetes.io/managed-by"] = fieldManager
	obj.SetLabels(labels)
	return controllerutil.SetControllerReference(ts, obj, scheme)
}

func (r *TrainingServiceReconciler) applyObjects(ctx context.Context, ts *components.TrainingService, objects []*unstructured.Unstructured) error {
	for _, obj := range objects {
		live := objectFor(reference(obj))
		err := r.reader().Get(ctx, client.ObjectKeyFromObject(obj), live)
		if err != nil && !isMissing(err) {
			return fmt.Errorf("checking %s %s ownership: %w", obj.GetKind(), obj.GetName(), err)
		}
		if err == nil && !metav1.IsControlledBy(live, ts) {
			return fmt.Errorf("refusing to adopt %s %s/%s owned outside this TrainingService", obj.GetKind(), obj.GetNamespace(), obj.GetName())
		}
		if err := r.Apply(ctx, client.ApplyConfigurationFromUnstructured(obj), client.FieldOwner(fieldManager), client.ForceOwnership); err != nil {
			return fmt.Errorf("applying %s %s/%s: %w", obj.GetKind(), obj.GetNamespace(), obj.GetName(), err)
		}
	}
	return nil
}

// deleteOwned checks both module ownership and the object's live UID. Inventory
// is limited to installation resources; it cannot target jobs or user data.
func (r *TrainingServiceReconciler) deleteOwned(ctx context.Context, ts *components.TrainingService, ref components.ResourceReference) (bool, error) {
	if !allowedOperandKind(ref.Kind) {
		return false, fmt.Errorf("inventory contains unsupported kind %s", ref.Kind)
	}
	obj := objectFor(ref)
	err := r.reader().Get(ctx, client.ObjectKeyFromObject(obj), obj)
	if isMissing(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if !metav1.IsControlledBy(obj, ts) {
		return true, nil
	}
	if obj.GetDeletionTimestamp().IsZero() {
		uid := obj.GetUID()
		if err := r.Delete(ctx, obj, client.Preconditions{UID: &uid}); err != nil && !isMissing(err) {
			return false, err
		}
	}
	return false, nil
}

func (r *TrainingServiceReconciler) prune(ctx context.Context, ts *components.TrainingService, keep []components.ResourceReference) (bool, error) {
	done := true
	for _, ref := range ts.Status.Inventory {
		found := false
		for _, desired := range keep {
			if desired == ref {
				found = true
				break
			}
		}
		if found {
			continue
		}
		deleted, err := r.deleteOwned(ctx, ts, ref)
		if err != nil {
			return false, fmt.Errorf("removing %s %s/%s: %w", ref.Kind, ref.Namespace, ref.Name, err)
		}
		done = done && deleted
	}
	return done, nil
}

func mergeInventory(old, desired []components.ResourceReference) []components.ResourceReference {
	result := append([]components.ResourceReference(nil), old...)
	for _, ref := range desired {
		found := false
		for _, existing := range result {
			if existing == ref {
				found = true
				break
			}
		}
		if !found {
			result = append(result, ref)
		}
	}
	return result
}

func operandReady(ctx context.Context, r *TrainingServiceReconciler, namespace string) (bool, string, error) {
	var deployment appsv1.Deployment
	if err := r.reader().Get(ctx, types.NamespacedName{Namespace: namespace, Name: operandName}, &deployment); err != nil {
		if isMissing(err) {
			return false, "Waiting for the operand Deployment", nil
		}
		return false, "", err
	}
	desired := int32(1)
	if deployment.Spec.Replicas != nil {
		desired = *deployment.Spec.Replicas
	}
	if desired < 1 || deployment.Status.ObservedGeneration < deployment.Generation || deployment.Status.UpdatedReplicas != desired || deployment.Status.ReadyReplicas != desired || deployment.Status.AvailableReplicas != desired || deployment.Status.Replicas != desired {
		return false, "Waiting for the current Deployment rollout to complete", nil
	}
	for _, condition := range deployment.Status.Conditions {
		if condition.Type == appsv1.DeploymentAvailable && condition.Status == "True" {
			return true, "", nil
		}
	}
	return false, "Waiting for an available operand Deployment", nil
}

func (r *TrainingServiceReconciler) gatewayReady(ctx context.Context, cfg *operandConfig) (bool, string, error) {
	if !cfg.gateway {
		return true, "", nil
	}
	var route gatewayv1.HTTPRoute
	if err := r.reader().Get(ctx, types.NamespacedName{Namespace: cfg.namespace, Name: operandName}, &route); err != nil {
		if isMissing(err) {
			return false, "Waiting for the Training API HTTPRoute", nil
		}
		return false, "", err
	}
	for _, parent := range route.Status.Parents {
		if string(parent.ParentRef.Name) != cfg.gatewayName || parent.ParentRef.Namespace == nil || string(*parent.ParentRef.Namespace) != cfg.gatewayNamespace {
			continue
		}
		accepted, resolved := false, false
		for _, condition := range parent.Conditions {
			if condition.ObservedGeneration < route.Generation || condition.Status != metav1.ConditionTrue {
				continue
			}
			if condition.Type == "Accepted" {
				accepted = true
			}
			if condition.Type == "ResolvedRefs" {
				resolved = true
			}
		}
		if accepted && resolved {
			return true, "", nil
		}
	}
	return false, "Waiting for the shared Gateway to accept the HTTPRoute and resolve its backend", nil
}
