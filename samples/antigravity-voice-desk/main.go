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

// Command antigravity-voice-desk pairs a stateless Gemini Live voice/avatar
// edge with an isolated Gemini Managed Agents (Antigravity) Linux sandbox via
// github.com/ghchinoy/livebridge/managedagent (NON_BLOCKING tool delegation,
// same-turn multimodal FunctionResponse.Parts visual grounding, isolated
// per-session AlertBus notifications, and bounded HTTP ArtifactStore serving).
package main

import (
	"context"
	"encoding/json"
	"log"
	"log/slog"
	"net/http"
	"os"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
	"github.com/ghchinoy/livebridge/managedagent"
)

const (
	defaultMaxConcurrentSessions = 16

	deskPersona = `You are an Executive Voice & Avatar Copilot backed by an isolated Antigravity Managed Agent Linux sandbox.
- Answer quick conversational questions directly.
- Whenever the user asks to write or run code, analyze data, plot charts, inspect repositories, or create files, call delegate_sandbox_task (asking the task to save any visual chart as a PNG, e.g. 'workspace/chart.png'; any newly created PNG/JPEG in the sandbox is also auto-discovered).
- Because delegate_sandbox_task runs NON_BLOCKING, keep chatting naturally while the sandbox works; when the result and chart arrive, describe what the chart shows concisely.`
)

func main() {
	ctx := context.Background()
	liveClients, err := livebridge.NewClientPoolFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	sandboxRunner, err := managedagent.NewGenAIRunnerFromEnv(ctx)
	if err != nil {
		log.Fatal(err)
	}

	port := envOr("PORT", "8096")
	liveModel := livebridge.DefaultModelFromEnv()
	agentID := envOr("GEMINI_MANAGED_AGENT", managedagent.DefaultAgent)

	guard, err := auth.NewServerGuardFromEnv(auth.ServerGuardConfig{
		MaxConcurrentSessions: defaultMaxConcurrentSessions,
	})
	if err != nil {
		log.Fatal(err)
	}
	addr, err := guard.ResolveBindAddr(port)
	if err != nil {
		log.Fatal(err)
	}

	guard.PrintStartupNotice(os.Stderr, "Antigravity Voice Desk", addr)
	slog.Info("Antigravity Voice Desk listening",
		"url", auth.LocalBaseURL(addr),
		"addr", addr,
		"auth", guard.Mode(),
		"liveModel", liveModel,
		"managedAgent", agentID,
	)
	srv := livebridge.NewHTTPServer(addr, newVoiceDeskMux(liveClients, sandboxRunner, liveModel, agentID, guard))
	log.Fatal(srv.ListenAndServe())
}

func newVoiceDeskMux(
	connector livebridge.Connector,
	runner managedagent.Runner,
	defaultLiveModel, agentID string,
	guard *auth.ServerGuard,
) http.Handler {
	artifacts := managedagent.NewArtifactStore(managedagent.DefaultMaxArtifacts)
	if guard == nil {
		guard = auth.NewServerGuard(auth.ServerGuardConfig{
			MaxConcurrentSessions: defaultMaxConcurrentSessions,
		})
	}

	mux := http.NewServeMux()
	guard.MountAuthRoutes(mux)
	mux.HandleFunc("GET /api/auth-config", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"authMode":   guard.Mode(),
			"ticketAuth": guard.Tickets() != nil,
		})
	})
	mux.Handle("GET /api/artifacts/{id}", guard.ProtectHTTP(artifacts.Handler()))

	wsHandler := livebridge.NewDynamicHandler(livebridge.DynamicHandlerConfig{
		Connector:        connector,
		OriginPolicy:     livebridge.NewOriginPolicyFromEnv(),
		AllowedModels:    []string{defaultLiveModel, "gemini-3.5-flash-lite-live-preview"},
		AllowedLocations: []string{livebridge.DefaultLocation},
		ClientOverridePolicy: livebridge.ClientOverridePolicy{
			AllowMode:             true,
			AllowAvatar:           true,
			AllowVoiceAndLanguage: true,
		},
		Defaults: livebridge.SessionSpec{
			Mode:                     livebridge.ModeAudio,
			Model:                    defaultLiveModel,
			Location:                 livebridge.DefaultLocation,
			AvatarType:               "preset",
			AvatarData:               "Kira",
			VoiceName:                "Aoede",
			WelcomeMessage:           "Antigravity Voice Desk online. Ask me to run Python, analyze data, or plot a chart in the sandbox anytime.",
			SystemInstruction:        deskPersona,
			ProactiveAudio:           livebridge.Bool(true),
			ContextWindowCompression: livebridge.Bool(true),
		},
		SessionSetup: managedagent.NewSessionSetup(managedagent.CoordinatorConfig{
			Runner:        runner,
			Agent:         agentID,
			ArtifactStore: artifacts,
			NonBlocking:   true,
		}),
	})
	mux.Handle("GET /ws", guard.ProtectWS(wsHandler))

	staticHandler := http.NotFoundHandler()
	if _, err := os.Stat("frontend/dist"); err == nil {
		staticHandler = http.FileServer(http.Dir("frontend/dist"))
	}
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" && guard.Bootstrap() != nil && r.URL.Query().Has(auth.DefaultBootstrapQueryParam) {
			guard.Bootstrap().Middleware(staticHandler).ServeHTTP(w, r)
			return
		}
		staticHandler.ServeHTTP(w, r)
	}))

	return guard.GuardMux(mux)
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
