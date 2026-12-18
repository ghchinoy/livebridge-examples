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

export const EXPERIMENT_ARMS = [
  'control',
  'decisions-hud',
  'decisions-hud-context',
  'raw-camera',
  'decisions-tool',
] as const;

export type ExperimentArm = (typeof EXPERIMENT_ARMS)[number];

export const EXPRESSION_LABELS = [
  'calm_neutral',
  'engaged_upbeat',
  'puzzled_hesitant',
  'tense_frustrated',
  'fatigued_distracted',
] as const;

export type ExpressionLabel = (typeof EXPRESSION_LABELS)[number];

export interface HysteresisConfigPayload {
  minFaceProb?: number;
  minConfidence?: number;
  consecutiveK?: number;
  cooldownMs?: number;
}

export interface ExpressionRequest {
  sessionId: string;
  imageBase64: string;
  mimeType?: 'image/jpeg';
  recentTranscript?: string;
  config?: HysteresisConfigPayload;
}

export interface HudCuePayload {
  title: string;
  text: string;
  detail: string;
  urgent: boolean;
}

export interface TransitionPayload {
  activeState: ExpressionLabel | '';
  changed: boolean;
  shouldEmitHud: boolean;
  suppressedReason?: string;
  pendingCandidate?: ExpressionLabel;
  pendingStreak: number;
  hudCue?: HudCuePayload;
}

export interface ExpressionResponse {
  latencyMs: number;
  inputTokens: number;
  faceVisible: boolean;
  expression: ExpressionLabel;
  expressionConfidence: number;
  probabilities: Record<string, number>;
  engagement: number;
  needsPaceSlowdown: boolean;
  transition: TransitionPayload;
}

export interface ToneScoreRequest {
  cueDirective: string;
  assistantUtterances: string[];
}

export interface ToneScoreResponse {
  latencyMs: number;
  inputTokens: number;
  toneAlignmentScore: number;
  toneAlignmentConfidence: number;
  leakedStageDirection: boolean;
  probabilities: Record<string, number>;
}

export const TELEMETRY_EVENT_TYPES = [
  'session_start',
  'decision_sample',
  'hysteresis_transition',
  'hud_burst',
  'caption_turn',
  'usage_snapshot',
  'tone_score',
  'session_end',
] as const;

export type TelemetryEventType = (typeof TELEMETRY_EVENT_TYPES)[number];

export interface SessionStartPayload {
  fixtureMode?: boolean;
  hysteresis?: HysteresisConfigPayload;
  note?: string;
}

export interface DecisionSamplePayload {
  source?: 'camera' | 'fixture' | 'manual';
  stageId?: string;
  latencyMs: number;
  inputTokens: number;
  faceVisible: boolean;
  expression: ExpressionLabel;
  expressionConfidence: number;
  engagement: number;
  needsPaceSlowdown: boolean;
  activeState: ExpressionLabel | '';
  changed: boolean;
  shouldEmitHud: boolean;
  suppressedReason?: string;
  pendingCandidate?: ExpressionLabel;
  pendingStreak: number;
}

export interface HysteresisTransitionPayload {
  activeState: ExpressionLabel | '';
  changed: boolean;
  shouldEmitHud: boolean;
  suppressedReason?: string;
  pendingCandidate?: ExpressionLabel;
  pendingStreak: number;
  cueTitle?: string;
  urgent?: boolean;
}

export interface HudBurstPayload {
  title: string;
  text: string;
  detail: string;
  urgent: boolean;
  expression?: ExpressionLabel;
}

export interface CaptionTurnPayload {
  role: 'user' | 'model' | 'system';
  text: string;
  wordCount?: number;
  final?: boolean;
}

export interface UsageSnapshotPayload {
  inputTokens?: number;
  outputTokens?: number;
  totalTokens?: number;
  decisionsInputTokens?: number;
  audioInputTokens?: number;
  audioOutputTokens?: number;
  textInputTokens?: number;
  textOutputTokens?: number;
  [key: string]: number | string | boolean | undefined;
}

export interface ToneScorePayload {
  cueDirective: string;
  assistantUtterancesCount: number;
  latencyMs: number;
  inputTokens: number;
  toneAlignmentScore: number;
  toneAlignmentConfidence: number;
  leakedStageDirection: boolean;
}

export interface TelemetrySummary {
  totalSamples: number;
  p50LatencyMs: number;
  p95LatencyMs: number;
  decisionsInputTokens: number;
  firedTransitions: number;
  suppressedTransitions: number;
  avgWordsPerModelTurn: number;
  latestToneScore: number | null;
}

export interface SessionEndPayload {
  durationMs?: number;
  reason?: string;
  summary?: TelemetrySummary;
}

export interface TelemetryPayloadMap {
  session_start: SessionStartPayload;
  decision_sample: DecisionSamplePayload;
  hysteresis_transition: HysteresisTransitionPayload;
  hud_burst: HudBurstPayload;
  caption_turn: CaptionTurnPayload;
  usage_snapshot: UsageSnapshotPayload;
  tone_score: ToneScorePayload;
  session_end: SessionEndPayload;
}

export interface TelemetryEvent<T extends TelemetryEventType = TelemetryEventType> {
  seq: number;
  type: T;
  timestampMs: number;
  isoTime: string;
  elapsedMs: number;
  sessionId: string;
  arm: ExperimentArm;
  data: TelemetryPayloadMap[T];
}

export interface TelemetryRecorderOptions {
  sessionId?: string;
  arm?: ExperimentArm;
}

export interface DecisionSampleMeta {
  source?: 'camera' | 'fixture' | 'manual';
  stageId?: string;
}

const FORBIDDEN_MEDIA_KEYS = new Set([
  'imageBase64',
  'image',
  'dataUrl',
  'customDataUrl',
  'jpeg',
  'jpegBase64',
  'frame',
  'frameBase64',
  'rawFrame',
]);

const CSV_COLUMNS = [
  'seq',
  'isoTime',
  'timestampMs',
  'elapsedMs',
  'sessionId',
  'arm',
  'type',
  'latencyMs',
  'inputTokens',
  'faceVisible',
  'expression',
  'expressionConfidence',
  'engagement',
  'needsPaceSlowdown',
  'activeState',
  'changed',
  'shouldEmitHud',
  'suppressedReason',
  'pendingCandidate',
  'pendingStreak',
  'cueTitle',
  'urgent',
  'role',
  'wordCount',
  'toneAlignmentScore',
  'toneAlignmentConfidence',
  'leakedStageDirection',
  'text',
  'detail',
  'dataJson',
] as const;

function countWords(text: string): number {
  const trimmed = text.trim();
  if (!trimmed) {
    return 0;
  }
  return trimmed.split(/\s+/).length;
}

function round1(value: number): number {
  return Math.round(value * 10) / 10;
}

function percentile(sorted: readonly number[], p: number): number {
  if (sorted.length === 0) {
    return 0;
  }
  if (sorted.length === 1) {
    return round1(sorted[0]);
  }
  const rank = (p / 100) * (sorted.length - 1);
  const low = Math.floor(rank);
  const high = Math.ceil(rank);
  const weight = rank - low;
  const interpolated = sorted[low] + (sorted[high] - sorted[low]) * weight;
  return round1(interpolated);
}

function stripForbiddenKeys(value: unknown): unknown {
  if (value === null || typeof value !== 'object') {
    return value;
  }
  if (Array.isArray(value)) {
    return value.map(stripForbiddenKeys);
  }
  const out: Record<string, unknown> = {};
  for (const [key, entry] of Object.entries(value as Record<string, unknown>)) {
    if (FORBIDDEN_MEDIA_KEYS.has(key)) {
      continue;
    }
    out[key] = stripForbiddenKeys(entry);
  }
  return out;
}

function escapeCsvCell(value: unknown): string {
  if (value === undefined || value === null) {
    return '';
  }
  const str = String(value);
  if (str.includes('"') || str.includes(',') || str.includes('\r') || str.includes('\n')) {
    return `"${str.replace(/"/g, '""')}"`;
  }
  return str;
}

function sanitizeFilenameSegment(value: string): string {
  return value.replace(/[^a-zA-Z0-9_-]+/g, '-').replace(/^-+|-+$/g, '') || 'telemetry';
}

function formatFilenameStamp(date: Date): string {
  return date.toISOString().replace(/[:.]/g, '-');
}

function triggerDownload(filename: string, content: string, mimeType: string): void {
  if (typeof document === 'undefined' || typeof Blob === 'undefined' || typeof URL === 'undefined') {
    return;
  }
  const blob = new Blob([content], { type: mimeType });
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = filename;
  anchor.style.display = 'none';
  document.body.appendChild(anchor);
  anchor.click();
  document.body.removeChild(anchor);
  URL.revokeObjectURL(url);
}

/**
 * Records structured, frame-free experiment telemetry for Tone Director sessions
 * and exports line-delimited JSONL or RFC-4180 CSV.
 */
export class TelemetryRecorder {
  private events: TelemetryEvent[] = [];
  private sessionId: string;
  private arm: ExperimentArm;
  private startTimestampMs: number | null = null;
  private nextSeq = 1;

  constructor(options?: TelemetryRecorderOptions) {
    this.sessionId = options?.sessionId ?? '';
    this.arm = options?.arm ?? 'decisions-hud';
  }

  setContext(options: TelemetryRecorderOptions): void {
    if (options.sessionId !== undefined) {
      this.sessionId = options.sessionId;
    }
    if (options.arm !== undefined) {
      this.arm = options.arm;
    }
  }

  getSessionId(): string {
    return this.sessionId;
  }

  getArm(): ExperimentArm {
    return this.arm;
  }

  reset(options?: TelemetryRecorderOptions): void {
    this.events = [];
    this.startTimestampMs = null;
    this.nextSeq = 1;
    if (options?.sessionId !== undefined) {
      this.sessionId = options.sessionId;
    }
    if (options?.arm !== undefined) {
      this.arm = options.arm;
    }
  }

  getEvents(): readonly TelemetryEvent[] {
    return this.events;
  }

  record<T extends TelemetryEventType>(type: T, data: TelemetryPayloadMap[T]): TelemetryEvent<T> {
    const now = Date.now();
    if (this.startTimestampMs === null) {
      this.startTimestampMs = now;
    }

    const sanitized = stripForbiddenKeys(data) as TelemetryPayloadMap[T];
    if (type === 'caption_turn') {
      const caption = sanitized as CaptionTurnPayload;
      if (caption.wordCount === undefined) {
        caption.wordCount = countWords(caption.text);
      }
    }

    const event: TelemetryEvent<T> = {
      seq: this.nextSeq++,
      type,
      timestampMs: now,
      isoTime: new Date(now).toISOString(),
      elapsedMs: Math.max(0, now - this.startTimestampMs),
      sessionId: this.sessionId,
      arm: this.arm,
      data: sanitized,
    };

    this.events.push(event);
    return event;
  }

  /**
   * Logs an ExpressionResponse as a decision_sample and, when a transition
   * emits a HUD cue or is suppressed by hysteresis, also logs a
   * hysteresis_transition event (avoiding duplicate transition counting).
   */
  recordDecisionResponse(response: ExpressionResponse, meta?: DecisionSampleMeta): void {
    const t = response.transition;
    this.record('decision_sample', {
      source: meta?.source,
      stageId: meta?.stageId,
      latencyMs: response.latencyMs,
      inputTokens: response.inputTokens,
      faceVisible: response.faceVisible,
      expression: response.expression,
      expressionConfidence: response.expressionConfidence,
      engagement: response.engagement,
      needsPaceSlowdown: response.needsPaceSlowdown,
      activeState: t.activeState,
      changed: t.changed,
      shouldEmitHud: t.shouldEmitHud,
      suppressedReason: t.suppressedReason,
      pendingCandidate: t.pendingCandidate,
      pendingStreak: t.pendingStreak,
    });

    if (t.shouldEmitHud || Boolean(t.suppressedReason)) {
      this.record('hysteresis_transition', {
        activeState: t.activeState,
        changed: t.changed,
        shouldEmitHud: t.shouldEmitHud,
        suppressedReason: t.suppressedReason,
        pendingCandidate: t.pendingCandidate,
        pendingStreak: t.pendingStreak,
        cueTitle: t.hudCue?.title,
        urgent: t.hudCue?.urgent,
      });
    }
  }

  /**
   * Logs a ToneScoreResponse as a tone_score telemetry event.
   */
  recordToneScoreResponse(
    cueDirective: string,
    assistantUtterancesCount: number,
    response: ToneScoreResponse,
  ): void {
    this.record('tone_score', {
      cueDirective,
      assistantUtterancesCount,
      latencyMs: response.latencyMs,
      inputTokens: response.inputTokens,
      toneAlignmentScore: response.toneAlignmentScore,
      toneAlignmentConfidence: response.toneAlignmentConfidence,
      leakedStageDirection: response.leakedStageDirection,
    });
  }

  /**
   * Computes live summary metrics from recorded events.
   * decisionsInputTokens sums inputTokens across decision_sample and tone_score events.
   * firedTransitions and suppressedTransitions are counted from hysteresis_transition events.
   */
  getSummary(): TelemetrySummary {
    const latencies: number[] = [];
    let decisionsInputTokens = 0;
    let firedTransitions = 0;
    let suppressedTransitions = 0;
    let modelTurnCount = 0;
    let modelWordTotal = 0;
    let latestToneScore: number | null = null;

    for (const event of this.events) {
      switch (event.type) {
        case 'decision_sample': {
          const data = event.data as DecisionSamplePayload;
          latencies.push(data.latencyMs);
          decisionsInputTokens += data.inputTokens;
          break;
        }
        case 'hysteresis_transition': {
          const data = event.data as HysteresisTransitionPayload;
          if (data.shouldEmitHud) {
            firedTransitions += 1;
          }
          if (data.suppressedReason) {
            suppressedTransitions += 1;
          }
          break;
        }
        case 'caption_turn': {
          const data = event.data as CaptionTurnPayload;
          if (data.role === 'model' && data.final !== false) {
            modelTurnCount += 1;
            modelWordTotal += data.wordCount ?? countWords(data.text);
          }
          break;
        }
        case 'tone_score': {
          const data = event.data as ToneScorePayload;
          decisionsInputTokens += data.inputTokens;
          latestToneScore = data.toneAlignmentScore;
          break;
        }
        default:
          break;
      }
    }

    latencies.sort((a, b) => a - b);

    return {
      totalSamples: latencies.length,
      p50LatencyMs: percentile(latencies, 50),
      p95LatencyMs: percentile(latencies, 95),
      decisionsInputTokens,
      firedTransitions,
      suppressedTransitions,
      avgWordsPerModelTurn: modelTurnCount > 0 ? round1(modelWordTotal / modelTurnCount) : 0,
      latestToneScore,
    };
  }

  toJsonl(): string {
    if (this.events.length === 0) {
      return '';
    }
    return `${this.events.map((event) => JSON.stringify(event)).join('\n')}\n`;
  }

  toCsv(): string {
    const header = CSV_COLUMNS.join(',');
    const lines: string[] = [header];

    for (const event of this.events) {
      const d = event.data as Record<string, unknown>;
      const row: Record<(typeof CSV_COLUMNS)[number], unknown> = {
        seq: event.seq,
        isoTime: event.isoTime,
        timestampMs: event.timestampMs,
        elapsedMs: event.elapsedMs,
        sessionId: event.sessionId,
        arm: event.arm,
        type: event.type,
        latencyMs: d.latencyMs,
        inputTokens: d.inputTokens,
        faceVisible: d.faceVisible,
        expression: d.expression,
        expressionConfidence: d.expressionConfidence,
        engagement: d.engagement,
        needsPaceSlowdown: d.needsPaceSlowdown,
        activeState: d.activeState,
        changed: d.changed,
        shouldEmitHud: d.shouldEmitHud,
        suppressedReason: d.suppressedReason,
        pendingCandidate: d.pendingCandidate,
        pendingStreak: d.pendingStreak,
        cueTitle: d.cueTitle ?? d.title,
        urgent: d.urgent,
        role: d.role,
        wordCount: d.wordCount,
        toneAlignmentScore: d.toneAlignmentScore,
        toneAlignmentConfidence: d.toneAlignmentConfidence,
        leakedStageDirection: d.leakedStageDirection,
        text: d.text ?? d.note ?? d.reason ?? d.cueDirective,
        detail: d.detail,
        dataJson: JSON.stringify(event.data),
      };
      lines.push(CSV_COLUMNS.map((col) => escapeCsvCell(row[col])).join(','));
    }

    return `${lines.join('\r\n')}\r\n`;
  }

  downloadJsonl(filenamePrefix = 'tone-director-telemetry'): string {
    const filename = `${sanitizeFilenameSegment(filenamePrefix)}-${sanitizeFilenameSegment(this.arm)}-${formatFilenameStamp(new Date())}.jsonl`;
    triggerDownload(filename, this.toJsonl(), 'application/x-ndjson;charset=utf-8');
    return filename;
  }

  downloadCsv(filenamePrefix = 'tone-director-telemetry'): string {
    const filename = `${sanitizeFilenameSegment(filenamePrefix)}-${sanitizeFilenameSegment(this.arm)}-${formatFilenameStamp(new Date())}.csv`;
    triggerDownload(filename, this.toCsv(), 'text/csv;charset=utf-8');
    return filename;
  }
}
