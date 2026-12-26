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

export interface SpectrumPalette {
  surfaceDim: string;
  outline: string;
  accent: string;
}

export interface SpectrumAnalyserLike {
  getByteFrequencyData(array: Uint8Array<ArrayBuffer>): void;
}

export interface SpectrumContextLike {
  fillStyle: string | CanvasGradient | CanvasPattern;
  fillRect(x: number, y: number, w: number, h: number): void;
}

export interface SpectrumCanvasLike {
  readonly width: number;
  readonly height: number;
}

export interface SpectrumControllerOptions {
  canvas: SpectrumCanvasLike;
  ctx: SpectrumContextLike;
  getPalette: () => SpectrumPalette;
  getAnalyser: () => SpectrumAnalyserLike | null;
  isPlaying: () => boolean;
  isMuted: () => boolean;
  isHidden?: () => boolean;
  isReducedMotion?: () => boolean;
  requestFrame?: (cb: FrameRequestCallback) => number;
  cancelFrame?: (id: number) => void;
}

export interface SpectrumController {
  readonly isRunning: boolean;
  paintIdle(): void;
  start(): void;
  stop(): void;
  syncPlayback(): void;
  onThemeChange(): void;
  onVisibilityChange(): void;
}

const BAR_COUNT = 32;

export function createSpectrumController(
  opts: SpectrumControllerOptions,
): SpectrumController {
  const isHidden = opts.isHidden ?? (() => document.hidden);
  const isReducedMotion =
    opts.isReducedMotion ??
    (() =>
      typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches);
  const requestFrame =
    opts.requestFrame ?? ((cb: FrameRequestCallback) => requestAnimationFrame(cb));
  const cancelFrame =
    opts.cancelFrame ?? ((id: number) => cancelAnimationFrame(id));

  const freqBins = new Uint8Array(64);
  let spectrumRafId: number | null = null;

  function paintIdle(): void {
    const c = opts.getPalette();
    opts.ctx.fillStyle = c.surfaceDim;
    opts.ctx.fillRect(0, 0, opts.canvas.width, opts.canvas.height);
  }

  function drawSpectrum(): void {
    spectrumRafId = null;
    if (isHidden() || isReducedMotion()) {
      paintIdle();
      return;
    }
    const analyser = opts.getAnalyser();
    if (!analyser) {
      paintIdle();
      return;
    }
    const c = opts.getPalette();
    opts.ctx.fillStyle = c.surfaceDim;
    opts.ctx.fillRect(0, 0, opts.canvas.width, opts.canvas.height);

    analyser.getByteFrequencyData(freqBins);
    const barW = opts.canvas.width / BAR_COUNT;
    opts.ctx.fillStyle = opts.isMuted() ? c.outline : c.accent;
    let hasSignal = false;
    for (let i = 0; i < BAR_COUNT; i++) {
      const value = freqBins[i];
      if (value === 0) continue;
      hasSignal = true;
      const h = (value / 255) * (opts.canvas.height - 6);
      opts.ctx.fillRect(i * barW + 2, opts.canvas.height - h - 2, barW - 4, h);
    }

    if (opts.isPlaying() || hasSignal) {
      spectrumRafId = requestFrame(drawSpectrum);
    }
  }

  function start(): void {
    if (spectrumRafId !== null || isHidden() || isReducedMotion()) return;
    if (!opts.getAnalyser()) return;
    spectrumRafId = requestFrame(drawSpectrum);
  }

  function stop(): void {
    if (spectrumRafId !== null) {
      cancelFrame(spectrumRafId);
      spectrumRafId = null;
    }
    paintIdle();
  }

  function syncPlayback(): void {
    const analyser = opts.getAnalyser();
    if (opts.isPlaying() && analyser) {
      start();
    } else if (!analyser && spectrumRafId !== null) {
      stop();
    }
  }

  function onThemeChange(): void {
    if (spectrumRafId === null) {
      paintIdle();
    }
  }

  function onVisibilityChange(): void {
    if (isHidden()) {
      if (spectrumRafId !== null) {
        stop();
      }
    } else if (opts.isPlaying() && opts.getAnalyser()) {
      start();
    }
  }

  return {
    get isRunning(): boolean {
      return spectrumRafId !== null;
    },
    paintIdle,
    start,
    stop,
    syncPlayback,
    onThemeChange,
    onVisibilityChange,
  };
}
