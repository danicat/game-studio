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

import {
  exportDvrVideoTrackToMp4,
  MAX_DVR_CAPTURE_SEC,
  type DvrExportMode,
} from './Mp4Encoder.ts';
import { PlaytestSessionBridgeClient } from './SessionBridgeClient.ts';
import { WasmRunner, type WasmRunnerCommandResult } from './WasmRunner.ts';
import type { PlaytestPacingMode, PlaytestRunnerAction } from '../runner/types.ts';
import { saveCapture, setCaptureUploadConfig } from '../utils/api.ts';

export interface RunnerBridgeCommandOptions {
  wrapStepping?: (fn: () => Promise<WasmRunnerCommandResult>) => Promise<WasmRunnerCommandResult>;
}

export async function dispatchRunnerBridgeCommand(
  runner: WasmRunner,
  action: string,
  params: Record<string, unknown> = {},
  options: RunnerBridgeCommandOptions = {}
): Promise<Record<string, unknown>> {
  switch (action) {
    case 'set_paused': {
      runner.setPaused(Boolean(params.paused));
      const res = await runner.exec('get_telemetry', { includeThumbnails: false });
      return { telemetry: res.telemetry ?? runner.getTelemetryCache() };
    }
    case 'capture_screenshot':
      return await captureRunnerScreenshot(runner, params);
    case 'dvr_export':
      return await exportRunnerDvrClip(runner, params);
    default: {
      const isSteppingAction =
        action === 'step_frames' ||
        action === 'rewind_frames' ||
        action === 'snapshot_restore' ||
        (action === 'inject_input' &&
          typeof params.stepFrames === 'number' &&
          params.stepFrames > 0);
      const execFn = () =>
        runner.exec(action as PlaytestRunnerAction, {
          ...params,
          includeThumbnails: false,
        });
      const res =
        isSteppingAction && options.wrapStepping
          ? await options.wrapStepping(execFn)
          : await execFn();
      if (!res.ok) {
        throw new Error(res.error || `Command ${action} failed.`);
      }
      return {
        ...(res.snapshot ? { snapshot: res.snapshot } : {}),
        ...(res.snapshots ? { snapshots: res.snapshots } : {}),
        ...(res.dvr ? { dvr: res.dvr } : {}),
        telemetry: res.telemetry ?? runner.getTelemetryCache(),
      };
    }
  }
}

export async function captureRunnerScreenshot(
  runner: WasmRunner,
  params: Record<string, unknown> = {}
): Promise<Record<string, unknown>> {
  const res = await runner.exec('capture_screenshot', { includeThumbnails: false });
  if (!res.ok || !res.screenshotDataUrl) {
    throw new Error(res.error || 'Failed to capture screenshot.');
  }
  const frameIdx = res.telemetry?.frameIndex ?? runner.getTelemetryCache()?.frameIndex ?? 0;
  const filename =
    typeof params.filename === 'string' && params.filename.trim()
      ? params.filename.trim()
      : `playtest_frame_${frameIdx}.png`;
  const saved = await saveCapture({
    filename,
    imageDataUrl: res.screenshotDataUrl,
    mimeType: 'image/png',
  });
  return {
    capture: saved,
    telemetry: res.telemetry ?? runner.getTelemetryCache(),
  };
}

export async function exportRunnerDvrClip(
  runner: WasmRunner,
  params: Record<string, unknown> = {}
): Promise<Record<string, unknown>> {
  const exportMode: DvrExportMode =
    params.exportMode === 'inspection' ? 'inspection' : 'realtime';
  const filename =
    typeof params.filename === 'string' && params.filename.trim()
      ? params.filename.trim()
      : `playtest_dvr_${exportMode}.mp4`;

  await runner.syncDvrFromChild();
  const telRes = await runner.exec('get_telemetry', { includeThumbnails: false });
  const videoTrack = runner.getDvrVideoTrack();
  if (!videoTrack || videoTrack.chunks.length === 0) {
    const encErr = runner.getDvrEncoderError();
    throw new Error(
      encErr || 'No DVR video frames recorded yet. Step or run the game before exporting.'
    );
  }

  const total = videoTrack.chunks.length;
  const dvrStatus = telRes.telemetry?.dvr;
  const defaultStart =
    typeof dvrStatus?.startChunkIndex === 'number' && dvrStatus.startChunkIndex >= 0
      ? Math.min(dvrStatus.startChunkIndex, total - 1)
      : 0;
  const defaultEnd =
    typeof dvrStatus?.endChunkIndex === 'number' && dvrStatus.endChunkIndex >= defaultStart
      ? Math.min(dvrStatus.endChunkIndex, total - 1)
      : total - 1;

  const startIndex =
    typeof params.startFrame === 'number'
      ? Math.max(0, Math.min(total - 1, Math.floor(params.startFrame)))
      : defaultStart;
  const endIndex =
    typeof params.endFrame === 'number'
      ? Math.max(startIndex, Math.min(total - 1, Math.floor(params.endFrame)))
      : defaultEnd;

  const mp4 = await exportDvrVideoTrackToMp4({
    videoTrack,
    startIndex,
    endIndex,
    maxDurationSec: MAX_DVR_CAPTURE_SEC,
    exportMode,
    audio: runner.getDvrAudio(),
    holdDurationMs: 0,
  });

  const saved = await saveCapture({
    filename,
    captureBytes: mp4.bytes,
    mimeType: 'video/mp4',
  });

  return {
    capture: saved,
    exportMode,
    durationSec: mp4.durationSec,
    realtimeDurationSec: mp4.realtimeDurationSec,
    frameCount: mp4.frameCount,
    width: mp4.width,
    height: mp4.height,
    telemetry: telRes.telemetry ?? runner.getTelemetryCache(),
  };
}

export interface HeadlessHostOptions {
  container: HTMLElement;
  origin: string;
  token: string;
  clientId: string;
  buildId?: string;
  demo?: boolean;
  pacingMode?: PlaytestPacingMode;
  pace?: number;
  initialPaused?: boolean;
  workspace?: string;
  pkg?: string;
}

/**
 * Lightweight headless Playtest host that mounts only WasmRunner + SessionBridgeClient,
 * skipping full PlaytestStudioUI/SpriteEditorView instantiation in headless mode.
 */
export async function startHeadlessPlaytestHost(opts: HeadlessHostOptions): Promise<void> {
  const cleanOrigin = opts.origin.trim();
  const cleanToken = opts.token.trim();
  setCaptureUploadConfig(`${cleanOrigin}/playtest/captures`, cleanToken);

  opts.container.style.width = '100vw';
  opts.container.style.height = '100vh';
  opts.container.style.display = 'flex';
  opts.container.style.alignItems = 'center';
  opts.container.style.justifyContent = 'center';

  const runner = new WasmRunner(opts.container);
  runner.setTrustedRunnerOrigin(cleanOrigin);

  const runnerUrl = opts.demo
    ? `${cleanOrigin}/playtest/runner?demo=1&token=${encodeURIComponent(cleanToken)}`
    : `${cleanOrigin}/playtest/runner?buildId=${encodeURIComponent(opts.buildId || '')}&token=${encodeURIComponent(cleanToken)}`;

  await runner.launchBuild(opts.demo ? 'demo' : opts.buildId || 'headless', runnerUrl, {
    initialPaused: opts.initialPaused ?? true,
    pacingMode: opts.pacingMode ?? 'headless',
    pace: opts.pace ?? 1.0,
  });

  const bridge = new PlaytestSessionBridgeClient({
    origin: cleanOrigin,
    token: cleanToken,
    clientId: opts.clientId,
    clientKind: 'headless',
    mode: opts.pacingMode ?? 'headless',
    workspace: opts.workspace || '',
    pkg: opts.pkg || '',
    buildId: opts.buildId || '',
    demo: Boolean(opts.demo),
    onCommand: async (action, params) => {
      if (action === 'stop_session') {
        runner.destroy();
        return { stopped: true };
      }
      return await dispatchRunnerBridgeCommand(runner, action, params);
    },
  });

  await bridge.start();
}
