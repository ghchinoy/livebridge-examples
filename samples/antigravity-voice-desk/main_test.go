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
	"github.com/ghchinoy/livebridge/managedagent"
)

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

	srv := httptest.NewServer(newVoiceDeskMux(
		connector,
		runner,
		livebridge.DefaultModel,
		managedagent.DefaultAgent,
	))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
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

	// Verify GET /api/artifacts/{id} serves the validated PNG with nosniff.
	resp, err := http.Get(srv.URL + artifactURL)
	if err != nil {
		t.Fatalf("http.Get(%q) failed: %v", artifactURL, err)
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
