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
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"strings"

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

type voiceDeskAuthConfig struct {
	Authenticator   auth.Authenticator
	WSAuthenticator auth.Authenticator
	Bootstrap       *auth.LoopbackBootstrap
	Tickets         *auth.TicketStore
	HostGuard       *auth.HostGuard
	RateLimiter     *auth.IPRateLimiter
	SessionCap      *auth.SessionCap
	Mode            string
}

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
	liveModel := envOr("GEMINI_LIVE_MODEL", livebridge.DefaultModel)
	agentID := envOr("GEMINI_MANAGED_AGENT", managedagent.DefaultAgent)

	authCfg, err := newVoiceDeskAuthConfigFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	addr, err := resolveBindAddr(port, authCfg.Bootstrap == nil)
	if err != nil {
		log.Fatal(err)
	}

	slog.Info("Antigravity Voice Desk listening",
		"url", localBaseURL(addr),
		"addr", addr,
		"auth", authCfg.Mode,
		"liveModel", liveModel,
		"managedAgent", agentID,
	)
	if authCfg.Bootstrap != nil {
		// Print the single-use startup URL directly to stderr for the local
		// operator; never emit bootstrap tokens to shared structured logs.
		_, _ = fmt.Fprintf(os.Stderr, "Open local UI (one-time bootstrap URL): %s\n", authCfg.Bootstrap.BootstrapURL(localBaseURL(addr)))
	}
	srv := livebridge.NewHTTPServer(addr, newVoiceDeskMux(liveClients, sandboxRunner, liveModel, agentID, authCfg))
	log.Fatal(srv.ListenAndServe())
}

func resolveBindAddr(port string, hasProdAuth bool) (string, error) {
	bindAddr := strings.TrimSpace(os.Getenv("BIND_ADDR"))
	if bindAddr == "" {
		return auth.LoopbackAddr(port), nil
	}
	if !livebridge.IsLoopbackHost(livebridge.HostOnly(bindAddr)) && !hasProdAuth {
		return "", fmt.Errorf("non-loopback BIND_ADDR %q requires %s or %s to be configured",
			bindAddr, auth.EnvIAPAudience, auth.EnvTicketHMACSecret)
	}
	return bindAddr, nil
}

func localBaseURL(addr string) string {
	if strings.HasPrefix(addr, ":") {
		return "http://127.0.0.1" + addr
	}
	return "http://" + addr
}

func newVoiceDeskAuthConfigFromEnv() (voiceDeskAuthConfig, error) {
	hostGuard := auth.NewHostGuardFromEnv()
	sessionCap := auth.NewSessionCap(defaultMaxConcurrentSessions)

	hasIAP := strings.TrimSpace(os.Getenv(auth.EnvIAPAudience)) != ""
	hasTicketSecret := strings.TrimSpace(os.Getenv(auth.EnvTicketHMACSecret)) != ""

	if hasIAP {
		iapAuth, err := auth.NewIAPAuthenticatorFromEnv()
		if err != nil {
			return voiceDeskAuthConfig{}, err
		}
		rateLimiter := auth.NewIPRateLimiter(auth.RateLimitConfig{
			TrustProxyHeaders: true,
			TrustedProxyHops:  1,
		})
		if hasTicketSecret {
			tickets, err := auth.NewTicketStoreFromEnv()
			if err != nil {
				return voiceDeskAuthConfig{}, err
			}
			return voiceDeskAuthConfig{
				Authenticator:   iapAuth,
				WSAuthenticator: auth.AnyAuthenticator(iapAuth, tickets),
				Tickets:         tickets,
				HostGuard:       hostGuard,
				RateLimiter:     rateLimiter,
				SessionCap:      sessionCap,
				Mode:            "iap+ticket",
			}, nil
		}
		return voiceDeskAuthConfig{
			Authenticator:   iapAuth,
			WSAuthenticator: iapAuth,
			HostGuard:       hostGuard,
			RateLimiter:     rateLimiter,
			SessionCap:      sessionCap,
			Mode:            "iap",
		}, nil
	}

	if hasTicketSecret {
		tickets, err := auth.NewTicketStoreFromEnv()
		if err != nil {
			return voiceDeskAuthConfig{}, err
		}
		rateLimiter := auth.NewIPRateLimiter(auth.RateLimitConfig{
			TrustProxyHeaders: true,
			TrustedProxyHops:  1,
		})
		return voiceDeskAuthConfig{
			Authenticator:   tickets,
			WSAuthenticator: tickets,
			Tickets:         tickets,
			HostGuard:       hostGuard,
			RateLimiter:     rateLimiter,
			SessionCap:      sessionCap,
			Mode:            "ticket",
		}, nil
	}

	bootstrap := auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})
	rateLimiter := auth.NewIPRateLimiter(auth.RateLimitConfig{})
	return voiceDeskAuthConfig{
		Authenticator:   bootstrap,
		WSAuthenticator: bootstrap,
		Bootstrap:       bootstrap,
		HostGuard:       hostGuard,
		RateLimiter:     rateLimiter,
		SessionCap:      sessionCap,
		Mode:            "loopback-bootstrap",
	}, nil
}

func newVoiceDeskMux(
	connector livebridge.Connector,
	runner managedagent.Runner,
	defaultLiveModel, agentID string,
	cfg voiceDeskAuthConfig,
) http.Handler {
	artifacts := managedagent.NewArtifactStore(managedagent.DefaultMaxArtifacts)

	hostGuard := cfg.HostGuard
	if hostGuard == nil {
		hostGuard = auth.NewHostGuardFromEnv()
	}
	rateLimiter := cfg.RateLimiter
	if rateLimiter == nil {
		rateLimiter = auth.NewIPRateLimiter(auth.RateLimitConfig{})
	}
	sessionCap := cfg.SessionCap
	if sessionCap == nil {
		sessionCap = auth.NewSessionCap(defaultMaxConcurrentSessions)
	}
	authenticator := cfg.Authenticator
	if authenticator == nil && cfg.Bootstrap != nil {
		authenticator = cfg.Bootstrap
	}
	wsAuthenticator := cfg.WSAuthenticator
	if wsAuthenticator == nil {
		wsAuthenticator = authenticator
	}

	mux := http.NewServeMux()

	if cfg.Tickets != nil && authenticator != nil && authenticator != cfg.Tickets {
		mux.Handle("POST /api/ticket",
			rateLimiter.Middleware(auth.Middleware(authenticator, cfg.Tickets.IssueHandler(nil))),
		)
	}
	if cfg.Bootstrap != nil {
		mux.Handle("GET /api/bootstrap", cfg.Bootstrap.Middleware(http.NotFoundHandler()))
	}
	mux.Handle("GET /api/artifacts/{id}", auth.Middleware(authenticator, artifacts.Handler()))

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
	mux.Handle("GET /ws",
		rateLimiter.Middleware(
			auth.Middleware(wsAuthenticator, sessionCap.Middleware(wsHandler)),
		),
	)

	var staticHandler http.Handler = http.NotFoundHandler()
	if _, err := os.Stat("frontend/dist"); err == nil {
		staticHandler = http.FileServer(http.Dir("frontend/dist"))
	}
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" && cfg.Bootstrap != nil && r.URL.Query().Has(auth.DefaultBootstrapQueryParam) {
			cfg.Bootstrap.Middleware(staticHandler).ServeHTTP(w, r)
			return
		}
		staticHandler.ServeHTTP(w, r)
	}))

	return hostGuard.Middleware(mux)
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
