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

	"github.com/ghchinoy/livebridge/auth"
	"github.com/ghchinoy/livebridge/interactions"
)

func TestEmbeddedDotpromptAndRegisterJSON(t *testing.T) {
	advisor := newPolicyAdvisor(context.Background(), "")
	defer advisor.reset()

	if advisor.prompt == nil {
		t.Fatal("expected embedded Dotprompt prompts/incident_policy.prompt to load")
	}

	reg := buildTwoTierRegistry(advisor)
	decls := reg.Declarations()
	if len(decls) != 2 {
		t.Fatalf("expected 2 tool declarations, got %d", len(decls))
	}
	for _, d := range decls {
		if d.ParametersJsonSchema == nil {
			t.Fatalf("expected RegisterJSON ParametersJsonSchema on %s", d.Name)
		}
	}

	if !validateDecision(PolicyDecision{
		DecisionCode:         "RB-EU-409",
		Action:               "IMMEDIATE_AUTO_ROLLBACK",
		RollbackAuthority:    "VP-ONCALL",
		IncidentCommander:    "PRIYA-SRE",
		EscalationSLAMinutes: 12,
	}) {
		t.Fatal("expected valid PolicyDecision to pass validation")
	}
}

func TestDecisionsHTTPGuard(t *testing.T) {
	advisor := newPolicyAdvisor(context.Background(), "")
	defer advisor.reset()

	boot := auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})
	guard := auth.NewServerGuard(auth.ServerGuardConfig{Bootstrap: boot})
	srv := httptest.NewServer(newAppHandler(&interactions.Client{APIKey: "test-key"}, advisor, guard))
	defer srv.Close()

	unauthResp, err := http.Get(srv.URL + "/api/decisions")
	if err != nil {
		t.Fatalf("GET /api/decisions: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status=%d, want 401", unauthResp.StatusCode)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New: %v", err)
	}
	client := &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	bootResp, err := client.Get(boot.BootstrapURL(srv.URL))
	if err != nil {
		t.Fatalf("bootstrap redeem: %v", err)
	}
	_ = bootResp.Body.Close()

	resp, err := client.Get(srv.URL + "/api/decisions")
	if err != nil {
		t.Fatalf("authenticated GET /api/decisions: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/decisions status=%d, want 200", resp.StatusCode)
	}
	var payload struct {
		Decisions []DecisionRecord `json:"decisions"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(payload.Decisions) != 0 {
		t.Fatalf("expected 0 initial decisions, got %d", len(payload.Decisions))
	}
}
