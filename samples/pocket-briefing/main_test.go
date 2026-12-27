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
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"google.golang.org/genai"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
)

func bootstrapClient(t *testing.T, srv *httptest.Server, boot *auth.LoopbackBootstrap) (*http.Client, http.Header) {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New failed: %v", err)
	}
	client := &http.Client{
		Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Get(boot.BootstrapURL(srv.URL))
	if err != nil {
		t.Fatalf("GET bootstrap URL failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("bootstrap redemption status = %d, want %d", resp.StatusCode, http.StatusSeeOther)
	}
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("url.Parse(%q) failed: %v", srv.URL, err)
	}
	var cookiePairs []string
	for _, c := range jar.Cookies(u) {
		cookiePairs = append(cookiePairs, c.Name+"="+c.Value)
	}
	if len(cookiePairs) == 0 {
		t.Fatal("expected bootstrap redemption to set a session cookie")
	}
	wsHeaders := http.Header{"Cookie": []string{strings.Join(cookiePairs, "; ")}}
	return client, wsHeaders
}

func TestPocketBriefing_InboxScanMemoAlertAndActionItem(t *testing.T) {
	sess := &briefingFakeSession{recvCh: make(chan *genai.LiveServerMessage, 8), done: make(chan struct{})}
	alerts := livebridge.NewAlertBus(8)
	store := &actionStore{}

	// Verify inbox directory scanner publishes new .md memos onto AlertBus.
	inbox := t.TempDir()
	seen := make(map[string]time.Time)
	scanInboxOnce(inbox, seen, false, alerts)
	if err := os.WriteFile(filepath.Join(inbox, "deploy.md"), []byte("Canary green."), 0o644); err != nil {
		t.Fatalf("os.WriteFile(deploy.md) failed: %v", err)
	}
	scanInboxOnce(inbox, seen, true, alerts)

	boot := auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})
	srv := httptest.NewServer(newBriefingHandler(briefingFakeConnector{s: sess}, alerts, store, livebridge.DefaultModel, briefingOptions{
		bootstrap: boot,
	}))
	defer srv.Close()

	client, wsHeaders := bootstrapClient(t, srv, boot)

	// Verify embedded /livebridge.js is served to authenticated session.
	jsResp, err := client.Get(srv.URL + "/livebridge.js")
	if err != nil {
		t.Fatalf("http.Get(/livebridge.js) failed: %v", err)
	}
	_ = jsResp.Body.Close()
	if jsResp.StatusCode != http.StatusOK {
		t.Errorf("newBriefingHandler(GET /livebridge.js) status = %d, want %d", jsResp.StatusCode, http.StatusOK)
	}

	// Connect WebSocket -> SetupComplete flushes queued inbox file alert.
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/live"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, wsHeaders)
	if err != nil {
		t.Fatalf("websocket.Dial(%q) failed: %v", wsURL, err)
	}
	defer func() { _ = conn.Close() }()

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var info map[string]any
	if err := conn.ReadJSON(&info); err != nil || info["type"] != "session_info" {
		t.Fatalf("newBriefingHandler(/ws/live) first frame = %+v (err=%v), want session_info", info, err)
	}

	sess.recvCh <- &genai.LiveServerMessage{SetupComplete: &genai.LiveServerSetupComplete{}}

	var alertMsg map[string]any
	if err := conn.ReadJSON(&alertMsg); err != nil || alertMsg["summary"] != "deploy.md" {
		t.Fatalf("newBriefingHandler(inbox backlog) frame = %+v (err=%v), want summary=\"deploy.md\"", alertMsg, err)
	}

	// Trigger save_action_item tool and verify GET /api/actions reflects it.
	sess.recvCh <- &genai.LiveServerMessage{
		ToolCall: &genai.LiveServerToolCall{
			FunctionCalls: []*genai.FunctionCall{{
				ID:   "act-call-1",
				Name: "save_action_item",
				Args: map[string]any{"task": "Promote canary to 100%", "owner": "sre"},
			}},
		},
	}

	var toolMsg map[string]any
	if err := conn.ReadJSON(&toolMsg); err != nil || toolMsg["type"] != "tool_call" {
		t.Fatalf("newBriefingHandler(save_action_item) frame = %+v (err=%v), want tool_call", toolMsg, err)
	}

	// Also verify POST /api/memo succeeds with authenticated session cookie.
	memoBody, _ := json.Marshal(memoPayload{From: "ops", Subject: "All clear", Body: "Done"})
	memoResp, err := client.Post(srv.URL+"/api/memo", "application/json", bytes.NewReader(memoBody))
	if err != nil {
		t.Fatalf("http.Post(/api/memo) failed: %v", err)
	}
	_ = memoResp.Body.Close()
	if memoResp.StatusCode != http.StatusOK {
		t.Errorf("newBriefingHandler(POST /api/memo) status = %d, want %d", memoResp.StatusCode, http.StatusOK)
	}

	actionsResp, err := client.Get(srv.URL + "/api/actions")
	if err != nil {
		t.Fatalf("http.Get(/api/actions) failed: %v", err)
	}
	var actions []actionItem
	_ = json.NewDecoder(actionsResp.Body).Decode(&actions)
	_ = actionsResp.Body.Close()
	if len(actions) != 1 || actions[0].Task != "Promote canary to 100%" {
		t.Errorf("newBriefingHandler(GET /api/actions) = %+v, want [Promote canary to 100%%]", actions)
	}
}

type briefingFakeSession struct {
	recvCh chan *genai.LiveServerMessage
	done   chan struct{}
}

func (s *briefingFakeSession) SendRealtimeInput(genai.LiveSendRealtimeInputParameters) error {
	return nil
}
func (s *briefingFakeSession) SendToolResponse(genai.LiveSendToolResponseParameters) error {
	return nil
}
func (s *briefingFakeSession) Receive() (*genai.LiveServerMessage, error) {
	select {
	case m := <-s.recvCh:
		return m, nil
	case <-s.done:
		return nil, io.EOF
	}
}
func (s *briefingFakeSession) Close() error {
	select {
	case <-s.done:
	default:
		close(s.done)
	}
	return nil
}

type briefingFakeConnector struct{ s *briefingFakeSession }

func (c briefingFakeConnector) Connect(context.Context, string, string, *genai.LiveConnectConfig) (livebridge.Session, error) {
	return c.s, nil
}

func TestPocketBriefing_AuthLoopbackHostGuardAndScopedSessionCap(t *testing.T) {
	if got := listenAddr("8094"); got != "127.0.0.1:8094" {
		t.Fatalf("listenAddr(\"8094\") = %q, want %q", got, "127.0.0.1:8094")
	}

	sess := &briefingFakeSession{recvCh: make(chan *genai.LiveServerMessage, 4), done: make(chan struct{})}
	alerts := livebridge.NewAlertBus(8)
	store := &actionStore{}
	boot := auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})

	srv := httptest.NewServer(newBriefingHandler(briefingFakeConnector{s: sess}, alerts, store, livebridge.DefaultModel, briefingOptions{
		sessionCap: auth.NewSessionCap(1),
		bootstrap:  boot,
	}))
	defer srv.Close()

	// Foreign Host header must be rejected with 421 Misdirected Request.
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/", nil)
	if err != nil {
		t.Fatalf("http.NewRequest failed: %v", err)
	}
	req.Host = "evil.example.com"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET / with foreign host failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("foreign Host status = %d, want %d", resp.StatusCode, http.StatusMisdirectedRequest)
	}

	client, wsHeaders := bootstrapClient(t, srv, boot)

	// Replaying the single-use bootstrap URL must fail with 401 Unauthorized.
	replayResp, err := http.Get(boot.BootstrapURL(srv.URL))
	if err != nil {
		t.Fatalf("replay GET bootstrap URL failed: %v", err)
	}
	_ = replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bootstrap replay status = %d, want %d", replayResp.StatusCode, http.StatusUnauthorized)
	}

	// Open 1 authenticated WebSocket session to saturate SessionCap(1).
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/live"
	conn1, _, err := websocket.DefaultDialer.Dial(wsURL, wsHeaders)
	if err != nil {
		t.Fatalf("first websocket.Dial failed: %v", err)
	}
	defer func() { _ = conn1.Close() }()

	_ = conn1.SetReadDeadline(time.Now().Add(2 * time.Second))
	var info map[string]any
	if err := conn1.ReadJSON(&info); err != nil {
		t.Fatalf("read session_info: %v", err)
	}

	// Second concurrent authenticated WebSocket upgrade must be rejected with 503 Service Unavailable.
	_, wsResp, err := websocket.DefaultDialer.Dial(wsURL, wsHeaders)
	if err == nil {
		t.Fatal("expected second concurrent WebSocket dial to fail under SessionCap(1)")
	}
	if wsResp == nil || wsResp.StatusCode != http.StatusServiceUnavailable {
		status := 0
		if wsResp != nil {
			status = wsResp.StatusCode
		}
		t.Fatalf("second WS status = %d, want %d", status, http.StatusServiceUnavailable)
	}

	// Authenticated static and HTTP API routes must NOT consume SessionCap slots while WS is saturated.
	for _, path := range []string{"/", "/livebridge.js", "/api/actions"} {
		r, err := client.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s failed: %v", path, err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Errorf("GET %s while WS cap saturated = %d, want 200", path, r.StatusCode)
		}
	}
}

func TestPocketBriefing_DefaultUnauthenticatedRejected(t *testing.T) {
	t.Setenv(envMemoWebhookSecret, "")

	sess := &briefingFakeSession{recvCh: make(chan *genai.LiveServerMessage, 4), done: make(chan struct{})}
	alerts := livebridge.NewAlertBus(8)
	store := &actionStore{}

	srv := httptest.NewServer(newBriefingMux(briefingFakeConnector{s: sess}, alerts, store, livebridge.DefaultModel))
	defer srv.Close()

	for _, path := range []string{"/", "/livebridge.js", "/api/actions"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s failed: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("unauthenticated GET %s status = %d, want %d", path, resp.StatusCode, http.StatusUnauthorized)
		}
	}

	memoBody, _ := json.Marshal(memoPayload{From: "inert-probe", Subject: "probe-subject", Body: "inert-marker-memo"})
	memoResp, err := http.Post(srv.URL+"/api/memo", "application/json", bytes.NewReader(memoBody))
	if err != nil {
		t.Fatalf("POST /api/memo failed: %v", err)
	}
	_ = memoResp.Body.Close()
	if memoResp.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauthenticated POST /api/memo status = %d, want %d", memoResp.StatusCode, http.StatusUnauthorized)
	}

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/live"
	_, wsResp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err == nil {
		t.Fatal("expected unauthenticated WebSocket dial to fail")
	}
	if wsResp == nil || wsResp.StatusCode != http.StatusUnauthorized {
		status := 0
		if wsResp != nil {
			status = wsResp.StatusCode
		}
		t.Fatalf("unauthenticated GET /ws/live status = %d, want %d", status, http.StatusUnauthorized)
	}
}

func TestPocketBriefing_MemoWebhookAuth(t *testing.T) {
	const secret = "test-webhook-secret-42"
	memoBody, _ := json.Marshal(memoPayload{From: "ci-bot", Subject: "Deploy done", Body: "All green"})

	t.Run("fails closed when MEMO_WEBHOOK_SECRET is unset", func(t *testing.T) {
		t.Setenv(envMemoWebhookSecret, "")
		alerts := livebridge.NewAlertBus(4)
		srv := httptest.NewServer(newBriefingMux(briefingFakeConnector{}, alerts, &actionStore{}, livebridge.DefaultModel))
		defer srv.Close()

		req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/memo", bytes.NewReader(memoBody))
		if err != nil {
			t.Fatalf("http.NewRequest failed: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(memoWebhookHeader, secret)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /api/memo failed: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("POST /api/memo with unset secret status = %d, want %d", resp.StatusCode, http.StatusUnauthorized)
		}
	})

	t.Run("accepts configured secret header or bearer token and rejects invalid", func(t *testing.T) {
		t.Setenv(envMemoWebhookSecret, secret)
		alerts := livebridge.NewAlertBus(4)
		srv := httptest.NewServer(newBriefingMux(briefingFakeConnector{}, alerts, &actionStore{}, livebridge.DefaultModel))
		defer srv.Close()

		cases := []struct {
			name       string
			headerName string
			headerVal  string
			wantStatus int
		}{
			{name: "no header", wantStatus: http.StatusUnauthorized},
			{name: "wrong webhook header", headerName: memoWebhookHeader, headerVal: "wrong", wantStatus: http.StatusUnauthorized},
			{name: "wrong bearer token", headerName: "Authorization", headerVal: "Bearer wrong", wantStatus: http.StatusUnauthorized},
			{name: "valid webhook header", headerName: memoWebhookHeader, headerVal: secret, wantStatus: http.StatusOK},
			{name: "valid bearer token", headerName: "Authorization", headerVal: "Bearer " + secret, wantStatus: http.StatusOK},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/memo", bytes.NewReader(memoBody))
				if err != nil {
					t.Fatalf("http.NewRequest failed: %v", err)
				}
				req.Header.Set("Content-Type", "application/json")
				if tc.headerName != "" {
					req.Header.Set(tc.headerName, tc.headerVal)
				}
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("POST /api/memo failed: %v", err)
				}
				_ = resp.Body.Close()
				if resp.StatusCode != tc.wantStatus {
					t.Errorf("POST /api/memo (%s) status = %d, want %d", tc.name, resp.StatusCode, tc.wantStatus)
				}
			})
		}
	})
}

func TestPocketBriefing_CORSPreflightOptions(t *testing.T) {
	t.Setenv("ALLOWED_ORIGINS", "https://briefing.example.com")
	srv := httptest.NewServer(newBriefingMux(briefingFakeConnector{}, livebridge.NewAlertBus(4), &actionStore{}, livebridge.DefaultModel))
	defer srv.Close()

	for _, path := range []string{"/api/actions", "/api/memo"} {
		// Allowed origin preflight returns 204 with CORS headers without requiring a session cookie.
		req, err := http.NewRequest(http.MethodOptions, srv.URL+path, nil)
		if err != nil {
			t.Fatalf("http.NewRequest failed: %v", err)
		}
		req.Header.Set("Origin", "https://briefing.example.com")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("OPTIONS %s failed: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Errorf("OPTIONS %s allowed origin status = %d, want %d", path, resp.StatusCode, http.StatusNoContent)
		}
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "https://briefing.example.com" {
			t.Errorf("OPTIONS %s Access-Control-Allow-Origin = %q, want %q", path, got, "https://briefing.example.com")
		}

		// Disallowed origin preflight returns 403 Forbidden.
		badReq, err := http.NewRequest(http.MethodOptions, srv.URL+path, nil)
		if err != nil {
			t.Fatalf("http.NewRequest failed: %v", err)
		}
		badReq.Header.Set("Origin", "https://evil.example.com")
		badResp, err := http.DefaultClient.Do(badReq)
		if err != nil {
			t.Fatalf("OPTIONS %s disallowed origin failed: %v", path, err)
		}
		_ = badResp.Body.Close()
		if badResp.StatusCode != http.StatusForbidden {
			t.Errorf("OPTIONS %s disallowed origin status = %d, want %d", path, badResp.StatusCode, http.StatusForbidden)
		}
	}
}

func TestPocketBriefing_ScanInboxRejectsSymlinksAndOversizedFiles(t *testing.T) {
	inboxDir := t.TempDir()
	outsideDir := t.TempDir()

	secretPath := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("OUTSIDE_SECRET_DATA"), 0o600); err != nil {
		t.Fatalf("write outside secret: %v", err)
	}
	if err := os.Symlink(secretPath, filepath.Join(inboxDir, "escape.txt")); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	oversized := bytes.Repeat([]byte("A"), maxInboxFileBytes+1024)
	if err := os.WriteFile(filepath.Join(inboxDir, "huge.md"), oversized, 0o600); err != nil {
		t.Fatalf("write oversized memo: %v", err)
	}

	if err := os.WriteFile(filepath.Join(inboxDir, "valid.md"), []byte("Quarterly summary ready."), 0o600); err != nil {
		t.Fatalf("write valid memo: %v", err)
	}

	alerts := livebridge.NewAlertBus(8)
	sub, unsub := alerts.Subscribe()
	defer unsub()

	seen := make(map[string]time.Time)
	scanInboxOnce(inboxDir, seen, true, alerts)

	var got []livebridge.Alert
	for {
		select {
		case a := <-sub:
			got = append(got, a)
		default:
			goto done
		}
	}
done:
	if len(got) != 1 {
		t.Fatalf("scanInboxOnce published %d alerts (%+v), want exactly 1 (valid.md)", len(got), got)
	}
	if got[0].Title != "valid.md" || got[0].Text != "Quarterly summary ready." {
		t.Errorf("published alert = %+v, want valid.md", got[0])
	}
}

func TestPocketBriefing_ActionStorePerUserIsolationAndBounds(t *testing.T) {
	store := &actionStore{}
	for i := 0; i < maxActionItemsPerOwner+15; i++ {
		store.add("alice", "task", "alice")
	}
	if got := len(store.list("alice")); got != maxActionItemsPerOwner {
		t.Fatalf("alice action count = %d, want bounded %d", got, maxActionItemsPerOwner)
	}
	if got := len(store.list("bob")); got != 0 {
		t.Fatalf("bob action count = %d, want 0 (isolated from alice)", got)
	}

	multiUserAuth := auth.AuthenticatorFunc(func(r *http.Request) (auth.Identity, error) {
		user := strings.TrimSpace(r.Header.Get("X-Test-User"))
		if user == "" {
			return auth.Identity{}, auth.ErrUnauthenticated
		}
		return auth.Identity{Subject: user, Provider: "test"}, nil
	})
	guard := auth.NewServerGuard(auth.ServerGuardConfig{
		Authenticator:         multiUserAuth,
		MaxConcurrentSessions: defaultMaxSessions,
	})
	sess := &briefingFakeSession{recvCh: make(chan *genai.LiveServerMessage, 4), done: make(chan struct{})}
	srv := httptest.NewServer(newBriefingHandler(
		briefingFakeConnector{s: sess},
		livebridge.NewAlertBus(4),
		&actionStore{},
		livebridge.DefaultModel,
		briefingOptions{guard: guard},
	))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/live"
	connA, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"X-Test-User": {"alice"}})
	if err != nil {
		t.Fatalf("alice websocket.Dial failed: %v", err)
	}
	defer func() { _ = connA.Close() }()
	_ = connA.SetReadDeadline(time.Now().Add(2 * time.Second))
	var info map[string]any
	if err := connA.ReadJSON(&info); err != nil {
		t.Fatalf("read session_info: %v", err)
	}
	sess.recvCh <- &genai.LiveServerMessage{
		ToolCall: &genai.LiveServerToolCall{
			FunctionCalls: []*genai.FunctionCall{{
				ID:   "act-alice",
				Name: "save_action_item",
				Args: map[string]any{"task": "Alice private follow-up", "owner": "alice"},
			}},
		},
	}
	var toolMsg map[string]any
	if err := connA.ReadJSON(&toolMsg); err != nil || toolMsg["type"] != "tool_call" {
		t.Fatalf("save_action_item frame = %+v (err=%v)", toolMsg, err)
	}

	// Alice sees her action item.
	reqA, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/actions", nil)
	reqA.Header.Set("X-Test-User", "alice")
	respA, err := http.DefaultClient.Do(reqA)
	if err != nil {
		t.Fatalf("alice GET /api/actions failed: %v", err)
	}
	var aliceActions []actionItem
	_ = json.NewDecoder(respA.Body).Decode(&aliceActions)
	_ = respA.Body.Close()
	if len(aliceActions) != 1 || aliceActions[0].Task != "Alice private follow-up" {
		t.Errorf("alice /api/actions = %+v, want [Alice private follow-up]", aliceActions)
	}

	// Bob gets an empty list.
	reqB, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/actions", nil)
	reqB.Header.Set("X-Test-User", "bob")
	respB, err := http.DefaultClient.Do(reqB)
	if err != nil {
		t.Fatalf("bob GET /api/actions failed: %v", err)
	}
	var bobActions []actionItem
	_ = json.NewDecoder(respB.Body).Decode(&bobActions)
	_ = respB.Body.Close()
	if len(bobActions) != 0 {
		t.Errorf("bob /api/actions = %+v, want []", bobActions)
	}
}
