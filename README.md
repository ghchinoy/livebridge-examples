# livebridge-examples

[![Go 1.26+](https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go&logoColor=white)](https://github.com/ghchinoy/livebridge)
[![npm @ghchinoy/livebridge](https://img.shields.io/npm/v/@ghchinoy/livebridge?logo=npm&color=CB3837)](https://www.npmjs.com/package/@ghchinoy/livebridge)
[![livebridge v0.17.1](https://img.shields.io/badge/livebridge-v0.17.1-3178C6)](https://github.com/ghchinoy/livebridge/releases/tag/v0.17.1)
[![License: Apache-2.0](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](LICENSE)

Multi-framework external showcase and release-canary applications built on [`github.com/ghchinoy/livebridge`](https://github.com/ghchinoy/livebridge) and [`@ghchinoy/livebridge`](https://www.npmjs.com/package/@ghchinoy/livebridge) across **Lit 3**, **Vanilla TypeScript**, **React 19**, **Zero-Node Go**, and **[Gemini Managed Agents](https://aistudio.google.com/docs/managed-agents-quickstart)**—consuming the published packages directly from `proxy.golang.org` and `npmjs.com` with zero `go.work` or `replace` directives.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/examples-overview-dark.webp">
  <img alt="livebridge-examples multi-framework showcase and canary matrix" src="docs/assets/examples-overview-light.webp">
</picture>

> **Ecosystem & Related Repositories:**
>
> - **[`ghchinoy/livebridge`](https://github.com/ghchinoy/livebridge)** owns the core Go & TypeScript libraries, the [Developer Guide](https://github.com/ghchinoy/livebridge/blob/main/docs/developers-guide.md), [Recipes](https://github.com/ghchinoy/livebridge/blob/main/docs/recipes.md), [Wire Protocol](https://github.com/ghchinoy/livebridge/blob/main/docs/wire-protocol.md), and 6 minimal CI-gated API unit recipes (`examples/01`–`06`).
> - **[Gemini Live Studio (`GoogleCloudPlatform/generative-ai`)](https://github.com/GoogleCloudPlatform/generative-ai/tree/main/gemini/multimodal-live-api/gemini-live-studio)** is the full Google Cloud reference application (persona studio, custom avatar image synthesis, and WCAG-audited UI) where `livebridge`'s architecture originated.
> - **[WebMCP × Gemini Live Studio (`ghchinoy/webmcp-live`)](https://github.com/ghchinoy/webmcp-live)** is a standalone deployed voice image studio ([webmcp-live.ghc.wtf](https://webmcp-live.ghc.wtf/)) exposing 17 `document.modelContext` tools (`ffmpeg.wasm` + Gemini image tiers) over `livebridge`.
> - **`livebridge-examples` *(this repository)*** provides focused external domain applications across multiple UI frameworks (React 19, Lit 3, Vanilla TS, Zero-Node Go) plus a one-command switcher (`make use-local` / `make use-tarball` / `make use-npm`) for canary-testing `livebridge` releases.

## Contents

- [Prerequisites & Setup](#prerequisites--setup)
- [Quickstart (`./run.sh`)](#quickstart-runsh)
- [Sample Catalog](#sample-catalog)
- [Switching `@ghchinoy/livebridge` Source (`npm` / `local` / `tarball`)](#switching-ghchinoylivebridge-source-npm--local--tarball)
- [Local Verification & Quality Gates](#local-verification--quality-gates)
- [Troubleshooting](#troubleshooting)
- [Official Gemini Live & Reference Documentation](#official-gemini-live--reference-documentation)
- [Contributing](#contributing)
- [License](#license)

---

## Prerequisites & Setup

- **Go** `1.26+` (`go version`)
- **Node.js** `22.23.4+` and **npm** `10+` (`node -v`)
- **Authentication:**
  - **Google Cloud ADC *([Gemini 3.8 Live Guide](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/guides/gemini-3-8-live); recommended, required for talking video avatars)*:**
    ```bash
    gcloud auth application-default login
    export GOOGLE_CLOUD_PROJECT="your-gcp-project-id"
    ```
  - **Gemini Developer API *([Gemini Live API Docs](https://aistudio.google.com/docs/live-api); `gemini-live-1`, `gemini-live-duplex-1`, `gemini-4-live`, & `gemini-3.8-live` audio, duplex WebRTC, and tool samples over `v1beta`)*:**
    ```bash
    export GEMINI_API_KEY="your-api-key"
    # Optional: override the default Gemini API model (livebridge defaults to gemini-live-1 on BackendGeminiAPI)
    export GEMINI_LIVE_MODEL="gemini-live-1"
    ```

Clone and install frontend dependencies from npm:

```bash
git clone https://github.com/ghchinoy/livebridge-examples.git
cd livebridge-examples
make install
```

---

## Quickstart (`./run.sh`)

Use `./run.sh` to start any sample's Go backend and Vite dev server together with automatic `Ctrl+C` cleanup:

```bash
# List all samples, stacks, and local URLs
./run.sh --list

# Launch any sample interactively:
# Note: samples protected by auth.ServerGuard (pocket-briefing, antigravity-voice-desk,
# tone-director, and genkit-*) print a one-time loopback bootstrap URL to stderr on startup.
./run.sh visual-concierge             # -> http://localhost:5181 (Lit 3 + Avatar + Camera/Screen)
./run.sh whiteboard-architect         # -> http://localhost:5182 (Vanilla TS + Shared Canvas)
./run.sh bilingual-coach              # -> http://localhost:5183 (React 19 + Roleplay & VAD)
./run.sh pocket-briefing              # -> printed bootstrap URL on :8094 (Zero-Node Go + Inbox AlertBus)
./run.sh antigravity-voice-desk       # -> printed bootstrap URL -> http://localhost:5185 (Gemini 3.8 Live + Managed Agents)
./run.sh tone-director                # -> printed bootstrap URL -> http://localhost:5186 (Lit 3 + Duplex WebRTC + Decisions 2)
./run.sh genkit-01-tools-and-flows    # -> printed bootstrap URL on :8098 (Zero-Node Go + Genkit Streaming Flows)
./run.sh genkit-02-two-tier-reasoning # -> printed bootstrap URL on :8099 (Zero-Node Go + Genkit Dotprompt Tier-2)
./run.sh genkit-03-hud-and-reconnect  # -> printed bootstrap URL on :8100 (Zero-Node Go + HUD / AlertBus Reconnect)
./run.sh genkit-voice-ops             # -> printed bootstrap URL on :8101 (Zero-Node Go + Hardened Genkit Flagship)
```

---

## Sample Catalog

Every sample has its own standalone `go.mod` importing `github.com/ghchinoy/livebridge v0.17.1` from `proxy.golang.org` and `package.json` importing `@ghchinoy/livebridge@^0.17.1` from npm (paired with [`@ghchinoy/lustrous-lit`](https://github.com/ghchinoy/lustrous-lit) for consistent WCAG 2.1 AA light/dark/system UI across the Vite frontends, and matching `@layer lustrous` CSS tokens in the zero-Node Go samples):

| Sample | URL / Ports | Frontend Stack | Key `livebridge` Capabilities Proven |
| :--- | :--- | :--- | :--- |
| **[`visual-concierge`](samples/visual-concierge/)** | `:5181` (Go `:8091`) | **Lit 3** (`@ghchinoy/livebridge` + `/lit`) | `LiveSessionController`, `PRESET_AVATARS` + `defaultVoiceForAvatar`, `prepareAvatarImage` (`704x1280` / `1280x704`), `Fmp4Player`, 1 FPS webcam & screen `VisionCapture`, `FuncRegistry` (`upsert_checklist`). |
| **[`whiteboard-architect`](samples/whiteboard-architect/)** | `:5182` (Go `:8092`) | **Vanilla TypeScript** (`@ghchinoy/livebridge`) | `LiveSession`, `WebmcpToolHost` (`get_board` with monotonic `revision` + `readOnlyHint`/`untrustedContentHint`, `add_node`, `connect_nodes`, `highlight_node`, `clear_board` with `consequentialHint`), freehand pointer strokes + `SeeVisualResults` JPEG loop, 60 FPS `PcmPlayer.analyser` spectrum. |
| **[`bilingual-coach`](samples/bilingual-coach/)** | `:5183` (Go `:8093`) | **React 19** (`@ghchinoy/livebridge` + `useLiveSession`) | Idiomatic React 19 `EventTarget` hook, dynamic `LanguageCode` (`es-US`, `ja-JP`, `en-US`), `AdaptationPhrases`, tunable VAD `SilenceDurationMs` slider, `FuncRegistry` (`score_turn`). |
| **[`pocket-briefing`](samples/pocket-briefing/)** | `:8094` | **Zero-Node Go** (`livebridge/browser`) | Single Go binary (`//go:embed`), `./inbox/` `.md`/`.txt` watcher + `POST /api/memo`, `AlertBus` + `FormatUntrustedAlert` + `ChimeSynth`, `FuncRegistry` (`save_action_item`). |
| **[`antigravity-voice-desk`](samples/antigravity-voice-desk/)** | `:5185` (Go `:8096`) | **Lit 3 + [Managed Agents](https://aistudio.google.com/docs/managed-agents-quickstart)** | Stateless voice/avatar edge (`gemini-3.8-live`) delegating Python/Bash/chart work to an isolated `antigravity-preview-09-2026` Linux VM via async SSE (`google.golang.org/genai/interactions`), `AlertBus` chimes, `Interactions.Cancel`, and `/environments/{id}/files` PNG visual inspection. |
| **[`tone-director`](samples/tone-director/)** | `:5186` (Go `:8097`) | **Lit 3 + Duplex WebRTC + Decisions 2** | `interactions.NewWebRTCHandler` (`EnableVisualHUD: true`), `LiveSessionController` (`transport: 'webrtc'`), `VisualHudChannel` silent 640×360 cue cards, Gemini Decisions 2 REST evaluation (`POST /v1beta/decisions`) with hysteresis smoothing, `FuncRegistry` (`get_listener_state`), 5-arm experiment controls, 4-stage synthetic fixture deck, post-hoc tone scoring, and frame-free JSONL/CSV telemetry export. |
| **[`genkit-01-tools-and-flows`](samples/genkit-01-tools-and-flows/)** | `:8098` | **Zero-Node Go + Genkit Go** | `FuncRegistry.RegisterJSON` bridging `genkit.DefineTool`, non-blocking `<5 ms` `genkit.DefineStreamingFlow` vs. blocking anti-pattern comparison across `gemini-live-duplex-1` (WebRTC) and `gemini-live-1` (WS), mid-flight cancellation, and `signal.NotifyContext` + `RunHTTPServer`. |
| **[`genkit-02-two-tier-reasoning`](samples/genkit-02-two-tier-reasoning/)** | `:8099` | **Zero-Node Go + Genkit Dotprompt** | Two-tier intelligence pairing a fast voice edge with an embedded `//go:embed` Dotprompt (`prompts/incident_policy.prompt` on `googleai/gemini-helium`, `thinkingLevel: MINIMAL`) returning schema-validated `PolicyDecision` JSON with `ToolCallContext` trace correlation. |
| **[`genkit-03-hud-and-reconnect`](samples/genkit-03-hud-and-reconnect/)** | `:8100` | **Zero-Node Go + Dual-Transport Reconnect** | Durable Genkit streaming flows surviving simulated 2.6 s transport drops via `VisualHudChannel` + `SilentSeedInput` + caller-owned `micStream` on WebRTC (`duplex-1`), `AlertBus` + `FormatUntrustedAlert` + `GroundingContext` on WebSocket (`live-1`), and pull-only control. |
| **[`genkit-voice-ops`](samples/genkit-voice-ops/)** | `:8101` | **Zero-Node Go + Hardened Genkit Flagship** | Combines streaming flows, embedded Dotprompt, dual-transport reconnect, `FuncRegistry.Use` OpenTelemetry parent-span correlation, `auth.OwnerKey`/`OwnerHash` multi-tenant isolation, `browser.WorkletHandler()` strict CSP (`script-src 'self'; worker-src 'self'`), `FormatUntrustedAlert` injection defense, and `/healthz`. |

### Zero-Trust Voice Edge + Managed Agents Sandbox (`antigravity-voice-desk`)

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/managed-agents-split-dark.webp">
  <img alt="Fast voice edge paired with Gemini Managed Agents sandbox and write-only credentials egress proxy" src="docs/assets/managed-agents-split-light.webp">
</picture>

### Two-Layer Gemini Live + Genkit Go Ownership & Multimodal Sidechannels (`genkit-*`)

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/genkit-voice-architecture-dark.webp">
  <img alt="Two-layer Gemini Live and Genkit Go ownership split across WebRTC, WebSocket, FuncRegistry.Use, AlertBus, VisualHudChannel, and browser task chips" src="docs/assets/genkit-voice-architecture-light.webp">
</picture>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/genkit-cancellation-lifecycle-dark.webp">
  <img alt="Concurrent multi-tool tracking comparing wire-level ToolCallCancellation against semantic Genkit streaming flow cancellation via context.CancelFunc" src="docs/assets/genkit-cancellation-lifecycle-light.webp">
</picture>

---

## Switching `@ghchinoy/livebridge` Source (`npm` / `local` / `tarball`)

By default, all frontends install `@ghchinoy/livebridge` from the public npm registry (`^0.17.1`). When developing unreleased changes in a sibling `../livebridge` checkout, [`scripts/switch-ts-source.mjs`](scripts/switch-ts-source.mjs) switches all Vite frontends in one command:

```bash
# 1. Public npm registry (^0.17.1) — default for external consumers & CI
make use-npm VERSION=0.17.1

# 2. Local sibling checkout (file:../../../../livebridge) — fast local iteration
make use-local

# 3. Pre-publish npm pack rehearsal (.vendor/ghchinoy-livebridge-*.tgz)
make use-tarball
make verify
```

---

## Local Verification & Quality Gates

```bash
make lint      # gofmt -s, go vet, golangci-lint, and tsc --noEmit across all samples
make test      # Go -race unit & WebSocket integration tests across all 10 samples
make build-fe  # Production Vite builds across Lit 3, Vanilla TS, and React 19
make verify    # Full lint + test + Go binary builds + Vite production builds
```

---

## Troubleshooting

- **`GOOGLE_CLOUD_PROJECT` vs `GEMINI_API_KEY`:** Talking video avatars (`ModeAvatar` in `visual-concierge` and `bilingual-coach` avatar mode) require Vertex AI (`GOOGLE_CLOUD_PROJECT` in `us-central1`, `gemini-3.8-live`). Audio-only mode (`ModeAudio`) works with either `GOOGLE_CLOUD_PROJECT` or `GEMINI_API_KEY` (defaulting to `gemini-live-1` on `BackendGeminiAPI` and `gemini-3.8-live` on `BackendVertexAI`; set `GOOGLE_GENAI_USE_VERTEXAI=false` if `GOOGLE_CLOUD_PROJECT` is also exported). Full-duplex WebRTC (`tone-director`) uses `GEMINI_API_KEY` with `gemini-live-duplex-1`.
- **Custom avatar `1007` rejections:** `visual-concierge` automatically crops uploaded photos via `prepareAvatarImage` (`704x1280` or `1280x704`). Note that `CustomizedAvatar` also requires your GCP project to be allowlisted for custom avatars; the 11 built-in `PRESET_AVATARS` (`Kira`, `Ingrid`, `Jay`, `Paul`, `Vera`, `Sam`, `Ben`, `Kai`, `Leo`, `Carmen`, `Piper`) work without custom-avatar allowlisting.
- **Port already in use:** Override `PORT=8105` when starting a Go backend manually if `:8091`–`:8101` is occupied.

---

## Official Gemini Live & Reference Documentation

- **[Gemini 4 Live & Gemini 4 Live Translate Announcement](https://blog.google/innovation-and-ai/models-and-research/gemini-models/gemini-4-live-gemini-4-live-translate/)** — Overview of `gemini-4-live` (unified thinking, extended prebuilt voice catalog, proactive video) and `gemini-4-live-translate`.
- **[Gemini Live API Documentation (Google AI Studio)](https://aistudio.google.com/docs/live-api)** — Using `gemini-4-live` and `gemini-3.8-live` with the Gemini Developer API (`GEMINI_API_KEY`, `v1beta`).
- **[Gemini 3.8 Live Developer Guide (Google Cloud)](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/guides/gemini-3-8-live)** — Bidi streaming, talking video avatars, custom avatars, replicated voice, and proactivity on Google Cloud.
- **[Gemini 3.8 Live Model Card & Specifications (Google Cloud)](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/gemini/3-8-live)** — Regional endpoints (`us-central1`), supported modalities, and session limits.
- **[Gemini Live Studio (`GoogleCloudPlatform/generative-ai`)](https://github.com/GoogleCloudPlatform/generative-ai/tree/main/gemini/multimodal-live-api/gemini-live-studio)** — Full Google Cloud reference application showcasing `livebridge`'s switchboard and browser media architecture.
- **[`ghchinoy/livebridge`](https://github.com/ghchinoy/livebridge)** — Core Go (`github.com/ghchinoy/livebridge`) and TypeScript (`@ghchinoy/livebridge`) libraries, [Developer Guide](https://github.com/ghchinoy/livebridge/blob/main/docs/developers-guide.md), [Recipes](https://github.com/ghchinoy/livebridge/blob/main/docs/recipes.md), and [Wire Protocol](https://github.com/ghchinoy/livebridge/blob/main/docs/wire-protocol.md).

---

## Contributing

Issues and pull requests adding new framework integrations or domain samples are welcome. For changes to the core Go switchboard or `@ghchinoy/livebridge` runtime, see [`ghchinoy/livebridge`](https://github.com/ghchinoy/livebridge). Ensure `make verify` passes before opening a PR.

---

## License

Apache License 2.0 — see [LICENSE](LICENSE).
