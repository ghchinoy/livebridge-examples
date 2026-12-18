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

import type { ExpressionLabel } from './experiment';

export const FIXTURE_WIDTH = 640;
export const FIXTURE_HEIGHT = 480;
const JPEG_QUALITY = 0.85;
const JPEG_DATA_URL_PREFIX = 'data:image/jpeg;base64,';

export interface FixtureStage {
  id: string;
  label: ExpressionLabel;
  title: string;
  offsetSec: number;
  caption: string;
  customDataUrl?: string;
}

export interface FixtureFrame {
  stage: FixtureStage;
  stageIndex: number;
  imageBase64: string;
  mimeType: 'image/jpeg';
  elapsedSec: number;
  isCustomImage: boolean;
}

export type FixtureFrameCallback = (frame: FixtureFrame) => void;

export const DEFAULT_FIXTURE_STAGES: readonly FixtureStage[] = [
  {
    id: 'stage-calm',
    label: 'calm_neutral',
    title: 'Calm & Neutral',
    offsetSec: 0,
    caption: 'Baseline steady gaze, relaxed brow, neutral mouth.',
  },
  {
    id: 'stage-puzzled',
    label: 'puzzled_hesitant',
    title: 'Puzzled & Hesitant',
    offsetSec: 25,
    caption: 'Raised brow, slight head tilt, uncertain asymmetric mouth.',
  },
  {
    id: 'stage-tense',
    label: 'tense_frustrated',
    title: 'Tense & Frustrated',
    offsetSec: 50,
    caption: 'Furrowed brows, narrowed eyes, tight jaw, firm frown.',
  },
  {
    id: 'stage-engaged',
    label: 'engaged_upbeat',
    title: 'Engaged & Upbeat',
    offsetSec: 75,
    caption: 'Bright open eyes, lifted brows, warm genuine smile.',
  },
] as const;

export function createDefaultFixtureStages(): FixtureStage[] {
  return DEFAULT_FIXTURE_STAGES.map((stage) => ({ ...stage }));
}

interface StagePalette {
  bgInner: string;
  bgOuter: string;
  accent: string;
  shirt: string;
  cheekOpacity: number;
}

const STAGE_PALETTES: Record<ExpressionLabel, StagePalette> = {
  calm_neutral: {
    bgInner: '#e7f0f7',
    bgOuter: '#b9cde0',
    accent: '#2c5d87',
    shirt: '#3b5875',
    cheekOpacity: 0.12,
  },
  puzzled_hesitant: {
    bgInner: '#f8f0dc',
    bgOuter: '#d9c497',
    accent: '#9a6511',
    shirt: '#6e5b3f',
    cheekOpacity: 0.14,
  },
  tense_frustrated: {
    bgInner: '#f5e1df',
    bgOuter: '#cfa4a0',
    accent: '#a32929',
    shirt: '#5c3838',
    cheekOpacity: 0.22,
  },
  engaged_upbeat: {
    bgInner: '#e1f4ea',
    bgOuter: '#a8d5bc',
    accent: '#1f7a4d',
    shirt: '#2c6349',
    cheekOpacity: 0.28,
  },
  fatigued_distracted: {
    bgInner: '#e8e7ef',
    bgOuter: '#bebcd0',
    accent: '#565378',
    shirt: '#4b4961',
    cheekOpacity: 0.08,
  },
};

function stripJpegPrefix(dataUrl: string): string {
  const idx = dataUrl.indexOf(',');
  if (idx !== -1) {
    return dataUrl.slice(idx + 1);
  }
  return dataUrl;
}

function drawCoverImage(
  ctx: CanvasRenderingContext2D,
  image: HTMLImageElement,
  width: number,
  height: number,
): void {
  const srcW = image.naturalWidth || image.width;
  const srcH = image.naturalHeight || image.height;
  if (srcW <= 0 || srcH <= 0) {
    return;
  }
  const scale = Math.max(width / srcW, height / srcH);
  const drawW = srcW * scale;
  const drawH = srcH * scale;
  const offsetX = (width - drawW) / 2;
  const offsetY = (height - drawH) / 2;
  ctx.fillStyle = '#14171c';
  ctx.fillRect(0, 0, width, height);
  ctx.drawImage(image, offsetX, offsetY, drawW, drawH);
}

function drawStylizedStage(ctx: CanvasRenderingContext2D, stage: FixtureStage): void {
  const w = FIXTURE_WIDTH;
  const h = FIXTURE_HEIGHT;
  const cx = w / 2;
  const cy = 214;
  const palette = STAGE_PALETTES[stage.label];

  // Backdrop gradient.
  const bg = ctx.createRadialGradient(cx, cy - 30, 40, cx, cy, 420);
  bg.addColorStop(0, palette.bgInner);
  bg.addColorStop(1, palette.bgOuter);
  ctx.fillStyle = bg;
  ctx.fillRect(0, 0, w, h);

  // Subtle decorative halo behind head for high contrast.
  ctx.save();
  ctx.beginPath();
  ctx.arc(cx, cy + 4, 152, 0, Math.PI * 2);
  ctx.fillStyle = 'rgba(255, 255, 255, 0.35)';
  ctx.fill();
  ctx.restore();

  // Shoulders & neck (kept anchored regardless of head tilt).
  ctx.save();
  ctx.fillStyle = palette.shirt;
  ctx.beginPath();
  ctx.ellipse(cx, 448, 178, 108, 0, Math.PI, Math.PI * 2);
  ctx.fill();
  ctx.fillStyle = '#dfb08c';
  ctx.fillRect(cx - 32, 304, 64, 62);
  // Collar V cutout.
  ctx.fillStyle = 'rgba(255, 255, 255, 0.14)';
  ctx.beginPath();
  ctx.moveTo(cx - 38, 344);
  ctx.lineTo(cx, 386);
  ctx.lineTo(cx + 38, 344);
  ctx.closePath();
  ctx.fill();
  ctx.restore();

  // Head group with expression-specific tilt.
  const tiltRad =
    stage.label === 'puzzled_hesitant' ? -0.075 : stage.label === 'fatigued_distracted' ? 0.045 : 0;

  ctx.save();
  ctx.translate(cx, cy);
  ctx.rotate(tiltRad);

  // Hair back silhouette.
  ctx.fillStyle = '#2d2623';
  ctx.beginPath();
  ctx.ellipse(0, -18, 104, 118, 0, 0, Math.PI * 2);
  ctx.fill();

  // Ears.
  ctx.fillStyle = '#e6b896';
  ctx.beginPath();
  ctx.ellipse(-96, 8, 16, 26, -0.1, 0, Math.PI * 2);
  ctx.ellipse(96, 8, 16, 26, 0.1, 0, Math.PI * 2);
  ctx.fill();

  // Face oval with soft shading.
  const skin = ctx.createRadialGradient(-18, -32, 16, 0, 10, 128);
  skin.addColorStop(0, '#f7d5ba');
  skin.addColorStop(0.75, '#ecc19f');
  skin.addColorStop(1, '#dca984');
  ctx.fillStyle = skin;
  ctx.beginPath();
  ctx.ellipse(0, 6, 94, 114, 0, 0, Math.PI * 2);
  ctx.fill();

  // Hair top fringe.
  ctx.fillStyle = '#2d2623';
  ctx.beginPath();
  ctx.moveTo(-98, -16);
  ctx.bezierCurveTo(-96, -112, -24, -138, 22, -128);
  ctx.bezierCurveTo(78, -118, 102, -74, 98, -14);
  ctx.bezierCurveTo(74, -64, 34, -84, -8, -78);
  ctx.bezierCurveTo(-48, -74, -76, -54, -98, -16);
  ctx.closePath();
  ctx.fill();

  // Cheek warmth.
  ctx.fillStyle = `rgba(218, 108, 96, ${palette.cheekOpacity})`;
  ctx.beginPath();
  ctx.ellipse(-52, 26, 20, 12, 0, 0, Math.PI * 2);
  ctx.ellipse(52, 26, 20, 12, 0, 0, Math.PI * 2);
  ctx.fill();

  // Eyebrows.
  ctx.strokeStyle = '#2d2623';
  ctx.lineCap = 'round';
  ctx.lineWidth = stage.label === 'tense_frustrated' ? 7 : 6;

  switch (stage.label) {
    case 'calm_neutral':
      ctx.beginPath();
      ctx.moveTo(-58, -34);
      ctx.quadraticCurveTo(-36, -42, -14, -34);
      ctx.moveTo(14, -34);
      ctx.quadraticCurveTo(36, -42, 58, -34);
      ctx.stroke();
      break;
    case 'puzzled_hesitant':
      // Left brow raised high, right brow slightly lowered/angled.
      ctx.beginPath();
      ctx.moveTo(-60, -42);
      ctx.quadraticCurveTo(-38, -58, -14, -44);
      ctx.moveTo(14, -30);
      ctx.quadraticCurveTo(36, -34, 58, -26);
      ctx.stroke();
      break;
    case 'tense_frustrated':
      // Steeply furrowed brows + vertical crease between them.
      ctx.beginPath();
      ctx.moveTo(-60, -42);
      ctx.lineTo(-14, -22);
      ctx.moveTo(60, -42);
      ctx.lineTo(14, -22);
      ctx.stroke();
      ctx.lineWidth = 3;
      ctx.strokeStyle = 'rgba(120, 62, 48, 0.72)';
      ctx.beginPath();
      ctx.moveTo(-7, -36);
      ctx.lineTo(-5, -20);
      ctx.moveTo(7, -36);
      ctx.lineTo(5, -20);
      ctx.moveTo(-26, -58);
      ctx.quadraticCurveTo(0, -64, 26, -58);
      ctx.stroke();
      ctx.strokeStyle = '#2d2623';
      break;
    case 'engaged_upbeat':
      ctx.beginPath();
      ctx.moveTo(-60, -42);
      ctx.quadraticCurveTo(-36, -56, -14, -42);
      ctx.moveTo(14, -42);
      ctx.quadraticCurveTo(36, -56, 60, -42);
      ctx.stroke();
      break;
    case 'fatigued_distracted':
      ctx.beginPath();
      ctx.moveTo(-58, -26);
      ctx.quadraticCurveTo(-36, -30, -14, -36);
      ctx.moveTo(14, -36);
      ctx.quadraticCurveTo(36, -30, 58, -26);
      ctx.stroke();
      break;
  }

  // Eyes.
  const eyeY = -6;
  const eyeRadiusX = 16;
  const eyeRadiusY =
    stage.label === 'tense_frustrated'
      ? 7
      : stage.label === 'fatigued_distracted'
        ? 6
        : stage.label === 'engaged_upbeat'
          ? 12
          : 10;
  const pupilOffsetX =
    stage.label === 'puzzled_hesitant' ? 4 : stage.label === 'fatigued_distracted' ? -5 : 0;
  const pupilOffsetY = stage.label === 'fatigued_distracted' ? 2 : 0;

  for (const side of [-1, 1] as const) {
    const ex = side * 36;
    ctx.fillStyle = '#ffffff';
    ctx.beginPath();
    ctx.ellipse(ex, eyeY, eyeRadiusX, eyeRadiusY, 0, 0, Math.PI * 2);
    ctx.fill();

    // Iris + pupil.
    ctx.fillStyle = '#3c4f5f';
    ctx.beginPath();
    ctx.arc(ex + pupilOffsetX, eyeY + pupilOffsetY, Math.min(7.5, eyeRadiusY), 0, Math.PI * 2);
    ctx.fill();
    ctx.fillStyle = '#181d22';
    ctx.beginPath();
    ctx.arc(ex + pupilOffsetX, eyeY + pupilOffsetY, Math.min(4, eyeRadiusY * 0.58), 0, Math.PI * 2);
    ctx.fill();

    // Catchlight.
    if (stage.label !== 'fatigued_distracted') {
      ctx.fillStyle = 'rgba(255, 255, 255, 0.9)';
      ctx.beginPath();
      ctx.arc(ex + pupilOffsetX - 2, eyeY + pupilOffsetY - 2, 1.8, 0, Math.PI * 2);
      ctx.fill();
    }

    // Upper eyelid line.
    ctx.strokeStyle = '#2d2623';
    ctx.lineWidth = stage.label === 'tense_frustrated' ? 4 : 3;
    ctx.beginPath();
    ctx.ellipse(ex, eyeY, eyeRadiusX + 1, eyeRadiusY, 0, Math.PI * 1.05, Math.PI * 1.95);
    ctx.stroke();

    // Subtle under-eye bags for fatigued state.
    if (stage.label === 'fatigued_distracted') {
      ctx.strokeStyle = 'rgba(110, 88, 102, 0.45)';
      ctx.lineWidth = 2;
      ctx.beginPath();
      ctx.arc(ex, eyeY + 8, 13, Math.PI * 0.15, Math.PI * 0.85);
      ctx.stroke();
    }
  }

  // Nose bridge & tip.
  ctx.strokeStyle = 'rgba(138, 92, 66, 0.55)';
  ctx.lineWidth = 2.8;
  ctx.beginPath();
  ctx.moveTo(0, 2);
  ctx.quadraticCurveTo(-5, 26, 0, 32);
  ctx.quadraticCurveTo(6, 35, 11, 30);
  ctx.stroke();

  // Mouth.
  ctx.strokeStyle = '#6c322c';
  ctx.lineCap = 'round';
  ctx.lineWidth = 4.5;

  switch (stage.label) {
    case 'calm_neutral':
      ctx.beginPath();
      ctx.moveTo(-26, 60);
      ctx.quadraticCurveTo(0, 65, 26, 60);
      ctx.stroke();
      break;
    case 'puzzled_hesitant':
      // Slightly crooked uncertain lip line.
      ctx.beginPath();
      ctx.moveTo(-26, 66);
      ctx.bezierCurveTo(-10, 56, 10, 72, 26, 58);
      ctx.stroke();
      break;
    case 'tense_frustrated':
      // Tight wide frown with tense chin dimple.
      ctx.beginPath();
      ctx.moveTo(-34, 70);
      ctx.quadraticCurveTo(0, 48, 34, 70);
      ctx.stroke();
      ctx.strokeStyle = 'rgba(120, 62, 48, 0.55)';
      ctx.lineWidth = 2.2;
      ctx.beginPath();
      ctx.moveTo(-14, 80);
      ctx.quadraticCurveTo(0, 76, 14, 80);
      ctx.stroke();
      break;
    case 'engaged_upbeat':
      // Warm open smile.
      ctx.fillStyle = '#ffffff';
      ctx.beginPath();
      ctx.moveTo(-36, 52);
      ctx.quadraticCurveTo(0, 94, 36, 52);
      ctx.quadraticCurveTo(0, 60, -36, 52);
      ctx.closePath();
      ctx.fill();
      ctx.strokeStyle = '#6c322c';
      ctx.lineWidth = 4;
      ctx.stroke();
      break;
    case 'fatigued_distracted':
      ctx.beginPath();
      ctx.moveTo(-22, 64);
      ctx.quadraticCurveTo(0, 60, 22, 65);
      ctx.stroke();
      break;
  }

  ctx.restore();

  // Top-left non-occluding fixture badge.
  ctx.save();
  ctx.fillStyle = 'rgba(20, 23, 28, 0.72)';
  ctx.beginPath();
  ctx.roundRect(18, 16, 154, 28, 14);
  ctx.fill();
  ctx.fillStyle = palette.accent;
  ctx.beginPath();
  ctx.arc(33, 30, 5, 0, Math.PI * 2);
  ctx.fill();
  ctx.fillStyle = '#f4f6f9';
  ctx.font = '600 12px ui-monospace, SFMono-Regular, Menlo, monospace';
  ctx.textBaseline = 'middle';
  ctx.fillText(`FIXTURE  T+${stage.offsetSec}s`, 46, 30);
  ctx.restore();

  // Bottom strip outside the face area for easy stage verification.
  ctx.save();
  ctx.fillStyle = 'rgba(18, 22, 28, 0.8)';
  ctx.fillRect(0, h - 56, w, 56);
  ctx.fillStyle = palette.accent;
  ctx.fillRect(0, h - 56, 6, 56);
  ctx.fillStyle = '#ffffff';
  ctx.font = '600 16px system-ui, -apple-system, sans-serif';
  ctx.textBaseline = 'top';
  ctx.fillText(stage.title, 20, h - 46);
  ctx.fillStyle = 'rgba(255, 255, 255, 0.78)';
  ctx.font = '400 12px ui-monospace, SFMono-Regular, Menlo, monospace';
  ctx.fillText(stage.label, 20, h - 23);
  ctx.restore();
}

function loadImage(dataUrl: string): Promise<HTMLImageElement> {
  return new Promise((resolve, reject) => {
    const img = new Image();
    img.onload = () => resolve(img);
    img.onerror = () => reject(new Error('Failed to load custom fixture image'));
    img.src = dataUrl;
  });
}

/**
 * Reproducible 4-stage synthetic face deck for Tone Director experiments.
 * Renders 640x480 JPEG frames on an offscreen <canvas> using either user-uploaded
 * stage portraits or clean stylized expression fixtures.
 */
export class FixtureDeckRunner {
  private stages: FixtureStage[];
  private activeIndex = 0;
  private timerId: number | null = null;
  private startedAtMs = 0;
  private running = false;
  private activeCallback: FixtureFrameCallback | null = null;
  private runGeneration = 0;
  private canvas: HTMLCanvasElement | null = null;
  private ctx: CanvasRenderingContext2D | null = null;
  private customImages = new Map<string, HTMLImageElement>();
  private customImageLoads = new Map<string, Promise<HTMLImageElement | null>>();
  private customPreviewUrls = new Map<string, string>();
  private stageDataUrlCache = new Map<string, string>();

  constructor(stages?: FixtureStage[]) {
    this.stages =
      stages && stages.length > 0
        ? stages.map((stage) => ({ ...stage }))
        : createDefaultFixtureStages();
  }

  getStages(): FixtureStage[] {
    return this.stages.map((stage) => ({ ...stage }));
  }

  getActiveIndex(): number {
    return this.activeIndex;
  }

  getActiveStage(): FixtureStage {
    const stage = this.stages[this.activeIndex] ?? this.stages[0];
    return { ...stage };
  }

  isRunning(): boolean {
    return this.running;
  }

  start(intervalMs: number, onFrame: FixtureFrameCallback): void {
    this.stop();
    const safeInterval = Math.max(100, Math.floor(intervalMs));
    this.activeIndex = 0;
    this.startedAtMs = Date.now();
    this.running = true;
    this.activeCallback = onFrame;
    const generation = ++this.runGeneration;

    const tick = () => {
      if (!this.running || generation !== this.runGeneration) {
        return;
      }
      const elapsedSec = Math.max(0, (Date.now() - this.startedAtMs) / 1000);
      this.activeIndex = this.resolveStageIndex(elapsedSec);
      void this.emitCurrentFrame(elapsedSec, generation);
    };

    tick();
    this.timerId = window.setInterval(tick, safeInterval);
  }

  stop(): void {
    if (this.timerId !== null) {
      window.clearInterval(this.timerId);
      this.timerId = null;
    }
    this.running = false;
    this.activeCallback = null;
    this.runGeneration += 1;
  }

  stepTo(index: number): FixtureStage {
    const clamped = Math.max(0, Math.min(this.stages.length - 1, Math.floor(index)));
    this.activeIndex = clamped;
    const stage = this.stages[clamped];

    if (this.running) {
      this.startedAtMs = Date.now() - stage.offsetSec * 1000;
      void this.emitCurrentFrame(stage.offsetSec, this.runGeneration);
    }

    return { ...stage };
  }

  async setCustomImage(stageId: string, dataUrl?: string): Promise<void> {
    const stage = this.stages.find((entry) => entry.id === stageId);
    if (!stage) {
      return;
    }

    this.stageDataUrlCache.delete(stageId);
    this.customPreviewUrls.delete(stageId);

    if (!dataUrl) {
      delete stage.customDataUrl;
      this.customImages.delete(stageId);
      this.customImageLoads.delete(stageId);
      return;
    }

    stage.customDataUrl = dataUrl;
    const pending = loadImage(dataUrl)
      .then((img) => {
        if (stage.customDataUrl === dataUrl) {
          this.customImages.set(stageId, img);
          const rendered = this.renderToJpegDataUrl(stage, img);
          this.customPreviewUrls.set(stageId, rendered);
          this.stageDataUrlCache.set(stageId, rendered);
        }
        return img;
      })
      .catch(() => {
        if (stage.customDataUrl === dataUrl) {
          this.customImages.delete(stageId);
        }
        return null;
      });

    this.customImageLoads.set(stageId, pending);
    await pending;
  }

  getStagePreviewUrl(stageId: string): string {
    const stage = this.stages.find((entry) => entry.id === stageId);
    if (!stage) {
      return '';
    }

    const customImg = this.customImages.get(stageId);
    if (stage.customDataUrl && customImg) {
      const cachedCustom = this.customPreviewUrls.get(stageId);
      if (cachedCustom) {
        return cachedCustom;
      }
      const rendered = this.renderToJpegDataUrl(stage, customImg);
      this.customPreviewUrls.set(stageId, rendered);
      this.stageDataUrlCache.set(stageId, rendered);
      return rendered;
    }

    if (stage.customDataUrl && !customImg) {
      return stage.customDataUrl;
    }

    const cached = this.stageDataUrlCache.get(stageId);
    if (cached) {
      return cached;
    }

    const rendered = this.renderToJpegDataUrl(stage);
    this.stageDataUrlCache.set(stageId, rendered);
    return rendered;
  }

  renderStageBase64(stageId?: string): string {
    const stage = stageId
      ? this.stages.find((entry) => entry.id === stageId)
      : this.stages[this.activeIndex];
    if (!stage) {
      return '';
    }
    const dataUrl = this.getStagePreviewUrl(stage.id);
    if (dataUrl.startsWith(JPEG_DATA_URL_PREFIX)) {
      return dataUrl.slice(JPEG_DATA_URL_PREFIX.length);
    }
    return stripJpegPrefix(this.renderToJpegDataUrl(stage));
  }

  private resolveStageIndex(elapsedSec: number): number {
    let resolved = 0;
    for (let i = 0; i < this.stages.length; i += 1) {
      if (elapsedSec >= this.stages[i].offsetSec) {
        resolved = i;
      }
    }
    return resolved;
  }

  private async emitCurrentFrame(elapsedSec: number, generation: number): Promise<void> {
    const stageIndex = this.activeIndex;
    const stage = this.stages[stageIndex];
    const callback = this.activeCallback;
    if (!stage || !callback) {
      return;
    }

    let customImg = this.customImages.get(stage.id);
    if (stage.customDataUrl && !customImg) {
      const pending = this.customImageLoads.get(stage.id);
      if (pending) {
        const loaded = await pending;
        if (!this.running || generation !== this.runGeneration) {
          return;
        }
        customImg = loaded ?? undefined;
      }
    }

    const dataUrl = customImg
      ? this.renderToJpegDataUrl(stage, customImg)
      : this.getStagePreviewUrl(stage.id);
    const imageBase64 = stripJpegPrefix(dataUrl);

    if (!this.running || generation !== this.runGeneration) {
      return;
    }

    callback({
      stage: { ...stage },
      stageIndex,
      imageBase64,
      mimeType: 'image/jpeg',
      elapsedSec,
      isCustomImage: Boolean(customImg),
    });
  }

  private ensureCanvas(): { canvas: HTMLCanvasElement; ctx: CanvasRenderingContext2D } {
    if (!this.canvas || !this.ctx) {
      const canvas = document.createElement('canvas');
      canvas.width = FIXTURE_WIDTH;
      canvas.height = FIXTURE_HEIGHT;
      const ctx = canvas.getContext('2d');
      if (!ctx) {
        throw new Error('Could not acquire 2D canvas context for FixtureDeckRunner');
      }
      this.canvas = canvas;
      this.ctx = ctx;
    }
    return { canvas: this.canvas, ctx: this.ctx };
  }

  private renderToJpegDataUrl(stage: FixtureStage, customImage?: HTMLImageElement): string {
    const { canvas, ctx } = this.ensureCanvas();
    ctx.clearRect(0, 0, FIXTURE_WIDTH, FIXTURE_HEIGHT);
    if (customImage) {
      drawCoverImage(ctx, customImage, FIXTURE_WIDTH, FIXTURE_HEIGHT);
    } else {
      drawStylizedStage(ctx, stage);
    }
    return canvas.toDataURL('image/jpeg', JPEG_QUALITY);
  }
}
