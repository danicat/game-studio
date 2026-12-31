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

import { detectActiveViewportBounds, type ViewportCropBounds } from '../engine/ViewportBounds.ts';
import { getH264CodecCandidates, LIVE_H264_PROFILES } from '../engine/H264Profiles.ts';
import { installReadOnlyWasmFS } from './wasmFs.ts';
import {
  computeIntegerScaleFactor,
  MAX_DVR_CAPTURE_SEC,
  toEvenDimension,
  type DvrInputEvent,
} from '../engine/Mp4Encoder.ts';
import {
  applyGamepadAction,
  buildInputSchedule,
  createVirtualGamepadState,
  FrameHistoryBuffer,
  mouseButtonBitmask,
  NOMINAL_FRAME_MS,
  normalizeMouseButton,
  resolveKeyboardDescriptor,
  snapshotGamepadButtons,
  SnapshotStore,
  type StoredSnapshot,
  type TimelineEntry,
} from './simulation.ts';
import {
  buildWasmFetchInit,
  computeBlitDestRect,
  parseRunnerBootstrapConfig,
  type PlaytestActiveInputs,
  type PlaytestDvrStatus,
  type PlaytestInputAction,
  type PlaytestPacingMode,
  type PlaytestRunnerAction,
  type PlaytestTelemetry,
  type RunnerBootstrapConfig,
  type RunnerChildMessage,
  type RunnerDecoderConfigRecord,
  type RunnerParentMessage,
  type RunnerReloadReplayPlan,
  type RunnerTransferredAudioTrack,
  type RunnerTransferredFrame,
  type RunnerTransferredVideoTrack,
  type RunnerVideoChunkMeta,
} from './types.ts';

declare global {
  interface Window {
    __ACTIVE_GAME_CANVAS__?: HTMLCanvasElement;
    __PLAYTEST_PAUSED__?: boolean;
    __PLAYTEST_GET_DVR_FRAMES__?: () => EncodedChunkRecord[];
    __PLAYTEST_SAVE_STATE__?: () => unknown;
    __PLAYTEST_LOAD_STATE__?: (state: unknown) => void;
    __PLAYTEST_RENDER_FRAME__?: () => void;
    webkitAudioContext?: typeof AudioContext;
    Go?: new () => {
      importObject: WebAssembly.Imports;
      run(instance: WebAssembly.Instance): Promise<void>;
    };
  }
}

interface EncodedChunkRecord {
  data: Uint8Array;
  type: 'key' | 'delta';
  timestampUs: number;
  durationUs: number;
}

interface DvrGop {
  startUs: number;
  endUs: number;
  decoderConfig: RunnerDecoderConfigRecord | null;
  chunks: EncodedChunkRecord[];
}

interface AudioChunkRecord {
  left: Float32Array;
  right: Float32Array;
  sampleRate: number;
  endTimestampMs: number;
}

interface TrackedAudioNode extends AudioNode {
  __playtestInternal?: boolean;
  __playtestMasterGain?: GainNode & TrackedAudioNode;
  __playtestTap?: ScriptProcessorNode;
}

interface TrackedAudioContext extends AudioContext {
  __playtestRegistered?: boolean;
  __playtestMasterGain?: GainNode & TrackedAudioNode;
  __playtestTapNode?: ScriptProcessorNode;
  __playtestSilentGain?: GainNode;
}

const TARGET_FPS = 60;
const MIN_FRAME_INTERVAL_MS = 15.0; // Minimum frame interval cap (~60Hz) for DVR capture pacing
const NOMINAL_FRAME_US = Math.round(1_000_000 / TARGET_FPS);
const KEYFRAME_INTERVAL = 30; // 0.5s GOPs for fast scrubbing and tight ring-buffer eviction
const MAX_AUDIO_SECONDS = MAX_DVR_CAPTURE_SEC + 2;

function toEvenClamped(val: number, maxVal: number): number {
  const cappedMax = maxVal >= 16 ? maxVal - (maxVal % 2) : Math.max(16, maxVal + (maxVal % 2));
  let v = Math.max(16, Math.round(val));
  if (v % 2 !== 0) {
    v = v + 1 <= cappedMax ? v + 1 : Math.max(16, v - 1);
  }
  return Math.min(cappedMax, Math.max(16, v));
}

function cloneBufferSource(src: AllowSharedBufferSource | undefined): Uint8Array | undefined {
  if (!src) return undefined;
  if (src instanceof ArrayBuffer) {
    return new Uint8Array(src.slice(0));
  }
  if (ArrayBuffer.isView(src)) {
    const view = new Uint8Array(src.buffer, src.byteOffset, src.byteLength);
    return view.slice();
  }
  return undefined;
}

function formatConsoleArgs(args: unknown[]): string {
  return args
    .map((a) => {
      if (typeof a === 'string') return a;
      if (a instanceof Error) return a.stack || a.message;
      try {
        return JSON.stringify(a);
      } catch {
        return String(a);
      }
    })
    .join(' ');
}

function bootRunner(): void {
  // Keep runner document surface transparent so the parent Cat-Verse artboard frame
  // sets the theme-matched backdrop and Light Mode never flashes a dark slab.
  document.documentElement.style.background = 'transparent';
  document.body.style.background = 'transparent';

  const cfgEl = document.getElementById('playtest-runner-config');
  if (!cfgEl?.textContent) {
    throw new Error('Missing #playtest-runner-config bootstrap element.');
  }
  const cfg: RunnerBootstrapConfig = parseRunnerBootstrapConfig(cfgEl.textContent);
  const runnerId = cfg.runnerId;

  let isMuted = cfg.initialMuted;
  let tornDown = false;
  let captureClockUs = 0;
  let lastCapturedRafMs = -1;

  function postToParent(
    payload: Omit<RunnerChildMessage, 'source' | 'runnerId'>,
    transfer?: Transferable[]
  ): void {
    if (window.parent && window.parent !== window) {
      const msg: RunnerChildMessage = {
        source: 'playtest-runner-child',
        runnerId,
        ...payload,
      };
      if (transfer && transfer.length > 0) {
        window.parent.postMessage(msg, '*', transfer);
      } else {
        window.parent.postMessage(msg, '*');
      }
    }
  }

  postToParent({ type: 'BOOT_STATUS', stage: 'runner_loaded' });

  // 1. WebGL preserveDrawingBuffer: true Shim
  const origGetContext = HTMLCanvasElement.prototype.getContext;
  HTMLCanvasElement.prototype.getContext = function (
    this: HTMLCanvasElement,
    type: string,
    attrs?: Record<string, unknown>
  ): RenderingContext | null {
    if (type === 'webgl' || type === 'webgl2' || type === 'experimental-webgl') {
      attrs = { ...(attrs || {}), preserveDrawingBuffer: true };
      window.__ACTIVE_GAME_CANVAS__ = this;
    } else if (type === '2d' && !window.__ACTIVE_GAME_CANVAS__) {
      window.__ACTIVE_GAME_CANVAS__ = this;
    }
    return (origGetContext as (t: string, a?: unknown) => RenderingContext | null).call(
      this,
      type,
      attrs
    );
  } as typeof HTMLCanvasElement.prototype.getContext;

  // 2. WebAudio Context Tracker + Synchronized PCM Ring Buffer (fixed 122s capture window)
  const audioContexts: TrackedAudioContext[] = [];
  const audioChunks: AudioChunkRecord[] = [];
  let audioBufferedSamples = 0;

  function recordAudioChunk(leftArr: Float32Array, rightArr: Float32Array, sampleRate: number): void {
    if (tornDown || window.__PLAYTEST_PAUSED__ || isMuted || !sampleRate || leftArr.length === 0) {
      return;
    }
    const leftCopy = new Float32Array(leftArr);
    const rightCopy = new Float32Array(rightArr || leftArr);
    audioChunks.push({
      left: leftCopy,
      right: rightCopy,
      sampleRate,
      endTimestampMs: captureClockUs / 1000,
    });
    audioBufferedSamples += leftCopy.length;
    const maxSamples = Math.round(sampleRate * MAX_AUDIO_SECONDS);
    while (audioBufferedSamples > maxSamples && audioChunks.length > 0) {
      const evicted = audioChunks.shift()!;
      audioBufferedSamples -= evicted.left.length;
    }
  }

  const origAudioConnect =
    typeof AudioNode !== 'undefined' && AudioNode.prototype && typeof AudioNode.prototype.connect === 'function'
      ? (AudioNode.prototype.connect as (...args: unknown[]) => unknown)
      : null;
  const origAudioDisconnect =
    typeof AudioNode !== 'undefined' && AudioNode.prototype && typeof AudioNode.prototype.disconnect === 'function'
      ? (AudioNode.prototype.disconnect as (...args: unknown[]) => unknown)
      : null;

  const OrigAudioContext = window.AudioContext || window.webkitAudioContext;
  const origAudioResume =
    OrigAudioContext && OrigAudioContext.prototype && typeof OrigAudioContext.prototype.resume === 'function'
      ? OrigAudioContext.prototype.resume
      : null;

  function applyMasterGain(ctx: TrackedAudioContext): void {
    const mg = ctx.__playtestMasterGain;
    if (!mg) return;
    const targetGain = tornDown || isMuted ? 0 : 1;
    try {
      mg.gain.cancelScheduledValues(ctx.currentTime);
      mg.gain.setValueAtTime(targetGain, ctx.currentTime);
    } catch {
      // Ignore scheduling errors on closed/uninitialized contexts
    }
    mg.gain.value = targetGain;
  }

  function registerAudioContext(ctx: TrackedAudioContext): void {
    if (!ctx || ctx.__playtestRegistered) {
      return;
    }
    ctx.__playtestRegistered = true;
    audioContexts.push(ctx);

    const dest = ctx.destination as TrackedAudioNode | undefined;
    let masterGain: (GainNode & TrackedAudioNode) | undefined;
    if (dest && origAudioConnect) {
      try {
        masterGain = ctx.createGain() as GainNode & TrackedAudioNode;
        masterGain.__playtestInternal = true;
        masterGain.gain.value = tornDown || isMuted ? 0 : 1;
        origAudioConnect.call(masterGain, dest);
        dest.__playtestMasterGain = masterGain;
        ctx.__playtestMasterGain = masterGain;
      } catch {
        // Ignore master gain creation error if context is closed
      }
    }

    try {
      if (dest && !dest.__playtestTap && origAudioConnect) {
        const tapNode = ctx.createScriptProcessor(2048, 2, 2) as ScriptProcessorNode & TrackedAudioNode;
        const silentGain = ctx.createGain() as GainNode & TrackedAudioNode;
        silentGain.gain.value = 0;
        tapNode.__playtestInternal = true;
        silentGain.__playtestInternal = true;
        tapNode.onaudioprocess = (ev) => {
          const inBuf = ev.inputBuffer;
          if (!inBuf || inBuf.length === 0) return;
          const left = inBuf.getChannelData(0);
          const right = inBuf.numberOfChannels > 1 ? inBuf.getChannelData(1) : left;
          recordAudioChunk(left, right, ctx.sampleRate || 44100);
        };
        origAudioConnect.call(tapNode, silentGain);
        origAudioConnect.call(silentGain, dest);
        if (masterGain) {
          origAudioConnect.call(masterGain, tapNode);
        }
        dest.__playtestTap = tapNode;
        ctx.__playtestTapNode = tapNode;
        ctx.__playtestSilentGain = silentGain;
      }
    } catch {
      // Ignore audio tap setup errors if runtime restricts ScriptProcessorNode
    }

    applyMasterGain(ctx);
    if (tornDown || window.__PLAYTEST_PAUSED__ || (isMuted && !ctx.__playtestMasterGain)) {
      ctx.suspend().catch(() => {});
    }
  }

  if (origAudioConnect) {
    (AudioNode.prototype as unknown as { connect: (...args: unknown[]) => unknown }).connect = function (
      this: TrackedAudioNode,
      ...args: unknown[]
    ) {
      const destination = args[0] as TrackedAudioNode | undefined;
      if (!this.__playtestInternal && destination && destination.context) {
        const destCtx = destination.context as TrackedAudioContext;
        if (destination === destCtx.destination) {
          registerAudioContext(destCtx);
          if (destination.__playtestMasterGain && destination.__playtestMasterGain !== this) {
            origAudioConnect.call(this, destination.__playtestMasterGain, ...args.slice(1));
            return destination;
          }
        }
      }
      const res = origAudioConnect.apply(this, args);
      if (
        !this.__playtestInternal &&
        destination &&
        !destination.__playtestMasterGain &&
        destination.__playtestTap &&
        destination.__playtestTap !== this
      ) {
        try {
          origAudioConnect.call(this, destination.__playtestTap);
        } catch {
          // Ignore secondary tap channel mismatch
        }
      }
      return res;
    };
  }

  if (origAudioDisconnect) {
    (AudioNode.prototype as unknown as { disconnect: (...args: unknown[]) => unknown }).disconnect = function (
      this: TrackedAudioNode,
      ...args: unknown[]
    ) {
      const destination = args[0] as TrackedAudioNode | undefined;
      if (!this.__playtestInternal && destination && destination.__playtestMasterGain) {
        return origAudioDisconnect.call(this, destination.__playtestMasterGain, ...args.slice(1));
      }
      return origAudioDisconnect.apply(this, args);
    };
  }

  if (OrigAudioContext) {
    if (origAudioResume) {
      OrigAudioContext.prototype.resume = function (this: TrackedAudioContext): Promise<void> {
        registerAudioContext(this);
        applyMasterGain(this);
        if (tornDown || window.__PLAYTEST_PAUSED__ || (isMuted && !this.__playtestMasterGain)) {
          return Promise.resolve();
        }
        return origAudioResume.call(this);
      };
    }

    const WrappedAudioContext = function (this: unknown, ...args: ConstructorParameters<typeof AudioContext>) {
      const ctx = new OrigAudioContext(...args) as TrackedAudioContext;
      registerAudioContext(ctx);
      return ctx;
    } as unknown as typeof AudioContext;
    WrappedAudioContext.prototype = OrigAudioContext.prototype;
    window.AudioContext = WrappedAudioContext;
    if (window.webkitAudioContext) {
      window.webkitAudioContext = WrappedAudioContext;
    }
  }

  function buildDvrAudioTransfer(transfer: Transferable[]): RunnerTransferredAudioTrack | null {
    if (audioChunks.length === 0) {
      return null;
    }
    const sampleRate = audioChunks[audioChunks.length - 1].sampleRate || 44100;
    let total = 0;
    for (let i = 0; i < audioChunks.length; i++) {
      if (audioChunks[i].sampleRate === sampleRate) {
        total += audioChunks[i].left.length;
      }
    }
    if (total === 0) {
      return null;
    }
    const left = new Float32Array(total);
    const right = new Float32Array(total);
    let offset = 0;
    let maxAbs = 0;
    for (let i = 0; i < audioChunks.length; i++) {
      const ch = audioChunks[i];
      if (ch.sampleRate !== sampleRate) continue;
      left.set(ch.left, offset);
      right.set(ch.right, offset);
      for (let j = 0; j < ch.left.length; j += 16) {
        const al = Math.abs(ch.left[j]);
        const ar = Math.abs(ch.right[j]);
        if (al > maxAbs) maxAbs = al;
        if (ar > maxAbs) maxAbs = ar;
      }
      offset += ch.left.length;
    }
    if (maxAbs < 1e-5) {
      return null;
    }
    const endTs = audioChunks[audioChunks.length - 1].endTimestampMs;
    const startTs = endTs - (total / sampleRate) * 1000;
    transfer.push(left.buffer, right.buffer);
    return {
      left,
      right,
      sampleRate,
      startTimestampMs: startTs,
      endTimestampMs: endTs,
    };
  }

  function syncAudioState(): void {
    const isPausedOrDead = tornDown || Boolean(window.__PLAYTEST_PAUSED__);
    for (let i = 0; i < audioContexts.length; i++) {
      const ctx = audioContexts[i];
      if (ctx.state === 'closed') continue;
      applyMasterGain(ctx);
      const shouldSuspend = isPausedOrDead || (isMuted && !ctx.__playtestMasterGain);
      if (shouldSuspend && ctx.state === 'running') {
        ctx.suspend().catch(() => {});
      } else if (!shouldSuspend && ctx.state === 'suspended') {
        if (origAudioResume) {
          origAudioResume.call(ctx).catch(() => {});
        } else {
          ctx.resume().catch(() => {});
        }
      }
    }
    const mediaEls = document.querySelectorAll<HTMLMediaElement>('audio, video');
    for (let i = 0; i < mediaEls.length; i++) {
      mediaEls[i].muted = tornDown || isMuted;
    }
  }

  // 3. Hardware WebCodecs H.264 GOP Ring Buffer (fixed 120s window) + Input Timeline
  let dvrGops: DvrGop[] = [];
  let liveEncoder: VideoEncoder | null = null;
  let encoderInitPromise: Promise<void> | null = null;
  let encoderGeneration = 0;
  let encoderErrorMsg = '';
  let activeEncWidth = 0;
  let activeEncHeight = 0;
  let activeNativeWidth = 0;
  let activeNativeHeight = 0;
  let activeScaleFactor = 1;
  let activeEncCodec = '';
  let latestDecoderConfig: RunnerDecoderConfigRecord | null = null;
  let framesSinceKey = 0;
  let forceNextKeyFrame = true;

  const inputEvents: DvrInputEvent[] = [];
  const heldKeys = new Set<string>();
  const gamepadButtonState = new Map<string, boolean>();
  const MAX_INPUT_EVENTS = 4000;

  function trimInputEvents(nowMs: number): void {
    const minTsMs = nowMs - MAX_AUDIO_SECONDS * 1000;
    while (inputEvents.length > MAX_INPUT_EVENTS || (inputEvents.length > 0 && inputEvents[0].timestampMs < minTsMs)) {
      inputEvents.shift();
    }
  }

  function recordInputEvent(type: 'down' | 'up', control: string): void {
    if (tornDown || window.__PLAYTEST_PAUSED__ || !control) {
      return;
    }
    const tsMs = captureClockUs / 1000;
    inputEvents.push({ timestampMs: tsMs, type, control });
    trimInputEvents(tsMs);
  }

  function releaseHeldInputs(dispatchDomKeyup = false): void {
    if (tornDown) return;
    const tsMs = captureClockUs / 1000;
    const canvas = dispatchDomKeyup
      ? window.__ACTIVE_GAME_CANVAS__ || document.querySelector('canvas')
      : null;
    const target: EventTarget = canvas || window;
    for (const control of Array.from(heldKeys)) {
      inputEvents.push({ timestampMs: tsMs, type: 'up', control });
      if (dispatchDomKeyup) {
        const desc = resolveKeyboardDescriptor(control);
        isDispatchingSyntheticInput = true;
        try {
          target.dispatchEvent(
            new KeyboardEvent('keyup', {
              code: desc.code,
              key: desc.key,
              keyCode: desc.keyCode,
              which: desc.keyCode,
              bubbles: true,
              cancelable: true,
            })
          );
        } finally {
          isDispatchingSyntheticInput = false;
        }
      }
    }
    heldKeys.clear();
    for (const [key, pressed] of gamepadButtonState) {
      if (pressed) {
        inputEvents.push({ timestampMs: tsMs, type: 'up', control: key });
      }
    }
    gamepadButtonState.clear();
    trimInputEvents(tsMs);
  }

  function pollGamepadInputs(): void {
    if (typeof navigator === 'undefined' || typeof navigator.getGamepads !== 'function') {
      return;
    }
    let pads: (Gamepad | null)[];
    try {
      pads = navigator.getGamepads();
    } catch {
      return;
    }
    if (!pads) return;
    for (let p = 0; p < pads.length; p++) {
      const pad = pads[p];
      if (!pad || !pad.connected) continue;
      for (let b = 0; b < pad.buttons.length; b++) {
        const key = `GP${p}:B${b}`;
        const pressed = Boolean(pad.buttons[b]?.pressed);
        const prev = gamepadButtonState.get(key) ?? false;
        if (pressed !== prev) {
          gamepadButtonState.set(key, pressed);
          recordInputEvent(pressed ? 'down' : 'up', key);
        }
      }
    }
  }

  let activeCrop: ViewportCropBounds | null = null;
  let activeCropLocked = false;
  let cropProbeCanvas: HTMLCanvasElement | null = null;
  let cropProbeCtx: CanvasRenderingContext2D | null = null;
  let cropBlitCanvas: OffscreenCanvas | HTMLCanvasElement | null = null;
  let cropBlitCtx: OffscreenCanvasRenderingContext2D | CanvasRenderingContext2D | null = null;
  let cropProbeFrames = 0;
  let lastCanvasW = 0;
  let lastCanvasH = 0;

  function detectActiveCrop(canvas: HTMLCanvasElement): { crop: ViewportCropBounds; found: boolean } {
    const w = canvas.width;
    const h = canvas.height;
    const fullCrop: ViewportCropBounds = {
      x: 0,
      y: 0,
      width: toEvenClamped(w, w),
      height: toEvenClamped(h, h),
    };
    if (w < 16 || h < 16) {
      return { crop: fullCrop, found: false };
    }
    if (!cropProbeCanvas) {
      cropProbeCanvas = document.createElement('canvas');
      cropProbeCtx = cropProbeCanvas.getContext('2d', { willReadFrequently: true });
    }
    if (!cropProbeCtx) {
      return { crop: fullCrop, found: true };
    }
    if (cropProbeCanvas.width !== w || cropProbeCanvas.height !== h) {
      cropProbeCanvas.width = w;
      cropProbeCanvas.height = h;
    }
    cropProbeCtx.clearRect(0, 0, w, h);
    cropProbeCtx.drawImage(canvas, 0, 0, w, h);
    const rgba = cropProbeCtx.getImageData(0, 0, w, h).data;

    const lastIdx = (w * h - 1) * 4;
    const useAlphaMask = rgba[3] === 0 || rgba[lastIdx + 3] === 0;
    const bounds = detectActiveViewportBounds(rgba, w, h);

    // Check if canvas is still blank (uniform corner pixel)
    const isFullCanvas = bounds.x === 0 && bounds.y === 0 && bounds.width === w && bounds.height === h;
    if (isFullCanvas) {
      let hasNonBg = false;
      for (let i = 0; i < rgba.length; i += 64) {
        if (rgba[i + 3] > 16 && (rgba[i] !== rgba[0] || rgba[i + 1] !== rgba[1] || rgba[i + 2] !== rgba[2])) {
          hasNonBg = true;
          break;
        }
      }
      if (!hasNonBg) {
        return { crop: fullCrop, found: false };
      }
    }

    // For opaque canvases without alpha letterbox bars, allow letterbox, pillarbox,
    // or centered retro viewports (>= 160x120) while rejecting tiny dark intro logos.
    if (!useAlphaMask && bounds.width < w - 8 && bounds.height < h - 8 && (bounds.width < 160 || bounds.height < 120)) {
      return { crop: fullCrop, found: false };
    }

    const cropW = toEvenClamped(bounds.width, w);
    const cropH = toEvenClamped(bounds.height, h);
    const cropX = Math.max(0, Math.min(bounds.x, w - cropW));
    const cropY = Math.max(0, Math.min(bounds.y, h - cropH));
    return { crop: { x: cropX, y: cropY, width: cropW, height: cropH }, found: true };
  }

  const CROP_PROBE_INTERVAL = 5;
  const CROP_PROBE_MAX_FRAMES = 120;

  function ensureActiveCrop(
    canvas: HTMLCanvasElement,
    forceProbe = false
  ): { crop: ViewportCropBounds; locked: boolean } {
    if (canvas.width !== lastCanvasW || canvas.height !== lastCanvasH) {
      lastCanvasW = canvas.width;
      lastCanvasH = canvas.height;
      activeCropLocked = false;
      activeCrop = null;
      cropProbeFrames = 0;
    }
    if (activeCropLocked && activeCrop) {
      return { crop: activeCrop, locked: true };
    }
    // Probe every 5 frames (up to 120 frames / ~2s boot grace window) until the first
    // non-blank game frame locks the true active viewport without stalling every boot frame.
    if (
      forceProbe ||
      !activeCrop ||
      cropProbeFrames % CROP_PROBE_INTERVAL === 0 ||
      cropProbeFrames >= CROP_PROBE_MAX_FRAMES
    ) {
      const probe = detectActiveCrop(canvas);
      activeCrop = probe.crop;
      if (probe.found || cropProbeFrames >= CROP_PROBE_MAX_FRAMES) {
        activeCropLocked = true;
      }
    }
    cropProbeFrames++;
    return { crop: activeCrop, locked: activeCropLocked };
  }

  function ensureCropBlitCanvas(
    w: number,
    h: number
  ): OffscreenCanvasRenderingContext2D | CanvasRenderingContext2D | null {
    if (!cropBlitCanvas) {
      if (typeof OffscreenCanvas === 'function') {
        cropBlitCanvas = new OffscreenCanvas(w, h);
        cropBlitCtx = cropBlitCanvas.getContext('2d');
      } else {
        cropBlitCanvas = document.createElement('canvas');
        cropBlitCanvas.width = w;
        cropBlitCanvas.height = h;
        cropBlitCtx = cropBlitCanvas.getContext('2d');
      }
    }
    if (cropBlitCanvas.width !== w || cropBlitCanvas.height !== h) {
      cropBlitCanvas.width = w;
      cropBlitCanvas.height = h;
    }
    if (cropBlitCtx) {
      cropBlitCtx.imageSmoothingEnabled = false;
    }
    return cropBlitCtx;
  }

  function prepareCroppedFrameSource(
    canvas: HTMLCanvasElement,
    crop: ViewportCropBounds,
    targetW: number,
    targetH: number
  ): CanvasImageSource | null {
    const needsCropBlit =
      crop.x !== 0 ||
      crop.y !== 0 ||
      crop.width !== targetW ||
      crop.height !== targetH ||
      canvas.width !== targetW ||
      canvas.height !== targetH;
    if (!needsCropBlit) {
      return canvas;
    }
    const bCtx = ensureCropBlitCanvas(targetW, targetH);
    if (!bCtx || !cropBlitCanvas) {
      return null;
    }
    bCtx.fillStyle = '#090D16';
    bCtx.fillRect(0, 0, targetW, targetH);
    const { dx, dy, dw, dh } = computeBlitDestRect(crop.width, crop.height, targetW, targetH);
    bCtx.drawImage(canvas, crop.x, crop.y, crop.width, crop.height, dx, dy, dw, dh);
    return cropBlitCanvas;
  }

  async function selectLiveH264Config(width: number, height: number): Promise<VideoEncoderConfig> {
    const bitrate = Math.round(Math.max(3_000_000, Math.min(10_000_000, width * height * TARGET_FPS * 0.1)));
    const codecs = getH264CodecCandidates(width, height, TARGET_FPS, LIVE_H264_PROFILES);
    const accelModes: HardwareAcceleration[] = ['prefer-hardware', 'no-preference'];
    for (const accel of accelModes) {
      for (const codec of codecs) {
        const candidate: VideoEncoderConfig = {
          codec,
          width,
          height,
          bitrate,
          framerate: TARGET_FPS,
          latencyMode: 'realtime',
          hardwareAcceleration: accel,
          avc: { format: 'avc' },
        };
        try {
          const support = await VideoEncoder.isConfigSupported(candidate);
          if (support?.supported) {
            return { ...(support.config || candidate), avc: { format: 'avc' } };
          }
        } catch {
          // Try next codec candidate
        }
      }
    }
    throw new Error(`No supported H.264 VideoEncoder config for ${width}x${height}`);
  }

  function evictOldGops(): void {
    if (dvrGops.length <= 2) return;
    const lastGop = dvrGops[dvrGops.length - 1];
    const newestUs = lastGop.endUs;
    const maxSpanUs = (MAX_DVR_CAPTURE_SEC + 1.0) * 1_000_000;
    while (dvrGops.length > 2 && newestUs - dvrGops[0].startUs > maxSpanUs) {
      const evicted = dvrGops.shift()!;
      const evictedCount = evicted.chunks.length;
      dvrStartChunkIndex = Math.max(0, dvrStartChunkIndex - evictedCount);
      if (dvrEndChunkIndex >= 0) {
        dvrEndChunkIndex = Math.max(0, dvrEndChunkIndex - evictedCount);
      }
    }
  }

  function resetLiveEncoder(clearBuffer: boolean): void {
    encoderGeneration++;
    if (liveEncoder) {
      try {
        if (liveEncoder.state !== 'closed') {
          liveEncoder.close();
        }
      } catch {
        // Ignore close error
      }
      liveEncoder = null;
    }
    encoderInitPromise = null;
    if (clearBuffer) {
      activeEncWidth = 0;
      activeEncHeight = 0;
      activeNativeWidth = 0;
      activeNativeHeight = 0;
      activeScaleFactor = 1;
      activeEncCodec = '';
      latestDecoderConfig = null;
      dvrGops = [];
    }
    framesSinceKey = 0;
    forceNextKeyFrame = true;
  }

  function ensureLiveEncoder(nativeWidth: number, nativeHeight: number): void {
    if (tornDown) return;
    if (typeof VideoEncoder === 'undefined' || typeof VideoFrame === 'undefined') {
      if (!encoderErrorMsg) {
        encoderErrorMsg = 'WebCodecs VideoEncoder is unavailable; cannot record H.264 DVR.';
        console.error('[Playtest DVR] ' + encoderErrorMsg);
      }
      return;
    }

    // Lock DVR encoder resolution for the lifetime of this game session so UI chrome
    // changes (Zone 2 pause bar, Zone 4 textarea growth, Attached banner, or side pane
    // resizing) never tear down VideoEncoder or wipe the rolling 120s GOP ring buffer.
    const scaleFactor = activeEncWidth > 0 ? activeScaleFactor : computeIntegerScaleFactor(nativeWidth, nativeHeight);
    const targetWidth = activeEncWidth > 0 ? activeEncWidth : toEvenDimension(nativeWidth * scaleFactor, 16);
    const targetHeight = activeEncHeight > 0 ? activeEncHeight : toEvenDimension(nativeHeight * scaleFactor, 16);

    if (liveEncoder && liveEncoder.state === 'configured') {
      return;
    }
    if (encoderInitPromise) {
      return;
    }

    resetLiveEncoder(false);
    const gen = encoderGeneration;
    activeEncWidth = targetWidth;
    activeEncHeight = targetHeight;
    if (activeNativeWidth <= 0 || activeNativeHeight <= 0) {
      activeNativeWidth = nativeWidth;
      activeNativeHeight = nativeHeight;
      activeScaleFactor = scaleFactor;
    }
    encoderErrorMsg = '';

    encoderInitPromise = (async () => {
      try {
        const config = await selectLiveH264Config(targetWidth, targetHeight);
        if (gen !== encoderGeneration || tornDown) return;
        activeEncCodec = config.codec;
        const enc = new VideoEncoder({
          output: (chunk, meta) => {
            if (gen !== encoderGeneration || tornDown) return;
            if (meta?.decoderConfig) {
              latestDecoderConfig = {
                codec: meta.decoderConfig.codec || activeEncCodec,
                codedWidth: meta.decoderConfig.codedWidth || activeEncWidth,
                codedHeight: meta.decoderConfig.codedHeight || activeEncHeight,
                description: cloneBufferSource(meta.decoderConfig.description),
              };
            }
            const bytes = new Uint8Array(chunk.byteLength);
            chunk.copyTo(bytes);
            const chunkDurUs = chunk.duration && chunk.duration > 0 ? chunk.duration : NOMINAL_FRAME_US;
            const rec: EncodedChunkRecord = {
              data: bytes,
              type: chunk.type === 'key' ? 'key' : 'delta',
              timestampUs: chunk.timestamp,
              durationUs: chunkDurUs,
            };
            if (rec.type === 'key') {
              dvrGops.push({
                startUs: rec.timestampUs,
                endUs: rec.timestampUs + chunkDurUs,
                decoderConfig: latestDecoderConfig,
                chunks: [rec],
              });
              evictOldGops();
            } else if (dvrGops.length > 0) {
              const curGop = dvrGops[dvrGops.length - 1];
              curGop.chunks.push(rec);
              curGop.endUs = rec.timestampUs + chunkDurUs;
              evictOldGops();
            }
          },
          error: (err) => {
            if (gen !== encoderGeneration) return;
            encoderErrorMsg = err instanceof Error ? err.message : String(err);
            console.error('[Playtest DVR] Hardware VideoEncoder error:', encoderErrorMsg);
            resetLiveEncoder(false);
          },
        });
        enc.configure(config);
        if (gen !== encoderGeneration || tornDown) {
          try {
            enc.close();
          } catch {
            // Ignore close error
          }
          return;
        }
        liveEncoder = enc;
        forceNextKeyFrame = true;
      } catch (err) {
        if (gen !== encoderGeneration) return;
        encoderErrorMsg = err instanceof Error ? err.message : String(err);
        console.error('[Playtest DVR] Failed to initialize VideoEncoder:', encoderErrorMsg);
      } finally {
        if (gen === encoderGeneration) {
          encoderInitPromise = null;
        }
      }
    })();
  }

  window.__PLAYTEST_GET_DVR_FRAMES__ = (): EncodedChunkRecord[] => {
    const out: EncodedChunkRecord[] = [];
    for (const gop of dvrGops) {
      for (const chunk of gop.chunks) {
        out.push(chunk);
      }
    }
    return out;
  };

  function captureLiveVideoFrame(timestampMs: number, force: boolean): void {
    if (tornDown || !dvrRecording) return;
    if (!force && lastCapturedRafMs >= 0 && timestampMs - lastCapturedRafMs < MIN_FRAME_INTERVAL_MS) {
      return;
    }

    const canvas = window.__ACTIVE_GAME_CANVAS__ || document.querySelector('canvas');
    if (!canvas || canvas.width < 16 || canvas.height < 16) {
      return;
    }

    const { crop, locked } = ensureActiveCrop(canvas, force);
    if (!locked && activeEncWidth === 0) {
      return;
    }
    ensureLiveEncoder(crop.width, crop.height);
    if (!liveEncoder || liveEncoder.state !== 'configured') {
      return;
    }
    if (liveEncoder.encodeQueueSize > 8) {
      return;
    }

    let deltaUs = NOMINAL_FRAME_US;
    if (lastCapturedRafMs >= 0) {
      const rawDeltaUs = Math.round((timestampMs - lastCapturedRafMs) * 1000);
      if (rawDeltaUs >= 4_000 && rawDeltaUs <= 100_000) {
        deltaUs = rawDeltaUs;
      }
    }
    lastCapturedRafMs = timestampMs;
    captureClockUs += deltaUs;
    pollGamepadInputs();

    const frameSource = prepareCroppedFrameSource(canvas, crop, activeEncWidth, activeEncHeight);
    if (!frameSource) return;

    let vf: VideoFrame | null = null;
    try {
      vf = new VideoFrame(frameSource, {
        timestamp: captureClockUs,
        duration: deltaUs,
      });
      const isKey = forceNextKeyFrame || framesSinceKey >= KEYFRAME_INTERVAL;
      liveEncoder.encode(vf, { keyFrame: isKey });
      forceNextKeyFrame = false;
      framesSinceKey = isKey ? 1 : framesSinceKey + 1;
    } catch {
      // Ignore transient frame encode error
    } finally {
      if (vf) {
        try {
          vf.close();
        } catch {
          // Ignore close error
        }
      }
    }
  }

  async function flushLiveEncoder(): Promise<void> {
    if (encoderInitPromise) {
      try {
        await encoderInitPromise;
      } catch {
        // Ignore init error
      }
    }
    if (
      liveEncoder &&
      liveEncoder.state === 'configured' &&
      (framesSinceKey > 0 || liveEncoder.encodeQueueSize > 0)
    ) {
      try {
        await liveEncoder.flush();
        forceNextKeyFrame = true;
      } catch {
        // Ignore flush error
      }
    }
  }

  async function sendDvrSyncToParent(requestId: number): Promise<void> {
    if (tornDown) return;
    await flushLiveEncoder();

    const transfer: Transferable[] = [];
    let liveFrame: RunnerTransferredFrame | null = null;
    const activeCanvas = window.__ACTIVE_GAME_CANVAS__ || document.querySelector('canvas');
    if (activeCanvas && activeCanvas.width >= 16 && activeCanvas.height >= 16 && typeof createImageBitmap === 'function') {
      try {
        const { crop } = ensureActiveCrop(activeCanvas);
        const targetW = activeEncWidth > 0 ? activeEncWidth : crop.width;
        const targetH = activeEncHeight > 0 ? activeEncHeight : crop.height;
        const frameSource = prepareCroppedFrameSource(activeCanvas, crop, targetW, targetH);
        const liveBitmap = frameSource
          ? await createImageBitmap(frameSource)
          : await createImageBitmap(activeCanvas, crop.x, crop.y, crop.width, crop.height);
        transfer.push(liveBitmap);
        liveFrame = {
          bitmap: liveBitmap,
          width: liveBitmap.width,
          height: liveBitmap.height,
        };
      } catch {
        // Ignore live frame bitmap error
      }
    }

    let videoTrack: RunnerTransferredVideoTrack | null = null;
    if (dvrGops.length > 0 && activeEncWidth > 0 && activeEncHeight > 0) {
      let totalBytes = 0;
      let totalChunks = 0;
      for (const gop of dvrGops) {
        for (const ch of gop.chunks) {
          totalBytes += ch.data.byteLength;
          totalChunks++;
        }
      }
      if (totalChunks > 0 && totalBytes > 0) {
        const slab = new Uint8Array(totalBytes);
        const chunks: RunnerVideoChunkMeta[] = new Array(totalChunks);
        const decoderConfigs: RunnerDecoderConfigRecord[] = [];
        const configMap = new Map<RunnerDecoderConfigRecord, number>();

        let byteOffset = 0;
        let chunkIdx = 0;
        for (const gop of dvrGops) {
          let configIdx = -1;
          if (gop.decoderConfig) {
            const existing = configMap.get(gop.decoderConfig);
            if (existing !== undefined) {
              configIdx = existing;
            } else {
              configIdx = decoderConfigs.length;
              configMap.set(gop.decoderConfig, configIdx);
              const descCopy = gop.decoderConfig.description
                ? gop.decoderConfig.description.slice()
                : undefined;
              if (descCopy) {
                transfer.push(descCopy.buffer);
              }
              decoderConfigs.push({
                codec: gop.decoderConfig.codec,
                codedWidth: gop.decoderConfig.codedWidth,
                codedHeight: gop.decoderConfig.codedHeight,
                description: descCopy,
              });
            }
          }

          for (let c = 0; c < gop.chunks.length; c++) {
            const ch = gop.chunks[c];
            slab.set(ch.data, byteOffset);
            chunks[chunkIdx++] = {
              offset: byteOffset,
              byteLength: ch.data.byteLength,
              type: ch.type,
              timestampUs: ch.timestampUs,
              durationUs: ch.durationUs,
              configIdx: c === 0 ? configIdx : -1,
            };
            byteOffset += ch.data.byteLength;
          }
        }

        transfer.push(slab.buffer);
        videoTrack = {
          width: activeEncWidth,
          height: activeEncHeight,
          nativeWidth: activeNativeWidth || activeEncWidth,
          nativeHeight: activeNativeHeight || activeEncHeight,
          scaleFactor: activeScaleFactor || 1,
          codec: activeEncCodec,
          framerate: TARGET_FPS,
          slab,
          chunks,
          decoderConfigs,
        };
      }
    }

    trimInputEvents(captureClockUs / 1000);
    const dvrAudio = buildDvrAudioTransfer(transfer);

    postToParent(
      {
        type: 'DVR_SYNC',
        requestId: requestId || 0,
        liveFrame,
        videoTrack,
        audio: dvrAudio,
        inputEvents: inputEvents.slice(),
        encoderError: encoderErrorMsg || undefined,
      },
      transfer
    );
  }

  function performTeardown(): void {
    tornDown = true;
    window.__PLAYTEST_PAUSED__ = true;
    resetLiveEncoder(true);
    audioChunks.length = 0;
    audioBufferedSamples = 0;
    inputEvents.length = 0;
    heldKeys.clear();
    gamepadButtonState.clear();
    for (const ctx of audioContexts) {
      try {
        if (ctx.state !== 'closed') {
          void ctx.close().catch(() => {});
        }
      } catch {
        // Ignore close error
      }
    }
    audioContexts.length = 0;
  }

  // 4. Deterministic Simulation Clock, Virtual Gamepad, Snapshots, & requestAnimationFrame Hook
  const origPerfNow = performance.now.bind(performance);
  const origDateNow = Date.now.bind(Date);
  const virtualPerfBaseMs = origPerfNow();
  const virtualDateBaseMs = origDateNow();

  let simFrameIndex = 0;
  let simTimeMs = 0;

  // Virtualize performance.now() and Date.now() so Go/Ebitengine's TPS clock advances in exact
  // lockstep with unthrottled headless stepping and slow-motion copilot pacing.
  try {
    Object.defineProperty(performance, 'now', {
      configurable: true,
      value: () => virtualPerfBaseMs + simTimeMs,
    });
  } catch {
    performance.now = () => virtualPerfBaseMs + simTimeMs;
  }
  Date.now = () => Math.floor(virtualDateBaseMs + simTimeMs);

  let pacingMode: PlaytestPacingMode = cfg.pacingMode === 'headless' ? 'headless' : 'copilot';
  let pace = typeof cfg.pace === 'number' && Number.isFinite(cfg.pace)
    ? Math.max(0.1, Math.min(4.0, cfg.pace))
    : 1.0;
  let dvrRecording = true;
  let dvrStartFrame = 0;
  let dvrEndFrame = 0;
  let dvrStartChunkIndex = 0;
  let dvrEndChunkIndex = -1;
  let isStepping = false;
  let isDispatchingSyntheticInput = false;
  let lastLiveStepWallMs = 0;
  let liveLoopAccumulatorMs = 0;
  let execQueue: Promise<void> = Promise.resolve();
  let lastHumanMouseMoveFrame = -1;
  let lastHumanMouseX = -1;
  let lastHumanMouseY = -1;

  const virtualGamepad = createVirtualGamepadState();
  const mouseState = { x: 0, y: 0, buttons: 0 };
  const MAX_INPUT_TIMELINE = 10_000;
  let inputTimeline: TimelineEntry[] = [];
  function pushInputTimeline(entry: TimelineEntry): void {
    inputTimeline.push(entry);
    if (inputTimeline.length > MAX_INPUT_TIMELINE) {
      inputTimeline.splice(0, inputTimeline.length - MAX_INPUT_TIMELINE);
    }
  }
  const snapshotStore = new SnapshotStore();
  const frameHistory = new FrameHistoryBuffer(600);

  // Install virtual Gamepad shim on navigator.getGamepads so Ebitengine & games see injected gamepad state.
  const origGetGamepads =
    typeof navigator !== 'undefined' && typeof navigator.getGamepads === 'function'
      ? navigator.getGamepads.bind(navigator)
      : null;
  if (typeof navigator !== 'undefined') {
    const buildVirtualGamepadObj = (): Gamepad => ({
      axes: [...virtualGamepad.axes],
      buttons: virtualGamepad.buttons.map((val) => ({
        pressed: val >= 0.5,
        touched: val > 0,
        value: val,
      })),
      connected: virtualGamepad.connected,
      id: 'Game Studio Virtual Gamepad (STANDARD GAMEPAD)',
      index: 0,
      mapping: 'standard',
      timestamp: virtualGamepad.timestamp,
      vibrationActuator: null as unknown as GamepadHapticActuator,
    });
    try {
      Object.defineProperty(navigator, 'getGamepads', {
        configurable: true,
        value: () => {
          const native = origGetGamepads ? Array.from(origGetGamepads()) : [];
          if (!virtualGamepad.connected) {
            return native;
          }
          const out: Array<Gamepad | null> = native.slice();
          if (out.length === 0) {
            out.push(buildVirtualGamepadObj());
          } else {
            out[0] = buildVirtualGamepadObj();
          }
          return out;
        },
      });
    } catch {
      // Ignore if environment marks navigator.getGamepads non-configurable
    }
  }

  function countDvrChunks(): number {
    let total = 0;
    for (const gop of dvrGops) {
      total += gop.chunks.length;
    }
    return total;
  }

  function getActiveInputsSnapshot(): PlaytestActiveInputs {
    return {
      keys: Array.from(heldKeys).sort(),
      mouse: {
        x: Math.round(mouseState.x),
        y: Math.round(mouseState.y),
        buttons: mouseState.buttons,
      },
      gamepad: {
        connected: virtualGamepad.connected,
        buttons: snapshotGamepadButtons(virtualGamepad),
        axes: [...virtualGamepad.axes],
      },
    };
  }

  function getDvrStatus(): PlaytestDvrStatus {
    const totalChunks = countDvrChunks();
    const endIdx = dvrEndChunkIndex >= 0 ? Math.min(dvrEndChunkIndex, Math.max(0, totalChunks - 1)) : Math.max(0, totalChunks - 1);
    const startIdx = Math.min(dvrStartChunkIndex, endIdx);
    const recordedFrames = totalChunks > 0 ? Math.max(0, endIdx - startIdx + 1) : 0;
    return {
      recording: dvrRecording,
      startFrame: dvrStartFrame,
      endFrame: dvrRecording ? simFrameIndex : dvrEndFrame,
      totalFrames: recordedFrames,
      durationSec: Number((recordedFrames / TARGET_FPS).toFixed(2)),
      startChunkIndex: startIdx,
      endChunkIndex: endIdx,
    };
  }

  function getViewportMeta() {
    const canvas = window.__ACTIVE_GAME_CANVAS__ || document.querySelector('canvas');
    const width = activeEncWidth > 0 ? activeEncWidth : canvas?.width || 0;
    const height = activeEncHeight > 0 ? activeEncHeight : canvas?.height || 0;
    return {
      width,
      height,
      nativeWidth: activeNativeWidth > 0 ? activeNativeWidth : canvas?.width || 0,
      nativeHeight: activeNativeHeight > 0 ? activeNativeHeight : canvas?.height || 0,
      scaleFactor: activeScaleFactor || 1,
    };
  }

  function buildTelemetry(includeThumbnails = false): PlaytestTelemetry {
    return {
      running: !tornDown,
      paused: Boolean(window.__PLAYTEST_PAUSED__),
      frameIndex: simFrameIndex,
      simTimeMs: Number(simTimeMs.toFixed(3)),
      pacingMode,
      pace,
      activeInputs: getActiveInputsSnapshot(),
      snapshots: snapshotStore.list(includeThumbnails),
      dvr: getDvrStatus(),
      viewport: getViewportMeta(),
    };
  }

  function captureCanvasDataUrl(maxWidth = 0): string | undefined {
    const canvas = window.__ACTIVE_GAME_CANVAS__ || document.querySelector('canvas');
    if (!canvas || canvas.width < 1 || canvas.height < 1) {
      return undefined;
    }
    try {
      const { crop } = ensureActiveCrop(canvas, true);
      const srcW = crop.width > 0 ? crop.width : canvas.width;
      const srcH = crop.height > 0 ? crop.height : canvas.height;
      let dstW = srcW;
      let dstH = srcH;
      if (maxWidth > 0 && srcW > maxWidth) {
        const scale = maxWidth / srcW;
        dstW = Math.max(16, Math.round(srcW * scale));
        dstH = Math.max(16, Math.round(srcH * scale));
      }
      const out = document.createElement('canvas');
      out.width = dstW;
      out.height = dstH;
      const ctx = out.getContext('2d');
      if (!ctx) return undefined;
      ctx.imageSmoothingEnabled = maxWidth > 0;
      ctx.drawImage(canvas, crop.x, crop.y, srcW, srcH, 0, 0, dstW, dstH);
      return out.toDataURL('image/png');
    } catch {
      return undefined;
    }
  }

  function dispatchInputAction(action: PlaytestInputAction, recordToTimeline = true): void {
    if (!action || typeof action !== 'object') return;
    if (recordToTimeline) {
      pushInputTimeline({
        frameIndex: simFrameIndex,
        action: JSON.parse(JSON.stringify(action)) as PlaytestInputAction,
      });
    }

    const canvas = window.__ACTIVE_GAME_CANVAS__ || document.querySelector('canvas');
    const target: EventTarget = canvas || window;

    if (action.kind === 'clear') {
      releaseHeldInputs(true);
      mouseState.buttons = 0;
      virtualGamepad.buttons.fill(0);
      virtualGamepad.axes = [0, 0, 0, 0];
      return;
    }

    const dispatchSynthetic = (ev: Event) => {
      isDispatchingSyntheticInput = true;
      try {
        target.dispatchEvent(ev);
      } finally {
        isDispatchingSyntheticInput = false;
      }
    };

    if (action.kind === 'key') {
      const desc = resolveKeyboardDescriptor(action.code, action.key);
      const act = (action.action || 'press').toLowerCase();
      const sendKey = (evType: 'keydown' | 'keyup') => {
        if (evType === 'keydown') {
          heldKeys.add(desc.code);
          recordInputEvent('down', desc.code);
        } else {
          heldKeys.delete(desc.code);
          recordInputEvent('up', desc.code);
        }
        const ev = new KeyboardEvent(evType, {
          code: desc.code,
          key: desc.key,
          keyCode: desc.keyCode,
          which: desc.keyCode,
          shiftKey: Boolean(action.shiftKey),
          ctrlKey: Boolean(action.ctrlKey),
          altKey: Boolean(action.altKey),
          metaKey: Boolean(action.metaKey),
          bubbles: true,
          cancelable: true,
        });
        if (canvas && typeof canvas.focus === 'function') {
          canvas.focus();
        }
        dispatchSynthetic(ev);
      };

      if (act === 'release' || act === 'keyup') {
        sendKey('keyup');
      } else if (act === 'hold' || act === 'keydown') {
        sendKey('keydown');
      } else {
        sendKey('keydown');
        sendKey('keyup');
      }
      return;
    }

    if (action.kind === 'mouse') {
      const act = (action.action || 'move').toLowerCase();
      const rect = canvas
        ? canvas.getBoundingClientRect()
        : { left: 0, top: 0, width: window.innerWidth || 640, height: window.innerHeight || 360 };
      const canvasW = canvas?.width || rect.width || 640;
      const canvasH = canvas?.height || rect.height || 360;

      if (typeof action.x === 'number' && Number.isFinite(action.x)) {
        mouseState.x = action.normalized ? action.x * canvasW : action.x;
      }
      if (typeof action.y === 'number' && Number.isFinite(action.y)) {
        mouseState.y = action.normalized ? action.y * canvasH : action.y;
      }

      const normX = canvasW > 0 ? mouseState.x / canvasW : 0;
      const normY = canvasH > 0 ? mouseState.y / canvasH : 0;
      const clientX = rect.left + normX * (rect.width || canvasW);
      const clientY = rect.top + normY * (rect.height || canvasH);
      const btn = normalizeMouseButton(action.button);
      const mask = mouseButtonBitmask(btn);

      const emitPointerAndMouse = (pType: string, mType: string) => {
        const common = {
          clientX,
          clientY,
          button: btn,
          buttons: mouseState.buttons,
          bubbles: true,
          cancelable: true,
        };
        if (typeof PointerEvent === 'function') {
          dispatchSynthetic(new PointerEvent(pType, { ...common, pointerId: 1, pointerType: 'mouse' }));
        }
        dispatchSynthetic(new MouseEvent(mType, common));
      };

      if (act === 'move') {
        emitPointerAndMouse('pointermove', 'mousemove');
      } else if (act === 'down') {
        mouseState.buttons |= mask;
        emitPointerAndMouse('pointerdown', 'mousedown');
        recordInputEvent('down', `Mouse${btn}`);
      } else if (act === 'up') {
        mouseState.buttons &= ~mask;
        emitPointerAndMouse('pointerup', 'mouseup');
        recordInputEvent('up', `Mouse${btn}`);
      } else if (act === 'click') {
        mouseState.buttons |= mask;
        emitPointerAndMouse('pointerdown', 'mousedown');
        mouseState.buttons &= ~mask;
        emitPointerAndMouse('pointerup', 'mouseup');
        dispatchSynthetic(
          new MouseEvent('click', {
            clientX,
            clientY,
            button: btn,
            buttons: mouseState.buttons,
            bubbles: true,
            cancelable: true,
          })
        );
        recordInputEvent('down', `Mouse${btn}`);
        recordInputEvent('up', `Mouse${btn}`);
      } else if (act === 'wheel') {
        dispatchSynthetic(
          new WheelEvent('wheel', {
            clientX,
            clientY,
            deltaX: typeof action.deltaX === 'number' ? action.deltaX : 0,
            deltaY: typeof action.deltaY === 'number' ? action.deltaY : 0,
            bubbles: true,
            cancelable: true,
          })
        );
      }
      return;
    }

    if (action.kind === 'gamepad') {
      const newlyConnected = applyGamepadAction(virtualGamepad, action, simTimeMs);
      if (newlyConnected && typeof window !== 'undefined') {
        try {
          const gpList = navigator.getGamepads?.();
          const gp = gpList && gpList[0] ? gpList[0] : null;
          if (gp && typeof GamepadEvent === 'function') {
            window.dispatchEvent(new GamepadEvent('gamepadconnected', { gamepad: gp }));
          }
        } catch {
          // Ignore if GamepadEvent constructor is unavailable
        }
      }
      pollGamepadInputs();
    }
  }

  function recordFrameHistoryIfSupported(): void {
    if (typeof window.__PLAYTEST_SAVE_STATE__ !== 'function') return;
    try {
      const stateData = window.__PLAYTEST_SAVE_STATE__();
      frameHistory.push({
        frameIndex: simFrameIndex,
        simTimeMs,
        stateData,
        activeInputs: getActiveInputsSnapshot(),
        inputHistoryLen: inputTimeline.length,
      });
    } catch {
      // Ignore transient state save errors
    }
  }

  function restoreActiveInputsState(targetInputs: PlaytestActiveInputs): void {
    releaseHeldInputs(true);
    mouseState.x = targetInputs.mouse.x;
    mouseState.y = targetInputs.mouse.y;
    mouseState.buttons = targetInputs.mouse.buttons;
    virtualGamepad.connected = targetInputs.gamepad.connected;
    virtualGamepad.buttons.fill(0);
    for (const [k, v] of Object.entries(targetInputs.gamepad.buttons)) {
      const idx = Number.parseInt(k, 10);
      if (idx >= 0 && idx < virtualGamepad.buttons.length) {
        virtualGamepad.buttons[idx] = v;
      }
    }
    for (let i = 0; i < 4; i++) {
      virtualGamepad.axes[i] = targetInputs.gamepad.axes[i] ?? 0;
    }
    for (const code of targetInputs.keys) {
      dispatchInputAction({ kind: 'key', action: 'hold', code }, false);
    }
  }

  window.__PLAYTEST_PAUSED__ = Boolean(cfg.initialPaused);
  let nextRafId = 1;
  const pendingRafCallbacks: Array<{ id: number; cb: FrameRequestCallback }> = [];
  const origRAF = window.requestAnimationFrame.bind(window);
  const origCancelRAF = window.cancelAnimationFrame.bind(window);

  function executePendingRafBatch(frameTimestampMs: number): void {
    if (tornDown) return;
    if (pendingRafCallbacks.length === 0) return;
    // Advance virtual simulation clock & frame counter BEFORE invoking callbacks so
    // Go/Ebitengine's performance.now() and any frame-indexed rendering see the exact new frame.
    simFrameIndex++;
    simTimeMs = frameTimestampMs;
    const virtualRafTimestamp = virtualPerfBaseMs + simTimeMs;
    const batch = pendingRafCallbacks.splice(0, pendingRafCallbacks.length);
    for (const item of batch) {
      item.cb(virtualRafTimestamp);
    }
    recordFrameHistoryIfSupported();
    if (dvrRecording) {
      captureLiveVideoFrame(simTimeMs, isStepping);
    }
  }

  let liveLoopScheduled = false;
  function scheduleLiveLoop(): void {
    if (liveLoopScheduled || tornDown || window.__PLAYTEST_PAUSED__ || isStepping) {
      return;
    }
    liveLoopScheduled = true;
    origRAF((wallMs) => {
      liveLoopScheduled = false;
      if (tornDown || window.__PLAYTEST_PAUSED__ || isStepping) {
        return;
      }
      if (pacingMode === 'headless') {
        lastLiveStepWallMs = wallMs;
        liveLoopAccumulatorMs = 0;
        const burstStart = origPerfNow();
        const maxStepsPerTick = 8;
        const timeBudgetMs = 12;
        for (let step = 0; step < maxStepsPerTick; step++) {
          if (
            tornDown ||
            window.__PLAYTEST_PAUSED__ ||
            isStepping ||
            pendingRafCallbacks.length === 0
          ) {
            break;
          }
          executePendingRafBatch(simTimeMs + NOMINAL_FRAME_MS);
          if (origPerfNow() - burstStart >= timeBudgetMs) {
            break;
          }
        }
      } else {
        const dtWall =
          lastLiveStepWallMs > 0 ? Math.max(0, Math.min(wallMs - lastLiveStepWallMs, 100)) : NOMINAL_FRAME_MS;
        lastLiveStepWallMs = wallMs;
        const effectivePace = Math.max(0.1, Math.min(4.0, pace));
        liveLoopAccumulatorMs = Math.min(
          liveLoopAccumulatorMs + dtWall * effectivePace,
          NOMINAL_FRAME_MS * 8
        );
        let stepsRun = 0;
        const maxStepsPerTick = Math.max(1, Math.ceil(effectivePace * 2));
        while (
          liveLoopAccumulatorMs >= NOMINAL_FRAME_MS - 0.5 &&
          stepsRun < maxStepsPerTick &&
          pendingRafCallbacks.length > 0 &&
          !tornDown &&
          !window.__PLAYTEST_PAUSED__ &&
          !isStepping
        ) {
          executePendingRafBatch(simTimeMs + NOMINAL_FRAME_MS);
          liveLoopAccumulatorMs -= NOMINAL_FRAME_MS;
          stepsRun++;
        }
      }
      if (pendingRafCallbacks.length > 0 && !window.__PLAYTEST_PAUSED__ && !isStepping) {
        scheduleLiveLoop();
      }
    });
  }

  window.requestAnimationFrame = (callback: FrameRequestCallback): number => {
    const id = nextRafId++;
    pendingRafCallbacks.push({ id, cb: callback });
    if (!window.__PLAYTEST_PAUSED__ && !isStepping && !tornDown) {
      scheduleLiveLoop();
    }
    return id;
  };

  window.cancelAnimationFrame = (id: number): void => {
    const idx = pendingRafCallbacks.findIndex((item) => item.id === id);
    if (idx >= 0) {
      pendingRafCallbacks.splice(idx, 1);
      return;
    }
    origCancelRAF(id);
  };

  async function sleepMs(ms: number): Promise<void> {
    if (ms <= 0) return;
    await new Promise<void>((resolve) => window.setTimeout(resolve, ms));
  }

  async function waitForPendingRaf(maxAttempts = 25): Promise<void> {
    if (pendingRafCallbacks.length > 0) return;
    await Promise.resolve();
    for (let attempt = 0; attempt < maxAttempts && pendingRafCallbacks.length === 0 && !tornDown; attempt++) {
      await sleepMs(2);
    }
  }

  async function stepSimulationFrames(
    count: number,
    inputs?: PlaytestInputAction[],
    overridePacingMode?: PlaytestPacingMode,
    overridePace?: number
  ): Promise<void> {
    const totalFrames = Math.max(1, Math.min(6000, Math.floor(count || 1)));
    const effectiveMode = overridePacingMode || pacingMode;
    const effectivePace =
      typeof overridePace === 'number' && Number.isFinite(overridePace)
        ? Math.max(0.1, Math.min(4.0, overridePace))
        : pace;
    const schedule = buildInputSchedule(inputs, totalFrames);

    window.__PLAYTEST_PAUSED__ = true;
    syncAudioState();
    isStepping = true;
    try {
      if (dvrRecording) {
        const activeCanvas = window.__ACTIVE_GAME_CANVAS__ || document.querySelector('canvas');
        if (activeCanvas && activeCanvas.width >= 16 && activeCanvas.height >= 16) {
          const { crop } = ensureActiveCrop(activeCanvas, true);
          ensureLiveEncoder(crop.width, crop.height);
          if (encoderInitPromise) {
            try {
              await encoderInitPromise;
            } catch {
              // Ignore encoder init failure; fallback still renders frames
            }
          }
        }
      }
      const frameDelayMs = effectiveMode === 'copilot' ? NOMINAL_FRAME_MS / effectivePace : 0;
      for (let i = 0; i < totalFrames; i++) {
        if (tornDown) break;
        const scheduled = schedule.get(i);
        if (scheduled) {
          for (const act of scheduled) {
            dispatchInputAction(act, true);
          }
        }
        await waitForPendingRaf();
        const t0 = origPerfNow();
        executePendingRafBatch(simTimeMs + NOMINAL_FRAME_MS);
        if (frameDelayMs > 0) {
          const elapsed = origPerfNow() - t0;
          const remaining = frameDelayMs - elapsed;
          if (remaining > 1) {
            await sleepMs(remaining);
          }
        } else if ((i + 1) % 8 === 0) {
          // Yield briefly so WebGL / VideoEncoder / Go WASM scheduler stays responsive in fast mode.
          await sleepMs(0);
        }
      }
      // Dispatch any trailing release actions scheduled at offset === totalFrames
      const trailing = schedule.get(totalFrames);
      if (trailing) {
        for (const act of trailing) {
          dispatchInputAction(act, true);
        }
      }
      if (dvrRecording) {
        await flushLiveEncoder();
      }
    } finally {
      isStepping = false;
    }
  }

  function buildReloadReplayPlan(
    targetFrame: number,
    timelinePrefix: TimelineEntry[]
  ): RunnerReloadReplayPlan {
    const cleanTarget = Math.max(0, Math.floor(targetFrame));
    return {
      targetFrame: cleanTarget,
      timeline: timelinePrefix
        .filter((e) => e.frameIndex <= cleanTarget)
        .map((e) => ({
          frameIndex: e.frameIndex,
          action: JSON.parse(JSON.stringify(e.action)) as PlaytestInputAction,
        })),
      snapshots: snapshotStore.exportAll(),
      pacingMode,
      pace,
      dvrRecording,
    };
  }

  async function replayTimelineOnFreshRunner(plan: RunnerReloadReplayPlan): Promise<void> {
    const cleanTarget = Math.max(0, Math.floor(plan.targetFrame));
    window.__PLAYTEST_PAUSED__ = true;
    syncAudioState();
    snapshotStore.importAll(
      plan.snapshots as { seq?: number; snapshots?: StoredSnapshot[] } | undefined
    );
    if (plan.pacingMode === 'headless' || plan.pacingMode === 'copilot') {
      pacingMode = plan.pacingMode;
    }
    if (typeof plan.pace === 'number' && Number.isFinite(plan.pace)) {
      pace = Math.max(0.1, Math.min(4.0, plan.pace));
    }

    const byFrame = new Map<number, PlaytestInputAction[]>();
    for (const entry of plan.timeline || []) {
      if (entry.frameIndex > cleanTarget) continue;
      let list = byFrame.get(entry.frameIndex);
      if (!list) {
        list = [];
        byFrame.set(entry.frameIndex, list);
      }
      list.push(entry.action);
    }

    const targetDvrRecording = typeof plan.dvrRecording === 'boolean' ? plan.dvrRecording : dvrRecording;
    // Pause DVR recording while fast-forwarding deterministic replay so replay frames do not pollute DVR.
    dvrRecording = false;
    isStepping = true;
    try {
      await waitForPendingRaf(200);
      for (let f = 0; f < cleanTarget; f++) {
        if (tornDown) break;
        const acts = byFrame.get(f);
        if (acts) {
          for (const act of acts) {
            dispatchInputAction(act, true);
          }
        }
        await waitForPendingRaf();
        executePendingRafBatch(simTimeMs + NOMINAL_FRAME_MS);
        if ((f + 1) % 16 === 0) {
          await sleepMs(0);
        }
      }
      const trailing = byFrame.get(cleanTarget);
      if (trailing) {
        for (const act of trailing) {
          dispatchInputAction(act, true);
        }
      }
    } finally {
      isStepping = false;
      dvrRecording = targetDvrRecording;
    }
  }

  async function rewindToFrame(targetFrame: number): Promise<RunnerReloadReplayPlan | null> {
    const clampedTarget = Math.max(0, Math.min(simFrameIndex, Math.floor(targetFrame)));
    window.__PLAYTEST_PAUSED__ = true;
    syncAudioState();

    // Fast path: native state hook + frame history buffer
    if (typeof window.__PLAYTEST_LOAD_STATE__ === 'function') {
      const rec = frameHistory.findClosestAtOrBefore(clampedTarget);
      if (rec) {
        window.__PLAYTEST_LOAD_STATE__(rec.stateData);
        simFrameIndex = rec.frameIndex;
        simTimeMs = rec.simTimeMs;
        inputTimeline = inputTimeline.slice(0, rec.inputHistoryLen);
        frameHistory.truncateAfter(rec.frameIndex);
        restoreActiveInputsState(rec.activeInputs);
        if (typeof window.__PLAYTEST_RENDER_FRAME__ === 'function') {
          window.__PLAYTEST_RENDER_FRAME__();
        }
        // If rec was slightly before clampedTarget, step the delta frames deterministically
        if (rec.frameIndex < clampedTarget) {
          await stepSimulationFrames(clampedTarget - rec.frameIndex, undefined, 'headless');
        }
        return null;
      }
    }

    // Fallback path: request clean iframe reload + deterministic fast-forward replay from parent WasmRunner
    return buildReloadReplayPlan(clampedTarget, inputTimeline);
  }

  async function restoreSnapshotByNameOrId(nameOrId: string): Promise<RunnerReloadReplayPlan | null> {
    const snap = snapshotStore.find(nameOrId);
    if (!snap) {
      throw new Error(`Snapshot "${nameOrId}" not found.`);
    }
    window.__PLAYTEST_PAUSED__ = true;
    syncAudioState();

    if (snap.summary.hasStateHook && typeof window.__PLAYTEST_LOAD_STATE__ === 'function') {
      window.__PLAYTEST_LOAD_STATE__(JSON.parse(JSON.stringify(snap.stateData)));
      simFrameIndex = snap.summary.frameIndex;
      simTimeMs = snap.summary.simTimeMs;
      inputTimeline =
        snap.inputHistory.length > 0
          ? (JSON.parse(JSON.stringify(snap.inputHistory)) as TimelineEntry[])
          : [];
      frameHistory.truncateAfter(simFrameIndex);
      restoreActiveInputsState(snap.activeInputs);
      if (typeof window.__PLAYTEST_RENDER_FRAME__ === 'function') {
        window.__PLAYTEST_RENDER_FRAME__();
      }
      recordFrameHistoryIfSupported();
      return null;
    }

    return buildReloadReplayPlan(snap.summary.frameIndex, snap.inputHistory);
  }

  // 5. Console & Go Panic Ring Buffer Hook
  const origLog = console.log.bind(console);
  const origWarn = console.warn.bind(console);
  const origError = console.error.bind(console);

  console.log = (...args: unknown[]) => {
    origLog(...args);
    const text = formatConsoleArgs(args);
    postToParent({ type: 'LOG', level: 'log', text });
    if (text.startsWith('panic:') || text.includes('runtime error:')) {
      postToParent({ type: 'PANIC', message: text });
    }
  };

  console.warn = (...args: unknown[]) => {
    origWarn(...args);
    postToParent({ type: 'LOG', level: 'warn', text: formatConsoleArgs(args) });
  };

  console.error = (...args: unknown[]) => {
    origError(...args);
    const text = formatConsoleArgs(args);
    postToParent({ type: 'LOG', level: 'error', text });
    if (text.startsWith('panic:') || text.includes('runtime error:')) {
      postToParent({ type: 'PANIC', message: text });
    }
  };

  window.addEventListener('error', (e) => {
    const msg = e.error ? e.error.stack || e.error.message : e.message;
    postToParent({ type: 'PANIC', message: 'Uncaught WASM Error: ' + msg });
  });

  window.addEventListener('unhandledrejection', (e) => {
    const reason = e.reason as Error | unknown;
    const msg =
      reason instanceof Error
        ? reason.stack || reason.message
        : reason
          ? String(reason)
          : 'Unknown rejection';
    postToParent({ type: 'PANIC', message: 'Unhandled WASM Rejection: ' + msg });
  });

  // 6. Capture-Phase Hotkey, Human Input Timeline Recording, & Scroll-Lock Listener
  function resolveHumanMouseCanvasCoords(e: MouseEvent): { x: number; y: number } {
    const canvas = window.__ACTIVE_GAME_CANVAS__ || document.querySelector('canvas');
    if (!canvas) {
      return { x: Math.round(e.clientX), y: Math.round(e.clientY) };
    }
    const rect = canvas.getBoundingClientRect();
    const sx = rect.width > 0 ? canvas.width / rect.width : 1;
    const sy = rect.height > 0 ? canvas.height / rect.height : 1;
    return {
      x: Math.round((e.clientX - rect.left) * sx),
      y: Math.round((e.clientY - rect.top) * sy),
    };
  }

  window.addEventListener(
    'keydown',
    (e) => {
      if (e.code === 'F8' || e.code === 'Backquote') {
        e.preventDefault();
        e.stopPropagation();
        postToParent({ type: 'TOGGLE_PAUSE' });
        return;
      }
      if (!e.repeat) {
        const control = e.code || e.key;
        if (!window.__PLAYTEST_PAUSED__ && control) {
          heldKeys.add(control);
          if (!isDispatchingSyntheticInput && !tornDown) {
            pushInputTimeline({
              frameIndex: simFrameIndex,
              action: {
                kind: 'key',
                action: 'hold',
                code: e.code || control,
                key: e.key,
                shiftKey: e.shiftKey,
                ctrlKey: e.ctrlKey,
                altKey: e.altKey,
                metaKey: e.metaKey,
              },
            });
          }
        }
        recordInputEvent('down', control);
      }
      if (
        e.code === 'Space' ||
        e.code === 'ArrowUp' ||
        e.code === 'ArrowDown' ||
        e.code === 'ArrowLeft' ||
        e.code === 'ArrowRight' ||
        e.code === 'Tab'
      ) {
        e.preventDefault();
      }
    },
    { capture: true }
  );

  window.addEventListener(
    'keyup',
    (e) => {
      if (e.code === 'F8' || e.code === 'Backquote') {
        return;
      }
      const control = e.code || e.key;
      heldKeys.delete(control);
      if (!isDispatchingSyntheticInput && !tornDown && !window.__PLAYTEST_PAUSED__ && control) {
        pushInputTimeline({
          frameIndex: simFrameIndex,
          action: {
            kind: 'key',
            action: 'release',
            code: e.code || control,
            key: e.key,
          },
        });
      }
      recordInputEvent('up', control);
    },
    { capture: true }
  );

  window.addEventListener(
    'mousedown',
    (e) => {
      if (isDispatchingSyntheticInput || tornDown || window.__PLAYTEST_PAUSED__) return;
      const { x, y } = resolveHumanMouseCanvasCoords(e);
      mouseState.x = x;
      mouseState.y = y;
      mouseState.buttons |= mouseButtonBitmask(e.button);
      pushInputTimeline({
        frameIndex: simFrameIndex,
        action: { kind: 'mouse', action: 'down', x, y, button: e.button },
      });
      recordInputEvent('down', `Mouse${e.button}`);
    },
    { capture: true }
  );

  window.addEventListener(
    'mouseup',
    (e) => {
      if (isDispatchingSyntheticInput || tornDown || window.__PLAYTEST_PAUSED__) return;
      const { x, y } = resolveHumanMouseCanvasCoords(e);
      mouseState.x = x;
      mouseState.y = y;
      mouseState.buttons &= ~mouseButtonBitmask(e.button);
      pushInputTimeline({
        frameIndex: simFrameIndex,
        action: { kind: 'mouse', action: 'up', x, y, button: e.button },
      });
      recordInputEvent('up', `Mouse${e.button}`);
    },
    { capture: true }
  );

  window.addEventListener(
    'mousemove',
    (e) => {
      if (isDispatchingSyntheticInput || tornDown || window.__PLAYTEST_PAUSED__) return;
      const { x, y } = resolveHumanMouseCanvasCoords(e);
      mouseState.x = x;
      mouseState.y = y;
      if (simFrameIndex !== lastHumanMouseMoveFrame && (x !== lastHumanMouseX || y !== lastHumanMouseY)) {
        lastHumanMouseMoveFrame = simFrameIndex;
        lastHumanMouseX = x;
        lastHumanMouseY = y;
        pushInputTimeline({
          frameIndex: simFrameIndex,
          action: { kind: 'mouse', action: 'move', x, y },
        });
      }
    },
    { capture: true }
  );

  // 7. Focus & Audio Unlock Tracking
  window.addEventListener('focus', () => {
    postToParent({ type: 'FOCUS_CHANGE', focused: true });
    syncAudioState();
  });
  window.addEventListener('blur', () => {
    releaseHeldInputs();
    postToParent({ type: 'FOCUS_CHANGE', focused: false });
  });
  window.addEventListener(
    'pointerdown',
    () => {
      window.focus();
      document.body.focus();
      const canvas = window.__ACTIVE_GAME_CANVAS__ || document.querySelector('canvas');
      if (canvas && typeof canvas.focus === 'function') {
        canvas.focus();
      }
      postToParent({ type: 'FOCUS_CHANGE', focused: true });
      syncAudioState();
    },
    { capture: true }
  );

  // 8. Parent Message Receiver
  window.addEventListener('message', (event: MessageEvent) => {
    const msg = event.data as RunnerParentMessage | null;
    if (!msg || msg.source !== 'playtest-runner-parent' || msg.runnerId !== runnerId) {
      return;
    }

    const replyCommand = (
      requestId: number | undefined,
      payload: Omit<RunnerChildMessage, 'source' | 'runnerId' | 'type' | 'requestId'>
    ) => {
      if (!requestId) return;
      postToParent({
        type: 'COMMAND_RESULT',
        requestId,
        ...payload,
      });
    };

    switch (msg.type) {
      case 'TEARDOWN': {
        performTeardown();
        return;
      }

      case 'SET_PAUSED': {
        const nextPaused = Boolean(msg.paused);
        const wasPaused = Boolean(window.__PLAYTEST_PAUSED__);
        window.__PLAYTEST_PAUSED__ = nextPaused;
        syncAudioState();
        if (nextPaused && !wasPaused) {
          releaseHeldInputs();
          if (lastCapturedRafMs >= 0 && dvrRecording) {
            captureLiveVideoFrame(simTimeMs, true);
          }
          lastCapturedRafMs = -1;
          lastLiveStepWallMs = 0;
          liveLoopAccumulatorMs = 0;
          forceNextKeyFrame = true;
          void sendDvrSyncToParent(msg.requestId || 0);
        }
        if (wasPaused && !nextPaused) {
          lastCapturedRafMs = -1;
          forceNextKeyFrame = true;
          lastLiveStepWallMs = 0;
          liveLoopAccumulatorMs = 0;
          if (pendingRafCallbacks.length > 0) {
            scheduleLiveLoop();
          }
        }
        postToParent({ type: 'TELEMETRY', telemetry: buildTelemetry(false) });
        return;
      }

      case 'SET_MUTED': {
        isMuted = Boolean(msg.muted);
        syncAudioState();
        return;
      }

      case 'CAPTURE_NOW':
      case 'REQUEST_DVR_SYNC': {
        if (!window.__PLAYTEST_PAUSED__ && dvrRecording) {
          captureLiveVideoFrame(simTimeMs, true);
        }
        void sendDvrSyncToParent(msg.requestId || 0);
        return;
      }

      case 'DISPATCH_KEY': {
        const code = msg.code || 'Space';
        const key = msg.key || ' ';
        const evType = msg.keyEventType || 'keydown';
        dispatchInputAction(
          {
            kind: 'key',
            action: evType === 'keyup' ? 'release' : 'hold',
            code,
            key,
          },
          true
        );
        return;
      }

      case 'FOCUS_GAME': {
        window.focus();
        document.body.focus();
        const canvas = window.__ACTIVE_GAME_CANVAS__ || document.querySelector('canvas');
        if (canvas && typeof canvas.focus === 'function') {
          canvas.focus();
        }
        postToParent({ type: 'FOCUS_CHANGE', focused: true });
        syncAudioState();
        return;
      }

      case 'EXEC': {
        const reqId = msg.requestId;
        const action = msg.action as PlaytestRunnerAction | undefined;
        const params = (msg.params || {}) as Record<string, unknown>;
        const includeThumbnails = Boolean(params.includeThumbnails);

        execQueue = execQueue
          .catch(() => {})
          .then(async () => {
            if (tornDown) {
              replyCommand(reqId, { ok: false, error: 'Playtest runner was torn down.' });
              return;
            }
            try {
              switch (action) {
                case 'get_telemetry': {
                  replyCommand(reqId, {
                    ok: true,
                    telemetry: buildTelemetry(includeThumbnails),
                  });
                  return;
                }

                case 'set_pacing': {
                  if (params.pacingMode === 'headless' || params.pacingMode === 'copilot') {
                    pacingMode = params.pacingMode;
                  }
                  if (typeof params.pace === 'number' && Number.isFinite(params.pace)) {
                    pace = Math.max(0.1, Math.min(4.0, params.pace));
                  }
                  lastLiveStepWallMs = 0;
                  liveLoopAccumulatorMs = 0;
                  const tel = buildTelemetry(includeThumbnails);
                  postToParent({ type: 'TELEMETRY', telemetry: tel });
                  replyCommand(reqId, { ok: true, telemetry: tel });
                  return;
                }

              case 'step_frames': {
                const frames = typeof params.frames === 'number' ? params.frames : 1;
                const inputs = Array.isArray(params.inputs)
                  ? (params.inputs as PlaytestInputAction[])
                  : undefined;
                const pm =
                  params.pacingMode === 'headless' || params.pacingMode === 'copilot'
                    ? (params.pacingMode as PlaytestPacingMode)
                    : undefined;
                const p =
                  typeof params.pace === 'number' && Number.isFinite(params.pace)
                    ? params.pace
                    : undefined;
                await stepSimulationFrames(frames, inputs, pm, p);
                const tel = buildTelemetry(includeThumbnails);
                postToParent({ type: 'TELEMETRY', telemetry: tel });
                replyCommand(reqId, { ok: true, telemetry: tel });
                return;
              }

              case 'rewind_frames': {
                const target =
                  typeof params.targetFrame === 'number' && Number.isFinite(params.targetFrame)
                    ? params.targetFrame
                    : simFrameIndex -
                      Math.max(1, Math.floor(typeof params.frames === 'number' ? params.frames : 1));
                const replayPlan = await rewindToFrame(target);
                if (replayPlan) {
                  replyCommand(reqId, { ok: true, needsReloadReplay: replayPlan });
                  return;
                }
                const tel = buildTelemetry(includeThumbnails);
                postToParent({ type: 'TELEMETRY', telemetry: tel });
                replyCommand(reqId, { ok: true, telemetry: tel });
                return;
              }

              case 'inject_input': {
                const events = Array.isArray(params.events)
                  ? (params.events as PlaytestInputAction[])
                  : [];
                const stepCount =
                  typeof params.stepFrames === 'number' && params.stepFrames > 0
                    ? Math.floor(params.stepFrames)
                    : 0;
                if (stepCount > 0) {
                  await stepSimulationFrames(stepCount, events);
                } else {
                  for (const ev of events) {
                    dispatchInputAction(ev, true);
                  }
                }
                const tel = buildTelemetry(includeThumbnails);
                postToParent({ type: 'TELEMETRY', telemetry: tel });
                replyCommand(reqId, { ok: true, telemetry: tel });
                return;
              }

              case 'snapshot_save': {
                const hasStateHook = typeof window.__PLAYTEST_SAVE_STATE__ === 'function';
                const stateData = hasStateHook ? window.__PLAYTEST_SAVE_STATE__!() : null;
                const vp = getViewportMeta();
                const stored = snapshotStore.save({
                  name:
                    (typeof params.name === 'string' && params.name.trim()) ||
                    `snapshot-${simFrameIndex}`,
                  notes: typeof params.notes === 'string' ? params.notes : undefined,
                  frameIndex: simFrameIndex,
                  simTimeMs,
                  viewport: { width: vp.width || 640, height: vp.height || 360 },
                  thumbnailDataUrl: captureCanvasDataUrl(240),
                  stateData,
                  hasStateHook,
                  inputHistory: hasStateHook ? [] : inputTimeline,
                  activeInputs: getActiveInputsSnapshot(),
                });
                const summary = includeThumbnails
                  ? stored.summary
                  : { ...stored.summary, thumbnailDataUrl: undefined };
                const tel = buildTelemetry(includeThumbnails);
                postToParent({ type: 'TELEMETRY', telemetry: buildTelemetry(true) });
                replyCommand(reqId, {
                  ok: true,
                  snapshot: summary,
                  snapshots: tel.snapshots,
                  telemetry: tel,
                });
                return;
              }

              case 'snapshot_list': {
                const tel = buildTelemetry(includeThumbnails);
                replyCommand(reqId, {
                  ok: true,
                  snapshots: tel.snapshots,
                  telemetry: tel,
                });
                return;
              }

              case 'snapshot_restore': {
                const key =
                  (typeof params.nameOrId === 'string' && params.nameOrId) ||
                  (typeof params.name === 'string' && params.name) ||
                  '';
                const replayPlan = await restoreSnapshotByNameOrId(key);
                if (replayPlan) {
                  replyCommand(reqId, { ok: true, needsReloadReplay: replayPlan });
                  return;
                }
                const tel = buildTelemetry(includeThumbnails);
                postToParent({ type: 'TELEMETRY', telemetry: buildTelemetry(true) });
                replyCommand(reqId, { ok: true, telemetry: tel });
                return;
              }

              case 'snapshot_delete': {
                const key =
                  (typeof params.nameOrId === 'string' && params.nameOrId) ||
                  (typeof params.name === 'string' && params.name) ||
                  '';
                const deleted = snapshotStore.delete(key);
                if (!deleted) {
                  replyCommand(reqId, {
                    ok: false,
                    error: `Snapshot "${key}" not found.`,
                  });
                  return;
                }
                const tel = buildTelemetry(includeThumbnails);
                postToParent({ type: 'TELEMETRY', telemetry: buildTelemetry(true) });
                replyCommand(reqId, {
                  ok: true,
                  snapshots: tel.snapshots,
                  telemetry: tel,
                });
                return;
              }

              case 'dvr_start': {
                await flushLiveEncoder();
                dvrRecording = true;
                dvrStartFrame = simFrameIndex;
                dvrEndFrame = simFrameIndex;
                dvrStartChunkIndex = countDvrChunks();
                dvrEndChunkIndex = -1;
                lastCapturedRafMs = -1;
                forceNextKeyFrame = true;
                const activeCanvas = window.__ACTIVE_GAME_CANVAS__ || document.querySelector('canvas');
                if (activeCanvas && activeCanvas.width >= 16 && activeCanvas.height >= 16) {
                  const { crop } = ensureActiveCrop(activeCanvas, true);
                  ensureLiveEncoder(crop.width, crop.height);
                  if (encoderInitPromise) {
                    try {
                      await encoderInitPromise;
                    } catch {
                      // Ignore encoder init error
                    }
                  }
                }
                captureLiveVideoFrame(simTimeMs, true);
                const tel = buildTelemetry(includeThumbnails);
                postToParent({ type: 'TELEMETRY', telemetry: tel });
                replyCommand(reqId, { ok: true, dvr: tel.dvr, telemetry: tel });
                return;
              }

              case 'dvr_stop': {
                if (dvrRecording) {
                  captureLiveVideoFrame(simTimeMs, true);
                  await flushLiveEncoder();
                }
                dvrRecording = false;
                dvrEndFrame = simFrameIndex;
                const totalChunks = countDvrChunks();
                dvrEndChunkIndex = totalChunks > 0 ? totalChunks - 1 : -1;
                const tel = buildTelemetry(includeThumbnails);
                postToParent({ type: 'TELEMETRY', telemetry: tel });
                replyCommand(reqId, { ok: true, dvr: tel.dvr, telemetry: tel });
                return;
              }

              case 'capture_screenshot': {
                const dataUrl = captureCanvasDataUrl(0);
                const tel = buildTelemetry(includeThumbnails);
                if (!dataUrl) {
                  replyCommand(reqId, {
                    ok: false,
                    error: 'No active game canvas available to capture screenshot.',
                    telemetry: tel,
                  });
                  return;
                }
                replyCommand(reqId, {
                  ok: true,
                  screenshotDataUrl: dataUrl,
                  telemetry: tel,
                });
                return;
              }

              case 'replay_timeline': {
                const plan = params.plan as RunnerReloadReplayPlan | undefined;
                if (!plan) {
                  replyCommand(reqId, { ok: false, error: 'Missing replay plan.' });
                  return;
                }
                await replayTimelineOnFreshRunner(plan);
                const tel = buildTelemetry(includeThumbnails);
                postToParent({ type: 'TELEMETRY', telemetry: buildTelemetry(true) });
                replyCommand(reqId, { ok: true, telemetry: tel });
                return;
              }

              default: {
                replyCommand(reqId, {
                  ok: false,
                  error: `Unsupported runner action: ${String(action)}`,
                });
              }
            }
          } catch (err) {
            replyCommand(reqId, {
              ok: false,
              error: err instanceof Error ? err.message : String(err),
            });
          }
        });
        return;
      }
    }
  });

  window.addEventListener('pagehide', () => {
    performTeardown();
  });

  // 9. Boot Demo Calibration Scene or Authenticated Go WASM Binary
  void (async () => {
    if (cfg.demoMode) {
      const canvas = document.createElement('canvas');
      canvas.width = 640;
      canvas.height = 360;
      document.body.appendChild(canvas);
      const ctx = canvas.getContext('2d');
      if (!ctx) return;
      const keys: Record<string, boolean> = {};
      window.addEventListener('keydown', (e) => {
        keys[e.code] = true;
      });
      window.addEventListener('keyup', (e) => {
        keys[e.code] = false;
      });
      let playerX = 140;
      let playerY = 230;
      let velY = 0;
      let lastClickX = -1;
      let lastClickY = -1;
      canvas.addEventListener('mousedown', (e) => {
        const rect = canvas.getBoundingClientRect();
        const sx = rect.width > 0 ? canvas.width / rect.width : 1;
        const sy = rect.height > 0 ? canvas.height / rect.height : 1;
        lastClickX = Math.round((e.clientX - rect.left) * sx);
        lastClickY = Math.round((e.clientY - rect.top) * sy);
      });

      const renderScene = () => {
        ctx.fillStyle = '#0F172A';
        ctx.fillRect(0, 0, 640, 360);
        ctx.fillStyle = '#1E293B';
        ctx.fillRect(0, 262, 640, 98);
        if (lastClickX >= 0 && lastClickY >= 0) {
          ctx.fillStyle = '#38BDF8';
          ctx.beginPath();
          ctx.arc(lastClickX, lastClickY, 8, 0, Math.PI * 2);
          ctx.fill();
        }
        ctx.fillStyle = '#22C55E';
        ctx.fillRect(Math.round(playerX - 16), Math.round(playerY - 32), 32, 32);
        ctx.fillStyle = '#94A3B8';
        ctx.font = '12px monospace';
        ctx.fillText(`F:${simFrameIndex} X:${Math.round(playerX)} Y:${Math.round(playerY)}`, 12, 22);
      };

      window.__PLAYTEST_SAVE_STATE__ = () => ({
        playerX,
        playerY,
        velY,
        lastClickX,
        lastClickY,
        keys: { ...keys },
      });
      window.__PLAYTEST_LOAD_STATE__ = (raw: unknown) => {
        const s = raw as {
          playerX?: number;
          playerY?: number;
          velY?: number;
          lastClickX?: number;
          lastClickY?: number;
          keys?: Record<string, boolean>;
        } | null;
        if (!s || typeof s !== 'object') return;
        playerX = typeof s.playerX === 'number' ? s.playerX : 140;
        playerY = typeof s.playerY === 'number' ? s.playerY : 230;
        velY = typeof s.velY === 'number' ? s.velY : 0;
        lastClickX = typeof s.lastClickX === 'number' ? s.lastClickX : -1;
        lastClickY = typeof s.lastClickY === 'number' ? s.lastClickY : -1;
        for (const k of Object.keys(keys)) delete keys[k];
        if (s.keys) {
          Object.assign(keys, s.keys);
        }
      };
      window.__PLAYTEST_RENDER_FRAME__ = renderScene;

      renderScene();
      recordFrameHistoryIfSupported();
      console.log('[Playtest Calibration Scene] Ready (640x360).');
      postToParent({ type: 'READY', telemetry: buildTelemetry(false) });

      const step = () => {
        const gp = navigator.getGamepads?.()?.[0];
        const gpLeft = Boolean(gp && ((gp.axes[0] ?? 0) < -0.3 || gp.buttons[14]?.pressed));
        const gpRight = Boolean(gp && ((gp.axes[0] ?? 0) > 0.3 || gp.buttons[15]?.pressed));
        const gpJump = Boolean(gp && gp.buttons[0]?.pressed);

        if (keys.ArrowLeft || keys.KeyA || gpLeft) playerX = Math.max(24, playerX - 3.5);
        if (keys.ArrowRight || keys.KeyD || gpRight) playerX = Math.min(616, playerX + 3.5);
        if ((keys.Space || keys.ArrowUp || keys.KeyW || gpJump) && playerY >= 230) velY = -9.5;
        playerY += velY;
        if (playerY < 230) velY += 0.48;
        else {
          playerY = 230;
          velY = 0;
        }
        renderScene();
        window.requestAnimationFrame(step);
      };
      window.requestAnimationFrame(step);
      return;
    }

    if (typeof window.Go !== 'function') {
      postToParent({
        type: 'PANIC',
        message: 'Go WASM runtime (window.Go) was not defined by wasm_exec.js.',
      });
      return;
    }

    try {
      if (cfg.fsBaseUrl && cfg.wasmToken) {
        installReadOnlyWasmFS({
          fsBaseUrl: cfg.fsBaseUrl,
          fsCwd: cfg.fsCwd,
          wasmToken: cfg.wasmToken,
        });
      }
      const go = new window.Go();
      const wasmFetchOpts = buildWasmFetchInit(cfg);
      postToParent({ type: 'BOOT_STATUS', stage: 'fetching_wasm' });
      const res = await fetch(cfg.wasmBinaryUrl, wasmFetchOpts);
      if (!res.ok) {
        const detail = (await res.text().catch(() => '')).trim();
        throw new Error(
          `Failed to fetch WASM binary (HTTP ${res.status}${detail ? `: ${detail.slice(0, 180)}` : ''})`
        );
      }
      postToParent({ type: 'BOOT_STATUS', stage: 'instantiating_wasm' });
      let result: WebAssembly.WebAssemblyInstantiatedSource;
      if (typeof WebAssembly.instantiateStreaming === 'function') {
        result = await WebAssembly.instantiateStreaming(Promise.resolve(res), go.importObject);
      } else {
        const wasmBytes = await res.arrayBuffer();
        result = await WebAssembly.instantiate(wasmBytes, go.importObject);
      }
      const goRunPromise = go.run(result.instance);
      void goRunPromise.catch((err) => {
        const errMsg = err instanceof Error ? err.stack || err.message : String(err);
        postToParent({
          type: 'PANIC',
          message: 'Go WASM runtime exited with error: ' + errMsg,
        });
      });
      // Wait for Go/Ebitengine main() to create its canvas and register its first rAF callback
      // before signalling READY so immediate step_frames / capture_screenshot never race boot.
      for (let attempt = 0; attempt < 400 && !tornDown; attempt++) {
        if (pendingRafCallbacks.length > 0 && (window.__ACTIVE_GAME_CANVAS__ || document.querySelector('canvas'))) {
          break;
        }
        await sleepMs(10);
      }
      if (!tornDown) {
        postToParent({ type: 'READY', telemetry: buildTelemetry(false) });
      }
    } catch (err) {
      const errMsg = err instanceof Error ? err.stack || err.message : String(err);
      postToParent({
        type: 'PANIC',
        message: 'Failed to instantiate or run Go WASM binary: ' + errMsg,
      });
    }
  })();
}

try {
  bootRunner();
} catch (err) {
  const errMsg = err instanceof Error ? err.stack || err.message : String(err);
  if (window.parent && window.parent !== window) {
    const params = new URLSearchParams(window.location.search);
    const runnerId = Number.parseInt(params.get('runnerId') || '1', 10) || 1;
    window.parent.postMessage(
      {
        source: 'playtest-runner-child',
        runnerId,
        type: 'PANIC',
        message: 'Runner failed during startup: ' + errMsg,
      },
      '*'
    );
  }
}
