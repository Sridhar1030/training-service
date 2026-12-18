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

package e2e

import (
	"cmp"
	"fmt"
	"os"
	"testing"

	. "github.com/onsi/gomega"
	core "k8s.io/api/core/v1"
	rbac "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	gateway "sigs.k8s.io/gateway-api/apis/v1"

	api "github.com/opendatahub-io/training-service/operator/api/v1beta1"
	"github.com/opendatahub-io/training-service/operator/test/support"
)

const rootPath = "TRAINING_SERVICE_ROOT_PATH"

func TestFoundation(t *testing.T) {
	if os.Getenv("TRAINING_SERVICE_E2E_MODE") != "installed" {
		t.Skip("use make test-e2e-operator")
	}
	// These read-only cases share one ready installation and never depend on each other.
	i := inspect(t, support.Connect(t, false))
	t.Run("OperatorReadiness", i.checkOperatorReadiness)
	t.Run("ConfiguredImages", i.checkConfiguredImages)
	t.Run("InventoryOwnershipAndRBAC", i.checkInventoryOwnershipAndRBAC)
	t.Run("ResourceProjection", i.checkResources)
	t.Run("PublishedEndpoint", i.checkPublishedEndpoint)
}

func (i *installation) checkOperatorReadiness(t *testing.T) {
	g := NewWithT(t)
	g.Expect(i.cr.Status.Distribution).NotTo(BeNil())
	g.Expect(i.cr.Status.Distribution.Name).To(Equal(i.config["distribution.name"]))
	g.Expect(i.cr.Status.Distribution.Version).To(Equal(i.config["distribution.version"]))
	g.Expect(i.cr.Status.Releases).NotTo(BeEmpty())
	g.Expect(i.deployment.Spec.Template.Spec.ServiceAccountName).To(Equal(support.Name))
}

func (i *installation) checkConfiguredImages(t *testing.T) {
	g := NewWithT(t)
	manager := i.ManagerContainer
	g.Expect(manager.Image).NotTo(BeEmpty())
	if want := os.Getenv("TRAINING_SERVICE_E2E_OPERATOR_IMAGE"); want != "" {
		g.Expect(manager.Image).To(Equal(want))
	}
	service := cmp.Or(os.Getenv("TRAINING_SERVICE_E2E_SERVICE_IMAGE"),
		support.Env(manager, "RELATED_IMAGE_ODH_TRAINING_SERVICE_IMAGE"), i.config["service.image"])
	runtime := cmp.Or(os.Getenv("TRAINING_SERVICE_RUNTIME_IMAGE"),
		support.Env(manager, "RELATED_IMAGE_ODH_TRAINING_RUNTIME_IMAGE"), i.config["trainingRuntime.image"])
	pod := i.deployment.Spec.Template.Spec
	ctr := support.Container(t, pod.Containers, support.Name)
	g.Expect(ctr.Image).To(Equal(service))
	g.Expect(support.Container(t, pod.InitContainers, "discover-algorithms").Image).To(Equal(runtime))
	g.Expect(support.Env(ctr, "TRAINING_RAY_IMAGE")).To(Equal(runtime))
}

func object(ref api.ResourceReference) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetAPIVersion(ref.APIVersion)
	obj.SetKind(ref.Kind)
	obj.SetNamespace(ref.Namespace)
	obj.SetName(ref.Name)
	return obj
}

func (i *installation) checkInventoryOwnershipAndRBAC(t *testing.T) {
	g := NewWithT(t)
	auth := support.Name + "-" + i.AppNS + "-auth-reviews"
	found := make([]string, 0, len(i.cr.Status.Inventory))
	for _, ref := range i.cr.Status.Inventory {
		obj := object(ref)
		g.Expect(i.Read(t.Context(), ref.Namespace, ref.Name, obj)).To(Succeed(), ref.Kind)
		g.Expect(metav1.IsControlledBy(obj, i.cr)).To(BeTrue(), "%s/%s owner", ref.Kind, ref.Name)
		g.Expect(obj.GetLabels()).To(HaveKeyWithValue("training.opendatahub.io/owner-uid", string(i.cr.UID)))
		g.Expect(obj.GetLabels()).To(HaveKeyWithValue("app.kubernetes.io/managed-by", "training-service-operator"))
		if ref.Namespace == i.AppNS && ref.Name == support.Name || ref.Name == auth && ref.Namespace == "" {
			found = append(found, ref.Kind)
		}
	}
	g.Expect(found).To(ContainElements("Service", "Deployment", "ServiceAccount",
		"NetworkPolicy", "ClusterRole", "ClusterRoleBinding"))
	var binding rbac.ClusterRoleBinding
	g.Expect(i.Read(t.Context(), "", auth, &binding)).To(Succeed())
	g.Expect(binding.RoleRef.Name).To(Equal(auth))
	g.Expect(binding.Subjects).To(ContainElement(rbac.Subject{
		Kind: "ServiceAccount", Name: support.Name, Namespace: i.AppNS}))
}

func (i *installation) checkResources(t *testing.T) {
	t.Helper()
	ctr := support.Container(t, i.deployment.Spec.Template.Spec.Containers, support.Name)
	requests := core.ResourceList{core.ResourceCPU: resource.MustParse("100m"),
		core.ResourceMemory: resource.MustParse("256Mi")}
	limits := core.ResourceList{core.ResourceCPU: resource.MustParse("1"), core.ResourceMemory: resource.MustParse("1Gi")}
	for _, svc := range i.cr.Spec.Service {
		if svc.Name == support.Name {
			for k, v := range svc.Resources.Requests {
				requests[k] = v
			}
			for k, v := range svc.Resources.Limits {
				limits[k] = v
			}
		}
	}
	for k, v := range requests {
		if got := ctr.Resources.Requests[k]; got.Cmp(v) != 0 {
			t.Errorf("request %s=%s want %s", k, got.String(), v.String())
		}
	}
	for k, v := range limits {
		if got := ctr.Resources.Limits[k]; got.Cmp(v) != 0 {
			t.Errorf("limit %s=%s want %s", k, got.String(), v.String())
		}
	}
}

func (i *installation) checkPublishedEndpoint(t *testing.T) {
	checkExposure(t, i)
	probe(t, cmp.Or(os.Getenv("TRAINING_SERVICE_URL"), i.cr.Status.Endpoint))
}

func checkExposure(t *testing.T, i *installation) {
	t.Helper()
	g := NewWithT(t)
	var route gateway.HTTPRoute
	err := i.Read(t.Context(), i.AppNS, support.Name, &route)
	prefix := support.Env(support.Container(t, i.deployment.Spec.Template.Spec.Containers, support.Name), rootPath)
	if i.cr.Spec.Exposure == api.ExposureCluster {
		g.Expect(apierrors.IsNotFound(err)).To(BeTrue(), "expected no HTTPRoute, got %v", err)
		g.Expect(prefix).To(BeEmpty())
		g.Expect(i.cr.Status.Endpoint).To(Equal(fmt.Sprintf("http://training-service.%s.svc:8080", i.AppNS)))
		return
	}
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(metav1.IsControlledBy(&route, i.cr)).To(BeTrue())
	g.Expect(route.Spec.Hostnames).To(HaveLen(1))
	host := string(route.Spec.Hostnames[0])
	if domain := i.config["gateway.domain"]; domain != "" {
		g.Expect(host).To(Equal(domain))
	}
	g.Expect(prefix).To(Equal(i.config["gateway.pathPrefix"]))
	g.Expect(i.cr.Status.Endpoint).To(Equal("https://" + host + prefix))
	g.Expect(route.Spec.Rules).To(HaveLen(1))
	rule := route.Spec.Rules[0]
	g.Expect(rule.Matches).To(HaveLen(1))
	g.Expect(rule.Matches[0].Path).NotTo(BeNil())
	g.Expect(rule.Matches[0].Path.Value).To(HaveValue(Equal(prefix)))
	g.Expect(rule.Filters).To(HaveLen(1))
	g.Expect(rule.Filters[0].Type).To(Equal(gateway.HTTPRouteFilterURLRewrite))
	rewrite := rule.Filters[0].URLRewrite
	g.Expect(rewrite).NotTo(BeNil())
	g.Expect(rewrite.Path).NotTo(BeNil())
	g.Expect(rewrite.Path.ReplacePrefixMatch).To(HaveValue(Equal("/")))
	g.Expect(rule.BackendRefs).To(HaveLen(1))
	g.Expect(string(rule.BackendRefs[0].Name)).To(Equal(support.Name))
	g.Expect(rule.BackendRefs[0].Port).To(HaveValue(Equal(gateway.PortNumber(8080))))
	g.Expect(gatewayReady(&route, i.config)).To(BeTrue(), "no current Accepted and ResolvedRefs for configured Gateway")
}

func gatewayReady(route *gateway.HTTPRoute, config map[string]string) bool {
	for _, parent := range route.Status.Parents {
		ref := parent.ParentRef
		if ref.Namespace == nil || string(*ref.Namespace) != config["gateway.namespace"] ||
			string(ref.Name) != config["gateway.name"] {
			continue
		}
		ok := map[string]bool{}
		for _, cond := range parent.Conditions {
			ok[cond.Type] = cond.Status == metav1.ConditionTrue && cond.ObservedGeneration == route.Generation
		}
		if ok["Accepted"] && ok["ResolvedRefs"] {
			return true
		}
	}
	return false
}
