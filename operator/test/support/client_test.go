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
	"testing"

	fwapi "github.com/opendatahub-io/odh-platform-utilities/framework/api"
	api "github.com/opendatahub-io/training-service/operator/api/v1beta1"
)

func TestReadyRequiresCurrentHealthyConditions(t *testing.T) {
	cr := &api.TrainingService{}
	cr.Generation = 2
	cr.Status.ObservedGeneration = 2
	cr.Status.Endpoint = "https://gateway.example/training"
	cr.Status.Conditions = []fwapi.Condition{
		{Type: "Ready", Status: "True", ObservedGeneration: 2},
		{Type: "Degraded", Status: "False", ObservedGeneration: 2},
	}
	if !Ready(cr) {
		t.Fatal("current, healthy CR was not ready")
	}
	cr.Status.Conditions[0].ObservedGeneration = 1
	if Ready(cr) {
		t.Fatal("accepted stale readiness")
	}
	cr.Status.Conditions[0].ObservedGeneration = 2
	cr.Status.Conditions[1].Status = "True"
	if Ready(cr) {
		t.Fatal("accepted degraded CR")
	}
}

func TestLogSummary(t *testing.T) {
	for line, want := range map[string]string{
		`{"level":"error","msg":"private","reconcileID":"private"}`: "ERROR",
		"INFO GET /training?token=private 403 Forbidden":            "INFO GET 403 Forbidden",
		"Authorization: Bearer private":                             "",
	} {
		if got := logSummary(line); got != want {
			t.Errorf("summary=%q, want %q", got, want)
		}
	}
}
