//nolint:goconst // Repeated literals make independent fixture assertions explicit.
package controller

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	componentsalpha "github.com/opendatahub-io/training-service/operator/api/v1alpha1"
	components "github.com/opendatahub-io/training-service/operator/api/v1beta1"
	appsv1 "k8s.io/api/apps/v1"
	authv1 "k8s.io/api/authorization/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
)

// This test uses a real API server and the rendered operator's RBAC. It catches
// server-side apply and privilege-escalation failures that a fake client cannot.
//
//nolint:gocyclo // Sequential lifecycle assertions share one isolated API server.
func TestOperatorLifecycle(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("run make test to install/use envtest")
	}
	gatewayModule, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "sigs.k8s.io/gateway-api").Output()
	if err != nil {
		t.Fatal(err)
	}
	env := &envtest.Environment{CRDDirectoryPaths: []string{"../../charts/training-service-operator/files/crds", filepath.Join(strings.TrimSpace(string(gatewayModule)), "config", "crd", "standard")}, ErrorIfCRDPathMissing: true}
	config, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := env.Stop(); err != nil {
			t.Error(err)
		}
	})
	scheme := testScheme(t)
	for _, add := range []func(*runtime.Scheme) error{rbacv1.AddToScheme, batchv1.AddToScheme, authv1.AddToScheme, componentsalpha.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	admin, err := client.New(config, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, ns := range []string{"module-system", "custom-ns", "openshift-config-managed", "openshift-kueue-operator"} {
		if err := admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
			t.Fatal(err)
		}
	}
	bootstrap, err := loader.Load("../../charts/training-service-operator")
	if err != nil {
		t.Fatal(err)
	}
	values, err := chartutil.ToRenderValues(bootstrap, map[string]interface{}{}, chartutil.ReleaseOptions{Name: "training-service-operator", Namespace: "module-system", IsInstall: true}, chartutil.DefaultCapabilities)
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := engine.Render(bootstrap, values)
	if err != nil {
		t.Fatal(err)
	}
	objects, err := decodeYAMLDocs([]byte(rendered["training-service-operator/templates/rbac.yaml"]))
	if err != nil {
		t.Fatal(err)
	}
	for _, obj := range objects {
		if err := admin.Create(ctx, obj); err != nil {
			t.Fatal(err)
		}
	}
	user, err := env.AddUser(envtest.User{Name: "system:serviceaccount:module-system:training-service-operator-controller-manager", Groups: []string{"system:serviceaccounts", "system:serviceaccounts:module-system", "system:authenticated"}}, config)
	if err != nil {
		t.Fatal(err)
	}
	operator, err := client.New(user.Config(), client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	// Wait for RBAC's authorizer cache, and exercise the exact permissions behind
	// Sridhar's crash loop, delegated auth, and the HTTPRoute lifecycle.
	for _, check := range []authv1.ResourceAttributes{{Group: "components.platform.opendatahub.io", Resource: "trainingservices", Verb: "get"}, {Group: "config.openshift.io", Resource: "apiservers", Verb: "get"}, {Group: "config.openshift.io", Resource: "apiservers", Verb: "list"}, {Group: "config.openshift.io", Resource: "apiservers", Verb: "watch"}, {Group: "authentication.k8s.io", Resource: "tokenreviews", Verb: "create"}, {Group: "authorization.k8s.io", Resource: "subjectaccessreviews", Verb: "create"}} {
		err := wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 5*time.Second, true, func(ctx context.Context) (bool, error) {
			review := &authv1.SelfSubjectAccessReview{Spec: authv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &check}}
			if err := operator.Create(ctx, review); err != nil {
				return false, err
			}
			return review.Status.Allowed, nil
		})
		if err != nil {
			t.Fatalf("missing operator permission %+v: %v", check, err)
		}
	}
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: defaultConfigMapName, Namespace: "module-system"}, Data: map[string]string{"gateway.domain": "gateway.example.test"}}
	if err := admin.Create(ctx, cm); err != nil {
		t.Fatal(err)
	}
	ts := &components.TrainingService{ObjectMeta: metav1.ObjectMeta{Name: TrainingServiceInstanceName}, Spec: components.TrainingServiceSpec{AppNamespace: "custom-ns"}}
	if err := admin.Create(ctx, ts); err != nil {
		t.Fatal(err)
	}
	r := &TrainingServiceReconciler{Client: operator, APIReader: operator, Scheme: scheme, KubeConfig: user.Config(), ChartPath: "../../../charts/training-service", OperatorNamespace: "module-system", ApplicationsNamespace: "custom-ns"}
	key := types.NamespacedName{Name: ts.Name}
	reconcile := func() {
		t.Helper()
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
		if err := admin.Get(ctx, key, ts); err != nil {
			t.Fatal(err)
		}
		for _, c := range ts.Status.Conditions {
			if c.Type == string(degradedCondition) && c.Status == metav1.ConditionTrue {
				t.Fatalf("reconcile degraded: %s", c.Message)
			}
		}
	}
	for range 4 {
		reconcile()
	}
	depKey := types.NamespacedName{Name: operandName, Namespace: "custom-ns"}
	var dep appsv1.Deployment
	if err := admin.Get(ctx, depKey, &dep); err != nil {
		t.Fatal(err)
	}
	if dep.Labels[partOfLabel] != operandName {
		t.Fatal("operand invisible to manager cache")
	}
	// No Deployment controller runs in envtest; publish rollout status explicitly.
	markAvailable := func() {
		t.Helper()
		if err := admin.Get(ctx, depKey, &dep); err != nil {
			t.Fatal(err)
		}
		dep.Status = appsv1.DeploymentStatus{ObservedGeneration: dep.Generation, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1, Conditions: []appsv1.DeploymentCondition{{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionTrue}}}
		if err := admin.Status().Update(ctx, &dep); err != nil {
			t.Fatal(err)
		}
	}
	markAvailable()
	var route gatewayv1.HTTPRoute
	if err := admin.Get(ctx, depKey, &route); err != nil {
		t.Fatal(err)
	}
	route.Status.Parents = []gatewayv1.RouteParentStatus{{ParentRef: route.Spec.ParentRefs[0], ControllerName: "openshift.io/gateway-controller/v1", Conditions: []metav1.Condition{{Type: "Accepted", Status: metav1.ConditionTrue, Reason: "Accepted", LastTransitionTime: metav1.Now(), ObservedGeneration: route.Generation}, {Type: "ResolvedRefs", Status: metav1.ConditionTrue, Reason: "ResolvedRefs", LastTransitionTime: metav1.Now(), ObservedGeneration: route.Generation}}}}
	if err := admin.Status().Update(ctx, &route); err != nil {
		t.Fatal(err)
	}
	reconcile()
	if ts.Status.Phase != "Ready" || ts.Status.Endpoint != "https://gateway.example.test/training" {
		t.Fatalf("unexpected ready status: %+v", ts.Status)
	}
	// The served alpha version retains wire-compatible storage/conversion.
	var alpha componentsalpha.TrainingService
	if err := admin.Get(ctx, key, &alpha); err != nil || alpha.Status.Endpoint != ts.Status.Endpoint {
		t.Fatalf("alpha compatibility failed: %v", err)
	}
	// Deleting an installation object must restore it on the next reconcile.
	var sa corev1.ServiceAccount
	if err := admin.Get(ctx, depKey, &sa); err != nil {
		t.Fatal(err)
	}
	if err := admin.Delete(ctx, &sa); err != nil {
		t.Fatal(err)
	}
	reconcile()
	if err := admin.Get(ctx, depKey, &sa); err != nil {
		t.Fatal(err)
	}
	// A new image generation cannot reuse the previous generation's Ready=True.
	cm.Data["service.image"] = "registry.example/api:next"
	if err := admin.Update(ctx, cm); err != nil {
		t.Fatal(err)
	}
	reconcile()
	if ts.Status.Phase == "Ready" {
		t.Fatal("old replicas marked the new rollout ready")
	}
	markAvailable()
	reconcile()
	// A platform configuration failure must clear readiness and the old endpoint.
	cm.Data["gateway.domain"] = "INVALID HOST"
	if err := admin.Update(ctx, cm); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if err := admin.Get(ctx, key, ts); err != nil {
		t.Fatal(err)
	}
	if ts.Status.Phase != "Failed" || ts.Status.Endpoint != "" {
		t.Fatal("configuration failure kept stale readiness")
	}
	cm.Data["gateway.domain"] = "gateway.example.test"
	if err := admin.Update(ctx, cm); err != nil {
		t.Fatal(err)
	}
	// Cluster mode must remove the public route, even when route deletion waits.
	route.Finalizers = []string{"test.gateway/finalizer"}
	if err := admin.Update(ctx, &route); err != nil {
		t.Fatal(err)
	}
	ts.Spec.Exposure = components.ExposureCluster
	if err := admin.Update(ctx, ts); err != nil {
		t.Fatal(err)
	}
	reconcile()
	if err := admin.Get(ctx, depKey, &route); err != nil || route.DeletionTimestamp.IsZero() || ts.Status.Phase == "Ready" {
		t.Fatalf("did not wait for route removal: %v", err)
	}
	route.Finalizers = nil
	if err := admin.Update(ctx, &route); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		reconcile()
	}
	markAvailable()
	reconcile()
	if ts.Status.Phase != "Ready" || !strings.HasPrefix(ts.Status.Endpoint, "http://training-service.custom-ns.svc") {
		t.Fatalf("cluster exposure not reconciled: %+v", ts.Status)
	}
	if err := admin.Get(ctx, depKey, &route); !apierrors.IsNotFound(err) {
		t.Fatalf("public route still exists: %v", err)
	}
	// An external replacement is neither adopted nor removed by inventory cleanup.
	var service corev1.Service
	if err := admin.Get(ctx, depKey, &service); err != nil {
		t.Fatal(err)
	}
	service.OwnerReferences = nil
	if err := admin.Update(ctx, &service); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if err := admin.Get(ctx, key, ts); err != nil {
		t.Fatal(err)
	}
	if ts.Status.Phase != "Failed" {
		t.Fatal("adopted service owned outside this module")
	}
	// Removal deletes installation objects and waits for their finalizers, but
	// leaves customer jobs, PVCs and external replacement resources untouched.
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "customer-training", Namespace: "custom-ns"}, Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, Containers: []corev1.Container{{Name: "train", Image: "example/train"}}}}}}
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "model-output", Namespace: "custom-ns"}, Spec: corev1.PersistentVolumeClaimSpec{AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}}}}
	for _, obj := range []client.Object{job, pvc} {
		if err := admin.Create(ctx, obj); err != nil {
			t.Fatal(err)
		}
	}
	policy := &unstructured.Unstructured{}
	policy.SetAPIVersion("networking.k8s.io/v1")
	policy.SetKind("NetworkPolicy")
	if err := admin.Get(ctx, depKey, policy); err != nil {
		t.Fatal(err)
	}
	policy.SetFinalizers([]string{"test.policy/finalizer"})
	if err := admin.Update(ctx, policy); err != nil {
		t.Fatal(err)
	}
	if err := admin.Delete(ctx, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if err := admin.Get(ctx, key, ts); err != nil || len(ts.Finalizers) == 0 {
		t.Fatalf("finalized before policy cleanup: %v", err)
	}
	if err := admin.Get(ctx, depKey, policy); err != nil {
		t.Fatal(err)
	}
	policy.SetFinalizers(nil)
	if err := admin.Update(ctx, policy); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
	}
	if err := admin.Get(ctx, key, ts); !apierrors.IsNotFound(err) {
		t.Fatalf("module not finalized: %v", err)
	}
	for _, obj := range []client.Object{job, pvc, &service} {
		if err := admin.Get(ctx, client.ObjectKeyFromObject(obj), obj); err != nil {
			t.Fatalf("customer/external resource removed: %v", err)
		}
	}
}
