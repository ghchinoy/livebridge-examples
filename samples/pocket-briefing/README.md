# Pocket Briefing (Zero-Node Single-Binary Go + `livebridge/browser`)

Single-binary Go voice briefing desk importing `github.com/ghchinoy/livebridge v0.17.1` and `github.com/ghchinoy/livebridge/browser` with **zero Node.js or bundler dependencies**.

> **Architecture note:** `index.html` stays 100% Node-free (embedded via `//go:embed`) while aligning its `@layer lustrous` CSS custom properties with the light/dark/system palette used across the Vite-based samples.

- **`./inbox/` Watcher + Webhook `AlertBus`:** Watches `./inbox/*.{md,txt}` every 2 seconds and accepts `POST /api/memo` webhooks, framing untrusted text with `FormatUntrustedAlert` and playing warm Web Audio cues via `ChimeSynth` (`soft` / `subtle` / `off`).
- **Action Item Capture (`save_action_item`):** Spoken follow-up tasks are logged via `FuncRegistry` and displayed live in the sidebar.

## Run

```bash
../../run.sh pocket-briefing
# Listening on http://127.0.0.1:8094
# Open the one-time bootstrap URL printed on stderr to establish the local session cookie.
```

### Send a Webhook Memo (`POST /api/memo`)

Set `MEMO_WEBHOOK_SECRET` before starting the server, then send it via `X-Memo-Webhook-Secret` (or `Authorization: Bearer <secret>`):

```bash
curl -X POST http://127.0.0.1:8094/api/memo \
  -H "Content-Type: application/json" \
  -H "X-Memo-Webhook-Secret: $MEMO_WEBHOOK_SECRET" \
  -d '{"from":"release-bot","subject":"Canary green","body":"0 error budget burn"}'
```

### Try Drop-File Briefing from Another Terminal

```bash
echo "Q4 EU latency dropped 22ms after enabling HTTP/3 on edge PoPs." > inbox/eu-latency.md
```

## Verify

```bash
go test -race -v .
```
