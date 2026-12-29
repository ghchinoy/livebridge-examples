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
	"strings"
	"testing"
	"time"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
)

func TestOTelSpanParentingAndGuardrail(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	coord := newOpsCoordinator(ctx, "test-placeholder")
	defer coord.closeAll()
	reg := buildRegistry(coord)

	if coord.policyPrompt == nil {
		t.Fatal("expected embedded incident_policy.prompt to load via //go:embed prompts/*")
	}

	toolCtx := auth.WithIdentity(ctx, auth.Identity{Provider: "iap", Subject: "alice@example.com"})
	toolCtx = livebridge.WithToolCallContext(toolCtx, livebridge.ToolCallContext{
		SessionID:     "sess-ops-1",
		InteractionID: "inter-ops-9",
		CallID:        "call-704",
		ToolName:      "fetch_vendor_ticket",
		Transport:     "webrtc",
	})

	res := reg.Execute(toolCtx, "fetch_vendor_ticket", map[string]any{"ticket_id": "TKT-704"})
	if res["error"] != nil {
		t.Fatalf("fetch_vendor_ticket failed: %+v", res)
	}

	parentTrace, _ := res["otel_parent_trace_id"].(string)
	genkitTrace, _ := res["genkit_trace_id"].(string)
	traceParented, _ := res["trace_parented"].(bool)
	if !traceParented || parentTrace == "" || !strings.EqualFold(parentTrace, genkitTrace) {
		t.Fatalf("expected matching OTel/Genkit trace IDs, got parent=%q genkit=%q parented=%v", parentTrace, genkitTrace, traceParented)
	}

	guarded, _ := res["guarded_comment"].(string)
	if !strings.Contains(guarded, "[REDACTED DELIMITER]") {
		t.Fatalf("expected delimiter breakout neutralization in guarded_comment:\n%s", guarded)
	}
	if !strings.Contains(guarded, "ZULU-901") {
		t.Fatalf("expected canary ZULU-901 preserved in guarded_comment:\n%s", guarded)
	}

	traces := coord.snapshotTraces("iap:alice@example.com")
	if len(traces) != 1 || !traces[0].TraceParented || traces[0].ToolName != "fetch_vendor_ticket" {
		t.Fatalf("expected 1 parented trace recorded for alice, got %+v", traces)
	}
}

func TestMultiTenantOwnerKeyIsolation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	coord := newOpsCoordinator(ctx, "test-placeholder")
	defer coord.closeAll()
	reg := buildRegistry(coord)

	aliceCtx := auth.WithIdentity(ctx, auth.Identity{Provider: "iap", Subject: "user-1"})
	bobCtx := auth.WithIdentity(ctx, auth.Identity{Provider: "ticket", Subject: "user-1"})

	// Same Subject across different Providers must remain strictly isolated via auth.OwnerKey.
	spawnRes := reg.Execute(aliceCtx, "spawn_research_task", map[string]any{"topic": "inventory"})
	if spawnRes["error"] != nil {
		t.Fatalf("alice spawn failed: %+v", spawnRes)
	}

	aliceJobs := coord.snapshotJobs(auth.OwnerKey(aliceCtx))
	bobJobs := coord.snapshotJobs(auth.OwnerKey(bobCtx))
	if len(aliceJobs) != 1 || aliceJobs[0].JobID != "TASK-C" {
		t.Fatalf("expected 1 job for alice, got %+v", aliceJobs)
	}
	if len(bobJobs) != 0 {
		t.Fatalf("expected 0 jobs leaked to bob, got %+v", bobJobs)
	}
	if coord.alertBusFor(auth.OwnerKey(aliceCtx)) == coord.alertBusFor(auth.OwnerKey(bobCtx)) {
		t.Fatal("expected distinct AlertBus instances per tenant")
	}

	// Verify bob cannot cancel alice's job.
	cancelRes := reg.Execute(bobCtx, "cancel_research_task", map[string]any{"topic": "inventory"})
	if found, _ := cancelRes["found"].(bool); found {
		t.Fatalf("bob erroneously cancelled alice's job: %+v", cancelRes)
	}
}

func TestStrictCSPWorkletAndHealthz(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	coord := newOpsCoordinator(ctx, "test-placeholder")
	defer coord.closeAll()

	boot := auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})
	guard := auth.NewServerGuard(auth.ServerGuardConfig{Bootstrap: boot, MaxConcurrentSessions: 4})
	srv := httptest.NewServer(newAppHandler(nil, nil, coord, guard))
	defer srv.Close()

	// /healthz must return 200 without auth and carry strict CSP headers.
	healthResp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	_ = healthResp.Body.Close()
	if healthResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz = %d, want 200", healthResp.StatusCode)
	}
	csp := healthResp.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self'") || strings.Contains(strings.Split(csp, ";")[1], "blob:") {
		t.Fatalf("expected strict script-src 'self' without blob:, got CSP=%q", csp)
	}

	// Unauthenticated /api/ops must return 401.
	unauthResp, err := http.Get(srv.URL + "/api/ops")
	if err != nil {
		t.Fatalf("unauthenticated GET /api/ops: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/ops = %d, want 401", unauthResp.StatusCode)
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

	// /pcm-processor.js served by browser.WorkletHandler() under same origin.
	workletResp, err := client.Get(srv.URL + "/pcm-processor.js")
	if err != nil {
		t.Fatalf("GET /pcm-processor.js: %v", err)
	}
	_ = workletResp.Body.Close()
	if workletResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /pcm-processor.js = %d, want 200", workletResp.StatusCode)
	}

	// /app.js served from same origin (zero inline scripts).
	appResp, err := client.Get(srv.URL + "/app.js")
	if err != nil {
		t.Fatalf("GET /app.js: %v", err)
	}
	_ = appResp.Body.Close()
	if appResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /app.js = %d, want 200", appResp.StatusCode)
	}

	// Authenticated /api/ops returns tenant-scoped JSON with 16-hex ownerHash.
	opsResp, err := client.Get(srv.URL + "/api/ops")
	if err != nil {
		t.Fatalf("GET /api/ops: %v", err)
	}
	defer func() { _ = opsResp.Body.Close() }()
	if opsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/ops = %d, want 200", opsResp.StatusCode)
	}
	var payload map[string]any
	if err := json.NewDecoder(opsResp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode /api/ops: %v", err)
	}
	if payload["engine"] != "genkit-go" {
		t.Fatalf("expected engine=genkit-go, got %+v", payload)
	}
	if oh, _ := payload["ownerHash"].(string); len(oh) != 16 {
		t.Fatalf("expected 16-hex ownerHash, got %q", oh)
	}
}

func TestGracefulSIGTERMDrainWithGenkit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	coord := newOpsCoordinator(ctx, "test-placeholder")
	defer coord.closeAll()
	coord.spawnTask("iap:sre@example.com", "billing")

	handler := newAppHandler(nil, nil, coord, nil)
	srv := livebridge.NewHTTPServer("127.0.0.1:0", handler)

	errCh := make(chan error, 1)
	go func() {
		errCh <- livebridge.RunHTTPServer(ctx, srv)
	}()

	time.Sleep(120 * time.Millisecond)
	start := time.Now()
	cancel()
	coord.closeAll()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("RunHTTPServer error on shutdown: %v", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("graceful drain took %v, want <1s", elapsed)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RunHTTPServer hung after context cancellation")
	}
}

func TestHardeningHostGuardOriginChecksAndAuthConfig(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	coord := newOpsCoordinator(ctx, "test-placeholder")
	defer coord.closeAll()

	boot := auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})
	guard := auth.NewServerGuard(auth.ServerGuardConfig{
		Bootstrap:             boot,
		MaxConcurrentSessions: 4,
		EnableAuthConfig:      true,
	})
	srv := httptest.NewServer(newAppHandler(nil, nil, coord, guard))
	defer srv.Close()

	// 1. DNS rebinding on /healthz must return 421 Misdirected Request.
	rebindReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/healthz", nil)
	rebindReq.Host = "evil.example"
	rebindResp, err := http.DefaultClient.Do(rebindReq)
	if err != nil {
		t.Fatalf("rebind /healthz: %v", err)
	}
	_ = rebindResp.Body.Close()
	if rebindResp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("rebind /healthz = %d, want 421", rebindResp.StatusCode)
	}

	// Authenticate client via one-time loopback bootstrap.
	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	bootResp, err := client.Get(boot.BootstrapURL(srv.URL))
	if err != nil {
		t.Fatalf("bootstrap redeem: %v", err)
	}
	_ = bootResp.Body.Close()

	// 2. /api/auth-config must be mounted and return 200.
	cfgResp, err := client.Get(srv.URL + "/api/auth-config")
	if err != nil {
		t.Fatalf("GET /api/auth-config: %v", err)
	}
	_ = cfgResp.Body.Close()
	if cfgResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/auth-config = %d, want 200", cfgResp.StatusCode)
	}

	// 3. Cross-origin POST /api/ops/reset must return 403 Forbidden.
	csrfReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/ops/reset", nil)
	csrfReq.Header.Set("Origin", "https://evil.example")
	csrfResp, err := client.Do(csrfReq)
	if err != nil {
		t.Fatalf("cross-origin POST /api/ops/reset: %v", err)
	}
	_ = csrfResp.Body.Close()
	if csrfResp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin POST /api/ops/reset = %d, want 403", csrfResp.StatusCode)
	}

	// 4. Non-JSON POST /api/ops/spawn must return 415 Unsupported Media Type.
	badCTReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/ops/spawn", strings.NewReader(`{"topic":"billing"}`))
	badCTReq.Header.Set("Content-Type", "text/plain")
	badCTResp, err := client.Do(badCTReq)
	if err != nil {
		t.Fatalf("non-JSON POST /api/ops/spawn: %v", err)
	}
	_ = badCTResp.Body.Close()
	if badCTResp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("non-JSON POST /api/ops/spawn = %d, want 415", badCTResp.StatusCode)
	}
}
