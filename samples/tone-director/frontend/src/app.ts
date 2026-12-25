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
  DUPLEX_MODEL,
  DUPLEX_PRESETS,
  VisionCapture,
  VisualHudChannel,
  type DuplexPresetName,
  type HudCue,
  type PrebuiltVoiceName,
  type WebRTCUsageStats,
} from '@ghchinoy/livebridge';
import { LiveSessionController } from '@ghchinoy/livebridge/lit';
import { css, html, nothing } from 'lit';
import '@ghchinoy/lustrous-lit/fonts.css';
import '@ghchinoy/lustrous-lit/theme.css';
import '@ghchinoy/lustrous-lit/components/lustrous-badge';
import type { LustrousBadgeTone } from '@ghchinoy/lustrous-lit/components/lustrous-badge';
import '@ghchinoy/lustrous-lit/components/lustrous-banner';
import '@ghchinoy/lustrous-lit/components/lustrous-box';
import '@ghchinoy/lustrous-lit/components/lustrous-button';
import '@ghchinoy/lustrous-lit/components/lustrous-flex';
import '@ghchinoy/lustrous-lit/components/lustrous-icon';
import '@ghchinoy/lustrous-lit/components/lustrous-scrollable-box';
import type { LustrousScrollableBox } from '@ghchinoy/lustrous-lit/components/lustrous-scrollable-box';
import '@ghchinoy/lustrous-lit/components/lustrous-segmented-control';
import type { LustrousSegmentOption } from '@ghchinoy/lustrous-lit/components/lustrous-segmented-control';
import '@ghchinoy/lustrous-lit/components/lustrous-select';
import type { LustrousSelectOption } from '@ghchinoy/lustrous-lit/components/lustrous-select';
import '@ghchinoy/lustrous-lit/components/lustrous-text';
import '@ghchinoy/lustrous-lit/components/lustrous-togglable-button';
import {
  LustrousElement,
  lustrousBase,
  readLustrousThemePreference,
  setLustrousTheme,
  type LustrousChangeEvent,
  type LustrousThemePreference,
} from '@ghchinoy/lustrous-lit/theme';
import {
  EXPRESSION_LABELS,
  TelemetryRecorder,
  type ExperimentArm,
  type ExpressionLabel,
  type ExpressionRequest,
  type ExpressionResponse,
  type HudCuePayload,
  type HysteresisConfigPayload,
  type ToneScoreRequest,
  type ToneScoreResponse,
} from './experiment';
import { FixtureDeckRunner, type FixtureFrame } from './fixture-deck';

type InputSourceMode = 'fixture' | 'camera';

const THEME_STORAGE_KEY = 'livebridge.tone-director.theme';
const FACE_VISIBLE_THRESHOLD = 0.75;

const ARM_OPTIONS: readonly LustrousSelectOption[] = [
  { value: 'decisions-hud', label: 'Decisions 2 -> Visual HUD (Audio-Only)' },
  {
    value: 'decisions-hud-context',
    label: 'Decisions 2 + Transcript -> Visual HUD',
  },
  { value: 'decisions-tool', label: 'Decisions 2 -> Tool Pull (get_listener_state)' },
  { value: 'raw-camera', label: 'Raw 1 FPS Camera -> Duplex Video' },
  { value: 'control', label: 'Control (Audio-Only Baseline)' },
];

const PRESET_OPTIONS: readonly LustrousSelectOption[] = [
  { value: 'responsiveAssistant', label: 'Responsive Assistant (BC=LOW, INT=HIGH)' },
  { value: 'storyteller', label: 'Storyteller (BC=HIGH, INT=LOW)' },
  { value: 'quietListener', label: 'Quiet Listener (BC=LOW, INT=LOW)' },
  { value: 'collaborativePair', label: 'Collaborative Pair (BC=HIGH, INT=HIGH)' },
];

const VOICE_OPTIONS: readonly LustrousSelectOption[] = (
  ['Puck', 'Kore', 'Charon', 'Aoede', 'Fenrir', 'Zephyr'] as const satisfies readonly PrebuiltVoiceName[]
).map((voice) => ({ value: voice, label: voice }));

const SOURCE_OPTIONS: readonly LustrousSegmentOption[] = [
  { value: 'fixture', label: 'Fixture Deck', icon: 'photoLibrary' },
  { value: 'camera', label: 'Live Webcam', icon: 'photoCamera' },
];

const THEME_OPTIONS: readonly LustrousSegmentOption[] = [
  { value: 'system', label: 'System', icon: 'modeAuto' },
  { value: 'light', label: 'Light', icon: 'lightMode' },
  { value: 'dark', label: 'Dark', icon: 'darkMode' },
];

const EXPRESSION_DISPLAY: Readonly<Record<ExpressionLabel, string>> = {
  calm_neutral: 'Calm / Neutral',
  engaged_upbeat: 'Engaged / Upbeat',
  puzzled_hesitant: 'Puzzled / Hesitant',
  tense_frustrated: 'Tense / Frustrated',
  fatigued_distracted: 'Fatigued / Distracted',
};

function createSessionId(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return `td-${crypto.randomUUID().slice(0, 8)}`;
  }
  return `td-${Date.now().toString(36)}`;
}

export class ToneDirectorApp extends LustrousElement {
  // ── 1. Livebridge Session, Media & Tool Wiring ────────────────────────────

  private readonly live = new LiveSessionController(this, {
    mode: 'audio',
    onStateChange: () => this.syncCaptionTelemetry(),
    onRmsLevel: (rms) => this.updateMicLevelBar(rms),
    onWarning: (message) => {
      this.localError = message;
      this.requestUpdate();
    },
  });

  private hudChannel: VisualHudChannel | null = null;
  private readonly hudPreviewChannel = new VisualHudChannel(() => true);
  private localVision: VisionCapture | null = null;
  private readonly fixtureDeck = new FixtureDeckRunner();
  private readonly telemetry = new TelemetryRecorder({ arm: 'decisions-hud' });

  private sessionId = createSessionId();
  private selectedArm: ExperimentArm = 'decisions-hud';
  private selectedPreset: DuplexPresetName = 'responsiveAssistant';
  private selectedVoice: PrebuiltVoiceName = 'Puck';
  private inputSource: InputSourceMode = 'fixture';

  private samplingIntervalSec = 3;
  private minConfidence = 0.7;
  private consecutiveK = 2;
  private cooldownSec = 10;

  private micRms = 0;
  private lastPaintedMicBar = -1;
  private sessionStartedAtMs: number | null = null;
  private recordedCaptionCount = 0;
  private sampleGeneration = 0;
  private expressionInFlight = false;
  private scoringInFlight = false;
  private localError = '';

  private latestExpression: ExpressionResponse | null = null;
  private lastHudCue: HudCuePayload | null = null;
  private lastHudPreviewUrl = '';
  private lastCueFiredAtMs = 0;
  private latestToneScore: ToneScoreResponse | null = null;
  private latestUsage: WebRTCUsageStats | null = null;

  private buildHysteresisConfig(): HysteresisConfigPayload {
    return {
      minFaceProb: FACE_VISIBLE_THRESHOLD,
      minConfidence: this.minConfidence,
      consecutiveK: this.consecutiveK,
      // Negative cooldownMs explicitly disables cooldown on Go HysteresisConfig.Normalize().
      cooldownMs: this.cooldownSec === 0 ? -1 : Math.round(this.cooldownSec * 1000),
    };
  }

  private armInstructionOverride(): string | undefined {
    switch (this.selectedArm) {
      case 'decisions-tool':
        return (
          'You are a warm, natural full-duplex voice collaborator. Call get_listener_state ' +
          `with sessionId "${this.sessionId}" periodically to check the listener's conditioned tone ` +
          'and adapt your pace and warmth smoothly without ever mentioning tools, sensors, or mood detection.'
        );
      case 'control':
        return 'You are a concise, natural full-duplex voice collaborator.';
      case 'raw-camera':
        return (
          'You are a concise, natural full-duplex voice collaborator. Subtly adapt your pacing ' +
          'and warmth to the listener without explicitly mentioning their camera or facial expression.'
        );
      default:
        // decisions-hud / decisions-hud-context use the Go server's HUD stage-direction default.
        return undefined;
    }
  }

  /**
   * Updates the microphone level bar directly in the DOM so 20 Hz RMS callbacks
   * never trigger full four-panel Lit re-renders (or run while muted).
   */
  private updateMicLevelBar(rms: number): void {
    const effective = this.live.isRecording ? rms : 0;
    this.micRms = effective;
    const scaled = Math.round(Math.min(1, effective * 2.5) * 100) / 100;
    if (scaled === this.lastPaintedMicBar) {
      return;
    }
    this.lastPaintedMicBar = scaled;
    const bar = this.renderRoot.querySelector<HTMLProgressElement>('#mic-level-bar');
    if (bar) {
      bar.value = scaled;
    }
  }

  private async startDuplexSession(): Promise<void> {
    this.localError = '';
    this.live.clearWarning();
    this.stopVisualHud();

    const preset = DUPLEX_PRESETS[this.selectedPreset];
    const systemInstruction = this.armInstructionOverride();
    const initialPayload: Record<string, unknown> = {
      liveModel: DUPLEX_MODEL,
      voiceName: this.selectedVoice,
      languageCode: 'en-US',
      ...(systemInstruction ? { systemInstruction } : {}),
    };

    this.telemetry.setContext({
      sessionId: this.sessionId,
      arm: this.selectedArm,
    });
    this.recordedCaptionCount = 0;
    this.sessionStartedAtMs = Date.now();
    this.telemetry.record('session_start', {
      fixtureMode: this.inputSource === 'fixture',
      hysteresis: this.buildHysteresisConfig(),
      note: `preset=${this.selectedPreset}, voice=${this.selectedVoice}`,
    });

    try {
      await this.live.connect({
        transport: 'webrtc',
        endpoint: '/api/live/duplex',
        initialPayload,
        duplex: {
          backchannel: preset.backchannel,
          interruption: preset.interruption,
          enableVisualHud: true,
        },
        onUsage: (usage) => {
          this.latestUsage = { ...usage };
          this.telemetry.record('usage_snapshot', {
            inputTokens: usage.inputTokens,
            outputTokens: usage.outputTokens,
            audioSeconds: usage.audioSeconds,
            audioVideoSeconds: usage.audioVideoSeconds,
            legs: usage.legs,
            decisionsInputTokens: this.telemetry.getSummary().decisionsInputTokens,
          });
          this.requestUpdate();
        },
        onDisconnected: () => {
          this.stopVisualHud();
          void this.detachDuplexVideo();
          const durationMs =
            this.sessionStartedAtMs !== null
              ? Math.max(0, Date.now() - this.sessionStartedAtMs)
              : 0;
          this.telemetry.record('session_end', {
            durationMs,
            reason: 'disconnected',
            summary: this.telemetry.getSummary(),
          });
          this.sessionStartedAtMs = null;
          this.requestUpdate();
        },
      });
      this.hudChannel = this.live.createHudChannel();
    } catch (err) {
      this.localError = err instanceof Error ? err.message : String(err);
    }
    this.requestUpdate();
  }

  private endDuplexSession(): void {
    this.stopVisualHud();
    this.stopAllSampling();
    void this.detachDuplexVideo();
    this.live.terminate();
  }

  private stopVisualHud(): void {
    this.hudChannel?.stop();
    this.hudChannel = null;
  }

  private async detachDuplexVideo(): Promise<void> {
    await this.live.session.setVideoTrack(null);
  }

  private stopLocalCamera(): void {
    this.localVision?.stopAll();
    this.localVision = null;
    const videoEl = this.renderRoot.querySelector<HTMLVideoElement>('#camera-preview');
    if (videoEl) {
      videoEl.srcObject = null;
    }
    void this.detachDuplexVideo();
    this.requestUpdate();
  }

  private stopAllSampling(): void {
    this.sampleGeneration += 1;
    this.fixtureDeck.stop();
    this.stopLocalCamera();
  }

  private effectiveSamplingIntervalMs(): number {
    return this.selectedArm === 'raw-camera'
      ? 1000
      : Math.max(1000, Math.round(this.samplingIntervalSec * 1000));
  }

  private async toggleLocalCamera(): Promise<void> {
    if (this.localVision?.isCameraActive) {
      this.stopLocalCamera();
      return;
    }
    this.fixtureDeck.stop();
    this.localError = '';
    const generation = ++this.sampleGeneration;
    const vision = new VisionCapture({
      intervalMs: this.effectiveSamplingIntervalMs(),
      jpegQuality: 0.72,
      onStateChange: () => this.requestUpdate(),
      onError: (_kind, err) => {
        this.localError = err instanceof Error ? err.message : String(err);
        this.requestUpdate();
      },
    });
    this.localVision = vision;
    await vision.startCamera(
      (base64Jpeg) => {
        if (generation !== this.sampleGeneration) return;
        void this.handleSampledFrame(base64Jpeg, 'camera');
      },
      () => this.renderRoot.querySelector<HTMLVideoElement>('#camera-preview'),
    );
    this.requestUpdate();
  }

  private toggleFixturePlayback(): void {
    if (this.fixtureDeck.isRunning()) {
      this.fixtureDeck.stop();
      void this.detachDuplexVideo();
      this.requestUpdate();
      return;
    }
    this.stopLocalCamera();
    this.localError = '';
    const generation = ++this.sampleGeneration;
    this.fixtureDeck.start(this.effectiveSamplingIntervalMs(), (frame: FixtureFrame) => {
      if (generation !== this.sampleGeneration) return;
      this.requestUpdate();
      void this.handleSampledFrame(frame.imageBase64, 'fixture', frame.stage.id);
    });
    this.requestUpdate();
  }

  private sampleActiveFixtureOnce(): void {
    const stage = this.fixtureDeck.getActiveStage();
    const base64 = this.fixtureDeck.renderStageBase64(stage.id);
    if (!base64) return;
    void this.handleSampledFrame(base64, 'manual', stage.id);
  }

  private restartActiveSampler(): void {
    if (this.fixtureDeck.isRunning()) {
      this.fixtureDeck.stop();
      this.toggleFixturePlayback();
    } else if (this.localVision?.isCameraActive) {
      this.stopLocalCamera();
      void this.toggleLocalCamera();
    }
  }

  private recentTranscriptTail(): string {
    const history = this.live.rollingCaptions?.history ?? [];
    const lines = history
      .slice(-6)
      .map((item) => `${item.source}: ${item.text}`);
    for (const row of this.live.rollingCaptions?.rows ?? []) {
      const liveText = [row.text, row.interim].filter(Boolean).join(' ').trim();
      if (liveText) {
        lines.push(`${row.source}: ${liveText}`);
      }
    }
    return lines.join('\n').slice(-800);
  }

  private async handleSampledFrame(
    imageBase64: string,
    source: 'camera' | 'fixture' | 'manual',
    stageId?: string,
  ): Promise<void> {
    if (this.selectedArm === 'control') {
      return;
    }
    if (this.selectedArm === 'raw-camera') {
      if (this.live.isConnected && !this.live.isTerminating) {
        this.live.session.transport.sendVideoFrame(imageBase64, 'image/jpeg');
      }
      return;
    }
    if (this.expressionInFlight) {
      return;
    }

    const generation = this.sampleGeneration;
    this.expressionInFlight = true;
    this.requestUpdate();

    try {
      const payload: ExpressionRequest = {
        sessionId: this.sessionId,
        imageBase64,
        mimeType: 'image/jpeg',
        config: this.buildHysteresisConfig(),
        ...(this.selectedArm === 'decisions-hud-context'
          ? { recentTranscript: this.recentTranscriptTail() }
          : {}),
      };

      const res = await fetch('/api/decisions/expression', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      });
      if (!res.ok) {
        const msg = await res.text();
        throw new Error(`Expression API (${res.status}): ${msg.slice(0, 160)}`);
      }
      const data = (await res.json()) as ExpressionResponse;
      if (generation !== this.sampleGeneration) {
        return;
      }

      this.latestExpression = data;
      this.telemetry.recordDecisionResponse(data, { source, stageId });

      const cue = data.transition.hudCue;
      if (data.transition.shouldEmitHud && cue) {
        this.lastHudCue = cue;
        this.lastCueFiredAtMs = Date.now();
        this.renderHudPreview(cue);

        const isHudArm =
          this.selectedArm === 'decisions-hud' ||
          this.selectedArm === 'decisions-hud-context';
        if (
          isHudArm &&
          this.live.isConnected &&
          !this.live.isTerminating &&
          this.live.capabilities.supportsVisualHud &&
          this.hudChannel
        ) {
          void this.hudChannel.sendBurst(cue, { frames: 3, intervalMs: 1000 });
          this.telemetry.record('hud_burst', {
            title: cue.title,
            text: cue.text,
            detail: cue.detail,
            urgent: cue.urgent,
            expression: data.expression,
          });
        }
      }
    } catch (err) {
      this.localError = err instanceof Error ? err.message : String(err);
    } finally {
      this.expressionInFlight = false;
      this.requestUpdate();
    }
  }

  private renderHudPreview(cue: HudCue): void {
    const channel = this.hudChannel ?? this.hudPreviewChannel;
    const canvas = channel.renderCanvas(cue);
    this.lastHudPreviewUrl = canvas.toDataURL('image/jpeg', 0.85);
  }

  private collectAssistantUtterances(): string[] {
    const history = this.live.rollingCaptions?.history ?? [];
    const postShift = history
      .filter((item) => item.source === 'model' && item.timestampMs >= this.lastCueFiredAtMs)
      .map((item) => item.text.trim())
      .filter(Boolean);
    if (postShift.length > 0) {
      return postShift.slice(-8);
    }
    const recentHistory = history
      .filter((item) => item.source === 'model')
      .map((item) => item.text.trim())
      .filter(Boolean);
    if (recentHistory.length > 0) {
      return recentHistory.slice(-8);
    }
    return this.live.transcript
      .filter((item) => item.type !== 'user' && item.type !== 'tool')
      .map((item) => item.text.trim())
      .filter(Boolean)
      .slice(-8);
  }

  private async scoreLastShift(): Promise<void> {
    if (this.scoringInFlight) return;
    const utterances = this.collectAssistantUtterances();
    if (utterances.length === 0) {
      this.localError = 'Speak with Gemini first so there are assistant utterances to score.';
      this.requestUpdate();
      return;
    }

    const cueDirective = this.lastHudCue
      ? `${this.lastHudCue.title}: ${this.lastHudCue.text} (${this.lastHudCue.detail})`
      : 'Keep a calm, empathetic, natural conversational tone.';

    this.scoringInFlight = true;
    this.localError = '';
    this.requestUpdate();

    try {
      const req: ToneScoreRequest = {
        cueDirective,
        assistantUtterances: utterances,
      };
      const res = await fetch('/api/decisions/score-session', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(req),
      });
      if (!res.ok) {
        const msg = await res.text();
        throw new Error(`Tone Score API (${res.status}): ${msg.slice(0, 160)}`);
      }
      const data = (await res.json()) as ToneScoreResponse;
      this.latestToneScore = data;
      this.telemetry.recordToneScoreResponse(cueDirective, utterances.length, data);
    } catch (err) {
      this.localError = err instanceof Error ? err.message : String(err);
    } finally {
      this.scoringInFlight = false;
      this.requestUpdate();
    }
  }

  private async deleteBackendSession(id: string): Promise<void> {
    try {
      await fetch(`/api/decisions/session/${encodeURIComponent(id)}`, {
        method: 'DELETE',
      });
    } catch {
      // Best-effort cleanup when backend is offline.
    }
  }

  private async switchArm(nextArm: ExperimentArm): Promise<void> {
    if (nextArm === this.selectedArm) return;
    const previousId = this.sessionId;
    this.stopAllSampling();
    this.stopVisualHud();
    await this.detachDuplexVideo();
    await this.deleteBackendSession(previousId);

    this.selectedArm = nextArm;
    this.sessionId = createSessionId();
    this.latestExpression = null;
    this.lastHudCue = null;
    this.lastHudPreviewUrl = '';
    this.lastCueFiredAtMs = 0;
    this.latestToneScore = null;
    this.localError = '';
    this.telemetry.reset({ sessionId: this.sessionId, arm: nextArm });
    this.requestUpdate();
  }

  private async resetExperimentSession(): Promise<void> {
    const previousId = this.sessionId;
    this.stopAllSampling();
    await this.detachDuplexVideo();
    await this.deleteBackendSession(previousId);

    this.sessionId = createSessionId();
    this.latestExpression = null;
    this.lastHudCue = null;
    this.lastHudPreviewUrl = '';
    this.lastCueFiredAtMs = 0;
    this.latestToneScore = null;
    this.localError = '';
    this.recordedCaptionCount = 0;
    this.telemetry.reset({ sessionId: this.sessionId, arm: this.selectedArm });
    this.requestUpdate();
  }

  private syncCaptionTelemetry(): void {
    const history = this.live.rollingCaptions?.history;
    if (!history || history.length <= this.recordedCaptionCount) {
      return;
    }
    for (let i = this.recordedCaptionCount; i < history.length; i += 1) {
      const entry = history[i];
      this.telemetry.record('caption_turn', {
        role: entry.source,
        text: entry.text,
        final: true,
      });
    }
    this.recordedCaptionCount = history.length;
  }

  private async handleFixtureImageUpload(stageId: string, e: Event): Promise<void> {
    const input = e.target as HTMLInputElement;
    const file = input.files?.[0];
    if (!file) {
      await this.fixtureDeck.setCustomImage(stageId, undefined);
      this.requestUpdate();
      return;
    }
    const dataUrl = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve(String(reader.result));
      reader.onerror = () => reject(reader.error);
      reader.readAsDataURL(file);
    });
    await this.fixtureDeck.setCustomImage(stageId, dataUrl);
    this.requestUpdate();
  }

  // ── 2. Lustrous UI Presentation ───────────────────────────────────────────

  private themePreference: LustrousThemePreference = 'system';
  private lastHistoryKey = '';

  override connectedCallback(): void {
    super.connectedCallback();
    this.themePreference = readLustrousThemePreference(
      THEME_STORAGE_KEY,
      'system',
    );
    setLustrousTheme(this.themePreference, { storageKey: THEME_STORAGE_KEY });
    this.telemetry.setContext({
      sessionId: this.sessionId,
      arm: this.selectedArm,
    });
  }

  override disconnectedCallback(): void {
    this.stopVisualHud();
    this.stopAllSampling();
    super.disconnectedCallback();
  }

  protected override updated(): void {
    const history = this.live.rollingCaptions?.history ?? [];
    const key = `${history.length}:${history.at(-1)?.text.length ?? 0}`;
    if (key !== this.lastHistoryKey) {
      this.lastHistoryKey = key;
      const scroller = this.renderRoot.querySelector<LustrousScrollableBox>(
        '.history-box',
      )?.scrollElement;
      if (scroller) scroller.scrollTop = scroller.scrollHeight;
    }
  }

  private statusTone(): LustrousBadgeTone {
    if (this.live.isConnected && !this.live.isTerminating) return 'positive';
    if (this.live.isTerminating) return 'warning';
    return 'default';
  }

  private hysteresisStatusMeta(): { label: string; tone: LustrousBadgeTone } {
    const t = this.latestExpression?.transition;
    if (!t) return { label: 'Awaiting samples', tone: 'default' };
    if (t.shouldEmitHud) {
      const hudSuffix =
        this.selectedArm === 'decisions-tool' ? 'Tool State Updated' : 'HUD Fired';
      return { label: `${t.activeState || 'transition'} · ${hudSuffix}`, tone: 'positive' };
    }
    if (t.suppressedReason === 'hysteresis_pending') {
      return {
        label: `Pending ${t.pendingCandidate ?? ''} (${t.pendingStreak}/${this.consecutiveK})`,
        tone: 'amber',
      };
    }
    if (t.suppressedReason === 'cooldown_active') {
      return { label: `Cooldown active (${t.activeState || 'none'})`, tone: 'violet' };
    }
    if (t.suppressedReason === 'low_face_prob') {
      return { label: 'Gated: low face probability', tone: 'warning' };
    }
    if (t.suppressedReason === 'low_confidence') {
      return { label: 'Gated: low confidence', tone: 'warning' };
    }
    return {
      label: `Steady (${t.activeState || 'none'})`,
      tone: 'teal',
    };
  }

  private renderSourcePanel() {
    const stages = this.fixtureDeck.getStages();
    const activeStage = this.fixtureDeck.getActiveStage();
    const activeIdx = this.fixtureDeck.getActiveIndex();
    const cameraRunning = this.localVision?.isCameraActive ?? false;
    const fixtureRunning = this.fixtureDeck.isRunning();
    const isRawArm = this.selectedArm === 'raw-camera';

    return html`
      <lustrous-flex
        direction="column"
        gap="m"
        padding="l"
        background="surface-bright"
        border
        border-radius="xl"
        shadow="1"
      >
        <lustrous-flex align="center" justify="space-between" gap="s" wrap="wrap">
          <lustrous-text variant="headline-small" heading="2">
            Input Source &amp; Conditioning
          </lustrous-text>
          <lustrous-badge tone=${isRawArm ? 'amber' : 'teal'}>
            ${isRawArm ? '1 FPS -> Duplex' : `${this.samplingIntervalSec}s Local`}
          </lustrous-badge>
        </lustrous-flex>

        <lustrous-segmented-control
          size="s"
          label="Visual input source"
          .value=${this.inputSource}
          .options=${SOURCE_OPTIONS}
          @lustrous-change=${(e: LustrousChangeEvent) => {
            const next = (e.detail.value ?? 'fixture') as InputSourceMode;
            if (next === this.inputSource) return;
            this.stopAllSampling();
            this.inputSource = next;
            this.requestUpdate();
          }}
        ></lustrous-segmented-control>

        ${this.inputSource === 'camera'
          ? html`
              <lustrous-banner
                variant="info"
                icon="shield"
                layout="row"
                description=${isRawArm
                  ? 'Raw camera arm streams 1 FPS JPEG frames to Duplex while active; stopping camera detaches video immediately.'
                  : `Sampling locally every ${this.samplingIntervalSec}s; frames never stored and never sent to Duplex.`}
              ></lustrous-banner>

              <video
                id="camera-preview"
                class="preview-frame"
                aria-label="Live webcam preview"
                playsinline
                autoplay
                muted
              ></video>

              <lustrous-flex gap="s" wrap="wrap">
                <lustrous-togglable-button
                  size="s"
                  icon="photoCamera"
                  .selected=${cameraRunning}
                  @lustrous-change=${(e: Event) => {
                    e.preventDefault();
                    void this.toggleLocalCamera();
                  }}
                >
                  ${cameraRunning ? 'Stop Webcam' : 'Start Webcam'}
                </lustrous-togglable-button>
              </lustrous-flex>
            `
          : html`
              <img
                class="preview-frame"
                src=${this.fixtureDeck.getStagePreviewUrl(activeStage.id)}
                alt=${activeStage.title}
              />

              <lustrous-flex align="center" justify="space-between" gap="s" wrap="wrap">
                <lustrous-text variant="body-small">
                  <strong>${activeStage.title}</strong> (T+${activeStage.offsetSec}s)
                </lustrous-text>
                <lustrous-badge tone="cobalt">${activeStage.label}</lustrous-badge>
              </lustrous-flex>

              <lustrous-flex gap="s" wrap="wrap">
                <lustrous-button
                  variant="accent"
                  size="s"
                  icon=${fixtureRunning ? 'pause' : 'play'}
                  @click=${() => this.toggleFixturePlayback()}
                >
                  ${fixtureRunning ? 'Pause Deck' : 'Play 4-Stage Deck'}
                </lustrous-button>
                <lustrous-button
                  variant="outline"
                  size="s"
                  icon="bolt"
                  ?disabled=${this.expressionInFlight || this.selectedArm === 'control'}
                  @click=${() => this.sampleActiveFixtureOnce()}
                >
                  Sample Now
                </lustrous-button>
              </lustrous-flex>

              <lustrous-flex
                gap="xs"
                wrap="wrap"
                role="group"
                aria-label="Fixture deck stages"
              >
                ${stages.map(
                  (stage, idx) => html`
                    <lustrous-button
                      size="xs"
                      variant=${idx === activeIdx ? 'primary' : 'tonal'}
                      aria-pressed=${idx === activeIdx ? 'true' : 'false'}
                      @click=${() => {
                        this.fixtureDeck.stepTo(idx);
                        this.requestUpdate();
                      }}
                    >
                      ${stage.offsetSec}s ${stage.title.split(' ')[0]}
                    </lustrous-button>
                  `,
                )}
              </lustrous-flex>

              <lustrous-flex direction="column" gap="xs">
                <lustrous-text variant="body-small" muted>
                  Custom portrait for ${activeStage.title}
                </lustrous-text>
                <lustrous-flex align="center" gap="xs" wrap="wrap">
                  <input
                    class="file-input"
                    type="file"
                    accept="image/png,image/jpeg,image/webp"
                    aria-label=${`Custom portrait for ${activeStage.title}`}
                    @change=${(e: Event) =>
                      void this.handleFixtureImageUpload(activeStage.id, e)}
                  />
                  ${activeStage.customDataUrl
                    ? html`
                        <lustrous-button
                          size="xs"
                          variant="outline"
                          icon="close"
                          @click=${() => {
                            void this.fixtureDeck
                              .setCustomImage(activeStage.id, undefined)
                              .then(() => this.requestUpdate());
                          }}
                        >
                          Restore
                        </lustrous-button>
                      `
                    : nothing}
                </lustrous-flex>
              </lustrous-flex>
            `}

        <lustrous-flex direction="column" gap="s" padding-top="s">
          <lustrous-text variant="title-small" heading="3">
            Signal Conditioning (Hysteresis)
          </lustrous-text>

          <label class="slider-label">
            <span>Sampling Interval: <strong>${this.samplingIntervalSec.toFixed(1)}s</strong></span>
            <input
              type="range"
              min="1"
              max="10"
              step="0.5"
              .value=${String(this.samplingIntervalSec)}
              ?disabled=${isRawArm}
              @input=${(e: Event) => {
                this.samplingIntervalSec = Number((e.target as HTMLInputElement).value);
                this.restartActiveSampler();
                this.requestUpdate();
              }}
            />
          </label>

          <label class="slider-label">
            <span>Min Confidence: <strong>${Math.round(this.minConfidence * 100)}%</strong></span>
            <input
              type="range"
              min="0.4"
              max="0.95"
              step="0.05"
              .value=${String(this.minConfidence)}
              @input=${(e: Event) => {
                this.minConfidence = Number((e.target as HTMLInputElement).value);
                this.requestUpdate();
              }}
            />
          </label>

          <label class="slider-label">
            <span>Consecutive K: <strong>${this.consecutiveK}</strong></span>
            <input
              type="range"
              min="1"
              max="5"
              step="1"
              .value=${String(this.consecutiveK)}
              @input=${(e: Event) => {
                this.consecutiveK = Number((e.target as HTMLInputElement).value);
                this.requestUpdate();
              }}
            />
          </label>

          <label class="slider-label">
            <span>Cooldown: <strong>${this.cooldownSec}s</strong></span>
            <input
              type="range"
              min="0"
              max="60"
              step="1"
              .value=${String(this.cooldownSec)}
              @input=${(e: Event) => {
                this.cooldownSec = Number((e.target as HTMLInputElement).value);
                this.requestUpdate();
              }}
            />
          </label>
        </lustrous-flex>
      </lustrous-flex>
    `;
  }

  private renderDuplexAndCaptionsPanel() {
    const active = this.live.isConnected && !this.live.isTerminating;
    const caps = this.live.capabilities;
    const warning = this.localError || this.live.lastWarning;
    const rows = this.live.rollingCaptions?.rows ?? [];
    const history = this.live.rollingCaptions?.history ?? [];

    return html`
      <lustrous-flex
        direction="column"
        gap="m"
        padding="l"
        background="surface-bright"
        border
        border-radius="xl"
        shadow="1"
      >
        <lustrous-flex align="center" justify="space-between" gap="s" wrap="wrap">
          <lustrous-text variant="headline-small" heading="2">
            Duplex WebRTC Session &amp; Captions
          </lustrous-text>
          <lustrous-badge tone="violet">
            ${caps.transport}${caps.fullDuplex ? ' · full-duplex' : ''}
          </lustrous-badge>
        </lustrous-flex>

        ${warning
          ? html`
              <lustrous-banner
                variant="warning"
                icon="warning"
                layout="row"
                description=${warning}
              ></lustrous-banner>
            `
          : nothing}

        <div class="controls-grid">
          <lustrous-select
            label="Experiment Arm"
            size="s"
            .value=${this.selectedArm}
            .options=${ARM_OPTIONS}
            ?disabled=${this.live.isConnected}
            @lustrous-change=${(e: LustrousChangeEvent) => {
              const arm = (e.detail.value ?? 'decisions-hud') as ExperimentArm;
              void this.switchArm(arm);
            }}
          ></lustrous-select>

          <lustrous-select
            label="Duplex Preset (BC, INT)"
            size="s"
            .value=${this.selectedPreset}
            .options=${PRESET_OPTIONS}
            ?disabled=${this.live.isConnected}
            @lustrous-change=${(e: LustrousChangeEvent) => {
              this.selectedPreset = (e.detail.value ??
                'responsiveAssistant') as DuplexPresetName;
              this.requestUpdate();
            }}
          ></lustrous-select>

          <lustrous-select
            label="Voice"
            size="s"
            .value=${this.selectedVoice}
            .options=${VOICE_OPTIONS}
            ?disabled=${this.live.isConnected}
            @lustrous-change=${(e: LustrousChangeEvent) => {
              this.selectedVoice = (e.detail.value ?? 'Puck') as PrebuiltVoiceName;
              this.requestUpdate();
            }}
          ></lustrous-select>
        </div>

        <lustrous-flex gap="s" wrap="wrap" align="center">
          <lustrous-button
            variant="accent"
            size="s"
            icon="play"
            ?disabled=${this.live.isConnected || this.live.isTerminating}
            @click=${() => void this.startDuplexSession()}
          >
            Start Duplex
          </lustrous-button>

          <lustrous-togglable-button
            size="s"
            icon=${this.live.isRecording ? 'mic' : 'micOff'}
            .selected=${this.live.isRecording}
            ?disabled=${!active}
            @lustrous-change=${(e: Event) => {
              e.preventDefault();
              void this.live.toggleMic();
            }}
          >
            ${this.live.isRecording ? 'Mute Mic' : 'Unmute Mic'}
          </lustrous-togglable-button>

          <lustrous-togglable-button
            size="s"
            icon=${this.live.isMuted ? 'volumeOff' : 'volumeUp'}
            .selected=${!this.live.isMuted}
            ?disabled=${!active}
            @lustrous-change=${(e: Event) => {
              e.preventDefault();
              this.live.toggleMute();
            }}
          >
            ${this.live.isMuted ? 'Unmute Speaker' : 'Mute Speaker'}
          </lustrous-togglable-button>

          <lustrous-button
            variant="outline"
            size="s"
            icon="stop"
            ?disabled=${!active}
            @click=${() => this.endDuplexSession()}
          >
            End
          </lustrous-button>

          <lustrous-button
            variant="tonal"
            size="s"
            icon="refresh"
            @click=${() => void this.resetExperimentSession()}
          >
            Reset State
          </lustrous-button>
        </lustrous-flex>

        <lustrous-flex align="center" gap="s">
          <lustrous-text variant="body-small" muted>Mic level</lustrous-text>
          <lustrous-flex-item grow="1" min-width="0">
            <progress
              id="mic-level-bar"
              aria-label="Microphone level"
              .value=${Math.min(1, this.micRms * 2.5)}
              max="1"
            ></progress>
          </lustrous-flex-item>
          <lustrous-text variant="code" muted>${this.sessionId}</lustrous-text>
        </lustrous-flex>

        <lustrous-flex direction="column" gap="xs">
          <lustrous-flex align="center" justify="space-between" gap="s">
            <lustrous-text variant="title-small" heading="3">
              Rolling Captions (3-Row Overlapping Window)
            </lustrous-text>
            ${!caps.supportsTextInput
              ? html`<lustrous-badge tone="default" size="compact">Voice-Only Duplex</lustrous-badge>`
              : nothing}
          </lustrous-flex>

          <lustrous-box
            class="captions-box"
            padding="m"
            background="surface-dim"
            border
            border-radius="l"
            role="log"
            aria-label="Rolling live captions"
            aria-live="polite"
            aria-relevant="additions text"
          >
            <lustrous-flex direction="column" gap="xs">
              ${rows.length === 0
                ? html`
                    <lustrous-text variant="body-small" muted>
                      Start a Duplex WebRTC session and speak naturally — overlapping user
                      and Gemini speech appears here in real time.
                    </lustrous-text>
                  `
                : rows.map(
                    (row) => html`
                      <lustrous-flex gap="xs" align="baseline" wrap="wrap">
                        <lustrous-badge
                          size="compact"
                          tone=${row.source === 'user' ? 'cobalt' : 'emerald'}
                        >
                          ${row.source === 'user' ? 'You' : 'Gemini'}
                        </lustrous-badge>
                        <lustrous-text variant="body-medium">
                          ${row.text}${row.interim
                            ? html` <span class="interim">${row.interim}</span>`
                            : nothing}
                        </lustrous-text>
                      </lustrous-flex>
                    `,
                  )}
            </lustrous-flex>
          </lustrous-box>
        </lustrous-flex>

        <lustrous-flex direction="column" gap="xs">
          <lustrous-text variant="title-small" heading="3">
            Committed Transcript History (${history.length})
          </lustrous-text>
          <lustrous-scrollable-box
            class="history-box"
            scrim="both"
            label="Committed transcript history"
            role="log"
            aria-label="Committed transcript history"
            aria-live="polite"
            aria-relevant="additions text"
            background="surface-dim"
            border
            border-radius="l"
            padding="m"
          >
            <lustrous-flex direction="column" gap="xs">
              ${history.length === 0
                ? html`
                    <lustrous-text variant="body-small" muted>
                      Committed full-duplex turns are logged here and in JSONL/CSV exports.
                    </lustrous-text>
                  `
                : history.map(
                    (item) => html`
                      <lustrous-box
                        padding="s"
                        border-radius="m"
                        background=${item.source === 'user'
                          ? 'user-bubble'
                          : 'surface-container'}
                      >
                        <lustrous-text variant="body-small">
                          <strong>${item.source === 'user' ? 'You' : 'Gemini'}:</strong>
                          ${item.text}
                        </lustrous-text>
                      </lustrous-box>
                    `,
                  )}
            </lustrous-flex>
          </lustrous-scrollable-box>
        </lustrous-flex>
      </lustrous-flex>
    `;
  }

  private renderDecisionsInspectorPanel() {
    const exp = this.latestExpression;
    const faceProb = exp?.faceVisible ?? 0;
    const paceProb = exp?.needsPaceSlowdown ?? 0;
    const engagement = exp?.engagement ?? 0;
    const hyst = this.hysteresisStatusMeta();

    return html`
      <lustrous-flex
        direction="column"
        gap="m"
        padding="l"
        background="surface-bright"
        border
        border-radius="xl"
        shadow="1"
      >
        <lustrous-flex align="center" justify="space-between" gap="s" wrap="wrap">
          <lustrous-text variant="headline-small" heading="2">
            Decisions 2 Inspector
          </lustrous-text>
          <lustrous-badge tone=${hyst.tone}>${hyst.label}</lustrous-badge>
        </lustrous-flex>

        <lustrous-flex gap="xs" wrap="wrap">
          <lustrous-badge
            tone=${exp
              ? faceProb >= FACE_VISIBLE_THRESHOLD
                ? 'positive'
                : 'warning'
              : 'default'}
          >
            Face Visible: ${exp ? `${Math.round(faceProb * 100)}%` : '--'}
          </lustrous-badge>
          <lustrous-badge
            tone=${exp ? (paceProb >= 0.5 ? 'amber' : 'teal') : 'default'}
          >
            Slowdown: ${exp ? `${Math.round(paceProb * 100)}%` : '--'}
          </lustrous-badge>
          ${exp
            ? html`<lustrous-badge tone="default">${exp.latencyMs} ms</lustrous-badge>`
            : nothing}
        </lustrous-flex>

        <lustrous-flex direction="column" gap="xs">
          <lustrous-text variant="title-small" heading="3">
            Expression Probabilities
          </lustrous-text>
          ${EXPRESSION_LABELS.map((label) => {
            const prob = exp?.probabilities?.[label] ?? 0;
            const isTop = exp?.expression === label;
            return html`
              <div class="prob-row">
                <lustrous-text variant="body-small" ?muted=${!isTop}>
                  ${isTop ? html`<strong>${EXPRESSION_DISPLAY[label]}</strong>` : EXPRESSION_DISPLAY[label]}
                </lustrous-text>
                <progress
                  aria-label=${`${EXPRESSION_DISPLAY[label]} probability`}
                  value=${prob}
                  max="1"
                ></progress>
                <lustrous-text variant="code" text-align="end">
                  ${Math.round(prob * 100)}%
                </lustrous-text>
              </div>
            `;
          })}
        </lustrous-flex>

        <lustrous-flex direction="column" gap="xs">
          <lustrous-flex align="center" justify="space-between">
            <lustrous-text variant="title-small" heading="3">
              Engagement (1..5)
            </lustrous-text>
            <lustrous-text variant="code">
              ${exp ? engagement.toFixed(2) : '--'} / 5.0
            </lustrous-text>
          </lustrous-flex>
          <meter
            aria-label="Listener engagement score"
            min="0"
            max="5"
            low="2"
            high="3.8"
            optimum="4.5"
            value=${engagement}
          ></meter>
        </lustrous-flex>

        <lustrous-flex direction="column" gap="xs">
          <lustrous-flex align="center" justify="space-between" gap="s">
            <lustrous-text variant="title-small" heading="3">
              Last VisualHudChannel Card (640x360)
            </lustrous-text>
            ${this.lastHudCue
              ? html`
                  <lustrous-badge tone=${this.lastHudCue.urgent ? 'error' : 'cobalt'}>
                    ${this.lastHudCue.urgent ? 'Urgent' : 'Cue'}
                  </lustrous-badge>
                `
              : nothing}
          </lustrous-flex>

          ${this.lastHudPreviewUrl
            ? html`
                <img
                  class="hud-preview"
                  src=${this.lastHudPreviewUrl}
                  alt=${this.lastHudCue
                    ? `${this.lastHudCue.title}: ${this.lastHudCue.text}${
                        this.lastHudCue.detail ? ` (${this.lastHudCue.detail})` : ''
                      }`
                    : 'Visual HUD preview'}
                />
              `
            : html`
                <lustrous-box
                  padding="m"
                  background="surface-dim"
                  border
                  border-radius="m"
                >
                  <lustrous-text variant="body-small" muted>
                    No HUD cue emitted yet. Once K consecutive high-confidence frames
                    confirm a state shift, the rendered 640x360 HUD burst card appears here.
                  </lustrous-text>
                </lustrous-box>
              `}
        </lustrous-flex>
      </lustrous-flex>
    `;
  }

  private renderTelemetryBar() {
    const summary = this.telemetry.getSummary();
    const usage = this.live.usage ?? this.latestUsage;
    const score = this.latestToneScore;
    const leaked = score ? score.leakedStageDirection >= 0.5 : false;
    const hasEvents = this.telemetry.getEvents().length > 0;
    const canScore = this.collectAssistantUtterances().length > 0 && !this.scoringInFlight;

    return html`
      <lustrous-flex
        direction="column"
        gap="m"
        padding="l"
        background="surface-bright"
        border
        border-radius="xl"
        shadow="1"
      >
        <lustrous-flex align="center" justify="space-between" gap="m" wrap="wrap">
          <lustrous-flex align="center" gap="s" wrap="wrap">
            <lustrous-text variant="headline-small" heading="2">
              Telemetry &amp; Evaluation
            </lustrous-text>
            <lustrous-badge tone="default">
              Legs: ${usage?.legs ?? 0}
            </lustrous-badge>
            <lustrous-badge tone="cobalt">
              Audio: ${(usage?.audioSeconds ?? 0).toFixed(1)}s
            </lustrous-badge>
            <lustrous-badge tone="amber">
              Audio+Video: ${(usage?.audioVideoSeconds ?? 0).toFixed(1)}s
            </lustrous-badge>
            <lustrous-badge tone="violet">
              Decisions Tokens: ${summary.decisionsInputTokens}
            </lustrous-badge>
            <lustrous-badge tone="teal">
              Latency p50/p95: ${summary.p50LatencyMs}/${summary.p95LatencyMs} ms
            </lustrous-badge>
            <lustrous-badge tone="emerald">
              Transitions: ${summary.firedTransitions} fired / ${summary.suppressedTransitions} suppressed
            </lustrous-badge>
          </lustrous-flex>

          <lustrous-flex gap="s" wrap="wrap" align="center">
            <lustrous-button
              variant="primary"
              size="s"
              icon="science"
              ?disabled=${!canScore}
              @click=${() => void this.scoreLastShift()}
            >
              ${this.scoringInFlight ? 'Scoring...' : 'Score Last Shift'}
            </lustrous-button>
            <lustrous-button
              variant="outline"
              size="s"
              icon="download"
              ?disabled=${!hasEvents}
              @click=${() => this.telemetry.downloadJsonl()}
            >
              Export JSONL
            </lustrous-button>
            <lustrous-button
              variant="outline"
              size="s"
              icon="download"
              ?disabled=${!hasEvents}
              @click=${() => this.telemetry.downloadCsv()}
            >
              Export CSV
            </lustrous-button>
          </lustrous-flex>
        </lustrous-flex>

        ${score
          ? html`
              <lustrous-flex align="center" gap="s" wrap="wrap">
                <lustrous-badge tone="positive">
                  Tone Alignment: ${score.toneAlignmentScore.toFixed(2)} / 5
                  (${Math.round(score.toneAlignmentConfidence * 100)}% conf)
                </lustrous-badge>
                <lustrous-badge tone=${leaked ? 'error' : 'emerald'}>
                  Stage-Direction Leakage: ${Math.round(score.leakedStageDirection * 100)}%
                  (${leaked ? 'Leaked' : 'Clean'})
                </lustrous-badge>
                <lustrous-text variant="body-small" muted>
                  Scored in ${score.latencyMs} ms (${score.inputTokens} input tokens) ·
                  Avg model turn: ${summary.avgWordsPerModelTurn} words
                </lustrous-text>
              </lustrous-flex>
            `
          : nothing}
      </lustrous-flex>
    `;
  }

  protected override render() {
    return html`
      <lustrous-flex
        direction="column"
        gap="l"
        padding="l"
        mobile-padding="m"
        max-width="1440"
        margin-inline="auto"
      >
        <lustrous-flex align="center" justify="space-between" gap="m" wrap="wrap">
          <lustrous-flex align="center" gap="s" wrap="wrap">
            <lustrous-text variant="headline-medium" heading="1">
              Tone Director
            </lustrous-text>
            <lustrous-badge tone="cobalt">Lit 3 + Duplex WebRTC</lustrous-badge>
            <lustrous-badge tone=${this.statusTone()}>
              ${this.live.status}
            </lustrous-badge>
          </lustrous-flex>

          <lustrous-segmented-control
            size="s"
            label="Color theme"
            .value=${this.themePreference}
            .options=${THEME_OPTIONS}
            @lustrous-change=${(e: LustrousChangeEvent) => {
              const pref = (e.detail.value ?? 'system') as LustrousThemePreference;
              this.themePreference = pref;
              setLustrousTheme(pref, { storageKey: THEME_STORAGE_KEY });
              this.requestUpdate();
            }}
          ></lustrous-segmented-control>
        </lustrous-flex>

        <div class="layout">
          ${this.renderSourcePanel()}
          ${this.renderDuplexAndCaptionsPanel()}
          ${this.renderDecisionsInspectorPanel()}
        </div>

        ${this.renderTelemetryBar()}
      </lustrous-flex>
    `;
  }

  static override styles = [
    lustrousBase,
    css`
      .layout { display: grid; grid-template-columns: 360px minmax(0, 1fr) 360px; gap: var(--lustrous-space-l); align-items: start; }
      @media (max-width: 1180px) { .layout { grid-template-columns: 1fr; } }
      .controls-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(170px, 1fr)); gap: var(--lustrous-space-s); }
      .preview-frame { width: 100%; aspect-ratio: 4 / 3; object-fit: cover; border-radius: var(--lustrous-radius-m); display: block; background: var(--lustrous-color-surface-dim); }
      .hud-preview { width: 100%; aspect-ratio: 16 / 9; object-fit: contain; border-radius: var(--lustrous-radius-m); display: block; background: var(--lustrous-color-surface-dim); }
      .captions-box { min-height: 118px; }
      .history-box { height: 220px; }
      .interim { font-style: italic; opacity: 0.78; }
      .prob-row { display: grid; grid-template-columns: 136px minmax(0, 1fr) 44px; gap: var(--lustrous-space-xs); align-items: center; }
      .slider-label { display: flex; flex-direction: column; gap: 4px; font-size: 0.85rem; }
      progress, meter { width: 100%; height: 10px; accent-color: var(--lustrous-color-accent); }
      .file-input { max-width: 100%; font-size: 0.78rem; }
    `,
  ];
}

if (!customElements.get('tone-director-app')) {
  customElements.define('tone-director-app', ToneDirectorApp);
}
