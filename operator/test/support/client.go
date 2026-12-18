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

// Package support contains the live operator checks shared with upgrade tests.
package support

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/onsi/gomega"
	apps "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gateway "sigs.k8s.io/gateway-api/apis/v1"

	api "github.com/opendatahub-io/training-service/operator/api/v1beta1"
)

const (
	Name      = "training-service"
	Singleton = "default-trainingservice"
	Manager   = "training-service-operator-controller-manager"
	Timeout   = 4 * time.Minute
	Interval  = 2 * time.Second
)

type Cluster struct {
	client.Client
	pods              kubernetes.Interface
	OperatorNS, AppNS string
	ManagerContainer  core.Container
	diagnostics       sync.Once
}

func Connect(t *testing.T, disposable bool) *Cluster {
	t.Helper()
	g := gomega.NewWithT(t)
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		clientcmd.NewDefaultClientConfigLoadingRules(), &clientcmd.ConfigOverrides{}).ClientConfig()
	g.Expect(err).NotTo(gomega.HaveOccurred(), "load current kubeconfig")
	if disposable && (os.Getenv("TRAINING_SERVICE_E2E_ALLOW_MUTATION") != "1" ||
		cfg.Host != os.Getenv("TRAINING_SERVICE_E2E_CLUSTER")) {
		t.Fatal("disposable tests require explicit mutation opt-in and matching cluster URL")
	}
	cfg.Timeout = 15 * time.Second
	types := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{scheme.AddToScheme, api.AddToScheme, gateway.Install} {
		g.Expect(add(types)).To(gomega.Succeed())
	}
	cli, err := client.New(cfg, client.Options{Scheme: types})
	g.Expect(err).NotTo(gomega.HaveOccurred())
	pods, err := kubernetes.NewForConfig(cfg)
	g.Expect(err).NotTo(gomega.HaveOccurred())
	c := &Cluster{Client: cli, pods: pods, OperatorNS: os.Getenv("TRAINING_SERVICE_E2E_OPERATOR_NAMESPACE")}
	if c.OperatorNS == "" {
		var list apps.DeploymentList
		g.Expect(c.List(t.Context(), &list, client.MatchingLabels{"app.kubernetes.io/name": "training-service-operator"})).
			To(gomega.Succeed(), "discover operator Deployment; set TRAINING_SERVICE_E2E_OPERATOR_NAMESPACE for scoped access")
		for _, d := range list.Items {
			if d.Name != Manager {
				continue
			}
			if c.OperatorNS != "" {
				t.Fatal("multiple managers: set TRAINING_SERVICE_E2E_OPERATOR_NAMESPACE")
			}
			c.OperatorNS = d.Namespace
		}
		if c.OperatorNS == "" {
			t.Fatal("no Training Service manager found")
		}
	}
	t.Cleanup(func() {
		if t.Failed() {
			c.Diagnostics(t)
		}
	})
	d := c.Rollout(t, c.OperatorNS, Manager)
	c.ManagerContainer = Container(t, d.Spec.Template.Spec.Containers, "manager")
	c.AppNS = os.Getenv("TRAINING_SERVICE_E2E_APPLICATIONS_NAMESPACE")
	if c.AppNS == "" {
		c.AppNS = Env(c.ManagerContainer, "APPLICATIONS_NAMESPACE")
	}
	if !disposable {
		var cr api.TrainingService
		g.Expect(c.Read(t.Context(), "", Singleton, &cr)).To(gomega.Succeed())
		if cr.Spec.AppNamespace != "" && os.Getenv("TRAINING_SERVICE_E2E_APPLICATIONS_NAMESPACE") == "" {
			c.AppNS = cr.Spec.AppNamespace
		}
		if c.AppNS == "" {
			for _, ref := range cr.Status.Inventory {
				if ref.Kind == "Deployment" && ref.Name == Name {
					c.AppNS = ref.Namespace
				}
			}
		}
	}
	if c.AppNS == "" {
		c.AppNS = "opendatahub"
	}
	return c
}

func (c *Cluster) Read(ctx context.Context, ns, name string, obj client.Object) error {
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, obj); err != nil {
		return fmt.Errorf("get %T %s/%s: %w", obj, ns, name, err)
	}
	return nil
}

func Container(t *testing.T, containers []core.Container, name string) core.Container {
	t.Helper()
	for _, ctr := range containers {
		if ctr.Name == name {
			return ctr
		}
	}
	t.Fatalf("missing container %s", name)
	return core.Container{}
}

func Env(ctr core.Container, name string) string {
	for _, v := range ctr.Env {
		if v.Name == name {
			return v.Value
		}
	}
	return ""
}

func (c *Cluster) Rollout(t *testing.T, ns, name string) *apps.Deployment {
	t.Helper()
	var d apps.Deployment
	gomega.NewWithT(t).Eventually(func() error {
		d = apps.Deployment{}
		if err := c.Read(t.Context(), ns, name, &d); err != nil {
			return err
		}
		s := d.Status
		if d.Spec.Replicas != nil && *d.Spec.Replicas > 0 && d.DeletionTimestamp == nil &&
			s.ObservedGeneration == d.Generation && s.Replicas == *d.Spec.Replicas &&
			s.UpdatedReplicas == s.Replicas && s.ReadyReplicas == s.Replicas && s.AvailableReplicas == s.Replicas {
			return nil
		}
		return fmt.Errorf("deployment %s/%s rollout incomplete: ready=%d updated=%d generation=%d observed=%d",
			ns, name, s.ReadyReplicas, s.UpdatedReplicas, d.Generation, s.ObservedGeneration)
	}, Timeout, Interval).Should(gomega.Succeed())
	return &d
}

func Ready(cr *api.TrainingService) bool {
	if cr.DeletionTimestamp != nil || cr.Status.Endpoint == "" || cr.Status.ObservedGeneration != cr.Generation {
		return false
	}
	ok := map[string]bool{}
	for _, cond := range cr.Status.Conditions {
		if cond.ObservedGeneration == cr.Generation {
			ok[cond.Type] = (cond.Type == "Ready" && cond.Status == "True") ||
				(cond.Type == "Degraded" && cond.Status == "False")
		}
	}
	return ok["Ready"] && ok["Degraded"]
}

func (c *Cluster) WaitReady(t *testing.T) *api.TrainingService {
	t.Helper()
	var cr api.TrainingService
	gomega.NewWithT(t).Eventually(func() error {
		cr = api.TrainingService{}
		if err := c.Read(t.Context(), "", Singleton, &cr); err != nil {
			return err
		}
		if !Ready(&cr) {
			return fmt.Errorf("%s not ready: phase=%s generation=%d observed=%d",
				Singleton, cr.Status.Phase, cr.Generation, cr.Status.ObservedGeneration)
		}
		return nil
	}, Timeout, Interval).Should(gomega.Succeed())
	return &cr
}
