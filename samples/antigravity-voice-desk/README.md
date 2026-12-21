# Antigravity Voice Desk (Gemini 3.8 Live + Gemini Managed Agents Sandbox)

Pairs a **stateless `livebridge` voice/avatar edge (`gemini-3.8-live`)** with an isolated **[Gemini Managed Agents](https://aistudio.google.com/docs/managed-agents-quickstart) Linux sandbox (`antigravity-preview-09-2026`)** using **`github.com/ghchinoy/livebridge/managedagent`** (`NewSessionSetup`, `NewGenAIRunnerFromEnv`, `ArtifactStore`).

> **Architecture note:** `@ghchinoy/livebridge` + `@ghchinoy/livebridge/lit` (`LiveSessionController`) drive all voice/avatar, `AlertBus` chime, and sandbox SSE wiring at the top of `frontend/src/app.ts`; [`@ghchinoy/lustrous-lit`](https://github.com/ghchinoy/lustrous-lit) provides the accessible Lit 3 UI primitives (`<lustrous-timeline>`, `<lustrous-code-block>`, `<lustrous-photo-lightbox>`, and light/dark/system theming).

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../docs/assets/managed-agents-split-dark.webp">
  <img alt="Fast voice edge paired with Gemini Managed Agents sandbox" src="../../docs/assets/managed-agents-split-light.webp">
</picture>

## What It Proves

- **Zero-Trust Split:** The `livebridge` server runs zero shell commands and holds zero third-party secrets—all code execution, file generation, and external API calls happen inside Google's isolated Linux VM (`v1beta/interactions` + write-only `v1beta/credentials` egress proxy).
- **Non-Blocking SSE + Per-Session `AlertBus`:** `managedagent.NewSessionSetup` wires a per-session `Coordinator` into `livebridge.NewDynamicHandler` with `NonBlocking: true` so your voice/avatar conversation stays responsive while SSE steps (`code_execution`, `google_search`, `completed`) stream into the UI and trigger `ChimeSynth` + spoken briefings on completion.
- **Stateful Sandbox Continuity & Cancellation:** Preserves `(environment_id, previous_interaction_id)` across voice turns and wires `cancel_sandbox_task` + guaranteed deferred `Coordinator.Close()` teardown to `Interactions.Cancel`.
- **Visual Artifact Inspection & Bounded HTTP Serving:** Auto-discovers newly generated PNG/JPEG charts, serves them over `GET /api/artifacts/{id}` (`ArtifactStore.Handler()` with `nosniff` + strict CSP), and attaches inline `FunctionResponse.Parts` so the voice/avatar model inspects the chart in the same turn.

## Run

```bash
export GEMINI_API_KEY="your-api-key"          # Managed Agents v1beta + environment file download
export GOOGLE_CLOUD_PROJECT="your-project-id" # Optional: enables talking video avatars on Vertex AI
../../run.sh antigravity-voice-desk
# Opens Vite on http://localhost:5185 (proxying /ws and /api to Go 127.0.0.1:8096)
```

By default, the Go backend binds only to loopback (`127.0.0.1:8096`, overridable via `PORT`) and prints a single-use startup bootstrap URL to stderr:

```text
Open local UI (one-time bootstrap URL): http://127.0.0.1:8096/?bootstrap=<one-time-hex-token>
```

Open that URL (or `http://localhost:5185/api/bootstrap?bootstrap=<one-time-hex-token>` when using the Vite dev server) to redeem the one-time token into an `HttpOnly; SameSite=Strict` session cookie (`livebridge_session`) required by `GET /ws` and `GET /api/artifacts/{id}`.

## Security & Configuration

- **Loopback default:** Uses `auth.LoopbackAddr(port)` (`127.0.0.1:<PORT>`) by default. Non-loopback `BIND_ADDR` values (such as `BIND_ADDR=:8096`) are rejected unless a production authenticator (`IAP_AUDIENCE` or `TICKET_HMAC_SECRET`) is configured.
- **DNS-rebinding defense:** Wrapped with `auth.NewHostGuardFromEnv()`, rejecting disallowed `Host` headers with HTTP `421 Misdirected Request`. Set `ALLOWED_HOSTS` (comma-separated) for custom deployment hostnames.
- **Authenticated routes & quota limits:** `GET /ws` and `GET /api/artifacts/{id}` require authentication via `github.com/ghchinoy/livebridge/auth`, and `GET /ws` is additionally guarded by `auth.IPRateLimiter` and `auth.SessionCap`.
- **Cloud Run / IAP mode:** Set `IAP_AUDIENCE` (and optionally `TICKET_HMAC_SECRET` to enable single-use `POST /api/ticket` WebSocket tickets) to switch from `auth.LoopbackBootstrap` to `auth.IAPAuthenticator` + `auth.TicketStore`.

## Verify

```bash
go test -race -v .
cd frontend && npm run build
```
