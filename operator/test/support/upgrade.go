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

package support

import (
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/gomega"
)

// UpgradeState deliberately excludes credentials, manifests and arbitrary status messages.
type UpgradeState struct {
	UID          string
	SpecDigest   [sha256.Size]byte
	ManagerImage string
}

func UpgradeFile(t *testing.T) string {
	t.Helper()
	path := os.Getenv("TRAINING_SERVICE_E2E_UPGRADE_FILE")
	if !filepath.IsAbs(path) {
		t.Fatal("set TRAINING_SERVICE_E2E_UPGRADE_FILE to an absolute path shared by the two phases")
	}
	return path
}

func (c *Cluster) UpgradeState(t *testing.T) UpgradeState {
	t.Helper()
	g := gomega.NewWithT(t)
	cr := c.WaitReady(t)
	c.Rollout(t, c.AppNS, Name)
	g.Expect(cr.GetUID()).NotTo(gomega.BeEmpty())
	spec, err := json.Marshal(cr.Spec)
	g.Expect(err).NotTo(gomega.HaveOccurred())
	image := c.ManagerContainer.Image
	return UpgradeState{UID: string(cr.GetUID()), SpecDigest: sha256.Sum256(spec), ManagerImage: image}
}
