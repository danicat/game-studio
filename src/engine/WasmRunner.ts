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

import type { CapturedAudioTrack, DvrInputEvent, DvrVideoTrack, RawMuxVideoChunk } from './Mp4Encoder.ts';
import type {
  PlaytestDvrStatus,
  PlaytestPacingMode,
  PlaytestRunnerAction,
  PlaytestSnapshotSummary,
  PlaytestTelemetry,
  RunnerBootStage,
  RunnerChildMessage,
  RunnerParentMessage,
  RunnerReloadReplayPlan,
} from '../runner/types.ts';

export interface WasmRunnerCallbacks {
  onFrameRecorded?: () => void;
  onPauseChange?: (paused: boolean) => void;
  onFocusChange?: (focused: boolean) => void;
  onTelemetry?: (telemetry: PlaytestTelemetry) => void;
  onLog?: (level: 'log' | 'warn' | 'error', line: string, allLogs: string[]) => void;
  onPanic?: (message: string, allLogs: string[]) => void;
  onStateChange?: (state: 'idle' | 'loading' | 'running' | 'paused' | 'error') => void;
}

export interface WasmRunnerCommandResult {
  ok: boolean;
  error?: string;
  telemetry?: PlaytestTelemetry;
  snapshot?: PlaytestSnapshotSummary;
  snapshots?: PlaytestSnapshotSummary[];
  screenshotDataUrl?: string;
  dvr?: PlaytestDvrStatus;
  needsReloadReplay?: RunnerReloadReplayPlan;
}

export interface WasmRunnerLaunchOptions {
  initialPaused?: boolean;
  pacingMode?: PlaytestPacingMode;
  pace?: number;
}

type ChildMessage = RunnerChildMessage;

const MAX_LOG_LINES = 200;
const BOOT_TIMEOUT_MS = 30_000;
const DVR_SYNC_TIMEOUT_MS = 5_000;
const COMMAND_TIMEOUT_MS = 60_000;

export function formatRunnerBootTimeoutMessage(params: {
  timeoutMs: number;
  origin: string;
  buildId: string;
  iframeLoaded: boolean;
  lastStage: RunnerBootStage | null;
  lastLog?: string;
}): string {
  const sec = Math.round(params.timeoutMs / 1000);
  const logSuffix = params.lastLog ? ` Last console output: ${params.lastLog}` : '';
  if (!params.iframeLoaded) {
    return `[WasmRunner] Playtest runner iframe did not finish loading from ${params.origin} within ${sec}s. Verify the Game Studio MCP server is running (reload the plugin if it recently restarted).${logSuffix}`;
  }
  if (!params.lastStage) {
    return `[WasmRunner] Playtest runner iframe loaded from ${params.origin} but sent no startup handshake within ${sec}s. The runner endpoint may have returned an HTTP error or been blocked by host CSP.${logSuffix}`;
  }
  const stageLabel: Record<RunnerBootStage, string> = {
    runner_loaded: 'runner bootstrap',
    fetching_wasm: 'fetching the compiled WASM binary',
    instantiating_wasm: 'instantiating the compiled WASM module',
  };
  return `[WasmRunner] Timed out after ${sec}s while ${stageLabel[params.lastStage]} (build ${params.buildId}).${logSuffix}`;
}

export function normalizeRunnerOrigin(rawOriginOrUrl: string): string {
  const trimmed = rawOriginOrUrl.trim();
  if (!trimmed) {
    return '';
  }
  const parsed = new URL(trimmed);
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    throw new Error(`[WasmRunner] Unsupported runner origin protocol: ${parsed.protocol}`);
  }
  return parsed.origin;
}

export function isTrustedRunnerMessageEvent(
  event: Pick<MessageEvent, 'origin' | 'source'>,
  expectedOrigin: string,
  expectedWindow: MessageEventSource | null
): boolean {
  if (!expectedOrigin || event.origin !== expectedOrigin) {
    return false;
  }
  if (expectedWindow && event.source !== expectedWindow) {
    return false;
  }
  return true;
}

export class WasmRunner {
  private container: HTMLElement;
  private callbacks: WasmRunnerCallbacks;

  private iframe: HTMLIFrameElement | null = null;
  private currentRunnerId = 0;
  private activeMessageHandler: ((e: MessageEvent) => void) | null = null;
  private trustedRunnerOrigin = '';
  private activeRunnerOrigin = '';
  private lastBuildId = '';
  private lastRunnerUrl = '';

  private lastFrozenCanvas: HTMLCanvasElement | null = null;
  private dvrVideoTrack: DvrVideoTrack | null = null;
  private dvrEncoderError = '';
  private dvrAudio: CapturedAudioTrack | null = null;
  private dvrInputEvents: DvrInputEvent[] = [];
  private dvrSyncSeq = 0;
  private pendingSyncResolvers = new Map<number, () => void>();
  private pendingCommandResolvers = new Map<number, (res: WasmRunnerCommandResult) => void>();
  private inFlightPauseSync: Promise<void> | null = null;
  private latestTelemetry: PlaytestTelemetry | null = null;

  private paused = false;
  private muted = false;
  private focused = false;
  private running = false;
  private consoleLogs: string[] = [];

  constructor(container: HTMLElement, callbacks: WasmRunnerCallbacks = {}) {
    this.container = container;
    this.callbacks = callbacks;
  }

  public setTrustedRunnerOrigin(origin: string): void {
    this.trustedRunnerOrigin = origin.trim() ? normalizeRunnerOrigin(origin) : '';
  }

  public getTrustedRunnerOrigin(): string {
    return this.trustedRunnerOrigin;
  }

  public isRunning(): boolean {
    return this.running;
  }

  public isPaused(): boolean {
    return this.paused;
  }

  public isMuted(): boolean {
    return this.muted;
  }

  public isFocused(): boolean {
    return this.focused;
  }

  public getConsoleLogs(): string[] {
    return [...this.consoleLogs];
  }

  public clearConsoleLogs(): void {
    this.consoleLogs = [];
  }

  public getFrozenCanvas(): HTMLCanvasElement | null {
    return this.lastFrozenCanvas;
  }

  public getDvrVideoTrack(): DvrVideoTrack | null {
    return this.dvrVideoTrack;
  }

  public getDvrEncoderError(): string {
    return this.dvrEncoderError;
  }

  public getDvrAudio(): CapturedAudioTrack | null {
    return this.dvrAudio;
  }

  public getDvrInputEvents(): DvrInputEvent[] {
    return this.dvrInputEvents;
  }

  public getTelemetryCache(): PlaytestTelemetry | null {
    return this.latestTelemetry;
  }

  /**
   * Mounts the loopback-hosted `/playtest/runner?...` endpoint inside a child `<iframe>`.
   * Frames and H.264 DVR slabs cross origin boundaries via zero-copy `postMessage` Transferables,
   * strictly validated against `runnerOrigin`.
   */
  public async launchBuild(
    buildId: string,
    runnerUrl: string,
    options: WasmRunnerLaunchOptions = {}
  ): Promise<void> {
    if (!buildId || typeof buildId !== 'string') {
      throw new Error('[WasmRunner] launchBuild requires a non-empty buildId.');
    }
    if (!runnerUrl || typeof runnerUrl !== 'string') {
      throw new Error('[WasmRunner] launchBuild requires a non-empty runnerUrl.');
    }

    this.destroy();
    this.lastBuildId = buildId;
    this.lastRunnerUrl = runnerUrl;
    this.dvrVideoTrack = null;
    this.dvrEncoderError = '';
    this.dvrAudio = null;
    this.dvrInputEvents = [];
    this.latestTelemetry = null;
    this.clearConsoleLogs();
    this.paused = Boolean(options.initialPaused);
    this.callbacks.onStateChange?.('loading');

    await this.mountRunnerIframe({ buildId, runnerUrl, options });
  }

  private postToChild(payload: Omit<RunnerParentMessage, 'source' | 'runnerId'>): void {
    if (!this.iframe?.contentWindow || !this.activeRunnerOrigin) {
      return;
    }
    const msg: RunnerParentMessage = {
      source: 'playtest-runner-parent',
      runnerId: this.currentRunnerId,
      ...payload,
    };
    this.iframe.contentWindow.postMessage(msg, this.activeRunnerOrigin);
  }

  private drawBitmapToCanvas(
    bitmap: ImageBitmap,
    width: number,
    height: number,
    target?: HTMLCanvasElement
  ): HTMLCanvasElement | null {
    const canvas = target || document.createElement('canvas');
    const w = Math.max(1, Math.round(width || bitmap.width));
    const h = Math.max(1, Math.round(height || bitmap.height));
    if (canvas.width !== w || canvas.height !== h) {
      canvas.width = w;
      canvas.height = h;
    }
    const ctx = canvas.getContext('2d');
    if (!ctx) {
      return null;
    }
    ctx.imageSmoothingEnabled = false;
    ctx.clearRect(0, 0, w, h);
    ctx.drawImage(bitmap, 0, 0, w, h);
    return canvas;
  }

  private handleDvrSyncMessage(data: ChildMessage): void {
    if (data.liveFrame?.bitmap) {
      try {
        const w = data.liveFrame.width || data.liveFrame.bitmap.width;
        const h = data.liveFrame.height || data.liveFrame.bitmap.height;
        const nextFrozen = this.drawBitmapToCanvas(
          data.liveFrame.bitmap,
          w,
          h,
          this.lastFrozenCanvas || undefined
        );
        if (nextFrozen) {
          this.lastFrozenCanvas = nextFrozen;
        }
      } finally {
        data.liveFrame.bitmap.close();
      }
    }

    if (data.encoderError) {
      this.dvrEncoderError = data.encoderError;
      this.appendLog('error', `[DVR] ${data.encoderError}`);
    } else if (data.videoTrack) {
      this.dvrEncoderError = '';
    }

    if (
      data.videoTrack &&
      data.videoTrack.slab instanceof Uint8Array &&
      Array.isArray(data.videoTrack.chunks) &&
      data.videoTrack.chunks.length > 0 &&
      data.videoTrack.width > 0 &&
      data.videoTrack.height > 0
    ) {
      const vt = data.videoTrack;
      const configs = Array.isArray(vt.decoderConfigs) ? vt.decoderConfigs : [];
      const unpacked: RawMuxVideoChunk[] = new Array(vt.chunks.length);
      for (let i = 0; i < vt.chunks.length; i++) {
        const m = vt.chunks[i];
        const cfg = m.configIdx >= 0 && m.configIdx < configs.length ? configs[m.configIdx] : undefined;
        unpacked[i] = {
          data: vt.slab.subarray(m.offset, m.offset + m.byteLength),
          type: m.type === 'key' ? 'key' : 'delta',
          timestampUs: m.timestampUs,
          durationUs: m.durationUs,
          decoderConfig: cfg,
        };
      }
      this.dvrVideoTrack = {
        width: vt.width,
        height: vt.height,
        nativeWidth: vt.nativeWidth ?? vt.width,
        nativeHeight: vt.nativeHeight ?? vt.height,
        scaleFactor: vt.scaleFactor ?? 1,
        codec: vt.codec || 'avc1',
        framerate: vt.framerate || 60,
        chunks: unpacked,
      };
      this.callbacks.onFrameRecorded?.();
    } else if (data.videoTrack === null) {
      this.dvrVideoTrack = null;
    }

    if (Array.isArray(data.inputEvents)) {
      this.dvrInputEvents = data.inputEvents;
    }

    if (
      data.audio &&
      data.audio.left instanceof Float32Array &&
      data.audio.right instanceof Float32Array &&
      data.audio.left.length > 0
    ) {
      this.dvrAudio = data.audio;
    } else if (data.audio === null) {
      this.dvrAudio = null;
    }

    if (typeof data.requestId === 'number' && data.requestId > 0) {
      const resolver = this.pendingSyncResolvers.get(data.requestId);
      if (resolver) {
        this.pendingSyncResolvers.delete(data.requestId);
        resolver();
      }
    }
  }

  private mountRunnerIframe(options: {
    buildId: string;
    runnerUrl: string;
    options?: WasmRunnerLaunchOptions;
  }): Promise<void> {
    return new Promise((resolve, reject) => {
      const runnerId = ++this.currentRunnerId;
      let settled = false;

      const targetUrl = new URL(options.runnerUrl);
      const urlOrigin = normalizeRunnerOrigin(targetUrl.origin);
      const expectedOrigin = this.trustedRunnerOrigin || urlOrigin;
      if (this.trustedRunnerOrigin && urlOrigin !== this.trustedRunnerOrigin) {
        reject(
          new Error(
            `[WasmRunner] Runner URL origin "${urlOrigin}" does not match trusted runnerOrigin "${this.trustedRunnerOrigin}".`
          )
        );
        return;
      }

      targetUrl.searchParams.set('runnerId', String(runnerId));
      targetUrl.searchParams.set('muted', this.muted ? '1' : '0');
      targetUrl.searchParams.set('captureIntervalMs', '16');
      targetUrl.searchParams.set('dvrDurationSec', '120');
      if (options.options?.initialPaused) {
        targetUrl.searchParams.set('paused', '1');
      }
      if (options.options?.pacingMode) {
        targetUrl.searchParams.set('pacingMode', options.options.pacingMode);
      }
      if (typeof options.options?.pace === 'number' && Number.isFinite(options.options.pace)) {
        targetUrl.searchParams.set('pace', String(options.options.pace));
      }

      const iframe = document.createElement('iframe');
      iframe.className = 'wasm-runner-iframe';
      iframe.setAttribute('title', 'Ebitengine Playtest Viewport');
      iframe.src = targetUrl.toString();

      this.activeRunnerOrigin = expectedOrigin;
      let iframeLoaded = false;
      let lastBootStage: RunnerBootStage | null = null;

      iframe.addEventListener('load', () => {
        iframeLoaded = true;
      });
      iframe.addEventListener('error', () => {
        if (!settled) {
          settled = true;
          window.clearTimeout(bootTimer);
          this.callbacks.onStateChange?.('error');
          reject(
            new Error(
              `[WasmRunner] Failed to load Playtest runner iframe from ${expectedOrigin}. Verify the Game Studio MCP server is running.`
            )
          );
        }
      });

      const bootTimer = window.setTimeout(() => {
        if (!settled) {
          settled = true;
          this.callbacks.onStateChange?.('error');
          const lastLog =
            this.consoleLogs.length > 0 ? this.consoleLogs[this.consoleLogs.length - 1] : undefined;
          reject(
            new Error(
              formatRunnerBootTimeoutMessage({
                timeoutMs: BOOT_TIMEOUT_MS,
                origin: expectedOrigin,
                buildId: options.buildId,
                iframeLoaded,
                lastStage: lastBootStage,
                lastLog,
              })
            )
          );
        }
      }, BOOT_TIMEOUT_MS);

      const onMessage = (event: MessageEvent) => {
        if (!isTrustedRunnerMessageEvent(event, expectedOrigin, iframe.contentWindow)) {
          return;
        }
        const data = event.data as ChildMessage | null;
        if (!data || data.source !== 'playtest-runner-child' || data.runnerId !== runnerId) {
          return;
        }

        switch (data.type) {
          case 'BOOT_STATUS': {
            if (data.stage) {
              lastBootStage = data.stage;
            }
            break;
          }

          case 'READY': {
            this.running = true;
            if (data.telemetry) {
              this.latestTelemetry = data.telemetry;
              this.paused = Boolean(data.telemetry.paused);
              this.callbacks.onTelemetry?.(data.telemetry);
            }
            this.callbacks.onStateChange?.(this.paused ? 'paused' : 'running');
            if (!settled) {
              settled = true;
              window.clearTimeout(bootTimer);
              resolve();
            }
            break;
          }

          case 'DVR_SYNC': {
            this.handleDvrSyncMessage(data);
            break;
          }

          case 'TELEMETRY': {
            if (data.telemetry) {
              this.latestTelemetry = data.telemetry;
              if (this.paused !== Boolean(data.telemetry.paused)) {
                this.paused = Boolean(data.telemetry.paused);
                this.callbacks.onPauseChange?.(this.paused);
                this.callbacks.onStateChange?.(this.paused ? 'paused' : 'running');
              }
              this.callbacks.onTelemetry?.(data.telemetry);
            }
            break;
          }

          case 'COMMAND_RESULT': {
            if (data.telemetry) {
              this.latestTelemetry = data.telemetry;
              if (this.paused !== Boolean(data.telemetry.paused)) {
                this.paused = Boolean(data.telemetry.paused);
                this.callbacks.onPauseChange?.(this.paused);
                this.callbacks.onStateChange?.(this.paused ? 'paused' : 'running');
              }
              this.callbacks.onTelemetry?.(data.telemetry);
            }
            if (typeof data.requestId === 'number' && data.requestId > 0) {
              const resolver = this.pendingCommandResolvers.get(data.requestId);
              if (resolver) {
                this.pendingCommandResolvers.delete(data.requestId);
                resolver({
                  ok: Boolean(data.ok),
                  error: data.error,
                  telemetry: data.telemetry,
                  snapshot: data.snapshot,
                  snapshots: data.snapshots,
                  screenshotDataUrl: data.screenshotDataUrl,
                  dvr: data.dvr,
                  needsReloadReplay: data.needsReloadReplay,
                });
              }
            }
            break;
          }

          case 'LOG': {
            const level = data.level || 'log';
            this.appendLog(level, data.text || '');
            break;
          }

          case 'PANIC': {
            const msg = data.message || 'Unknown Go WASM runtime error';
            this.appendLog('error', msg);
            this.callbacks.onPanic?.(msg, this.getConsoleLogs());
            if (!settled) {
              settled = true;
              window.clearTimeout(bootTimer);
              reject(new Error(msg));
            }
            break;
          }

          case 'TOGGLE_PAUSE': {
            this.togglePause();
            break;
          }

          case 'FOCUS_CHANGE': {
            const isFocused = Boolean(data.focused);
            this.focused = isFocused;
            this.callbacks.onFocusChange?.(isFocused);
            break;
          }
        }
      };

      this.activeMessageHandler = onMessage;
      window.addEventListener('message', onMessage);

      this.container.innerHTML = '';
      this.container.appendChild(iframe);
      this.iframe = iframe;
    });
  }

  private createSyncPromise(requestId: number): Promise<void> {
    return new Promise<void>((resolve) => {
      const timer = window.setTimeout(() => {
        this.pendingSyncResolvers.delete(requestId);
        resolve();
      }, DVR_SYNC_TIMEOUT_MS);

      this.pendingSyncResolvers.set(requestId, () => {
        window.clearTimeout(timer);
        resolve();
      });
    });
  }

  public syncDvrFromChild(): Promise<void> {
    if (!this.running || !this.iframe?.contentWindow) {
      return Promise.resolve();
    }
    if (this.inFlightPauseSync) {
      return this.inFlightPauseSync;
    }
    const requestId = ++this.dvrSyncSeq;
    const promise = this.createSyncPromise(requestId);
    this.postToChild({ type: 'REQUEST_DVR_SYNC', requestId });
    return promise;
  }

  public captureImmediateFrame(): Promise<void> {
    if (!this.running) {
      return Promise.resolve();
    }
    return this.syncDvrFromChild();
  }

  public setPaused(paused: boolean): void {
    if (!this.running || this.paused === paused) {
      return;
    }
    this.paused = paused;
    if (paused) {
      const requestId = ++this.dvrSyncSeq;
      const syncPromise = this.createSyncPromise(requestId).finally(() => {
        if (this.inFlightPauseSync === syncPromise) {
          this.inFlightPauseSync = null;
        }
      });
      this.inFlightPauseSync = syncPromise;
      this.postToChild({ type: 'SET_PAUSED', paused: true, requestId });
    } else {
      this.inFlightPauseSync = null;
      this.postToChild({ type: 'SET_PAUSED', paused: false });
    }
    this.callbacks.onPauseChange?.(paused);
    this.callbacks.onStateChange?.(paused ? 'paused' : 'running');
  }

  public togglePause(): boolean {
    if (!this.running) {
      return false;
    }
    this.setPaused(!this.paused);
    return this.paused;
  }

  public setMuted(muted: boolean): void {
    this.muted = muted;
    this.postToChild({ type: 'SET_MUTED', muted });
  }

  public toggleMuted(): boolean {
    this.setMuted(!this.muted);
    return this.muted;
  }

  public focus(): void {
    try {
      this.iframe?.contentWindow?.focus();
    } catch {
      // Cross-origin focus may be ignored depending on sandbox policy
    }
    this.postToChild({ type: 'FOCUS_GAME' });
  }

  public dispatchVirtualKey(
    code: string,
    key: string,
    type: 'keydown' | 'keyup'
  ): void {
    this.postToChild({
      type: 'DISPATCH_KEY',
      code,
      key,
      keyEventType: type,
    });
  }

  private sendExec(
    action: PlaytestRunnerAction,
    params: Record<string, unknown> = {},
    timeoutMs = COMMAND_TIMEOUT_MS
  ): Promise<WasmRunnerCommandResult> {
    if (!this.running || !this.iframe?.contentWindow) {
      return Promise.resolve({ ok: false, error: 'No active Playtest session is running.' });
    }
    const requestId = ++this.dvrSyncSeq;
    return new Promise<WasmRunnerCommandResult>((resolve) => {
      const timer = window.setTimeout(() => {
        this.pendingCommandResolvers.delete(requestId);
        resolve({
          ok: false,
          error: `Playtest command ${action} timed out after ${timeoutMs}ms.`,
        });
      }, timeoutMs);

      this.pendingCommandResolvers.set(requestId, (res) => {
        window.clearTimeout(timer);
        resolve(res);
      });

      this.postToChild({ type: 'EXEC', action, params, requestId });
    });
  }

  /**
   * Executes a simulation, input, snapshot, DVR, or screenshot command on the active runner.
   * When a real WASM game without a native state hook needs deterministic rewind/snapshot
   * restoration, cleanly reloads the runner iframe and replays the input timeline.
   */
  public async exec(
    action: PlaytestRunnerAction,
    params: Record<string, unknown> = {}
  ): Promise<WasmRunnerCommandResult> {
    const res = await this.sendExec(action, params);
    if (!res.ok || !res.needsReloadReplay) {
      return res;
    }

    const plan = res.needsReloadReplay;
    const buildId = this.lastBuildId;
    const runnerUrl = this.lastRunnerUrl;
    if (!buildId || !runnerUrl) {
      return { ok: false, error: 'Cannot reload runner for replay: missing build launch metadata.' };
    }

    // Tear down the old iframe completely (destroying the old Go runtime, WebGL, and audio)
    // and boot a clean runner iframe paused at frame 0 before replaying the input timeline.
    await this.launchBuild(buildId, runnerUrl, {
      initialPaused: true,
      pacingMode: plan.pacingMode,
      pace: plan.pace,
    });
    return await this.sendExec('replay_timeline', {
      plan,
      includeThumbnails: Boolean(params.includeThumbnails),
    });
  }

  public destroy(): void {
    if (this.iframe?.contentWindow && this.activeRunnerOrigin) {
      try {
        this.postToChild({ type: 'TEARDOWN' });
      } catch {
        // Ignore postMessage errors if iframe is already detached
      }
    }
    if (this.activeMessageHandler) {
      window.removeEventListener('message', this.activeMessageHandler);
      this.activeMessageHandler = null;
    }
    for (const resolver of this.pendingSyncResolvers.values()) {
      resolver();
    }
    this.pendingSyncResolvers.clear();
    for (const resolver of this.pendingCommandResolvers.values()) {
      resolver({ ok: false, error: 'Playtest runner was destroyed.' });
    }
    this.pendingCommandResolvers.clear();
    this.inFlightPauseSync = null;
    this.running = false;
    this.paused = false;
    this.focused = false;
    this.activeRunnerOrigin = '';
    this.lastFrozenCanvas = null;
    this.dvrVideoTrack = null;
    this.dvrEncoderError = '';
    this.dvrAudio = null;
    this.dvrInputEvents = [];
    this.latestTelemetry = null;
    if (this.iframe) {
      this.iframe.src = 'about:blank';
      this.iframe.remove();
      this.iframe = null;
    }
    this.container.innerHTML = '';
    this.callbacks.onFocusChange?.(false);
  }

  public appendLog(level: 'log' | 'warn' | 'error', rawLine: string): void {
    const timestamp = new Date().toISOString().slice(11, 23);
    const formatted = `[${timestamp}] [${level.toUpperCase()}] ${rawLine}`;
    this.consoleLogs.push(formatted);
    if (this.consoleLogs.length > MAX_LOG_LINES) {
      this.consoleLogs.splice(0, this.consoleLogs.length - MAX_LOG_LINES);
    }
    this.callbacks.onLog?.(level, formatted, this.getConsoleLogs());
  }
}
