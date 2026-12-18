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

package post

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/onsi/gomega"

	"github.com/opendatahub-io/training-service/operator/test/support"
)

func TestPostUpgradeTrainingService(t *testing.T) {
	if os.Getenv("TRAINING_SERVICE_E2E_MODE") != "post" {
		t.Skip("use test-e2e-upgrade-post")
	}
	c := support.Connect(t, false)
	g := gomega.NewWithT(t)
	path := support.UpgradeFile(t)
	data, err := os.ReadFile(path)
	g.Expect(err).NotTo(gomega.HaveOccurred())
	var before support.UpgradeState
	g.Expect(json.Unmarshal(data, &before)).To(gomega.Succeed())
	g.Expect(before.ManagerImage).NotTo(gomega.BeEmpty())
	after := c.UpgradeState(t)
	g.Expect(after.ManagerImage).NotTo(gomega.Equal(before.ManagerImage), "manager image did not change")
	g.Expect(after.UID).To(gomega.Equal(before.UID), "upgrade replaced the TrainingService CR")
	g.Expect(after.SpecDigest).To(gomega.Equal(before.SpecDigest), "upgrade changed the TrainingService spec")
}
