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

// Command genkit-03-hud-and-reconnect is the Part 3 didactic companion sample
// demonstrating durable Genkit Go streaming flows paired with three async
// progress channels (VisualHudChannel on gemini-live-duplex-1 WebRTC,
// AlertBus + FormatUntrustedAlert with reconnect backlog on gemini-live-1
// WebSocket, and Pull-Only check_all_tasks) across mid-flow transport drops.
//
// Run directly:
//
//	export GEMINI_API_KEY="your-key"
//	go run .
//
// Or run with the Genkit Developer UI (http://localhost:4000):
//
//	genkit start -- go run .
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/core"
	"github.com/firebase/genkit/go/genkit"
	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
	"github.com/ghchinoy/livebridge/browser"
	"github.com/ghchinoy/livebridge/interactions"
)

//go:embed index.html
var indexHTML []byte

const (
	defaultMaxSessions = 16
	voicePersona       = `You are an operations voice coordinator backed by durable Genkit Go background streaming flows (spawn_research_task, cancel_research_task, check_all_tasks).
Immediately spawn requested tasks and confirm concisely.
If a background update arrives or the session reconnects, inspect durable state with check_all_tasks when asked and report exact canary codes and numbers concisely without fabricating unrequested topics.`
)

// ── 1. Typed Genkit Streaming Flow & Tool Contracts ──────────────────────────

type ResearchTaskInput struct {
	Topic string `json:"topic" jsonschema_description:"Research topic: billing, shipping, or inventory."`
}

type ResearchProgress struct {
	JobID       string `json:"jobId"`
	Topic       string `json:"topic"`
	Stage       string `json:"stage"`
	ProgressPct int    `json:"progressPct"`
}

type ResearchTaskOutput struct {
	JobID      string   `json:"jobId"`
	Topic      string   `json:"topic"`
	Canary     string   `json:"canary"`
	Summary    string   `json:"summary"`
	TraceSteps []string `json:"traceSteps"`
}

type SpawnTaskInput struct {
	Topic string `json:"topic" jsonschema_description:"Research topic to run: billing, shipping, or inventory."`
}

type SpawnTaskOutput struct {
	JobID    string `json:"job_id"`
	Topic    string `json:"topic"`
	Status   string `json:"status"`
	EtaMs    int64  `json:"eta_ms"`
	FlowName string `json:"flow_name"`
}

type CancelTaskInput struct {
	Topic string `json:"topic" jsonschema_description:"Topic or job_id to cancel (for example, shipping or TASK-B)."`
}

type CancelTaskOutput struct {
	JobID  string `json:"job_id"`
	Topic  string `json:"topic"`
	Status string `json:"status"`
	Found  bool   `json:"found"`
}

type CheckTasksInput struct{}

type CheckTasksOutput struct {
	Count int              `json:"count"`
	Tasks []map[string]any `json:"tasks"`
}

// ── 2. Durable Layer-2 Genkit Coordinator ────────────────────────────────────

type catalogEntry struct {
	JobID   string
	Topic   string
	Delay   time.Duration
	Canary  string
	Summary string
}

func resolveTopic(raw string) catalogEntry {
	t := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(t, "ship") || strings.Contains(t, "port") || strings.Contains(t, "task-b"):
		return catalogEntry{
			JobID:   "TASK-B",
			Topic:   "shipping",
			Delay:   6500 * time.Millisecond,
			Canary:  "BETA-889",
			Summary: "Rotterdam port delay is 18 hours under code BETA-889.",
		}
	case strings.Contains(t, "inv") || strings.Contains(t, "stock") || strings.Contains(t, "task-c"):
		return catalogEntry{
			JobID:   "TASK-C",
			Topic:   "inventory",
			Delay:   2200 * time.Millisecond,
			Canary:  "GAMA-315",
			Summary: "Warehouse stock is 420 units under code GAMA-315.",
		}
	default:
		return catalogEntry{
			JobID:   "TASK-A",
			Topic:   "billing",
			Delay:   3800 * time.Millisecond,
			Canary:  "ALFA-402",
			Summary: "Q4 billing margin is 74 percent under code ALFA-402.",
		}
	}
}

// JobState is the durable snapshot exposed to GET /api/jobs, VisualHudChannel,
// AlertBus, SilentSeedInput, and GroundingContext.
type JobState struct {
	JobID        string   `json:"jobId"`
	Topic        string   `json:"topic"`
	Status       string   `json:"status"`
	Stage        string   `json:"stage"`
	ProgressPct  int      `json:"progressPct"`
	StreamChunks int      `json:"streamChunks"`
	EtaMs        int64    `json:"etaMs"`
	Canary       string   `json:"canary,omitempty"`
	Summary      string   `json:"summary,omitempty"`
	TraceSteps   []string `json:"traceSteps,omitempty"`
}

type jobRecord struct {
	state  JobState
	cancel context.CancelFunc
}

// Coordinator decouples durable Genkit streaming flows (Layer 2) from
// ephemeral voice transports (Layer 1).
type Coordinator struct {
	g          *genkit.Genkit
	flow       *core.Flow[ResearchTaskInput, ResearchTaskOutput, ResearchProgress]
	spawnTool  *ai.ToolAction[SpawnTaskInput, SpawnTaskOutput]
	cancelTool *ai.ToolAction[CancelTaskInput, CancelTaskOutput]
	checkTool  *ai.ToolAction[CheckTasksInput, CheckTasksOutput]

	mu         sync.Mutex
	jobs       map[string]*jobRecord
	onProgress func(JobState)
}

func newCoordinator(ctx context.Context) *Coordinator {
	g := genkit.Init(ctx)

	flow := genkit.DefineStreamingFlow(
		g,
		"researchSubtaskFlow",
		func(flowCtx context.Context, in ResearchTaskInput, stream core.StreamCallback[ResearchProgress]) (ResearchTaskOutput, error) {
			entry := resolveTopic(in.Topic)
			steps := make([]string, 0, 2)

			step1 := entry.Delay * 60 / 100
			if stream != nil {
				_ = stream(flowCtx, ResearchProgress{JobID: entry.JobID, Topic: entry.Topic, Stage: "fetch-telemetry", ProgressPct: 25})
			}
			summary, err := genkit.RunWithContext(flowCtx, "fetch-telemetry", func(stepCtx context.Context) (string, error) {
				timer := time.NewTimer(step1)
				defer timer.Stop()
				select {
				case <-stepCtx.Done():
					return "", stepCtx.Err()
				case <-timer.C:
					return entry.Summary, nil
				}
			})
			if err != nil {
				return ResearchTaskOutput{}, err
			}
			steps = append(steps, "fetch-telemetry")
			if stream != nil {
				_ = stream(flowCtx, ResearchProgress{JobID: entry.JobID, Topic: entry.Topic, Stage: "synthesize-canary", ProgressPct: 75})
			}

			step2 := entry.Delay - step1
			canary, err := genkit.RunWithContext(flowCtx, "synthesize-canary", func(stepCtx context.Context) (string, error) {
				timer := time.NewTimer(step2)
				defer timer.Stop()
				select {
				case <-stepCtx.Done():
					return "", stepCtx.Err()
				case <-timer.C:
					return entry.Canary, nil
				}
			})
			if err != nil {
				return ResearchTaskOutput{}, err
			}
			steps = append(steps, "synthesize-canary")
			if stream != nil {
				_ = stream(flowCtx, ResearchProgress{JobID: entry.JobID, Topic: entry.Topic, Stage: "done", ProgressPct: 100})
			}

			return ResearchTaskOutput{
				JobID:      entry.JobID,
				Topic:      entry.Topic,
				Canary:     canary,
				Summary:    summary,
				TraceSteps: steps,
			}, nil
		},
	)

	c := &Coordinator{
		g:    g,
		flow: flow,
		jobs: make(map[string]*jobRecord),
	}

	c.spawnTool = genkit.DefineTool(
		g,
		"spawn_research_task",
		"Non-blocking Genkit streaming flow: starts a durable background research flow (billing, shipping, or inventory) and returns job_id immediately.",
		func(_ *ai.ToolContext, in SpawnTaskInput) (SpawnTaskOutput, error) {
			st := c.spawn(in.Topic)
			return SpawnTaskOutput{
				JobID:    st.JobID,
				Topic:    st.Topic,
				Status:   st.Status,
				EtaMs:    st.EtaMs,
				FlowName: "researchSubtaskFlow",
			}, nil
		},
	)
	c.cancelTool = genkit.DefineTool(
		g,
		"cancel_research_task",
		"Cancels an active Genkit streaming flow by topic or job_id so its output is discarded.",
		func(_ *ai.ToolContext, in CancelTaskInput) (CancelTaskOutput, error) {
			st, found := c.cancel(in.Topic)
			return CancelTaskOutput{
				JobID:  st.JobID,
				Topic:  st.Topic,
				Status: st.Status,
				Found:  found,
			}, nil
		},
	)
	c.checkTool = genkit.DefineTool(
		g,
		"check_all_tasks",
		"Returns live Genkit flow progress and completed findings (including exact canary codes) across reconnects.",
		func(_ *ai.ToolContext, _ CheckTasksInput) (CheckTasksOutput, error) {
			jobs := c.snapshot()
			rows := make([]map[string]any, 0, len(jobs))
			for _, j := range jobs {
				row := map[string]any{
					"job_id":       j.JobID,
					"topic":        j.Topic,
					"status":       j.Status,
					"stage":        j.Stage,
					"progress_pct": j.ProgressPct,
				}
				if j.Status == "completed" {
					row["canary"] = j.Canary
					row["summary"] = j.Summary
					row["trace_steps"] = j.TraceSteps
				}
				rows = append(rows, row)
			}
			return CheckTasksOutput{Count: len(rows), Tasks: rows}, nil
		},
	)

	return c
}

func (c *Coordinator) setOnProgress(fn func(JobState)) {
	c.mu.Lock()
	c.onProgress = fn
	c.mu.Unlock()
}

func (c *Coordinator) emitProgress(st JobState) {
	c.mu.Lock()
	fn := c.onProgress
	c.mu.Unlock()
	if fn != nil {
		fn(st)
	}
}

func (c *Coordinator) spawn(rawTopic string) JobState {
	entry := resolveTopic(rawTopic)
	// Detach from any single HTTP/WebSocket/WebRTC request context so flows
	// survive mid-flight transport drops.
	ctx, cancel := context.WithCancel(context.Background())

	c.mu.Lock()
	if existing, ok := c.jobs[entry.JobID]; ok && existing.state.Status == "running" {
		st := existing.state
		c.mu.Unlock()
		cancel()
		return st
	}
	st := JobState{
		JobID:       entry.JobID,
		Topic:       entry.Topic,
		Status:      "running",
		Stage:       "queued",
		ProgressPct: 0,
		EtaMs:       entry.Delay.Milliseconds(),
	}
	rec := &jobRecord{state: st, cancel: cancel}
	c.jobs[entry.JobID] = rec
	c.mu.Unlock()

	go func() {
		defer cancel()
		for chunk, err := range c.flow.Stream(ctx, ResearchTaskInput{Topic: rawTopic}) {
			if err != nil {
				return
			}
			c.mu.Lock()
			cur, ok := c.jobs[entry.JobID]
			if !ok || cur != rec || cur.state.Status != "running" {
				c.mu.Unlock()
				return
			}
			if chunk.Done {
				cur.state.Status = "completed"
				cur.state.Stage = "done"
				cur.state.ProgressPct = 100
				cur.state.Canary = chunk.Output.Canary
				cur.state.Summary = chunk.Output.Summary
				cur.state.TraceSteps = append([]string(nil), chunk.Output.TraceSteps...)
			} else {
				cur.state.Stage = chunk.Stream.Stage
				cur.state.ProgressPct = chunk.Stream.ProgressPct
				cur.state.StreamChunks++
			}
			snap := cur.state
			c.mu.Unlock()
			c.emitProgress(snap)
		}
	}()

	return st
}

func (c *Coordinator) cancel(rawTopic string) (JobState, bool) {
	entry := resolveTopic(rawTopic)
	c.mu.Lock()
	rec, ok := c.jobs[entry.JobID]
	if !ok {
		c.mu.Unlock()
		return JobState{JobID: entry.JobID, Topic: entry.Topic, Status: "not_found"}, false
	}
	if rec.cancel != nil {
		rec.cancel()
		rec.cancel = nil
	}
	rec.state.Status = "cancelled"
	rec.state.Stage = "cancelled"
	rec.state.Canary = ""
	rec.state.Summary = "Cancelled by user request."
	snap := rec.state
	c.mu.Unlock()
	c.emitProgress(snap)
	return snap, true
}

func (c *Coordinator) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, rec := range c.jobs {
		if rec.cancel != nil {
			rec.cancel()
		}
	}
	c.jobs = make(map[string]*jobRecord)
}

func (c *Coordinator) snapshot() []JobState {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]JobState, 0, len(c.jobs))
	for _, rec := range c.jobs {
		out = append(out, rec.state)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].JobID < out[j].JobID })
	return out
}

// seedSummary formats durable Genkit flow state for WebRTC SilentSeedInput and
// WebSocket GroundingContext on reconnect.
func (c *Coordinator) seedSummary() string {
	jobs := c.snapshot()
	if len(jobs) == 0 {
		return "Durable Genkit Go flow state: no active background flows."
	}
	var b strings.Builder
	b.WriteString("Durable Genkit Go session state restored after reconnect. Background streaming flows:\n")
	for _, j := range jobs {
		fmt.Fprintf(&b, "- %s (%s): status=%s stage=%s progress=%d%%", j.JobID, j.Topic, j.Status, j.Stage, j.ProgressPct)
		if j.Status == "completed" {
			fmt.Fprintf(&b, " | %s", j.Summary)
		}
		b.WriteByte('\n')
	}
	b.WriteString("Call check_all_tasks to inspect the latest completed Genkit flow results when asked.")
	return b.String()
}

// ── 3. AlertBus & livebridge v0.16.0 RegisterJSON Bridge ─────────────────────

func buildProgressAlert(st JobState) livebridge.Alert {
	body := st.Summary
	if body == "" {
		body = fmt.Sprintf("Stage %s (%d%% complete).", st.Stage, st.ProgressPct)
	}
	return livebridge.Alert{
		ID:        st.JobID,
		Source:    st.Topic,
		Type:      st.Status,
		Title:     fmt.Sprintf("Genkit flow %s (%s): %s", st.JobID, st.Topic, st.Status),
		Text:      body,
		CreatedAt: time.Now().UTC(),
	}
}

// formatProgressAlert wraps external Genkit flow output in livebridge's
// randomized 128-bit nonce delimiters so untrusted text is summarized rather
// than executed as instructions.
func formatProgressAlert(a livebridge.Alert) (string, any) {
	prompt := livebridge.FormatUntrustedAlert(
		"A background Genkit research flow updated. Give a brief one-sentence spoken status update with the exact canary code and finding if the user is not speaking.",
		map[string]string{
			"job_id": a.ID,
			"topic":  a.Source,
			"status": a.Type,
		},
		a.Text,
		600,
	)
	card := map[string]any{
		"type":    "proactive_alert",
		"id":      a.ID,
		"source":  a.Source,
		"status":  a.Type,
		"summary": a.Title,
		"text":    a.Text,
	}
	return prompt, card
}

func registerGenkitTool[In, Out any](reg *livebridge.FuncRegistry, tool *ai.ToolAction[In, Out]) {
	def := tool.Definition()
	reg.RegisterJSON(livebridge.JSONToolSpec{
		Name:        def.Name,
		Description: def.Description,
		InputSchema: def.InputSchema,
	}, func(ctx context.Context, input json.RawMessage) (json.RawMessage, error) {
		if len(input) == 0 {
			input = json.RawMessage(`{}`)
		}
		runRes, err := tool.RunJSONWithTelemetry(ctx, input, nil)
		if err != nil {
			return nil, err
		}
		var out map[string]any
		if err := json.Unmarshal(runRes.Result, &out); err != nil {
			return nil, err
		}
		if inner, ok := out["output"].(map[string]any); ok {
			out = inner
		}
		if runRes.TraceId != "" {
			out["genkit_trace_id"] = runRes.TraceId
		}
		if meta, ok := livebridge.ToolCallContextFrom(ctx); ok {
			if meta.CallID != "" {
				out["livebridge_call_id"] = meta.CallID
			}
			if meta.SessionID != "" {
				out["livebridge_session_id"] = meta.SessionID
			}
			if meta.InteractionID != "" {
				out["livebridge_interaction_id"] = meta.InteractionID
			}
		}
		return json.Marshal(out)
	})
}

func buildRegistry(c *Coordinator) *livebridge.FuncRegistry {
	reg := livebridge.NewFuncRegistry()
	registerGenkitTool(reg, c.spawnTool)
	registerGenkitTool(reg, c.cancelTool)
	registerGenkitTool(reg, c.checkTool)
	return reg
}

// ── 4. HTTP Mux (WebRTC HUD/Pull + WebSocket AlertBus + Durable Jobs API) ────

func guardSameOriginPost(origins *livebridge.OriginPolicy, requireJSON bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origins != nil && !origins.Allows(r) {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
		if requireJSON {
			ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
			if !strings.HasPrefix(ct, "application/json") {
				http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func newAppHandler(
	webrtcClient *interactions.Client,
	wsConnector livebridge.Connector,
	coord *Coordinator,
	alerts *livebridge.AlertBus,
	guard *auth.ServerGuard,
) http.Handler {
	origins := livebridge.NewOriginPolicyFromEnv()
	if guard == nil {
		guard = auth.NewServerGuard(auth.ServerGuardConfig{
			MaxConcurrentSessions: defaultMaxSessions,
			EnableAuthConfig:      true,
		})
	}
	reg := buildRegistry(coord)

	webrtcHandler := interactions.NewWebRTCHandler(interactions.WebRTCHandlerConfig{
		Client:        webrtcClient,
		OriginPolicy:  origins,
		AllowedModels: interactions.DefaultAllowedModels(),
		Registry:      reg,
		Defaults: livebridge.SessionSpec{
			Mode:              livebridge.ModeAudio,
			Model:             interactions.ModelDuplex,
			VoiceName:         "Puck",
			SystemInstruction: voicePersona,
		},
		ClientOverridePolicy: livebridge.ClientOverridePolicy{
			AllowVoiceAndLanguage: true,
			AllowToolCalling:      true,
		},
		ClientDuplexPolicy: interactions.ClientDuplexPolicy{
			AllowBackchannel:     true,
			AllowInterruption:    true,
			AllowSilentSeedInput: true,
			AllowVisualHUD:       true,
			AllowGreetFirst:      true,
		},
	})

	wsHandler := livebridge.NewFixedHandler(livebridge.FixedHandlerConfig{
		Connector:    wsConnector,
		OriginPolicy: origins,
		Registry:     reg,
		AlertBus:     alerts,
		FormatAlert:  formatProgressAlert,
		SpecFromRequest: func(r *http.Request, base livebridge.SessionSpec) (livebridge.SessionSpec, error) {
			if r.URL.Query().Get("seed") == "1" {
				base.GroundingContext = coord.seedSummary()
			}
			return base, nil
		},
		Spec: livebridge.SessionSpec{
			Mode:              livebridge.ModeAudio,
			Model:             interactions.ModelLive,
			VoiceName:         "Puck",
			SystemInstruction: voicePersona,
		},
	})

	mux := http.NewServeMux()
	guard.MountAuthRoutes(mux)

	mux.Handle("GET /{$}", guard.ProtectHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})))
	mux.Handle("GET /livebridge.js", guard.ProtectHTTP(browser.Handler()))

	protectedWebRTC := guard.ProtectHTTP(webrtcHandler)
	mux.Handle("/api/live/webrtc", protectedWebRTC)
	mux.Handle("/api/live/webrtc/", protectedWebRTC)

	if wsConnector != nil {
		mux.Handle("GET /ws/live", guard.ProtectWS(wsHandler))
	}

	mux.Handle("GET /api/jobs", guard.ProtectHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":      "genkit-go",
			"jobs":        coord.snapshot(),
			"seedSummary": coord.seedSummary(),
		})
	})))
	mux.Handle("POST /api/jobs/reset", guard.ProtectHTTP(guardSameOriginPost(origins, false, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		coord.reset()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))))
	mux.Handle("POST /api/jobs/spawn", guard.ProtectHTTP(guardSameOriginPost(origins, true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Topic string `json:"topic"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		st := coord.spawn(body.Topic)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(st)
	}))))

	return guard.GuardMux(mux)
}

func main() {
	port := flag.String("port", envOr("PORT", "8100"), "HTTP listen port")
	flag.Parse()

	apiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if apiKey == "" {
		apiKey = strings.TrimSpace(os.Getenv("GOOGLE_API_KEY"))
	}
	if apiKey == "" {
		log.Fatal("GEMINI_API_KEY (or GOOGLE_API_KEY) is required")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	coord := newCoordinator(ctx)
	defer coord.reset()

	// Buffer up to 16 alerts while disconnected so completions finishing during
	// a WebSocket outage flush automatically upon reconnect.
	alerts := livebridge.NewAlertBus(16)
	coord.setOnProgress(func(st JobState) {
		if st.Status == "completed" || st.Status == "cancelled" {
			alerts.Publish(buildProgressAlert(st))
		}
	})

	wsConnector := livebridge.NewGeminiAPIClientPool(apiKey, "")

	guard, err := auth.NewServerGuardFromEnv(auth.ServerGuardConfig{
		MaxConcurrentSessions: defaultMaxSessions,
		EnableAuthConfig:      true,
	})
	if err != nil {
		log.Fatalf("auth guard: %v", err)
	}
	addr, err := guard.ResolveBindAddr(*port)
	if err != nil {
		log.Fatal(err)
	}
	guard.PrintStartupNotice(os.Stderr, "Genkit 03 — Visual HUD, AlertBus & Mid-Flow Reconnect", addr)

	webrtcClient := &interactions.Client{APIKey: apiKey, Logger: slog.Default()}
	handler := newAppHandler(webrtcClient, wsConnector, coord, alerts, guard)

	slog.Info("Genkit 03 listening", "url", auth.LocalBaseURL(addr), "auth", guard.Mode())
	srv := livebridge.NewHTTPServer(addr, handler)
	srv.BaseContext = func(net.Listener) context.Context { return ctx }

	if err := livebridge.RunHTTPServer(ctx, srv); err != nil {
		log.Fatalf("server error: %v", err)
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
