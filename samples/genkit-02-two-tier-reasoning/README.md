# Genkit 02 — Two-Tier Intelligence (Dotprompt + Structured Output)

Beginner-friendly, single-binary Go companion sample for **Part 2: Two-Tier Intelligence with Gemini Live, Genkit Dotprompt, and Structured Output**.

Compare **Solo Voice** (all policy rules stuffed into `systemInstruction`, zero structured JSON) against **Two-Tier Voice + Genkit Go** (`gemini-live-duplex-1` or `gemini-live-1` paired with an embedded [`prompts/incident_policy.prompt`](prompts/incident_policy.prompt) Dotprompt running `googleai/gemini-helium` at `temperature: 0` with `thinkingLevel: MINIMAL`).

## Quickstart

```bash
export GEMINI_API_KEY="your-api-key"

# Option A: Run directly
go run .

# Option B: Inspect both voice tools and Tier-2 Dotprompt spans in Genkit Dev UI (:4000)
genkit start -- go run .
```

Open the one-time loopback bootstrap URL printed to stderr (for example `http://127.0.0.1:8099/?bootstrap=<token>`), click **Start Voice**, and say:
> *"We have a P1 checkout latency spike in eu-west-1 with a 4.2 percent error rate, and the last deploy was 18 minutes ago during a Friday freeze window. Check the release policy."*

Watch the right pane capture the spoken acknowledgement in ~1.2 s while the left pane populates the strictly schema-validated `PolicyDecision` JSON (`RB-EU-409`, `IMMEDIATE_AUTO_ROLLBACK`, `VP-ONCALL`, `PRIYA-SRE`, `12 min`) alongside `genkitTraceId`, `interactionId`, and `callId` from `livebridge`.

> **Scope note:** Parts 1–3 are single-user local didactic tutorials with in-process state; for multi-user Cloud Run / IAP deployments with `auth.OwnerKey` tenant isolation, see Part 4 ([`genkit-voice-ops`](../genkit-voice-ops/)).
