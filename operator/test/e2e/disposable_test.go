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
	"context"
	"fmt"
	"os"
	"testing"

	. "github.com/onsi/gomega"
	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	api "github.com/opendatahub-io/training-service/operator/api/v1beta1"
	"github.com/opendatahub-io/training-service/operator/test/support"
)

// Every case creates its own CR; never adopt or patch a platform singleton.
func disposable(t *testing.T) *installation {
	t.Helper()
	if os.Getenv("TRAINING_SERVICE_E2E_MODE") != "disposable" {
		t.Skip("use test-e2e-disposable on a standalone cluster")
	}
	c := support.Connect(t, true)
	return createOwned(t, c)
}

func createOwned(t *testing.T, c *support.Cluster) *installation {
	t.Helper()
	cr := &api.TrainingService{ObjectMeta: metav1.ObjectMeta{Name: support.Singleton},
		Spec: api.TrainingServiceSpec{AppNamespace: c.AppNS, Exposure: api.ExposureGateway}}
	if err := c.Create(t.Context(), cr); err != nil {
		t.Fatalf("create fresh singleton (existing installations are not supported): %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), support.Timeout)
		defer cancel()
		var current api.TrainingService
		err := c.Read(ctx, "", support.Singleton, &current)
		if apierrors.IsNotFound(err) {
			return
		}
		if err != nil {
			t.Error(err)
			return
		}
		if current.UID == cr.UID {
			remove(t, ctx, c, &current)
		}
	})
	t.Cleanup(func() {
		if t.Failed() {
			c.Diagnostics(t)
		}
	})
	i := inspect(t, c)
	NewWithT(t).Expect(i.cr.UID).To(Equal(cr.UID))
	return i
}

func remove(t *testing.T, ctx context.Context, c *support.Cluster, cr *api.TrainingService) {
	t.Helper()
	g := NewWithT(t)
	g.Expect(cr.UID).NotTo(BeEmpty())
	g.Expect(c.Delete(ctx, cr, client.Preconditions{UID: &cr.UID})).To(Succeed())
	g.Eventually(func() error {
		if err := gone(ctx, c, "", support.Singleton, &api.TrainingService{}); err != nil {
			return err
		}
		for _, ref := range cr.Status.Inventory {
			if err := gone(ctx, c, ref.Namespace, ref.Name, object(ref)); err != nil {
				return err
			}
		}
		return nil
	}, support.Timeout, support.Interval).Should(Succeed())
}

func gone(ctx context.Context, c *support.Cluster, ns, name string, obj client.Object) error {
	err := c.Read(ctx, ns, name, obj)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("%T %s/%s still exists", obj, ns, name)
}

func TestDisposableCleanupAndRecreation(t *testing.T) {
	i := disposable(t)
	NewWithT(t).Expect(i.cr.Status.Inventory).NotTo(BeEmpty())
	remove(t, t.Context(), i.Cluster, i.cr)
	next := createOwned(t, i.Cluster)
	NewWithT(t).Expect(next.cr.UID).NotTo(Equal(i.cr.UID))
	checkExposure(t, next)
}

func TestDisposableExposure(t *testing.T) {
	i := disposable(t)
	checkExposure(t, i)
	for _, mode := range []api.ExposureType{api.ExposureCluster, api.ExposureGateway} {
		i.cr.Spec.Exposure = mode
		NewWithT(t).Expect(i.Update(t.Context(), i.cr)).To(Succeed())
		uid := i.cr.UID
		i = inspect(t, i.Cluster)
		NewWithT(t).Expect(i.cr.UID).To(Equal(uid))
		NewWithT(t).Expect(i.cr.Spec.Exposure).To(Equal(mode))
		checkExposure(t, i)
	}
}

func TestDisposableResourceReconciliation(t *testing.T) {
	i := disposable(t)
	i.cr.Spec.Service = []api.ServiceResources{{Name: support.Name, Resources: core.ResourceRequirements{
		Requests: core.ResourceList{core.ResourceCPU: resource.MustParse("125m")}}}}
	g := NewWithT(t)
	g.Expect(i.Update(t.Context(), i.cr)).To(Succeed())
	next := inspect(t, i.Cluster)
	g.Expect(next.cr.UID).To(Equal(i.cr.UID))
	g.Expect(next.cr.Spec.Service).To(HaveLen(1))
	checkResources(t, next)
}

func TestDisposableFailureRecovery(t *testing.T) {
	i := disposable(t)
	g := NewWithT(t)
	// Trigger a render failure on this CR only, without a project-wide quota or pod deletion.
	i.cr.Spec.Service = []api.ServiceResources{{Name: "unsupported-service"}}
	g.Expect(i.Update(t.Context(), i.cr)).To(Succeed())
	var failed api.TrainingService
	g.Eventually(func(check Gomega) {
		failed = api.TrainingService{}
		check.Expect(i.Read(t.Context(), "", support.Singleton, &failed)).To(Succeed())
		check.Expect(failed.UID).To(Equal(i.cr.UID))
		check.Expect(failed.Status.ObservedGeneration).To(Equal(i.cr.Generation))
		check.Expect(failed.Status.Phase).To(Equal("Failed"))
		check.Expect(failed.Status.Endpoint).To(BeEmpty())
		renderFailed := false
		for _, cond := range failed.Status.Conditions {
			if cond.Type == "Ready" && cond.Status == "False" && cond.Reason == "OperandRenderFailed" {
				renderFailed = true
			}
		}
		check.Expect(renderFailed).To(BeTrue(), "expected Ready=False with OperandRenderFailed")
	}, support.Timeout, support.Interval).Should(Succeed())
	failed.Spec.Service = nil
	g.Expect(i.Update(t.Context(), &failed)).To(Succeed())
	g.Expect(i.WaitReady(t).UID).To(Equal(i.cr.UID))
}

func TestDisposableDriftRepair(t *testing.T) {
	i := disposable(t)
	g := NewWithT(t)
	var svc core.Service
	g.Expect(i.Read(t.Context(), i.AppNS, support.Name, &svc)).To(Succeed())
	g.Expect(metav1.IsControlledBy(&svc, i.cr)).To(BeTrue())
	g.Expect(i.Delete(t.Context(), &svc, client.Preconditions{UID: &svc.UID})).To(Succeed())
	g.Eventually(func(check Gomega) {
		var current core.Service
		check.Expect(i.Read(t.Context(), i.AppNS, support.Name, &current)).To(Succeed())
		check.Expect(current.UID).NotTo(Equal(svc.UID))
		check.Expect(metav1.IsControlledBy(&current, i.cr)).To(BeTrue())
	}, support.Timeout, support.Interval).Should(Succeed())
	i.WaitReady(t)
}
