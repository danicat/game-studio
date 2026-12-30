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

import test from 'node:test';
import assert from 'node:assert/strict';
import {
  toEvenDimension,
  resolveDvrExportRange,
  sliceAudioForWindow,
  sliceDvrVideoTrackForWindow,
  retimeChunksForInspection,
  sliceInputTimelineForWindow,
  exportDvrVideoTrackToMp4,
  muxEncodedSamplesToMp4,
  getH264CodecCandidates,
  computeVideoBitrate,
  computeIntegerScaleFactor,
  computeVideoExportLayout,
  INSPECTION_EXPORT_FPS,
  INSPECTION_MAX_FRAMES,
} from '../src/engine/Mp4Encoder.ts';

test('toEvenDimension rounds dimensions up to even yuv420p sizes', () => {
  assert.equal(toEvenDimension(1), 16);
  assert.equal(toEvenDimension(17), 18);
  assert.equal(toEvenDimension(320), 320);
  assert.equal(toEvenDimension(321), 322);
});

test('sliceAudioForWindow aligns stereo PCM to video window and rejects digital silence', () => {
  const sr = 44100;
  const total = sr; // 1.0s
  const left = new Float32Array(total);
  const right = new Float32Array(total);
  for (let i = 0; i < total; i++) {
    left[i] = Math.sin((2 * Math.PI * 440 * i) / sr) * 0.25;
    right[i] = -left[i];
  }

  const sliced = sliceAudioForWindow(
    {
      left,
      right,
      sampleRate: sr,
      startTimestampMs: 1000,
      endTimestampMs: 2000,
    },
    1250,
    0.5
  );
  assert.ok(sliced, 'Expected non-null sliced audio buffer');
  assert.equal(sliced.sampleRate, sr);
  assert.equal(sliced.left.length, Math.round(0.5 * sr));
  // Sample 0 of sliced buffer should align with 0.25s = sample 11025
  const alignedIdx = Math.round(0.25 * sr);
  assert.ok(Math.abs(sliced.left[0] - left[alignedIdx]) < 1e-6);

  const silent = sliceAudioForWindow(
    {
      left: new Float32Array(sr),
      right: new Float32Array(sr),
      sampleRate: sr,
      startTimestampMs: 1000,
      endTimestampMs: 2000,
    },
    1000,
    0.5
  );
  assert.equal(silent, null, 'Expected null when audio track is purely silent');
});

test('muxEncodedSamplesToMp4 produces fast-start ISO BMFF MP4 with ftyp, moov, avc1, and mp4a boxes', () => {
  const avcDescription = new Uint8Array([
    1, 0x42, 0xc0, 0x1e, 0xff, 0xe1, 0x00, 0x04, 0x67, 0x42, 0xc0, 0x1e, 0x01, 0x00, 0x02, 0x68, 0xce,
  ]);
  const aacDescription = new Uint8Array([0x12, 0x10]);

  const bytes = muxEncodedSamplesToMp4({
    width: 320,
    height: 180,
    framerate: 25,
    videoChunks: [
      {
        data: new Uint8Array([0x00, 0x00, 0x00, 0x04, 0x65, 0x88, 0x84, 0x21]),
        type: 'key',
        timestampUs: 0,
        durationUs: 40_000,
        decoderConfig: {
          codec: 'avc1.42c01e',
          codedWidth: 320,
          codedHeight: 180,
          description: avcDescription,
        },
      },
      {
        data: new Uint8Array([0x00, 0x00, 0x00, 0x04, 0x41, 0x9a, 0x22, 0x11]),
        type: 'delta',
        timestampUs: 40_000,
        durationUs: 40_000,
      },
    ],
    audio: {
      sampleRate: 44100,
      numberOfChannels: 2,
      chunks: [
        {
          data: new Uint8Array([0x21, 0x10, 0x04, 0x60, 0x8c, 0x1c]),
          type: 'key',
          timestampUs: 0,
          durationUs: 23_219,
          decoderConfig: {
            codec: 'mp4a.40.2',
            numberOfChannels: 2,
            sampleRate: 44100,
            description: aacDescription,
          },
        },
      ],
    },
  });

  const latin1 = Buffer.from(bytes).toString('latin1');
  assert.ok(latin1.includes('ftyp'), 'MP4 must contain ftyp box');
  assert.ok(latin1.includes('moov'), 'MP4 must contain moov box');
  assert.ok(latin1.includes('avc1'), 'MP4 must contain avc1 H.264 track box');
  assert.ok(latin1.includes('mp4a'), 'MP4 must contain mp4a AAC track box');
  assert.ok(bytes instanceof Uint8Array && bytes.byteLength > 64, 'MP4 bytes must be non-empty Uint8Array');
});

test('getH264CodecCandidates selects appropriate minimum H.264 level for 720p, 1080p, and 4K', () => {
  // 720p @ 25fps: 80x45 = 3600 macroblocks, 90000 mb/s -> starts at L3.1 ('1f')
  const c720 = getH264CodecCandidates(1280, 720, 25);
  assert.deepEqual(c720.slice(0, 4), [
    'avc1.42001f',
    'avc1.42e01f',
    'avc1.4d001f',
    'avc1.64001f',
  ]);
  assert.equal(c720.length, 20); // 5 levels * 4 profiles

  // 1080p @ 25fps: 120x68 = 8160 macroblocks, 204000 mb/s -> starts at L4.0 ('28')
  const c1080p25 = getH264CodecCandidates(1920, 1080, 25);
  assert.deepEqual(c1080p25.slice(0, 4), [
    'avc1.420028',
    'avc1.42e028',
    'avc1.4d0028',
    'avc1.640028',
  ]);
  assert.equal(c1080p25.length, 16);

  // 1080p @ 60fps: 8160 macroblocks, 489600 mb/s -> starts at L4.2 ('2a')
  const c1080p60 = getH264CodecCandidates(1920, 1080, 60);
  assert.deepEqual(c1080p60.slice(0, 4), [
    'avc1.42002a',
    'avc1.42e02a',
    'avc1.4d002a',
    'avc1.64002a',
  ]);

  // 4K @ 30fps: 240x135 = 32400 macroblocks, 972000 mb/s -> starts at L5.1 ('33')
  const c4k30 = getH264CodecCandidates(3840, 2160, 30);
  assert.deepEqual(c4k30.slice(0, 4), [
    'avc1.420033',
    'avc1.42e033',
    'avc1.4d0033',
    'avc1.640033',
  ]);
  assert.equal(c4k30.length, 8);

  // 4K @ 60fps: 1944000 mb/s -> starts at L5.2 ('34')
  const c4k60 = getH264CodecCandidates(3840, 2160, 60);
  assert.deepEqual(c4k60, [
    'avc1.420034',
    'avc1.42e034',
    'avc1.4d0034',
    'avc1.640034',
  ]);
});

test('computeVideoBitrate scales with resolution and framerate and clamps to [1.5M, 16M]', () => {
  assert.equal(computeVideoBitrate(320, 180, 25), 1_500_000);
  assert.equal(computeVideoBitrate(1280, 720, 25), Math.round(1280 * 720 * 25 * 0.14));
  assert.equal(computeVideoBitrate(1920, 1080, 25), Math.round(1920 * 1080 * 25 * 0.14));
  assert.equal(computeVideoBitrate(3840, 2160, 60), 16_000_000);
});

test('computeIntegerScaleFactor picks clean integer nearest-neighbor scale for retro viewports without overscaling HD', () => {
  assert.equal(computeIntegerScaleFactor(320, 224), 3); // 320x224 -> 960x672
  assert.equal(computeIntegerScaleFactor(320, 240), 3); // 320x240 -> 960x720
  assert.equal(computeIntegerScaleFactor(256, 224), 3); // 256x224 -> 768x672
  assert.equal(computeIntegerScaleFactor(480, 270), 2); // 480x270 -> 960x540
  assert.equal(computeIntegerScaleFactor(160, 144), 4); // 160x144 -> 640x576 (capped at 4x)
  assert.equal(computeIntegerScaleFactor(640, 360), 1);
  assert.equal(computeIntegerScaleFactor(1280, 720), 1);
  assert.equal(computeIntegerScaleFactor(1920, 1080), 1);
});

test('computeVideoExportLayout crops letterbox, applies clean integer scaling to retro games, and preserves HD resolution', () => {
  // 1. Preserves 1280x720 native resolution at 1x
  const hd = computeVideoExportLayout({
    srcWidth: 1280,
    srcHeight: 720,
    gameBounds: { x: 0, y: 0, width: 1280, height: 720 },
  });
  assert.deepEqual(hd, {
    crop: { x: 0, y: 0, width: 1280, height: 720 },
    nativeWidth: 1280,
    nativeHeight: 720,
    scaleFactor: 1,
    targetWidth: 1280,
    targetHeight: 720,
  });

  // 2. Preserves 1920x1080 and crops out letterbox bars cleanly at 1x
  const fhdLetterboxed = computeVideoExportLayout({
    srcWidth: 1920,
    srcHeight: 1200,
    gameBounds: { x: 0, y: 60, width: 1920, height: 1080 },
  });
  assert.deepEqual(fhdLetterboxed, {
    crop: { x: 0, y: 60, width: 1920, height: 1080 },
    nativeWidth: 1920,
    nativeHeight: 1080,
    scaleFactor: 1,
    targetWidth: 1920,
    targetHeight: 1080,
  });

  // 3. Crops retro 320x224 viewport out of a padded 1610x1894 side-pane canvas and scales 3x -> 960x672
  const retro = computeVideoExportLayout({
    srcWidth: 1610,
    srcHeight: 1894,
    gameBounds: { x: 645, y: 835, width: 320, height: 224 },
  });
  assert.deepEqual(retro, {
    crop: { x: 645, y: 835, width: 320, height: 224 },
    nativeWidth: 320,
    nativeHeight: 224,
    scaleFactor: 3,
    targetWidth: 960,
    targetHeight: 672,
  });

  // 4. Rounds odd dimensions cleanly up to even without stretching crop
  const odd = computeVideoExportLayout({
    srcWidth: 853,
    srcHeight: 481,
    gameBounds: { x: 0, y: 0, width: 853, height: 481 },
  });
  assert.deepEqual(odd, {
    crop: { x: 0, y: 0, width: 853, height: 481 },
    nativeWidth: 853,
    nativeHeight: 481,
    scaleFactor: 1,
    targetWidth: 854,
    targetHeight: 482,
  });
});

test('sliceDvrVideoTrackForWindow trims 60 FPS H.264 GOPs to leading keyframe, rebases timestamps, and remuxes cleanly', () => {
  const avcDescription = new Uint8Array([
    1, 0x42, 0xe0, 0x2a, 0xff, 0xe1, 0x00, 0x04, 0x67, 0x42, 0xe0, 0x2a, 0x01, 0x00, 0x02, 0x68, 0xce,
  ]);
  const cfg = {
    codec: 'avc1.42e02a',
    codedWidth: 1280,
    codedHeight: 720,
    description: avcDescription,
  };

  // Build 3 seconds (180 frames @ 60 FPS) across 6 GOPs (keyframe every 30 frames / 0.5s)
  const frameUs = 16_667;
  const chunks = [];
  for (let i = 0; i < 180; i++) {
    const isKey = i % 30 === 0;
    chunks.push({
      data: new Uint8Array([0x00, 0x00, 0x00, 0x04, isKey ? 0x65 : 0x41, i & 0xff, 0x11, 0x22]),
      type: isKey ? 'key' : 'delta',
      timestampUs: 10_000_000 + i * frameUs,
      durationUs: frameUs,
      decoderConfig: isKey ? cfg : undefined,
    });
  }

  // Request last 1.0s ending at frame 149 (index 149 -> ~2.48s into buffer)
  const sliced = sliceDvrVideoTrackForWindow(
    { width: 1280, height: 720, codec: 'avc1.42e02a', framerate: 60, chunks },
    149,
    1.0
  );

  assert.equal(sliced.chunks[0].type, 'key');
  assert.ok(sliced.chunks[0].decoderConfig, 'Leading chunk must carry decoderConfig for mp4-muxer');
  assert.equal(sliced.chunks[0].timestampUs, 0, 'Output timestamps must start at 0');
  assert.equal(sliced.effectiveFps, 60, `Expected 60 FPS, got ${sliced.effectiveFps}`);
  assert.ok(sliced.chunks.length >= 60 && sliced.chunks.length <= 90, `Expected 60..90 GOP-aligned frames, got ${sliced.chunks.length}`);
  assert.ok(Math.abs(sliced.startTimestampMs - (10_000_000 + 60 * frameUs) / 1000) < 510);

  // Verify direct zero-reencode remux produces valid fast-start MP4
  const mp4Bytes = muxEncodedSamplesToMp4({
    width: 1280,
    height: 720,
    framerate: 60,
    videoChunks: sliced.chunks,
  });
  const latin1 = Buffer.from(mp4Bytes).toString('latin1');
  assert.ok(latin1.includes('ftyp') && latin1.includes('moov') && latin1.includes('avc1'));

  // Regression: changing export length while paused on a full 120s buffer slices cleanly without losing older frames
  const fullChunks = [];
  for (let i = 0; i < 120 * 60; i++) {
    const isKey = i % 30 === 0;
    fullChunks.push({
      data: new Uint8Array([0x00, 0x00, 0x00, 0x04, isKey ? 0x65 : 0x41, i & 0xff, 0x11, 0x22]),
      type: isKey ? 'key' : 'delta',
      timestampUs: i * frameUs,
      durationUs: frameUs,
      decoderConfig: isKey ? cfg : undefined,
    });
  }
  const fullTrack = { width: 1280, height: 720, codec: 'avc1.42e02a', framerate: 60, chunks: fullChunks };
  const lastIdx = fullChunks.length - 1;
  const s10 = sliceDvrVideoTrackForWindow(fullTrack, lastIdx, 10);
  const s60 = sliceDvrVideoTrackForWindow(fullTrack, lastIdx, 60);
  const s120 = sliceDvrVideoTrackForWindow(fullTrack, lastIdx, 120);
  assert.ok(s10.durationSec >= 9.9 && s10.durationSec <= 10.6, `Expected ~10s clip, got ${s10.durationSec}s`);
  assert.ok(s60.durationSec >= 59.9 && s60.durationSec <= 60.6, `Expected ~60s clip, got ${s60.durationSec}s`);
  assert.ok(s120.durationSec >= 119.5 && s120.durationSec <= 120.5, `Expected ~120s clip, got ${s120.durationSec}s`);
});

test('exportDvrVideoTrackToMp4 exports real-time 60 FPS and 2.5x slow-motion 24 FPS inspection clips with zero dropped frames', async () => {
  const avcDescription = new Uint8Array([
    1, 0x42, 0xe0, 0x2a, 0xff, 0xe1, 0x00, 0x04, 0x67, 0x42, 0xe0, 0x2a, 0x01, 0x00, 0x02, 0x68, 0xce,
  ]);
  const cfg = {
    codec: 'avc1.42e02a',
    codedWidth: 960,
    codedHeight: 672,
    description: avcDescription,
  };

  // Build 15 seconds (900 frames @ 60 FPS) across 30 GOPs (keyframe every 30 frames / 0.5s)
  const frameUs = 16_667;
  const chunks = [];
  for (let i = 0; i < 900; i++) {
    const isKey = i % 30 === 0;
    chunks.push({
      data: new Uint8Array([0x00, 0x00, 0x00, 0x04, isKey ? 0x65 : 0x41, i & 0xff, (i >> 8) & 0xff, 0x22]),
      type: isKey ? 'key' : 'delta',
      timestampUs: i * frameUs,
      durationUs: frameUs,
      decoderConfig: isKey ? cfg : undefined,
    });
  }

  const videoTrack = {
    width: 960,
    height: 672,
    nativeWidth: 320,
    nativeHeight: 224,
    scaleFactor: 3,
    codec: 'avc1.42e02a',
    framerate: 60,
    chunks,
  };

  // 1. Real-time 60 FPS export
  const realtime = await exportDvrVideoTrackToMp4({
    videoTrack,
    endIndex: 899,
    maxDurationSec: 5,
    exportMode: 'realtime',
  });
  assert.equal(realtime.exportMode, 'realtime');
  assert.equal(realtime.width, 960);
  assert.equal(realtime.height, 672);
  assert.equal(realtime.nativeWidth, 320);
  assert.equal(realtime.nativeHeight, 224);
  assert.equal(realtime.scaleFactor, 3);
  assert.equal(realtime.fps, 60);
  assert.ok(realtime.durationSec >= 4.9 && realtime.durationSec <= 5.6);
  const rtLatin1 = Buffer.from(realtime.bytes).toString('latin1');
  assert.ok(rtLatin1.includes('ftyp') && rtLatin1.includes('moov') && rtLatin1.includes('avc1'));

  // 2. 60 Hz Frame-by-Frame Inspection export (caps to <= 600 raw frames, re-times to 24 FPS = 2.5x slow-mo)
  const inspection = await exportDvrVideoTrackToMp4({
    videoTrack,
    endIndex: 899,
    maxDurationSec: 30, // even if caller passes 30s, inspection caps at 10s / 600 raw frames
    exportMode: 'inspection',
  });
  assert.equal(inspection.exportMode, 'inspection');
  assert.equal(inspection.fps, INSPECTION_EXPORT_FPS);
  assert.equal(inspection.sourceFps, 60);
  assert.equal(inspection.hasAudio, false);
  assert.ok(
    inspection.frameCount > 570 && inspection.frameCount <= INSPECTION_MAX_FRAMES,
    `Expected 571..600 GOP-aligned raw frames, got ${inspection.frameCount}`
  );
  assert.ok(
    Math.abs(inspection.durationSec - inspection.frameCount / 24) < 0.05,
    `Expected 24 FPS playback duration ~${(inspection.frameCount / 24).toFixed(2)}s, got ${inspection.durationSec}s`
  );
  assert.ok(
    inspection.realtimeDurationSec >= 9.5 && inspection.realtimeDurationSec <= 10.1,
    `Expected ~10s real-time span, got ${inspection.realtimeDurationSec}s`
  );
  const inspLatin1 = Buffer.from(inspection.bytes).toString('latin1');
  assert.ok(inspLatin1.includes('ftyp') && inspLatin1.includes('moov') && inspLatin1.includes('avc1'));

  // 3. Direct retimeChunksForInspection preserves every single frame in exact monotonic 24 FPS order
  const retimed = retimeChunksForInspection(chunks.slice(0, 60), 24);
  assert.equal(retimed.chunks.length, 60);
  assert.equal(retimed.fps, 24);
  assert.equal(retimed.durationSec, 2.5);
  assert.equal(retimed.chunks[0].timestampUs, 0);
  assert.equal(retimed.chunks[24].timestampUs, 1_000_000);
});

test('sliceInputTimelineForWindow formats held controls and in-window transitions with 60 Hz frame indices', () => {
  const events = [
    { timestampMs: 500, type: 'down', control: 'ArrowRight' },
    { timestampMs: 800, type: 'down', control: 'KeyZ' },
    { timestampMs: 900, type: 'up', control: 'KeyZ' },
    { timestampMs: 1250, type: 'down', control: 'Space' },
    { timestampMs: 1500, type: 'up', control: 'Space' },
    { timestampMs: 2500, type: 'up', control: 'ArrowRight' }, // outside 1.0s window [1000..2000]
  ];

  const lines = sliceInputTimelineForWindow(events, 1000, 1.0, 60);
  assert.deepEqual(lines, [
    '0.00s (f0): ArrowRight held',
    '0.25s (f15): Space down',
    '0.50s (f30): Space up',
  ]);
});

test('exportDvrVideoTrackToMp4 preserves inline annotations on 10s (600-frame) inspection clips', async () => {
  const avcDescription = new Uint8Array([
    1, 0x42, 0xe0, 0x2a, 0xff, 0xe1, 0x00, 0x04, 0x67, 0x42, 0xe0, 0x2a, 0x01, 0x00, 0x02, 0x68, 0xce,
  ]);
  const cfg = {
    codec: 'avc1.42e02a',
    codedWidth: 640,
    codedHeight: 448,
    description: avcDescription,
  };
  const frameUs = 16_667;
  const chunks = [];
  for (let i = 0; i < 600; i++) {
    const isKey = i % 30 === 0;
    chunks.push({
      data: new Uint8Array([0x00, 0x00, 0x00, 0x04, isKey ? 0x65 : 0x41, i & 0xff, (i >> 8) & 0xff, 0x22]),
      type: isKey ? 'key' : 'delta',
      timestampUs: i * frameUs,
      durationUs: frameUs,
      decoderConfig: isKey ? cfg : undefined,
    });
  }

  const savedGlobals = {
    document: globalThis.document,
    VideoDecoder: globalThis.VideoDecoder,
    VideoEncoder: globalThis.VideoEncoder,
    VideoFrame: globalThis.VideoFrame,
    EncodedVideoChunk: globalThis.EncodedVideoChunk,
  };

  let annotationDrawn = false;
  let encodedAnnotatedFrames = 0;
  let totalEncodedFrames = 0;

  try {
    globalThis.document = {
      createElement(tag) {
        assert.equal(tag, 'canvas');
        return {
          width: 0,
          height: 0,
          annotated: false,
          getContext(type) {
            assert.equal(type, '2d');
            return {
              imageSmoothingEnabled: true,
              fillStyle: '',
              fillRect: () => {
                this.annotated = false;
              },
              drawImage: () => {},
              save: () => {},
              restore: () => {},
              markAnnotated: () => {
                this.annotated = true;
              },
            };
          },
        };
      },
    };

    globalThis.EncodedVideoChunk = class MockEncodedVideoChunk {
      constructor(init) {
        this.type = init.type;
        this.timestamp = init.timestamp;
        this.duration = init.duration;
        this.data = init.data;
        this.byteLength = init.data.byteLength;
      }
      copyTo(dest) {
        const out = dest instanceof ArrayBuffer ? new Uint8Array(dest) : new Uint8Array(dest.buffer, dest.byteOffset, dest.byteLength);
        out.set(this.data);
      }
    };

    globalThis.VideoFrame = class MockVideoFrame {
      constructor(source, init) {
        this.timestamp = init.timestamp;
        this.duration = init.duration;
        this.annotated = Boolean(source && source.annotated);
      }
      close() {}
    };

    globalThis.VideoDecoder = class MockVideoDecoder {
      constructor({ output }) {
        this.output = output;
        this.state = 'unconfigured';
        this.decodeQueueSize = 0;
      }
      configure() {
        this.state = 'configured';
      }
      decode(chunk) {
        this.output({
          timestamp: chunk.timestamp,
          duration: chunk.duration,
          close() {},
        });
      }
      async flush() {}
      close() {
        this.state = 'closed';
      }
    };

    globalThis.VideoEncoder = class MockVideoEncoder {
      static async isConfigSupported(config) {
        return { supported: true, config };
      }
      constructor({ output }) {
        this.output = output;
        this.state = 'unconfigured';
        this.encodeQueueSize = 0;
        this.cfg = null;
      }
      configure(config) {
        this.cfg = config;
        this.state = 'configured';
      }
      encode(frame, opts) {
        totalEncodedFrames++;
        if (frame.annotated) {
          encodedAnnotatedFrames++;
        }
        const raw = new Uint8Array([0x00, 0x00, 0x00, 0x04, opts?.keyFrame ? 0x65 : 0x41, 0x11, 0x22, 0x33]);
        const chunk = new globalThis.EncodedVideoChunk({
          type: opts?.keyFrame ? 'key' : 'delta',
          timestamp: frame.timestamp,
          duration: frame.duration,
          data: raw,
        });
        const meta =
          totalEncodedFrames === 1
            ? {
                decoderConfig: {
                  codec: this.cfg.codec,
                  codedWidth: this.cfg.width,
                  codedHeight: this.cfg.height,
                  description: avcDescription,
                },
              }
            : undefined;
        this.output(chunk, meta);
      }
      async flush() {}
      close() {
        this.state = 'closed';
      }
    };

    const result = await exportDvrVideoTrackToMp4({
      videoTrack: {
        width: 640,
        height: 448,
        nativeWidth: 320,
        nativeHeight: 224,
        scaleFactor: 2,
        codec: 'avc1.42e02a',
        framerate: 60,
        chunks,
      },
      endIndex: 599,
      maxDurationSec: 10,
      exportMode: 'inspection',
      holdDurationMs: 1500,
      onDrawFinalFrame: (ctx) => {
        annotationDrawn = true;
        ctx.markAnnotated();
      },
    });

    assert.equal(annotationDrawn, true, 'onDrawFinalFrame must be called');
    assert.equal(result.frameCount, INSPECTION_MAX_FRAMES, '600-frame inspection clip must stay within 600-frame cap');
    assert.equal(totalEncodedFrames, INSPECTION_MAX_FRAMES);
    assert.equal(
      encodedAnnotatedFrames,
      1,
      'Final frame must be encoded with inline annotations even when holdFrameCount is 0'
    );
    const latin1 = Buffer.from(result.bytes).toString('latin1');
    assert.ok(latin1.includes('ftyp') && latin1.includes('moov') && latin1.includes('avc1'));
  } finally {
    globalThis.document = savedGlobals.document;
    globalThis.VideoDecoder = savedGlobals.VideoDecoder;
    globalThis.VideoEncoder = savedGlobals.VideoEncoder;
    globalThis.VideoFrame = savedGlobals.VideoFrame;
    globalThis.EncodedVideoChunk = savedGlobals.EncodedVideoChunk;
  }
});

test('exportDvrVideoTrackToMp4 trims arbitrary [startIndex, endIndex] sections across a 120s recording in both realtime and inspection modes', async () => {
  const avcDescription = new Uint8Array([
    1, 0x42, 0xe0, 0x2a, 0xff, 0xe1, 0x00, 0x04, 0x67, 0x42, 0xe0, 0x2a, 0x01, 0x00, 0x02, 0x68, 0xce,
  ]);
  const cfg = {
    codec: 'avc1.42e02a',
    codedWidth: 640,
    codedHeight: 448,
    description: avcDescription,
  };

  // Build full 120 seconds (7200 frames @ 60 FPS) across 240 GOPs (keyframe every 30 frames / 0.5s)
  const frameUs = 16_667;
  const chunks = [];
  for (let i = 0; i < 120 * 60; i++) {
    const isKey = i % 30 === 0;
    chunks.push({
      data: new Uint8Array([0x00, 0x00, 0x00, 0x04, isKey ? 0x65 : 0x41, i & 0xff, (i >> 8) & 0xff, 0x22]),
      type: isKey ? 'key' : 'delta',
      timestampUs: i * frameUs,
      durationUs: frameUs,
      decoderConfig: isKey ? cfg : undefined,
    });
  }

  const videoTrack = {
    width: 640,
    height: 448,
    nativeWidth: 320,
    nativeHeight: 224,
    scaleFactor: 2,
    codec: 'avc1.42e02a',
    framerate: 60,
    chunks,
  };

  // 1. Mid-recording section cut: 20.0s (frame 1200) to 26.0s (frame 1559) -> 6.0s clip (360 frames)
  const midRealtime = await exportDvrVideoTrackToMp4({
    videoTrack,
    startIndex: 1200,
    endIndex: 1559,
    exportMode: 'realtime',
  });
  assert.equal(midRealtime.exportMode, 'realtime');
  assert.equal(midRealtime.frameCount, 360);
  assert.ok(midRealtime.durationSec >= 5.95 && midRealtime.durationSec <= 6.05);
  assert.ok(Math.abs(midRealtime.windowStartMs - 20_000) < 20);

  // Verify input timeline aligns strictly to the cut section [20s..26s]
  const events = [
    { timestampMs: 15_000, type: 'down', control: 'ArrowRight' },
    { timestampMs: 21_500, type: 'down', control: 'Space' },
    { timestampMs: 22_000, type: 'up', control: 'Space' },
    { timestampMs: 30_000, type: 'up', control: 'ArrowRight' },
  ];
  const timeline = sliceInputTimelineForWindow(
    events,
    midRealtime.windowStartMs,
    midRealtime.realtimeDurationSec,
    midRealtime.sourceFps
  );
  assert.deepEqual(timeline, [
    '0.00s (f0): ArrowRight held',
    '1.50s (f90): Space down',
    '2.00s (f120): Space up',
  ]);

  // 2. Short section cut in 24 FPS inspection mode: 40.0s (frame 2400) to 43.0s (frame 2579) -> 180 frames @ 24 FPS = 7.5s
  const midInspect = await exportDvrVideoTrackToMp4({
    videoTrack,
    startIndex: 2400,
    endIndex: 2579,
    exportMode: 'inspection',
  });
  assert.equal(midInspect.exportMode, 'inspection');
  assert.equal(midInspect.fps, INSPECTION_EXPORT_FPS);
  assert.equal(midInspect.frameCount, 180);
  assert.equal(midInspect.durationSec, 7.5);
  assert.ok(midInspect.realtimeDurationSec >= 2.95 && midInspect.realtimeDurationSec <= 3.05);

  // 3. Long section cut (>10s) in inspection mode caps cleanly to <= 600 frames ending at endIndex
  const cappedInspect = await exportDvrVideoTrackToMp4({
    videoTrack,
    startIndex: 1200,
    endIndex: 2999, // 30s selected
    exportMode: 'inspection',
  });
  assert.ok(cappedInspect.frameCount > 570 && cappedInspect.frameCount <= INSPECTION_MAX_FRAMES);
  assert.ok(cappedInspect.realtimeDurationSec <= 10.1);

  // 4. Full 120s export when startIndex=0 and endIndex=last
  const full120 = await exportDvrVideoTrackToMp4({
    videoTrack,
    startIndex: 0,
    endIndex: chunks.length - 1,
    exportMode: 'realtime',
  });
  assert.equal(full120.frameCount, 7200);
  assert.ok(full120.durationSec >= 119.9 && full120.durationSec <= 120.1);
});

test('resolveDvrExportRange avoids 1-frame collapse when trimStartIndex exceeds annotated frame', () => {
  // 1. >10s clip (1200f), trimStartIndex=600 from Frame Inspect, user annotated earlier frame 200
  assert.deepEqual(
    resolveDvrExportRange({
      totalFrames: 1200,
      trimStartIndex: 600,
      trimEndIndex: 1199,
      hasAnnotations: true,
      annotatedIndex: 200,
      activeIndex: 200,
      exportMode: 'inspection',
    }),
    { startIndex: 0, endIndex: 200 }
  );

  // 2. >10s clip (1200f), trimStartIndex=900 past annotated frame 800 in inspection mode -> 600 frames ending at 800
  assert.deepEqual(
    resolveDvrExportRange({
      totalFrames: 1200,
      trimStartIndex: 900,
      trimEndIndex: 1199,
      hasAnnotations: true,
      annotatedIndex: 800,
      activeIndex: 800,
      exportMode: 'inspection',
    }),
    { startIndex: 201, endIndex: 800 }
  );

  // 3. Realtime clip where trimStartIndex=500 is past annotated frame 300 -> falls back to 0..300
  assert.deepEqual(
    resolveDvrExportRange({
      totalFrames: 900,
      trimStartIndex: 500,
      trimEndIndex: 899,
      hasAnnotations: true,
      annotatedIndex: 300,
      activeIndex: 300,
      exportMode: 'realtime',
    }),
    { startIndex: 0, endIndex: 300 }
  );

  // 4. Inspection clip with trimStartIndex=0 and annotated frame 800 -> clamps to last 600 frames ending at 800
  assert.deepEqual(
    resolveDvrExportRange({
      totalFrames: 1200,
      trimStartIndex: 0,
      trimEndIndex: 1199,
      hasAnnotations: true,
      annotatedIndex: 800,
      activeIndex: 800,
      exportMode: 'inspection',
    }),
    { startIndex: 201, endIndex: 800 }
  );

  // 5. Valid trimStartIndex <= annotated frame within inspection budget is preserved
  assert.deepEqual(
    resolveDvrExportRange({
      totalFrames: 1200,
      trimStartIndex: 500,
      trimEndIndex: 800,
      hasAnnotations: true,
      annotatedIndex: 800,
      activeIndex: 800,
      exportMode: 'inspection',
    }),
    { startIndex: 500, endIndex: 800 }
  );

  // 6. Unannotated clip respects explicit trimStartIndex..trimEndIndex
  assert.deepEqual(
    resolveDvrExportRange({
      totalFrames: 1200,
      trimStartIndex: 100,
      trimEndIndex: 500,
      hasAnnotations: false,
      annotatedIndex: null,
      activeIndex: 200,
      exportMode: 'realtime',
    }),
    { startIndex: 100, endIndex: 500 }
  );
});
