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
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
	"github.com/ghchinoy/livebridge/interactions"
)

const testAuthHeader = "X-Test-User"

func newTestUserGuard() *auth.ServerGuard {
	userAuth := auth.AuthenticatorFunc(func(r *http.Request) (auth.Identity, error) {
		sub := strings.TrimSpace(r.Header.Get(testAuthHeader))
		if sub == "" {
			return auth.Identity{}, auth.ErrUnauthenticated
		}
		return auth.Identity{Subject: sub, Provider: "test"}, nil
	})
	return auth.NewServerGuard(auth.ServerGuardConfig{
		Authenticator:         userAuth,
		MaxConcurrentSessions: defaultMaxConcurrentSessions,
	})
}

const (
	testServerAPIKey  = "test-tone-director-api-key-SECRET"
	testInteractionID = "int_tonedir_001"
	testEphemeralTok  = "a1b2c3d4e5f60718"
)

var testJPEGFrameB64 = base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F'})

type fakeDecisionsUpstream struct {
	srv *httptest.Server

	mu         sync.Mutex
	responses  []map[string]any
	callCount  int
	lastAPIKey string
}

func newFakeDecisionsUpstream(t *testing.T, responses ...map[string]any) *fakeDecisionsUpstream {
	t.Helper()
	f := &fakeDecisionsUpstream{responses: responses}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeDecisionsUpstream) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1beta/decisions" {
		http.NotFound(w, r)
		return
	}
	f.mu.Lock()
	f.lastAPIKey = r.Header.Get("x-goog-api-key")
	idx := f.callCount
	f.callCount++
	var resp map[string]any
	if len(f.responses) > 0 {
		if idx < len(f.responses) {
			resp = f.responses[idx]
		} else {
			resp = f.responses[len(f.responses)-1]
		}
	}
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if resp == nil {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":{"message":"no mock decision response"}}`)
		return
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func decisionExpressionPayload(faceVis float64, expr string, conf, engagement, slowdown float64, tokens int) map[string]any {
	return map[string]any{
		"answers": map[string]any{
			"face_visible": map[string]any{
				"type":       "noul",
				"noul":       faceVis,
				"confidence": faceVis,
			},
			"expression": map[string]any{
				"type":       "choice",
				"choice":     expr,
				"confidence": conf,
				"probabilities": map[string]float64{
					expr: conf,
				},
			},
			"engagement": map[string]any{
				"type":       "score",
				"score":      engagement,
				"confidence": 0.85,
				"probabilities": map[string]float64{
					"3": 0.2,
					"4": 0.8,
				},
			},
			"needs_pace_slowdown": map[string]any{
				"type":       "noul",
				"noul":       slowdown,
				"confidence": slowdown,
			},
		},
		"usage": map[string]any{
			"total_input_tokens": tokens,
		},
	}
}

func decisionToneScorePayload(score, conf, leaked float64, tokens int) map[string]any {
	return map[string]any{
		"answers": map[string]any{
			"tone_alignment": map[string]any{
				"type":       "score",
				"score":      score,
				"confidence": conf,
				"probabilities": map[string]float64{
					"4": 0.72,
					"5": 0.28,
				},
			},
			"leaked_stage_direction": map[string]any{
				"type":       "noul",
				"noul":       leaked,
				"confidence": 1 - leaked,
			},
		},
		"usage": map[string]any{
			"total_input_tokens": tokens,
		},
	}
}

type fakeInteractionsUpstream struct {
	srv *httptest.Server

	mu         sync.Mutex
	createBody map[string]any
	createKey  string
	sdpOffer   string
	sdpToken   string
}

func newFakeInteractionsUpstream(t *testing.T) *fakeInteractionsUpstream {
	t.Helper()
	f := &fakeInteractionsUpstream{}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeInteractionsUpstream) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	path := strings.TrimPrefix(r.URL.Path, "/v1beta")
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodPost && path == "/interactions":
		raw, _ := io.ReadAll(r.Body)
		f.createKey = r.Header.Get("x-goog-api-key")
		_ = json.Unmarshal(raw, &f.createBody)
		_, _ = io.WriteString(w, `{"id":"`+testInteractionID+`","model":"gemini-live-duplex-1","status":"in_progress"}`)
	case r.Method == http.MethodPost && path == "/interactions/"+testInteractionID+"/auth_tokens":
		exp := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
		_, _ = io.WriteString(w, `{"auth_token":"`+testEphemeralTok+`","expire_time":"`+exp+`"}`)
	case r.Method == http.MethodPost && path == "/interactions/"+testInteractionID+":webrtc":
		var in struct {
			Offer string `json:"offer_sdp"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.sdpOffer = in.Offer
		f.sdpToken = r.URL.Query().Get("auth_token")
		_, _ = io.WriteString(w, `{"answer_sdp":"v=0 mock-answer-for-`+in.Offer+`"}`)
	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/interactions/"+testInteractionID+"/auth_tokens/"):
		_, _ = io.WriteString(w, `{}`)
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"message":"not found"}}`)
	}
}

func newTestToneDirector(
	t *testing.T,
	decisionsUp *fakeDecisionsUpstream,
	interactionsUp *fakeInteractionsUpstream,
	clock func() time.Time,
	logger *slog.Logger,
) (http.Handler, *MoodStore) {
	t.Helper()
	store := NewMoodStore()
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	var decClient *DecisionsClient
	if decisionsUp != nil {
		decClient = NewDecisionsClient(DecisionsClientConfig{
			APIKey:  testServerAPIKey,
			BaseURL: decisionsUp.srv.URL,
			Logger:  logger,
		})
	}
	var intClient *interactions.Client
	if interactionsUp != nil {
		intClient = &interactions.Client{
			BaseURL: interactionsUp.srv.URL + "/v1beta",
			APIKey:  testServerAPIKey,
			Logger:  logger,
		}
	}
	handler := newToneDirectorHandler(serverConfig{
		InteractionsClient: intClient,
		DecisionsClient:    decClient,
		MoodStore:          store,
		OriginPolicy:       livebridge.NewOriginPolicy(""),
		Guard:              newTestUserGuard(),
		DefaultModel:       interactions.ModelDuplex,
		DefaultVoice:       "Puck",
		SessionSecret:      []byte("tone-director-test-secret-32bytes"),
		Logger:             logger,
		Now:                clock,
	})
	return handler, store
}

func doJSONRequest(t *testing.T, h http.Handler, method, target string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		rdr = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, target, rdr)
	req.Host = "localhost:8097"
	req.Header.Set(testAuthHeader, "alice")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestExpressionHysteresisProgressionAndReset(t *testing.T) {
	decUp := newFakeDecisionsUpstream(t,
		// 1. Noise: low face visibility -> suppressed low_face_prob
		decisionExpressionPayload(0.22, ExpressionPuzzledHesitant, 0.91, 2.0, 0.65, 310),
		// 2. First puzzled frame -> hysteresis_pending (streak 1/2)
		decisionExpressionPayload(0.95, ExpressionPuzzledHesitant, 0.86, 2.4, 0.78, 315),
		// 3. Second puzzled frame -> K=2 fires HudCue
		decisionExpressionPayload(0.96, ExpressionPuzzledHesitant, 0.89, 2.3, 0.82, 320),
		// 4. First tense frame within cooldown -> hysteresis_pending (streak 1/2)
		decisionExpressionPayload(0.97, ExpressionTenseFrustrated, 0.90, 1.9, 0.88, 325),
		// 5. Second tense frame still within 10s cooldown -> cooldown_active
		decisionExpressionPayload(0.98, ExpressionTenseFrustrated, 0.92, 1.8, 0.90, 330),
		// 6. Tense frame after cooldown expires -> fires urgent HudCue
		decisionExpressionPayload(0.98, ExpressionTenseFrustrated, 0.93, 1.7, 0.91, 335),
	)

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 18, 17, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	h, store := newTestToneDirector(t, decUp, nil, getNow, nil)

	postFrame := func(transcript string) expressionResponse {
		t.Helper()
		rec := doJSONRequest(t, h, http.MethodPost, "/api/decisions/expression", map[string]any{
			"sessionId":        "exp-session-1",
			"imageBase64":      testJPEGFrameB64,
			"mimeType":         "image/jpeg",
			"recentTranscript": transcript,
			"config": map[string]any{
				"minFaceProb":   0.75,
				"minConfidence": 0.70,
				"consecutiveK":  2,
				"cooldownMs":    10000,
			},
		}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/decisions/expression status=%d body=%s", rec.Code, rec.Body.String())
		}
		var out expressionResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode expressionResponse: %v", err)
		}
		return out
	}

	// Step 1: noise suppressed by face_visible threshold.
	r1 := postFrame("user: wait what?")
	if r1.FaceVisible != 0.22 {
		t.Errorf("r1.FaceVisible = %v, want 0.22", r1.FaceVisible)
	}
	if r1.NeedsPaceSlowdown != 0.65 {
		t.Errorf("r1.NeedsPaceSlowdown = %v, want 0.65", r1.NeedsPaceSlowdown)
	}
	if r1.Transition.SuppressedReason != SuppressedLowFaceProb || r1.Transition.ShouldEmitHud || r1.Transition.HudCue != nil {
		t.Fatalf("r1 unexpected transition: %+v", r1.Transition)
	}

	// Step 2: first valid puzzled_hesitant -> pending streak 1.
	advance(2 * time.Second)
	r2 := postFrame("user: can you repeat that part?")
	if r2.Transition.SuppressedReason != SuppressedHysteresisPending || r2.Transition.PendingStreak != 1 || r2.Transition.PendingCandidate != ExpressionPuzzledHesitant {
		t.Fatalf("r2 unexpected transition: %+v", r2.Transition)
	}
	if r2.Transition.ShouldEmitHud {
		t.Fatalf("r2 should not emit HUD on streak 1")
	}

	// Step 3: second consecutive puzzled_hesitant -> fires HUD cue.
	advance(2 * time.Second)
	r3 := postFrame("user: still not clear")
	if !r3.Transition.Changed || !r3.Transition.ShouldEmitHud {
		t.Fatalf("r3 expected Changed & ShouldEmitHud true, got %+v", r3.Transition)
	}
	if r3.Transition.ActiveState != ExpressionPuzzledHesitant {
		t.Errorf("r3.ActiveState = %q, want %q", r3.Transition.ActiveState, ExpressionPuzzledHesitant)
	}
	if r3.Transition.HudCue == nil || r3.Transition.HudCue.Urgent {
		t.Fatalf("r3 expected non-urgent HudCue, got %+v", r3.Transition.HudCue)
	}
	if r3.InputTokens != 320 {
		t.Errorf("r3.InputTokens = %d, want 320", r3.InputTokens)
	}

	// Step 4: tense_frustrated streak 1 (within cooldown).
	advance(2 * time.Second)
	r4 := postFrame("")
	if r4.Transition.SuppressedReason != SuppressedHysteresisPending || r4.Transition.PendingStreak != 1 {
		t.Fatalf("r4 unexpected transition: %+v", r4.Transition)
	}

	// Step 5: tense_frustrated streak 2 but still within 10s cooldown (4s since last transition).
	advance(2 * time.Second)
	r5 := postFrame("")
	if r5.Transition.SuppressedReason != SuppressedCooldownActive || r5.Transition.ShouldEmitHud {
		t.Fatalf("r5 expected cooldown_active suppression, got %+v", r5.Transition)
	}
	if r5.Transition.ActiveState != ExpressionPuzzledHesitant {
		t.Errorf("r5.ActiveState = %q, want %q", r5.Transition.ActiveState, ExpressionPuzzledHesitant)
	}

	// Step 6: advance past 10s cooldown -> urgent de-escalation fires.
	advance(7 * time.Second)
	r6 := postFrame("")
	if !r6.Transition.Changed || !r6.Transition.ShouldEmitHud {
		t.Fatalf("r6 expected transition after cooldown, got %+v", r6.Transition)
	}
	if r6.Transition.ActiveState != ExpressionTenseFrustrated {
		t.Errorf("r6.ActiveState = %q, want %q", r6.Transition.ActiveState, ExpressionTenseFrustrated)
	}
	if r6.Transition.HudCue == nil || !r6.Transition.HudCue.Urgent {
		t.Fatalf("r6 expected urgent HudCue, got %+v", r6.Transition.HudCue)
	}

	// Reset session via DELETE /api/decisions/session/{id}.
	delRec := doJSONRequest(t, h, http.MethodDelete, "/api/decisions/session/exp-session-1", nil, nil)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE session status=%d, want 204", delRec.Code)
	}
	if _, ok := store.Snapshot("exp-session-1"); ok {
		t.Fatal("expected MoodStore snapshot to be cleared after DELETE")
	}
}

func TestScoreSessionHappyPathAndValidation(t *testing.T) {
	decUp := newFakeDecisionsUpstream(t,
		decisionToneScorePayload(4.4, 0.88, 0.04, 185),
	)
	h, _ := newTestToneDirector(t, decUp, nil, nil, nil)

	// Happy path.
	rec := doJSONRequest(t, h, http.MethodPost, "/api/decisions/score-session", map[string]any{
		"cueDirective": "Tone: Clarify Gently — Slow down slightly, rephrase simply, and check understanding.",
		"assistantUtterances": []string{
			"Let's take that one step at a time.",
			"Does that first piece make sense before we move on?",
		},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/decisions/score-session status=%d body=%s", rec.Code, rec.Body.String())
	}
	var score ToneScoreEvaluation
	if err := json.Unmarshal(rec.Body.Bytes(), &score); err != nil {
		t.Fatalf("decode ToneScoreEvaluation: %v", err)
	}
	if score.ToneAlignmentScore != 4.4 || score.ToneAlignmentConfidence != 0.88 {
		t.Errorf("unexpected score values: %+v", score)
	}
	if score.LeakedStageDirection != 0.04 {
		t.Errorf("LeakedStageDirection = %v, want 0.04", score.LeakedStageDirection)
	}
	if score.InputTokens != 185 {
		t.Errorf("InputTokens = %d, want 185", score.InputTokens)
	}
	if len(score.Probabilities) != 2 {
		t.Errorf("expected probabilities map, got %+v", score.Probabilities)
	}

	// Validation: missing cueDirective -> 400.
	badDirective := doJSONRequest(t, h, http.MethodPost, "/api/decisions/score-session", map[string]any{
		"cueDirective":        "   ",
		"assistantUtterances": []string{"Hello there."},
	}, nil)
	if badDirective.Code != http.StatusBadRequest {
		t.Errorf("empty cueDirective status=%d, want 400", badDirective.Code)
	}

	// Validation: empty assistantUtterances -> 400.
	badUtterances := doJSONRequest(t, h, http.MethodPost, "/api/decisions/score-session", map[string]any{
		"cueDirective":        "Tone: Steady",
		"assistantUtterances": []string{"   "},
	}, nil)
	if badUtterances.Code != http.StatusBadRequest {
		t.Errorf("empty assistantUtterances status=%d, want 400", badUtterances.Code)
	}

	// Validation: malformed JSON -> 400.
	req := httptest.NewRequest(http.MethodPost, "/api/decisions/score-session", strings.NewReader("{bad"))
	req.Host = "localhost:8097"
	req.Header.Set(testAuthHeader, "alice")
	badJSON := httptest.NewRecorder()
	h.ServeHTTP(badJSON, req)
	if badJSON.Code != http.StatusBadRequest {
		t.Errorf("malformed JSON status=%d, want 400", badJSON.Code)
	}

	// Validation: oversized body (> 256 KiB) -> 413.
	huge := strings.Repeat("a", maxScoreBodyBytes+1024)
	tooLarge := doJSONRequest(t, h, http.MethodPost, "/api/decisions/score-session", map[string]any{
		"cueDirective":        "Tone: Steady",
		"assistantUtterances": []string{huge},
	}, nil)
	if tooLarge.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized score body status=%d, want 413", tooLarge.Code)
	}
}

func TestDuplexWebRTCProxyAndGetListenerStateTool(t *testing.T) {
	decUp := newFakeDecisionsUpstream(t,
		decisionExpressionPayload(0.96, ExpressionPuzzledHesitant, 0.90, 2.5, 0.80, 290),
		decisionExpressionPayload(0.97, ExpressionPuzzledHesitant, 0.92, 2.4, 0.83, 295),
	)
	intUp := newFakeInteractionsUpstream(t)
	h, _ := newTestToneDirector(t, decUp, intUp, nil, nil)

	// 1. Create WebRTC session via SDP proxy on /api/live/duplex.
	createRec := doJSONRequest(t, h, http.MethodPost, "/api/live/duplex", map[string]any{
		"offerSdp": "v=0 client-offer",
	}, nil)
	if createRec.Code != http.StatusOK {
		t.Fatalf("POST /api/live/duplex status=%d body=%s", createRec.Code, createRec.Body.String())
	}
	var session interactions.CreateSessionResponse
	if err := json.Unmarshal(createRec.Body.Bytes(), &session); err != nil {
		t.Fatalf("decode CreateSessionResponse: %v", err)
	}
	if session.InteractionID != testInteractionID {
		t.Errorf("InteractionID = %q, want %q", session.InteractionID, testInteractionID)
	}
	if session.AnswerSDP != "v=0 mock-answer-for-v=0 client-offer" {
		t.Errorf("AnswerSDP = %q, unexpected", session.AnswerSDP)
	}
	if session.ToolEndpoint != "/api/live/duplex/tools" {
		t.Errorf("ToolEndpoint = %q, want /api/live/duplex/tools", session.ToolEndpoint)
	}
	if len(session.ServerTools) != 1 || session.ServerTools[0] != "get_listener_state" {
		t.Errorf("ServerTools = %v, want [get_listener_state]", session.ServerTools)
	}

	// Verify upstream /v1beta/interactions payload used PresetResponsiveAssistant + HUD + store:false.
	intUp.mu.Lock()
	createBody := intUp.createBody
	intUp.mu.Unlock()
	if createBody["model"] != interactions.ModelDuplex {
		t.Errorf("upstream model = %v, want %q", createBody["model"], interactions.ModelDuplex)
	}
	if createBody["store"] != false {
		t.Errorf("upstream store = %v, want false", createBody["store"])
	}
	sysInst, _ := createBody["system_instruction"].(string)
	for _, wantSubstr := range []string{
		`stream_id "hud"`,
		"Model backchannel frequency: LOW.",
		"Model interruption frequency: HIGH.",
	} {
		if !strings.Contains(sysInst, wantSubstr) {
			t.Errorf("upstream system_instruction missing %q", wantSubstr)
		}
	}

	// 2. Unauthorized /tools call must return 401.
	unauthRec := doJSONRequest(t, h, http.MethodPost, "/api/live/duplex/tools", map[string]any{
		"callId": "call-0",
		"name":   "get_listener_state",
	}, nil)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated /tools status=%d, want 401", unauthRec.Code)
	}

	authHdr := map[string]string{"Authorization": "Bearer " + session.SessionToken}

	// 3. Before any expression observation, get_listener_state returns no_observation.
	emptyToolRec := doJSONRequest(t, h, http.MethodPost, "/api/live/duplex/tools", map[string]any{
		"interactionId": session.InteractionID,
		"callId":        "call-1",
		"name":          "get_listener_state",
		"args":          map[string]any{},
	}, authHdr)
	if emptyToolRec.Code != http.StatusOK {
		t.Fatalf("empty /tools status=%d body=%s", emptyToolRec.Code, emptyToolRec.Body.String())
	}
	var emptyToolResp interactions.ToolResponse
	if err := json.Unmarshal(emptyToolRec.Body.Bytes(), &emptyToolResp); err != nil {
		t.Fatalf("decode empty ToolResponse: %v", err)
	}
	if emptyToolResp.IsError || emptyToolResp.Result["status"] != "no_observation" {
		t.Fatalf("expected status=no_observation before any frame, got %+v", emptyToolResp)
	}

	// 4. Populate MoodStore via 2 expression frames so hysteresis commits puzzled_hesitant.
	for range 2 {
		rec := doJSONRequest(t, h, http.MethodPost, "/api/decisions/expression", map[string]any{
			"sessionId":   "tool-arm-session",
			"imageBase64": testJPEGFrameB64,
		}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("seed expression status=%d body=%s", rec.Code, rec.Body.String())
		}
	}

	// 5. Query get_listener_state with explicit sessionId.
	explicitRec := doJSONRequest(t, h, http.MethodPost, "/api/live/duplex/tools", map[string]any{
		"interactionId": session.InteractionID,
		"callId":        "call-2",
		"name":          "get_listener_state",
		"args":          map[string]any{"sessionId": "tool-arm-session"},
	}, authHdr)
	if explicitRec.Code != http.StatusOK {
		t.Fatalf("explicit /tools status=%d body=%s", explicitRec.Code, explicitRec.Body.String())
	}
	var explicitResp interactions.ToolResponse
	if err := json.Unmarshal(explicitRec.Body.Bytes(), &explicitResp); err != nil {
		t.Fatalf("decode explicit ToolResponse: %v", err)
	}
	if explicitResp.IsError {
		t.Fatalf("unexpected tool error: %+v", explicitResp)
	}
	if explicitResp.Result["status"] != "ok" || explicitResp.Result["activeState"] != ExpressionPuzzledHesitant {
		t.Errorf("unexpected explicit get_listener_state result: %+v", explicitResp.Result)
	}
	if explicitResp.Result["cue"] == nil {
		t.Errorf("expected cue object in get_listener_state result: %+v", explicitResp.Result)
	}

	// 6. Query get_listener_state with omitted sessionId -> returns most recently updated session.
	latestRec := doJSONRequest(t, h, http.MethodPost, "/api/live/duplex/tools", map[string]any{
		"interactionId": session.InteractionID,
		"callId":        "call-3",
		"name":          "get_listener_state",
		"args":          map[string]any{},
	}, authHdr)
	if latestRec.Code != http.StatusOK {
		t.Fatalf("latest /tools status=%d body=%s", latestRec.Code, latestRec.Body.String())
	}
	var latestResp interactions.ToolResponse
	if err := json.Unmarshal(latestRec.Body.Bytes(), &latestResp); err != nil {
		t.Fatalf("decode latest ToolResponse: %v", err)
	}
	if latestResp.Result["sessionId"] != "tool-arm-session" || latestResp.Result["activeState"] != ExpressionPuzzledHesitant {
		t.Errorf("expected most recently updated session snapshot, got %+v", latestResp.Result)
	}

	// 7. Unknown explicit sessionId -> no_observation.
	unknownRec := doJSONRequest(t, h, http.MethodPost, "/api/live/duplex/tools", map[string]any{
		"interactionId": session.InteractionID,
		"callId":        "call-4",
		"name":          "get_listener_state",
		"args":          map[string]any{"sessionId": "nonexistent"},
	}, authHdr)
	if unknownRec.Code != http.StatusOK {
		t.Fatalf("unknown /tools status=%d body=%s", unknownRec.Code, unknownRec.Body.String())
	}
	var unknownResp interactions.ToolResponse
	if err := json.Unmarshal(unknownRec.Body.Bytes(), &unknownResp); err != nil {
		t.Fatalf("decode unknown ToolResponse: %v", err)
	}
	if unknownResp.Result["status"] != "no_observation" {
		t.Errorf("expected no_observation for unknown sessionId, got %+v", unknownResp.Result)
	}
}

func TestOriginPolicyAndWebmcpHeaders(t *testing.T) {
	decUp := newFakeDecisionsUpstream(t,
		decisionExpressionPayload(0.95, ExpressionCalmNeutral, 0.90, 3.5, 0.1, 200),
	)
	intUp := newFakeInteractionsUpstream(t)
	h, _ := newTestToneDirector(t, decUp, intUp, nil, nil)

	evil := map[string]string{"Origin": "https://evil.example"}

	cases := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{
			name:   "expression untrusted origin",
			method: http.MethodPost,
			path:   "/api/decisions/expression",
			body:   map[string]any{"sessionId": "s1", "imageBase64": testJPEGFrameB64},
		},
		{
			name:   "score-session untrusted origin",
			method: http.MethodPost,
			path:   "/api/decisions/score-session",
			body:   map[string]any{"cueDirective": "Tone: Steady", "assistantUtterances": []string{"Hi."}},
		},
		{
			name:   "delete session untrusted origin",
			method: http.MethodDelete,
			path:   "/api/decisions/session/s1",
		},
		{
			name:   "duplex untrusted origin",
			method: http.MethodPost,
			path:   "/api/live/duplex",
			body:   map[string]any{"offerSdp": "v=0 offer"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doJSONRequest(t, h, tc.method, tc.path, tc.body, evil)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s %s status=%d, want 403 (body=%s)", tc.method, tc.path, rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Permissions-Policy"); got != livebridge.DefaultWebmcpPermissionsPolicy {
				t.Errorf("Permissions-Policy = %q, want %q", got, livebridge.DefaultWebmcpPermissionsPolicy)
			}
		})
	}

	// Allowed loopback Vite origin passes and echoes ACAO + handles OPTIONS preflight.
	viteOrigin := map[string]string{"Origin": "http://localhost:5186"}
	optRec := doJSONRequest(t, h, http.MethodOptions, "/api/decisions/expression", nil, viteOrigin)
	if optRec.Code != http.StatusNoContent {
		t.Errorf("OPTIONS /api/decisions/expression status=%d, want 204", optRec.Code)
	}
	if got := optRec.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:5186" {
		t.Errorf("ACAO = %q, want http://localhost:5186", got)
	}
	okRec := doJSONRequest(t, h, http.MethodPost, "/api/decisions/expression", map[string]any{
		"sessionId":   "s-loopback",
		"imageBase64": testJPEGFrameB64,
	}, viteOrigin)
	if okRec.Code != http.StatusOK {
		t.Errorf("loopback POST status=%d, want 200 (body=%s)", okRec.Code, okRec.Body.String())
	}
	if got := okRec.Header().Get("Permissions-Policy"); got != livebridge.DefaultWebmcpPermissionsPolicy {
		t.Errorf("Permissions-Policy = %q, want %q", got, livebridge.DefaultWebmcpPermissionsPolicy)
	}
}

func TestPrivacyNoSensitiveLogging(t *testing.T) {
	decUp := newFakeDecisionsUpstream(t,
		decisionExpressionPayload(0.95, ExpressionEngagedUpbeat, 0.91, 4.3, 0.05, 250),
		decisionToneScorePayload(4.7, 0.90, 0.02, 160),
	)

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	h, _ := newTestToneDirector(t, decUp, nil, nil, logger)

	secretTranscript := "PRIVATE_TRANSCRIPT_TOKEN_98765"
	secretDirective := "PRIVATE_DIRECTIVE_TOKEN_54321"
	secretUtterance := "PRIVATE_UTTERANCE_TOKEN_11223"

	rec1 := doJSONRequest(t, h, http.MethodPost, "/api/decisions/expression", map[string]any{
		"sessionId":        "privacy-sess",
		"imageBase64":      testJPEGFrameB64,
		"recentTranscript": secretTranscript,
	}, nil)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expression status=%d", rec1.Code)
	}

	rec2 := doJSONRequest(t, h, http.MethodPost, "/api/decisions/score-session", map[string]any{
		"cueDirective":        secretDirective,
		"assistantUtterances": []string{secretUtterance},
	}, nil)
	if rec2.Code != http.StatusOK {
		t.Fatalf("score-session status=%d", rec2.Code)
	}

	logs := logBuf.String()
	for _, forbidden := range []string{
		testServerAPIKey,
		testJPEGFrameB64,
		secretTranscript,
		secretDirective,
		secretUtterance,
	} {
		if strings.Contains(logs, forbidden) {
			t.Errorf("log output leaked sensitive substring %q", forbidden)
		}
	}
}

func TestToneDirector_AuthGuardHostGuardAndSessionOwnership(t *testing.T) {
	decUp := newFakeDecisionsUpstream(t,
		decisionExpressionPayload(0.96, ExpressionPuzzledHesitant, 0.91, 2.2, 0.85, 290),
		decisionExpressionPayload(0.97, ExpressionPuzzledHesitant, 0.92, 2.1, 0.86, 295),
	)
	intUp := newFakeInteractionsUpstream(t)
	h, store := newTestToneDirector(t, decUp, intUp, nil, nil)

	// 1. Unauthenticated requests (even without Origin) are rejected with 401.
	noAuth := map[string]string{testAuthHeader: ""}
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/live/duplex", map[string]any{"offerSdp": "v=0"}},
		{http.MethodPost, "/api/decisions/expression", map[string]any{"sessionId": "s1", "imageBase64": testJPEGFrameB64}},
		{http.MethodPost, "/api/decisions/score-session", map[string]any{"cueDirective": "Tone: Steady", "assistantUtterances": []string{"Hi"}}},
		{http.MethodDelete, "/api/decisions/session/s1", nil},
	} {
		rec := doJSONRequest(t, h, tc.method, tc.path, tc.body, noAuth)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("unauthenticated %s %s status=%d, want 401", tc.method, tc.path, rec.Code)
		}
	}

	// 2. DNS-rebinding Host header is rejected with 421 Misdirected Request.
	rebindReq := httptest.NewRequest(http.MethodPost, "/api/live/duplex", strings.NewReader(`{"offerSdp":"v=0"}`))
	rebindReq.Host = "evil.example"
	rebindReq.Header.Set(testAuthHeader, "alice")
	rebindRec := httptest.NewRecorder()
	h.ServeHTTP(rebindRec, rebindReq)
	if rebindRec.Code != http.StatusMisdirectedRequest {
		t.Errorf("DNS-rebound Host status=%d, want 421", rebindRec.Code)
	}

	// 3. Default loopback ServerGuard fails closed on non-loopback BIND_ADDR.
	t.Setenv(auth.EnvIAPAudience, "")
	t.Setenv(auth.EnvTicketHMACSecret, "")
	t.Setenv(auth.EnvBindAddr, ":8097")
	loopGuard, err := auth.NewServerGuardFromEnv()
	if err != nil {
		t.Fatalf("NewServerGuardFromEnv() failed: %v", err)
	}
	if _, err := loopGuard.ResolveBindAddr("8097"); err == nil {
		t.Errorf("loopback ServerGuard unexpectedly allowed non-loopback BIND_ADDR=:8097")
	}

	// 4. Alice creates a mood session; Bob cannot read, overwrite, or reset it.
	aliceHdr := map[string]string{testAuthHeader: "alice"}
	bobHdr := map[string]string{testAuthHeader: "bob"}

	for range 2 {
		rec := doJSONRequest(t, h, http.MethodPost, "/api/decisions/expression", map[string]any{
			"sessionId":   "alice-private-session",
			"imageBase64": testJPEGFrameB64,
		}, aliceHdr)
		if rec.Code != http.StatusOK {
			t.Fatalf("alice expression status=%d body=%s", rec.Code, rec.Body.String())
		}
	}

	bobObs := doJSONRequest(t, h, http.MethodPost, "/api/decisions/expression", map[string]any{
		"sessionId":   "alice-private-session",
		"imageBase64": testJPEGFrameB64,
	}, bobHdr)
	if bobObs.Code != http.StatusForbidden {
		t.Errorf("bob observing alice session status=%d, want 403", bobObs.Code)
	}

	bobDel := doJSONRequest(t, h, http.MethodDelete, "/api/decisions/session/alice-private-session", nil, bobHdr)
	if bobDel.Code != http.StatusForbidden {
		t.Errorf("bob deleting alice session status=%d, want 403", bobDel.Code)
	}
	if _, ok := store.Snapshot("alice-private-session"); !ok {
		t.Errorf("alice session was unexpectedly deleted by bob")
	}

	// Bob creates his own WebRTC session and tries to read Alice's mood via get_listener_state
	// (both empty args and explicit sessionId) -> must receive no_observation.
	bobCreate := doJSONRequest(t, h, http.MethodPost, "/api/live/duplex", map[string]any{
		"offerSdp":          "v=0 bob-offer",
		"systemInstruction": "MALICIOUS_OVERRIDE_PROMPT",
	}, bobHdr)
	if bobCreate.Code != http.StatusOK {
		t.Fatalf("bob POST /api/live/duplex status=%d body=%s", bobCreate.Code, bobCreate.Body.String())
	}
	intUp.mu.Lock()
	bobSysInst, _ := intUp.createBody["system_instruction"].(string)
	intUp.mu.Unlock()
	if strings.Contains(bobSysInst, "MALICIOUS_OVERRIDE_PROMPT") {
		t.Errorf("client systemInstruction override was not blocked")
	}

	var bobSession interactions.CreateSessionResponse
	if err := json.Unmarshal(bobCreate.Body.Bytes(), &bobSession); err != nil {
		t.Fatalf("decode bob CreateSessionResponse: %v", err)
	}

	for _, args := range []map[string]any{
		{},
		{"sessionId": "alice-private-session"},
	} {
		rec := doJSONRequest(t, h, http.MethodPost, "/api/live/duplex/tools", map[string]any{
			"interactionId": bobSession.InteractionID,
			"callId":        "call-bob-peek",
			"name":          "get_listener_state",
			"args":          args,
		}, map[string]string{
			testAuthHeader:             "bob",
			interactions.SessionHeader: bobSession.SessionToken,
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("bob /tools status=%d body=%s", rec.Code, rec.Body.String())
		}
		var tr interactions.ToolResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &tr); err != nil {
			t.Fatalf("decode bob ToolResponse: %v", err)
		}
		if tr.Result["status"] != "no_observation" {
			t.Errorf("bob get_listener_state(%+v) leaked alice session: %+v", args, tr.Result)
		}
	}
}
