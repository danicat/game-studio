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

import { ArrayBufferTarget, Muxer } from 'mp4-muxer';
import { getH264CodecCandidates } from './H264Profiles.ts';
export { getH264CodecCandidates };

export interface EncodedImageFrame {
  bytes: Uint8Array;
  mimeType: string;
}

export interface Mp4FrameInput {
  source: HTMLCanvasElement | HTMLImageElement | ImageBitmap | EncodedImageFrame;
  timestampMs: number;
  durationMs: number;
}

export interface CapturedAudioTrack {
  left: Float32Array;
  right: Float32Array;
  sampleRate: number;
  startTimestampMs: number;
  endTimestampMs: number;
}

export interface Mp4CropRect {
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface EncodeMp4Options {
  width: number;
  height: number;
  crop?: Mp4CropRect;
  frames: Mp4FrameInput[];
  audio?: CapturedAudioTrack | null;
  framerate?: number;
  videoBitrate?: number;
  audioBitrate?: number;
  onDrawFinalFrame?: (ctx: CanvasRenderingContext2D) => void;
  onProgress?: (encodedFrames: number, totalFrames: number) => void;
}

export const MAX_DVR_CAPTURE_SEC = 120;
export const INSPECTION_EXPORT_FPS = 24;
export const INSPECTION_MAX_FRAMES = 600;
export const INSPECTION_MAX_REALTIME_SEC = 10;

export type DvrExportMode = 'realtime' | 'inspection';

export interface DvrInputEvent {
  timestampMs: number;
  type: 'down' | 'up';
  control: string;
}

export interface EncodeMp4Result {
  bytes: Uint8Array;
  width: number;
  height: number;
  nativeWidth: number;
  nativeHeight: number;
  scaleFactor: number;
  frameCount: number;
  durationSec: number;
  realtimeDurationSec: number;
  fps: number;
  sourceFps: number;
  exportMode: DvrExportMode;
  hasAudio: boolean;
  codec: string;
  windowStartMs: number;
}

export interface DvrVideoTrack {
  width: number;
  height: number;
  nativeWidth?: number;
  nativeHeight?: number;
  scaleFactor?: number;
  codec: string;
  framerate: number;
  chunks: RawMuxVideoChunk[];
}

export interface SlicedDvrVideoTrack {
  chunks: RawMuxVideoChunk[];
  startTimestampMs: number;
  durationSec: number;
  effectiveFps: number;
}

export interface ExportDvrTrackOptions {
  videoTrack: DvrVideoTrack;
  startIndex?: number;
  endIndex: number;
  maxDurationSec?: number;
  exportMode?: DvrExportMode;
  audio?: CapturedAudioTrack | null;
  audioBitrate?: number;
  holdDurationMs?: number;
  onDrawFinalFrame?: (ctx: CanvasRenderingContext2D) => void;
  onProgress?: (encodedFrames: number, totalFrames: number) => void;
}

export interface RawMuxVideoChunk {
  data: Uint8Array;
  type: 'key' | 'delta';
  timestampUs: number;
  durationUs: number;
  decoderConfig?: {
    codec: string;
    description?: Uint8Array;
    codedWidth?: number;
    codedHeight?: number;
  };
}

export interface RawMuxAudioChunk {
  data: Uint8Array;
  type: 'key' | 'delta';
  timestampUs: number;
  durationUs: number;
  decoderConfig?: {
    codec: string;
    numberOfChannels: number;
    sampleRate: number;
    description?: Uint8Array;
  };
}

/**
 * Computes a resolution- and framerate-scaled target H.264 bitrate clamped to [1.5 Mbps, 16 Mbps].
 */
export function computeVideoBitrate(width: number, height: number, framerate: number): number {
  return Math.round(
    Math.max(1_500_000, Math.min(16_000_000, width * height * Math.max(1, framerate) * 0.14))
  );
}

/**
 * Computes a clean integer nearest-neighbor scale factor for pixel-art / retro viewports
 * so H.264 yuv420p chroma subsampling preserves crisp 1px edges without overscaling HD games.
 * Examples: 320x224 -> 3x (960x672), 480x270 -> 2x (960x540), 1280x720 -> 1x (1280x720).
 */
export function computeIntegerScaleFactor(nativeWidth: number, nativeHeight: number): number {
  const w = Math.max(1, Math.round(nativeWidth));
  const h = Math.max(1, Math.round(nativeHeight));
  const fitScale = Math.min(Math.floor(960 / w), Math.floor(720 / h));
  return Math.max(1, Math.min(4, fitScale));
}

/**
 * Computes the MP4 crop rectangle, integer nearest-neighbor scale factor, and even target dimensions
 * tightly around the active game viewport (zero black padding or scratch area).
 */
export function computeVideoExportLayout(params: {
  srcWidth: number;
  srcHeight: number;
  gameBounds: Mp4CropRect;
}): {
  crop: Mp4CropRect;
  nativeWidth: number;
  nativeHeight: number;
  scaleFactor: number;
  targetWidth: number;
  targetHeight: number;
} {
  const crop: Mp4CropRect = {
    x: Math.max(0, Math.min(params.srcWidth, params.gameBounds.x)),
    y: Math.max(0, Math.min(params.srcHeight, params.gameBounds.y)),
    width: Math.max(1, Math.min(params.srcWidth - Math.max(0, params.gameBounds.x), params.gameBounds.width)),
    height: Math.max(1, Math.min(params.srcHeight - Math.max(0, params.gameBounds.y), params.gameBounds.height)),
  };

  const scaleFactor = computeIntegerScaleFactor(crop.width, crop.height);

  return {
    crop,
    nativeWidth: crop.width,
    nativeHeight: crop.height,
    scaleFactor,
    targetWidth: toEvenDimension(crop.width * scaleFactor, 16),
    targetHeight: toEvenDimension(crop.height * scaleFactor, 16),
  };
}

export function toEvenDimension(n: number, min = 16): number {
  const floored = Math.max(min, Math.round(n));
  return floored % 2 === 0 ? floored : floored + 1;
}

/**
 * Resolves the `[startIndex, endIndex]` frame range for a DVR clip export.
 * Anchors annotated exports to the annotated frame and falls back `startIndex`
 * cleanly whenever `trimStartIndex > endIndex` (avoiding silent 1-frame collapse)
 * or when inspection mode exceeds the 600-frame budget.
 */
export function resolveDvrExportRange(params: {
  totalFrames: number;
  trimStartIndex: number;
  trimEndIndex: number;
  hasAnnotations: boolean;
  annotatedIndex: number | null;
  activeIndex: number;
  exportMode: DvrExportMode;
}): { startIndex: number; endIndex: number } {
  const last = Math.max(0, Math.floor(params.totalFrames) - 1);
  const rawEnd = params.hasAnnotations
    ? (params.annotatedIndex ?? params.activeIndex)
    : params.trimEndIndex;
  const endIndex = Math.max(0, Math.min(last, Math.floor(rawEnd)));

  const rawStart = Math.max(0, Math.floor(params.trimStartIndex));
  let startIndex: number;
  if (rawStart > endIndex) {
    startIndex =
      params.exportMode === 'inspection'
        ? Math.max(0, endIndex - INSPECTION_MAX_FRAMES + 1)
        : 0;
  } else if (
    params.exportMode === 'inspection' &&
    endIndex - rawStart + 1 > INSPECTION_MAX_FRAMES
  ) {
    startIndex = Math.max(0, endIndex - INSPECTION_MAX_FRAMES + 1);
  } else {
    startIndex = rawStart;
  }
  return { startIndex, endIndex };
}

/**
 * Aligns recorded stereo PCM samples to `[windowStartMs .. windowStartMs + windowDurationSec * 1000]`.
 * Returns `null` when the sliced window contains only digital silence.
 */
export function sliceAudioForWindow(
  audio: CapturedAudioTrack | null | undefined,
  windowStartMs: number,
  windowDurationSec: number
): { left: Float32Array; right: Float32Array; sampleRate: number } | null {
  if (
    !audio ||
    !(audio.left instanceof Float32Array) ||
    !(audio.right instanceof Float32Array) ||
    audio.left.length === 0 ||
    audio.left.length !== audio.right.length ||
    !Number.isFinite(audio.sampleRate) ||
    audio.sampleRate <= 0 ||
    !Number.isFinite(windowDurationSec) ||
    windowDurationSec <= 0
  ) {
    return null;
  }

  const sr = audio.sampleRate;
  const targetSamples = Math.max(1024, Math.round(windowDurationSec * sr));
  const outLeft = new Float32Array(targetSamples);
  const outRight = new Float32Array(targetSamples);

  const effectiveStartMs = audio.endTimestampMs - (audio.left.length / sr) * 1000;
  const offsetSamples = Math.round(((windowStartMs - effectiveStartMs) / 1000) * sr);

  let maxAbs = 0;
  for (let i = 0; i < targetSamples; i++) {
    const srcIdx = offsetSamples + i;
    if (srcIdx < 0 || srcIdx >= audio.left.length) {
      continue;
    }
    const l = audio.left[srcIdx];
    const r = audio.right[srcIdx];
    outLeft[i] = l;
    outRight[i] = r;
    const absL = Math.abs(l);
    const absR = Math.abs(r);
    if (absL > maxAbs) maxAbs = absL;
    if (absR > maxAbs) maxAbs = absR;
  }

  if (maxAbs < 1e-5) {
    return null;
  }

  return { left: outLeft, right: outRight, sampleRate: sr };
}

/**
 * Multiplexes pre-encoded video (H.264/avc) and optional audio (AAC) chunks into a fast-start MP4 buffer.
 */
export function muxEncodedSamplesToMp4(params: {
  width: number;
  height: number;
  framerate?: number;
  videoChunks: RawMuxVideoChunk[];
  audio?: {
    sampleRate: number;
    numberOfChannels: number;
    chunks: RawMuxAudioChunk[];
  } | null;
}): Uint8Array {
  const target = new ArrayBufferTarget();
  const hasAudio = Boolean(params.audio && params.audio.chunks.length > 0);
  const muxer = new Muxer({
    target,
    fastStart: 'in-memory',
    firstTimestampBehavior: 'offset',
    video: {
      codec: 'avc',
      width: toEvenDimension(params.width),
      height: toEvenDimension(params.height),
      frameRate: params.framerate,
    },
    audio: hasAudio
      ? {
          codec: 'aac',
          numberOfChannels: params.audio!.numberOfChannels,
          sampleRate: params.audio!.sampleRate,
        }
      : undefined,
  });

  for (const vc of params.videoChunks) {
    muxer.addVideoChunkRaw(
      vc.data,
      vc.type,
      vc.timestampUs,
      vc.durationUs,
      vc.decoderConfig ? { decoderConfig: vc.decoderConfig as VideoDecoderConfig } : undefined
    );
  }

  if (hasAudio && params.audio) {
    for (const ac of params.audio.chunks) {
      muxer.addAudioChunkRaw(
        ac.data,
        ac.type,
        ac.timestampUs,
        ac.durationUs,
        ac.decoderConfig ? { decoderConfig: ac.decoderConfig as AudioDecoderConfig } : undefined
      );
    }
  }

  muxer.finalize();
  return new Uint8Array(target.buffer);
}

type AvcEncoderConfig = VideoEncoderConfig & {
  avc?: { format: 'avc' | 'annexb' };
};

function isEncodedImageFrame(source: Mp4FrameInput['source']): source is EncodedImageFrame {
  return (
    typeof source === 'object' &&
    source !== null &&
    'bytes' in source &&
    source.bytes instanceof Uint8Array
  );
}

function loadImageFromObjectUrl(objectUrl: string): Promise<HTMLImageElement> {
  return new Promise((resolve, reject) => {
    const img = new Image();
    img.onload = () => resolve(img);
    img.onerror = () => reject(new Error('[Mp4Encoder] Failed to decode encoded frame image bytes.'));
    img.src = objectUrl;
  });
}

async function selectSupportedH264Codec(
  width: number,
  height: number,
  bitrate: number,
  framerate: number
): Promise<AvcEncoderConfig> {
  const candidates = getH264CodecCandidates(width, height, framerate);
  const accelModes: HardwareAcceleration[] = ['prefer-hardware', 'no-preference'];
  for (const hardwareAcceleration of accelModes) {
    for (const codec of candidates) {
      const config: AvcEncoderConfig = {
        codec,
        width,
        height,
        bitrate,
        framerate,
        latencyMode: 'realtime',
        hardwareAcceleration,
        avc: { format: 'avc' },
      };
      const support = await VideoEncoder.isConfigSupported(config);
      if (support.supported) {
        return {
          ...(support.config as AvcEncoderConfig),
          avc: { format: 'avc' },
        };
      }
    }
  }
  throw new Error(
    `No supported H.264 (yuv420p) VideoEncoder configuration found for ${width}x${height} @ ${framerate}fps.`
  );
}

async function encodeAudioTrackToAac(
  slicedAudio: { left: Float32Array; right: Float32Array; sampleRate: number } | null,
  audioBitrate: number
): Promise<{
  sampleRate: number;
  numberOfChannels: number;
  chunks: RawMuxAudioChunk[];
} | null> {
  if (
    !slicedAudio ||
    typeof AudioEncoder === 'undefined' ||
    typeof AudioData === 'undefined'
  ) {
    return null;
  }

  const candidateAudio: AudioEncoderConfig = {
    codec: 'mp4a.40.2',
    sampleRate: slicedAudio.sampleRate,
    numberOfChannels: 2,
    bitrate: audioBitrate,
  };
  const support = await AudioEncoder.isConfigSupported(candidateAudio);
  if (!support.supported) {
    return null;
  }
  const audioConfig = support.config ?? candidateAudio;

  const chunks: RawMuxAudioChunk[] = [];
  let audioErr: Error | null = null;
  const encoder = new AudioEncoder({
    output: (chunk, meta) => {
      const bytes = new Uint8Array(chunk.byteLength);
      chunk.copyTo(bytes);
      let decoderConfig: RawMuxAudioChunk['decoderConfig'];
      if (meta?.decoderConfig) {
        const rawDesc = meta.decoderConfig.description;
        let descBytes: Uint8Array | undefined;
        if (rawDesc instanceof ArrayBuffer) {
          descBytes = new Uint8Array(rawDesc.slice(0));
        } else if (rawDesc && ArrayBuffer.isView(rawDesc)) {
          descBytes = new Uint8Array(
            rawDesc.buffer.slice(rawDesc.byteOffset, rawDesc.byteOffset + rawDesc.byteLength)
          );
        }
        decoderConfig = {
          codec: meta.decoderConfig.codec,
          numberOfChannels: meta.decoderConfig.numberOfChannels,
          sampleRate: meta.decoderConfig.sampleRate,
          description: descBytes,
        };
      }
      chunks.push({
        data: bytes,
        type: chunk.type === 'key' ? 'key' : 'delta',
        timestampUs: chunk.timestamp,
        durationUs: chunk.duration ?? Math.round((1024 / audioConfig.sampleRate) * 1_000_000),
        decoderConfig,
      });
    },
    error: (err) => {
      audioErr = err instanceof Error ? err : new Error(String(err));
    },
  });

  try {
    encoder.configure(audioConfig);
    const sr = slicedAudio.sampleRate;
    const totalSamples = slicedAudio.left.length;
    const chunkSamples = 1024;

    for (let offset = 0; offset < totalSamples; offset += chunkSamples) {
      if (audioErr) {
        throw audioErr;
      }
      const count = Math.min(chunkSamples, totalSamples - offset);
      const planar = new Float32Array(count * 2);
      planar.set(slicedAudio.left.subarray(offset, offset + count), 0);
      planar.set(slicedAudio.right.subarray(offset, offset + count), count);

      const audioData = new AudioData({
        format: 'f32-planar',
        sampleRate: sr,
        numberOfFrames: count,
        numberOfChannels: 2,
        timestamp: Math.round((offset / sr) * 1_000_000),
        data: planar,
      });
      try {
        encoder.encode(audioData);
      } finally {
        audioData.close();
      }
    }

    await encoder.flush();
    if (audioErr) {
      throw audioErr;
    }
  } finally {
    if (encoder.state !== 'closed') {
      try {
        encoder.close();
      } catch {
        // Ignore close error
      }
    }
  }

  if (chunks.length === 0) {
    return null;
  }

  return {
    sampleRate: audioConfig.sampleRate,
    numberOfChannels: 2,
    chunks,
  };
}

/**
 * Slices a live-encoded H.264 DVR ring buffer from `options.startIndex` (or walking back
 * up to `maxDurationSec`) through `endIndex`, respecting an optional `maxFrames` cap and
 * aligning cleanly to the nearest leading IDR keyframe with a valid `decoderConfig`.
 * Normalizes output timestamps to start at `0` with monotonic positive durations.
 */
export function sliceDvrVideoTrackForWindow(
  track: DvrVideoTrack,
  endIndex: number,
  maxDurationSec: number,
  options?: { startIndex?: number; maxFrames?: number }
): SlicedDvrVideoTrack {
  if (!track || !Array.isArray(track.chunks) || track.chunks.length === 0) {
    throw new Error('[Mp4Encoder] DvrVideoTrack contains no encoded H.264 chunks.');
  }

  const clampedEnd = Math.max(0, Math.min(track.chunks.length - 1, Math.floor(endIndex)));
  const nominalFrameUs = Math.max(
    4_000,
    Math.round(1_000_000 / Math.max(1, track.framerate || 60))
  );

  let windowStartIdx = 0;
  if (typeof options?.startIndex === 'number' && Number.isFinite(options.startIndex)) {
    windowStartIdx = Math.max(0, Math.min(clampedEnd, Math.floor(options.startIndex)));
  } else {
    const endTsUs = track.chunks[clampedEnd].timestampUs;
    const maxSpanUs = Math.max(0.1, maxDurationSec) * 1_000_000;
    const targetStartUs = endTsUs - maxSpanUs;

    // Locate the first chunk >= targetStartUs
    for (let i = 0; i <= clampedEnd; i++) {
      if (track.chunks[i].timestampUs >= targetStartUs) {
        windowStartIdx = i;
        break;
      }
    }
  }

  const maxFrames =
    options?.maxFrames && options.maxFrames > 0 ? Math.floor(options.maxFrames) : 0;
  const minAllowedStartIdx = maxFrames > 0 ? Math.max(0, clampedEnd - maxFrames + 1) : 0;
  if (windowStartIdx < minAllowedStartIdx) {
    windowStartIdx = minAllowedStartIdx;
  }

  // Walk backward to the nearest leading keyframe with decoderConfig (respecting minAllowedStartIdx)
  let keyStartIdx = -1;
  for (let i = windowStartIdx; i >= minAllowedStartIdx; i--) {
    if (track.chunks[i].type === 'key' && track.chunks[i].decoderConfig) {
      keyStartIdx = i;
      break;
    }
  }
  if (keyStartIdx < 0) {
    // Search forward inside the allowed range for the first valid keyframe
    for (let i = windowStartIdx; i <= clampedEnd; i++) {
      if (track.chunks[i].type === 'key' && track.chunks[i].decoderConfig) {
        keyStartIdx = i;
        break;
      }
    }
  }
  if (keyStartIdx < 0 && minAllowedStartIdx > 0) {
    // Fallback if no keyframe exists within the capped window: find nearest earlier keyframe
    for (let i = minAllowedStartIdx - 1; i >= 0; i--) {
      if (track.chunks[i].type === 'key' && track.chunks[i].decoderConfig) {
        keyStartIdx = i;
        break;
      }
    }
  }
  if (keyStartIdx < 0) {
    throw new Error('[Mp4Encoder] DvrVideoTrack has no keyframe with decoderConfig to anchor MP4.');
  }

  const rawSlice = track.chunks.slice(keyStartIdx, clampedEnd + 1);
  const baseTsUs = rawSlice[0].timestampUs;
  const outChunks: RawMuxVideoChunk[] = new Array(rawSlice.length);

  let runningTsUs = 0;
  let lastConfigRef: RawMuxVideoChunk['decoderConfig'] | undefined;

  for (let i = 0; i < rawSlice.length; i++) {
    const cur = rawSlice[i];
    let durUs: number;
    if (i + 1 < rawSlice.length) {
      const delta = rawSlice[i + 1].timestampUs - cur.timestampUs;
      durUs = Number.isFinite(delta) && delta >= 1_000 && delta <= 250_000 ? delta : nominalFrameUs;
    } else {
      durUs =
        Number.isFinite(cur.durationUs) && cur.durationUs >= 1_000 && cur.durationUs <= 250_000
          ? cur.durationUs
          : nominalFrameUs;
    }

    const configToAttach =
      i === 0
        ? cur.decoderConfig
        : cur.decoderConfig && cur.decoderConfig !== lastConfigRef
          ? cur.decoderConfig
          : undefined;
    if (cur.decoderConfig) {
      lastConfigRef = cur.decoderConfig;
    }

    outChunks[i] = {
      data: cur.data,
      type: i === 0 ? 'key' : cur.type,
      timestampUs: runningTsUs,
      durationUs: durUs,
      decoderConfig: configToAttach,
    };
    runningTsUs += durUs;
  }

  const durationSec = Number(Math.max(0.016, runningTsUs / 1_000_000).toFixed(2));
  const effectiveFps = Math.max(1, Math.round(outChunks.length / Math.max(0.016, runningTsUs / 1_000_000)));
  const startTimestampMs = baseTsUs / 1000;

  return {
    chunks: outChunks,
    startTimestampMs,
    durationSec,
    effectiveFps,
  };
}

/**
 * Re-times native 60 Hz H.264 chunks to 24 FPS (2.5x slow motion, zero dropped frames)
 * so a 24 FPS AI video reader observes every single 60 Hz gameplay frame in order.
 */
export function retimeChunksForInspection(
  chunks: RawMuxVideoChunk[],
  targetFps = INSPECTION_EXPORT_FPS
): { chunks: RawMuxVideoChunk[]; durationSec: number; fps: number } {
  const safeFps = Math.max(1, Math.round(targetFps));
  if (chunks.length === 0) {
    return { chunks: [], durationSec: 0, fps: safeFps };
  }

  const out: RawMuxVideoChunk[] = new Array(chunks.length);
  for (let i = 0; i < chunks.length; i++) {
    const startUs = Math.round((i * 1_000_000) / safeFps);
    const endUs = Math.round(((i + 1) * 1_000_000) / safeFps);
    out[i] = {
      ...chunks[i],
      timestampUs: startUs,
      durationUs: Math.max(1_000, endUs - startUs),
    };
  }
  const totalUs = Math.round((chunks.length * 1_000_000) / safeFps);
  return {
    chunks: out,
    durationSec: Number(Math.max(0.04, totalUs / 1_000_000).toFixed(2)),
    fps: safeFps,
  };
}

/**
 * Formats recorded controller/keyboard transitions overlapping `[windowStartMs .. windowStartMs + windowDurationSec * 1000]`
 * as compact plain-text lines with clip-relative timestamps and 60 Hz frame indices.
 */
export function sliceInputTimelineForWindow(
  events: readonly DvrInputEvent[] | null | undefined,
  windowStartMs: number,
  windowDurationSec: number,
  sourceFps = 60,
  maxEvents = 120
): string[] {
  if (!Array.isArray(events) || events.length === 0 || windowDurationSec <= 0) {
    return [];
  }
  const windowEndMs = windowStartMs + windowDurationSec * 1000;
  const heldBefore = new Set<string>();
  const inWindow: DvrInputEvent[] = [];

  for (const ev of events) {
    if (!ev || !ev.control || !Number.isFinite(ev.timestampMs)) continue;
    if (ev.timestampMs < windowStartMs) {
      if (ev.type === 'down') {
        heldBefore.add(ev.control);
      } else {
        heldBefore.delete(ev.control);
      }
    } else if (ev.timestampMs <= windowEndMs) {
      inWindow.push(ev);
    }
  }

  const lines: string[] = [];
  if (heldBefore.size > 0) {
    for (const control of Array.from(heldBefore).sort()) {
      lines.push(`0.00s (f0): ${control} held`);
    }
  }

  const fps = Math.max(1, Math.round(sourceFps));
  for (const ev of inWindow) {
    const relSec = Math.max(0, (ev.timestampMs - windowStartMs) / 1000);
    const frameIdx = Math.max(0, Math.round(relSec * fps));
    lines.push(`${relSec.toFixed(2)}s (f${frameIdx}): ${ev.control} ${ev.type}`);
  }

  if (lines.length > maxEvents) {
    return lines.slice(lines.length - maxEvents);
  }
  return lines;
}

/**
 * Exports a live-recorded H.264 DVR track to a fast-start MP4.
 * - Real-time mode (`realtime`): native 60 FPS H.264 + synchronized AAC audio.
 * - Inspection mode (`inspection`): re-times up to 10s / 600 raw 60 Hz frames to 24 FPS
 *   (2.5x slow motion, zero dropped frames) for frame-exact 24 FPS AI vision review.
 * - Unannotated clips remux the hardware-encoded H.264 chunks directly (zero re-encoding, instant).
 * - Inline-annotated clips stream through hardware VideoDecoder -> inline annotation overlay -> VideoEncoder.
 */
export async function exportDvrVideoTrackToMp4(
  options: ExportDvrTrackOptions
): Promise<EncodeMp4Result> {
  const { videoTrack, endIndex } = options;
  const exportMode: DvrExportMode = options.exportMode === 'inspection' ? 'inspection' : 'realtime';
  const isInspection = exportMode === 'inspection';
  const targetWidth = toEvenDimension(videoTrack.width);
  const targetHeight = toEvenDimension(videoTrack.height);
  const sourceFps = Math.max(1, Math.round(videoTrack.framerate || 60));
  const nativeWidth = videoTrack.nativeWidth && videoTrack.nativeWidth > 0 ? videoTrack.nativeWidth : targetWidth;
  const nativeHeight = videoTrack.nativeHeight && videoTrack.nativeHeight > 0 ? videoTrack.nativeHeight : targetHeight;
  const scaleFactor =
    videoTrack.scaleFactor && videoTrack.scaleFactor >= 1 ? Math.round(videoTrack.scaleFactor) : 1;
  const audioBitrate = options.audioBitrate ?? 128_000;

  const baseMaxSec =
    typeof options.maxDurationSec === 'number' && options.maxDurationSec > 0
      ? options.maxDurationSec
      : MAX_DVR_CAPTURE_SEC;
  const effectiveMaxSec = isInspection
    ? Math.min(baseMaxSec, INSPECTION_MAX_REALTIME_SEC)
    : baseMaxSec;

  const sliced = sliceDvrVideoTrackForWindow(videoTrack, endIndex, effectiveMaxSec, {
    startIndex: options.startIndex,
    maxFrames: isInspection ? INSPECTION_MAX_FRAMES : undefined,
  });

  const retimed = isInspection
    ? retimeChunksForInspection(sliced.chunks, INSPECTION_EXPORT_FPS)
    : null;
  const outputChunks = retimed ? retimed.chunks : sliced.chunks;
  const outputFramerate = retimed ? retimed.fps : sourceFps;
  const outputDurationSec = retimed ? retimed.durationSec : sliced.durationSec;

  // Omit real-time 1x audio in 2.5x slow-motion inspection mode to avoid desynced tracks
  const slicedAudio = isInspection
    ? null
    : sliceAudioForWindow(options.audio, sliced.startTimestampMs, sliced.durationSec);

  // Fast path: unannotated gameplay clip -> direct zero-reencode MP4 remux!
  if (!options.onDrawFinalFrame) {
    const encodedAudio = await encodeAudioTrackToAac(slicedAudio, audioBitrate);
    const bytes = muxEncodedSamplesToMp4({
      width: targetWidth,
      height: targetHeight,
      framerate: outputFramerate,
      videoChunks: outputChunks,
      audio: encodedAudio,
    });
    options.onProgress?.(outputChunks.length, outputChunks.length);
    return {
      bytes,
      width: targetWidth,
      height: targetHeight,
      nativeWidth,
      nativeHeight,
      scaleFactor,
      frameCount: outputChunks.length,
      durationSec: outputDurationSec,
      realtimeDurationSec: sliced.durationSec,
      fps: isInspection ? INSPECTION_EXPORT_FPS : sliced.effectiveFps,
      sourceFps: sliced.effectiveFps,
      exportMode,
      hasAudio: Boolean(encodedAudio),
      codec: videoTrack.codec || outputChunks[0].decoderConfig?.codec || 'avc1',
      windowStartMs: sliced.startTimestampMs,
    };
  }

  const onDrawFinalFrame = options.onDrawFinalFrame;

  // Inline-annotated path: streaming hardware VideoDecoder -> VideoEncoder
  if (
    typeof VideoDecoder === 'undefined' ||
    typeof VideoEncoder === 'undefined' ||
    typeof VideoFrame === 'undefined' ||
    typeof EncodedVideoChunk === 'undefined'
  ) {
    throw new Error(
      '[Mp4Encoder] WebCodecs VideoDecoder/VideoEncoder unavailable; cannot render inline-annotated MP4.'
    );
  }

  const holdDurationMs = options.holdDurationMs ?? 1500;
  const nominalFrameUs = Math.round(1_000_000 / outputFramerate);
  const rawHoldFrameCount = Math.max(1, Math.round(holdDurationMs / (1000 / outputFramerate)));
  const holdFrameCount = isInspection
    ? Math.max(0, Math.min(rawHoldFrameCount, INSPECTION_MAX_FRAMES - outputChunks.length))
    : rawHoldFrameCount;
  const totalExpectedFrames = outputChunks.length + holdFrameCount;

  const videoBitrate = computeVideoBitrate(targetWidth, targetHeight, outputFramerate);
  const videoConfig = await selectSupportedH264Codec(
    targetWidth,
    targetHeight,
    videoBitrate,
    outputFramerate
  );

  const encodedAudio = await encodeAudioTrackToAac(slicedAudio, audioBitrate);

  const target = new ArrayBufferTarget();
  const muxer = new Muxer({
    target,
    fastStart: 'in-memory',
    firstTimestampBehavior: 'offset',
    video: {
      codec: 'avc',
      width: targetWidth,
      height: targetHeight,
      frameRate: outputFramerate,
    },
    audio: encodedAudio
      ? {
          codec: 'aac',
          numberOfChannels: encodedAudio.numberOfChannels,
          sampleRate: encodedAudio.sampleRate,
        }
      : undefined,
  });

  const scratchCanvas = document.createElement('canvas');
  scratchCanvas.width = targetWidth;
  scratchCanvas.height = targetHeight;
  const ctx = scratchCanvas.getContext('2d');
  if (!ctx) {
    throw new Error('[Mp4Encoder] Failed to acquire 2D canvas context for inline-annotated MP4.');
  }
  ctx.imageSmoothingEnabled = false;

  let encErr: Error | null = null;
  let decErr: Error | null = null;

  const videoEncoder = new VideoEncoder({
    output: (chunk, meta) => {
      muxer.addVideoChunk(chunk, meta);
    },
    error: (err) => {
      encErr = err instanceof Error ? err : new Error(String(err));
    },
  });
  videoEncoder.configure(videoConfig);

  let encodedCount = 0;
  let lastTimestampUs = 0;
  let lastDurationUs = nominalFrameUs;

  const videoDecoder = new VideoDecoder({
    output: (vf) => {
      try {
        if (encErr || decErr) {
          return;
        }
        ctx.fillStyle = '#090D16';
        ctx.fillRect(0, 0, targetWidth, targetHeight);
        ctx.drawImage(vf, 0, 0, targetWidth, targetHeight);

        if (holdFrameCount === 0 && encodedCount === outputChunks.length - 1) {
          ctx.save();
          onDrawFinalFrame(ctx);
          ctx.restore();
        }

        const srcChunk = outputChunks[Math.min(encodedCount, outputChunks.length - 1)];
        const tsUs = srcChunk ? srcChunk.timestampUs : lastTimestampUs + lastDurationUs;
        const durUs = srcChunk ? srcChunk.durationUs : nominalFrameUs;
        lastTimestampUs = tsUs;
        lastDurationUs = durUs;

        const outFrame = new VideoFrame(scratchCanvas, {
          timestamp: tsUs,
          duration: durUs,
        });
        try {
          videoEncoder.encode(outFrame, {
            keyFrame: encodedCount === 0 || encodedCount % outputFramerate === 0,
          });
        } finally {
          outFrame.close();
        }
        encodedCount++;
        options.onProgress?.(encodedCount, totalExpectedFrames);
      } finally {
        vf.close();
      }
    },
    error: (err) => {
      decErr = err instanceof Error ? err : new Error(String(err));
    },
  });

  try {
    const firstCfg = outputChunks[0].decoderConfig;
    if (!firstCfg) {
      throw new Error('[Mp4Encoder] Missing decoderConfig on leading keyframe chunk.');
    }
    videoDecoder.configure({
      codec: firstCfg.codec,
      codedWidth: firstCfg.codedWidth ?? targetWidth,
      codedHeight: firstCfg.codedHeight ?? targetHeight,
      description: firstCfg.description as BufferSource | undefined,
      hardwareAcceleration: 'prefer-hardware',
    });

    for (let i = 0; i < outputChunks.length; i++) {
      if (decErr) throw decErr;
      if (encErr) throw encErr;
      const ch = outputChunks[i];
      if (i > 0 && ch.decoderConfig) {
        await videoDecoder.flush();
        if (decErr) throw decErr;
        videoDecoder.configure({
          codec: ch.decoderConfig.codec,
          codedWidth: ch.decoderConfig.codedWidth ?? targetWidth,
          codedHeight: ch.decoderConfig.codedHeight ?? targetHeight,
          description: ch.decoderConfig.description as BufferSource | undefined,
          hardwareAcceleration: 'prefer-hardware',
        });
      }
      videoDecoder.decode(
        new EncodedVideoChunk({
          type: ch.type,
          timestamp: ch.timestampUs,
          duration: ch.durationUs,
          data: ch.data as BufferSource,
        })
      );
      while (videoDecoder.decodeQueueSize > 8 || videoEncoder.encodeQueueSize > 8) {
        if (decErr) throw decErr;
        if (encErr) throw encErr;
        await new Promise((r) => setTimeout(r, 2));
      }
    }

    await videoDecoder.flush();
    if (decErr) throw decErr;
    if (encErr) throw encErr;

    // Render inline annotations directly onto the final decoded frame and hold smoothly
    let holdTsUs = lastTimestampUs + lastDurationUs;
    if (holdFrameCount > 0) {
      ctx.save();
      onDrawFinalFrame(ctx);
      ctx.restore();

      for (let h = 0; h < holdFrameCount; h++) {
        if (encErr) throw encErr;
        const holdFrame = new VideoFrame(scratchCanvas, {
          timestamp: holdTsUs,
          duration: nominalFrameUs,
        });
        try {
          videoEncoder.encode(holdFrame, {
            keyFrame: h === 0 || (encodedCount % outputFramerate === 0),
          });
        } finally {
          holdFrame.close();
        }
        holdTsUs += nominalFrameUs;
        encodedCount++;
        options.onProgress?.(encodedCount, totalExpectedFrames);
        while (videoEncoder.encodeQueueSize > 8) {
          if (encErr) throw encErr;
          await new Promise((r) => setTimeout(r, 2));
        }
      }
    }

    await videoEncoder.flush();
    if (encErr) throw encErr;

    if (encodedAudio) {
      for (const ac of encodedAudio.chunks) {
        muxer.addAudioChunkRaw(
          ac.data,
          ac.type,
          ac.timestampUs,
          ac.durationUs,
          ac.decoderConfig ? { decoderConfig: ac.decoderConfig as AudioDecoderConfig } : undefined
        );
      }
    }

    muxer.finalize();
    const bytes = new Uint8Array(target.buffer);
    const totalDurationSec = Number((holdTsUs / 1_000_000).toFixed(2));
    return {
      bytes,
      width: targetWidth,
      height: targetHeight,
      nativeWidth,
      nativeHeight,
      scaleFactor,
      frameCount: encodedCount,
      durationSec: totalDurationSec,
      realtimeDurationSec: sliced.durationSec,
      fps: isInspection
        ? INSPECTION_EXPORT_FPS
        : Math.max(1, Math.round(encodedCount / Math.max(0.016, holdTsUs / 1_000_000))),
      sourceFps: sliced.effectiveFps,
      exportMode,
      hasAudio: Boolean(encodedAudio),
      codec: videoConfig.codec,
      windowStartMs: sliced.startTimestampMs,
    };
  } finally {
    if (videoDecoder.state !== 'closed') {
      try {
        videoDecoder.close();
      } catch {
        // Ignore close error
      }
    }
    if (videoEncoder.state !== 'closed') {
      try {
        videoEncoder.close();
      } catch {
        // Ignore close error
      }
    }
  }
}

/**
 * Hardware-accelerated random-access frame scrubber for H.264 GOP buffers.
 * Decodes only from the nearest preceding keyframe (at most 0.5s / 30 frames) and coalesces rapid drags.
 */
export class H264FrameScrubber {
  private latestRequestId = 0;
  private queue: Promise<void> = Promise.resolve();

  public cancel(): void {
    this.latestRequestId++;
  }

  public decodeFrame(
    track: DvrVideoTrack,
    targetIndex: number,
    onFrame: (frame: VideoFrame, index: number) => void
  ): Promise<boolean> {
    const reqId = ++this.latestRequestId;
    let delivered = false;

    const run = async (): Promise<void> => {
      if (reqId !== this.latestRequestId) {
        return;
      }
      if (
        typeof VideoDecoder === 'undefined' ||
        typeof EncodedVideoChunk === 'undefined' ||
        !track ||
        track.chunks.length === 0
      ) {
        return;
      }

      const clampedIdx = Math.max(0, Math.min(track.chunks.length - 1, Math.floor(targetIndex)));
      let keyIdx = -1;
      for (let i = clampedIdx; i >= 0; i--) {
        if (track.chunks[i].type === 'key' && track.chunks[i].decoderConfig) {
          keyIdx = i;
          break;
        }
      }
      if (keyIdx < 0) {
        return;
      }

      const keyCfg = track.chunks[keyIdx].decoderConfig!;
      const targetTsUs = track.chunks[clampedIdx].timestampUs;
      let matchedFrame: VideoFrame | null = null;
      let lastFrame: VideoFrame | null = null;
      let decodeErr: Error | null = null;

      const decoder = new VideoDecoder({
        output: (vf) => {
          if (vf.timestamp === targetTsUs) {
            if (matchedFrame) {
              matchedFrame.close();
            }
            matchedFrame = vf;
            return;
          }
          if (lastFrame) {
            lastFrame.close();
          }
          lastFrame = vf;
        },
        error: (err) => {
          decodeErr = err instanceof Error ? err : new Error(String(err));
        },
      });

      try {
        decoder.configure({
          codec: keyCfg.codec,
          codedWidth: keyCfg.codedWidth ?? track.width,
          codedHeight: keyCfg.codedHeight ?? track.height,
          description: keyCfg.description as BufferSource | undefined,
          hardwareAcceleration: 'prefer-hardware',
        });

        for (let i = keyIdx; i <= clampedIdx; i++) {
          if (reqId !== this.latestRequestId || decodeErr) {
            break;
          }
          const ch = track.chunks[i];
          decoder.decode(
            new EncodedVideoChunk({
              type: ch.type,
              timestamp: ch.timestampUs,
              duration: ch.durationUs,
              data: ch.data as BufferSource,
            })
          );
        }

        if (reqId === this.latestRequestId && !decodeErr) {
          await decoder.flush();
        }

        const chosen = matchedFrame ?? lastFrame;
        if (chosen && reqId === this.latestRequestId && !decodeErr) {
          onFrame(chosen, clampedIdx);
          delivered = true;
        }
      } finally {
        if (matchedFrame) {
          (matchedFrame as VideoFrame).close();
        }
        if (lastFrame && lastFrame !== matchedFrame) {
          (lastFrame as VideoFrame).close();
        }
        if (decoder.state !== 'closed') {
          try {
            decoder.close();
          } catch {
            // Ignore close error
          }
        }
      }
    };

    const next = this.queue.then(run, run);
    this.queue = next.catch(() => {});
    return next.then(() => delivered);
  }
}

/**
 * Encodes standalone canvas/image frames and optional WebAudio PCM into a standard H.264 (yuv420p) MP4
 * with optional synchronized AAC stereo audio using WebCodecs + mp4-muxer.
 */
export async function encodeMp4Video(options: EncodeMp4Options): Promise<EncodeMp4Result> {
  if (!options.frames || options.frames.length === 0) {
    throw new Error('[Mp4Encoder] encodeMp4Video requires at least one frame.');
  }
  if (typeof VideoEncoder === 'undefined' || typeof VideoFrame === 'undefined') {
    throw new Error(
      '[Mp4Encoder] WebCodecs VideoEncoder is unavailable in this browser runtime; cannot encode native MP4.'
    );
  }

  const targetWidth = toEvenDimension(options.width);
  const targetHeight = toEvenDimension(options.height);
  const framerate = options.framerate ?? 60;
  const defaultFrameMs = 1000 / framerate;
  const videoBitrate =
    options.videoBitrate ?? computeVideoBitrate(targetWidth, targetHeight, framerate);
  const audioBitrate = options.audioBitrate ?? 128_000;

  const videoConfig = await selectSupportedH264Codec(
    targetWidth,
    targetHeight,
    videoBitrate,
    framerate
  );

  let totalDurationMs = 0;
  for (const f of options.frames) {
    const d = Number.isFinite(f.durationMs) && f.durationMs > 0 ? f.durationMs : defaultFrameMs;
    totalDurationMs += d;
  }
  const durationSec = Number(Math.max(0.016, totalDurationMs / 1000).toFixed(2));

  const windowStartMs = options.frames[0].timestampMs;
  const slicedAudio = sliceAudioForWindow(options.audio, windowStartMs, totalDurationMs / 1000);
  const encodedAudio = await encodeAudioTrackToAac(slicedAudio, audioBitrate);

  const target = new ArrayBufferTarget();
  const muxer = new Muxer({
    target,
    fastStart: 'in-memory',
    firstTimestampBehavior: 'offset',
    video: {
      codec: 'avc',
      width: targetWidth,
      height: targetHeight,
      frameRate: framerate,
    },
    audio: encodedAudio
      ? {
          codec: 'aac',
          numberOfChannels: encodedAudio.numberOfChannels,
          sampleRate: encodedAudio.sampleRate,
        }
      : undefined,
  });

  let videoEncoderErr: Error | null = null;
  const videoEncoder = new VideoEncoder({
    output: (chunk, meta) => {
      muxer.addVideoChunk(chunk, meta);
    },
    error: (err) => {
      videoEncoderErr = err instanceof Error ? err : new Error(String(err));
    },
  });
  videoEncoder.configure(videoConfig);

  const scratchCanvas = document.createElement('canvas');
  scratchCanvas.width = targetWidth;
  scratchCanvas.height = targetHeight;
  const ctx = scratchCanvas.getContext('2d');
  if (!ctx) {
    videoEncoder.close();
    throw new Error('[Mp4Encoder] Failed to acquire 2D canvas context for MP4 frame blitting.');
  }
  ctx.imageSmoothingEnabled = false;

  const crop = options.crop;
  let currentTimestampUs = 0;

  try {
    for (let i = 0; i < options.frames.length; i++) {
      if (videoEncoderErr) {
        throw videoEncoderErr;
      }
      const f = options.frames[i];
      const durMs = Number.isFinite(f.durationMs) && f.durationMs > 0 ? f.durationMs : defaultFrameMs;
      const durUs = Math.max(4_000, Math.round(durMs * 1000));

      ctx.fillStyle = '#090D16';
      ctx.fillRect(0, 0, targetWidth, targetHeight);

      let decodedBitmap: ImageBitmap | null = null;
      let decodedObjectUrl: string | null = null;
      try {
        let drawSource: CanvasImageSource;
        if (isEncodedImageFrame(f.source)) {
          const blob = new Blob([f.source.bytes as BlobPart], {
            type: f.source.mimeType || 'image/webp',
          });
          if (typeof createImageBitmap === 'function') {
            decodedBitmap = await createImageBitmap(blob);
            drawSource = decodedBitmap;
          } else {
            decodedObjectUrl = URL.createObjectURL(blob);
            drawSource = await loadImageFromObjectUrl(decodedObjectUrl);
          }
        } else {
          drawSource = f.source;
        }

        if (crop) {
          ctx.drawImage(
            drawSource,
            crop.x,
            crop.y,
            crop.width,
            crop.height,
            0,
            0,
            targetWidth,
            targetHeight
          );
        } else {
          ctx.drawImage(
            drawSource,
            0,
            0,
            targetWidth,
            targetHeight
          );
        }
      } finally {
        if (decodedBitmap) {
          decodedBitmap.close();
        }
        if (decodedObjectUrl) {
          URL.revokeObjectURL(decodedObjectUrl);
        }
      }

      if (i === options.frames.length - 1 && options.onDrawFinalFrame) {
        ctx.save();
        if (crop) {
          const sx = crop.width > 0 ? targetWidth / crop.width : 1;
          const sy = crop.height > 0 ? targetHeight / crop.height : 1;
          if (sx !== 1 || sy !== 1) {
            ctx.scale(sx, sy);
          }
          if (crop.x !== 0 || crop.y !== 0) {
            ctx.translate(-crop.x, -crop.y);
          }
        }
        options.onDrawFinalFrame(ctx);
        ctx.restore();
      }

      const videoFrame = new VideoFrame(scratchCanvas, {
        timestamp: currentTimestampUs,
        duration: durUs,
      });
      try {
        videoEncoder.encode(videoFrame, { keyFrame: i === 0 || i % framerate === 0 });
      } finally {
        videoFrame.close();
      }

      while (videoEncoder.encodeQueueSize > 8) {
        if (videoEncoderErr) {
          throw videoEncoderErr;
        }
        await new Promise((r) => setTimeout(r, 4));
      }

      currentTimestampUs += durUs;
      options.onProgress?.(i + 1, options.frames.length);
    }

    await videoEncoder.flush();
    if (videoEncoderErr) {
      throw videoEncoderErr;
    }

    if (encodedAudio) {
      for (const ac of encodedAudio.chunks) {
        muxer.addAudioChunkRaw(
          ac.data,
          ac.type,
          ac.timestampUs,
          ac.durationUs,
          ac.decoderConfig ? { decoderConfig: ac.decoderConfig as AudioDecoderConfig } : undefined
        );
      }
    }

    muxer.finalize();
    const bytes = new Uint8Array(target.buffer);
    const nativeW = crop ? crop.width : Math.round(options.width);
    const nativeH = crop ? crop.height : Math.round(options.height);
    const scaleFactor = Math.max(1, Math.round(targetWidth / Math.max(1, nativeW)));
    const effectiveFps = Math.max(
      1,
      Math.round(options.frames.length / Math.max(0.016, currentTimestampUs / 1_000_000))
    );

    return {
      bytes,
      width: targetWidth,
      height: targetHeight,
      nativeWidth: nativeW,
      nativeHeight: nativeH,
      scaleFactor,
      frameCount: options.frames.length,
      durationSec,
      realtimeDurationSec: durationSec,
      fps: effectiveFps,
      sourceFps: effectiveFps,
      exportMode: 'realtime',
      hasAudio: Boolean(encodedAudio),
      codec: videoConfig.codec,
      windowStartMs,
    };
  } finally {
    if (videoEncoder.state !== 'closed') {
      try {
        videoEncoder.close();
      } catch {
        // Ignore close after error
      }
    }
  }
}
