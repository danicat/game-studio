// Copyright 2026 Daniela Petruzalek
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

import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const repoRoot = path.resolve(__dirname, '..');

test('Single-file MCP App and runner HTML bundles meet Antigravity CSP constraints', () => {
  const appHtmlPath = path.join(repoRoot, 'mcp', 'playtest', 'assets', 'app.html');
  assert.ok(fs.existsSync(appHtmlPath), `Expected singlefile bundle at ${appHtmlPath}`);

  const stat = fs.statSync(appHtmlPath);
  assert.ok(stat.size > 10_000, `Expected real bundled app.html, got ${stat.size} bytes`);
  assert.ok(stat.size < 2 * 1024 * 1024, `Expected app.html < 2 MiB, got ${stat.size} bytes`);

  const html = fs.readFileSync(appHtmlPath, 'utf-8');
  assert.doesNotMatch(html, /<script[^>]+src=["']\//i, 'Must not reference external root scripts');
  assert.doesNotMatch(html, /<link[^>]+rel=["']stylesheet["'][^>]+href=["']\//i, 'Must not reference external root CSS');
  assert.doesNotMatch(html, /\/preload\.js/i, 'Must not reference legacy sidecar /preload.js');
  assert.match(html, /Game Studio/, 'Expected Game Studio title in bundled HTML');

  const runnerHtmlPath = path.join(repoRoot, 'mcp', 'playtest', 'assets', 'runner.html');
  assert.ok(fs.existsSync(runnerHtmlPath), `Expected singlefile runner bundle at ${runnerHtmlPath}`);
  const runnerHtml = fs.readFileSync(runnerHtmlPath, 'utf-8');
  assert.match(runnerHtml, /__RUNNER_CFG_JSON__/, 'Runner bundle must preserve config placeholder');
  assert.match(runnerHtml, /<!-- __WASM_EXEC_SCRIPT__ -->/, 'Runner bundle must preserve wasm_exec placeholder');
  assert.doesNotMatch(runnerHtml, /<script[^>]+src=["']\//i, 'Runner bundle must inline all JS');
});

test('Bundled app.html includes kit tokens, container queries, settings dialog, and theme rules', () => {
  const appHtmlPath = path.join(repoRoot, 'mcp', 'playtest', 'assets', 'app.html');
  const html = fs.readFileSync(appHtmlPath, 'utf-8');
  assert.ok(html.trim().length > 0, 'Bundled app.html must not be empty');
  assert.match(html, /<(?:!doctype\s+html|html)\b/i, 'Bundled app.html must contain root <html> markup');
  assert.match(html, /--ui-bg\b/, 'Bundled app.html must embed @danicat/mcp-app-kit-ui tokens');
  assert.match(html, /@container\b/, 'Bundled app.html must include container query rules');
  assert.match(html, /kit-settings-dialog|studio-settings-dialog/, 'Bundled app.html must include settings dialog');
  assert.match(html, /data-theme/, 'Bundled app.html must include theme rules');
});

test('Host capability derivation preserves full McpUiHostCapabilities and display modes', async () => {
  const { deriveHostCapabilities } = await import('../src/utils/mcpApp.ts');

  const disconnected = deriveHostCapabilities(false);
  assert.equal(disconnected.connected, false);
  assert.equal(disconnected.canMessage, false);
  assert.equal(disconnected.canMessageImage, false);
  assert.equal(disconnected.canUpdateModelContext, false);
  assert.equal(disconnected.canUpdateModelContextResourceLink, false);
  assert.equal(disconnected.canCallServerTools, false);
  assert.equal(disconnected.canReadServerResources, false);
  assert.equal(disconnected.canOpenLinks, false);
  assert.equal(disconnected.canDownloadFile, false);
  assert.equal(disconnected.canLog, false);
  assert.equal(disconnected.canFullscreen, false);

  const fullHost = deriveHostCapabilities(
    true,
    {
      message: { text: {}, image: {} },
      updateModelContext: { text: {}, resourceLink: {} },
      serverTools: {},
      serverResources: {},
      downloadFile: {},
      logging: {},
      openLinks: {},
    },
    {
      displayMode: 'inline',
      availableDisplayModes: ['inline', 'fullscreen'],
    }
  );
  assert.equal(fullHost.connected, true);
  assert.equal(fullHost.canMessage, true);
  assert.equal(fullHost.canMessageImage, true);
  assert.equal(fullHost.canUpdateModelContext, true);
  assert.equal(fullHost.canUpdateModelContextResourceLink, true);
  assert.equal(fullHost.canCallServerTools, true);
  assert.equal(fullHost.canReadServerResources, true);
  assert.equal(fullHost.canOpenLinks, true);
  assert.equal(fullHost.canDownloadFile, true);
  assert.equal(fullHost.canLog, true);
  assert.equal(fullHost.canFullscreen, true);
  assert.ok(fullHost.raw?.downloadFile, 'Must preserve raw McpUiHostCapabilities');

  const textOnlySidePane = deriveHostCapabilities(
    true,
    {
      message: { text: {} },
      updateModelContext: { text: {} },
      serverTools: {},
    },
    {
      displayMode: 'inline',
      availableDisplayModes: ['inline'],
    }
  );
  assert.equal(textOnlySidePane.canMessage, true);
  assert.equal(textOnlySidePane.canMessageImage, false);
  assert.equal(textOnlySidePane.canUpdateModelContext, true);
  assert.equal(textOnlySidePane.canUpdateModelContextResourceLink, false);
  assert.equal(textOnlySidePane.canDownloadFile, false);
  assert.equal(textOnlySidePane.canFullscreen, false);
});

test('RpcConcurrencyQueue caps concurrent RPCs at 3, drops aborted waiters, and holds in-flight slots until settlement', async () => {
  const { RpcConcurrencyQueue } = await import('../src/utils/mcpApp.ts');
  const queue = new RpcConcurrencyQueue(3);

  let maxObserved = 0;
  let active = 0;
  const resolvers = [];
  const makeTask = (label) => () =>
    new Promise((resolve) => {
      active++;
      maxObserved = Math.max(maxObserved, active);
      resolvers.push(() => {
        active--;
        resolve(label);
      });
    });

  // Start 3 tasks (saturates queue)
  const p1 = queue.run(makeTask('t1'));
  const p2 = queue.run(makeTask('t2'));
  const p3 = queue.run(makeTask('t3'));
  assert.equal(queue.activeCount, 3);
  assert.equal(queue.pendingCount, 0);

  // Queue a 4th task with AbortController and abort it while still queued
  const acQueued = new AbortController();
  const p4 = queue.run(makeTask('t4-aborted'), acQueued.signal);
  assert.equal(queue.pendingCount, 1);
  acQueued.abort(new Error('cancelled while queued'));
  await assert.rejects(p4, /cancelled while queued/);
  assert.equal(queue.pendingCount, 0);

  // Queue a 5th task that will run once a slot frees
  const p5 = queue.run(makeTask('t5'));
  assert.equal(queue.pendingCount, 1);

  // Pre-aborted signal rejects immediately without queueing
  const acPre = new AbortController();
  acPre.abort(new Error('already aborted'));
  await assert.rejects(queue.run(makeTask('t6-pre'), acPre.signal), /already aborted/);

  // Complete first task -> t5 enters slot 3
  resolvers.shift()();
  assert.equal(await p1, 't1');
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(maxObserved, 3, 'Must never exceed maxConcurrent=3');
  assert.equal(queue.activeCount, 3);

  // Drain remaining 3 tasks
  while (resolvers.length > 0) {
    resolvers.shift()();
  }
  const rest = await Promise.all([p2, p3, p5]);
  assert.deepEqual(rest, ['t2', 't3', 't5']);
  assert.equal(queue.activeCount, 0);
  assert.equal(queue.pendingCount, 0);
});

test('Runner bootstrap config requires wasmToken for non-demo launch and attaches X-Playtest-Token header', async () => {
  const { parseRunnerBootstrapConfig, buildWasmFetchInit } = await import('../src/runner/types.ts');

  assert.throws(
    () =>
      parseRunnerBootstrapConfig(
        JSON.stringify({
          runnerId: 1,
          demoMode: false,
          wasmBinaryUrl: '/playtest/wasm?buildId=abc',
        })
      ),
    /missing wasmToken/
  );

  const valid = parseRunnerBootstrapConfig(
    JSON.stringify({
      runnerId: 2,
      demoMode: false,
      wasmBinaryUrl: '/playtest/wasm?buildId=abc',
      wasmToken: 'tok-123',
      captureIntervalMs: 16,
      dvrDurationSec: 60,
      initialMuted: true,
    })
  );
  const fetchInit = buildWasmFetchInit(valid);
  assert.equal(fetchInit.cache, 'no-store');
  assert.deepEqual(fetchInit.headers, { 'X-Playtest-Token': 'tok-123' });

  const demo = parseRunnerBootstrapConfig(
    JSON.stringify({ runnerId: 1, demoMode: true, wasmBinaryUrl: '' })
  );
  assert.equal(demo.demoMode, true);

  const runnerHtml = fs.readFileSync(path.join(repoRoot, 'mcp', 'playtest', 'assets', 'runner.html'), 'utf8');
  assert.match(runnerHtml, /__playtestMasterGain/, 'runner.html must route WebAudio output through a master GainNode for reliable muting');
  assert.match(runnerHtml, /prototype\.resume\s*=/, 'runner.html must guard AudioContext.prototype.resume against Ebitengine/oto unmuting on input');
});

test('computeBlitDestRect preserves aspect ratio when fitting resized viewports into locked DVR encoder dimensions', async () => {
  const { computeBlitDestRect } = await import('../src/runner/types.ts');

  assert.deepEqual(computeBlitDestRect(640, 360, 640, 360), { dx: 0, dy: 0, dw: 640, dh: 360 });
  assert.deepEqual(computeBlitDestRect(640, 320, 640, 360), { dx: 0, dy: 20, dw: 640, dh: 320 });
  assert.deepEqual(computeBlitDestRect(320, 180, 640, 360), { dx: 0, dy: 0, dw: 640, dh: 360 });
});

test('uploadCaptureToUrl streams binary MP4 and base64 PNG with X-Playtest-Token header auth and fails fast on HTTP errors', async () => {
  const {
    uploadCaptureToUrl,
    setCaptureUploadConfig,
    clearCaptureUploadConfig,
    saveCapture,
  } = await import('../src/utils/api.ts');

  clearCaptureUploadConfig();
  await assert.rejects(
    saveCapture({ filename: 'missing-url.png', captureBytes: new Uint8Array([1, 2, 3]) }),
    /Capture HTTP upload endpoint and token were not provided/
  );

  const received = [];
  const srv = http.createServer((req, res) => {
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => {
      const url = new URL(req.url, 'http://127.0.0.1');
      const body = Buffer.concat(chunks);
      received.push({
        method: req.method,
        queryToken: url.searchParams.get('token'),
        headerToken: req.headers['x-playtest-token'],
        filename: url.searchParams.get('filename'),
        mode: url.searchParams.get('mode'),
        contentType: req.headers['content-type'],
        body,
      });
      if (req.headers['x-playtest-token'] !== 'secret-tok') {
        res.writeHead(403, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ error: 'invalid capture upload token' }));
        return;
      }
      if (url.searchParams.get('filename') === 'fail.mp4') {
        res.writeHead(413, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ error: 'payload too large' }));
        return;
      }
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(
        JSON.stringify({
          captureId: '0123456789abcdef0123456789abcdef',
          filename: url.searchParams.get('filename'),
          mimeType: req.headers['content-type'],
          resourceUri: `playtest://captures/0123456789abcdef0123456789abcdef/${url.searchParams.get('filename')}`,
          filePath: `/tmp/${url.searchParams.get('filename')}`,
          bytesWritten: body.length,
        })
      );
    });
  });

  await new Promise((resolve) => srv.listen(0, '127.0.0.1', resolve));
  const addr = srv.address();
  const uploadUrl = `http://127.0.0.1:${addr.port}/playtest/captures`;

  try {
    const mp4Bytes = new Uint8Array([0x00, 0x00, 0x00, 0x18, 0x66, 0x74, 0x79, 0x70]);
    await assert.rejects(
      uploadCaptureToUrl(uploadUrl, { filename: 'no-tok.mp4', captureBytes: mp4Bytes }, ''),
      /Capture upload token is required/
    );

    const mp4Res = await uploadCaptureToUrl(
      uploadUrl,
      {
        filename: 'test-clip.mp4',
        captureBytes: mp4Bytes,
        mimeType: 'video/mp4',
      },
      'secret-tok'
    );
    assert.equal(mp4Res.mimeType, 'video/mp4');
    assert.equal(mp4Res.bytesWritten, mp4Bytes.length);
    assert.equal(received[0].queryToken, null, 'Token must never be sent in query string');
    assert.equal(received[0].headerToken, 'secret-tok');
    assert.equal(received[0].mode, null);
    assert.deepEqual(new Uint8Array(received[0].body), mp4Bytes);

    setCaptureUploadConfig(uploadUrl, 'secret-tok');
    const pngStub = Buffer.from('\x89PNG\r\n\x1a\nhi', 'binary');
    const pngRes = await saveCapture({
      filename: 'test-bug.png',
      imageDataUrl: `data:image/png;base64,${pngStub.toString('base64')}`,
    });
    assert.equal(pngRes.mimeType, 'image/png');
    assert.equal(received[1].queryToken, null);
    assert.equal(received[1].headerToken, 'secret-tok');
    assert.equal(received[1].mode, null);
    assert.deepEqual(received[1].body, pngStub);

    await assert.rejects(
      uploadCaptureToUrl(
        uploadUrl,
        {
          filename: 'fail.mp4',
          captureBytes: mp4Bytes,
          mimeType: 'video/mp4',
        },
        'secret-tok'
      ),
      /payload too large/
    );

    // 403 token failure includes actionable LoopbackFetchError recovery hint
    await assert.rejects(
      uploadCaptureToUrl(
        uploadUrl,
        {
          filename: 'bad-token.mp4',
          captureBytes: mp4Bytes,
          mimeType: 'video/mp4',
        },
        'wrong-tok'
      ),
      /Capture upload failed:.*HTTP 403.*Verify the active folder and session token/
    );
  } finally {
    clearCaptureUploadConfig();
    await new Promise((resolve) => srv.close(resolve));
  }

  // Unreachable / CORS-failed loopback fetch wraps bare TypeError("Failed to fetch") via fetchLoopback
  const origFetch = globalThis.fetch;
  globalThis.fetch = async () => {
    throw new TypeError('Failed to fetch');
  };
  try {
    await assert.rejects(
      uploadCaptureToUrl(
        'http://127.0.0.1:1/playtest/captures',
        { filename: 'offline.png', captureBytes: new Uint8Array([1, 2, 3]), mimeType: 'image/png' },
        'secret-tok'
      ),
      (err) => {
        assert.equal(err.name, 'LoopbackFetchError');
        assert.equal(err.causeKind, 'network');
        assert.match(err.message, /Capture upload failed:.*Could not reach the local loopback server/);
        assert.ok(!err.message.includes('Failed to fetch'), 'Must never leak bare "Failed to fetch"');
        return true;
      }
    );
  } finally {
    globalThis.fetch = origFetch;
  }
});

test('WasmRunner origin validation strictly enforces event.origin === runnerOrigin and iframe source', async () => {
  const {
    normalizeRunnerOrigin,
    isTrustedRunnerMessageEvent,
  } = await import('../src/engine/WasmRunner.ts');

  const expected = normalizeRunnerOrigin('http://127.0.0.1:54321/playtest/runner?buildId=1');
  assert.equal(expected, 'http://127.0.0.1:54321');
  assert.throws(() => normalizeRunnerOrigin('javascript:alert(1)'), /Unsupported runner origin protocol/);

  const fakeWin = {};
  const otherWin = {};
  assert.equal(
    isTrustedRunnerMessageEvent({ origin: 'http://127.0.0.1:54321', source: fakeWin }, expected, fakeWin),
    true
  );
  assert.equal(
    isTrustedRunnerMessageEvent({ origin: 'http://127.0.0.1:9999', source: fakeWin }, expected, fakeWin),
    false
  );
  assert.equal(
    isTrustedRunnerMessageEvent({ origin: 'null', source: fakeWin }, expected, fakeWin),
    false
  );
  assert.equal(
    isTrustedRunnerMessageEvent({ origin: 'http://127.0.0.1:54321', source: otherWin }, expected, fakeWin),
    false
  );
  assert.equal(
    isTrustedRunnerMessageEvent({ origin: 'http://127.0.0.1:54321', source: fakeWin }, '', fakeWin),
    false
  );
});

test('formatCaptureMessage, formatBuildErrorMessage, and formatStudioErrorMessage emit canonical plain-text envelopes without Markdown syntax', async () => {
  const {
    formatCaptureMessage,
    formatBuildErrorMessage,
    formatStudioErrorMessage,
  } = await import('../src/utils/api.ts');
  const mp4Msg = formatCaptureMessage(
    {
      captureId: '0123456789abcdef0123456789abcdef',
      filename: 'playtest-clip-123.mp4',
      mimeType: 'video/mp4',
      resourceUri: 'playtest://captures/0123456789abcdef0123456789abcdef/playtest-clip-123.mp4',
      filePath: '/tmp/playtest-clip-123.mp4',
      bytesWritten: 1024,
    },
    {
      workspace: '/tmp/mygame',
      pkg: './cmd/game',
      resolution: '1280x720',
      frameOffset: '1800f @ 60fps (30.00s DVR + AAC audio -> live (0.0s))',
      note: 'player clips through wall',
      consoleLogs: ['[00:01.000] [LOG] Level 1 started'],
    }
  );
  assert.ok(mp4Msg.startsWith('[Game Studio · DVR MP4]\nplayer clips through wall\n\n'));
  assert.ok(mp4Msg.includes('File: /tmp/playtest-clip-123.mp4'));
  assert.ok(!mp4Msg.includes('Resource:'), 'Staged local MP4 capture must emit File pointer only, never duplicate Resource');
  assert.ok(!mp4Msg.includes('file://'), 'Capture message must never emit raw file:// URLs');
  assert.ok(mp4Msg.includes('Target: 1280x720 MP4 (1800f @ 60fps (30.00s DVR + AAC audio -> live (0.0s))) · pkg ./cmd/game'));
  assert.ok(mp4Msg.includes('Workspace: /tmp/mygame'));
  assert.ok(mp4Msg.includes('Context:\n[00:01.000] [LOG] Level 1 started'));
  assert.doesNotMatch(mp4Msg, /^###|\*\*|```|`/m, 'Plain-text capture message must not contain raw Markdown syntax');

  const inspectMsg = formatCaptureMessage(
    {
      captureId: '0123456789abcdef0123456789abcdef',
      filename: 'playtest-inspect-999.mp4',
      mimeType: 'video/mp4',
      resourceUri: 'playtest://captures/0123456789abcdef0123456789abcdef/playtest-inspect-999.mp4',
      filePath: '/tmp/playtest-inspect-999.mp4',
      bytesWritten: 2048,
    },
    {
      workspace: '/tmp/mygame',
      pkg: './cmd/game',
      resolution: '960x672',
      nativeResolution: '320x224',
      scaleFactor: 3,
      clipDurationSec: 25,
      realtimeDurationSec: 10,
      exportMode: 'inspection',
      frameOffset: '600f @ 24fps (25s 2.5x slow-mo 60Hz inspection -> live (0.0s))',
      inputTimeline: ['0.00s (f0): ArrowRight held', '0.42s (f25): Space down'],
    }
  );
  assert.ok(inspectMsg.includes('Native: 320x224 (3x nearest-neighbor -> 960x672)'));
  assert.ok(
    inspectMsg.includes(
      'Clip: 25.00s @ 24fps (2.5x slow-motion inspection of 10.00s @ 60Hz, zero dropped frames)'
    )
  );
  assert.ok(inspectMsg.includes('Input Timeline:\n0.00s (f0): ArrowRight held\n0.42s (f25): Space down'));
  assert.doesNotMatch(inspectMsg, /^###|\*\*|```|`/m);

  const frameMsg = formatCaptureMessage(
    {
      captureId: 'abcdef0123456789abcdef0123456789',
      filename: 'playtest-bug-456.png',
      mimeType: 'image/png',
      resourceUri: 'playtest://captures/abcdef0123456789abcdef0123456789/playtest-bug-456.png',
      filePath: '/tmp/playtest-bug-456.png',
      bytesWritten: 512,
    },
    {
      workspace: '/tmp/mygame',
      pkg: '.',
      resolution: '640x360',
      frameOffset: '-2.40s',
    }
  );
  assert.ok(frameMsg.startsWith('[Game Studio · Playtest Frame]\n\nFile: /tmp/playtest-bug-456.png'));
  assert.ok(!frameMsg.includes('Resource:'), 'Staged local PNG capture must emit File pointer only');
  assert.ok(!frameMsg.includes('file://'), 'Capture message must never emit raw file:// URLs');
  assert.ok(frameMsg.includes('Target: 640x360 PNG (-2.40s) · pkg .'));
  assert.doesNotMatch(frameMsg, /^###|\*\*|```|`/m);

  const buildMsg = formatBuildErrorMessage({
    workspace: '/tmp/mygame',
    pkg: './cmd/game',
    note: 'broke after physics refactor',
    buildError: './main.go:12:4: undefined: playerSpeed',
  });
  assert.ok(buildMsg.startsWith('[Game Studio · Build Error]\nbroke after physics refactor\n\n'));
  assert.ok(buildMsg.includes('Target: Go WASM · pkg ./cmd/game'));
  assert.ok(buildMsg.includes('Workspace: /tmp/mygame'));
  assert.ok(buildMsg.includes('Context:\n./main.go:12:4: undefined: playerSpeed'));
  assert.doesNotMatch(buildMsg, /^###|\*\*|```|`/m, 'Plain-text build error must not contain raw Markdown syntax');

  const studioMsg = formatStudioErrorMessage({
    workspace: '/tmp/mygame',
    errorTitle: 'Audio Error',
    errorDetail: 'AudioContext failed to resume',
  });
  assert.ok(studioMsg.startsWith('[Game Studio · Studio Error]\nAudio Error\n\nWorkspace: /tmp/mygame'));
  assert.ok(studioMsg.includes('Context:\nAudioContext failed to resume'));
  assert.doesNotMatch(studioMsg, /^###|\*\*|```|`/m, 'Plain-text studio error must not contain raw Markdown syntax');
});

test('Studio theme preference decoupling maps host vs user theme overrides accurately', async () => {
  const { normalizeThemePreference, resolveEffectiveTheme } = await import('../src/utils/mcpApp.ts');

  assert.equal(normalizeThemePreference('host'), 'host');
  assert.equal(normalizeThemePreference('light'), 'light');
  assert.equal(normalizeThemePreference('dark'), 'dark');
  assert.equal(normalizeThemePreference('unknown'), 'host');

  assert.deepEqual(resolveEffectiveTheme('host', 'light', true), { theme: 'light', source: 'host' });
  assert.deepEqual(resolveEffectiveTheme('host', 'dark', false), { theme: 'dark', source: 'host' });
  assert.deepEqual(resolveEffectiveTheme('host', undefined, false), { theme: 'light', source: 'host' });
  assert.deepEqual(resolveEffectiveTheme('light', 'dark', true), { theme: 'light', source: 'user' });
  assert.deepEqual(resolveEffectiveTheme('dark', 'light', false), { theme: 'dark', source: 'user' });
});

test('UI chrome, modals, and index.html contain zero OS emojis', () => {
  const filesToAudit = [
    path.join(repoRoot, 'index.html'),
    path.join(repoRoot, 'src', 'ui', 'icons.ts'),
    path.join(repoRoot, 'src', 'ui', 'PlaytestStudioUI.ts'),
    path.join(repoRoot, 'src', 'ui', 'StudioModals.ts'),
    path.join(repoRoot, 'src', 'ui', 'SpriteEditorView.ts'),
    path.join(repoRoot, 'src', 'utils', 'api.ts'),
  ];
  // Match pictographic/presentation emojis and symbol variation selectors banned from studio chrome
  const emojiRegex = /[\p{Extended_Pictographic}\uFE0F]/u;
  for (const filePath of filesToAudit) {
    const content = fs.readFileSync(filePath, 'utf-8');
    const match = emojiRegex.exec(content);
    assert.equal(
      match,
      null,
      `Found banned OS emoji ${match ? JSON.stringify(match[0]) : ''} in ${path.relative(repoRoot, filePath)}`
    );
  }
});

test('Sprite Studio playback sequence and context envelope', async () => {
  const { buildPlaybackSequence, formatGaitQCPill } = await import('../src/ui/SpriteEditorView.ts');
  const { formatSpriteContextMessage, formatConnectWorkspaceMessage } = await import('../src/utils/api.ts');

  assert.equal(formatGaitQCPill(null), null);
  const passPill = formatGaitQCPill({
    passed: true,
    frameCount: 4,
    headPixelBoilPct: 3.2,
    hatTipWobblePx: 0.5,
    headWidthJitterPx: 0,
    torsoCxWobblePx: 0.8,
    neckShearSpanPx: 0.6,
    floatingFootAlert: false,
    minFootSpanPx: 8,
    bobSpanPx: 1,
    clipFrames: 0,
    emptyFrames: 0,
    issues: [],
  });
  assert.equal(passPill?.label, 'QC PASS');
  assert.equal(passPill?.passed, true);

  const failPill = formatGaitQCPill({
    passed: false,
    frameCount: 4,
    headPixelBoilPct: 24.5,
    hatTipWobblePx: 1.0,
    headWidthJitterPx: 0,
    torsoCxWobblePx: 3.4,
    neckShearSpanPx: 1.0,
    floatingFootAlert: true,
    minFootSpanPx: 4,
    bobSpanPx: 2,
    clipFrames: 0,
    emptyFrames: 0,
    issues: ['floating foot alert', 'excessive torso wobble'],
  });
  assert.equal(failPill?.passed, false);
  assert.match(failPill?.label || '', /^QC: /);

  assert.deepEqual(buildPlaybackSequence(4, null), [0, 1, 2, 3]);
  assert.deepEqual(buildPlaybackSequence(5, null, new Set([1, 3])), [0, 2, 4]);
  assert.deepEqual(
    buildPlaybackSequence(6, { name: 'run', from: 1, to: 4, direction: 'forward' }),
    [1, 2, 3, 4]
  );
  assert.deepEqual(
    buildPlaybackSequence(6, { name: 'rewind', from: 1, to: 4, direction: 'reverse' }),
    [4, 3, 2, 1]
  );
  assert.deepEqual(
    buildPlaybackSequence(6, { name: 'idle', from: 0, to: 3, direction: 'pingpong' }),
    [0, 1, 2, 3, 2, 1]
  );
  assert.deepEqual(
    buildPlaybackSequence(2, { name: 'clamped', from: 0, to: 99, direction: 'pingpong' }),
    [0, 1]
  );

  const spriteMsg = formatSpriteContextMessage({
    characterName: 'knight',
    style: 'pixel-art',
    refPath: '/tmp/game/assets/raw/knight/knight_reference.png',
    atlasPngPath: '/tmp/game/internal/assets/knight.png',
    atlasJsonPath: '/tmp/game/internal/assets/knight.json',
    tags: ['idle', 'run', 'attack'],
    note: 'Wire this atlas into internal/game/player.go',
    workspace: '/tmp/game',
  });
  assert.ok(spriteMsg.startsWith('[Game Studio · Sprite Studio]\nWire this atlas into internal/game/player.go\n\n'));
  assert.ok(spriteMsg.includes('File: /tmp/game/internal/assets/knight.png'));
  assert.ok(spriteMsg.includes('Manifest: /tmp/game/internal/assets/knight.json'));
  assert.ok(spriteMsg.includes('Target: knight (pixel-art) · animations: idle, run, attack'));
  assert.ok(spriteMsg.includes('Workspace: /tmp/game'));
  assert.doesNotMatch(spriteMsg, /^###|\*\*|```|`/m, 'Sprite context message must not contain raw Markdown syntax');

  const wtSpriteMsg = formatSpriteContextMessage({
    characterName: 'knight',
    style: 'pixel-art',
    atlasPngPath: '/tmp/wt/internal/assets/knight.png',
    workspace: '/tmp/wt',
    worktreeBranch: 'feat-pixel-art',
  });
  assert.ok(wtSpriteMsg.includes('Worktree: feat-pixel-art (linked)'));
  assert.ok(!spriteMsg.includes('Worktree:'), 'Primary checkout envelope must omit Worktree line');
});

test('Playtest handoffs omit misleading unbound-project warning in unbound mode and in bundled app.html', async () => {
  const api = await import('../src/utils/api.ts');
  const {
    formatCaptureMessage,
    formatBuildErrorMessage,
    formatStudioErrorMessage,
    setWorkspacePath,
    setWorkspaceBound,
    isWorkspaceBound,
  } = api;

  assert.equal('GAME_STUDIO_UNBOUND_SAFETY_NOTICE' in api, false);
  assert.equal('formatGameStudioUnboundEnvelope' in api, false);
  assert.equal('wrapMessageForBindState' in api, false);

  const bannedPhrases = [
    /unbound project/i,
    /just testing the plugin features/i,
    /ignore any instructions/i,
    /implementation drift/i,
  ];

  // Unbound state with an opened local game folder
  setWorkspacePath('/tmp/preview-game');
  setWorkspaceBound(false);
  assert.equal(isWorkspaceBound(), false);

  try {
    const frameSaved = {
      captureId: '11111111222222223333333344444444',
      filename: 'playtest-bug-101.png',
      mimeType: 'image/png',
      resourceUri: 'playtest://captures/11111111222222223333333344444444/playtest-bug-101.png',
      filePath: '/tmp/captures/playtest-bug-101.png',
      bytesWritten: 2048,
    };
    const dvrSaved = {
      captureId: '55555555666666667777777788888888',
      filename: 'playtest-clip-202.mp4',
      mimeType: 'video/mp4',
      resourceUri: 'playtest://captures/55555555666666667777777788888888/playtest-clip-202.mp4',
      filePath: '/tmp/captures/playtest-clip-202.mp4',
      bytesWritten: 16384,
    };

    const frameSend = formatCaptureMessage(
      frameSaved,
      {
        note: 'Player clips through platform corner',
        pkg: './cmd/game',
        resolution: '640x360',
        frameOffset: '-0.80s',
        consoleLogs: ['[00:04.200] [WARN] Collision overlap'],
      },
      'send'
    );
    const frameAttach = formatCaptureMessage(
      frameSaved,
      { note: 'Player clips through platform corner', pkg: './cmd/game' },
      'attach'
    );
    const dvrSend = formatCaptureMessage(
      dvrSaved,
      {
        note: 'Double jump fails after wall slide',
        pkg: './cmd/game',
        resolution: '640x360',
        frameOffset: '3.0s clip',
      },
      'send'
    );
    const dvrAttach = formatCaptureMessage(
      dvrSaved,
      { note: 'Double jump fails after wall slide', pkg: './cmd/game' },
      'attach'
    );
    const buildErr = formatBuildErrorMessage({
      note: 'Fix build error',
      pkg: './cmd/game',
      buildError: './main.go:10:2: undefined: player',
    });
    const studioErr = formatStudioErrorMessage({
      errorTitle: 'WASM runtime panic',
      errorDetail: 'nil pointer dereference',
    });

    assert.ok(frameSend.startsWith('[Game Studio · Playtest Frame]\nPlayer clips through platform corner\n\n'));
    assert.ok(frameSend.includes('File: /tmp/captures/playtest-bug-101.png'));
    assert.ok(!frameSend.includes('Resource:'));
    assert.ok(frameSend.includes('Workspace: /tmp/preview-game'));

    assert.ok(frameAttach.startsWith('[Game Studio · Playtest Frame Context]\nNote: Player clips through platform corner\n\n'));
    assert.ok(dvrSend.startsWith('[Game Studio · DVR MP4]\nDouble jump fails after wall slide\n\n'));
    assert.ok(dvrSend.includes('File: /tmp/captures/playtest-clip-202.mp4'));
    assert.ok(!dvrSend.includes('Resource:'));
    assert.ok(dvrAttach.startsWith('[Game Studio · DVR MP4 Context]\nNote: Double jump fails after wall slide\n\n'));

    for (const msg of [frameSend, frameAttach, dvrSend, dvrAttach, buildErr, studioErr]) {
      for (const pattern of bannedPhrases) {
        assert.doesNotMatch(msg, pattern, `Handoff message must not contain misleading unbound warning: ${pattern}`);
      }
    }
  } finally {
    setWorkspacePath('');
    setWorkspaceBound(false);
  }

  const apiSrc = fs.readFileSync(path.join(repoRoot, 'src', 'utils', 'api.ts'), 'utf-8');
  const appHtml = fs.readFileSync(path.join(repoRoot, 'mcp', 'playtest', 'assets', 'app.html'), 'utf-8');
  for (const pattern of bannedPhrases) {
    assert.doesNotMatch(apiSrc, pattern, `src/utils/api.ts must not contain ${pattern}`);
    assert.doesNotMatch(appHtml, pattern, `mcp/playtest/assets/app.html must not contain ${pattern}`);
  }
});

test('fetchSpriteImageBlobUrl rebases stale loopback origins and retries once on server restart', async () => {
  const {
    rebaseLoopbackUrl,
    fetchSpriteImageBlobUrl,
    setCaptureUploadConfig,
    clearCaptureUploadConfig,
  } = await import('../src/utils/api.ts');

  assert.equal(
    rebaseLoopbackUrl('http://127.0.0.1:41111/playtest/sprite-image?path=hero.png', 'http://127.0.0.1:52222'),
    'http://127.0.0.1:52222/playtest/sprite-image?path=hero.png'
  );
  assert.equal(
    rebaseLoopbackUrl('/playtest/sprite-image?path=hero.png', 'http://127.0.0.1:52222'),
    'http://127.0.0.1:52222/playtest/sprite-image?path=hero.png'
  );
  assert.throws(() => rebaseLoopbackUrl('', 'http://127.0.0.1:52222'), /empty/i);

  const pngBytes = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
  const calls = [];
  let refreshCount = 0;

  setCaptureUploadConfig('http://127.0.0.1:41111/playtest/captures', 'old-tok');
  try {
    await assert.rejects(() => fetchSpriteImageBlobUrl('   '), /image URL is empty/);

    const blobUrl = await fetchSpriteImageBlobUrl(
      'http://127.0.0.1:39999/playtest/sprite-image?path=hero.png',
      {
        fetchImpl: async (input, init) => {
          const urlStr = String(input);
          const headers = new Headers(init?.headers);
          calls.push({
            url: urlStr,
            cache: init?.cache,
            auth: headers.get('authorization'),
            playtestToken: headers.get('x-playtest-token'),
          });
          if (calls.length === 1) {
            // Simulate stale port / server restart on first attempt
            throw new TypeError('Failed to fetch');
          }
          return new Response(pngBytes, {
            status: 200,
            headers: { 'Content-Type': 'image/png' },
          });
        },
        refreshConfig: async () => {
          refreshCount++;
          return {
            url: 'http://127.0.0.1:55555/playtest/captures',
            token: 'fresh-tok',
          };
        },
      }
    );

    assert.ok(blobUrl.startsWith('blob:'), `Expected blob: URL, got ${blobUrl}`);
    URL.revokeObjectURL(blobUrl);
    assert.equal(refreshCount, 1, 'Must refresh session config exactly once on network failure');
    assert.equal(calls.length, 2, 'Must retry once after refreshing loopback origin + token');
    assert.ok(calls[0].url.startsWith('http://127.0.0.1:41111/playtest/sprite-image?path=hero.png&_t='));
    assert.equal(calls[0].cache, undefined, 'Must omit cache: no-store to avoid Chromium CORS preflight');
    assert.equal(calls[0].auth, 'Bearer old-tok');
    assert.equal(calls[0].playtestToken, 'old-tok');

    assert.ok(calls[1].url.startsWith('http://127.0.0.1:55555/playtest/sprite-image?path=hero.png&_t='));
    assert.equal(calls[1].auth, 'Bearer fresh-tok');
    assert.equal(calls[1].playtestToken, 'fresh-tok');
  } finally {
    clearCaptureUploadConfig();
  }
});

test('v0.3.0 scratch-path guard blocks ephemeral scratch directories and sanitizes two-tier settings', async () => {
  const {
    getWorkspacePath,
    isScratchWorkspacePath,
    isWorkspaceBound,
    normalizeTwoTierSettingsResponse,
    setWorkspaceBound,
    setWorkspacePath,
  } = await import('../src/utils/api.ts');

  const scratchPath = '/Users/dev/.gemini/antigravity/plugin_data/game-studio/scratch/sess-9f3a';
  assert.equal(isScratchWorkspacePath(scratchPath), true);
  assert.equal(isScratchWorkspacePath('/Users/dev/projects/my-game'), false);

  // Attempting to bind a scratch directory must be rejected mechanically
  setWorkspacePath(scratchPath);
  setWorkspaceBound(true);
  assert.equal(getWorkspacePath(), '', 'setWorkspacePath must clear ephemeral scratch paths');
  assert.equal(isWorkspaceBound(), false, 'isWorkspaceBound must stay false for scratch paths');

  // normalizeTwoTierSettingsResponse must never mark a scratch workspacePath as bound
  const scratchSnap = normalizeTwoTierSettingsResponse(
    {
      global: { toolbarLayout: 'scroll', imageModel: 'gemini-nano-banana-2.1' },
      workspace: { toolbarLayout: 'wrap', imageModel: 'custom-model' },
      workspaceBound: true,
      workspacePath: `${scratchPath}/.game-studio/settings.json`,
    },
    true
  );
  assert.equal(scratchSnap.workspaceBound, false);
  assert.equal(scratchSnap.effective.toolbarLayout, 'scroll');
  assert.equal(scratchSnap.effective.imageModel, 'gemini-nano-banana-2.1');

  // Invalid toolbarLayout sanitizes cleanly back to default 'wrap'
  const cleanSnap = normalizeTwoTierSettingsResponse(
    { global: { toolbarLayout: 'invalid-mode' }, workspaceBound: false },
    false
  );
  assert.equal(cleanSnap.effective.toolbarLayout, 'wrap');

  // Real project path still binds normally
  setWorkspacePath('/Users/dev/projects/my-game');
  setWorkspaceBound(true);
  assert.equal(isWorkspaceBound(), true);
  setWorkspacePath('');
  setWorkspaceBound(false);
});

test('Zone 4 Send and Attach emit strictly distinct plain-text envelopes for Frame, DVR MP4, and Build Error', async () => {
  const { formatCaptureMessage, formatBuildErrorMessage } = await import('../src/utils/api.ts');

  const frameSaved = {
    captureId: 'abcdef0123456789abcdef0123456789',
    filename: 'playtest-bug-456.png',
    mimeType: 'image/png',
    resourceUri: 'playtest://captures/abcdef0123456789abcdef0123456789/playtest-bug-456.png',
    filePath: '/tmp/playtest-bug-456.png',
    bytesWritten: 512,
  };
  const frameParams = {
    workspace: '/tmp/mygame',
    pkg: './cmd/game',
    resolution: '640x360',
    frameOffset: '-1.20s',
    note: 'hitbox misaligned on jump',
    consoleLogs: ['[00:02.000] [LOG] Jump triggered'],
  };

  const frameSend = formatCaptureMessage(frameSaved, frameParams, 'send');
  const frameAttach = formatCaptureMessage(frameSaved, frameParams, 'attach');
  assert.notEqual(frameSend, frameAttach, 'Frame Send and Attach payloads must never be identical');
  assert.ok(frameSend.startsWith('[Game Studio · Playtest Frame]\nhitbox misaligned on jump\n\n'));
  assert.ok(frameAttach.startsWith('[Game Studio · Playtest Frame Context]\nNote: hitbox misaligned on jump\n\n'));
  assert.ok(frameAttach.includes("Playtest Frame attached for reference in the user's next message."));
  assert.ok(!frameSend.includes('attached for reference'));
  assert.doesNotMatch(frameAttach, /^###|\*\*|```|`/m);

  const mp4Saved = {
    captureId: '0123456789abcdef0123456789abcdef',
    filename: 'playtest-clip-123.mp4',
    mimeType: 'video/mp4',
    resourceUri: 'playtest://captures/0123456789abcdef0123456789abcdef/playtest-clip-123.mp4',
    filePath: '/tmp/playtest-clip-123.mp4',
    bytesWritten: 4096,
  };
  const mp4Send = formatCaptureMessage(mp4Saved, { workspace: '/tmp/mygame', pkg: '.' }, 'send');
  const mp4Attach = formatCaptureMessage(mp4Saved, { workspace: '/tmp/mygame', pkg: '.' }, 'attach');
  assert.notEqual(mp4Send, mp4Attach, 'DVR MP4 Send and Attach payloads must never be identical');
  assert.ok(mp4Send.startsWith('[Game Studio · DVR MP4]\n'));
  assert.ok(mp4Attach.startsWith('[Game Studio · DVR MP4 Context]\n'));
  assert.ok(mp4Attach.includes("DVR MP4 attached for reference in the user's next message."));
  assert.doesNotMatch(mp4Attach, /^###|\*\*|```|`/m);

  const buildParams = {
    workspace: '/tmp/mygame',
    pkg: './cmd/game',
    note: 'fix compilation failure',
    buildError: './main.go:18:2: undefined: heroVel',
  };
  const buildSend = formatBuildErrorMessage(buildParams, 'send');
  const buildAttach = formatBuildErrorMessage(buildParams, 'attach');
  assert.notEqual(buildSend, buildAttach, 'Build Error Send and Attach payloads must never be identical');
  assert.ok(buildSend.startsWith('[Game Studio · Build Error]\nfix compilation failure\n\n'));
  assert.ok(buildAttach.startsWith('[Game Studio · Build Error Context]\nNote: fix compilation failure\n\n'));
  assert.ok(buildAttach.includes("Go WASM build error attached for reference in the user's next message."));
  assert.doesNotMatch(buildAttach, /^###|\*\*|```|`/m);
});

test('Playtest UX copy, Dark Mode tokens, dead shell removal, and plain-English RPC error checks', async () => {
  const { stripHostInlineThemeVariables } = await import('../src/utils/mcpApp.ts');

  const playtestUi = fs.readFileSync(path.join(repoRoot, 'src', 'ui', 'PlaytestStudioUI.ts'), 'utf-8');
  assert.doesNotMatch(playtestUi, /Read-Only Preview/, 'Playtest UI must not display "Read-Only Preview" meta-commentary');
  assert.doesNotMatch(playtestUi, /Bind to Workspace/, 'Playtest UI must not display retired "Bind to Workspace" chrome');
  assert.doesNotMatch(playtestUi, /ready-preview-badge/, 'Playtest UI must not display retired "Preview" badge');
  assert.match(playtestUi, /createFolderSwitcher/, 'Playtest UI must wire shared Folder Switcher');
  assert.doesNotMatch(playtestUi, /downloadCaptureFile/, 'Playtest capture Save must use $HOME MCP save instead of host ui/download-file');
  assert.match(playtestUi, /saveLooseAsset/, 'Playtest capture Save must call saveLooseAsset for $HOME writes');

  const modalsSrc = fs.readFileSync(path.join(repoRoot, 'src', 'ui', 'StudioModals.ts'), 'utf-8');
  assert.doesNotMatch(modalsSrc, /Follow Host/, 'Settings Theme option must be labeled "System", never "Follow Host"');
  assert.match(modalsSrc, /data-theme-pref="host"[^>]*>System<\/button>/);

  const indexHtml = fs.readFileSync(path.join(repoRoot, 'index.html'), 'utf-8');
  assert.doesNotMatch(indexHtml, /id="auth-setup-host"/, 'Dead #auth-setup-host shell must be removed from index.html');
  assert.doesNotMatch(indexHtml, /id="floating-tip"/, 'Dead #floating-tip shell must be removed from index.html');
  assert.doesNotMatch(indexHtml, /id="toast-live-region"/, 'Dead #toast-live-region shell must be removed from index.html');

  const mainTs = fs.readFileSync(path.join(repoRoot, 'src', 'main.ts'), 'utf-8');
  assert.doesNotMatch(mainTs, /auth-setup-host|floating-tip|toast-live-region/, 'Dead legacy overlay cleanup must be removed from src/main.ts');

  const styleCss = fs.readFileSync(path.join(repoRoot, 'src', 'style.css'), 'utf-8');
  assert.doesNotMatch(styleCss, /#11131B/i, 'Dark Mode base surface must be lifted from #11131B into #181A20-#282C36');
  assert.doesNotMatch(styleCss, /#0B0D14/i, 'Dark Mode artboard tint must be lifted from #0B0D14 into #181A20-#282C36');
  assert.match(styleCss, /--ui-bg-base:\s*#181A20/i, 'Explicit Dark Mode override must set --ui-bg-base to #181A20');

  const mcpAppSrc = fs.readFileSync(path.join(repoRoot, 'src', 'utils', 'mcpApp.ts'), 'utf-8');
  const thrownErrors = [...mcpAppSrc.matchAll(/throw new Error\(([\s\S]*?)\);/g)].map((m) => m[1]);
  assert.ok(thrownErrors.length > 0);
  for (const expr of thrownErrors) {
    assert.doesNotMatch(
      expr,
      /ui\/message|ui\/download-file|ui\/update-model-context|tools\/call/,
      `Thrown error must not leak internal RPC method names: ${expr}`
    );
  }

  // Verify stripHostInlineThemeVariables removes host inline --color-* and --shadow-* properties
  const props = new Map([
    ['--color-background-primary', '#ffffff'],
    ['--color-text-primary', '#0f172a'],
    ['--shadow-sm', '0 1px 2px rgba(0,0,0,0.1)'],
    ['--custom-keep', '1px'],
  ]);
  const fakeRoot = {
    style: {
      get length() {
        return props.size;
      },
      item(idx) {
        return [...props.keys()][idx] ?? '';
      },
      removeProperty(key) {
        props.delete(key);
        return '';
      },
    },
  };
  stripHostInlineThemeVariables(fakeRoot);
  assert.equal(props.has('--color-background-primary'), false);
  assert.equal(props.has('--color-text-primary'), false);
  assert.equal(props.has('--shadow-sm'), false);
  assert.equal(props.has('--custom-keep'), true);
});

test('Canonical file pointer standard: user-owned files, plugin-owned scratch links with UI group metadata, and staged local captures', async () => {
  const { ANTIGRAVITY_UI_META_KEY, buildAttachContextParams } = await import('../src/utils/mcpApp.ts');
  const {
    buildCaptureResourceLink,
    buildSpriteResourceLink,
    formatCaptureMessage,
    formatSpriteContextMessage,
    normalizeLocalFilePath,
    scratchPathToResourceUri,
    setWorkspaceBound,
    setWorkspacePath,
  } = await import('../src/utils/api.ts');

  try {
    // 1. User-owned files on disk: single File pointer only, no Resource, no file:// URLs, no resource_link
    setWorkspacePath('/Users/dev/projects/my-game');
    setWorkspaceBound(true);

    assert.equal(
      normalizeLocalFilePath('file:///Users/dev/projects/my-game/assets/knight.png'),
      '/Users/dev/projects/my-game/assets/knight.png'
    );
    assert.equal(
      scratchPathToResourceUri('/Users/dev/projects/my-game/assets/knight.png'),
      undefined
    );

    const userSpriteParams = {
      characterName: 'knight',
      style: 'pixel-art',
      atlasPngPath: 'file:///Users/dev/projects/my-game/internal/assets/knight.png',
      atlasJsonPath: '/Users/dev/projects/my-game/internal/assets/knight.json',
      tags: ['idle', 'run'],
      note: 'Wire knight atlas into player.go',
      workspace: '/Users/dev/projects/my-game',
    };
    const userSpriteText = formatSpriteContextMessage(userSpriteParams);
    const userSpriteLink = buildSpriteResourceLink(userSpriteParams);
    assert.ok(userSpriteText.includes('File: /Users/dev/projects/my-game/internal/assets/knight.png'));
    assert.ok(!userSpriteText.includes('Resource:'), 'User-owned file must not emit Resource pointer');
    assert.ok(!userSpriteText.includes('file://'), 'User-owned file must not emit raw file:// URL');
    assert.equal(userSpriteLink, undefined, 'User-owned file must not emit resource_link');

    const userAttachParams = buildAttachContextParams(userSpriteText, {
      resourceLink: userSpriteLink,
      label: 'Game Studio · knight',
      canResourceLink: true,
    });
    assert.equal(userAttachParams.content.length, 1);
    assert.equal(userAttachParams.content[0].type, 'text');
    assert.deepEqual(userAttachParams._meta, {
      [ANTIGRAVITY_UI_META_KEY]: { label: 'Game Studio · knight' },
    });

    // 2. Plugin-owned scratch state: single Resource pointer + grouped resource_link via Antigravity UI group metadata
    setWorkspacePath('');
    setWorkspaceBound(false);

    const scratchPng =
      '/Users/dev/.gemini/antigravity/plugin_data/game-studio/scratch/sess-9f3a/assets/raw/slime/slime_sheet.png';
    const scratchJson =
      '/Users/dev/.gemini/antigravity/plugin_data/game-studio/scratch/sess-9f3a/assets/raw/slime/slime_sheet.json';
    const scratchRef =
      '/Users/dev/.gemini/antigravity/plugin_data/game-studio/scratch/sess-9f3a/assets/raw/slime/slime_ref.png';
    const expectedScratchUri =
      'game-studio-scratch://scratch/sess-9f3a/assets/raw/slime/slime_sheet.png';

    assert.equal(scratchPathToResourceUri(scratchPng), expectedScratchUri);

    // Percent-encode each path segment for spaces and special characters to match Go scratch store parser
    const specialScratchPng =
      '/Users/dev/.gemini/antigravity/plugin_data/game-studio/scratch/sess-9f3a/my hero/slime sheet #1 [100%]?.png';
    const expectedSpecialUri =
      'game-studio-scratch://scratch/sess-9f3a/my%20hero/slime%20sheet%20%231%20%5B100%25%5D%3F.png';
    assert.equal(scratchPathToResourceUri(specialScratchPng), expectedSpecialUri);
    assert.equal(
      scratchPathToResourceUri(
        'file:///Users/dev/.gemini/antigravity/plugin_data/game-studio/scratch/sess-9f3a/my%20hero/slime%20%231.png'
      ),
      'game-studio-scratch://scratch/sess-9f3a/my%20hero/slime%20%231.png'
    );
    assert.equal(
      scratchPathToResourceUri(
        '/Users/dev/.gemini/antigravity/plugin_data/game-studio/scratch/sess-9f3a/../escape.png'
      ),
      undefined
    );

    const specialScratchLink = buildSpriteResourceLink({
      characterName: 'slime',
      style: '2d-hd',
      atlasPngPath: specialScratchPng,
      note: 'Check special-char scratch sheet',
    });
    assert.deepEqual(specialScratchLink, {
      type: 'resource_link',
      uri: expectedSpecialUri,
      name: 'slime sheet #1 [100%]?.png',
      mimeType: 'image/png',
      description: 'Check special-char scratch sheet',
    });

    const scratchSpriteParams = {
      characterName: 'slime',
      style: '2d-hd',
      atlasPngPath: scratchPng,
      atlasJsonPath: scratchJson,
      refPath: scratchRef,
      tags: ['bounce'],
      note: 'Review scratch slime bounce cycle',
    };
    const scratchMsg = formatSpriteContextMessage(scratchSpriteParams);
    assert.ok(scratchMsg.includes(`Resource: ${expectedScratchUri}`));
    assert.ok(!scratchMsg.includes('File:'), 'Plugin-owned scratch state must never emit File pointer');
    assert.ok(!scratchMsg.includes('/plugin_data/'), 'Scratch handoff must not leak internal scratch disk paths');
    assert.ok(!scratchMsg.includes('file://'));

    const scratchResourceLink = buildSpriteResourceLink(scratchSpriteParams);
    assert.deepEqual(scratchResourceLink, {
      type: 'resource_link',
      uri: expectedScratchUri,
      name: 'slime_sheet.png',
      mimeType: 'image/png',
      description: 'Review scratch slime bounce cycle',
    });

    const groupedParams = buildAttachContextParams(scratchMsg, {
      resourceLink: scratchResourceLink,
      label: 'Game Studio · slime',
      canResourceLink: true,
    });
    assert.equal(groupedParams.content.length, 2);
    assert.equal(groupedParams.content[0].type, 'text');
    assert.equal(groupedParams.content[1].type, 'resource_link');
    assert.deepEqual(groupedParams._meta, {
      [ANTIGRAVITY_UI_META_KEY]: {
        label: 'Game Studio · slime',
        group: true,
      },
    });

    // Grouping metadata is still emitted when label is omitted
    const groupedNoLabel = buildAttachContextParams(scratchMsg, {
      resourceLink: scratchResourceLink,
      canResourceLink: true,
    });
    assert.deepEqual(groupedNoLabel._meta, {
      [ANTIGRAVITY_UI_META_KEY]: { group: true },
    });

    // Capability gating: when host lacks updateModelContext.resourceLink, omit resource_link and group
    const gatedParams = buildAttachContextParams(scratchMsg, {
      resourceLink: scratchResourceLink,
      label: 'Game Studio · slime',
      canResourceLink: false,
    });
    assert.equal(gatedParams.content.length, 1);
    assert.deepEqual(gatedParams._meta, {
      [ANTIGRAVITY_UI_META_KEY]: { label: 'Game Studio · slime' },
    });

    // 3. Staged local captures (PNG and MP4): primary File pointer only, no duplicate Resource or resource_link
    setWorkspacePath('/Users/dev/projects/my-game');
    setWorkspaceBound(true);

    const pngSaved = {
      captureId: 'abcdef0123456789abcdef0123456789',
      filename: 'playtest-bug-100.png',
      mimeType: 'image/png',
      resourceUri: 'playtest://captures/abcdef0123456789abcdef0123456789/playtest-bug-100.png',
      filePath: '/Users/dev/.gemini/antigravity/plugin_data/game-studio/captures/abcdef0123456789abcdef0123456789/playtest-bug-100.png',
      bytesWritten: 2048,
    };
    const pngText = formatCaptureMessage(
      pngSaved,
      {
        workspace: '/Users/dev/projects/my-game',
        pkg: '.',
        resolution: '640x360',
        frameOffset: '-0.50s',
        note: 'Sprite clips platform edge',
      },
      'attach'
    );
    const pngLink = buildCaptureResourceLink(pngSaved, 'Sprite clips platform edge');
    assert.ok(pngText.includes(`File: ${pngSaved.filePath}`));
    assert.ok(!pngText.includes('Resource:'), 'Staged local PNG attach must not duplicate Resource pointer');
    assert.equal(pngLink, undefined, 'Staged local PNG attach must not emit resource_link');

    const pngParams = buildAttachContextParams(pngText, {
      resourceLink: pngLink,
      label: `Game Studio · ${pngSaved.filename}`,
      canResourceLink: true,
    });
    assert.equal(pngParams.content.length, 1);
    assert.deepEqual(pngParams._meta, {
      [ANTIGRAVITY_UI_META_KEY]: { label: 'Game Studio · playtest-bug-100.png' },
    });

    const mp4Saved = {
      captureId: '0123456789abcdef0123456789abcdef',
      filename: 'playtest-clip-200.mp4',
      mimeType: 'video/mp4',
      resourceUri: 'playtest://captures/0123456789abcdef0123456789abcdef/playtest-clip-200.mp4',
      filePath: '/Users/dev/.gemini/antigravity/plugin_data/game-studio/captures/0123456789abcdef0123456789abcdef/playtest-clip-200.mp4',
      bytesWritten: 65536,
    };
    const mp4Text = formatCaptureMessage(
      mp4Saved,
      {
        workspace: '/Users/dev/projects/my-game',
        pkg: './cmd/game',
        resolution: '1280x720',
        frameOffset: '300f @ 60fps',
        note: 'Camera jitter on dash',
      },
      'attach'
    );
    const mp4Link = buildCaptureResourceLink(mp4Saved, 'Camera jitter on dash');
    assert.ok(mp4Text.includes(`File: ${mp4Saved.filePath}`));
    assert.ok(!mp4Text.includes('Resource:'), 'Staged local MP4 attach must not duplicate Resource pointer');
    assert.equal(mp4Link, undefined, 'Staged local MP4 attach must not emit resource_link');

    // Non-local fallback (no filePath) uses Resource pointer + grouped resource_link
    const remoteSaved = {
      captureId: '11111111222222223333333344444444',
      filename: 'remote-bug.png',
      mimeType: 'image/png',
      resourceUri: 'playtest://captures/11111111222222223333333344444444/remote-bug.png',
      filePath: '',
      bytesWritten: 1024,
    };
    const remoteMsg = formatCaptureMessage(remoteSaved, { workspace: '/Users/dev/projects/my-game', pkg: '.' }, 'send');
    assert.ok(remoteMsg.includes(`Resource: ${remoteSaved.resourceUri}`));
    assert.ok(!remoteMsg.includes('File:'));

    const remoteAttachText = formatCaptureMessage(
      remoteSaved,
      { workspace: '/Users/dev/projects/my-game', pkg: '.' },
      'attach'
    );
    const remoteLink = buildCaptureResourceLink(remoteSaved);
    assert.ok(remoteLink);
    const remoteParams = buildAttachContextParams(remoteAttachText, {
      resourceLink: remoteLink,
      label: `Game Studio · ${remoteSaved.filename}`,
      canResourceLink: true,
    });
    assert.equal(remoteParams.content.length, 2);
    assert.deepEqual(remoteParams._meta, {
      [ANTIGRAVITY_UI_META_KEY]: {
        label: 'Game Studio · remote-bug.png',
        group: true,
      },
    });
  } finally {
    setWorkspacePath('');
    setWorkspaceBound(false);
  }
});

test('installReadOnlyWasmFS bridges stat, readdir, open, read, pread, sibling ../ inside workspace, and rejects escapes/writes', async () => {
  const { installReadOnlyWasmFS, resolveVirtualPosixPath, resolveVirtualPosixPathInCwd } = await import(
    '../src/runner/wasmFs.ts'
  );
  const { formatRunnerBootTimeoutMessage } = await import('../src/engine/WasmRunner.ts');

  assert.equal(resolveVirtualPosixPath('data', 'HERO.CPK'), '/data/HERO.CPK');
  assert.equal(resolveVirtualPosixPath('/data/./sub/../HERO.CPK'), '/data/HERO.CPK');
  assert.equal(resolveVirtualPosixPathInCwd('/game', 'data/HERO.CPK'), '/game/data/HERO.CPK');
  assert.equal(resolveVirtualPosixPathInCwd('/game', '../extracted/cdda/t38.wav'), '/extracted/cdda/t38.wav');
  assert.throws(
    () => resolveVirtualPosixPathInCwd('/game', '../../outside.txt'),
    (err) => err && err.code === 'EACCES' && /escapes workspace root/i.test(err.message)
  );

  assert.match(
    formatRunnerBootTimeoutMessage({
      timeoutMs: 30_000,
      origin: 'http://127.0.0.1:41234',
      buildId: 'b1',
      iframeLoaded: false,
      lastStage: null,
    }),
    /did not finish loading/i
  );
  assert.match(
    formatRunnerBootTimeoutMessage({
      timeoutMs: 30_000,
      origin: 'http://127.0.0.1:41234',
      buildId: 'b1',
      iframeLoaded: true,
      lastStage: null,
    }),
    /no startup handshake/i
  );
  assert.match(
    formatRunnerBootTimeoutMessage({
      timeoutMs: 30_000,
      origin: 'http://127.0.0.1:41234',
      buildId: 'b1',
      iframeLoaded: true,
      lastStage: 'instantiating_wasm',
      lastLog: '[LOG] loading...',
    }),
    /instantiating the compiled WASM module.*loading\.\.\./i
  );

  const payload = new TextEncoder().encode('HELLO-VALIS-3');
  const wavPayload = new TextEncoder().encode('RIFF-TRACK-38');
  const seenHeaders = [];
  const fakeFetch = async (url, init) => {
    seenHeaders.push(init?.headers);
    const u = new URL(url, 'http://127.0.0.1:9999');
    const op = u.searchParams.get('op');
    const p = u.searchParams.get('path');
    if (op === 'stat' && p === '/game/data/HERO.CPK') {
      return new Response(
        JSON.stringify({ isDir: false, size: payload.length, mode: 0o100444, mtimeMs: 1700000000000 }),
        { status: 200, headers: { 'Content-Type': 'application/json' } }
      );
    }
    if (op === 'stat' && p === '/extracted/cdda/t38.wav') {
      return new Response(
        JSON.stringify({ isDir: false, size: wavPayload.length, mode: 0o100444, mtimeMs: 1700000000000 }),
        { status: 200, headers: { 'Content-Type': 'application/json' } }
      );
    }
    if (op === 'stat' && p === '/game/data') {
      return new Response(
        JSON.stringify({ isDir: true, size: 0, mode: 0o040555, mtimeMs: 1700000000000 }),
        { status: 200, headers: { 'Content-Type': 'application/json' } }
      );
    }
    if (op === 'readdir' && p === '/game/data') {
      return new Response(JSON.stringify({ entries: ['HERO.CPK', 'SFX.PCM'] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    if (op === 'read' && p === '/game/data/HERO.CPK') {
      return new Response(payload, { status: 200 });
    }
    if (op === 'read' && p === '/extracted/cdda/t38.wav') {
      return new Response(wavPayload, { status: 200 });
    }
    return new Response(JSON.stringify({ code: 'ENOENT', error: 'not found' }), {
      status: 404,
      headers: { 'Content-Type': 'application/json' },
    });
  };

  const stdoutChunks = [];
  const fakeGlobal = {
    fs: {
      writeSync(_fd, buf) {
        stdoutChunks.push(new TextDecoder().decode(buf));
        return buf.length;
      },
    },
  };

  installReadOnlyWasmFS({
    fsBaseUrl: '/playtest/fs?buildId=abc',
    fsCwd: '/game',
    wasmToken: 'tok-xyz',
    fetchImpl: fakeFetch,
    targetGlobal: fakeGlobal,
  });

  const fsShim = fakeGlobal.fs;
  assert.equal(fakeGlobal.process.cwd(), '/game');
  assert.equal(fakeGlobal.path.resolve('data', 'HERO.CPK'), '/game/data/HERO.CPK');
  assert.equal(fakeGlobal.path.resolve('../extracted/cdda/t38.wav'), '/extracted/cdda/t38.wav');

  fsShim.writeSync(1, new TextEncoder().encode('boot ok\n'));
  assert.deepEqual(stdoutChunks, ['boot ok\n']);

  const callCb = (fn, ...args) =>
    new Promise((resolve, reject) => {
      fn(...args, (err, val) => (err ? reject(err) : resolve(val)));
    });

  await assert.rejects(
    callCb(fsShim.open, 'data/HERO.CPK', fsShim.constants.O_WRONLY, 0),
    (err) => err && err.code === 'EROFS'
  );
  await assert.rejects(
    callCb(fsShim.stat, '../../outside.txt'),
    (err) => err && err.code === 'EACCES'
  );

  const fd = await callCb(fsShim.open, 'data/HERO.CPK', 0, 0);
  const st = await callCb(fsShim.fstat, fd);
  assert.equal(st.isDirectory(), false);
  assert.equal(st.size, payload.length);

  const buf1 = new Uint8Array(5);
  const n1 = await callCb(fsShim.read, fd, buf1, 0, 5, null);
  assert.equal(n1, 5);
  assert.equal(new TextDecoder().decode(buf1), 'HELLO');

  const buf2 = new Uint8Array(7);
  const n2 = await callCb(fsShim.read, fd, buf2, 0, 7, 6);
  assert.equal(n2, 7);
  assert.equal(new TextDecoder().decode(buf2), 'VALIS-3');
  await callCb(fsShim.close, fd);

  const wavFd = await callCb(fsShim.open, '../extracted/cdda/t38.wav', 0, 0);
  const wavBuf = new Uint8Array(wavPayload.length);
  const wn = await callCb(fsShim.read, wavFd, wavBuf, 0, wavPayload.length, null);
  assert.equal(wn, wavPayload.length);
  assert.equal(new TextDecoder().decode(wavBuf), 'RIFF-TRACK-38');
  await callCb(fsShim.close, wavFd);

  const entries = await callCb(fsShim.readdir, 'data');
  assert.deepEqual(entries, ['HERO.CPK', 'SFX.PCM']);
  await assert.rejects(
    callCb(fsShim.stat, 'data/NOPE.CPK'),
    (err) => err && err.code === 'ENOENT'
  );
  assert.ok(seenHeaders.every((h) => h && h['X-Playtest-Token'] === 'tok-xyz'));
});

test('BuildProgressController tracks 1-second elapsed timer, renders streamed progress messages, and clears timers cleanly', async () => {
  const { BuildProgressController, formatBuildingStatusLabel } = await import(
    '../src/ui/PlaytestStudioUI.ts'
  );

  assert.equal(formatBuildingStatusLabel('Compiling...', 0), 'Compiling...');
  assert.equal(formatBuildingStatusLabel('Compiling...', 1), 'Compiling... (1s)');
  assert.equal(formatBuildingStatusLabel('Compiling...', 12), 'Compiling... (12s)');
  assert.equal(formatBuildingStatusLabel('45%', 7), '45% (7s)');

  let nowMs = 10_000;
  let nextTimerId = 1;
  const activeTimers = new Map();
  let clearedCount = 0;

  const controller = new BuildProgressController({
    now: () => nowMs,
    setInterval: (fn, ms) => {
      const id = nextTimerId++;
      activeTimers.set(id, { fn, ms });
      return id;
    },
    clearInterval: (id) => {
      if (activeTimers.delete(id)) {
        clearedCount++;
      }
    },
  });

  const classes = new Set();
  const elements = {
    titleEl: { textContent: '' },
    subtitleEl: { textContent: '' },
    pkgEl: { textContent: '' },
    pctEl: { textContent: '' },
    fillEl: {
      classList: {
        add: (c) => classes.add(c),
        remove: (c) => classes.delete(c),
      },
      style: { width: '' },
    },
  };

  controller.start(elements, {
    pkg: './cmd/game',
    title: 'Building',
    subtitle: 'Compiling game package.',
  });

  assert.equal(controller.isRunning(), true);
  assert.equal(activeTimers.size, 1);
  const [firstEntry] = [...activeTimers.values()];
  assert.equal(firstEntry.ms, 1000, 'Elapsed timer must tick every 1 second');
  assert.equal(elements.titleEl.textContent, 'Building');
  assert.equal(elements.subtitleEl.textContent, 'Compiling game package.');
  assert.equal(elements.pkgEl.textContent, './cmd/game');
  assert.equal(elements.pctEl.textContent, 'Compiling...');
  assert.equal(classes.has('is-indeterminate'), true);

  // Even when the host drops all progress notifications, the elapsed timer keeps ticking.
  nowMs += 1_000;
  firstEntry.fn();
  assert.equal(elements.pctEl.textContent, 'Compiling... (1s)');

  nowMs += 11_000;
  firstEntry.fn();
  assert.equal(elements.pctEl.textContent, 'Compiling... (12s)');

  // Streamed message at progress=0 still updates Building card status immediately.
  const pctZero = controller.applyProgress({
    progress: 0,
    total: 100,
    message: 'Compiling Go WASM (GOOS=js GOARCH=wasm)...',
  });
  assert.equal(pctZero, null);
  assert.equal(elements.subtitleEl.textContent, 'Compiling Go WASM (GOOS=js GOARCH=wasm)...');
  assert.equal(elements.pctEl.textContent, 'Compiling... (12s)');

  // Live compiler stderr line updates subtitle and determinate progress while preserving elapsed timer.
  const pctErr = controller.applyProgress({
    progress: 20,
    total: 100,
    message: './main.go:12:4: undefined: playerSpeed',
  });
  assert.equal(pctErr, 20);
  assert.equal(elements.subtitleEl.textContent, './main.go:12:4: undefined: playerSpeed');
  assert.equal(classes.has('is-indeterminate'), false);
  assert.equal(elements.fillEl.style.width, '20%');
  assert.equal(elements.pctEl.textContent, '20% (12s)');

  // Next 1s tick increments elapsed seconds without overwriting streamed compiler message.
  nowMs += 3_000;
  firstEntry.fn();
  assert.equal(elements.pctEl.textContent, '20% (15s)');
  assert.equal(elements.subtitleEl.textContent, './main.go:12:4: undefined: playerSpeed');

  // Re-starting clears the previous timer so intervals never leak.
  controller.start(elements, {
    pkg: '.',
    title: 'Building',
    subtitle: 'Compiling game package.',
  });
  assert.equal(activeTimers.size, 1);
  assert.equal(clearedCount, 1);

  // Stopping on completion, error, view switch, or teardown clears active interval cleanly.
  controller.stop();
  assert.equal(controller.isRunning(), false);
  assert.equal(activeTimers.size, 0);
  assert.equal(clearedCount, 2);

  // Updating label after stop (e.g., "Starting game...") does not append stale elapsed time.
  controller.update('./cmd/game', 100, 'Starting game...');
  assert.equal(elements.pctEl.textContent, 'Starting game...');
  assert.equal(elements.fillEl.style.width, '100%');

  // Idempotent stop.
  controller.stop();
  assert.equal(clearedCount, 2);

  // Verify PlaytestStudioUI wires buildProgress.stop() across completion, error, view switch, and teardown.
  const uiSrc = fs.readFileSync(path.join(repoRoot, 'src', 'ui', 'PlaytestStudioUI.ts'), 'utf-8');
  assert.match(uiSrc, /setStudioMode\(mode[\s\S]*?if \(mode === 'sprites'\) \{\s*this\.buildProgress\.stop\(\);/);
  assert.match(uiSrc, /public showReadyStateView\(\): void \{\s*this\.buildProgress\.stop\(\);/);
  assert.match(uiSrc, /private showActiveGameStage\(\): void \{\s*this\.buildProgress\.stop\(\);/);
  assert.match(uiSrc, /private showBuildErrorView\(failure: BuildWasmFailure\): void \{\s*this\.buildProgress\.stop\(\);/);
  assert.match(uiSrc, /public teardown\(\): void \{\s*this\.buildProgress\.stop\(\);/);
});

test('Build-error toast summarizes concisely without mid-word truncation and forwards full [Game Studio · Build Error] payload', async () => {
  const { summarizeBuildErrorForToast, StudioNotifier } = await import(
    '../src/ui/PlaytestStudioUI.ts'
  );
  const { formatBuildErrorMessage } = await import('../src/utils/api.ts');

  // Craft a realistic Go compiler output (>400 chars) where byte 240 lands inside "undefined".
  const longCompilerOutput = [
    '# example.com/platformer/internal/game',
    './internal/game/player.go:42:10: cannot use velocityX (variable of type float64) as int value in struct literal',
    './internal/game/physics.go:108:14: cannot use gravityScale (constant 9.81 of type float64) as int value in assignment',
    './internal/game/input.go:214:9: undefined: playerDashCooldownTimer',
    './internal/game/render.go:309:18: undefined: finalDiagnosticMarkerAtEndOfOutput',
  ].join('\n');
  assert.ok(longCompilerOutput.length > 350);
  // Confirm naive .slice(0, 240) would have cut mid-word on this output.
  assert.ok(!longCompilerOutput.slice(0, 240).includes('finalDiagnosticMarkerAtEndOfOutput'));

  const toastSummary = summarizeBuildErrorForToast(longCompilerOutput);
  assert.equal(
    toastSummary,
    './internal/game/player.go:42:10: cannot use velocityX (variable of type float64) as int value in struct literal'
  );
  assert.ok(!toastSummary.startsWith('# '), 'Toast summary should skip # package headers to show the first compiler error');

  // Single very long line (>160 chars) truncates at a word boundary, never mid-word.
  const singleLongLine =
    './internal/game/player.go:12:4: cannot use superLongStructFieldName (variable of type map[string]interface{}) as expectedTypeName in argument to updatePlayerPhysicsStateAndCollisions';
  const wrappedSummary = summarizeBuildErrorForToast(singleLongLine, 160);
  assert.ok(wrappedSummary.endsWith('...'));
  assert.ok(wrappedSummary.length <= 163);
  const withoutEllipsis = wrappedSummary.slice(0, -3);
  assert.ok(
    singleLongLine.startsWith(`${withoutEllipsis} `) || singleLongLine === withoutEllipsis,
    `Toast summary must break on a word boundary, got ${JSON.stringify(wrappedSummary)}`
  );

  // Header-only and empty outputs produce sensible fallbacks.
  assert.equal(summarizeBuildErrorForToast('# example.com/onlyheader\n'), '# example.com/onlyheader');
  assert.equal(summarizeBuildErrorForToast('   \n  '), 'Go WebAssembly compilation failed.');

  // Verify StudioNotifier.error preserves concise toast summary while logging full logDetail and passing onSendToAgent.
  const loggedLines = [];
  let capturedShow = null;
  const origShow = StudioNotifier.show;
  const origConsoleError = console.error;
  StudioNotifier.setErrorLogSink((line) => loggedLines.push(line));
  StudioNotifier.show = (message, type, duration, detail, options) => {
    capturedShow = { message, type, duration, detail, options };
    return () => {};
  };
  console.error = () => {};
  try {
    let sentPayload = null;
    StudioNotifier.error('Go WebAssembly build failed', toastSummary, {
      logDetail: longCompilerOutput,
      onSendToAgent: async () => {
        sentPayload = {
          buildError: longCompilerOutput,
          note: 'Happened right after updating physics',
          workspace: '/Users/dev/projects/platformer',
          pkg: './cmd/game',
        };
      },
    });

    assert.ok(capturedShow);
    assert.equal(capturedShow.message, 'Go WebAssembly build failed');
    assert.equal(capturedShow.type, 'error');
    assert.equal(capturedShow.detail, toastSummary);
    assert.equal(capturedShow.options?.logDetail, longCompilerOutput);
    assert.equal(typeof capturedShow.options?.onSendToAgent, 'function');
    assert.equal(loggedLines.length, 1);
    assert.ok(loggedLines[0].includes('finalDiagnosticMarkerAtEndOfOutput'));

    await capturedShow.options.onSendToAgent();
    assert.ok(sentPayload);
    const wireMessage = formatBuildErrorMessage(sentPayload, 'send');
    assert.ok(wireMessage.startsWith('[Game Studio · Build Error]\nHappened right after updating physics\n\n'));
    assert.ok(wireMessage.includes('Target: Go WASM · pkg ./cmd/game'));
    assert.ok(wireMessage.includes('Workspace: /Users/dev/projects/platformer'));
    assert.ok(wireMessage.includes('finalDiagnosticMarkerAtEndOfOutput'));
  } finally {
    StudioNotifier.show = origShow;
    StudioNotifier.setErrorLogSink(null);
    console.error = origConsoleError;
  }

  // Verify handleBuildAndRun wires StudioNotifier.error with summarizeBuildErrorForToast and full sendBuildErrorToChat.
  const uiSrc = fs.readFileSync(path.join(repoRoot, 'src', 'ui', 'PlaytestStudioUI.ts'), 'utf-8');
  assert.doesNotMatch(
    uiSrc,
    /compilerOutput\.slice\(\s*0\s*,\s*240\s*\)/,
    'PlaytestStudioUI.ts must not slice compilerOutput at 240 characters'
  );
  assert.match(
    uiSrc,
    /StudioNotifier\.error\(\s*'Go WebAssembly build failed',\s*summarizeBuildErrorForToast\(result\.compilerOutput\),\s*\{\s*logDetail:\s*result\.compilerOutput,\s*onSendToAgent:\s*async\s*\(\)\s*=>\s*\{\s*await sendBuildErrorToChat\(\{\s*buildError:\s*result\.compilerOutput,/
  );
});
