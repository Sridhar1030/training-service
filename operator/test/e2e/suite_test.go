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
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/onsi/gomega"
	apps "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"

	api "github.com/opendatahub-io/training-service/operator/api/v1beta1"
	"github.com/opendatahub-io/training-service/operator/test/support"
)

type installation struct {
	*support.Cluster
	cr         *api.TrainingService
	deployment *apps.Deployment
	config     map[string]string
}

func installed(t *testing.T) *installation {
	t.Helper()
	if os.Getenv("TRAINING_SERVICE_E2E_MODE") != "installed" {
		t.Skip("use make test-e2e-operator")
	}
	c := support.Connect(t, false)
	return inspect(t, c)
}

func inspect(t *testing.T, c *support.Cluster) *installation {
	t.Helper()
	cr := c.WaitReady(t)
	d := c.Rollout(t, c.AppNS, support.Name)
	var cm core.ConfigMap
	gomega.NewWithT(t).Expect(c.Read(t.Context(), c.OperatorNS, "training-service-operator-config", &cm)).
		To(gomega.Succeed())
	return &installation{c, cr, d, cm.Data}
}

// Only send unauthenticated readiness probes. The Python suite handles scoped credentials.
func probe(t *testing.T, endpoint string) {
	t.Helper()
	g := gomega.NewWithT(t)
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && u.Scheme != "http") {
		t.Fatal("invalid readiness URL")
	}
	roots, err := x509.SystemCertPool()
	g.Expect(err).NotTo(gomega.HaveOccurred())
	if file := os.Getenv("TRAINING_SERVICE_CA_BUNDLE"); file != "" {
		pem, err := os.ReadFile(file)
		g.Expect(err).NotTo(gomega.HaveOccurred())
		g.Expect(roots.AppendCertsFromPEM(pem)).To(gomega.BeTrue(), "invalid CA bundle")
	}
	h := http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer h.CloseIdleConnections()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, u.JoinPath("readyz").String(), nil)
	g.Expect(err).NotTo(gomega.HaveOccurred())
	resp, err := h.Do(req)
	g.Expect(err).NotTo(gomega.HaveOccurred())
	defer func() { _ = resp.Body.Close() }()
	g.Expect(resp.StatusCode).To(gomega.Equal(http.StatusOK), "GET /readyz")
	var body struct{ Status string }
	g.Expect(json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&body)).To(gomega.Succeed())
	g.Expect(body.Status).To(gomega.Equal("ok"))
}
