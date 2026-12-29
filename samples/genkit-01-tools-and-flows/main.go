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

// Command genkit-01-tools-and-flows is the Part 1 didactic companion sample
// showing how to pair Gemini Live 1 and Gemini Live Duplex 1 (via livebridge)
// with typed Genkit Go tools and cancellable streaming flows.
//
// Run directly:
//
//	export GEMINI_API_KEY="your-key"
//	go run .
//
// Or run with the Genkit Developer UI (http://localhost:4000) to inspect live
// OpenTelemetry spans for every tool call and flow step:
//
//	genkit start -- go run .
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"flag"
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
	voicePersona       = `You are an operations voice coordinator backed by Genkit Go research workflows for billing, shipping, and inventory.
When the user asks to start a task, invoke your research tool immediately and briefly confirm.
When the user asks to cancel a task, call cancel_research_task immediately and never report cancelled findings.
When asked for status or final findings, call check_all_tasks and report exact canary codes concisely.`
)

// ── 1. Typed Genkit Flow & Tool Contracts ────────────────────────────────────

// ResearchTaskInput is the typed input passed to researchSubtaskFlow.
type ResearchTaskInput struct {
	Topic string `json:"topic" jsonschema_description:"Research topic: billing, shipping, or inventory."`
}

// ResearchProgress is emitted incrementally via core.StreamCallback as each
// traced Genkit step executes.
type ResearchProgress struct {
	JobID       string `json:"jobId"`
	Topic       string `json:"topic"`
	Stage       string `json:"stage"`
	ProgressPct int    `json:"progressPct"`
}

// ResearchTaskOutput is the typed final result produced by researchSubtaskFlow.
type ResearchTaskOutput struct {
	JobID      string   `json:"jobId"`
	Topic      string   `json:"topic"`
	Canary     string   `json:"canary"`
	Summary    string   `json:"summary"`
	TraceSteps []string `json:"traceSteps"`
}

// SpawnTaskInput is reflected into JSON Schema automatically by genkit.DefineTool.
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

type BlockingTaskOutput struct {
	JobID      string   `json:"job_id"`
	Topic      string   `json:"topic"`
	Status     string   `json:"status"`
	Canary     string   `json:"canary,omitempty"`
	Summary    string   `json:"summary,omitempty"`
	TraceSteps []string `json:"trace_steps,omitempty"`
	FlowName   string   `json:"flow_name"`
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

// ── 2. Genkit Streaming Flow & Durable Job Coordinator ───────────────────────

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

// JobState is returned by GET /api/jobs and check_all_tasks so both the browser
// UI and the voice model observe live Genkit flow progress.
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

// Coordinator owns the in-process Genkit Go runtime, streaming flow, and
// cancellable job state.
type Coordinator struct {
	g            *genkit.Genkit
	flow         *core.Flow[ResearchTaskInput, ResearchTaskOutput, ResearchProgress]
	spawnTool    *ai.ToolAction[SpawnTaskInput, SpawnTaskOutput]
	blockingTool *ai.ToolAction[SpawnTaskInput, BlockingTaskOutput]
	cancelTool   *ai.ToolAction[CancelTaskInput, CancelTaskOutput]
	checkTool    *ai.ToolAction[CheckTasksInput, CheckTasksOutput]

	mu   sync.Mutex
	jobs map[string]*jobRecord
}

func newCoordinator(ctx context.Context) *Coordinator {
	g := genkit.Init(ctx)

	flow := genkit.DefineStreamingFlow(
		g,
		"researchSubtaskFlow",
		func(flowCtx context.Context, in ResearchTaskInput, stream core.StreamCallback[ResearchProgress]) (ResearchTaskOutput, error) {
			entry := resolveTopic(in.Topic)
			steps := make([]string, 0, 2)

			if stream != nil {
				_ = stream(flowCtx, ResearchProgress{JobID: entry.JobID, Topic: entry.Topic, Stage: "fetch-telemetry", ProgressPct: 25})
			}
			summary, err := genkit.RunWithContext(flowCtx, "fetch-telemetry", func(stepCtx context.Context) (string, error) {
				timer := time.NewTimer(entry.Delay * 60 / 100)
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
			canary, err := genkit.RunWithContext(flowCtx, "synthesize-canary", func(stepCtx context.Context) (string, error) {
				timer := time.NewTimer(entry.Delay * 40 / 100)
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
		"Best practice (non-blocking): immediately starts a traced Genkit streaming flow for billing, shipping, or inventory and returns a job handle in <5 ms.",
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

	c.blockingTool = genkit.DefineTool(
		g,
		"run_research_task",
		"Anti-pattern comparison (blocking): executes researchSubtaskFlow inline for 2-6 seconds before returning.",
		func(toolCtx *ai.ToolContext, in SpawnTaskInput) (BlockingTaskOutput, error) {
			parent := context.Background()
			if toolCtx != nil && toolCtx.Context != nil {
				parent = toolCtx.Context
			}
			st := c.runBlocking(parent, in.Topic)
			return BlockingTaskOutput{
				JobID:      st.JobID,
				Topic:      st.Topic,
				Status:     st.Status,
				Canary:     st.Canary,
				Summary:    st.Summary,
				TraceSteps: st.TraceSteps,
				FlowName:   "researchSubtaskFlow",
			}, nil
		},
	)

	c.cancelTool = genkit.DefineTool(
		g,
		"cancel_research_task",
		"Cancels an active Genkit research flow by topic or job_id and discards its findings.",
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
		"Returns live status, Genkit flow stage, progress %, and completed canary findings for all tasks.",
		func(_ *ai.ToolContext, _ CheckTasksInput) (CheckTasksOutput, error) {
			snap := c.snapshot()
			rows := make([]map[string]any, 0, len(snap))
			for _, j := range snap {
				row := map[string]any{
					"job_id":        j.JobID,
					"topic":         j.Topic,
					"status":        j.Status,
					"stage":         j.Stage,
					"progress_pct":  j.ProgressPct,
					"stream_chunks": j.StreamChunks,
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

func (c *Coordinator) spawn(rawTopic string) JobState {
	entry := resolveTopic(rawTopic)
	flowCtx, cancel := context.WithCancel(context.Background())

	c.mu.Lock()
	if existing, ok := c.jobs[entry.JobID]; ok && existing.state.Status == "running" {
		st := existing.state
		c.mu.Unlock()
		cancel()
		return st
	}
	rec := &jobRecord{
		state: JobState{
			JobID:       entry.JobID,
			Topic:       entry.Topic,
			Status:      "running",
			Stage:       "queued",
			ProgressPct: 0,
			EtaMs:       entry.Delay.Milliseconds(),
		},
		cancel: cancel,
	}
	c.jobs[entry.JobID] = rec
	st := rec.state
	c.mu.Unlock()

	go func() {
		defer cancel()
		for chunk, err := range c.flow.Stream(flowCtx, ResearchTaskInput{Topic: rawTopic}) {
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
			c.mu.Unlock()
		}
	}()

	return st
}

func (c *Coordinator) runBlocking(parentCtx context.Context, rawTopic string) JobState {
	entry := resolveTopic(rawTopic)
	flowCtx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	c.mu.Lock()
	rec := &jobRecord{
		state: JobState{
			JobID:       entry.JobID,
			Topic:       entry.Topic,
			Status:      "running",
			Stage:       "blocking-inline",
			ProgressPct: 0,
			EtaMs:       entry.Delay.Milliseconds(),
		},
		cancel: cancel,
	}
	c.jobs[entry.JobID] = rec
	c.mu.Unlock()

	out, err := c.flow.Run(flowCtx, ResearchTaskInput{Topic: rawTopic})

	c.mu.Lock()
	defer c.mu.Unlock()
	cur, ok := c.jobs[entry.JobID]
	if !ok || cur != rec {
		return rec.state
	}
	if cur.state.Status == "cancelled" || err != nil {
		cur.state.Status = "cancelled"
		cur.state.Stage = "cancelled"
		cur.state.Canary = ""
		cur.state.Summary = ""
		return cur.state
	}
	cur.state.Status = "completed"
	cur.state.Stage = "done"
	cur.state.ProgressPct = 100
	cur.state.Canary = out.Canary
	cur.state.Summary = out.Summary
	cur.state.TraceSteps = append([]string(nil), out.TraceSteps...)
	return cur.state
}

func (c *Coordinator) cancel(rawTopic string) (JobState, bool) {
	entry := resolveTopic(rawTopic)
	c.mu.Lock()
	defer c.mu.Unlock()
	rec, ok := c.jobs[entry.JobID]
	if !ok {
		return JobState{JobID: entry.JobID, Topic: entry.Topic, Status: "not_found"}, false
	}
	if rec.cancel != nil {
		rec.cancel()
		rec.cancel = nil
	}
	rec.state.Status = "cancelled"
	rec.state.Stage = "cancelled"
	rec.state.Canary = ""
	rec.state.Summary = ""
	return rec.state, true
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

// ── 3. Bridging Typed Genkit Tools to livebridge.FuncRegistry (v0.16.0) ─────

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
		var res map[string]any
		if err := json.Unmarshal(runRes.Result, &res); err != nil {
			return nil, err
		}
		// Unwrap Genkit's RunJSONWithTelemetry {"output": ...} envelope.
		if inner, ok := res["output"].(map[string]any); ok {
			res = inner
		}
		if runRes.TraceId != "" {
			res["genkit_trace_id"] = runRes.TraceId
		}
		return json.Marshal(res)
	})
}

func buildStreamingRegistry(c *Coordinator) *livebridge.FuncRegistry {
	reg := livebridge.NewFuncRegistry()
	registerGenkitTool(reg, c.spawnTool)
	registerGenkitTool(reg, c.cancelTool)
	registerGenkitTool(reg, c.checkTool)
	return reg
}

func buildBlockingRegistry(c *Coordinator) *livebridge.FuncRegistry {
	reg := livebridge.NewFuncRegistry()
	registerGenkitTool(reg, c.blockingTool)
	registerGenkitTool(reg, c.cancelTool)
	registerGenkitTool(reg, c.checkTool)
	return reg
}

// ── 4. livebridge HTTP Server (WebRTC + WebSocket) ───────────────────────────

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
	intClient *interactions.Client,
	wsConnector livebridge.Connector,
	coord *Coordinator,
	guard *auth.ServerGuard,
) http.Handler {
	origins := livebridge.NewOriginPolicyFromEnv()
	if guard == nil {
		guard = auth.NewServerGuard(auth.ServerGuardConfig{
			MaxConcurrentSessions: defaultMaxSessions,
			EnableAuthConfig:      true,
		})
	}

	streamingReg := buildStreamingRegistry(coord)
	blockingReg := buildBlockingRegistry(coord)

	newWebRTC := func(label string, reg *livebridge.FuncRegistry) http.Handler {
		return interactions.NewWebRTCHandler(interactions.WebRTCHandlerConfig{
			Client:        intClient,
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
			},
			ClientDuplexPolicy: interactions.ClientDuplexPolicy{
				AllowBackchannel:  true,
				AllowInterruption: true,
				AllowGreetFirst:   true,
			},
			OnToolCall: func(ev interactions.ToolCallEvent) {
				slog.Info("webrtc tool call", "mode", label, "tool", ev.Tool, "execMs", ev.ExecMs, "isError", ev.IsError)
			},
		})
	}

	webrtcStreaming := guard.ProtectHTTP(newWebRTC("streaming", streamingReg))
	webrtcBlocking := guard.ProtectHTTP(newWebRTC("blocking", blockingReg))

	mux := http.NewServeMux()
	guard.MountAuthRoutes(mux)

	mux.Handle("GET /{$}", guard.ProtectHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})))
	mux.Handle("GET /livebridge.js", guard.ProtectHTTP(browser.Handler()))

	mux.Handle("/api/live/streaming", webrtcStreaming)
	mux.Handle("/api/live/streaming/", webrtcStreaming)
	mux.Handle("/api/live/blocking", webrtcBlocking)
	mux.Handle("/api/live/blocking/", webrtcBlocking)

	if wsConnector != nil {
		newWS := func(reg *livebridge.FuncRegistry) http.Handler {
			return livebridge.NewFixedHandler(livebridge.FixedHandlerConfig{
				Connector:    wsConnector,
				OriginPolicy: origins,
				Registry:     reg,
				Spec: livebridge.SessionSpec{
					Mode:              livebridge.ModeAudio,
					Model:             interactions.ModelLive,
					VoiceName:         "Puck",
					SystemInstruction: voicePersona,
				},
			})
		}
		mux.Handle("/ws/live/streaming", guard.ProtectWS(newWS(streamingReg)))
		mux.Handle("/ws/live/blocking", guard.ProtectWS(newWS(blockingReg)))
	}

	mux.Handle("GET /api/jobs", guard.ProtectHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jobs": coord.snapshot()})
	})))
	mux.Handle("POST /api/jobs/reset", guard.ProtectHTTP(guardSameOriginPost(origins, false, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		coord.reset()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))))

	return guard.GuardMux(mux)
}

func main() {
	port := flag.String("port", envOr("PORT", "8098"), "HTTP listen port")
	flag.Parse()

	apiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if apiKey == "" {
		apiKey = strings.TrimSpace(os.Getenv("GOOGLE_API_KEY"))
	}
	if apiKey == "" {
		log.Fatal("GEMINI_API_KEY (or GOOGLE_API_KEY) is required")
	}

	// Always wire signal.NotifyContext alongside genkit.Init so SIGTERM/SIGINT
	// drains and closes the HTTP server cleanly.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	coord := newCoordinator(ctx)
	defer coord.reset()

	intClient := &interactions.Client{APIKey: apiKey, Logger: slog.Default()}
	wsConnector := livebridge.NewGeminiAPIClientPool(apiKey, "")

	guard, err := auth.NewServerGuardFromEnv(auth.ServerGuardConfig{
		MaxConcurrentSessions: defaultMaxSessions,
		EnableAuthConfig:      true,
	})
	if err != nil {
		log.Fatal(err)
	}
	addr, err := guard.ResolveBindAddr(*port)
	if err != nil {
		log.Fatal(err)
	}
	guard.PrintStartupNotice(os.Stderr, "Genkit 01 — Tools & Streaming Flows", addr)

	slog.Info("Genkit 01 listening", "url", auth.LocalBaseURL(addr), "auth", guard.Mode())
	srv := livebridge.NewHTTPServer(addr, newAppHandler(intClient, wsConnector, coord, guard))
	srv.BaseContext = func(net.Listener) context.Context { return ctx }

	if err := livebridge.RunHTTPServer(ctx, srv); err != nil {
		log.Fatal(err)
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
