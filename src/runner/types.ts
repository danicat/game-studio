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

export type PlaytestPacingMode = 'headless' | 'copilot';

export type PlaytestRunnerAction =
  | 'get_telemetry'
  | 'set_pacing'
  | 'step_frames'
  | 'rewind_frames'
  | 'inject_input'
  | 'snapshot_save'
  | 'snapshot_list'
  | 'snapshot_restore'
  | 'snapshot_delete'
  | 'dvr_start'
  | 'dvr_stop'
  | 'capture_screenshot'
  | 'replay_timeline';

export interface RunnerReloadReplayPlan {
  targetFrame: number;
  timeline: Array<{ frameIndex: number; action: PlaytestInputAction }>;
  snapshots: { seq: number; snapshots: unknown[] };
  pacingMode: PlaytestPacingMode;
  pace: number;
  dvrRecording: boolean;
}

export interface PlaytestInputAction {
  kind: 'key' | 'mouse' | 'gamepad' | 'clear';
  action?: string;
  frame?: number;
  durationFrames?: number;
  // Keyboard fields
  code?: string;
  key?: string;
  shiftKey?: boolean;
  ctrlKey?: boolean;
  altKey?: boolean;
  metaKey?: boolean;
  // Mouse / Pointer fields
  x?: number;
  y?: number;
  normalized?: boolean;
  button?: number | 'left' | 'middle' | 'right';
  deltaX?: number;
  deltaY?: number;
  // Gamepad fields
  buttons?: Record<string, boolean | number>;
  axes?:
    | number[]
    | {
        leftX?: number;
        leftY?: number;
        rightX?: number;
        rightY?: number;
      };
}

export interface PlaytestActiveInputs {
  keys: string[];
  mouse: {
    x: number;
    y: number;
    buttons: number;
  };
  gamepad: {
    connected: boolean;
    buttons: Record<string, number>;
    axes: number[];
  };
}

export interface PlaytestViewportMeta {
  width: number;
  height: number;
  nativeWidth: number;
  nativeHeight: number;
  scaleFactor: number;
}

export interface PlaytestSnapshotSummary {
  id: string;
  name: string;
  frameIndex: number;
  simTimeMs: number;
  createdAt: string;
  notes?: string;
  viewport: {
    width: number;
    height: number;
  };
  thumbnailDataUrl?: string;
  hasStateHook: boolean;
}

export interface PlaytestDvrStatus {
  recording: boolean;
  startFrame: number;
  endFrame: number;
  totalFrames: number;
  durationSec: number;
  startChunkIndex: number;
  endChunkIndex: number;
}

export interface PlaytestTelemetry {
  running: boolean;
  paused: boolean;
  frameIndex: number;
  simTimeMs: number;
  pacingMode: PlaytestPacingMode;
  pace: number;
  activeInputs: PlaytestActiveInputs;
  snapshots: PlaytestSnapshotSummary[];
  dvr: PlaytestDvrStatus;
  viewport: PlaytestViewportMeta;
}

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
  initialPaused?: boolean;
  pacingMode?: PlaytestPacingMode;
  pace?: number;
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
    | 'FOCUS_CHANGE'
    | 'COMMAND_RESULT'
    | 'TELEMETRY';
  stage?: RunnerBootStage;
  requestId?: number;
  ok?: boolean;
  error?: string;
  telemetry?: PlaytestTelemetry;
  snapshot?: PlaytestSnapshotSummary;
  snapshots?: PlaytestSnapshotSummary[];
  screenshotDataUrl?: string;
  dvr?: PlaytestDvrStatus;
  needsReloadReplay?: RunnerReloadReplayPlan;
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
    | 'TEARDOWN'
    | 'EXEC';
  paused?: boolean;
  muted?: boolean;
  requestId?: number;
  code?: string;
  key?: string;
  keyEventType?: 'keydown' | 'keyup';
  action?: PlaytestRunnerAction;
  params?: Record<string, unknown>;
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

  const pacingMode: PlaytestPacingMode =
    parsed.pacingMode === 'headless' ? 'headless' : 'copilot';
  const rawPace = typeof parsed.pace === 'number' && Number.isFinite(parsed.pace) ? parsed.pace : 1;
  const pace = Math.max(0.1, Math.min(4.0, rawPace));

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
    initialPaused: Boolean(parsed.initialPaused),
    pacingMode,
    pace,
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
