# Genkit 03: Visual HUD, AlertBus & Mid-Flow Reconnect

Part 3 didactic companion sample for the **Gemini Live + Genkit Go Best Practices** series.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../docs/assets/genkit-voice-architecture-dark.webp">
  <img alt="Two-layer Gemini Live and Genkit Go ownership split and multimodal UI sidechannels" src="../../docs/assets/genkit-voice-architecture-light.webp">
</picture>

## What This Sample Demonstrates

1. **Two-Layer Session State** — `Coordinator` owns the in-process `genkit.Genkit` runtime and `researchSubtaskFlow` (`genkit.DefineStreamingFlow`) goroutines detached from ephemeral HTTP/WebRTC/WebSocket request contexts.
2. **Three Async Progress Channels** — toggle live in the browser UI between:
   - **Visual HUD (`VisualHudChannel`)** on `gemini-live-duplex-1` WebRTC (`stream_id="hud"`, 2-frame JPEG burst gated on local mic RMS so cue cards do not collide with active user speech).
   - **Pull-Only Control** on `gemini-live-duplex-1` or `gemini-live-1` WebRTC (`check_all_tasks` + `SilentSeedInput`).
   - **Proactive `AlertBus` + `FormatUntrustedAlert`** on `gemini-live-1` WebSocket (`Bridge`), buffering completions during outages in `AlertBus.backlog`, flushing them on reconnect, and wrapping external flow text inside per-call 128-bit nonce delimiters.
3. **One-Click Mid-Flow Reconnect** — click **Simulate 2.6s Reconnect** while billing (3.8 s) and inventory (2.2 s) flows are running to watch Layer-2 Genkit flows complete during the transport drop and rejoin seamlessly with `SilentSeedInput` (WebRTC) or `GroundingContext` + `AlertBus` backlog flush (WebSocket).

## Run Locally

```bash
export GEMINI_API_KEY="your-key"
go run .
```

Or from the repository root:

```bash
./run.sh genkit-03-hud-and-reconnect
```

Open the one-time loopback bootstrap URL printed to stderr (for example `http://127.0.0.1:8100/?bootstrap=<token>`). To inspect live OpenTelemetry spans for `researchSubtaskFlow` and bridged tools in the Genkit Developer UI (`http://localhost:4000`), run:

```bash
genkit start -- go run .
```

> **Scope note:** Parts 1–3 are single-user local didactic tutorials with in-process state; for multi-user Cloud Run / IAP deployments with `auth.OwnerKey` tenant isolation, see Part 4 ([`genkit-voice-ops`](../genkit-voice-ops/)).
