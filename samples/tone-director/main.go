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
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
	"github.com/ghchinoy/livebridge/interactions"
	"google.golang.org/genai"
)

const (
	defaultMaxConcurrentSessions = 16
	maxExpressionBodyBytes       = 2 << 20   // 2 MiB for base64 JPEG + context + config
	maxScoreBodyBytes            = 256 << 10 // 256 KiB for post-hoc utterance scoring
)

const toneDirectorSystemInstruction = `You are a warm, articulate, full-duplex voice collaborator and presenter.
You may receive silent on-screen cue cards on the visual HUD channel (stream_id "hud") or query smoothed listener state via get_listener_state.
Treat every HUD cue card or listener state snapshot strictly as private, unspoken stage direction:
- Adjust your vocal tone, warmth, clarity, energy, and speaking pace naturally to match the cue.
- Keep responses natural, concise, and conversational.
- NEVER mention, acknowledge, or hint at seeing a cue card, HUD, stage direction, camera, sensor, facial expression, or detecting the listener's mood.`

type serverConfig struct {
	InteractionsClient *interactions.Client
	DecisionsClient    *DecisionsClient
	MoodStore          *MoodStore
	OriginPolicy       *livebridge.OriginPolicy
	Guard              *auth.ServerGuard
	DefaultModel       string
	DefaultVoice       string
	SessionSecret      []byte
	Logger             *slog.Logger
	Now                func() time.Time
}

type expressionRequest struct {
	SessionID        string            `json:"sessionId"`
	ImageBase64      string            `json:"imageBase64"`
	MimeType         string            `json:"mimeType,omitempty"`
	RecentTranscript string            `json:"recentTranscript,omitempty"`
	Config           *HysteresisConfig `json:"config,omitempty"`
}

type expressionResponse struct {
	LatencyMs            int64              `json:"latencyMs"`
	InputTokens          int                `json:"inputTokens"`
	FaceVisible          float64            `json:"faceVisible"`
	Expression           string             `json:"expression"`
	ExpressionConfidence float64            `json:"expressionConfidence"`
	Probabilities        map[string]float64 `json:"probabilities"`
	Engagement           float64            `json:"engagement"`
	NeedsPaceSlowdown    float64            `json:"needsPaceSlowdown"`
	Transition           TransitionResult   `json:"transition"`
}

type toneScoreRequest struct {
	CueDirective        string   `json:"cueDirective"`
	AssistantUtterances []string `json:"assistantUtterances"`
}

type toneDirectorServer struct {
	decisions *DecisionsClient
	moodStore *MoodStore
	logger    *slog.Logger
	now       func() time.Time
}

func main() {
	apiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if apiKey == "" {
		apiKey = strings.TrimSpace(os.Getenv("GOOGLE_API_KEY"))
	}
	if apiKey == "" {
		log.Fatal("GEMINI_API_KEY (or GOOGLE_API_KEY) is required for Tone Director (Live Interactions WebRTC + Gemini Decisions 2)")
	}

	port := envOr("PORT", "8097")
	model := envOr("GEMINI_LIVE_MODEL", interactions.ModelDuplex)
	voice := envOr("GEMINI_VOICE", "Puck")

	devFrontend := strings.TrimSpace(os.Getenv(auth.EnvDevFrontendURL))
	if devFrontend == "" {
		if _, err := os.Stat("frontend/dist"); err != nil {
			devFrontend = "http://localhost:5186"
		}
	}
	guard, err := auth.NewServerGuardFromEnv(auth.ServerGuardConfig{
		MaxConcurrentSessions: defaultMaxConcurrentSessions,
		DevFrontendURL:        devFrontend,
	})
	if err != nil {
		log.Fatal(err)
	}
	addr, err := guard.ResolveBindAddr(port)
	if err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	handler := newToneDirectorHandler(serverConfig{
		InteractionsClient: &interactions.Client{
			APIKey: apiKey,
			Logger: slog.Default(),
		},
		DecisionsClient: NewDecisionsClient(DecisionsClientConfig{
			APIKey: apiKey,
			Logger: slog.Default(),
		}),
		MoodStore:    NewMoodStore(),
		OriginPolicy: livebridge.NewOriginPolicyFromEnv(),
		Guard:        guard,
		DefaultModel: model,
		DefaultVoice: voice,
		Logger:       slog.Default(),
	})

	guard.PrintStartupNotice(os.Stderr, "Tone Director", addr)
	slog.Info("Tone Director listening",
		"url", auth.LocalBaseURL(addr),
		"addr", addr,
		"auth", guard.Mode(),
		"model", model,
		"voice", voice,
	)

	srv := livebridge.NewHTTPServer(addr, handler)
	srv.BaseContext = func(net.Listener) context.Context { return ctx }

	go func() {
		<-ctx.Done()
		stop()
		slog.Info("Shutting down Tone Director...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		_ = srv.Close()
	}()

	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func newToneDirectorHandler(cfg serverConfig) http.Handler {
	origins := cfg.OriginPolicy
	if origins == nil {
		origins = livebridge.NewOriginPolicyFromEnv()
	}
	guard := cfg.Guard
	if guard == nil {
		guard = auth.NewServerGuard(auth.ServerGuardConfig{
			MaxConcurrentSessions: defaultMaxConcurrentSessions,
		})
	}
	store := cfg.MoodStore
	if store == nil {
		store = NewMoodStore()
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	defaultModel := strings.TrimSpace(cfg.DefaultModel)
	if defaultModel == "" {
		defaultModel = interactions.ModelDuplex
	}
	defaultVoice := strings.TrimSpace(cfg.DefaultVoice)
	if defaultVoice == "" {
		defaultVoice = "Puck"
	}

	duplex := interactions.PresetResponsiveAssistant()
	duplex.EnableVisualHUD = true

	reg := buildToneDirectorRegistry(store)
	webrtcHandler := interactions.NewWebRTCHandler(interactions.WebRTCHandlerConfig{
		Client:        cfg.InteractionsClient,
		OriginPolicy:  origins,
		AllowedModels: interactions.DefaultAllowedModels(),
		Defaults: livebridge.SessionSpec{
			Mode:              livebridge.ModeAudio,
			Model:             defaultModel,
			VoiceName:         defaultVoice,
			LanguageCode:      "en-US",
			SystemInstruction: toneDirectorSystemInstruction,
		},
		Duplex: duplex,
		ClientOverridePolicy: livebridge.ClientOverridePolicy{
			AllowVoiceAndLanguage:  true,
			AllowSystemInstruction: false,
			AllowThinking:          true,
		},
		ClientDuplexPolicy: interactions.ClientDuplexPolicy{
			AllowBackchannel:     true,
			AllowInterruption:    true,
			AllowSilentSeedInput: true,
			AllowVisualHUD:       true,
			AllowGreetFirst:      true,
		},
		Registry:      reg,
		SessionSecret: cfg.SessionSecret,
		Logger:        logger,
		Now:           nowFn,
	})

	srv := &toneDirectorServer{
		decisions: cfg.DecisionsClient,
		moodStore: store,
		logger:    logger,
		now:       nowFn,
	}

	mux := http.NewServeMux()
	guard.MountAuthRoutes(mux)
	protectedDuplex := withOriginGate(origins, guard.RateLimiter().Middleware(guard.ProtectHTTP(webrtcHandler)))
	mux.Handle("/api/live/duplex", protectedDuplex)
	mux.Handle("/api/live/duplex/", protectedDuplex)
	mux.HandleFunc("/api/decisions/expression", withOriginAndMethod(origins, http.MethodPost, guard.ProtectHTTP(http.HandlerFunc(srv.handleExpression)).ServeHTTP))
	mux.HandleFunc("/api/decisions/score-session", withOriginAndMethod(origins, http.MethodPost, guard.ProtectHTTP(http.HandlerFunc(srv.handleScoreSession)).ServeHTTP))
	mux.HandleFunc("/api/decisions/session/{id}", withOriginAndMethod(origins, http.MethodDelete, guard.ProtectHTTP(http.HandlerFunc(srv.handleResetSession)).ServeHTTP))

	if _, err := os.Stat("frontend/dist"); err == nil {
		mux.Handle("/", guard.ProtectHTTP(http.FileServer(http.Dir("frontend/dist"))))
	}

	return guard.GuardMux(livebridge.WebmcpHeaders(livebridge.NewWebmcpHeadersFromEnv(), mux))
}

func sessionOwnerFromContext(ctx context.Context) string {
	id, ok := auth.IdentityFromContext(ctx)
	if !ok || strings.TrimSpace(id.Subject) == "" {
		return ""
	}
	return id.Provider + ":" + id.Subject
}

func withOriginGate(origins *livebridge.OriginPolicy, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !origins.Allows(r) {
			writeJSONError(w, http.StatusForbidden, "origin not allowed")
			return
		}
		if r.Method == http.MethodOptions {
			if origin := r.Header.Get("Origin"); origin != "" {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Methods", "POST, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Accept, Content-Type, Authorization, "+interactions.SessionHeader)
				w.Header().Add("Vary", "Origin")
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func buildToneDirectorRegistry(store *MoodStore) *livebridge.FuncRegistry {
	reg := livebridge.NewFuncRegistry()
	reg.Register(
		&genai.FunctionDeclaration{
			Name:        "get_listener_state",
			Description: "Returns the latest hysteresis-smoothed listener expression, engagement score, pace guidance, and stage-direction cue. Use silently to calibrate tone and pacing without mentioning sensors or mood detection.",
			Parameters: &genai.Schema{
				Type: genai.TypeObject,
				Properties: map[string]*genai.Schema{
					"sessionId": {
						Type:        genai.TypeString,
						Description: "Optional experiment session identifier. When omitted or empty, returns the most recently observed session.",
					},
				},
			},
		},
		func(ctx context.Context, args map[string]any) (map[string]any, error) {
			owner := sessionOwnerFromContext(ctx)
			sessionID, _ := args["sessionId"].(string)
			sessionID = strings.TrimSpace(sessionID)

			var (
				snap MoodSnapshot
				ok   bool
			)
			if sessionID != "" {
				snap, ok = store.SnapshotForOwner(owner, sessionID)
			} else {
				snap, ok = store.LatestSnapshotForOwner(owner)
			}
			if !ok {
				return map[string]any{
					"status": "no_observation",
				}, nil
			}
			return moodSnapshotToMap(snap), nil
		},
	)
	return reg
}

func moodSnapshotToMap(snap MoodSnapshot) map[string]any {
	res := map[string]any{
		"status":               "ok",
		"sessionId":            snap.SessionID,
		"activeState":          snap.ActiveState,
		"pendingStreak":        snap.PendingStreak,
		"faceVisible":          snap.FaceVisible,
		"expressionConfidence": snap.ExpressionConfidence,
		"engagement":           snap.Engagement,
		"needsPaceSlowdown":    snap.NeedsPaceSlowdown,
		"lastObservedAt":       snap.LastObservedAt.UTC().Format(time.RFC3339),
	}
	if snap.PendingCandidate != "" {
		res["pendingCandidate"] = snap.PendingCandidate
	}
	if !snap.LastTransitionAt.IsZero() {
		res["lastTransitionAt"] = snap.LastTransitionAt.UTC().Format(time.RFC3339)
	}
	if snap.Cue != nil {
		res["cue"] = map[string]any{
			"title":  snap.Cue.Title,
			"text":   snap.Cue.Text,
			"detail": snap.Cue.Detail,
			"urgent": snap.Cue.Urgent,
		}
	}
	return res
}

func (s *toneDirectorServer) handleExpression(w http.ResponseWriter, r *http.Request) {
	if s.decisions == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "decisions client is not configured")
		return
	}

	var req expressionRequest
	if !decodeJSONBody(w, r, &req, maxExpressionBodyBytes) {
		return
	}

	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		writeJSONError(w, http.StatusBadRequest, "sessionId is required")
		return
	}
	if _, _, err := validateBase64Image(req.ImageBase64); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid imageBase64")
		return
	}
	mimeType := strings.TrimSpace(req.MimeType)
	if mimeType != "" && !strings.HasPrefix(mimeType, "image/") {
		writeJSONError(w, http.StatusBadRequest, "unsupported mimeType")
		return
	}

	eval, err := s.decisions.EvaluateExpression(r.Context(), ExpressionInput{
		ImageBase64:      req.ImageBase64,
		MimeType:         mimeType,
		RecentTranscript: req.RecentTranscript,
	})
	if err != nil {
		s.writeUpstreamError(w, "evaluate_expression", err)
		return
	}

	cfg := DefaultHysteresisConfig()
	if req.Config != nil {
		cfg = *req.Config
	}
	obs := MoodObservation{
		FaceVisible:          eval.FaceVisible,
		Expression:           eval.Expression,
		ExpressionConfidence: eval.ExpressionConfidence,
		Engagement:           eval.Engagement,
		NeedsPaceSlowdown:    eval.NeedsPaceSlowdown,
	}
	owner := sessionOwnerFromContext(r.Context())
	transition, err := s.moodStore.ObserveForOwner(owner, sessionID, s.now().UTC(), obs, cfg)
	if errors.Is(err, ErrSessionForbidden) {
		writeJSONError(w, http.StatusForbidden, "session belongs to another user")
		return
	}

	s.logger.Debug("expression decision evaluated",
		"latency_ms", eval.LatencyMs,
		"input_tokens", eval.InputTokens,
		"expression", eval.Expression,
		"changed", transition.Changed,
		"should_emit_hud", transition.ShouldEmitHud,
		"suppressed_reason", transition.SuppressedReason,
	)

	writeJSON(w, http.StatusOK, expressionResponse{
		LatencyMs:            eval.LatencyMs,
		InputTokens:          eval.InputTokens,
		FaceVisible:          eval.FaceVisible,
		Expression:           eval.Expression,
		ExpressionConfidence: eval.ExpressionConfidence,
		Probabilities:        eval.Probabilities,
		Engagement:           eval.Engagement,
		NeedsPaceSlowdown:    eval.NeedsPaceSlowdown,
		Transition:           transition,
	})
}

func (s *toneDirectorServer) handleScoreSession(w http.ResponseWriter, r *http.Request) {
	if s.decisions == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "decisions client is not configured")
		return
	}

	var req toneScoreRequest
	if !decodeJSONBody(w, r, &req, maxScoreBodyBytes) {
		return
	}

	directive := strings.TrimSpace(req.CueDirective)
	if directive == "" {
		writeJSONError(w, http.StatusBadRequest, "cueDirective is required")
		return
	}
	hasUtterance := false
	for _, u := range req.AssistantUtterances {
		if strings.TrimSpace(u) != "" {
			hasUtterance = true
			break
		}
	}
	if !hasUtterance {
		writeJSONError(w, http.StatusBadRequest, "assistantUtterances must contain at least one non-empty utterance")
		return
	}

	score, err := s.decisions.EvaluateToneAlignment(r.Context(), directive, req.AssistantUtterances)
	if err != nil {
		s.writeUpstreamError(w, "evaluate_tone_alignment", err)
		return
	}

	s.logger.Debug("session tone alignment evaluated",
		"latency_ms", score.LatencyMs,
		"input_tokens", score.InputTokens,
		"utterance_count", len(req.AssistantUtterances),
	)

	writeJSON(w, http.StatusOK, score)
}

func (s *toneDirectorServer) handleResetSession(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "session id is required")
		return
	}
	if err := s.moodStore.ResetForOwner(sessionOwnerFromContext(r.Context()), id); errors.Is(err, ErrSessionForbidden) {
		writeJSONError(w, http.StatusForbidden, "session belongs to another user")
		return
	}
	s.logger.Debug("reset mood session", "session_id_len", len(id))
	w.WriteHeader(http.StatusNoContent)
}

func (s *toneDirectorServer) writeUpstreamError(w http.ResponseWriter, op string, err error) {
	s.logger.Warn("decisions endpoint error", "op", op, "err_type", fmt.Sprintf("%T", err))
	if errors.Is(err, context.DeadlineExceeded) {
		writeJSONError(w, http.StatusGatewayTimeout, "upstream decisions request timed out")
		return
	}
	writeJSONError(w, http.StatusBadGateway, "upstream decisions service error")
}

func withOriginAndMethod(origins *livebridge.OriginPolicy, method string, next http.HandlerFunc) http.HandlerFunc {
	allowMethods := method + ", OPTIONS"
	return func(w http.ResponseWriter, r *http.Request) {
		hdr := w.Header()
		hdr.Set("Cache-Control", "no-store")
		hdr.Set("Pragma", "no-cache")
		hdr.Add("Vary", "Origin")

		if !origins.Allows(r) {
			writeJSONError(w, http.StatusForbidden, "origin not allowed")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			hdr.Set("Access-Control-Allow-Origin", origin)
			hdr.Set("Access-Control-Allow-Methods", allowMethods)
			hdr.Set("Access-Control-Allow-Headers", "Accept, Content-Type, Authorization")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != method {
			hdr.Set("Allow", allowMethods)
			writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		next(w, r)
	}
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return false
		}
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
