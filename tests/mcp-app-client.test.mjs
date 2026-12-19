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

test('Playtest MCP config uses Node launcher with read-only PLUGIN_ROOT and writable PLUGIN_DATA', () => {
  const mcpConfigPath = path.join(repoRoot, 'mcp_config.json');
  const raw = JSON.parse(fs.readFileSync(mcpConfigPath, 'utf-8'));
  const srv = raw?.mcpServers?.['game-studio'];
  assert.ok(srv, 'Expected mcpServers.game-studio entry');
  assert.equal(srv.command, 'node');
  assert.deepEqual(srv.args, [
    '${PLUGIN_ROOT}/bin/launch.mjs',
    '--data-dir=${PLUGIN_DATA}',
  ]);
  assert.equal(srv.env?.PLUGIN_DATA, undefined, 'Do not duplicate host-managed PLUGIN_DATA in mcp_config.json env');

  const launcherPath = path.join(repoRoot, 'bin', 'launch.mjs');
  assert.ok(fs.existsSync(launcherPath), 'Expected bin/launch.mjs launcher');
  const binPath = path.join(repoRoot, 'bin', 'game-studio-mcp');
  assert.ok(fs.existsSync(binPath), 'Expected bin/game-studio-mcp local dev binary');
  const mode = fs.statSync(binPath).mode;
  assert.ok((mode & 0o111) !== 0, 'Expected bin/game-studio-mcp to be executable');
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
  } finally {
    clearCaptureUploadConfig();
    await new Promise((resolve) => srv.close(resolve));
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
    formatConnectWorkspaceMessage,
    generateBindToken,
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
  assert.ok(mp4Msg.includes('Resource: playtest://captures/0123456789abcdef0123456789abcdef/playtest-clip-123.mp4'));
  assert.ok(mp4Msg.includes('Target: 1280x720 MP4 (1800f @ 60fps (30.00s DVR + AAC audio -> live (0.0s))) · pkg ./cmd/game'));
  assert.ok(mp4Msg.includes('Workspace: /tmp/mygame'));
  assert.ok(mp4Msg.includes('Context:\n[00:01.000] [LOG] Level 1 started'));
  assert.doesNotMatch(mp4Msg, /^###|\*\*|```|`/m, 'Plain-text capture message must not contain raw Markdown syntax');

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

  const tok = generateBindToken();
  assert.match(tok, /^[A-Za-z0-9._-]{8,128}$/, 'generateBindToken must emit a valid single-use bind token');
  const connectMsg = formatConnectWorkspaceMessage(tok);
  assert.ok(connectMsg.startsWith('[Game Studio · Connect Workspace]\n'));
  assert.ok(connectMsg.includes(`bind_token "${tok}"`));
  assert.doesNotMatch(connectMsg, /^###|\*\*|```|`/m, 'Connect Workspace message must not contain raw Markdown syntax');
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
    path.join(repoRoot, 'src', 'ui', 'AuthSetupView.ts'),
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

test('Settings dialog and unified Configure AI support gate match mcp-app-design v0.2.3', () => {
  const appHtmlPath = path.join(repoRoot, 'mcp', 'playtest', 'assets', 'app.html');
  const html = fs.readFileSync(appHtmlPath, 'utf-8');
  for (const token of [
    'AI Authentication',
    'Configure AI support',
    'Enterprise / ADC',
    'API Key',
    'Copy path',
    'app_get_settings',
    'app_configure_enterprise_auth',
    'app_refresh_auth',
    'btn-configure-ai-support',
    'zone2-playtest-controls',
    'zone2-sprites-bar',
  ]) {
    assert.ok(html.includes(token), `Expected bundled app.html to include ${JSON.stringify(token)}`);
  }
  for (const forbidden of [
    'Open .env',
    'playtest_open_env',
    'playtest_reload_mcp',
    'com.google.antigravity/toggle-aux-pane',
    'btn-zone2-configure-ai',
    'AI Offline',
    'AI Authentication (Read-Only)',
    'Go Compiler (Read-Only)',
    'AI &amp; Runtime',
    'Preferences (preferences.json)',
    'Reads Layer 1 credentials',
    'mode 0600',
    'Build &amp; Play',
    'Rebuild &amp; Relaunch',
    'Reconnect &amp; Reset',
    'Failed fast with diagnostics',
  ]) {
    assert.ok(!html.includes(forbidden), `Expected bundled app.html to omit meta-commentary/legacy label ${JSON.stringify(forbidden)}`);
  }
  assert.doesNotMatch(
    html,
    /\.settings-tabs-bar\{[^}]*grid-template-columns:\s*1fr\s+1fr/i,
    '.settings-tabs-bar must not hardcode a 2-column grid that wraps the 3rd Settings tab'
  );
  assert.match(
    html,
    /\.settings-tabs-bar\{[^}]*grid-auto-flow:\s*column;grid-auto-columns:\s*1fr/i,
    '.settings-tabs-bar must lay out tabs on a single equal-width row'
  );
  assert.ok(!html.includes('btn-open-mcp-tab'), 'General tab must not duplicate an MCP navigation button');
  assert.ok(!html.includes('settings-mcp-apikey'), 'Settings iframe must never accept or store API keys');
  assert.ok(!html.includes('settings-mcp-project'), 'Settings iframe must never override Layer 1 Google Cloud project');
  assert.ok(!html.includes('settings-mcp-location'), 'Settings iframe must never override Layer 1 Google Cloud region');
  assert.ok(!html.includes('data-mcp-auth'), 'Settings iframe must never override Layer 1 auth mode');

  // Verify single <dialog closedby="any"> rule (strictly Settings, zero popup dialogs in SpriteEditorView/AuthSetupView/index.html)
  const spriteViewSrc = fs.readFileSync(path.join(repoRoot, 'src', 'ui', 'SpriteEditorView.ts'), 'utf-8');
  const authViewSrc = fs.readFileSync(path.join(repoRoot, 'src', 'ui', 'AuthSetupView.ts'), 'utf-8');
  const indexHtmlSrc = fs.readFileSync(path.join(repoRoot, 'index.html'), 'utf-8');
  const modalsSrc = fs.readFileSync(path.join(repoRoot, 'src', 'ui', 'StudioModals.ts'), 'utf-8');
  assert.ok(!spriteViewSrc.includes('<dialog'), 'SpriteEditorView must use inline drawers instead of <dialog>');
  assert.ok(!authViewSrc.includes('<dialog'), 'AuthSetupView must render an inline centered card instead of <dialog>');
  assert.ok(!indexHtmlSrc.includes('<dialog'), 'index.html must not contain extra <dialog> elements');
  assert.equal((modalsSrc.match(/createElement\(['"]dialog['"]\)/g) || []).length, 1, 'Exactly one <dialog> (Settings) allowed');

  // Verify deprecated setup-ai skill, setup-env.sh, and setup prompt chip are removed per mcp-app-design v0.2.3
  assert.ok(!fs.existsSync(path.join(repoRoot, 'skills', 'setup-ai', 'SKILL.md')), 'skills/setup-ai/SKILL.md must be removed');
  assert.ok(!fs.existsSync(path.join(repoRoot, 'scripts', 'setup-env.sh')), 'scripts/setup-env.sh must be removed');
  const agentsMd = fs.readFileSync(path.join(repoRoot, 'rules', 'AGENTS.md'), 'utf-8');
  assert.ok(agentsMd.includes('Configure AI support'), 'rules/AGENTS.md must direct AI setup to Configure AI support');
  assert.ok(!agentsMd.includes('setup-ai'), 'rules/AGENTS.md must not reference removed setup-ai skill');
  const pluginManifest = JSON.parse(fs.readFileSync(path.join(repoRoot, 'plugin.json'), 'utf-8'));
  assert.ok(
    Array.isArray(pluginManifest.suggestedPrompts) &&
      pluginManifest.suggestedPrompts.length === 3 &&
      !pluginManifest.suggestedPrompts.some((p) => /AI credentials|setup-ai/i.test(p)),
    'plugin.json must ship 3 game-dev suggestedPrompts without an AI credentials setup chip'
  );
});

test('Sprite Studio playback sequence, context envelope, and bundle wiring', async () => {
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

  const connectMsg = formatConnectWorkspaceMessage();
  assert.ok(connectMsg.startsWith('[Game Studio · Connect Workspace]\n'));
  assert.doesNotMatch(connectMsg, /^###|\*\*|```|`/m);

  const appHtmlPath = path.join(repoRoot, 'mcp', 'playtest', 'assets', 'app.html');
  const html = fs.readFileSync(appHtmlPath, 'utf-8');
  for (const token of [
    'btn-mode-sprites',
    'zone2-sprites-toolbar',
    'btn-sprite-gallery',
    'sprite-gallery-drawer',
    'drawer-ref-template',
    'btn-tab-ref',
    'btn-tab-master',
    'sprite-workbench',
    'sprite-stage-area',
    'input-import-ref-file',
    'input-import-video-file',
    '/playtest/sprite-import',
    'btn-gen-ref',
    'btn-gen-video',
    'btn-extract-action',
    'btn-pack-atlas',
    'btn-export-aseprite',
    'btn-export-png-json',
    'btn-export-gif',
    'btn-sprite-compare',
    'btn-sprite-mask',
    'btn-project-save',
    'chip-sprite-context',
    'playtest_sprite_generate_ref',
    'playtest_sprite_generate_video',
    'playtest_sprite_extract_action',
    'playtest_sprite_mask_edit',
    'playtest_sprite_pack_atlas',
    'playtest_sprite_export',
    'playtest_sprite_project_save',
    'playtest_sprite_project_load',
    'playtest_pixel_process',
    'RGB333',
    'sprite-gait-qc-pill',
    'Connect Workspace',
    'workspace-checkout-drawer',
    '/playtest/ref-template',
  ]) {
    assert.ok(html.includes(token), `Expected bundled app.html to include ${JSON.stringify(token)}`);
  }
  assert.ok(!html.includes('1. Character Reference'), 'Sprite Studio must use a visual-first stage, not a numbered form card');
  assert.ok(!html.includes('4. Export Sprite'), 'Sprite Studio must not render stacked numbered form cards');
  assert.ok(!html.includes('playtest_resolve_workspace'), 'Side panel must not reference removed playtest_resolve_workspace tool');
  assert.ok(!html.includes('playtest_sprite_load'), 'Side panel must not reference removed playtest_sprite_load tool');
  assert.ok(!html.includes('playtest_fs_pick_directory'), 'Side panel must not expose cross-repo folder picker tool');
  assert.ok(!html.includes('playtest_fs_pick_file'), 'Side panel must not expose removed playtest_fs_pick_file tool');
  assert.ok(!html.includes('playtest_fs_save_file'), 'Side panel must not expose removed playtest_fs_save_file tool');
  assert.ok(!html.includes('wt · '), 'Zone 1 linked worktree must use a monochrome icon, never raw wt text');
});
