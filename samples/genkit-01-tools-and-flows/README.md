# Genkit 01 — Non-Blocking Tools & Streaming Flows

Beginner-friendly, single-binary Go companion sample for **Part 1: Voice Edge Meets Typed Workflows with Gemini Live and Genkit Go**.

This sample requires **zero Node/npm build steps** (it serves `/livebridge.js` from `github.com/ghchinoy/livebridge/browser`) and lets you compare:

* **`gemini-live-duplex-1`** (Full-Duplex WebRTC) vs. **`gemini-live-1`** (Turn-Based WebRTC or WebSocket)
* **Non-blocking `genkit.DefineStreamingFlow`** (`spawn_research_task`, `<5 ms` dispatch) vs. **blocking `flow.Run`** (`run_research_task`, `2–6 s` inline stall)

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../docs/assets/genkit-cancellation-lifecycle-dark.webp">
  <img alt="Multi-tool tracking and cancellation comparing wire RPC cancellation with semantic Genkit streaming flow aborts" src="../../docs/assets/genkit-cancellation-lifecycle-light.webp">
</picture>

## Quickstart

```bash
export GEMINI_API_KEY="your-api-key"

# Option A: Run directly
go run .

# Option B: Run with the Genkit Developer UI (http://localhost:4000) for live OTel traces
genkit start -- go run .
```

Open the one-time loopback bootstrap URL printed to stderr (for example `http://127.0.0.1:8098/?bootstrap=<token>`) and click **Start Voice**.

> **Scope note:** Parts 1–3 are single-user local didactic tutorials with in-process state; for multi-user Cloud Run / IAP deployments with `auth.OwnerKey` tenant isolation, see Part 4 ([`genkit-voice-ops`](../genkit-voice-ops/)).

## 60-Second Walkthrough

1. Select **`gemini-live-1`** + **`Blocking Flow (2–6 s)`**, click **Start Voice**, and say:
   > *"Start research on billing, then shipping, then inventory. Actually cancel shipping right now."*
   Notice the multi-second dead-air freeze while `run_research_task` blocks the turn.
2. Click **Reset Jobs**, switch to **`Streaming Flow (<5 ms)`** (try both **`gemini-live-1`** and **`gemini-live-duplex-1`**), and repeat the same request.
   Watch the tool latency log drop to single-digit milliseconds while `researchSubtaskFlow` streams progress chunks (`25% → 75% → 100%`) and honors `cancel_research_task` via `context.CancelFunc`.
3. If you launched with `genkit start -- go run .`, open **http://localhost:4000** to inspect the `fetch-telemetry` and `synthesize-canary` spans for every call.
