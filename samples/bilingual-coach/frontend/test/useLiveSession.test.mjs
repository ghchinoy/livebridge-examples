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
import { createRequire } from 'node:module';
import test from 'node:test';

// Minimal DOM shim sufficient for React 19 createRoot + act without extra deps.
class MiniNode {
  constructor(nodeType, nodeName) {
    this.nodeType = nodeType;
    this.nodeName = nodeName;
    this.childNodes = [];
    this.parentNode = null;
    this.ownerDocument = null;
    this._listeners = new Map();
  }
  get firstChild() {
    return this.childNodes[0] ?? null;
  }
  get lastChild() {
    return this.childNodes[this.childNodes.length - 1] ?? null;
  }
  get nextSibling() {
    if (!this.parentNode) return null;
    const idx = this.parentNode.childNodes.indexOf(this);
    return idx >= 0 ? (this.parentNode.childNodes[idx + 1] ?? null) : null;
  }
  appendChild(child) {
    if (child.parentNode) child.parentNode.removeChild(child);
    child.parentNode = this;
    child.ownerDocument =
      this.ownerDocument ?? (this.nodeType === 9 ? this : null);
    this.childNodes.push(child);
    return child;
  }
  insertBefore(child, ref) {
    if (!ref) return this.appendChild(child);
    if (child.parentNode) child.parentNode.removeChild(child);
    const idx = this.childNodes.indexOf(ref);
    child.parentNode = this;
    child.ownerDocument =
      this.ownerDocument ?? (this.nodeType === 9 ? this : null);
    if (idx >= 0) this.childNodes.splice(idx, 0, child);
    else this.childNodes.push(child);
    return child;
  }
  removeChild(child) {
    const idx = this.childNodes.indexOf(child);
    if (idx >= 0) this.childNodes.splice(idx, 1);
    child.parentNode = null;
    return child;
  }
  addEventListener(type, fn) {
    if (!this._listeners.has(type)) this._listeners.set(type, new Set());
    this._listeners.get(type).add(fn);
  }
  removeEventListener(type, fn) {
    this._listeners.get(type)?.delete(fn);
  }
  dispatchEvent() {
    return true;
  }
}

class MiniElement extends MiniNode {
  constructor(tagName, ownerDocument) {
    super(1, tagName.toUpperCase());
    this.tagName = tagName.toUpperCase();
    this.ownerDocument = ownerDocument;
    this.attributes = new Map();
    this.style = {};
    this.namespaceURI = 'http://www.w3.org/1999/xhtml';
  }
  setAttribute(name, value) {
    this.attributes.set(name, String(value));
  }
  getAttribute(name) {
    return this.attributes.get(name) ?? null;
  }
  removeAttribute(name) {
    this.attributes.delete(name);
  }
  set textContent(v) {
    this.childNodes = [];
    if (v !== '' && v != null) {
      this.appendChild(new MiniText(String(v), this.ownerDocument));
    }
  }
  get textContent() {
    return this.childNodes.map((c) => c.textContent ?? c.nodeValue ?? '').join('');
  }
}

class MiniText extends MiniNode {
  constructor(text, ownerDocument) {
    super(3, '#text');
    this.nodeValue = text;
    this.ownerDocument = ownerDocument;
  }
  get textContent() {
    return this.nodeValue;
  }
  set textContent(v) {
    this.nodeValue = String(v);
  }
}

class MiniComment extends MiniNode {
  constructor(text, ownerDocument) {
    super(8, '#comment');
    this.nodeValue = text;
    this.ownerDocument = ownerDocument;
  }
}

class MiniDocument extends MiniNode {
  constructor() {
    super(9, '#document');
    this.ownerDocument = this;
    this.documentElement = new MiniElement('html', this);
    this.head = new MiniElement('head', this);
    this.body = new MiniElement('body', this);
    this.documentElement.appendChild(this.head);
    this.documentElement.appendChild(this.body);
    this.defaultView = globalThis;
  }
  createElement(tag) {
    return new MiniElement(tag, this);
  }
  createElementNS(_ns, tag) {
    return new MiniElement(tag, this);
  }
  createTextNode(text) {
    return new MiniText(text, this);
  }
  createComment(text) {
    return new MiniComment(text, this);
  }
}

const doc = new MiniDocument();
globalThis.window = globalThis;
globalThis.document = doc;
globalThis.HTMLElement = MiniElement;
globalThis.HTMLIFrameElement = class HTMLIFrameElement extends MiniElement {};
globalThis.Node = MiniNode;
globalThis.IS_REACT_ACT_ENVIRONMENT = true;

const require = createRequire(new URL('../package.json', import.meta.url));
const React = require('react');
const { createRoot } = require('react-dom/client');
const { StrictMode, act, createElement } = React;

const { useLiveSession, useMicLevel } = await import(
  '../src/useLiveSession.ts'
);

function mount(element) {
  const container = doc.createElement('div');
  const root = createRoot(container);
  act(() => {
    root.render(element);
  });
  return {
    container,
    unmount() {
      act(() => {
        root.unmount();
      });
    },
  };
}

test('468 rms events cause 0 CoachApp/useLiveSession re-renders and 0 MicLevelMeter renders during silence', () => {
  let coachRenders = 0;
  let meterRenders = 0;
  let latestLevel = -1;
  let sessionRef = null;

  function MicLevelMeter({ session }) {
    meterRenders++;
    const level = useMicLevel(session);
    latestLevel = level;
    return createElement('lustrous-progress-bar', {
      value: level,
      tone: 'accent',
      label: 'Microphone input level',
      decorative: true,
    });
  }

  function CoachAppHarness() {
    coachRenders++;
    const { session, status } = useLiveSession({ mode: 'audio' });
    sessionRef = session;
    return createElement(
      'div',
      { 'data-status': status },
      createElement(MicLevelMeter, { session }),
    );
  }

  const mounted = mount(createElement(CoachAppHarness));
  assert.equal(latestLevel, 0);

  // Reset counters after initial mount.
  coachRenders = 0;
  meterRenders = 0;

  // Simulate 60 seconds of soft-muted silence at 7.8125 Hz (468 ticks).
  for (let i = 0; i < 468; i++) {
    act(() => {
      sessionRef.micRms = 0;
      sessionRef.dispatchEvent(new CustomEvent('rms', { detail: 0 }));
    });
  }
  assert.equal(coachRenders, 0, 'CoachApp must not re-render on silent rms');
  assert.equal(
    meterRenders,
    0,
    'MicLevelMeter must not re-render when quantized level stays 0',
  );

  // Simulate 60 seconds of active speech at 7.8125 Hz (468 ticks).
  for (let i = 0; i < 468; i++) {
    act(() => {
      sessionRef.micRms = 0.05 + 0.3 * Math.abs(Math.sin(i * 0.37));
      sessionRef.dispatchEvent(
        new CustomEvent('rms', { detail: sessionRef.micRms }),
      );
    });
  }
  assert.equal(coachRenders, 0, 'CoachApp must not re-render on active rms');
  assert.ok(
    meterRenders > 0 && meterRenders <= 468,
    `MicLevelMeter should update only on quantized changes (got ${meterRenders})`,
  );

  mounted.unmount();
});

test('useMicLevel quantizes active levels, clamps out-of-range values, and resets to 0 on change', () => {
  let meterRenders = 0;
  let latestLevel = -1;
  let sessionRef = null;

  function MicLevelMeter({ session }) {
    meterRenders++;
    latestLevel = useMicLevel(session);
    return createElement('lustrous-progress-bar', { value: latestLevel });
  }

  function Harness() {
    const { session } = useLiveSession({ mode: 'audio' });
    sessionRef = session;
    return createElement(MicLevelMeter, { session });
  }

  const mounted = mount(createElement(Harness));
  assert.equal(latestLevel, 0);
  meterRenders = 0;

  // Active level: 0.25 * 260 = 65.
  act(() => {
    sessionRef.micRms = 0.25;
    sessionRef.dispatchEvent(new CustomEvent('rms', { detail: 0.25 }));
  });
  assert.equal(latestLevel, 65);
  assert.equal(meterRenders, 1);

  // Same quantized integer (0.251 * 260 = 65.26 -> rounds to 65) should skip re-render.
  act(() => {
    sessionRef.micRms = 0.251;
    sessionRef.dispatchEvent(new CustomEvent('rms', { detail: 0.251 }));
  });
  assert.equal(latestLevel, 65);
  assert.equal(meterRenders, 1);

  // Over-range value clamps to 100.
  act(() => {
    sessionRef.micRms = 0.9;
    sessionRef.dispatchEvent(new CustomEvent('rms', { detail: 0.9 }));
  });
  assert.equal(latestLevel, 100);
  assert.equal(meterRenders, 2);

  // Negative value clamps to 0.
  act(() => {
    sessionRef.micRms = -0.15;
    sessionRef.dispatchEvent(new CustomEvent('rms', { detail: -0.15 }));
  });
  assert.equal(latestLevel, 0);
  assert.equal(meterRenders, 3);

  // Raise level again, then simulate mic stop: LiveSession sets micRms = 0 and dispatches 'change' without 'rms'.
  act(() => {
    sessionRef.micRms = 0.2;
    sessionRef.dispatchEvent(new CustomEvent('rms', { detail: 0.2 }));
  });
  assert.equal(latestLevel, 52);

  act(() => {
    sessionRef.micRms = 0;
    sessionRef.dispatchEvent(new Event('change'));
  });
  assert.equal(latestLevel, 0, 'useMicLevel must reset to 0 on change event');

  mounted.unmount();
});

test('MicLevelMeter under StrictMode removes rms and change listeners on unmount without disconnecting session', () => {
  const added = { rms: 0, change: 0 };
  const removed = { rms: 0, change: 0 };
  let disconnectCalls = 0;

  const fakeSession = new EventTarget();
  fakeSession.micRms = 0;
  fakeSession.disconnect = () => {
    disconnectCalls++;
  };

  const origAdd = fakeSession.addEventListener.bind(fakeSession);
  const origRemove = fakeSession.removeEventListener.bind(fakeSession);
  fakeSession.addEventListener = (type, listener, opts) => {
    if (type in added) added[type]++;
    return origAdd(type, listener, opts);
  };
  fakeSession.removeEventListener = (type, listener, opts) => {
    if (type in removed) removed[type]++;
    return origRemove(type, listener, opts);
  };

  let latestLevel = -1;
  function MicLevelMeter({ session }) {
    latestLevel = useMicLevel(session);
    return createElement('lustrous-progress-bar', { value: latestLevel });
  }

  const mounted = mount(
    createElement(StrictMode, null, createElement(MicLevelMeter, { session: fakeSession })),
  );

  act(() => {
    fakeSession.micRms = 0.1;
    fakeSession.dispatchEvent(new CustomEvent('rms', { detail: 0.1 }));
  });
  assert.equal(latestLevel, 26);

  mounted.unmount();

  assert.equal(
    removed.rms,
    added.rms,
    'Every added rms listener must be removed on unmount',
  );
  assert.equal(
    removed.change,
    added.change,
    'Every added change listener must be removed on unmount',
  );
  assert.equal(
    disconnectCalls,
    0,
    'MicLevelMeter must never call session.disconnect()',
  );
});
