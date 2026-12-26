// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

import {
  LiveSession,
  WebmcpCallEvent,
  WebmcpToolError,
  WebmcpToolHost,
  syncTranscriptLog,
} from '@ghchinoy/livebridge';
import '@ghchinoy/lustrous-lit/fonts.css';
import '@ghchinoy/lustrous-lit/theme.css';
import '@ghchinoy/lustrous-lit/components/lustrous-badge';
import type { LustrousBadge } from '@ghchinoy/lustrous-lit/components/lustrous-badge';
import '@ghchinoy/lustrous-lit/components/lustrous-banner';
import type { LustrousBanner } from '@ghchinoy/lustrous-lit/components/lustrous-banner';
import '@ghchinoy/lustrous-lit/components/lustrous-box';
import '@ghchinoy/lustrous-lit/components/lustrous-button';
import type { LustrousButton } from '@ghchinoy/lustrous-lit/components/lustrous-button';
import '@ghchinoy/lustrous-lit/components/lustrous-flex';
import '@ghchinoy/lustrous-lit/components/lustrous-scrollable-box';
import type { LustrousScrollableBox } from '@ghchinoy/lustrous-lit/components/lustrous-scrollable-box';
import '@ghchinoy/lustrous-lit/components/lustrous-segmented-control';
import type { LustrousSegmentedControl } from '@ghchinoy/lustrous-lit/components/lustrous-segmented-control';
import '@ghchinoy/lustrous-lit/components/lustrous-text';
import '@ghchinoy/lustrous-lit/components/lustrous-text-input';
import type { LustrousTextInput } from '@ghchinoy/lustrous-lit/components/lustrous-text-input';
import '@ghchinoy/lustrous-lit/components/lustrous-togglable-button';
import type { LustrousTogglableButton } from '@ghchinoy/lustrous-lit/components/lustrous-togglable-button';
import {
  darkColors,
  lightColors,
  readLustrousThemePreference,
  resolveLustrousTheme,
  setLustrousTheme,
  type LustrousChangeEvent,
  type LustrousThemePreference,
} from '@ghchinoy/lustrous-lit/theme';
import {
  createSpectrumController,
  type SpectrumController,
} from './spectrum';

// ── 1. Livebridge WebMCP Host, Session & Canvas Wiring ──────────────────────

interface DiagramNode {
  id: string;
  label: string;
  x: number;
  y: number;
  highlighted: boolean;
}

interface DiagramEdge {
  from: string;
  to: string;
  label: string;
}

type Point = { x: number; y: number };

const $ = <T extends HTMLElement>(id: string): T =>
  document.getElementById(id) as T;

const board = $<HTMLCanvasElement>('board');
const boardCtx = board.getContext('2d')!;
const spectrum = $<HTMLCanvasElement>('spectrum');
const specCtx = spectrum.getContext('2d')!;

const nodes = new Map<string, DiagramNode>();
const edges: DiagramEdge[] = [];
const strokes: Point[][] = [];
let activeStroke: Point[] | null = null;
let revision = 0;

function resolvePalette() {
  const isDark = resolveLustrousTheme(document.documentElement) === 'dark';
  const c = isDark ? darkColors : lightColors;
  return {
    surfaceDim: c['surface-dim'] ?? (isDark ? '#0d131f' : '#f1f5f9'),
    surfaceBright: c['surface-bright'] ?? (isDark ? '#1f2937' : '#ffffff'),
    outlineVariant: c['outline-variant'] ?? (isDark ? '#334155' : '#cbd5e1'),
    outline: c.outline ?? (isDark ? '#8496ae' : '#64748b'),
    onSurfaceVariant:
      c['on-surface-variant'] ?? (isDark ? '#9aa9be' : '#475569'),
    onSurface: c['on-surface'] ?? (isDark ? '#f1f5f9' : '#0f172a'),
    warning: c.warning ?? (isDark ? '#fbbf24' : '#b45309'),
    accent: c.accent ?? (isDark ? '#60a5fa' : '#1d4ed8'),
    tertiary: c.tertiary ?? (isDark ? '#5eead4' : '#0f766e'),
  };
}

type Palette = ReturnType<typeof resolvePalette>;
let cachedPalette: Palette | null = null;

function activePalette(): Palette {
  return (cachedPalette ??= resolvePalette());
}

function refreshPalette(): Palette {
  cachedPalette = resolvePalette();
  return cachedPalette;
}

function boundedText(
  value: unknown,
  field: string,
  maxChars: number,
  required = true,
): string {
  const s = typeof value === 'string' ? value.trim() : '';
  if (!s) {
    if (required) throw new WebmcpToolError(`${field} is required.`);
    return '';
  }
  if ([...s].length > maxChars) {
    throw new WebmcpToolError(
      `${field} must be ${maxChars} characters or fewer.`,
    );
  }
  return s;
}

function renderBoard(): void {
  const c = activePalette();
  boardCtx.fillStyle = c.surfaceDim;
  boardCtx.fillRect(0, 0, board.width, board.height);

  // Subtle grid
  boardCtx.strokeStyle = c.outlineVariant;
  boardCtx.lineWidth = 0.6;
  for (let x = 32; x < board.width; x += 32) {
    boardCtx.beginPath();
    boardCtx.moveTo(x, 0);
    boardCtx.lineTo(x, board.height);
    boardCtx.stroke();
  }
  for (let y = 32; y < board.height; y += 32) {
    boardCtx.beginPath();
    boardCtx.moveTo(0, y);
    boardCtx.lineTo(board.width, y);
    boardCtx.stroke();
  }

  // Edges
  for (const edge of edges) {
    const a = nodes.get(edge.from);
    const b = nodes.get(edge.to);
    if (!a || !b) continue;
    boardCtx.strokeStyle = c.outline;
    boardCtx.lineWidth = 2;
    boardCtx.beginPath();
    boardCtx.moveTo(a.x, a.y);
    boardCtx.lineTo(b.x, b.y);
    boardCtx.stroke();
    if (edge.label) {
      boardCtx.fillStyle = c.onSurfaceVariant;
      boardCtx.font = '11px ui-monospace, monospace';
      boardCtx.textAlign = 'center';
      boardCtx.fillText(edge.label, (a.x + b.x) / 2, (a.y + b.y) / 2 - 6);
    }
  }

  // Nodes
  for (const node of nodes.values()) {
    boardCtx.fillStyle = c.surfaceBright;
    boardCtx.strokeStyle = node.highlighted ? c.warning : c.accent;
    boardCtx.lineWidth = node.highlighted ? 3 : 2;
    boardCtx.beginPath();
    boardCtx.roundRect(node.x - 68, node.y - 26, 136, 52, 10);
    boardCtx.fill();
    boardCtx.stroke();

    boardCtx.fillStyle = c.onSurface;
    boardCtx.font = '600 13px ui-sans-serif, system-ui, sans-serif';
    boardCtx.textAlign = 'center';
    boardCtx.fillText(node.label, node.x, node.y + 4);
  }

  // User freehand ink strokes
  boardCtx.strokeStyle = c.tertiary;
  boardCtx.lineWidth = 2.5;
  boardCtx.lineCap = 'round';
  for (const stroke of strokes) {
    if (stroke.length < 2) continue;
    boardCtx.beginPath();
    boardCtx.moveTo(stroke[0].x, stroke[0].y);
    for (let i = 1; i < stroke.length; i++) {
      boardCtx.lineTo(stroke[i].x, stroke[i].y);
    }
    boardCtx.stroke();
  }
}

let boardRafId: number | null = null;
function scheduleBoardRender(): void {
  if (boardRafId !== null) return;
  boardRafId = requestAnimationFrame(() => {
    boardRafId = null;
    renderBoard();
  });
}

function renderBoardAndSnapshot(): string {
  if (boardRafId !== null) {
    cancelAnimationFrame(boardRafId);
    boardRafId = null;
  }
  renderBoard();
  return board.toDataURL('image/jpeg', 0.82);
}

const toolHost = new WebmcpToolHost();
const toolsReady = toolHost.register([
  {
    name: 'get_board',
    title: 'Inspect whiteboard state',
    description:
      'Read the current whiteboard state (monotonic revision, canvas size, node IDs/labels/coordinates, edges, and freehand stroke count) without mutating the board.',
    inputSchema: { type: 'object', properties: {} },
    outputSchema: {
      type: 'object',
      properties: {
        revision: { type: 'number', description: 'Monotonic board revision counter.' },
        canvas: {
          type: 'object',
          description: 'Canvas dimensions in pixels.',
          properties: {
            width: { type: 'number', description: 'Canvas width in pixels.' },
            height: { type: 'number', description: 'Canvas height in pixels.' },
          },
          required: ['width', 'height'],
        },
        nodes: {
          type: 'array',
          description: 'Current diagram nodes placed on the whiteboard.',
          items: {
            type: 'object',
            properties: {
              id: { type: 'string', description: 'Unique node identifier.' },
              label: { type: 'string', description: 'Displayed node title.' },
              x: { type: 'number', description: 'Node center X coordinate.' },
              y: { type: 'number', description: 'Node center Y coordinate.' },
              highlighted: { type: 'boolean', description: 'Whether the node is highlighted.' },
            },
            required: ['id', 'label', 'x', 'y', 'highlighted'],
          },
        },
        edges: {
          type: 'array',
          description: 'Directed connectors between diagram nodes.',
          items: {
            type: 'object',
            properties: {
              from: { type: 'string', description: 'Source node ID.' },
              to: { type: 'string', description: 'Target node ID.' },
              label: { type: 'string', description: 'Optional connector label.' },
            },
            required: ['from', 'to', 'label'],
          },
        },
        strokeCount: { type: 'number', description: 'Number of user freehand strokes on the board.' },
      },
      required: ['revision', 'canvas', 'nodes', 'edges', 'strokeCount'],
    },
    readOnly: true,
    untrusted: true,
    execute: async () => ({
      result: {
        revision,
        canvas: { width: board.width, height: board.height },
        nodes: [...nodes.values()].map(({ id, label, x, y, highlighted }) => ({
          id,
          label,
          x,
          y,
          highlighted,
        })),
        edges: edges.map(({ from, to, label }) => ({ from, to, label })),
        strokeCount: strokes.length,
      },
    }),
  },
  {
    name: 'add_node',
    title: 'Add or update diagram node',
    description:
      'Place or update a labeled architecture node on the 640x400 canvas.',
    inputSchema: {
      type: 'object',
      properties: {
        id: { type: 'string', description: 'Short identifier (e.g. api_gw)' },
        label: { type: 'string', description: 'Display title' },
        x: { type: 'number', description: 'X coordinate in 80..560' },
        y: { type: 'number', description: 'Y coordinate in 50..350' },
      },
      required: ['id', 'label', 'x', 'y'],
    },
    outputSchema: {
      type: 'object',
      properties: {
        status: { type: 'string', description: 'Result status ("added").' },
        id: { type: 'string', description: 'Added or updated node ID.' },
        x: { type: 'number', description: 'Clamped node X coordinate.' },
        y: { type: 'number', description: 'Clamped node Y coordinate.' },
        totalNodes: { type: 'number', description: 'Total nodes currently on the board.' },
        revision: { type: 'number', description: 'Updated monotonic board revision.' },
      },
      required: ['status', 'id', 'x', 'y', 'totalNodes', 'revision'],
    },
    untrusted: true,
    execute: async (args) => {
      const id = boundedText(args.id, 'id', 64);
      const label = boundedText(args.label, 'label', 120);
      const rawX = Number(args.x);
      const rawY = Number(args.y);
      const x = Math.max(
        75,
        Math.min(565, Number.isFinite(rawX) ? Math.round(rawX) : 320),
      );
      const y = Math.max(
        40,
        Math.min(360, Number.isFinite(rawY) ? Math.round(rawY) : 200),
      );
      nodes.set(id, { id, label, x, y, highlighted: false });
      revision++;
      return {
        result: { status: 'added', id, x, y, totalNodes: nodes.size, revision },
        imageDataUrl: renderBoardAndSnapshot(),
      };
    },
  },
  {
    name: 'connect_nodes',
    title: 'Connect diagram nodes',
    description: 'Draw or update a labeled connector between two node IDs.',
    inputSchema: {
      type: 'object',
      properties: {
        from: { type: 'string', description: 'Source node ID already on the board.' },
        to: { type: 'string', description: 'Target node ID already on the board.' },
        label: { type: 'string', description: 'Optional protocol or data-flow label for the connector.' },
      },
      required: ['from', 'to'],
    },
    outputSchema: {
      type: 'object',
      properties: {
        status: { type: 'string', description: 'Result status ("connected").' },
        from: { type: 'string', description: 'Source node ID.' },
        to: { type: 'string', description: 'Target node ID.' },
        totalEdges: { type: 'number', description: 'Total connectors currently on the board.' },
        revision: { type: 'number', description: 'Updated monotonic board revision.' },
      },
      required: ['status', 'from', 'to', 'totalEdges', 'revision'],
    },
    untrusted: true,
    execute: async (args) => {
      const from = boundedText(args.from, 'from', 64);
      const to = boundedText(args.to, 'to', 64);
      const label = boundedText(args.label, 'label', 80, false);
      if (!nodes.has(from) || !nodes.has(to)) {
        throw new WebmcpToolError(
          `Unknown node endpoint (${from} -> ${to}). Call get_board to list node IDs.`,
        );
      }
      const existing = edges.find((e) => e.from === from && e.to === to);
      if (existing) {
        existing.label = label;
      } else {
        edges.push({ from, to, label });
      }
      revision++;
      return {
        result: {
          status: 'connected',
          from,
          to,
          totalEdges: edges.length,
          revision,
        },
        imageDataUrl: renderBoardAndSnapshot(),
      };
    },
  },
  {
    name: 'highlight_node',
    title: 'Highlight diagram node',
    description: 'Highlight an existing node ID in amber while discussing it.',
    inputSchema: {
      type: 'object',
      properties: {
        id: { type: 'string', description: 'Node ID to highlight on the canvas.' },
      },
      required: ['id'],
    },
    outputSchema: {
      type: 'object',
      properties: {
        highlighted: { type: 'string', description: 'Highlighted node ID.' },
        revision: { type: 'number', description: 'Updated monotonic board revision.' },
      },
      required: ['highlighted', 'revision'],
    },
    execute: async (args) => {
      const id = boundedText(args.id, 'id', 64);
      if (!nodes.has(id)) {
        throw new WebmcpToolError(
          `Unknown node "${id}". Call get_board to list node IDs.`,
        );
      }
      for (const n of nodes.values()) {
        n.highlighted = n.id === id;
      }
      revision++;
      return {
        result: { highlighted: id, revision },
        imageDataUrl: renderBoardAndSnapshot(),
      };
    },
  },
  {
    name: 'clear_board',
    title: 'Clear whiteboard',
    description:
      'Clear all nodes, edges, and freehand strokes from the board. Confirm with the user before calling.',
    inputSchema: { type: 'object', properties: {} },
    outputSchema: {
      type: 'object',
      properties: {
        cleared: { type: 'boolean', description: 'True when the board was cleared.' },
        revision: { type: 'number', description: 'Updated monotonic board revision.' },
      },
      required: ['cleared', 'revision'],
    },
    consequential: true,
    execute: async () => {
      nodes.clear();
      edges.length = 0;
      strokes.length = 0;
      revision++;
      return {
        result: { cleared: true, revision },
        imageDataUrl: renderBoardAndSnapshot(),
      };
    },
  },
]);
toolHost.waitForToolsUntil(toolsReady);
let spectrumController: SpectrumController | null = null;
window.addEventListener('pagehide', () => {
  spectrumController?.stop();
  toolHost.unregisterAll();
});
await toolsReady;

const session = new LiveSession({ mode: 'audio', toolHost });

// Keep any active voice session visually synchronized if an external WebMCP
// agent (e.g. Chrome DevTools / browser agent) mutates the board directly.
toolHost.addEventListener('call', (ev) => {
  const call = ev as WebmcpCallEvent;
  if (call.caller !== 'external') return;
  $('timing').textContent =
    `External WebMCP tool: ${call.name} (${call.ms}ms · rev ${revision})`;
  if (session.isConnected && call.imageDataUrl) {
    const b64 = call.imageDataUrl.split(',')[1];
    if (b64) session.socket.sendVideoFrame(b64);
  }
});

// Freehand pointer drawing -> bumps revision and sends live JPEG frame on pointerup!
function canvasCoords(e: PointerEvent): Point {
  const rect = board.getBoundingClientRect();
  return {
    x: ((e.clientX - rect.left) / rect.width) * board.width,
    y: ((e.clientY - rect.top) / rect.height) * board.height,
  };
}

board.addEventListener('pointerdown', (e) => {
  board.setPointerCapture(e.pointerId);
  activeStroke = [canvasCoords(e)];
  strokes.push(activeStroke);
  scheduleBoardRender();
});

board.addEventListener('pointermove', (e) => {
  if (!activeStroke) return;
  activeStroke.push(canvasCoords(e));
  scheduleBoardRender();
});

board.addEventListener('pointerup', () => {
  if (!activeStroke) return;
  activeStroke = null;
  revision++;
  const dataUrl = renderBoardAndSnapshot();
  if (session.isConnected) {
    const b64 = dataUrl.split(',')[1];
    if (b64) session.sendVideoFrame(b64);
  }
});

// Playback-gated Audio-Reactive AnalyserNode spectrum loop (keeps animating when muted!)
spectrumController = createSpectrumController({
  canvas: spectrum,
  ctx: specCtx,
  getPalette: activePalette,
  getAnalyser: () => session.pcmPlayer.analyser,
  isPlaying: () => session.pcmPlayer.isPlaying,
  isMuted: () => session.isMuted,
});
document.addEventListener('visibilitychange', () =>
  spectrumController?.onVisibilityChange(),
);

// ── 2. Lustrous UI Presentation ─────────────────────────────────────────────

const THEME_STORAGE_KEY = 'livebridge.whiteboard-architect.theme';
const initialTheme = readLustrousThemePreference(THEME_STORAGE_KEY, 'system');
setLustrousTheme(initialTheme, { storageKey: THEME_STORAGE_KEY });
refreshPalette();

const themeToggle = $<LustrousSegmentedControl>('theme-toggle');
themeToggle.options = [
  { value: 'system', label: 'System', icon: 'modeAuto' },
  { value: 'light', label: 'Light', icon: 'lightMode' },
  { value: 'dark', label: 'Dark', icon: 'darkMode' },
];
themeToggle.value = initialTheme;
themeToggle.addEventListener('lustrous-change', (ev) => {
  const pref = ((ev as LustrousChangeEvent).detail.value ??
    'system') as LustrousThemePreference;
  setLustrousTheme(pref, { storageKey: THEME_STORAGE_KEY });
  refreshPalette();
  renderBoard();
  spectrumController?.onThemeChange();
});

window
  .matchMedia('(prefers-color-scheme: dark)')
  .addEventListener('change', () => {
    refreshPalette();
    renderBoard();
    spectrumController?.onThemeChange();
  });

renderBoard();
spectrumController.paintIdle();

const statusBadge = $<LustrousBadge>('status');
const warningBanner = $<LustrousBanner>('warning-banner');
const startBtn = $<LustrousButton>('start-btn');
const micBtn = $<LustrousTogglableButton>('mic-btn');
const muteBtn = $<LustrousTogglableButton>('mute-btn');
const endBtn = $<LustrousButton>('end-btn');
const sendBtn = $<LustrousButton>('send-btn');
const promptInput = $<LustrousTextInput>('prompt-input');
const transcriptBox = $<LustrousScrollableBox>('transcript-box');
const transcriptList = $('transcript');

session.addEventListener('change', () => {
  const active = session.isConnected && !session.isTerminating;
  statusBadge.textContent = session.status;
  statusBadge.tone = active
    ? 'positive'
    : session.isTerminating
      ? 'warning'
      : 'default';

  warningBanner.hidden = !session.lastWarning;
  warningBanner.description = session.lastWarning;

  startBtn.disabled =
    session.isConnecting || session.isConnected || session.isTerminating;
  micBtn.disabled = !active;
  micBtn.selected = session.isRecording;
  micBtn.icon = session.isRecording ? 'mic' : 'micOff';
  micBtn.textContent = 'Microphone';

  muteBtn.disabled = !active;
  muteBtn.selected = session.isMuted;
  muteBtn.icon = session.isMuted ? 'volumeOff' : 'volumeUp';
  muteBtn.textContent = 'Mute Speaker';

  endBtn.disabled = !active;
  sendBtn.disabled = !active;
  promptInput.disabled = !active;

  syncTranscriptLog(transcriptList, session.transcript, {
    focusable: false,
    scrollContainer: transcriptBox.scrollElement,
    renderItem: (t, ctx) => {
      const box = document.createElement('lustrous-box');
      box.className = `turn ${t.type}`;
      box.setAttribute('padding', 's');
      box.setAttribute('padding-inline', 'm');
      box.setAttribute('border-radius', 'm');
      box.setAttribute(
        'background',
        t.type === 'user'
          ? 'user-bubble'
          : t.type === 'tool'
            ? 'code'
            : 'surface-container',
      );
      if (t.type === 'tool') box.setAttribute('border', '');
      const speaker = document.createElement('lustrous-text');
      speaker.className = 'turn-speaker';
      speaker.setAttribute('variant', 'body-small');
      speaker.setAttribute('muted', '');
      speaker.textContent = ctx.speakerLabel;
      const text = document.createElement('lustrous-text');
      text.setAttribute('variant', t.type === 'tool' ? 'code' : 'body-medium');
      text.textContent = ctx.text;
      box.append(speaker, text);
      return { element: box, textElement: text };
    },
  });

  spectrumController?.syncPlayback();
});

startBtn.addEventListener('click', () => {
  session.clearWarning();
  void session.connect({
    endpoint: '/ws/live',
    advertisePageTools: true,
    onCustomMessage: (msg) => {
      if (msg.type === 'tool_timing') {
        $('timing').textContent =
          `Last WebMCP tool: ${String(msg.name)} (${String(msg.execMs)}ms canvas / ${String(msg.roundTripMs)}ms RTT · rev ${revision})`;
      }
    },
  });
});

micBtn.addEventListener('lustrous-change', (e) => {
  e.preventDefault();
  void session.toggleMic();
});
muteBtn.addEventListener('lustrous-change', (e) => {
  e.preventDefault();
  session.toggleMute();
});
endBtn.addEventListener('click', () => session.terminate());
$('clear-btn').addEventListener('click', () => {
  nodes.clear();
  edges.length = 0;
  strokes.length = 0;
  revision++;
  renderBoard();
});

function submitPrompt(): void {
  if (session.sendText(promptInput.value)) {
    promptInput.value = '';
  }
}

sendBtn.addEventListener('click', submitPrompt);
promptInput.addEventListener('keydown', (e) => {
  if (e.key === 'Enter') {
    e.preventDefault();
    submitPrompt();
  }
});
