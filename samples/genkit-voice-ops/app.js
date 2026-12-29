// Copyright 2026 Google LLC
// SPDX-License-Identifier: Apache-2.0
//
// Served under strict CSP (script-src 'self'; worker-src 'self') with
// same-origin AudioWorklet (/pcm-processor.js) via browser.WorkletHandler().

import {
  LiveSession,
  getSpeakerLabel,
  syncTranscriptLog,
} from '/livebridge.js';

const transportSelect = document.getElementById('transportSelect');
const connectBtn = document.getElementById('connectBtn');
const disconnectBtn = document.getElementById('disconnectBtn');
const reconnectBtn = document.getElementById('reconnectBtn');
const spawnBtn = document.getElementById('spawnBtn');
const resetBtn = document.getElementById('resetBtn');
const statusBadge = document.getElementById('statusBadge');
const ownerBadge = document.getElementById('ownerBadge');
const transcriptEl = document.getElementById('transcript');
const jobsPane = document.getElementById('jobsPane');
const decisionsPane = document.getElementById('decisionsPane');
const tracesPane = document.getElementById('tracesPane');

let session = null;
let persistentMicStream = null;
let hudChannel = null;
let pollTimer = null;
let opsPollInFlight = false;
let seenCompleted = new Set();

function setStatus(text) {
  statusBadge.textContent = text;
}

function renderTranscript(items) {
  syncTranscriptLog(transcriptEl, items, {
    labels: { user: 'Operator', assistant: 'SRE Voice', tool: 'Tool' },
    renderItem: (item, ctx) => {
      const card = document.createElement('div');
      card.className = `turn ${item.type}`;
      const speaker = document.createElement('div');
      speaker.className = 'turn-speaker';
      speaker.textContent = getSpeakerLabel(item.type, {
        user: 'Operator',
        assistant: 'SRE Voice',
        tool: 'Tool',
      });
      const body = document.createElement('div');
      body.dataset.transcriptText = '';
      body.textContent = ctx.text;
      card.append(speaker, body);
      return { element: card, textElement: body };
    },
  });
}

async function refreshOps(force = false) {
  if (opsPollInFlight) return;
  if (!force && document.hidden) return;
  opsPollInFlight = true;
  try {
    const res = await fetch('/api/ops');
    if (!res.ok) return;
    const data = await res.json();
    ownerBadge.textContent = `tenant: ${data.ownerHash || 'anonymous'}`;

    jobsPane.replaceChildren();
    for (const j of data.jobs || []) {
      const div = document.createElement('div');
      div.className = 'item';
      div.textContent = `${j.jobId} (${j.topic}) · ${j.status} ${j.progressPct}% ${j.canary ? '· ' + j.canary : ''}`;
      jobsPane.append(div);

      // Push non-urgent silent VisualHudChannel completion cards when on WebRTC.
      if (
        hudChannel &&
        session?.isConnected &&
        j.status === 'completed' &&
        !seenCompleted.has(j.jobId)
      ) {
        seenCompleted.add(j.jobId);
        void hudChannel.sendBurst(
          {
            title: `${j.jobId} (${j.topic}) Ready`,
            text: j.summary || j.canary || 'Completed',
            detail: j.canary ? `Canary: ${j.canary}` : undefined,
          },
          { frames: 2, intervalMs: 500 },
        );
      }
    }
    if (!data.jobs || data.jobs.length === 0) {
      jobsPane.textContent = 'No active background research flows.';
    }

    decisionsPane.replaceChildren();
    for (const d of data.decisions || []) {
      const div = document.createElement('div');
      div.className = 'item';
      if (d.decision) {
        div.textContent = `${d.jobId} · ${d.decision.decision_code} · ${d.decision.action} · ${d.decision.rollback_authority} · ${d.decision.escalation_sla_minutes}m (${d.reasoningLatencyMs} ms)`;
      } else {
        div.textContent = `${d.jobId} · ${d.status} (${d.stage})`;
      }
      decisionsPane.append(div);
    }
    if (!data.decisions || data.decisions.length === 0) {
      decisionsPane.textContent = 'No Tier-2 Dotprompt decisions yet.';
    }

    tracesPane.replaceChildren();
    for (const tr of (data.traces || []).slice(-6).reverse()) {
      const div = document.createElement('div');
      div.className = 'item';
      const span = document.createElement('span');
      span.className = tr.traceParented ? 'ok' : 'warn';
      span.textContent = tr.traceParented ? 'PARENTED ✓' : 'UNPARENTED';
      div.append(
        `${tr.toolName} (${tr.transport || 'local'}, ${tr.durationMs} ms) `,
        span,
        document.createElement('br'),
        `trace=${(tr.otelParentTraceId || '').slice(0, 16)}...`,
      );
      tracesPane.append(div);
    }
    if (!data.traces || data.traces.length === 0) {
      tracesPane.textContent = 'Invoke a voice tool to inspect OTel parent/child TraceIDs.';
    }
  } catch {
    // Polling retry on transient disconnect.
  } finally {
    opsPollInFlight = false;
  }
}

async function connect(seed = false) {
  await disconnect({ preserveMic: seed });
  const mode = transportSelect.value;
  setStatus('connecting...');

  session = new LiveSession({
    mode: 'audio',
    workletUrl: '/pcm-processor.js',
  });
  session.addEventListener('change', () => {
    if (!session) return;
    setStatus(`${mode}: ${session.status}`);
    renderTranscript(session.transcript || []);
  });
  session.addEventListener('warning', (e) => {
    if (e.detail) setStatus(`warn: ${e.detail}`);
  });

  if (mode === 'ws') {
    const wsURL = `${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}/ws/live${seed ? '?seed=1' : ''}`;
    await session.connect({
      transport: 'websocket',
      url: wsURL,
      authConfigEndpoint: '/api/auth-config',
    });
  } else {
    let seedSummary = '';
    if (seed) {
      const res = await fetch('/api/ops');
      if (res.ok) {
        const data = await res.json();
        seedSummary = data.seedSummary || '';
      }
    }
    // Preserve one caller-owned MediaStream across two-layer WebRTC reconnects
    // (livebridge v0.17.0 leaves caller-owned micStream tracks live on disconnect).
    if (
      !persistentMicStream ||
      persistentMicStream.getTracks().every((t) => t.readyState === 'ended')
    ) {
      persistentMicStream = await navigator.mediaDevices.getUserMedia({ audio: true });
    }
    await session.connect({
      transport: 'webrtc',
      endpoint: '/api/live/webrtc',
      webrtc: { micStream: persistentMicStream },
      initialPayload: {
        liveModel: 'gemini-live-duplex-1',
        voiceName: 'Puck',
      },
      duplex: {
        backchannel: 'LOW',
        interruption: 'HIGH',
        enableVisualHud: true,
        ...(seedSummary ? { silentSeedInput: seedSummary } : {}),
      },
    });
    hudChannel = session.createHudChannel();
    setStatus('webrtc: connected');
  }

  connectBtn.disabled = true;
  disconnectBtn.disabled = false;
  reconnectBtn.disabled = false;
  pollTimer = setInterval(() => void refreshOps(), 1200);
  await refreshOps(true);
}

async function disconnect({ preserveMic = false } = {}) {
  if (pollTimer) {
    clearInterval(pollTimer);
    pollTimer = null;
  }
  if (hudChannel) {
    hudChannel.stop();
    hudChannel = null;
  }
  if (session) {
    session.disconnect();
    session = null;
  }
  if (!preserveMic && persistentMicStream) {
    persistentMicStream.getTracks().forEach((t) => t.stop());
    persistentMicStream = null;
  }
  connectBtn.disabled = false;
  disconnectBtn.disabled = true;
  reconnectBtn.disabled = true;
  setStatus('idle');
}

connectBtn.addEventListener('click', () => connect(false));
disconnectBtn.addEventListener('click', () => disconnect({ preserveMic: false }));
reconnectBtn.addEventListener('click', async () => {
  setStatus('simulating 2.6 s drop...');
  await disconnect({ preserveMic: true });
  await new Promise((r) => setTimeout(r, 2600));
  await connect(true);
});
spawnBtn.addEventListener('click', async () => {
  await fetch('/api/ops/spawn', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ topic: 'billing' }),
  });
  await refreshOps(true);
});
resetBtn.addEventListener('click', async () => {
  seenCompleted = new Set();
  await fetch('/api/ops/reset', { method: 'POST' });
  await refreshOps(true);
});

document.addEventListener('visibilitychange', () => {
  if (!document.hidden && session) void refreshOps(true);
});

void refreshOps(true);
