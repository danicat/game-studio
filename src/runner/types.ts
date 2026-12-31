/**
 * Copyright 2026 Daniela Petruzalek
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     https://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

import type { DvrInputEvent } from '../engine/Mp4Encoder.ts';

export interface RunnerBootstrapConfig {
  runnerId: number;
  demoMode: boolean;
  wasmBinaryUrl: string;
  fsBaseUrl?: string;
  fsCwd?: string;
  wasmToken?: string;
  captureIntervalMs: number;
  dvrDurationSec: number;
  initialMuted: boolean;
}

export interface RunnerTransferredFrame {
  bitmap?: ImageBitmap;
  width: number;
  height: number;
}

export interface RunnerVideoChunkMeta {
  offset: number;
  byteLength: number;
  type: 'key' | 'delta';
  timestampUs: number;
  durationUs: number;
  configIdx: number;
}

export interface RunnerDecoderConfigRecord {
  codec: string;
  codedWidth?: number;
  codedHeight?: number;
  description?: Uint8Array;
}

export interface RunnerTransferredVideoTrack {
  width: number;
  height: number;
  nativeWidth?: number;
  nativeHeight?: number;
  scaleFactor?: number;
  codec: string;
  framerate: number;
  slab: Uint8Array;
  chunks: RunnerVideoChunkMeta[];
  decoderConfigs: RunnerDecoderConfigRecord[];
}

export interface RunnerTransferredAudioTrack {
  left: Float32Array;
  right: Float32Array;
  sampleRate: number;
  startTimestampMs: number;
  endTimestampMs: number;
}

export type RunnerBootStage = 'runner_loaded' | 'fetching_wasm' | 'instantiating_wasm';

export interface RunnerChildMessage {
  source: 'playtest-runner-child';
  runnerId: number;
  type:
    | 'BOOT_STATUS'
    | 'READY'
    | 'DVR_SYNC'
    | 'LOG'
    | 'PANIC'
    | 'TOGGLE_PAUSE'
    | 'FOCUS_CHANGE';
  stage?: RunnerBootStage;
  requestId?: number;
  liveFrame?: RunnerTransferredFrame | null;
  videoTrack?: RunnerTransferredVideoTrack | null;
  audio?: RunnerTransferredAudioTrack | null;
  inputEvents?: DvrInputEvent[];
  encoderError?: string;
  level?: 'log' | 'warn' | 'error';
  text?: string;
  message?: string;
  focused?: boolean;
}

export interface RunnerParentMessage {
  source: 'playtest-runner-parent';
  runnerId: number;
  type:
    | 'SET_PAUSED'
    | 'SET_MUTED'
    | 'CAPTURE_NOW'
    | 'REQUEST_DVR_SYNC'
    | 'DISPATCH_KEY'
    | 'FOCUS_GAME'
    | 'TEARDOWN';
  paused?: boolean;
  muted?: boolean;
  requestId?: number;
  code?: string;
  key?: string;
  keyEventType?: 'keydown' | 'keyup';
}

export function parseRunnerBootstrapConfig(rawJson: string): RunnerBootstrapConfig {
  const parsed = JSON.parse(rawJson) as Partial<RunnerBootstrapConfig>;
  if (!parsed || typeof parsed !== 'object') {
    throw new Error('Runner bootstrap config is missing or invalid JSON.');
  }
  const demoMode = Boolean(parsed.demoMode);
  const wasmBinaryUrl = typeof parsed.wasmBinaryUrl === 'string' ? parsed.wasmBinaryUrl.trim() : '';
  const fsBaseUrl = typeof parsed.fsBaseUrl === 'string' ? parsed.fsBaseUrl.trim() : '';
  const fsCwd = typeof parsed.fsCwd === 'string' ? parsed.fsCwd.trim() : '';
  const wasmToken = typeof parsed.wasmToken === 'string' ? parsed.wasmToken.trim() : '';

  if (!demoMode) {
    if (!wasmBinaryUrl) {
      throw new Error('Runner bootstrap config is missing wasmBinaryUrl for non-demo launch.');
    }
    if (!wasmToken) {
      throw new Error('Runner bootstrap config is missing wasmToken for authenticated /playtest/wasm fetch.');
    }
  }

  return {
    runnerId: typeof parsed.runnerId === 'number' && parsed.runnerId >= 1 ? parsed.runnerId : 1,
    demoMode,
    wasmBinaryUrl,
    fsBaseUrl: fsBaseUrl || undefined,
    fsCwd: fsCwd || undefined,
    wasmToken: wasmToken || undefined,
    captureIntervalMs:
      typeof parsed.captureIntervalMs === 'number' && parsed.captureIntervalMs >= 1
        ? parsed.captureIntervalMs
        : 16,
    dvrDurationSec:
      typeof parsed.dvrDurationSec === 'number' && parsed.dvrDurationSec >= 5
        ? Math.min(120, Math.round(parsed.dvrDurationSec))
        : 120,
    initialMuted: Boolean(parsed.initialMuted),
  };
}

export function buildWasmFetchInit(cfg: RunnerBootstrapConfig): RequestInit {
  const token = (cfg.wasmToken || '').trim();
  if (!token) {
    throw new Error('Cannot fetch /playtest/wasm without wasmToken for X-Playtest-Token header.');
  }
  return {
    cache: 'no-store',
    headers: {
      'X-Playtest-Token': token,
    },
  };
}

/**
 * Computes an aspect-preserving centered destination rectangle to fit a resized
 * game viewport (`srcW x srcH`) into the locked DVR encoder frame (`dstW x dstH`)
 * without tearing down the VideoEncoder or clearing buffered GOPs.
 */
export function computeBlitDestRect(
  srcW: number,
  srcH: number,
  dstW: number,
  dstH: number
): { dx: number; dy: number; dw: number; dh: number } {
  if (srcW <= 0 || srcH <= 0 || dstW <= 0 || dstH <= 0) {
    return { dx: 0, dy: 0, dw: Math.max(0, dstW), dh: Math.max(0, dstH) };
  }
  const scale = Math.min(dstW / srcW, dstH / srcH);
  const dw = Math.max(1, Math.round(srcW * scale));
  const dh = Math.max(1, Math.round(srcH * scale));
  const dx = Math.floor((dstW - dw) / 2);
  const dy = Math.floor((dstH - dh) / 2);
  return { dx, dy, dw, dh };
}
