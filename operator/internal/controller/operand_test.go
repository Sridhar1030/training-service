//nolint:goconst // Repeated literals make independent fixture assertions explicit.
package controller

import (
	"context"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	components "github.com/opendatahub-io/training-service/operator/api/v1beta1"
)

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, components.AddToScheme, gatewayv1.Install} {
		if err := add(s); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func testModule() *components.TrainingService {
	return &components.TrainingService{ObjectMeta: metav1.ObjectMeta{Name: TrainingServiceInstanceName, UID: "module-uid", Generation: 2, Finalizers: []string{finalizerName}}}
}

func testConfig() *operandConfig {
	return &operandConfig{namespace: "custom-ns", gateway: true, gatewayName: "data-science-gateway", gatewayNamespace: "openshift-ingress", hostname: "gateway.example.test", pathPrefix: "/training", data: map[string]string{}}
}

//nolint:gocyclo // Validate the complete rendered installation against its contract.
func TestRenderOperandChart(t *testing.T) {
	ts := testModule()
	r := &TrainingServiceReconciler{Scheme: testScheme(t), ChartPath: "../../../charts/training-service"}
	t.Setenv("RELATED_IMAGE_ODH_TRAINING_SERVICE_IMAGE", "registry.example/api@sha256:abc")
	t.Setenv("RELATED_IMAGE_ODH_TRAINING_RUNTIME_IMAGE", "registry.example/runtime@sha256:def")
	objects, _, err := r.renderOperand(ts, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, obj := range objects {
		kinds[obj.GetKind()]++
		if !metav1.IsControlledBy(obj, ts) || obj.GetLabels()[partOfLabel] != operandName {
			t.Fatalf("missing ownership/cache labels: %s", obj.GetName())
		}
		switch obj.GetKind() {
		case "ClusterRoleBinding", "RoleBinding":
			subjects, _, _ := unstructured.NestedSlice(obj.Object, "subjects")
			for _, subject := range subjects {
				if subject.(map[string]interface{})["namespace"] != "custom-ns" {
					t.Fatalf("wrong binding subject: %v", subjects)
				}
			}
		case "Role":
			if obj.GetNamespace() != "openshift-config-managed" {
				t.Fatalf("lost explicit trust namespace: %s", obj.GetNamespace())
			}
		case "Deployment":
			var dep appsv1.Deployment
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &dep); err != nil {
				t.Fatal(err)
			}
			pod := dep.Spec.Template.Spec
			if dep.Spec.Template.Labels[partOfLabel] != operandName || len(pod.Containers) != 1 {
				t.Fatal("cache label missing or proxy still present")
			}
			if len(pod.InitContainers) != 1 || pod.InitContainers[0].Image != "registry.example/runtime@sha256:def" {
				t.Fatal("runtime catalog init container missing")
			}
			c := pod.Containers[0]
			if c.Image != "registry.example/api@sha256:abc" || c.ReadinessProbe.HTTPGet.Path != "/readyz" || c.LivenessProbe.HTTPGet.Path != "/healthz" {
				t.Fatalf("incorrect service/probe config: %+v", c)
			}
			if c.SecurityContext.ReadOnlyRootFilesystem == nil || !*c.SecurityContext.ReadOnlyRootFilesystem || len(c.Resources.Limits) != 2 {
				t.Fatal("hardening/resources missing")
			}
			env := map[string]string{}
			for _, v := range c.Env {
				env[v.Name] = v.Value
			}
			if env["TRAINING_SERVICE_ROOT_PATH"] != "/training" || env["TRAINING_RAY_IMAGE"] != pod.InitContainers[0].Image {
				t.Fatalf("root path or catalog/runtime mismatch: %v", env)
			}
		case "HTTPRoute":
			route := gatewayv1.HTTPRoute{}
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &route); err != nil {
				t.Fatal(err)
			}
			if string(route.Spec.ParentRefs[0].Name) != "data-science-gateway" || *route.Spec.Rules[0].Matches[0].Path.Value != "/training" || *route.Spec.Rules[0].Filters[0].URLRewrite.Path.ReplacePrefixMatch != "/" {
				t.Fatal("bad gateway routing")
			}
		}
	}
	for _, kind := range []string{"Deployment", "Service", "ConfigMap", "NetworkPolicy", "HTTPRoute", "ClusterRoleBinding"} {
		if kinds[kind] == 0 {
			t.Errorf("chart omitted %s", kind)
		}
	}
	if kinds["Route"] != 0 || kinds["MLflow"] != 0 {
		t.Fatal("module must not create a Route or platform MLflow server")
	}
}

func TestOperandRolloutReadiness(t *testing.T) {
	for _, scenario := range []string{"ready", "stale-generation", "old-replicas", "unavailable", "scaled-zero"} {
		t.Run(scenario, func(t *testing.T) {
			one := int32(1)
			dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: operandName, Namespace: "custom-ns", Generation: 2}, Spec: appsv1.DeploymentSpec{Replicas: &one}, Status: appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1, Conditions: []appsv1.DeploymentCondition{{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionTrue}}}}
			switch scenario {
			case "stale-generation":
				dep.Status.ObservedGeneration = 1
			case "old-replicas":
				dep.Status.UpdatedReplicas = 0
			case "unavailable":
				dep.Status.AvailableReplicas = 0
			case "scaled-zero":
				zero := int32(0)
				dep.Spec.Replicas = &zero
			}
			c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(dep).Build()
			ready, _, err := operandReady(context.Background(), &TrainingServiceReconciler{Client: c}, "custom-ns")
			if err != nil || ready != (scenario == "ready") {
				t.Fatalf("ready=%v err=%v", ready, err)
			}
		})
	}
}

func TestGatewayReadinessRequiresCurrentParentConditions(t *testing.T) {
	cfg := testConfig()
	ns := gatewayv1.Namespace(cfg.gatewayNamespace)
	route := &gatewayv1.HTTPRoute{ObjectMeta: metav1.ObjectMeta{Name: operandName, Namespace: cfg.namespace, Generation: 2}, Status: gatewayv1.HTTPRouteStatus{RouteStatus: gatewayv1.RouteStatus{Parents: []gatewayv1.RouteParentStatus{{ParentRef: gatewayv1.ParentReference{Name: gatewayv1.ObjectName(cfg.gatewayName), Namespace: &ns}, Conditions: []metav1.Condition{{Type: "Accepted", Status: metav1.ConditionTrue, ObservedGeneration: 2}, {Type: "ResolvedRefs", Status: metav1.ConditionTrue, ObservedGeneration: 2}}}}}}}
	for _, generation := range []int64{1, 2} {
		route.Status.Parents[0].Conditions[0].ObservedGeneration = generation
		c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(route).Build()
		ready, _, err := (&TrainingServiceReconciler{Client: c}).gatewayReady(context.Background(), cfg)
		if err != nil || ready != (generation == 2) {
			t.Fatalf("ready=%v err=%v", ready, err)
		}
	}
}

func TestIngressValidationAndResourceDefaults(t *testing.T) {
	for _, raw := range []string{`[{"podSelector":{}}]`, `[{"podSelector":{"matchLabels":{"app":"cli"}},"namespaceSelector":{"matchLabels":{}}}]`, `[{"podSelector":{"matchLabels":{"app":"cli"}},"unknown":true}]`, `[{"podSelector":{"matchLabels":{"app":"cli"}},"ipBlock":{"cidr":"0.0.0.0/0"}}]`} {
		cfg := testConfig()
		cfg.data["networkPolicy.ingressFrom"] = raw
		if _, err := cfg.values(testModule()); err == nil {
			t.Fatalf("accepted broad/invalid peer %s", raw)
		}
	}
	cfg := testConfig()
	cfg.data["networkPolicy.ingressFrom"] = `[{"podSelector":{"matchLabels":{"app":"cli"}}}]`
	ts := testModule()
	ts.Spec.Service = []components.ServiceResources{{Name: operandName, Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("250m")}}}}
	values, err := cfg.values(ts)
	if err != nil {
		t.Fatal(err)
	}
	resources := values["resources"].(map[string]interface{})
	if resources["requests"].(map[string]interface{})["cpu"] != "250m" || len(resources["limits"].(map[string]interface{})) != 2 {
		t.Fatalf("partial resource override removed defaults: %v", resources)
	}
}

func TestDecodeYAMLDocs(t *testing.T) {
	objects, err := decodeYAMLDocs([]byte("# empty\n---\napiVersion: v1\nkind: Service\nmetadata:\n  name: test\n"))
	if err != nil || len(objects) != 1 {
		t.Fatalf("objects=%v err=%v", objects, err)
	}
	if _, err := decodeYAMLDocs([]byte("bad: [yaml")); err == nil {
		t.Fatal("accepted invalid YAML")
	}
}

func TestRejectUserDataInInventory(t *testing.T) {
	r := &TrainingServiceReconciler{}
	for _, kind := range []string{"Job", "RayJob", "TrainJob", "PersistentVolumeClaim", "Secret"} {
		_, err := r.deleteOwned(context.Background(), testModule(), components.ResourceReference{Kind: kind})
		if err == nil || !strings.Contains(err.Error(), "unsupported") {
			t.Fatalf("cleanup allowed %s", kind)
		}
	}
}
