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
	"context"
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"

	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	api "github.com/opendatahub-io/training-service/operator/api/v1beta1"
)

// Never persist free-form messages, query strings, headers or request bodies.
var logFields = regexp.MustCompile(`\b(?:INFO|WARNING|WARN|ERROR|DEBUG|GET|POST|DELETE|PATCH|PUT|[1-5][0-9]{2}|` +
	`Forbidden|NotFound|Conflict|Timeout|ReconcileError)\b`)

func logSummary(line string) string {
	var record struct{ Level, Controller, ReconcileID string }
	if json.Unmarshal([]byte(line), &record) == nil {
		line = strings.ToUpper(record.Level + " " + record.Controller)
		if len(record.ReconcileID) == 36 &&
			strings.Trim(record.ReconcileID, "0123456789abcdef-") == "" {
			return strings.Join(logFields.FindAllString(line, 2), " ") + " reconcileID=" + record.ReconcileID
		}
	}
	return strings.Join(logFields.FindAllString(line, 4), " ")
}

func (c *Cluster) Diagnostics(t *testing.T) {
	t.Helper()
	c.diagnostics.Do(func() { c.report(t) })
}

func (c *Cluster) report(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var cr api.TrainingService
	if err := c.Read(ctx, "", Singleton, &cr); err == nil {
		t.Logf("CR phase=%s generation=%d observed=%d", cr.Status.Phase, cr.Generation, cr.Status.ObservedGeneration)
		for _, v := range cr.Status.Conditions {
			t.Logf("%s=%s reason=%s", v.Type, v.Status, v.Reason)
		}
	} else {
		t.Log(err)
	}
	for _, target := range []struct{ ns, label, container string }{
		{c.OperatorNS, "training-service-operator", "manager"}, {c.AppNS, Name, Name},
	} {
		if target.ns == "" {
			continue
		}
		var events core.EventList
		if err := c.List(ctx, &events, client.InNamespace(target.ns), client.Limit(100)); err != nil {
			t.Logf("events %s: %v", target.ns, err)
		}
		for _, e := range events.Items {
			if strings.HasPrefix(e.InvolvedObject.Name, Name) || e.InvolvedObject.Name == Singleton {
				t.Logf("event %s/%s %s x%d", target.ns, e.InvolvedObject.Name, e.Reason, e.Count)
			}
		}
		var pods core.PodList
		err := c.List(ctx, &pods, client.InNamespace(target.ns), client.Limit(3),
			client.MatchingLabels{"app.kubernetes.io/name": target.label})
		if err != nil {
			t.Logf("list pods %s: %v", target.ns, err)
			continue
		}
		for _, pod := range pods.Items {
			t.Logf("pod %s/%s phase=%s", target.ns, pod.Name, pod.Status.Phase)
			n, size := int64(20), int64(8192)
			req := c.pods.CoreV1().Pods(target.ns).GetLogs(pod.Name, &core.PodLogOptions{
				Container: target.container, TailLines: &n, LimitBytes: &size,
			})
			stream, err := req.Stream(ctx)
			if err != nil {
				t.Logf("pod logs unavailable: %s", apierrors.ReasonForError(err))
				continue
			}
			data, readErr := io.ReadAll(io.LimitReader(stream, 8192))
			_ = stream.Close()
			if readErr != nil {
				t.Log("log stream interrupted")
			}
			for _, line := range strings.Split(string(data), "\n") {
				if summary := logSummary(line); summary != "" {
					t.Logf("%s: %s", pod.Name, summary)
				}
			}
		}
	}
}
