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
  type LiveSessionInit,
  type TranscriptItem,
} from '@ghchinoy/livebridge';
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from 'react';

export interface LiveSessionSnapshot {
  status: string;
  isConnecting: boolean;
  isConnected: boolean;
  isTerminating: boolean;
  isRecording: boolean;
  isMuted: boolean;
  lastWarning: string;
  transcript: TranscriptItem[];
  sessionModel: string;
}

/**
 * Idiomatic React 19 hook binding a headless `@ghchinoy/livebridge` `LiveSession`
 * instance to component state and cleaning up automatically on unmount.
 */
export function useLiveSession(init?: LiveSessionInit) {
  const sessionRef = useRef<LiveSession | null>(null);
  if (!sessionRef.current) {
    sessionRef.current = new LiveSession(init);
  }
  const session = sessionRef.current;

  const [snapshot, setSnapshot] = useState<LiveSessionSnapshot>(() =>
    readSnapshot(session),
  );

  useEffect(() => {
    const sync = () => setSnapshot(readSnapshot(session));
    session.addEventListener('change', sync);
    return () => {
      session.removeEventListener('change', sync);
      session.disconnect();
    };
  }, [session]);

  return { session, ...snapshot };
}

/**
 * Subscribes a leaf component to quantized (`0`–`100`) microphone RMS updates
 * without forcing parent session state consumers to re-render.
 */
export function useMicLevel(session: LiveSession): number {
  const subscribe = useCallback(
    (onStoreChange: () => void) => {
      session.addEventListener('rms', onStoreChange);
      session.addEventListener('change', onStoreChange);
      return () => {
        session.removeEventListener('rms', onStoreChange);
        session.removeEventListener('change', onStoreChange);
      };
    },
    [session],
  );

  const getSnapshot = useCallback(
    () => Math.max(0, Math.min(100, Math.round(session.micRms * 260))),
    [session],
  );

  return useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
}

function readSnapshot(s: LiveSession): LiveSessionSnapshot {
  return {
    status: s.status,
    isConnecting: s.isConnecting,
    isConnected: s.isConnected,
    isTerminating: s.isTerminating,
    isRecording: s.isRecording,
    isMuted: s.isMuted,
    lastWarning: s.lastWarning,
    transcript: s.transcript,
    sessionModel: s.sessionModel,
  };
}
