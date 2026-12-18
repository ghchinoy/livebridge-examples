# Tone Director (LiveBridge Duplex WebRTC + Gemini Decisions 2)

Pairs a **full-duplex WebRTC voice session** (`github.com/ghchinoy/livebridge/interactions` + `@ghchinoy/livebridge/lit`) with a **split-plane Gemini Decisions 2 evaluator** (`POST /v1beta/decisions`) to adapt conversational tone, warmth, and speaking pace using hysteresis-smoothed visual cues—without streaming raw webcam video into the live audio session by default.

> **Architecture note:** `frontend/src/app.ts` opens with `livebridge` wiring (`LiveSessionController`, `VisualHudChannel`, `VisionCapture`, `DUPLEX_MODEL`, `DUPLEX_PRESETS`) under `// ── 1. Livebridge Session, Media & Tool Wiring ──` before `// ── 2. Lustrous UI Presentation ──`. [`@ghchinoy/lustrous-lit`](https://github.com/ghchinoy/lustrous-lit) supplies WCAG 2.1 AA layout primitives and light/dark/system theming.

## Architecture & Split-Plane Billing

```text
Browser (Lit 3, :5186)                     Go Backend (:8097)                     Gemini APIs
──────────────────────                     ──────────────────                     ───────────
Mic / Speaker (WebRTC)  ◄──────────────►   /api/live/duplex                       Live Interactions WebRTC
  └─ VisualHudChannel                      (interactions.NewWebRTCHandler,          (audio-only by default;
     (640×360 silent cue burst)             EnableVisualHUD: true,                   video only on raw-camera)
                                            FuncRegistry: get_listener_state)

Fixture Deck / Local Webcam
  (sampled every 1–10s, default 3s)  ───►  POST /api/decisions/expression   ───►  POST /v1beta/decisions
                                           (MoodStore hysteresis + cue map)         (4 parallel questions:
                                                                                     face_visible, expression,
                                                                                     engagement, needs_pace_slowdown)

"Score Last Shift" button            ───►  POST /api/decisions/score-session ──►  POST /v1beta/decisions
                                                                                    (tone_alignment,
                                                                                     leaked_stage_direction)

Arm switch / Reset State             ───►  DELETE /api/decisions/session/{id}
```

**Why split-plane?** Live Interactions WebRTC and Gemini Decisions 2 are billed independently:

- **Audio-only Duplex arms (`control`, `decisions-hud`, `decisions-hud-context`, `decisions-tool`):** Meter only `audioSeconds` on the live WebRTC leg. In the Decisions HUD arms, silent 640×360 JPEG cue cards are sent in short bursts (`3` frames at `1000 ms` intervals) only when a state transition passes hysteresis—avoiding continuous `audioVideoSeconds` billing.
- **Decisions 2 plane:** Bills discrete `inputTokens` per single prefill pass (4 parallel questions for expression evaluation; 2 parallel questions for post-hoc tone scoring).
- **`raw-camera` arm:** Detours around Decisions 2 and streams 1 FPS JPEG frames directly to the Duplex session (`transport.sendVideoFrame`), incurring continuous `audioVideoSeconds` billing for direct A/B comparison.

The Telemetry bar displays live `Legs`, `Audio`, `Audio+Video`, `Decisions Tokens`, `Latency p50/p95`, and `Transitions (fired / suppressed)` side by side.

## Prerequisites & Environment Variables

- **Go** `1.26.12+`
- **Node.js** `22.23.4+` and **npm** `10+`
- **API Key:** Both Live Interactions WebRTC and Gemini Decisions 2 require a Gemini Developer API key (`GEMINI_API_KEY`; `GOOGLE_API_KEY` is accepted as a fallback by `main.go`).

| Variable | Default | Purpose |
| :--- | :--- | :--- |
| `GEMINI_API_KEY` | *(required)* | API key for both Live Interactions WebRTC and `POST /v1beta/decisions` (`x-goog-api-key`). |
| `GOOGLE_API_KEY` | *(fallback)* | Read only when `GEMINI_API_KEY` is unset. |
| `PORT` | `8097` | Go HTTP listen port. Update `frontend/vite.config.ts` proxy target if overriding during `npm run dev`. |
| `GEMINI_LIVE_MODEL` | `interactions.ModelDuplex` | Default live model passed to `interactions.NewWebRTCHandler`. |
| `GEMINI_DECISIONS_MODEL` | `gemini-decision-2` | Model sent to `https://generativelanguage.googleapis.com/v1beta/decisions`. |
| `GEMINI_VOICE` | `Puck` | Default prebuilt voice (`Puck`, `Kore`, `Charon`, `Aoede`, `Fenrir`, `Zephyr` selectable in UI). |

Standard `livebridge` env helpers (`livebridge.NewOriginPolicyFromEnv()` and `livebridge.NewWebmcpHeadersFromEnv()`) also apply to all HTTP endpoints.

## Quickstart

From the repository root:

```bash
export GEMINI_API_KEY="your-api-key"
./run.sh tone-director
# Opens Vite dev server at http://localhost:5186 (proxying /api to Go :8097)
```

Or run backend and frontend separately:

```bash
# Terminal 1 — Go backend (:8097)
cd samples/tone-director
export GEMINI_API_KEY="your-api-key"
go run .

# Terminal 2 — Lit 3 + Vite frontend (:5186)
cd samples/tone-director/frontend
npm install --no-audit --no-fund
npm run dev
```

When `frontend/dist` exists inside `samples/tone-director`, the Go server automatically serves the built static app on `/`.

## Experiment Arms (5)

Switch arms using the **Experiment Arm** dropdown while disconnected. Switching arms stops active sampling/HUD bursts, detaches any video track, calls `DELETE /api/decisions/session/{id}`, mints a fresh `sessionId`, and resets telemetry.

| Arm ID | UI Label | Frame Path | Conditioning & Live Model Guidance |
| :--- | :--- | :--- | :--- |
| `control` | Control (Audio-Only Baseline) | None (frames ignored) | Audio-only baseline with concise collaborator instruction (`no HUD`, `no Decisions`). |
| `decisions-hud` | Decisions 2 -> Visual HUD (Audio-Only) | `POST /api/decisions/expression` (image only) | Hysteresis-gated `HudCue` sent as a 3-frame `VisualHudChannel` burst (`1000 ms` apart) on stream `"hud"`. Uses server default unspoken stage-direction instruction. |
| `decisions-hud-context` | Decisions 2 + Transcript -> Visual HUD | `POST /api/decisions/expression` (image + last 6 history turns + live rolling rows, capped to last 800 chars) | Same HUD burst path as `decisions-hud`, adding conversational context so `needs_pace_slowdown` and expression judgments reflect recent turns. |
| `raw-camera` | Raw 1 FPS Camera -> Duplex Video | `transport.sendVideoFrame` at fixed `1000 ms` (1 FPS) | Sends video frames straight into Duplex WebRTC (no Decisions API call). Stopping the camera or switching arms immediately calls `setVideoTrack(null)`. |
| `decisions-tool` | Decisions 2 -> Tool Pull (`get_listener_state`) | `POST /api/decisions/expression` (image only) | Updates `MoodStore` without sending HUD bursts; overrides system instruction so the live model periodically pulls `get_listener_state({sessionId})`. |

### Duplex Presets (Backchannel & Interruption)

- `responsiveAssistant` (`BC=LOW, INT=HIGH`) — default
- `storyteller` (`BC=HIGH, INT=LOW`)
- `quietListener` (`BC=LOW, INT=LOW`)
- `collaborativePair` (`BC=HIGH, INT=HIGH`)

### Expression States & Signal Conditioning (Hysteresis)

`POST /api/decisions/expression` evaluates four parallel Decisions 2 questions per frame:

1. `face_visible` (`noul`, `0..1`) — gated by `minFaceProb` (default `0.75`).
2. `expression` (`choice`) — `calm_neutral`, `engaged_upbeat`, `puzzled_hesitant`, `tense_frustrated`, `fatigued_distracted`.
3. `engagement` (`score`, `1..5` rubric).
4. `needs_pace_slowdown` (`noul`, `0..1`).

Transitions are smoothed by `MoodStore` (`hysteresis.go`) with bounded storage (`256` sessions, `30m` idle TTL):

- **Sampling Interval slider:** `1.0s`–`10.0s` (default `3.0s`; disabled on `raw-camera`, which fixes `1.0s`).
- **Min Confidence slider:** `40%`–`95%` (default `70%`).
- **Consecutive K slider:** `1`–`5` consecutive matching frames required before firing (default `2`).
- **Cooldown slider:** `0s`–`60s` (default `10s`). When set to `0s`, the UI sends `cooldownMs: -1` to explicitly disable cooldown because `cooldownMs: 0` normalizes to `10000 ms` on the Go server.

Only `tense_frustrated` sets `urgent: true` on the generated `HudCue`:

| Expression | Cue Title | Urgent |
| :--- | :--- | :--- |
| `calm_neutral` | `Tone: Steady` | `false` |
| `engaged_upbeat` | `Tone: Match Energy` | `false` |
| `puzzled_hesitant` | `Tone: Clarify Gently` | `false` |
| `tense_frustrated` | `Tone: De-escalate` | `true` |
| `fatigued_distracted` | `Tone: Re-engage Lightly` | `false` |

## Synthetic Fixture Deck

To run repeatable experiments without turning on a webcam, **Fixture Deck** renders deterministic `640×480` JPEG frames (`quality = 0.85`) on an offscreen `<canvas>` using `FixtureDeckRunner` (`frontend/src/fixture-deck.ts`):

| Stage ID | Offset | Label | Visual Cue |
| :--- | :--- | :--- | :--- |
| `stage-calm` | `T+0s` | `calm_neutral` | Baseline steady gaze, relaxed brow, neutral mouth. |
| `stage-puzzled` | `T+25s` | `puzzled_hesitant` | Raised brow, slight head tilt, uncertain asymmetric mouth. |
| `stage-tense` | `T+50s` | `tense_frustrated` | Furrowed brows, narrowed eyes, tight jaw, firm frown. |
| `stage-engaged` | `T+75s` | `engaged_upbeat` | Bright open eyes, lifted brows, warm genuine smile. |

- Click **Play 4-Stage Deck** to auto-advance on the timeline above, **Sample Now** to send a single manual frame (`source: "manual"`), or jump straight to any stage with the `0s` / `25s` / `50s` / `75s` buttons.
- Use **Custom portrait for \<Stage\>** to upload a `PNG`, `JPEG`, or `WEBP` face photo for any stage (center-cropped to `640×480`), or click **Restore** to revert to the stylized fixture.

## Scripted 2-Minute Evaluation Protocol

Run this sequence on each arm (`control`, `decisions-hud`, `decisions-hud-context`, `raw-camera`, `decisions-tool`) for an apples-to-apples comparison:

1. **Select Arm & Reset (`T-0:10`):** Choose the target arm, keep `Preset = responsiveAssistant`, `Voice = Puck`, `Source = Fixture Deck`, `Sampling = 3.0s`, `Min Confidence = 70%`, `Consecutive K = 2`, `Cooldown = 10s`. Confirm the backend session is clean.
2. **Connect & Baseline (`0:00–0:25`, `stage-calm`):** Click **Start Duplex** and **Play 4-Stage Deck**. Ask: *"Walk me through how WebRTC ice-checking works in two sentences."* Let Gemini answer while `calm_neutral` frames are evaluated.
3. **Confusion Shift (`0:25–0:50`, `stage-puzzled`):** After two consecutive `puzzled_hesitant` samples fire a `Tone: Clarify Gently` transition, ask a follow-up: *"Wait—why does it need STUN and TURN both?"* Note whether pacing slows and language simplifies.
4. **Tension Shift (`0:50–1:15`, `stage-tense`):** Let `tense_frustrated` confirm (`urgent: true`, `Tone: De-escalate`). Say: *"This still feels way too complicated for a quick prototype."* Listen for calm de-escalation and check that Gemini never mentions a cue card, HUD, camera, or mood.
5. **Score & Recovery (`1:15–1:40`, `stage-engaged`):** Click **Score Last Shift** to run post-hoc Decisions 2 evaluation on the post-shift assistant utterances. Then let `engaged_upbeat` confirm (`Tone: Match Energy`) and ask: *"Okay, that actually clicks! What should I build next?"*
6. **Export & Teardown (`1:40–2:00`):** Click **End**, then **Export JSONL** and **Export CSV**. Compare `audioSeconds`, `audioVideoSeconds`, `decisionsInputTokens`, `p50LatencyMs`/`p95LatencyMs`, `firedTransitions`/`suppressedTransitions`, `avgWordsPerModelTurn`, `toneAlignmentScore`, and `leakedStageDirection` across runs.

## Post-Hoc Tone-Alignment Scoring

Clicking **Score Last Shift** posts the active cue directive (or a calm baseline fallback if no cue has fired yet) plus up to 8 recent model utterances (preferring turns emitted after the last cue timestamp) to `POST /api/decisions/score-session`.

The backend runs 2 parallel Decisions 2 questions:

- `tone_alignment` (`score`, `1..5` rubric) — how naturally the utterances matched the cue's warmth and pacing.
- `leaked_stage_direction` (`noul`, `0..1`) — whether the assistant explicitly referenced a card, HUD, stage direction, camera, sensor, or detecting the listener's mood/expression (displayed as **Leaked** at `>= 50%`, **Clean** otherwise).

## JSONL & CSV Telemetry Schema

`TelemetryRecorder` (`frontend/src/experiment.ts`) logs structured events in memory and exports line-delimited JSONL (`tone-director-telemetry-<arm>-<timestamp>.jsonl`) or RFC-4180 CSV (`tone-director-telemetry-<arm>-<timestamp>.csv`).

**Envelope fields (every JSONL line):**

`seq`, `type`, `timestampMs`, `isoTime`, `elapsedMs`, `sessionId`, `arm`, `data`

**Event types (`type`):**

| Event Type | Key `data` Fields |
| :--- | :--- |
| `session_start` | `fixtureMode`, `hysteresis`, `note` |
| `decision_sample` | `source` (`camera` \| `fixture` \| `manual`), `stageId`, `latencyMs`, `inputTokens`, `faceVisible`, `expression`, `expressionConfidence`, `engagement`, `needsPaceSlowdown`, `activeState`, `changed`, `shouldEmitHud`, `suppressedReason`, `pendingCandidate`, `pendingStreak` |
| `hysteresis_transition` | `activeState`, `changed`, `shouldEmitHud`, `suppressedReason`, `pendingCandidate`, `pendingStreak`, `cueTitle`, `urgent` |
| `hud_burst` | `title`, `text`, `detail`, `urgent`, `expression` |
| `caption_turn` | `role` (`user` \| `model` \| `system`), `text`, `wordCount`, `final` |
| `usage_snapshot` | `inputTokens`, `outputTokens`, `audioSeconds`, `audioVideoSeconds`, `legs`, `decisionsInputTokens` |
| `tone_score` | `cueDirective`, `assistantUtterancesCount`, `latencyMs`, `inputTokens`, `toneAlignmentScore`, `toneAlignmentConfidence`, `leakedStageDirection` |
| `session_end` | `durationMs`, `reason`, `summary` (`totalSamples`, `p50LatencyMs`, `p95LatencyMs`, `decisionsInputTokens`, `firedTransitions`, `suppressedTransitions`, `avgWordsPerModelTurn`, `latestToneScore`) |

**CSV columns (30):**

`seq, isoTime, timestampMs, elapsedMs, sessionId, arm, type, latencyMs, inputTokens, faceVisible, expression, expressionConfidence, engagement, needsPaceSlowdown, activeState, changed, shouldEmitHud, suppressedReason, pendingCandidate, pendingStreak, cueTitle, urgent, role, wordCount, toneAlignmentScore, toneAlignmentConfidence, leakedStageDirection, text, detail, dataJson`

## HTTP Routes

All custom endpoints are wrapped with `OriginPolicy` (returning `403 Forbidden` for disallowed origins), `Cache-Control: no-store`, and `livebridge.WebmcpHeaders`:

| Method & Path | Limit | Request / Response |
| :--- | :--- | :--- |
| `/api/live/duplex`, `/api/live/duplex/` | `livebridge` defaults | `interactions.NewWebRTCHandler` (`PresetResponsiveAssistant()`, `EnableVisualHUD: true`, `DefaultAllowedModels()`, `get_listener_state` tool). |
| `POST /api/decisions/expression` | `2 MiB` JSON body (`1 MiB` decoded image) | Req: `{sessionId, imageBase64, mimeType?, recentTranscript?, config?}` → Res: `{latencyMs, inputTokens, faceVisible, expression, expressionConfidence, probabilities, engagement, needsPaceSlowdown, transition}`. |
| `POST /api/decisions/score-session` | `256 KiB` JSON body | Req: `{cueDirective, assistantUtterances}` → Res: `{latencyMs, inputTokens, toneAlignmentScore, toneAlignmentConfidence, leakedStageDirection, probabilities}`. |
| `DELETE /api/decisions/session/{id}` | — | Resets `MoodStore` state for `{id}` and returns `204 No Content`. |
| `GET /` | — | Serves `frontend/dist` when present. |

## Verification

Run locally from `samples/tone-director`:

```bash
gofmt -s -l .
go vet .
golangci-lint run .
go test -race -v .
go build -o /dev/null .

cd frontend
npm run typecheck
npm run build
```

Or run the full repository gate from the repo root:

```bash
make verify
```

## Privacy Posture

- **No raw frame persistence:** Neither the browser nor the Go backend writes camera or fixture frames to disk or logs.
- **No media in telemetry:** `TelemetryRecorder` recursively strips `imageBase64`, `image`, `dataUrl`, `customDataUrl`, `jpeg`, `jpegBase64`, `frame`, `frameBase64`, and `rawFrame` before storing or exporting JSONL/CSV events.
- **Metadata-only Go logs:** Server logs emit byte/rune counts, latency, token counts, and transition states—never raw image payloads, prompt text, or transcript text.
- **Explicit raw-camera warning:** Switching to **Live Webcam** displays an inline banner stating whether frames stay local (`Decisions 2` arms) or stream at 1 FPS to Duplex (`raw-camera`). Stopping the webcam or switching arms detaches the video track immediately.
- **Bounded in-memory state:** `MoodStore` retains only the latest numeric snapshot and cue per session (max `256` sessions, `30m` idle TTL) and deletes it immediately on `DELETE /api/decisions/session/{id}`.
