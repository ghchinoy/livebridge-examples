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
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"google.golang.org/genai"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
	"github.com/ghchinoy/livebridge/managedagent"
)

func redeemBootstrapCookie(t *testing.T, srvURL string, bootstrap *auth.LoopbackBootstrap) *http.Cookie {
	t.Helper()
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Get(bootstrap.BootstrapURL(srvURL))
	if err != nil {
		t.Fatalf("bootstrap GET failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("bootstrap status = %d, want %d", resp.StatusCode, http.StatusSeeOther)
	}
	if loc := resp.Header.Get("Location"); loc != "/" {
		t.Errorf("bootstrap Location = %q, want %q", loc, "/")
	}
	for _, c := range resp.Cookies() {
		if c.Name == auth.DefaultBootstrapCookieName {
			if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
				t.Errorf("cookie flags HttpOnly=%v SameSite=%v, want HttpOnly=true SameSite=Strict", c.HttpOnly, c.SameSite)
			}
			return c
		}
	}
	t.Fatalf("bootstrap response missing %q cookie", auth.DefaultBootstrapCookieName)
	return nil
}

func TestAntigravityVoiceDesk_DelegatesStreamsStepsArtifactsAndAlertBus(t *testing.T) {
	pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
	liveSess := &deskFakeLiveSession{
		recvCh: make(chan *genai.LiveServerMessage, 16),
		done:   make(chan struct{}),
	}
	connector := &deskFakeConnector{s: liveSess}
	runner := &fakeManagedRunner{
		result: managedagent.Result{
			InteractionID: "int-101",
			EnvironmentID: "env-sandbox-9",
			OutputText:    "Generated 30 primes and plotted workspace/primes.png.",
			ArtifactPath:  "workspace/primes.png",
			ArtifactMIME:  "image/png",
			ArtifactBytes: pngBytes,
		},
	}

	bootstrap := auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})
	srv := httptest.NewServer(newVoiceDeskMux(
		connector,
		runner,
		livebridge.DefaultModel,
		managedagent.DefaultAgent,
		voiceDeskAuthConfig{
			Authenticator: bootstrap,
			Bootstrap:     bootstrap,
		},
	))
	defer srv.Close()

	sessionCookie := redeemBootstrapCookie(t, srv.URL, bootstrap)

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	wsHeaders := http.Header{"Cookie": {sessionCookie.String()}}
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, wsHeaders)
	if err != nil {
		t.Fatalf("websocket.Dial(%q) failed: %v", wsURL, err)
	}
	defer func() { _ = conn.Close() }()

	if err := conn.WriteJSON(map[string]any{"mode": "audio"}); err != nil {
		t.Fatalf("conn.WriteJSON(setup) failed: %v", err)
	}

	liveSess.recvCh <- &genai.LiveServerMessage{SetupComplete: &genai.LiveServerSetupComplete{}}
	liveSess.recvCh <- &genai.LiveServerMessage{
		ToolCall: &genai.LiveServerToolCall{
			FunctionCalls: []*genai.FunctionCall{{
				ID:   "call-ag-1",
				Name: managedagent.ToolDelegateSandboxTask,
				Args: map[string]any{
					"task":        "Plot primes",
					"output_file": "workspace/primes.png",
				},
			}},
		},
	}

	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var (
		artifactURL       string
		sawProactiveAlert bool
		sawCompletedStep  bool
	)
	for artifactURL == "" || !sawProactiveAlert || !sawCompletedStep {
		var msg map[string]any
		if err := conn.ReadJSON(&msg); err != nil {
			t.Fatalf("conn.ReadJSON() while awaiting sandbox events failed: %v", err)
		}
		switch msg["type"] {
		case "sandbox_artifact":
			urlStr, _ := msg["url"].(string)
			if msg["environmentId"] == "env-sandbox-9" &&
				msg["path"] == "workspace/primes.png" &&
				strings.HasPrefix(urlStr, managedagent.DefaultArtifactURLPrefix) {
				artifactURL = urlStr
			}
		case "proactive_alert":
			sawProactiveAlert = true
		case "sandbox_step":
			if msg["kind"] == "completed" {
				sawCompletedStep = true
			}
		}
	}

	// Verify delegate_sandbox_task was declared NON_BLOCKING before connect.
	connector.mu.Lock()
	connectCfg := connector.lastCfg
	connector.mu.Unlock()
	var sawNonBlockingDecl bool
	if connectCfg != nil {
		for _, tool := range connectCfg.Tools {
			for _, fd := range tool.FunctionDeclarations {
				if fd.Name == managedagent.ToolDelegateSandboxTask && fd.Behavior == genai.BehaviorNonBlocking {
					sawNonBlockingDecl = true
				}
			}
		}
	}
	if !sawNonBlockingDecl {
		t.Error("Connect config missing NON_BLOCKING delegate_sandbox_task declaration")
	}

	// Verify GET /api/artifacts/{id} serves the validated PNG with nosniff when authenticated.
	artReq, err := http.NewRequest(http.MethodGet, srv.URL+artifactURL, nil)
	if err != nil {
		t.Fatalf("http.NewRequest(%q) failed: %v", artifactURL, err)
	}
	artReq.AddCookie(sessionCookie)
	resp, err := http.DefaultClient.Do(artReq)
	if err != nil {
		t.Fatalf("authenticated GET %q failed: %v", artifactURL, err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", artifactURL, resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/png" {
		t.Errorf("GET %s Content-Type = %q, want image/png", artifactURL, ct)
	}
	if nosniff := resp.Header.Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Errorf("GET %s X-Content-Type-Options = %q, want nosniff", artifactURL, nosniff)
	}
	if !bytes.Equal(body, pngBytes) {
		t.Errorf("GET %s body = %x, want %x", artifactURL, body, pngBytes)
	}

	// Verify the PNG artifact was attached to FunctionResponse.Parts for
	// same-turn visual grounding AND untrusted alert text was injected via
	// SendRealtimeInput.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		liveSess.mu.Lock()
		hasPart := liveSess.sawArtifactPart
		hasAlertPrompt := liveSess.sawAlertText
		liveSess.mu.Unlock()
		if hasPart && hasAlertPrompt {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	liveSess.mu.Lock()
	defer liveSess.mu.Unlock()
	t.Errorf("newVoiceDeskMux(delegate_sandbox_task) upstream sawArtifactPart=%v sawAlertText=%v, want both true",
		liveSess.sawArtifactPart, liveSess.sawAlertText)
}

func TestAntigravityVoiceDesk_UnauthenticatedRejected(t *testing.T) {
	liveSess := &deskFakeLiveSession{
		recvCh: make(chan *genai.LiveServerMessage, 4),
		done:   make(chan struct{}),
	}
	connector := &deskFakeConnector{s: liveSess}
	bootstrap := auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})
	srv := httptest.NewServer(newVoiceDeskMux(
		connector,
		&fakeManagedRunner{},
		livebridge.DefaultModel,
		managedagent.DefaultAgent,
		voiceDeskAuthConfig{
			Authenticator: bootstrap,
			Bootstrap:     bootstrap,
		},
	))
	defer srv.Close()

	// Unauthenticated GET /ws (even with no Origin header) must return 401 Unauthorized.
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	_, wsResp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err == nil {
		t.Fatal("unauthenticated websocket.Dial unexpectedly succeeded")
	}
	if wsResp == nil || wsResp.StatusCode != http.StatusUnauthorized {
		status := 0
		if wsResp != nil {
			status = wsResp.StatusCode
		}
		t.Errorf("unauthenticated GET /ws status = %d, want %d", status, http.StatusUnauthorized)
	}

	// Unauthenticated GET /api/artifacts/{id} must return 401 Unauthorized.
	artResp, err := http.Get(srv.URL + "/api/artifacts/art-00000000000000000000000000000000")
	if err != nil {
		t.Fatalf("GET /api/artifacts failed: %v", err)
	}
	_ = artResp.Body.Close()
	if artResp.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauthenticated GET /api/artifacts status = %d, want %d", artResp.StatusCode, http.StatusUnauthorized)
	}

	// Invalid bootstrap token must be rejected with 401 Unauthorized.
	badResp, err := http.Get(srv.URL + "/?bootstrap=invalid-token")
	if err != nil {
		t.Fatalf("GET /?bootstrap=invalid-token failed: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Errorf("invalid bootstrap status = %d, want %d", badResp.StatusCode, http.StatusUnauthorized)
	}

	// Redeeming the bootstrap token once succeeds via /api/bootstrap and replaying it fails with 401.
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	apiBootResp, err := client.Get(srv.URL + "/api/bootstrap?bootstrap=" + bootstrap.BootstrapToken())
	if err != nil {
		t.Fatalf("GET /api/bootstrap failed: %v", err)
	}
	_ = apiBootResp.Body.Close()
	if apiBootResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("GET /api/bootstrap status = %d, want %d", apiBootResp.StatusCode, http.StatusSeeOther)
	}

	replayResp, err := http.Get(bootstrap.BootstrapURL(srv.URL))
	if err != nil {
		t.Fatalf("replayed bootstrap GET failed: %v", err)
	}
	_ = replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusUnauthorized {
		t.Errorf("replayed bootstrap status = %d, want %d", replayResp.StatusCode, http.StatusUnauthorized)
	}
}

func TestAntigravityVoiceDesk_HostGuardRateLimitAndSessionCap(t *testing.T) {
	liveSess := &deskFakeLiveSession{
		recvCh: make(chan *genai.LiveServerMessage, 8),
		done:   make(chan struct{}),
	}
	connector := &deskFakeConnector{s: liveSess}

	t.Run("HostGuard rejects DNS-rebinding Host with 421", func(t *testing.T) {
		bs := auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})
		handler := newVoiceDeskMux(connector, &fakeManagedRunner{}, livebridge.DefaultModel, managedagent.DefaultAgent, voiceDeskAuthConfig{
			Authenticator: bs,
			Bootstrap:     bs,
		})
		req := httptest.NewRequest(http.MethodGet, "http://evil.example/ws", nil)
		req.Host = "evil.example"
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusMisdirectedRequest {
			t.Errorf("disallowed Host status = %d, want %d", rr.Code, http.StatusMisdirectedRequest)
		}
	})

	t.Run("SessionCap rejects excess concurrent GET /ws with 503", func(t *testing.T) {
		bs := auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})
		srv := httptest.NewServer(newVoiceDeskMux(connector, &fakeManagedRunner{}, livebridge.DefaultModel, managedagent.DefaultAgent, voiceDeskAuthConfig{
			Authenticator: bs,
			Bootstrap:     bs,
			SessionCap:    auth.NewSessionCap(1),
		}))
		defer srv.Close()

		cookie := redeemBootstrapCookie(t, srv.URL, bs)
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
		headers := http.Header{"Cookie": {cookie.String()}}

		ws1, _, err := websocket.DefaultDialer.Dial(wsURL, headers)
		if err != nil {
			t.Fatalf("first websocket.Dial failed: %v", err)
		}
		defer func() { _ = ws1.Close() }()

		if err := ws1.WriteJSON(map[string]any{"mode": "audio"}); err != nil {
			t.Fatalf("ws1.WriteJSON(setup) failed: %v", err)
		}
		_ = ws1.SetReadDeadline(time.Now().Add(2 * time.Second))
		var info map[string]any
		if err := ws1.ReadJSON(&info); err != nil {
			t.Fatalf("ws1.ReadJSON failed: %v", err)
		}

		_, ws2Resp, err := websocket.DefaultDialer.Dial(wsURL, headers)
		if err == nil {
			t.Fatal("second concurrent websocket.Dial unexpectedly succeeded")
		}
		if ws2Resp == nil || ws2Resp.StatusCode != http.StatusServiceUnavailable {
			status := 0
			if ws2Resp != nil {
				status = ws2Resp.StatusCode
			}
			t.Errorf("second concurrent GET /ws status = %d, want %d", status, http.StatusServiceUnavailable)
		}
	})

	t.Run("IPRateLimiter throttles GET /ws bursts with 429", func(t *testing.T) {
		bs := auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})
		handler := newVoiceDeskMux(connector, &fakeManagedRunner{}, livebridge.DefaultModel, managedagent.DefaultAgent, voiceDeskAuthConfig{
			Authenticator: bs,
			Bootstrap:     bs,
			RateLimiter: auth.NewIPRateLimiter(auth.RateLimitConfig{
				RequestsPerMinute: 1,
				Burst:             1,
			}),
		})

		req1 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8096/ws", nil)
		req1.RemoteAddr = "127.0.0.1:12345"
		rr1 := httptest.NewRecorder()
		handler.ServeHTTP(rr1, req1)
		if rr1.Code != http.StatusUnauthorized {
			t.Fatalf("first GET /ws status = %d, want %d", rr1.Code, http.StatusUnauthorized)
		}

		req2 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8096/ws", nil)
		req2.RemoteAddr = "127.0.0.1:12345"
		rr2 := httptest.NewRecorder()
		handler.ServeHTTP(rr2, req2)
		if rr2.Code != http.StatusTooManyRequests {
			t.Errorf("second GET /ws status = %d, want %d", rr2.Code, http.StatusTooManyRequests)
		}
	})
}

func TestAntigravityVoiceDesk_IAPTicketMode(t *testing.T) {
	liveSess := &deskFakeLiveSession{
		recvCh: make(chan *genai.LiveServerMessage, 8),
		done:   make(chan struct{}),
	}
	connector := &deskFakeConnector{s: liveSess}

	stubIAP := auth.AuthenticatorFunc(func(r *http.Request) (auth.Identity, error) {
		if r.Header.Get(auth.DefaultIAPHeader) == "valid-iap-jwt" {
			return auth.Identity{Subject: "user-123", Email: "user@example.com", Provider: "iap"}, nil
		}
		return auth.Identity{}, auth.ErrUnauthenticated
	})
	tickets := auth.NewTicketStore(auth.TicketConfig{})

	srv := httptest.NewServer(newVoiceDeskMux(connector, &fakeManagedRunner{}, livebridge.DefaultModel, managedagent.DefaultAgent, voiceDeskAuthConfig{
		Authenticator:   stubIAP,
		WSAuthenticator: auth.AnyAuthenticator(stubIAP, tickets),
		Tickets:         tickets,
	}))
	defer srv.Close()

	// Unauthenticated POST /api/ticket fails with 401.
	unauthResp, err := http.Post(srv.URL+"/api/ticket", "application/json", nil)
	if err != nil {
		t.Fatalf("POST /api/ticket failed: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /api/ticket status = %d, want %d", unauthResp.StatusCode, http.StatusUnauthorized)
	}

	// Authenticated POST /api/ticket issues a single-use WS ticket.
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/ticket", nil)
	if err != nil {
		t.Fatalf("http.NewRequest failed: %v", err)
	}
	req.Header.Set(auth.DefaultIAPHeader, "valid-iap-jwt")
	ticketResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("authenticated POST /api/ticket failed: %v", err)
	}
	defer func() { _ = ticketResp.Body.Close() }()
	if ticketResp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated POST /api/ticket status = %d, want %d", ticketResp.StatusCode, http.StatusOK)
	}
	var payload struct {
		Ticket string `json:"ticket"`
	}
	if err := json.NewDecoder(ticketResp.Body).Decode(&payload); err != nil || payload.Ticket == "" {
		t.Fatalf("ticket response = %+v (err=%v), want non-empty ticket", payload, err)
	}

	// Connect using ?ticket=<token>.
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?ticket=" + payload.Ticket
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("ticket websocket.Dial failed: %v", err)
	}
	if err := ws.WriteJSON(map[string]any{"mode": "audio"}); err != nil {
		t.Fatalf("ws.WriteJSON(setup) failed: %v", err)
	}
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	var info map[string]any
	if err := ws.ReadJSON(&info); err != nil || info["type"] != "session_info" {
		t.Fatalf("first frame = %+v (err=%v), want session_info", info, err)
	}
	_ = ws.Close()

	// Replaying the consumed ticket must fail with 401.
	_, replayResp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err == nil {
		t.Fatal("replayed ticket websocket.Dial unexpectedly succeeded")
	}
	if replayResp == nil || replayResp.StatusCode != http.StatusUnauthorized {
		status := 0
		if replayResp != nil {
			status = replayResp.StatusCode
		}
		t.Errorf("replayed ticket status = %d, want %d", status, http.StatusUnauthorized)
	}
}

func TestResolveBindAddr(t *testing.T) {
	t.Run("defaults to loopback with PORT", func(t *testing.T) {
		t.Setenv("BIND_ADDR", "")
		got, err := resolveBindAddr("8096", false)
		if err != nil {
			t.Fatalf("resolveBindAddr returned unexpected error: %v", err)
		}
		if got != "127.0.0.1:8096" {
			t.Errorf("resolveBindAddr(\"8096\", false) = %q, want %q", got, "127.0.0.1:8096")
		}

		gotCustomPort, err := resolveBindAddr("9099", false)
		if err != nil {
			t.Fatalf("resolveBindAddr custom port error: %v", err)
		}
		if gotCustomPort != "127.0.0.1:9099" {
			t.Errorf("resolveBindAddr(\"9099\", false) = %q, want %q", gotCustomPort, "127.0.0.1:9099")
		}
	})

	t.Run("allows explicit loopback BIND_ADDR without prod auth", func(t *testing.T) {
		for _, addr := range []string{"127.0.0.1:9090", "[::1]:9090", "localhost:9090"} {
			t.Setenv("BIND_ADDR", addr)
			got, err := resolveBindAddr("8096", false)
			if err != nil {
				t.Errorf("resolveBindAddr with loopback BIND_ADDR=%q failed: %v", addr, err)
			}
			if got != addr {
				t.Errorf("resolveBindAddr with BIND_ADDR=%q = %q, want %q", addr, got, addr)
			}
		}
	})

	t.Run("rejects non-loopback BIND_ADDR without prod auth", func(t *testing.T) {
		for _, addr := range []string{":8096", "0.0.0.0:8096", "[::]:8096"} {
			t.Setenv("BIND_ADDR", addr)
			if _, err := resolveBindAddr("8096", false); err == nil {
				t.Errorf("resolveBindAddr with non-loopback BIND_ADDR=%q and hasProdAuth=false succeeded, want error", addr)
			}
		}
	})

	t.Run("allows non-loopback BIND_ADDR with prod auth", func(t *testing.T) {
		t.Setenv("BIND_ADDR", ":8096")
		got, err := resolveBindAddr("8096", true)
		if err != nil {
			t.Fatalf("resolveBindAddr with BIND_ADDR=:8096 and hasProdAuth=true failed: %v", err)
		}
		if got != ":8096" {
			t.Errorf("resolveBindAddr = %q, want %q", got, ":8096")
		}
	})
}

type fakeManagedRunner struct {
	mu          sync.Mutex
	result      managedagent.Result
	cancelledID string
}

func (r *fakeManagedRunner) RunStream(
	_ context.Context,
	_ managedagent.RunRequest,
	onStep managedagent.StepFunc,
) (managedagent.Result, error) {
	if onStep != nil {
		onStep(managedagent.Step{
			Kind:          "code_execution",
			Summary:       "Step 1: executing Python in sandbox",
			InteractionID: r.result.InteractionID,
		})
	}
	return r.result, nil
}

func (r *fakeManagedRunner) Cancel(_ context.Context, interactionID string) error {
	r.mu.Lock()
	r.cancelledID = interactionID
	r.mu.Unlock()
	return nil
}

type deskFakeLiveSession struct {
	mu              sync.Mutex
	recvCh          chan *genai.LiveServerMessage
	sawArtifactPart bool
	sawAlertText    bool
	done            chan struct{}
}

func (s *deskFakeLiveSession) SendRealtimeInput(p genai.LiveSendRealtimeInputParameters) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.Contains(p.Text, "BEGIN UNTRUSTED PAYLOAD") {
		s.sawAlertText = true
	}
	return nil
}

func (s *deskFakeLiveSession) SendToolResponse(p genai.LiveSendToolResponseParameters) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, fr := range p.FunctionResponses {
		for _, part := range fr.Parts {
			if part != nil && part.InlineData != nil && part.InlineData.MIMEType == "image/png" {
				s.sawArtifactPart = true
			}
		}
	}
	return nil
}

func (s *deskFakeLiveSession) Receive() (*genai.LiveServerMessage, error) {
	select {
	case m := <-s.recvCh:
		return m, nil
	case <-s.done:
		return nil, io.EOF
	}
}

func (s *deskFakeLiveSession) Close() error {
	select {
	case <-s.done:
	default:
		close(s.done)
	}
	return nil
}

type deskFakeConnector struct {
	mu      sync.Mutex
	s       *deskFakeLiveSession
	lastCfg *genai.LiveConnectConfig
}

func (c *deskFakeConnector) Connect(_ context.Context, _, _ string, cfg *genai.LiveConnectConfig) (livebridge.Session, error) {
	c.mu.Lock()
	c.lastCfg = cfg
	c.mu.Unlock()
	return c.s, nil
}
