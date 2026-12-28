// Copyright 2026 Google LLC
// SPDX-License-Identifier: Apache-2.0
//
// Served under strict CSP (script-src 'self'; worker-src 'self') with
// same-origin AudioWorklet (/pcm-processor.js) via browser.WorkletHandler().

import {
  LiveSession,
  LiveWebRTCTransport,
  VisualHudChannel,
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

let wsSession = null;
let rtcTransport = null;
let hudChannel = null;
let pollTimer = null;
let seenCompleted = new Set();
let transcriptItems = [];

function setStatus(text) {
  statusBadge.textContent = text;
}

function appendTranscript(type, text) {
  if (!text) return;
  transcriptItems.push({ type, text, isPartial: false });
  renderTranscript(transcriptItems);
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

async function refreshOps() {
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
      if (hudChannel && j.status === 'completed' && !seenCompleted.has(j.jobId)) {
        seenCompleted.add(j.jobId);
        hudChannel.sendCard({
          title: `${j.jobId} (${j.topic}) Ready`,
          body: j.summary || j.canary,
        });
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
  }
}

async function connect(seed = false) {
  await disconnect();
  const mode = transportSelect.value;
  setStatus('connecting...');

  if (mode === 'ws') {
    const wsURL = `${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}/ws/live${seed ? '?seed=1' : ''}`;
    wsSession = new LiveSession({
      mode: 'audio',
      workletUrl: '/pcm-processor.js',
    });
    wsSession.addEventListener('change', () => {
      setStatus(`ws: ${wsSession.status}`);
      renderTranscript(wsSession.transcript || []);
    });
    await wsSession.connect({ endpoint: wsURL });
  } else {
    let seedSummary = '';
    if (seed) {
      const res = await fetch('/api/ops');
      if (res.ok) {
        const data = await res.json();
        seedSummary = data.seedSummary || '';
      }
    }
    rtcTransport = new LiveWebRTCTransport({
      endpoint: '/api/live/webrtc',
      stopMicTracksOnDisconnect: false,
      onEvent: (ev) => {
        if (ev.event_type === 'output.transcript.delta' && ev.text) {
          appendTranscript(ev.source === 'user' ? 'user' : 'assistant', ev.text);
        }
      },
    });
    await rtcTransport.connect({
      model: 'gemini-live-duplex-1',
      backchannel: 'LOW',
      interruption: 'HIGH',
      silentSeedInput: seedSummary || undefined,
    });
    hudChannel = new VisualHudChannel(rtcTransport);
    setStatus('webrtc: connected');
  }

  connectBtn.disabled = true;
  disconnectBtn.disabled = false;
  reconnectBtn.disabled = false;
  pollTimer = setInterval(refreshOps, 1200);
  await refreshOps();
}

async function disconnect() {
  if (pollTimer) {
    clearInterval(pollTimer);
    pollTimer = null;
  }
  hudChannel = null;
  if (wsSession) {
    await wsSession.disconnect();
    wsSession = null;
  }
  if (rtcTransport) {
    await rtcTransport.disconnect();
    rtcTransport = null;
  }
  connectBtn.disabled = false;
  disconnectBtn.disabled = true;
  reconnectBtn.disabled = true;
  setStatus('idle');
}

connectBtn.addEventListener('click', () => connect(false));
disconnectBtn.addEventListener('click', () => disconnect());
reconnectBtn.addEventListener('click', async () => {
  setStatus('simulating 2.6 s drop...');
  await disconnect();
  await new Promise((r) => setTimeout(r, 2600));
  await connect(true);
});
spawnBtn.addEventListener('click', async () => {
  await fetch('/api/ops/spawn', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ topic: 'billing' }),
  });
  await refreshOps();
});
resetBtn.addEventListener('click', async () => {
  seenCompleted = new Set();
  await fetch('/api/ops/reset', { method: 'POST' });
  await refreshOps();
});

refreshOps();
