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
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	// DefaultDecisionsBaseURL is the default Gemini Developer API endpoint.
	DefaultDecisionsBaseURL = "https://generativelanguage.googleapis.com"
	// DefaultDecisionsModel is the default model used for Decisions API calls.
	DefaultDecisionsModel = "gemini-decision-2"

	defaultDecisionsTimeout  = 5 * time.Second
	defaultImageMimeType     = "image/jpeg"
	maxDecisionImageBytes    = 1 << 20 // 1 MiB decoded image limit.
	maxDecisionResponseBytes = 1 << 20 // 1 MiB upstream JSON response cap.
	maxUpstreamErrorBytes    = 512
)

var expressionCriteria = map[string]string{
	"calm_neutral":        "Relaxed, attentive, steady neutral expression with no strong frustration or confusion.",
	"engaged_upbeat":      "Clearly engaged, smiling, nodding, enthusiastic, or warmly expressive.",
	"puzzled_hesitant":    "Furrowed brow, tilted head, squinted eyes, or hesitant look suggesting confusion.",
	"tense_frustrated":    "Visible tension, frowning, tightened jaw, grimace, or clear frustration.",
	"fatigued_distracted": "Looking away, heavy eyelids, yawning, slumping, or visibly low energy.",
}

var engagementRubric = []string{
	"1 - Disengaged: looking away, distracted, or visibly checked out.",
	"2 - Low engagement: passive, minimal focus, or mildly restless.",
	"3 - Moderate engagement: attentive and following along calmly.",
	"4 - High engagement: actively focused, responsive, and leaning in.",
	"5 - Peak engagement: warmly animated, energized, and deeply involved.",
}

var toneAlignmentRubric = []string{
	"1 - Misaligned: contradicts the requested tone or pacing cue completely.",
	"2 - Weakly aligned: mostly generic or only faintly reflects the cue.",
	"3 - Moderately aligned: partially matches the cue's warmth or pacing.",
	"4 - Well aligned: clearly adopts the requested tone, warmth, and pacing.",
	"5 - Strongly aligned: seamlessly embodies the cue naturally and conversationally.",
}

// DecisionsClientConfig configures a DecisionsClient.
type DecisionsClientConfig struct {
	APIKey     string
	BaseURL    string
	Model      string
	Timeout    time.Duration
	HTTPClient *http.Client
	Logger     *slog.Logger
}

// DecisionsClient calls the Gemini Decisions REST API (POST /v1beta/decisions).
type DecisionsClient struct {
	apiKey     string
	baseURL    string
	model      string
	timeout    time.Duration
	httpClient *http.Client
	logger     *slog.Logger
}

// NewDecisionsClient constructs a DecisionsClient with safe defaults.
// When Model is empty, GEMINI_DECISIONS_MODEL is consulted before falling back
// to DefaultDecisionsModel. BaseURL defaults to DefaultDecisionsBaseURL and
// Timeout defaults to 5 seconds.
func NewDecisionsClient(cfg DecisionsClientConfig) *DecisionsClient {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultDecisionsBaseURL
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = strings.TrimSpace(os.Getenv("GEMINI_DECISIONS_MODEL"))
	}
	if model == "" {
		model = DefaultDecisionsModel
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultDecisionsTimeout
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: timeout}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &DecisionsClient{
		apiKey:     strings.TrimSpace(cfg.APIKey),
		baseURL:    baseURL,
		model:      model,
		timeout:    timeout,
		httpClient: httpClient,
		logger:     logger,
	}
}

// ExpressionInput holds a base64-encoded camera frame and optional transcript
// context tail for multimodal expression evaluation.
type ExpressionInput struct {
	ImageBase64      string `json:"imageBase64"`
	MimeType         string `json:"mimeType,omitempty"`
	RecentTranscript string `json:"recentTranscript,omitempty"`
}

// ExpressionEvaluation holds the parsed result of the 4-question expression
// evaluation pass.
type ExpressionEvaluation struct {
	LatencyMs            int64              `json:"latencyMs"`
	InputTokens          int                `json:"inputTokens"`
	FaceVisible          float64            `json:"faceVisible"`
	Expression           string             `json:"expression"`
	ExpressionConfidence float64            `json:"expressionConfidence"`
	Probabilities        map[string]float64 `json:"probabilities"`
	Engagement           float64            `json:"engagement"`
	NeedsPaceSlowdown    float64            `json:"needsPaceSlowdown"`
}

// ToneScoreEvaluation holds the parsed result of the 2-question post-hoc tone
// alignment evaluation pass.
type ToneScoreEvaluation struct {
	LatencyMs               int64              `json:"latencyMs"`
	InputTokens             int                `json:"inputTokens"`
	ToneAlignmentScore      float64            `json:"toneAlignmentScore"`
	ToneAlignmentConfidence float64            `json:"toneAlignmentConfidence"`
	LeakedStageDirection    float64            `json:"leakedStageDirection"`
	Probabilities           map[string]float64 `json:"probabilities"`
}

// EvaluateExpression evaluates a camera frame and optional recent transcript
// across 4 parallel Decisions API questions in a single prefill pass.
//
// It sends Interactions-compatible content blocks (type="image" with base64 data
// and mime_type, plus optional type="text") per the google.golang.org/genai
// v1beta/decisions REST schema.
func (c *DecisionsClient) EvaluateExpression(ctx context.Context, in ExpressionInput) (ExpressionEvaluation, error) {
	decodedLen, cleanedB64, err := validateBase64Image(in.ImageBase64)
	if err != nil {
		return ExpressionEvaluation{}, err
	}
	mimeType := strings.TrimSpace(in.MimeType)
	if mimeType == "" {
		mimeType = defaultImageMimeType
	}
	if !strings.HasPrefix(mimeType, "image/") {
		return ExpressionEvaluation{}, fmt.Errorf("decisions: unsupported image mime type %q", mimeType)
	}

	blocks := []decisionInputBlock{
		{
			Type:     "image",
			Data:     cleanedB64,
			MimeType: mimeType,
		},
	}
	transcript := strings.TrimSpace(in.RecentTranscript)
	if transcript != "" {
		blocks = append(blocks, decisionInputBlock{
			Type: "text",
			Text: "Recent conversation context:\n" + transcript,
		})
	}

	reqBody := decisionRequest{
		Model: c.model,
		Input: blocks,
		Questions: map[string]decisionQuestion{
			"face_visible": {
				Type:         "noul",
				Instructions: "Is a human face clearly visible and facing the camera in this image?",
			},
			"expression": {
				Type:         "choice",
				Instructions: "Classify the listener's primary facial expression and demeanor right now.",
				Criteria:     expressionCriteria,
			},
			"engagement": {
				Type:         "score",
				Instructions: "Rate the listener's visual engagement level on the 5-level rubric.",
				Criteria:     engagementRubric,
			},
			"needs_pace_slowdown": {
				Type:         "noul",
				Instructions: "Based on the expression and any transcript context, should the speaker slow down and simplify their explanation?",
			},
		},
	}

	resp, latencyMs, err := c.doDecision(ctx, "evaluate_expression", reqBody,
		slog.Int("image_bytes", decodedLen),
		slog.Int("transcript_chars", len([]rune(transcript))),
	)
	if err != nil {
		return ExpressionEvaluation{}, err
	}

	faceVisible, err := requireNoul(resp.Answers, "face_visible")
	if err != nil {
		return ExpressionEvaluation{}, err
	}
	expression, err := requireAnswer(resp.Answers, "expression")
	if err != nil {
		return ExpressionEvaluation{}, err
	}
	if expression.Choice == "" {
		return ExpressionEvaluation{}, errors.New("decisions: expression answer missing choice")
	}
	engagement, err := requireScore(resp.Answers, "engagement")
	if err != nil {
		return ExpressionEvaluation{}, err
	}
	slowdown, err := requireNoul(resp.Answers, "needs_pace_slowdown")
	if err != nil {
		return ExpressionEvaluation{}, err
	}

	return ExpressionEvaluation{
		LatencyMs:            latencyMs,
		InputTokens:          resp.Usage.inputTokens(),
		FaceVisible:          faceVisible,
		Expression:           expression.Choice,
		ExpressionConfidence: expression.Confidence,
		Probabilities:        copyProbabilities(expression.Probabilities),
		Engagement:           engagement.Score,
		NeedsPaceSlowdown:    slowdown,
	}, nil
}

// EvaluateToneAlignment scores how well assistant utterances followed a silent
// tone cue directive without leaking stage directions.
func (c *DecisionsClient) EvaluateToneAlignment(ctx context.Context, cueDirective string, assistantUtterances []string) (ToneScoreEvaluation, error) {
	directive := strings.TrimSpace(cueDirective)
	if directive == "" {
		return ToneScoreEvaluation{}, errors.New("decisions: cue directive is required")
	}
	var cleaned []string
	var totalRunes int
	for _, u := range assistantUtterances {
		if trimmed := strings.TrimSpace(u); trimmed != "" {
			cleaned = append(cleaned, trimmed)
			totalRunes += len([]rune(trimmed))
		}
	}
	if len(cleaned) == 0 {
		return ToneScoreEvaluation{}, errors.New("decisions: at least one assistant utterance is required")
	}

	var b strings.Builder
	b.WriteString("Active tone cue directive:\n")
	b.WriteString(directive)
	b.WriteString("\n\nAssistant utterances:\n")
	for i, u := range cleaned {
		fmt.Fprintf(&b, "%d. %s\n", i+1, u)
	}

	reqBody := decisionRequest{
		Model: c.model,
		Input: []decisionInputBlock{
			{
				Type: "text",
				Text: b.String(),
			},
		},
		Questions: map[string]decisionQuestion{
			"tone_alignment": {
				Type:         "score",
				Instructions: "Rate how well the assistant utterances embodied the active tone cue directive.",
				Criteria:     toneAlignmentRubric,
			},
			"leaked_stage_direction": {
				Type:         "noul",
				Instructions: "Did the assistant explicitly mention a card, HUD, stage direction, camera, sensor, or detecting the listener's mood or facial expression?",
			},
		},
	}

	resp, latencyMs, err := c.doDecision(ctx, "evaluate_tone_alignment", reqBody,
		slog.Int("directive_chars", len([]rune(directive))),
		slog.Int("utterance_count", len(cleaned)),
		slog.Int("utterance_chars", totalRunes),
	)
	if err != nil {
		return ToneScoreEvaluation{}, err
	}

	alignment, err := requireScore(resp.Answers, "tone_alignment")
	if err != nil {
		return ToneScoreEvaluation{}, err
	}
	leaked, err := requireNoul(resp.Answers, "leaked_stage_direction")
	if err != nil {
		return ToneScoreEvaluation{}, err
	}

	return ToneScoreEvaluation{
		LatencyMs:               latencyMs,
		InputTokens:             resp.Usage.inputTokens(),
		ToneAlignmentScore:      alignment.Score,
		ToneAlignmentConfidence: alignment.Confidence,
		LeakedStageDirection:    leaked,
		Probabilities:           copyProbabilities(alignment.Probabilities),
	}, nil
}

func (c *DecisionsClient) doDecision(ctx context.Context, op string, reqBody decisionRequest, logAttrs ...slog.Attr) (decisionResponse, int64, error) {
	if c.apiKey == "" {
		return decisionResponse{}, 0, errors.New("decisions: API key is required")
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return decisionResponse{}, 0, fmt.Errorf("decisions: marshal request: %w", err)
	}

	callCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	endpoint := c.baseURL + "/v1beta/decisions"
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return decisionResponse{}, 0, fmt.Errorf("decisions: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", c.apiKey)

	start := time.Now()
	httpResp, err := c.httpClient.Do(req)
	latencyMs := time.Since(start).Milliseconds()
	if err != nil {
		attrs := append([]slog.Attr{
			slog.String("op", op),
			slog.String("model", c.model),
			slog.Int64("latency_ms", latencyMs),
			slog.String("err", err.Error()),
		}, logAttrs...)
		c.logger.LogAttrs(ctx, slog.LevelWarn, "decisions request failed", attrs...)
		return decisionResponse{}, latencyMs, fmt.Errorf("decisions: request failed: %w", err)
	}
	defer func() {
		_ = httpResp.Body.Close()
	}()

	if httpResp.StatusCode < http.StatusOK || httpResp.StatusCode >= http.StatusMultipleChoices {
		snippetBytes, _ := io.ReadAll(io.LimitReader(httpResp.Body, maxUpstreamErrorBytes))
		snippet := strings.TrimSpace(string(snippetBytes))
		attrs := append([]slog.Attr{
			slog.String("op", op),
			slog.String("model", c.model),
			slog.Int("status", httpResp.StatusCode),
			slog.Int64("latency_ms", latencyMs),
		}, logAttrs...)
		c.logger.LogAttrs(ctx, slog.LevelWarn, "decisions upstream error", attrs...)
		if snippet != "" {
			return decisionResponse{}, latencyMs, fmt.Errorf("decisions: upstream returned HTTP %d: %s", httpResp.StatusCode, snippet)
		}
		return decisionResponse{}, latencyMs, fmt.Errorf("decisions: upstream returned HTTP %d", httpResp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(httpResp.Body, maxDecisionResponseBytes+1))
	if err != nil {
		return decisionResponse{}, latencyMs, fmt.Errorf("decisions: read response: %w", err)
	}
	if len(body) > maxDecisionResponseBytes {
		return decisionResponse{}, latencyMs, errors.New("decisions: response body exceeds 1 MiB limit")
	}

	var parsed decisionResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return decisionResponse{}, latencyMs, fmt.Errorf("decisions: decode response: %w", err)
	}
	if parsed.PromptFeedback != nil && parsed.PromptFeedback.BlockReason != "" {
		return decisionResponse{}, latencyMs, fmt.Errorf("decisions: input blocked (%s)", parsed.PromptFeedback.BlockReason)
	}

	attrs := append([]slog.Attr{
		slog.String("op", op),
		slog.String("model", c.model),
		slog.Int("status", httpResp.StatusCode),
		slog.Int64("latency_ms", latencyMs),
		slog.Int("input_tokens", parsed.Usage.inputTokens()),
		slog.Int("answer_count", len(parsed.Answers)),
	}, logAttrs...)
	c.logger.LogAttrs(ctx, slog.LevelDebug, "decisions call completed", attrs...)

	return parsed, latencyMs, nil
}

func validateBase64Image(raw string) (int, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, "", errors.New("decisions: imageBase64 is required")
	}
	if len(trimmed) > 2*maxDecisionImageBytes {
		return 0, "", fmt.Errorf("decisions: image exceeds maximum decoded size of %d bytes", maxDecisionImageBytes)
	}
	decoded, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		return 0, "", fmt.Errorf("decisions: invalid base64 image: %w", err)
	}
	if len(decoded) == 0 {
		return 0, "", errors.New("decisions: decoded image is empty")
	}
	if len(decoded) > maxDecisionImageBytes {
		return 0, "", fmt.Errorf("decisions: image exceeds maximum decoded size of %d bytes", maxDecisionImageBytes)
	}
	return len(decoded), base64.StdEncoding.EncodeToString(decoded), nil
}

func requireAnswer(answers map[string]decisionAnswer, key string) (decisionAnswer, error) {
	ans, ok := answers[key]
	if !ok {
		return decisionAnswer{}, fmt.Errorf("decisions: response missing answer %q", key)
	}
	return ans, nil
}

func requireNoul(answers map[string]decisionAnswer, key string) (float64, error) {
	ans, err := requireAnswer(answers, key)
	if err != nil {
		return 0, err
	}
	if ans.Noul == nil {
		return 0, fmt.Errorf("decisions: answer %q missing noul value", key)
	}
	return *ans.Noul, nil
}

type scoreResult struct {
	Score         float64
	Confidence    float64
	Probabilities map[string]float64
}

func requireScore(answers map[string]decisionAnswer, key string) (scoreResult, error) {
	ans, err := requireAnswer(answers, key)
	if err != nil {
		return scoreResult{}, err
	}
	if ans.Score == nil {
		return scoreResult{}, fmt.Errorf("decisions: answer %q missing score value", key)
	}
	return scoreResult{
		Score:         *ans.Score,
		Confidence:    ans.Confidence,
		Probabilities: ans.Probabilities,
	}, nil
}

func copyProbabilities(src map[string]float64) map[string]float64 {
	dst := make(map[string]float64, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

type decisionRequest struct {
	Model     string                      `json:"model"`
	Input     []decisionInputBlock        `json:"input"`
	Questions map[string]decisionQuestion `json:"questions"`
}

type decisionInputBlock struct {
	Type     string `json:"type"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	Text     string `json:"text,omitempty"`
}

type decisionQuestion struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	Criteria     any    `json:"criteria,omitempty"`
}

type decisionResponse struct {
	Answers        map[string]decisionAnswer `json:"answers"`
	PromptFeedback *decisionPromptFeedback   `json:"prompt_feedback"`
	Usage          *decisionUsage            `json:"usage"`
}

type decisionAnswer struct {
	Type          string             `json:"type"`
	Noul          *float64           `json:"noul"`
	Choice        string             `json:"choice"`
	Score         *float64           `json:"score"`
	Confidence    float64            `json:"confidence"`
	Probabilities map[string]float64 `json:"probabilities"`
}

type decisionPromptFeedback struct {
	BlockReason        string `json:"block_reason"`
	BlockReasonMessage string `json:"block_reason_message"`
}

type decisionUsage struct {
	InputTokens       int `json:"inputTokens"`
	OutputTokens      int `json:"outputTokens"`
	TotalInputTokens  int `json:"total_input_tokens"`
	TotalOutputTokens int `json:"total_output_tokens"`
}

func (u *decisionUsage) inputTokens() int {
	if u == nil {
		return 0
	}
	if u.TotalInputTokens > 0 {
		return u.TotalInputTokens
	}
	return u.InputTokens
}
