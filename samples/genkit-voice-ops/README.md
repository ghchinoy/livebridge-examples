# `genkit-voice-ops` — Hardened Flagship LiveBridge + Genkit Go Reference App

Single-binary Zero-Node Go reference application combining all four parts of the **Gemini Live + Genkit Go** best-practices series on **`livebridge v0.17.0`**, **`genkit/go v1.15.0`**, and **`googleai/gemini-helium`**.

## Architecture

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../docs/assets/genkit-voice-architecture-dark.webp">
  <img alt="Two-layer Gemini Live and Genkit Go ownership split and multimodal UI sidechannels" src="../../docs/assets/genkit-voice-architecture-light.webp">
</picture>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../docs/assets/genkit-cancellation-lifecycle-dark.webp">
  <img alt="Multi-tool tracking and cancellation comparing wire RPC cancellation with semantic Genkit streaming flow aborts" src="../../docs/assets/genkit-cancellation-lifecycle-light.webp">
</picture>

```text
Browser (index.html + /app.js + /livebridge.js + /pcm-processor.js under script-src 'self')
  ├── WebRTC  (/api/live/webrtc -> gemini-live-duplex-1, VisualHudChannel + SilentSeedInput)
  └── WebSocket (/ws/live       -> gemini-live-1, per-tenant AlertBus backlog + GroundingContext)
        │
        ▼  FuncRegistry.Use (OpenTelemetry parent span: livebridge.tool.<name>)
  OpsCoordinator (per-tenant state isolated by auth.OwnerKey(ctx))
        ├── Part 1: researchSubtaskFlow (genkit.DefineStreamingFlow, <5 ms async dispatch + cancel)
        ├── Part 2: evaluateIncidentPolicyFlow (//go:embed prompts/incident_policy.prompt -> googleai/gemini-helium)
        └── Part 4: fetchVendorTicketFlow (livebridge.FormatUntrustedAlert injection defense)
```

## Quickstart

```bash
export GEMINI_API_KEY="your-gemini-api-key"
go run .
# Open the one-time loopback bootstrap URL printed to stderr (http://127.0.0.1:8101/?bootstrap=<token>)
```

Or launch alongside the Genkit Developer UI (`http://localhost:4000`) to inspect OpenTelemetry span trees live:

```bash
genkit start -- go run .
```

## Production Hardening Checklist

- **OpenTelemetry Trace Correlation:** `FuncRegistry.Use` + `livebridge.ToolCallContextFrom(ctx)` opens a `livebridge.tool.<name>` parent span so `tool.RunJSONWithTelemetry`, `flow.Run`, and `genkit.RunWithContext` share one 128-bit `TraceID`.
- **Multi-Tenant Isolation:** Background Genkit jobs, policy decisions, traces, and WebSocket `AlertBus` queues are keyed by `auth.OwnerKey(ctx)` (`<provider>:<subject>`), preventing cross-tenant access and cross-provider subject collisions.
- **Prompt Injection Defense:** `fetchVendorTicketFlow` wraps external customer notes with `livebridge.FormatUntrustedAlert`, neutralizing delimiter breakouts (`[REDACTED DELIMITER]`) with per-call random nonces.
- **Strict CSP AudioWorklet:** `browser.WorkletHandler()` serves `/pcm-processor.js` from the same origin alongside `/app.js`, enabling `script-src 'self'; worker-src 'self'` with zero `blob:` or `'unsafe-inline'` script allowances.
- **Graceful `SIGTERM` Drain & Probes:** `signal.NotifyContext` is shared between `genkit.Init(ctx)` and `livebridge.RunHTTPServer(ctx, srv)`, draining in-flight flows cleanly while exposing unauthenticated `GET /healthz` for Cloud Run / Kubernetes.
