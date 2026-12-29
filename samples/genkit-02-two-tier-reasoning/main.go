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

// Command genkit-02-two-tier-reasoning is the Part 2 didactic companion sample
// demonstrating Two-Tier Intelligence:
//   - Tier 1 (Voice Edge): Gemini Live 1 or Gemini Live Duplex 1 over livebridge v0.16.0
//   - Tier 2 (Cognitive Tier): Genkit Go streaming flow executing an embedded
//     Dotprompt file (prompts/incident_policy.prompt) against googleai/gemini-helium
//     to return schema-validated PolicyDecision JSON with live trace correlation.
//
// Run directly:
//
//	export GEMINI_API_KEY="your-key"
//	go run .
//
// Or inspect every voice tool call and Dotprompt span in Genkit Developer UI:
//
//	genkit start -- go run .
package main

import (
	"context"
	"embed"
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
	"github.com/firebase/genkit/go/plugins/googlegenai"
	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
	"github.com/ghchinoy/livebridge/browser"
	"github.com/ghchinoy/livebridge/interactions"
)

//go:embed index.html
var indexHTML []byte

//go:embed prompts/*
var promptsFS embed.FS

const (
	defaultMaxSessions       = 16
	maxConcurrentPolicyEvals = 4
	maxRetainedDecisions     = 32
	twoTierPersona           = `You are a concise release policy voice coordinator backed by a Genkit Go Tier-2 policy engine (evaluate_incident_policy, get_policy_decision).
When the caller reports an incident, immediately call evaluate_incident_policy with the extracted parameters and briefly confirm you are checking the policy.
Never guess policy codes yourself. When asked for the final decision, call get_policy_decision and concisely read the exact decision_code, rollback_authority, incident_commander, and escalation_sla_minutes.`

	soloBaselinePersona = `You are a release policy voice advisor. Evaluate incidents using ONLY these 4 rules in order R1->R2->R3->R4:
R1: If P1 and error rate >= 3.0%, start with numeric_code=101, sla=30 min, authority=ENG-LEAD, action=MANUAL_ROLLBACK_REVIEW (else 100, 60 min, TEAM-ONCALL, MONITOR).
R2: If deploy age <= 30 min, set action=IMMEDIATE_AUTO_ROLLBACK, divide sla by 2, and add 100 to numeric_code.
R3: If Friday or Holiday freeze window, escalate authority to VP-ONCALL, subtract 3 from sla, and add 208 to numeric_code.
R4: us-east-1 -> prefix RB-US, commander MARCUS-SRE; eu-west-1 -> prefix RB-EU, commander PRIYA-SRE; ap-south-1 -> prefix RB-AP, commander KENJI-SRE; format decision code as <prefix>-<numeric_code>.
Answer concisely with the exact decision code, rollback authority, incident commander, and escalation window in minutes.`
)

// ── 1. Typed Dotprompt & Tool Contracts ──────────────────────────────────────

type PolicyQuery struct {
	Severity         string  `json:"severity"`
	Region           string  `json:"region"`
	ErrorRatePct     float64 `json:"errorRatePct"`
	DeployAgeMinutes int     `json:"deployAgeMinutes"`
	FreezeWindow     bool    `json:"freezeWindow"`
}

type PolicyDecision struct {
	DecisionCode         string   `json:"decision_code"`
	Action               string   `json:"action"`
	RollbackAuthority    string   `json:"rollback_authority"`
	IncidentCommander    string   `json:"incident_commander"`
	EscalationSLAMinutes int      `json:"escalation_sla_minutes"`
	PolicyCitations      []string `json:"policy_citations"`
	SpokenSummary        string   `json:"spoken_summary"`
}

type PolicyProgress struct {
	Stage       string `json:"stage"`
	ProgressPct int    `json:"progressPct"`
}

type EvaluatePolicyInput struct {
	Severity         string  `json:"severity" jsonschema_description:"Incident severity level such as P1 or P2."`
	Region           string  `json:"region" jsonschema_description:"Cloud region: us-east-1, eu-west-1, or ap-south-1."`
	ErrorRatePct     float64 `json:"error_rate_pct" jsonschema_description:"Observed error rate percentage (e.g. 4.2)."`
	DeployAgeMinutes int     `json:"deploy_age_minutes" jsonschema_description:"Minutes elapsed since the last deployment (e.g. 18)."`
	FreezeWindow     bool    `json:"freeze_window" jsonschema_description:"True if during a Friday or Holiday release freeze window."`
}

type EvaluatePolicyAck struct {
	JobID    string `json:"job_id"`
	Status   string `json:"status"`
	FlowName string `json:"flow_name"`
	Model    string `json:"reasoning_model"`
	Message  string `json:"message"`
}

type GetDecisionInput struct{}

type GetDecisionOutput struct {
	Count     int              `json:"count"`
	Decisions []map[string]any `json:"decisions"`
}

// ── 2. Tier-2 Genkit Dotprompt Engine ────────────────────────────────────────

type DecisionRecord struct {
	JobID              string          `json:"jobId"`
	Status             string          `json:"status"`
	Stage              string          `json:"stage"`
	ProgressPct        int             `json:"progressPct"`
	ReasoningLatencyMs int64           `json:"reasoningLatencyMs"`
	SchemaValid        bool            `json:"schemaValid"`
	InteractionID      string          `json:"interactionId,omitempty"`
	CallID             string          `json:"callId,omitempty"`
	GenkitTraceID      string          `json:"genkitTraceId,omitempty"`
	Query              PolicyQuery     `json:"query"`
	Decision           *PolicyDecision `json:"decision,omitempty"`
	Error              string          `json:"error,omitempty"`
}

type PolicyAdvisor struct {
	g         *genkit.Genkit
	prompt    *ai.DataPrompt[PolicyQuery, PolicyDecision]
	flow      *core.Flow[PolicyQuery, PolicyDecision, PolicyProgress]
	evalTool  *ai.ToolAction[EvaluatePolicyInput, EvaluatePolicyAck]
	getTool   *ai.ToolAction[GetDecisionInput, GetDecisionOutput]
	policySem chan struct{}

	mu      sync.Mutex
	seq     int
	order   []string
	records map[string]*DecisionRecord
	cancels map[string]context.CancelFunc
}

func newPolicyAdvisor(ctx context.Context, apiKey string) *PolicyAdvisor {
	if strings.TrimSpace(apiKey) == "" {
		apiKey = "test-placeholder"
	}
	g := genkit.Init(
		ctx,
		genkit.WithPlugins(&googlegenai.GoogleAI{APIKey: apiKey}),
		genkit.WithPromptFS(promptsFS),
		genkit.WithPromptDir("prompts"),
	)
	dp := genkit.LookupDataPrompt[PolicyQuery, PolicyDecision](g, "incident_policy")

	a := &PolicyAdvisor{
		g:         g,
		prompt:    dp,
		policySem: make(chan struct{}, maxConcurrentPolicyEvals),
		records:   make(map[string]*DecisionRecord),
		cancels:   make(map[string]context.CancelFunc),
	}

	a.flow = genkit.DefineStreamingFlow(
		g,
		"evaluateIncidentPolicyFlow",
		func(flowCtx context.Context, in PolicyQuery, stream core.StreamCallback[PolicyProgress]) (PolicyDecision, error) {
			if stream != nil {
				_ = stream(flowCtx, PolicyProgress{Stage: "loading-dotprompt", ProgressPct: 25})
			}
			if a.prompt == nil {
				return PolicyDecision{}, fmt.Errorf("dotprompt incident_policy not loaded")
			}
			decision, err := genkit.RunWithContext(flowCtx, "evaluate-dotprompt", func(stepCtx context.Context) (PolicyDecision, error) {
				out, _, execErr := a.prompt.Execute(stepCtx, in)
				if execErr != nil {
					return PolicyDecision{}, execErr
				}
				return out, nil
			})
			if err != nil {
				return PolicyDecision{}, err
			}
			if stream != nil {
				_ = stream(flowCtx, PolicyProgress{Stage: "validating-schema", ProgressPct: 80})
			}
			if !validateDecision(decision) {
				return decision, fmt.Errorf("invalid PolicyDecision: %+v", decision)
			}
			if stream != nil {
				_ = stream(flowCtx, PolicyProgress{Stage: "done", ProgressPct: 100})
			}
			return decision, nil
		},
	)

	a.evalTool = genkit.DefineTool(
		g,
		"evaluate_incident_policy",
		"Dispatches incident parameters to the embedded Genkit Dotprompt (googleai/gemini-helium) for exact rule evaluation and structured PolicyDecision JSON output, returning a job handle in <5 ms.",
		func(toolCtx *ai.ToolContext, in EvaluatePolicyInput) (EvaluatePolicyAck, error) {
			var meta livebridge.ToolCallContext
			if toolCtx != nil && toolCtx.Context != nil {
				meta, _ = livebridge.ToolCallContextFrom(toolCtx.Context)
			}
			rec, err := a.spawn(PolicyQuery(in), meta)
			if err != nil {
				return EvaluatePolicyAck{}, err
			}
			return EvaluatePolicyAck{
				JobID:    rec.JobID,
				Status:   rec.Status,
				FlowName: "evaluateIncidentPolicyFlow",
				Model:    "googleai/gemini-helium",
				Message:  "Policy check started on Tier-2 Genkit Dotprompt engine. Acknowledge briefly and call get_policy_decision for the final structured answer.",
			}, nil
		},
	)

	a.getTool = genkit.DefineTool(
		g,
		"get_policy_decision",
		"Returns completed structured PolicyDecision JSON results (decision_code, action, rollback_authority, incident_commander, escalation_sla_minutes, policy_citations).",
		func(_ *ai.ToolContext, _ GetDecisionInput) (GetDecisionOutput, error) {
			snap := a.snapshot()
			rows := make([]map[string]any, 0, len(snap))
			for _, r := range snap {
				row := map[string]any{
					"job_id":               r.JobID,
					"status":               r.Status,
					"reasoning_latency_ms": r.ReasoningLatencyMs,
					"schema_valid":         r.SchemaValid,
				}
				if r.Decision != nil {
					row["decision_code"] = r.Decision.DecisionCode
					row["action"] = r.Decision.Action
					row["rollback_authority"] = r.Decision.RollbackAuthority
					row["incident_commander"] = r.Decision.IncidentCommander
					row["escalation_sla_minutes"] = r.Decision.EscalationSLAMinutes
					row["policy_citations"] = r.Decision.PolicyCitations
					row["spoken_summary"] = r.Decision.SpokenSummary
				}
				if r.Error != "" {
					row["error"] = r.Error
				}
				rows = append(rows, row)
			}
			return GetDecisionOutput{Count: len(rows), Decisions: rows}, nil
		},
	)

	return a
}

func validateDecision(d PolicyDecision) bool {
	return strings.TrimSpace(d.DecisionCode) != "" &&
		strings.TrimSpace(d.Action) != "" &&
		strings.TrimSpace(d.RollbackAuthority) != "" &&
		strings.TrimSpace(d.IncidentCommander) != "" &&
		d.EscalationSLAMinutes > 0
}

func (a *PolicyAdvisor) evictOldestLocked() {
	for len(a.records) > maxRetainedDecisions && len(a.order) > 0 {
		oldest := a.order[0]
		a.order = a.order[1:]
		if rec, ok := a.records[oldest]; ok && rec.Status != "running" {
			delete(a.records, oldest)
			delete(a.cancels, oldest)
		}
	}
}

func (a *PolicyAdvisor) spawn(q PolicyQuery, meta livebridge.ToolCallContext) (DecisionRecord, error) {
	select {
	case a.policySem <- struct{}{}:
	default:
		return DecisionRecord{}, fmt.Errorf("too many concurrent policy evaluations (max %d); retry shortly", maxConcurrentPolicyEvals)
	}
	flowCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)

	a.mu.Lock()
	a.seq++
	jobID := fmt.Sprintf("POL-%02d", a.seq)
	rec := &DecisionRecord{
		JobID:         jobID,
		Status:        "running",
		Stage:         "queued",
		ProgressPct:   0,
		InteractionID: meta.InteractionID,
		CallID:        meta.CallID,
		Query:         q,
	}
	a.records[jobID] = rec
	a.cancels[jobID] = cancel
	a.order = append(a.order, jobID)
	a.evictOldestLocked()
	cp := *rec
	a.mu.Unlock()

	started := time.Now()
	go func() {
		defer func() {
			cancel()
			<-a.policySem
			a.mu.Lock()
			delete(a.cancels, jobID)
			a.evictOldestLocked()
			a.mu.Unlock()
		}()
		for chunk, err := range a.flow.Stream(flowCtx, q) {
			a.mu.Lock()
			cur, ok := a.records[jobID]
			if !ok {
				a.mu.Unlock()
				return
			}
			if err != nil {
				cur.Status = "failed"
				cur.Stage = "error"
				cur.Error = err.Error()
				cur.ReasoningLatencyMs = time.Since(started).Milliseconds()
				a.mu.Unlock()
				return
			}
			if chunk.Done {
				dec := chunk.Output
				cur.Status = "completed"
				cur.Stage = "done"
				cur.ProgressPct = 100
				cur.ReasoningLatencyMs = time.Since(started).Milliseconds()
				cur.SchemaValid = validateDecision(dec)
				cur.Decision = &dec
			} else {
				cur.Stage = chunk.Stream.Stage
				cur.ProgressPct = chunk.Stream.ProgressPct
			}
			a.mu.Unlock()
		}
	}()

	return cp, nil
}

func (a *PolicyAdvisor) attachTrace(jobID, traceID string) {
	if jobID == "" || traceID == "" {
		return
	}
	a.mu.Lock()
	if rec, ok := a.records[jobID]; ok {
		rec.GenkitTraceID = traceID
	}
	a.mu.Unlock()
}

func (a *PolicyAdvisor) reset() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, cancel := range a.cancels {
		cancel()
	}
	a.records = make(map[string]*DecisionRecord)
	a.cancels = make(map[string]context.CancelFunc)
	a.order = nil
	a.seq = 0
}

func (a *PolicyAdvisor) snapshot() []DecisionRecord {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]DecisionRecord, 0, len(a.records))
	for _, r := range a.records {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].JobID < out[j].JobID })
	return out
}

// ── 3. Bridging Genkit Tools to livebridge v0.16.0 FuncRegistry ──────────────

func registerGenkitTool[In, Out any](
	reg *livebridge.FuncRegistry,
	tool *ai.ToolAction[In, Out],
	onTrace func(jobID, traceID string),
) {
	def := tool.Definition()
	reg.RegisterJSON(livebridge.JSONToolSpec{
		Name:        def.Name,
		Description: def.Description,
		InputSchema: def.InputSchema,
	}, func(ctx context.Context, input json.RawMessage) (json.RawMessage, error) {
		if len(input) == 0 {
			input = json.RawMessage(`{}`)
		}
		meta, _ := livebridge.ToolCallContextFrom(ctx)
		runRes, err := tool.RunJSONWithTelemetry(ctx, input, nil)
		if err != nil {
			return nil, err
		}
		var res map[string]any
		if err := json.Unmarshal(runRes.Result, &res); err != nil {
			return nil, err
		}
		if inner, ok := res["output"].(map[string]any); ok {
			res = inner
		}
		if runRes.TraceId != "" {
			res["genkit_trace_id"] = runRes.TraceId
			if jid, ok := res["job_id"].(string); ok && onTrace != nil {
				onTrace(jid, runRes.TraceId)
			}
		}
		if meta.CallID != "" {
			res["livebridge_call_id"] = meta.CallID
		}
		if meta.InteractionID != "" {
			res["livebridge_interaction_id"] = meta.InteractionID
		}
		return json.Marshal(res)
	})
}

func buildTwoTierRegistry(a *PolicyAdvisor) *livebridge.FuncRegistry {
	reg := livebridge.NewFuncRegistry()
	registerGenkitTool(reg, a.evalTool, a.attachTrace)
	registerGenkitTool(reg, a.getTool, nil)
	return reg
}

// ── 4. livebridge HTTP Server (Two-Tier vs. Solo Baseline) ───────────────────

func guardSameOriginPost(origins *livebridge.OriginPolicy, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origins != nil && !origins.Allows(r) {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func newAppHandler(
	intClient *interactions.Client,
	advisor *PolicyAdvisor,
	guard *auth.ServerGuard,
) http.Handler {
	origins := livebridge.NewOriginPolicyFromEnv()
	if guard == nil {
		guard = auth.NewServerGuard(auth.ServerGuardConfig{
			MaxConcurrentSessions: defaultMaxSessions,
			EnableAuthConfig:      true,
		})
	}

	twoTierHandler := guard.ProtectHTTP(interactions.NewWebRTCHandler(interactions.WebRTCHandlerConfig{
		Client:        intClient,
		OriginPolicy:  origins,
		AllowedModels: interactions.DefaultAllowedModels(),
		Registry:      buildTwoTierRegistry(advisor),
		Defaults: livebridge.SessionSpec{
			Mode:              livebridge.ModeAudio,
			Model:             interactions.ModelDuplex,
			VoiceName:         "Puck",
			SystemInstruction: twoTierPersona,
		},
		ClientOverridePolicy: livebridge.ClientOverridePolicy{AllowVoiceAndLanguage: true},
		ClientDuplexPolicy: interactions.ClientDuplexPolicy{
			AllowBackchannel:  true,
			AllowInterruption: true,
			AllowVisualHUD:    true,
			AllowGreetFirst:   true,
		},
		OnToolCall: func(ev interactions.ToolCallEvent) {
			slog.Info("two-tier tool call", "tool", ev.Tool, "execMs", ev.ExecMs, "isError", ev.IsError)
		},
	}))

	soloHandler := guard.ProtectHTTP(interactions.NewWebRTCHandler(interactions.WebRTCHandlerConfig{
		Client:        intClient,
		OriginPolicy:  origins,
		AllowedModels: interactions.DefaultAllowedModels(),
		Defaults: livebridge.SessionSpec{
			Mode:              livebridge.ModeAudio,
			Model:             interactions.ModelDuplex,
			VoiceName:         "Puck",
			SystemInstruction: soloBaselinePersona,
		},
		ClientOverridePolicy: livebridge.ClientOverridePolicy{
			AllowVoiceAndLanguage: true,
			AllowThinking:         true,
		},
		ClientDuplexPolicy: interactions.ClientDuplexPolicy{
			AllowBackchannel:  true,
			AllowInterruption: true,
			AllowGreetFirst:   true,
		},
	}))

	mux := http.NewServeMux()
	guard.MountAuthRoutes(mux)

	mux.Handle("GET /{$}", guard.ProtectHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})))
	mux.Handle("GET /livebridge.js", guard.ProtectHTTP(browser.Handler()))

	mux.Handle("/api/live/twotier", twoTierHandler)
	mux.Handle("/api/live/twotier/", twoTierHandler)
	mux.Handle("/api/live/solo", soloHandler)
	mux.Handle("/api/live/solo/", soloHandler)

	mux.Handle("GET /api/decisions", guard.ProtectHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"decisions": advisor.snapshot()})
	})))
	mux.Handle("POST /api/decisions/reset", guard.ProtectHTTP(guardSameOriginPost(origins, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		advisor.reset()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))))

	return guard.GuardMux(mux)
}

func main() {
	port := flag.String("port", envOr("PORT", "8099"), "HTTP listen port")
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

	advisor := newPolicyAdvisor(ctx, apiKey)
	defer advisor.reset()

	intClient := &interactions.Client{APIKey: apiKey, Logger: slog.Default()}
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
	guard.PrintStartupNotice(os.Stderr, "Genkit 02 — Two-Tier Intelligence (Dotprompt + Structured Output)", addr)

	slog.Info("Genkit 02 listening", "url", auth.LocalBaseURL(addr), "auth", guard.Mode())
	srv := livebridge.NewHTTPServer(addr, newAppHandler(intClient, advisor, guard))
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
