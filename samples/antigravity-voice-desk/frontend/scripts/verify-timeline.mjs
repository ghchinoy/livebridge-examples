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

/**
 * Headless Chromium regression check & reconciliation benchmark for
 * AntigravityVoiceDesk's timeline rendering.
 *
 * Usage:
 *   npm run build && node scripts/verify-timeline.mjs
 *
 * Optional flags:
 *   --benchmark-only     Skip assertions (used for recording pre-fix baseline).
 *   --screenshot=<path>  Capture a PNG screenshot after populating steps.
 */

import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import net from 'node:net';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const FRONTEND_DIR = path.resolve(__dirname, '..');
const EXPECTED_MAX_STEPS = 200;

const args = process.argv.slice(2);
const benchmarkOnly = args.includes('--benchmark-only');
const screenshotArg = args.find((a) => a.startsWith('--screenshot='));
const screenshotPath = screenshotArg
  ? screenshotArg.slice('--screenshot='.length)
  : null;

const CHROME_BIN =
  process.env.CHROMIUM_PATH ||
  process.env.CHROME_PATH ||
  '/usr/bin/google-chrome';

function getFreePort() {
  return new Promise((resolve, reject) => {
    const server = net.createServer();
    server.unref();
    server.on('error', reject);
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      const port = typeof addr === 'object' && addr ? addr.port : 0;
      server.close(() => resolve(port));
    });
  });
}

async function waitForHttp(url, timeoutMs = 15000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      const res = await fetch(url);
      if (res.ok) return res;
    } catch {
      // retry
    }
    await new Promise((r) => setTimeout(r, 150));
  }
  throw new Error(`Timed out waiting for ${url}`);
}

class CDPClient {
  constructor(wsUrl) {
    this.ws = new WebSocket(wsUrl);
    this.nextId = 1;
    this.pending = new Map();
    this.ready = new Promise((resolve, reject) => {
      this.ws.addEventListener('open', resolve, { once: true });
      this.ws.addEventListener('error', reject, { once: true });
    });
    this.ws.addEventListener('message', (event) => {
      const msg = JSON.parse(String(event.data));
      if (msg.id && this.pending.has(msg.id)) {
        const { resolve, reject } = this.pending.get(msg.id);
        this.pending.delete(msg.id);
        if (msg.error) {
          reject(new Error(`CDP error ${msg.error.code}: ${msg.error.message}`));
        } else {
          resolve(msg.result);
        }
      }
    });
  }

  async send(method, params = {}) {
    await this.ready;
    const id = this.nextId++;
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject });
      this.ws.send(JSON.stringify({ id, method, params }));
    });
  }

  async evaluate(expression) {
    const res = await this.send('Runtime.evaluate', {
      expression,
      awaitPromise: true,
      returnByValue: true,
    });
    if (res.exceptionDetails) {
      const text =
        res.exceptionDetails.exception?.description ||
        res.exceptionDetails.text ||
        'Unknown evaluation error';
      throw new Error(`Page evaluation failed: ${text}`);
    }
    return res.result?.value;
  }

  close() {
    this.ws.close();
  }
}

async function main() {
  const vitePort = await getFreePort();
  const cdpPort = await getFreePort();
  const viteBin = path.join(FRONTEND_DIR, 'node_modules/vite/bin/vite.js');

  const vite = spawn(
    process.execPath,
    [viteBin, 'preview', '--host', '127.0.0.1', '--port', String(vitePort), '--strictPort'],
    { cwd: FRONTEND_DIR, stdio: ['ignore', 'pipe', 'pipe'] },
  );

  let chrome;
  let cdp;

  try {
    const appUrl = `http://127.0.0.1:${vitePort}/`;
    await waitForHttp(appUrl);

    chrome = spawn(
      CHROME_BIN,
      [
        '--headless=new',
        '--no-sandbox',
        '--disable-gpu',
        '--disable-dev-shm-usage',
        `--remote-debugging-port=${cdpPort}`,
        '--window-size=1440,900',
        'about:blank',
      ],
      { stdio: ['ignore', 'pipe', 'pipe'] },
    );

    const targetsRes = await waitForHttp(`http://127.0.0.1:${cdpPort}/json/list`);
    const targets = await targetsRes.json();
    const pageTarget = targets.find((t) => t.type === 'page') || targets[0];
    if (!pageTarget?.webSocketDebuggerUrl) {
      throw new Error('Could not find Chrome page target');
    }

    cdp = new CDPClient(pageTarget.webSocketDebuggerUrl);
    await cdp.send('Page.enable');
    await cdp.send('Runtime.enable');
    await cdp.send('Emulation.setDeviceMetricsOverride', {
      width: 1440,
      height: 900,
      deviceScaleFactor: 1,
      mobile: false,
    });

    await cdp.send('Page.navigate', { url: appUrl });

    // Wait for custom element to mount and finish initial render.
    const mounted = await cdp.evaluate(`(async () => {
      const deadline = Date.now() + 10000;
      while (Date.now() < deadline) {
        const el = document.querySelector('antigravity-voice-desk');
        if (el && el.shadowRoot && typeof el.updateComplete?.then === 'function') {
          await el.updateComplete;
          return true;
        }
        await new Promise((r) => setTimeout(r, 50));
      }
      return false;
    })()`);
    assert.equal(mounted, true, 'antigravity-voice-desk did not mount');

    // Run 100-step prepend benchmark + DOM identity check + MAX_STEPS cap check.
    const result = await cdp.evaluate(`(async () => {
      const el = document.querySelector('antigravity-voice-desk');
      let onCustomMessage = null;
      const origConnect = el.live.connect.bind(el.live);
      el.live.connect = async (opts) => {
        onCustomMessage = opts.onCustomMessage;
      };

      // Trigger startSession() via the real Connect Copilot button.
      const connectBtn = Array.from(
        el.shadowRoot.querySelectorAll('lustrous-button'),
      ).find((b) => b.textContent?.includes('Connect Copilot'));
      if (!connectBtn) throw new Error('Connect Copilot button not found');
      connectBtn.click();
      await new Promise((r) => setTimeout(r, 20));
      await el.updateComplete;
      if (typeof onCustomMessage !== 'function') {
        throw new Error('onCustomMessage callback was not registered');
      }

      // Seed 1 initial step with a <lustrous-code-block> to track DOM identity.
      onCustomMessage({
        type: 'sandbox_step',
        jobId: 'ag-1',
        kind: 'completed',
        detail: 'Initial seed step',
        output: 'seed output line 0',
      });
      await el.updateComplete;

      const initialCodeBlock = el.shadowRoot.querySelector('lustrous-code-block');
      if (!initialCodeBlock) {
        throw new Error('Expected initial <lustrous-code-block> to render');
      }

      // Prepend 100 synthetic sandbox_step events and measure cumulative update time.
      const trackedBlocks = [initialCodeBlock];
      const t0 = performance.now();
      for (let i = 1; i <= 100; i++) {
        const hasOutput = i % 5 === 0;
        onCustomMessage({
          type: 'sandbox_step',
          jobId: 'ag-' + (Math.floor(i / 4) + 1),
          kind: hasOutput ? 'completed' : 'code_execution',
          detail: 'Step ' + i + ': executing synthetic workload',
          ...(hasOutput ? { output: 'stdout for step ' + i + '\\nresult=' + (i * 2) } : {}),
        });
        await el.updateComplete;
        if (hasOutput) {
          const newestBlock = el.shadowRoot.querySelector('lustrous-code-block');
          if (newestBlock) trackedBlocks.push(newestBlock);
        }
      }
      const elapsedMs = performance.now() - t0;

      const currentBlocks = Array.from(
        el.shadowRoot.querySelectorAll('lustrous-code-block'),
      );
      const preservedCount = trackedBlocks.filter((b) =>
        currentBlocks.includes(b),
      ).length;
      const initialBlockPreserved = currentBlocks.includes(initialCodeBlock);

      // Push 150 more steps (total 251) to verify MAX_STEPS capping.
      for (let i = 101; i <= 250; i++) {
        onCustomMessage({
          type: 'sandbox_step',
          jobId: 'ag-cap',
          kind: i % 10 === 0 ? 'completed' : 'code_execution',
          detail: 'Step ' + i + ': cap verification',
          ...(i % 10 === 0 ? { output: 'cap stdout ' + i } : {}),
        });
      }
      await el.updateComplete;

      const stepsLengthAfter251 = el.steps.length;
      const domItemsAfter251 = el.shadowRoot.querySelectorAll(
        'lustrous-timeline-item',
      ).length;
      const newestDetail = el.steps[0]?.detail ?? '';
      const oldestDetail = el.steps[el.steps.length - 1]?.detail ?? '';
      const maxIdBeforeRestart = el.steps[0]?.id ?? null;

      // Verify session restart clears steps without resetting nextStepId.
      connectBtn.click();
      await new Promise((r) => setTimeout(r, 20));
      await el.updateComplete;
      const stepsLengthAfterRestart = el.steps.length;
      onCustomMessage({
        type: 'sandbox_step',
        jobId: 'ag-restart',
        kind: 'completed',
        detail: 'Post-restart step',
        output: 'restart stdout',
      });
      await el.updateComplete;
      const postRestartId = el.steps[0]?.id ?? null;

      // Repopulate a few representative steps for optional screenshot.
      onCustomMessage({
        type: 'sandbox_step',
        jobId: 'ag-2',
        kind: 'code_execution',
        detail: 'Step 1: computing first 35 prime gaps in Python',
      });
      onCustomMessage({
        type: 'sandbox_step',
        jobId: 'ag-2',
        kind: 'completed',
        detail: 'Sandbox interaction completed',
        output: 'Computed 35 prime gaps. Max gap = 14 (between 113 and 127). Saved workspace/primes.png',
      });
      await el.updateComplete;

      el.live.connect = origConnect;

      return {
        elapsedMs: Number(elapsedMs.toFixed(2)),
        trackedBlockCount: trackedBlocks.length,
        preservedCount,
        initialBlockPreserved,
        stepsLengthAfter251,
        domItemsAfter251,
        newestDetail,
        oldestDetail,
        maxIdBeforeRestart,
        stepsLengthAfterRestart,
        postRestartId,
      };
    })()`);

    console.log(JSON.stringify(result, null, 2));

    if (screenshotPath) {
      const { data } = await cdp.send('Page.captureScreenshot', {
        format: 'png',
      });
      fs.writeFileSync(screenshotPath, Buffer.from(data, 'base64'));
      console.log(`Saved screenshot to ${screenshotPath}`);
    }

    if (!benchmarkOnly) {
      assert.equal(
        result.initialBlockPreserved,
        true,
        'Initial <lustrous-code-block> reference should remain identical after prepends',
      );
      assert.equal(
        result.preservedCount,
        result.trackedBlockCount,
        `Expected all ${result.trackedBlockCount} <lustrous-code-block> references to stay identical, got ${result.preservedCount}`,
      );
      assert.ok(
        result.stepsLengthAfter251 <= EXPECTED_MAX_STEPS,
        `steps.length (${result.stepsLengthAfter251}) exceeded MAX_STEPS (${EXPECTED_MAX_STEPS})`,
      );
      assert.equal(
        result.stepsLengthAfter251,
        EXPECTED_MAX_STEPS,
        `Expected steps.length to cap at ${EXPECTED_MAX_STEPS}, got ${result.stepsLengthAfter251}`,
      );
      assert.equal(
        result.domItemsAfter251,
        EXPECTED_MAX_STEPS,
        `Expected ${EXPECTED_MAX_STEPS} rendered <lustrous-timeline-item> elements, got ${result.domItemsAfter251}`,
      );
      assert.equal(
        result.newestDetail,
        'Step 250: cap verification',
        'Newest step should remain at index 0',
      );
      assert.equal(
        result.oldestDetail,
        'Step 51: executing synthetic workload',
        'Oldest tail entries beyond MAX_STEPS should be dropped',
      );
      assert.equal(
        result.stepsLengthAfterRestart,
        0,
        'startSession() should clear steps',
      );
      assert.ok(
        typeof result.maxIdBeforeRestart === 'number' &&
          typeof result.postRestartId === 'number' &&
          result.postRestartId > result.maxIdBeforeRestart,
        `Expected monotonic step id across session restart (${result.maxIdBeforeRestart} -> ${result.postRestartId})`,
      );
      console.log('All timeline regression assertions passed.');
    }
  } finally {
    if (cdp) cdp.close();
    if (chrome && !chrome.killed) chrome.kill('SIGTERM');
    if (vite && !vite.killed) vite.kill('SIGTERM');
  }
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
