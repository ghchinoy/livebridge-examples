// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ghchinoy/livebridge/auth"
	"github.com/ghchinoy/livebridge/interactions"
)

func TestStreamingFlowDispatchAndCancel(t *testing.T) {
	coord := newCoordinator(context.Background())
	defer coord.reset()

	reg := buildStreamingRegistry(coord)
	if got := len(reg.Declarations()); got != 3 {
		t.Fatalf("expected 3 streaming tool declarations, got %d", got)
	}

	start := time.Now()
	spawnRes := reg.Execute(context.Background(), "spawn_research_task", map[string]any{"topic": "inventory"})
	if spawnRes["error"] != nil {
		t.Fatalf("spawn_research_task failed: %+v", spawnRes)
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("spawn_research_task blocked for %v, want <200ms", elapsed)
	}
	if spawnRes["job_id"] != "TASK-C" {
		t.Fatalf("expected TASK-C, got %+v", spawnRes)
	}

	// Spawn and immediately cancel shipping.
	_ = reg.Execute(context.Background(), "spawn_research_task", map[string]any{"topic": "shipping"})
	cancelRes := reg.Execute(context.Background(), "cancel_research_task", map[string]any{"topic": "shipping"})
	if cancelRes["status"] != "cancelled" {
		t.Fatalf("expected cancelled status, got %+v", cancelRes)
	}

	// Wait for TASK-C (2.2s) to stream progress and complete.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		snap := coord.snapshot()
		if len(snap) == 2 && snap[1].Status == "completed" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	snap := coord.snapshot()
	if len(snap) != 2 {
		t.Fatalf("expected 2 jobs, got %d", len(snap))
	}
	if snap[0].Status != "cancelled" || snap[0].Canary != "" {
		t.Fatalf("TASK-B should stay cancelled without canary, got %+v", snap[0])
	}
	if snap[1].Status != "completed" || snap[1].Canary != "GAMA-315" || snap[1].StreamChunks < 3 {
		t.Fatalf("TASK-C should complete via Genkit streaming flow, got %+v", snap[1])
	}
}

func TestRegisterJSONSchemaDeclaration(t *testing.T) {
	coord := newCoordinator(context.Background())
	defer coord.reset()

	reg := buildStreamingRegistry(coord)
	var found bool
	for _, d := range reg.Declarations() {
		if d.Name == "spawn_research_task" {
			found = true
			if d.ParametersJsonSchema == nil {
				t.Fatalf("expected RegisterJSON to populate ParametersJsonSchema on %s", d.Name)
			}
		}
	}
	if !found {
		t.Fatal("missing spawn_research_task declaration")
	}
}

func TestJobsHTTPHandler(t *testing.T) {
	coord := newCoordinator(context.Background())
	defer coord.reset()

	boot := auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})
	guard := auth.NewServerGuard(auth.ServerGuardConfig{Bootstrap: boot})
	srv := httptest.NewServer(newAppHandler(&interactions.Client{APIKey: "test-key"}, nil, coord, guard))
	defer srv.Close()

	// Unauthenticated request is rejected by ServerGuard.
	unauthResp, err := http.Get(srv.URL + "/api/jobs")
	if err != nil {
		t.Fatalf("GET /api/jobs: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/jobs status=%d, want 401", unauthResp.StatusCode)
	}

	// Redeem loopback bootstrap token to obtain authenticated session cookie.
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New: %v", err)
	}
	client := &http.Client{
		Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	bootResp, err := client.Get(boot.BootstrapURL(srv.URL))
	if err != nil {
		t.Fatalf("bootstrap redeem: %v", err)
	}
	_ = bootResp.Body.Close()

	resp, err := client.Get(srv.URL + "/api/jobs")
	if err != nil {
		t.Fatalf("authenticated GET /api/jobs: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/jobs status=%d, want 200", resp.StatusCode)
	}
	var payload struct {
		Jobs []JobState `json:"jobs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode /api/jobs: %v", err)
	}
	if len(payload.Jobs) != 0 {
		t.Fatalf("expected 0 initial jobs, got %d", len(payload.Jobs))
	}
}
