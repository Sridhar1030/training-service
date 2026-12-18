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

package pre

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/onsi/gomega"

	"github.com/opendatahub-io/training-service/operator/test/support"
)

func TestPreUpgradeTrainingService(t *testing.T) {
	if os.Getenv("TRAINING_SERVICE_E2E_MODE") != "pre" {
		t.Skip("use test-e2e-upgrade-pre")
	}
	c := support.Connect(t, false)
	g := gomega.NewWithT(t)
	path := support.UpgradeFile(t)
	data, err := json.Marshal(c.UpgradeState(t))
	g.Expect(err).NotTo(gomega.HaveOccurred())
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	g.Expect(err).NotTo(gomega.HaveOccurred(), "use a new state file for each upgrade")
	_, err = file.Write(data)
	closeErr := file.Close()
	g.Expect(err).NotTo(gomega.HaveOccurred())
	g.Expect(closeErr).NotTo(gomega.HaveOccurred())
}
