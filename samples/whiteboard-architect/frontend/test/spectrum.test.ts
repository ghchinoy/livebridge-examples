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

import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  createSpectrumController,
  type SpectrumAnalyserLike,
  type SpectrumPalette,
} from '../src/spectrum.ts';

interface FillRectCall {
  fillStyle: string;
  x: number;
  y: number;
  w: number;
  h: number;
}

function createHarness() {
  const fillStyleAssignments: string[] = [];
  const fillRectCalls: FillRectCall[] = [];
  let currentFillStyle = '';

  const ctx = {
    get fillStyle(): string {
      return currentFillStyle;
    },
    set fillStyle(value: string) {
      currentFillStyle = value;
      fillStyleAssignments.push(value);
    },
    fillRect(x: number, y: number, w: number, h: number): void {
      fillRectCalls.push({ fillStyle: currentFillStyle, x, y, w, h });
    },
  };

  let nextFrameId = 1;
  const scheduledFrames = new Map<number, FrameRequestCallback>();
  const cancelledFrameIds: number[] = [];

  let palette: SpectrumPalette = {
    surfaceDim: '#f1f5f9',
    outline: '#64748b',
    accent: '#1d4ed8',
  };
  let bins = new Uint8Array(64);
  let analyser: SpectrumAnalyserLike | null = null;
  let playing = false;
  let muted = false;
  let hidden = false;

  const mockAnalyser: SpectrumAnalyserLike = {
    getByteFrequencyData(target) {
      target.set(bins.subarray(0, target.length));
    },
  };

  const controller = createSpectrumController({
    canvas: { width: 380, height: 44 },
    ctx,
    getPalette: () => palette,
    getAnalyser: () => analyser,
    isPlaying: () => playing,
    isMuted: () => muted,
    isHidden: () => hidden,
    requestFrame: (cb) => {
      const id = nextFrameId++;
      scheduledFrames.set(id, cb);
      return id;
    },
    cancelFrame: (id) => {
      cancelledFrameIds.push(id);
      scheduledFrames.delete(id);
    },
  });

  function flushNextFrame(): boolean {
    const first = scheduledFrames.entries().next();
    if (first.done) return false;
    const [id, cb] = first.value;
    scheduledFrames.delete(id);
    cb(performance.now());
    return true;
  }

  function clearDrawLogs(): void {
    fillStyleAssignments.length = 0;
    fillRectCalls.length = 0;
  }

  return {
    controller,
    mockAnalyser,
    fillStyleAssignments,
    fillRectCalls,
    scheduledFrames,
    cancelledFrameIds,
    flushNextFrame,
    clearDrawLogs,
    setPalette(next: SpectrumPalette) {
      palette = next;
    },
    setAnalyser(next: SpectrumAnalyserLike | null) {
      analyser = next;
    },
    setPlaying(next: boolean) {
      playing = next;
    },
    setMuted(next: boolean) {
      muted = next;
    },
    setHidden(next: boolean) {
      hidden = next;
    },
    setBins(values: Record<number, number>) {
      bins = new Uint8Array(64);
      for (const [idx, val] of Object.entries(values)) {
        bins[Number(idx)] = val;
      }
    },
  };
}

describe('createSpectrumController', () => {
  it('paints idle background once at startup and schedules zero frames', () => {
    const h = createHarness();

    h.controller.paintIdle();

    assert.equal(h.controller.isRunning, false);
    assert.equal(h.scheduledFrames.size, 0);
    assert.equal(h.fillRectCalls.length, 1);
    assert.deepEqual(h.fillRectCalls[0], {
      fillStyle: '#f1f5f9',
      x: 0,
      y: 0,
      w: 380,
      h: 44,
    });
  });

  it('starts loop when isPlaying becomes true without scheduling duplicate RAFs', () => {
    const h = createHarness();
    h.setAnalyser(h.mockAnalyser);
    h.setPlaying(true);

    h.controller.syncPlayback();
    h.controller.syncPlayback();
    h.controller.start();

    assert.equal(h.controller.isRunning, true);
    assert.equal(h.scheduledFrames.size, 1);
  });

  it('sets bar fillStyle once per frame, skips zero bins, and uses outline color when muted', () => {
    const h = createHarness();
    h.setAnalyser(h.mockAnalyser);
    h.setPlaying(true);
    h.setBins({ 0: 128, 5: 255, 31: 64, 40: 255 }); // bin 40 is outside 0..31

    h.controller.syncPlayback();
    h.clearDrawLogs();
    assert.equal(h.flushNextFrame(), true);

    // 1 background fillStyle + 1 bar fillStyle (not 32 per-bar assignments)
    assert.deepEqual(h.fillStyleAssignments, ['#f1f5f9', '#1d4ed8']);
    // 1 background fillRect + 3 non-zero bars
    assert.equal(h.fillRectCalls.length, 4);
    assert.equal(h.fillRectCalls[1].fillStyle, '#1d4ed8');
    assert.equal(h.controller.isRunning, true);

    // Audio-Reactive Mute switches bar color to outline while continuing to animate
    h.setMuted(true);
    h.clearDrawLogs();
    assert.equal(h.flushNextFrame(), true);
    assert.deepEqual(h.fillStyleAssignments, ['#f1f5f9', '#64748b']);
    assert.equal(h.fillRectCalls.length, 4);
    assert.equal(h.fillRectCalls[1].fillStyle, '#64748b');
    assert.equal(h.controller.isRunning, true);
  });

  it('continues animating during smoothing decay after isPlaying turns false and stops on all-zero frame', () => {
    const h = createHarness();
    h.setAnalyser(h.mockAnalyser);
    h.setPlaying(true);
    h.setBins({ 2: 120 });
    h.controller.syncPlayback();

    // Active frame
    assert.equal(h.flushNextFrame(), true);
    assert.equal(h.controller.isRunning, true);

    // Playback ends, but smoothing tail still has non-zero bin
    h.setPlaying(false);
    h.setBins({ 2: 24 });
    h.controller.syncPlayback();
    assert.equal(h.controller.isRunning, true);

    h.clearDrawLogs();
    assert.equal(h.flushNextFrame(), true);
    assert.equal(h.fillRectCalls.length, 2); // background + 1 decaying bar
    assert.equal(h.controller.isRunning, true);

    // Next frame: all 32 bins have decayed to 0 -> paints clean background and stops
    h.setBins({});
    h.clearDrawLogs();
    assert.equal(h.flushNextFrame(), true);
    assert.equal(h.fillRectCalls.length, 1); // clean idle background only
    assert.equal(h.controller.isRunning, false);
    assert.equal(h.scheduledFrames.size, 0);
  });

  it('repaints idle background once on theme change when stopped, and defers to loop when running', () => {
    const h = createHarness();
    h.setPalette({
      surfaceDim: '#0d131f',
      outline: '#8496ae',
      accent: '#60a5fa',
    });

    h.controller.onThemeChange();
    assert.equal(h.fillRectCalls.length, 1);
    assert.equal(h.fillRectCalls[0].fillStyle, '#0d131f');
    assert.equal(h.scheduledFrames.size, 0);

    // When running, onThemeChange does not paint an extra idle frame; next active frame uses new palette
    h.setAnalyser(h.mockAnalyser);
    h.setPlaying(true);
    h.setBins({ 1: 100 });
    h.controller.syncPlayback();
    h.clearDrawLogs();

    h.setPalette({
      surfaceDim: '#111827',
      outline: '#94a3b8',
      accent: '#38bdf8',
    });
    h.controller.onThemeChange();
    assert.equal(h.fillRectCalls.length, 0);

    assert.equal(h.flushNextFrame(), true);
    assert.deepEqual(h.fillStyleAssignments, ['#111827', '#38bdf8']);
  });

  it('cancels RAF and paints idle background when analyser becomes null (disconnect)', () => {
    const h = createHarness();
    h.setAnalyser(h.mockAnalyser);
    h.setPlaying(true);
    h.controller.syncPlayback();
    assert.equal(h.controller.isRunning, true);

    h.clearDrawLogs();
    h.setPlaying(false);
    h.setAnalyser(null);
    h.controller.syncPlayback();

    assert.equal(h.controller.isRunning, false);
    assert.equal(h.scheduledFrames.size, 0);
    assert.equal(h.cancelledFrameIds.length, 1);
    assert.equal(h.fillRectCalls.length, 1);
    assert.equal(h.fillRectCalls[0].fillStyle, '#f1f5f9');
  });

  it('pauses on visibilitychange hidden, resumes on visible if playing, and stops on pagehide', () => {
    const h = createHarness();
    h.setAnalyser(h.mockAnalyser);
    h.setPlaying(true);
    h.controller.syncPlayback();
    assert.equal(h.controller.isRunning, true);

    // Tab hidden -> cancels RAF and paints idle background
    h.clearDrawLogs();
    h.setHidden(true);
    h.controller.onVisibilityChange();
    assert.equal(h.controller.isRunning, false);
    assert.equal(h.cancelledFrameIds.length, 1);
    assert.equal(h.fillRectCalls.length, 1);

    // Tab visible while still playing -> resumes loop
    h.setHidden(false);
    h.controller.onVisibilityChange();
    assert.equal(h.controller.isRunning, true);
    assert.equal(h.scheduledFrames.size, 1);

    // pagehide -> stop() cancels RAF and paints idle background
    h.clearDrawLogs();
    h.controller.stop();
    assert.equal(h.controller.isRunning, false);
    assert.equal(h.scheduledFrames.size, 0);
    assert.equal(h.cancelledFrameIds.length, 2);
    assert.equal(h.fillRectCalls.length, 1);
  });
});
