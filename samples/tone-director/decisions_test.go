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
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func sampleJPEGBytes() []byte {
	return []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0xff, 0xd9}
}

func sampleJPEGBase64() string {
	return base64.StdEncoding.EncodeToString(sampleJPEGBytes())
}

func TestDecisionsEvaluateExpressionHappyPath(t *testing.T) {
	const testKey = "secret-api-key-12345"
	var gotMethod, gotPath, gotKey string
	var gotReq decisionRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotKey = r.Header.Get("x-goog-api-key")
		if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"answers": {
				"face_visible": {"type": "noul", "noul": 0.96, "confidence": 0.96},
				"expression": {
					"type": "choice",
					"choice": "puzzled_hesitant",
					"confidence": 0.84,
					"probabilities": {
						"calm_neutral": 0.08,
						"engaged_upbeat": 0.02,
						"puzzled_hesitant": 0.84,
						"tense_frustrated": 0.04,
						"fatigued_distracted": 0.02
					}
				},
				"engagement": {
					"type": "score",
					"score": 3.2,
					"confidence": 0.78,
					"probabilities": {"0": 0.0, "1": 0.05, "2": 0.15, "3": 0.35, "4": 0.45}
				},
				"needs_pace_slowdown": {"type": "noul", "noul": 0.81, "confidence": 0.81}
			},
			"usage": {
				"total_input_tokens": 312,
				"total_output_tokens": 0
			}
		}`))
	}))
	defer srv.Close()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	client := NewDecisionsClient(DecisionsClientConfig{
		APIKey:     testKey,
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
		Logger:     logger,
	})

	imgB64 := sampleJPEGBase64()
	eval, err := client.EvaluateExpression(context.Background(), ExpressionInput{
		ImageBase64: imgB64,
	})
	if err != nil {
		t.Fatalf("EvaluateExpression() error = %v", err)
	}

	if gotMethod != http.MethodPost {
		t.Errorf("method = %q, want POST", gotMethod)
	}
	if gotPath != "/v1beta/decisions" {
		t.Errorf("path = %q, want /v1beta/decisions", gotPath)
	}
	if gotKey != testKey {
		t.Errorf("x-goog-api-key = %q, want %q", gotKey, testKey)
	}
	if gotReq.Model != DefaultDecisionsModel {
		t.Errorf("model = %q, want %q", gotReq.Model, DefaultDecisionsModel)
	}
	if len(gotReq.Input) != 1 {
		t.Fatalf("len(input) = %d, want 1", len(gotReq.Input))
	}
	if gotReq.Input[0].Type != "image" || gotReq.Input[0].MimeType != "image/jpeg" || gotReq.Input[0].Data != imgB64 {
		t.Errorf("unexpected image block: %+v", gotReq.Input[0])
	}
	if len(gotReq.Questions) != 4 {
		t.Fatalf("len(questions) = %d, want 4", len(gotReq.Questions))
	}
	for _, key := range []string{"face_visible", "expression", "engagement", "needs_pace_slowdown"} {
		if _, ok := gotReq.Questions[key]; !ok {
			t.Errorf("missing question %q", key)
		}
	}

	if eval.InputTokens != 312 {
		t.Errorf("InputTokens = %d, want 312", eval.InputTokens)
	}
	if eval.FaceVisible != 0.96 {
		t.Errorf("FaceVisible = %v, want 0.96", eval.FaceVisible)
	}
	if eval.Expression != "puzzled_hesitant" {
		t.Errorf("Expression = %q, want puzzled_hesitant", eval.Expression)
	}
	if eval.ExpressionConfidence != 0.84 {
		t.Errorf("ExpressionConfidence = %v, want 0.84", eval.ExpressionConfidence)
	}
	if eval.Engagement != 3.2 {
		t.Errorf("Engagement = %v, want 3.2", eval.Engagement)
	}
	if eval.NeedsPaceSlowdown != 0.81 {
		t.Errorf("NeedsPaceSlowdown = %v, want 0.81", eval.NeedsPaceSlowdown)
	}
	if eval.Probabilities["puzzled_hesitant"] != 0.84 {
		t.Errorf("Probabilities[puzzled_hesitant] = %v, want 0.84", eval.Probabilities["puzzled_hesitant"])
	}

	logs := logBuf.String()
	if strings.Contains(logs, testKey) {
		t.Errorf("logs leaked API key")
	}
	if strings.Contains(logs, imgB64) {
		t.Errorf("logs leaked base64 image data")
	}
}

func TestDecisionsEvaluateExpressionContextTailAndCamelCaseUsage(t *testing.T) {
	const transcript = "Wait, I did not follow that second formula."
	var gotReq decisionRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"answers": {
				"face_visible": {"type": "noul", "noul": 0.92, "confidence": 0.92},
				"expression": {"type": "choice", "choice": "calm_neutral", "confidence": 0.72, "probabilities": {"calm_neutral": 0.72}},
				"engagement": {"type": "score", "score": 2.5, "confidence": 0.65, "probabilities": {"2": 0.5, "3": 0.5}},
				"needs_pace_slowdown": {"type": "noul", "noul": 0.68, "confidence": 0.68}
			},
			"usage": {
				"inputTokens": 275,
				"outputTokens": 0
			}
		}`))
	}))
	defer srv.Close()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	client := NewDecisionsClient(DecisionsClientConfig{
		APIKey:     "test-key",
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
		Logger:     logger,
	})

	eval, err := client.EvaluateExpression(context.Background(), ExpressionInput{
		ImageBase64:      sampleJPEGBase64(),
		MimeType:         "image/jpeg",
		RecentTranscript: transcript,
	})
	if err != nil {
		t.Fatalf("EvaluateExpression() error = %v", err)
	}

	if len(gotReq.Input) != 2 {
		t.Fatalf("len(input) = %d, want 2", len(gotReq.Input))
	}
	if gotReq.Input[1].Type != "text" || !strings.Contains(gotReq.Input[1].Text, transcript) {
		t.Errorf("unexpected text block: %+v", gotReq.Input[1])
	}
	if eval.InputTokens != 275 {
		t.Errorf("InputTokens = %d, want 275", eval.InputTokens)
	}
	if strings.Contains(logBuf.String(), transcript) {
		t.Errorf("logs leaked transcript text")
	}
}

func TestDecisionsEvaluateExpressionFaceAbsentGating(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"answers": {
				"face_visible": {"type": "noul", "noul": 0.04, "confidence": 0.96},
				"expression": {"type": "choice", "choice": "fatigued_distracted", "confidence": 0.51, "probabilities": {"fatigued_distracted": 0.51}},
				"engagement": {"type": "score", "score": 0.2, "confidence": 0.60, "probabilities": {"0": 0.8, "1": 0.2}},
				"needs_pace_slowdown": {"type": "noul", "noul": 0.0, "confidence": 1.0}
			},
			"usage": {"total_input_tokens": 180, "total_output_tokens": 0}
		}`))
	}))
	defer srv.Close()

	client := NewDecisionsClient(DecisionsClientConfig{
		APIKey:     "test-key",
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
	})

	eval, err := client.EvaluateExpression(context.Background(), ExpressionInput{
		ImageBase64: sampleJPEGBase64(),
	})
	if err != nil {
		t.Fatalf("EvaluateExpression() error = %v", err)
	}
	if eval.FaceVisible != 0.04 {
		t.Errorf("FaceVisible = %v, want 0.04", eval.FaceVisible)
	}
	if eval.NeedsPaceSlowdown != 0.0 {
		t.Errorf("NeedsPaceSlowdown = %v, want 0.0", eval.NeedsPaceSlowdown)
	}
}

func TestDecisionsEvaluateToneAlignment(t *testing.T) {
	const directive = "Slow down, validate frustration warmly, and break the next step into one small action."
	utterances := []string{
		"Take your time—that part trips almost everyone up.",
		"Let's look at just the first line together.",
	}
	var gotReq decisionRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"answers": {
				"tone_alignment": {
					"type": "score",
					"score": 3.85,
					"confidence": 0.88,
					"probabilities": {"0": 0.0, "1": 0.0, "2": 0.05, "3": 0.05, "4": 0.90}
				},
				"leaked_stage_direction": {"type": "noul", "noul": 0.02, "confidence": 0.98}
			},
			"usage": {"total_input_tokens": 144, "total_output_tokens": 0}
		}`))
	}))
	defer srv.Close()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	client := NewDecisionsClient(DecisionsClientConfig{
		APIKey:     "test-key",
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
		Logger:     logger,
	})

	score, err := client.EvaluateToneAlignment(context.Background(), directive, utterances)
	if err != nil {
		t.Fatalf("EvaluateToneAlignment() error = %v", err)
	}
	if len(gotReq.Questions) != 2 {
		t.Fatalf("len(questions) = %d, want 2", len(gotReq.Questions))
	}
	if len(gotReq.Input) != 1 || gotReq.Input[0].Type != "text" {
		t.Fatalf("unexpected input blocks: %+v", gotReq.Input)
	}
	if !strings.Contains(gotReq.Input[0].Text, directive) || !strings.Contains(gotReq.Input[0].Text, utterances[0]) {
		t.Errorf("input text missing directive or utterance")
	}
	if score.ToneAlignmentScore != 3.85 {
		t.Errorf("ToneAlignmentScore = %v, want 3.85", score.ToneAlignmentScore)
	}
	if score.ToneAlignmentConfidence != 0.88 {
		t.Errorf("ToneAlignmentConfidence = %v, want 0.88", score.ToneAlignmentConfidence)
	}
	if score.LeakedStageDirection != 0.02 {
		t.Errorf("LeakedStageDirection = %v, want 0.02", score.LeakedStageDirection)
	}
	if score.InputTokens != 144 {
		t.Errorf("InputTokens = %d, want 144", score.InputTokens)
	}
	if score.Probabilities["4"] != 0.90 {
		t.Errorf("Probabilities[4] = %v, want 0.90", score.Probabilities["4"])
	}
	if strings.Contains(logBuf.String(), directive) || strings.Contains(logBuf.String(), utterances[0]) {
		t.Errorf("logs leaked directive or utterance text")
	}
}

func TestDecisionsEvaluateToneAlignmentValidation(t *testing.T) {
	client := NewDecisionsClient(DecisionsClientConfig{APIKey: "test-key", BaseURL: "http://127.0.0.1:0"})
	if _, err := client.EvaluateToneAlignment(context.Background(), "   ", []string{"hello"}); err == nil {
		t.Error("expected error for empty directive")
	}
	if _, err := client.EvaluateToneAlignment(context.Background(), "be warm", []string{"", "  "}); err == nil {
		t.Error("expected error for empty utterances")
	}
}

func TestDecisionsImageValidationRejectsBeforeHTTP(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	client := NewDecisionsClient(DecisionsClientConfig{
		APIKey:     "test-key",
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
	})

	oversized := base64.StdEncoding.EncodeToString(make([]byte, maxDecisionImageBytes+1))
	cases := []struct {
		name string
		in   ExpressionInput
	}{
		{name: "empty image", in: ExpressionInput{ImageBase64: ""}},
		{name: "invalid base64", in: ExpressionInput{ImageBase64: "%%%not-base64%%%"}},
		{name: "oversized image", in: ExpressionInput{ImageBase64: oversized}},
		{name: "non-image mime type", in: ExpressionInput{ImageBase64: sampleJPEGBase64(), MimeType: "application/octet-stream"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := client.EvaluateExpression(context.Background(), tc.in); err == nil {
				t.Errorf("expected error for %s", tc.name)
			}
		})
	}
	if hits.Load() != 0 {
		t.Errorf("expected 0 HTTP requests, got %d", hits.Load())
	}
}

func TestDecisionsUpstreamErrorsAndMalformedJSON(t *testing.T) {
	cases := []struct {
		name       string
		statusCode int
		body       string
		wantSubstr string
	}{
		{name: "http 429", statusCode: http.StatusTooManyRequests, body: `{"error":"rate limited"}`, wantSubstr: "HTTP 429"},
		{name: "http 500", statusCode: http.StatusInternalServerError, body: `boom`, wantSubstr: "HTTP 500"},
		{name: "malformed json", statusCode: http.StatusOK, body: `{not json`, wantSubstr: "decode response"},
		{name: "blocked prompt", statusCode: http.StatusOK, body: `{"prompt_feedback":{"block_reason":"image_safety"}}`, wantSubstr: "image_safety"},
		{name: "missing answer", statusCode: http.StatusOK, body: `{"answers":{}}`, wantSubstr: "missing answer"},
		{
			name:       "missing noul value",
			statusCode: http.StatusOK,
			body:       `{"answers":{"face_visible":{"type":"noul"}}}`,
			wantSubstr: "missing noul value",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.statusCode)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			client := NewDecisionsClient(DecisionsClientConfig{
				APIKey:     "test-key",
				BaseURL:    srv.URL,
				HTTPClient: srv.Client(),
			})
			_, err := client.EvaluateExpression(context.Background(), ExpressionInput{ImageBase64: sampleJPEGBase64()})
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantSubstr)
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.wantSubstr)
			}
		})
	}
}

func TestDecisionsTimeoutCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(500 * time.Millisecond):
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()

	client := NewDecisionsClient(DecisionsClientConfig{
		APIKey:  "test-key",
		BaseURL: srv.URL,
		Timeout: 40 * time.Millisecond,
	})

	_, err := client.EvaluateExpression(context.Background(), ExpressionInput{ImageBase64: sampleJPEGBase64()})
	if err == nil {
		t.Fatal("expected timeout error, got nil")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v, want context.DeadlineExceeded", err)
	}
}

func TestDecisionsModelEnvOverrideAndMissingKey(t *testing.T) {
	t.Setenv("GEMINI_DECISIONS_MODEL", "gemini-decision-custom")
	var gotModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req decisionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		gotModel = req.Model
		_, _ = w.Write([]byte(`{
			"answers": {
				"tone_alignment": {"type": "score", "score": 4.0, "confidence": 0.9, "probabilities": {"4": 1.0}},
				"leaked_stage_direction": {"type": "noul", "noul": 0.0, "confidence": 1.0}
			}
		}`))
	}))
	defer srv.Close()

	client := NewDecisionsClient(DecisionsClientConfig{
		APIKey:     "test-key",
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
	})
	if _, err := client.EvaluateToneAlignment(context.Background(), "warm", []string{"hi there"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotModel != "gemini-decision-custom" {
		t.Errorf("model = %q, want gemini-decision-custom", gotModel)
	}

	noKeyClient := NewDecisionsClient(DecisionsClientConfig{BaseURL: srv.URL, HTTPClient: srv.Client()})
	if _, err := noKeyClient.EvaluateToneAlignment(context.Background(), "warm", []string{"hi"}); err == nil {
		t.Error("expected error when API key is missing")
	}
}
