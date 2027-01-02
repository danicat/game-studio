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
import http from 'node:http';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { chromium } from 'playwright-core';

const TOKEN = 'test-e2e-token-12345';

function findChromiumExecutable() {
  if (process.env.PLAYTEST_CHROME_PATH && fs.existsSync(process.env.PLAYTEST_CHROME_PATH)) {
    return process.env.PLAYTEST_CHROME_PATH;
  }
  const home = os.homedir();
  const cacheDir =
    process.platform === 'darwin'
      ? path.join(home, 'Library', 'Caches', 'ms-playwright')
      : path.join(home, '.cache', 'ms-playwright');
  if (fs.existsSync(cacheDir)) {
    const dirs = fs.readdirSync(cacheDir).sort().reverse();
    for (const d of dirs) {
      if (d.startsWith('chromium-')) {
        const macBin = path.join(
          cacheDir,
          d,
          'chrome-mac-arm64',
          'Google Chrome for Testing.app',
          'Contents',
          'MacOS',
          'Google Chrome for Testing'
        );
        if (fs.existsSync(macBin)) return macBin;
        const macX64 = path.join(
          cacheDir,
          d,
          'chrome-mac',
          'Google Chrome for Testing.app',
          'Contents',
          'MacOS',
          'Google Chrome for Testing'
        );
        if (fs.existsSync(macX64)) return macX64;
        const linuxBin = path.join(cacheDir, d, 'chrome-linux', 'chrome');
        if (fs.existsSync(linuxBin)) return linuxBin;
      }
    }
  }
  const macChrome = '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome';
  if (fs.existsSync(macChrome)) return macChrome;
  return undefined;
}

function startMockPlaytestServer(opts = {}) {
  const appHtml = fs.readFileSync(
    path.resolve('mcp/playtest/assets/app.html'),
    'utf8'
  );
  const runnerTmpl = fs.readFileSync(
    path.resolve('mcp/playtest/assets/runner.html'),
    'utf8'
  );
  const mockBuild = opts.mockBuildFailure || null;

  const captures = [];
  const pendingCommands = [];
  const pendingReplies = new Map();
  let registeredClient = null;
  let seq = 0;

  const server = http.createServer((req, res) => {
    const url = new URL(req.url || '/', 'http://127.0.0.1');

    if (url.pathname === '/test-mcp-host') {
      const theme = url.searchParams.get('theme') === 'light' ? 'light' : 'dark';
      const hostHtml = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8" />
  <style>
    html, body { margin: 0; padding: 0; width: 100%; height: 100%; overflow: hidden; }
    iframe { width: 100%; height: 100%; border: none; display: block; }
  </style>
</head>
<body>
  <iframe id="studio-frame" src="/playtest/headless"></iframe>
  <script>
    const frame = document.getElementById('studio-frame');
    let currentTheme = ${JSON.stringify(theme)};
    const mockBuild = ${JSON.stringify(mockBuild)};
    window.__sentMessages = [];
    window.addEventListener('message', (ev) => {
      const msg = ev.data;
      if (!msg || typeof msg !== 'object' || msg.jsonrpc !== '2.0') return;
      if (msg.method === 'ui/initialize') {
        ev.source.postMessage({
          jsonrpc: '2.0',
          id: msg.id,
          result: {
            protocolVersion: '2026-01-26',
            hostInfo: { name: 'playwright-mcp-host', version: '1.0.0' },
            hostCapabilities: {
              serverTools: {},
              message: { text: {} },
              updateModelContext: { text: {} },
            },
            hostContext: {
              theme: currentTheme,
              displayMode: 'inline',
              availableDisplayModes: ['inline'],
            },
          },
        }, '*');
        return;
      }
      if (msg.method === 'ui/message') {
        window.__sentMessages.push(msg.params);
        ev.source.postMessage({
          jsonrpc: '2.0',
          id: msg.id,
          result: {},
        }, '*');
        return;
      }
      if (msg.method === 'tools/call') {
        const name = msg.params?.name;
        if (name === 'playtest_get_state') {
          ev.source.postMessage({
            jsonrpc: '2.0',
            id: msg.id,
            result: {
              structuredContent: {
                captureUploadUrl: window.location.origin + '/playtest/captures',
                uploadToken: ${JSON.stringify(TOKEN)},
                runnerOrigin: window.location.origin,
                theme: currentTheme,
                muted: true,
                ...(mockBuild ? { workspace: mockBuild.workspace, pkg: mockBuild.pkg, packages: [mockBuild.pkg], hasGoMod: true } : {}),
              },
            },
          }, '*');
          return;
        }
        if (name === 'playtest_build' && mockBuild) {
          const progressToken = msg.params?._meta?.progressToken;
          if (progressToken !== undefined && mockBuild.progressLine) {
            setTimeout(() => {
              ev.source.postMessage({
                jsonrpc: '2.0',
                method: 'notifications/progress',
                params: {
                  progressToken,
                  progress: 15,
                  total: 100,
                  message: mockBuild.progressLine,
                },
              }, '*');
            }, 150);
          }
          setTimeout(() => {
            ev.source.postMessage({
              jsonrpc: '2.0',
              id: msg.id,
              result: {
                structuredContent: {
                  ok: false,
                  status: 422,
                  error: 'Go WASM compilation failed',
                  compilerOutput: mockBuild.compilerOutput,
                  workspace: mockBuild.workspace,
                  pkg: mockBuild.pkg,
                  exitCode: 1,
                },
              },
            }, '*');
          }, mockBuild.delayMs || 1350);
          return;
        }
        if (name === 'playtest_get_settings') {
          ev.source.postMessage({
            jsonrpc: '2.0',
            id: msg.id,
            result: {
              structuredContent: {
                global: {},
                workspace: {},
                effective: { muted: true, theme: currentTheme, toolbarLayout: 'wrap', defaultPkg: '.' },
              },
            },
          }, '*');
          return;
        }
        ev.source.postMessage({
          jsonrpc: '2.0',
          id: msg.id,
          result: { structuredContent: {} },
        }, '*');
      }
    });
  </script>
</body>
</html>`;
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
      res.end(hostHtml);
      return;
    }

    if (url.pathname === '/playtest/headless') {
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
      res.end(appHtml);
      return;
    }

    if (url.pathname === '/playtest/runner') {
      const cfg = {
        runnerId: Number(url.searchParams.get('runnerId') || '1'),
        demoMode: true,
        wasmBinaryUrl: '',
        captureIntervalMs: 16,
        dvrDurationSec: 120,
        initialMuted: true,
        initialPaused: url.searchParams.get('paused') === '1',
        pacingMode: url.searchParams.get('pacingMode') === 'headless' ? 'headless' : 'copilot',
        pace: Number(url.searchParams.get('pace') || '1') || 1,
      };
      const html = runnerTmpl
        .replace('__RUNNER_CFG_JSON__', JSON.stringify(cfg))
        .replace('<!-- __WASM_EXEC_SCRIPT__ -->', '');
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
      res.end(html);
      return;
    }

    if (url.pathname === '/playtest/captures' && req.method === 'POST') {
      const chunks = [];
      req.on('data', (c) => chunks.push(c));
      req.on('end', () => {
        const buf = Buffer.concat(chunks);
        const filename = url.searchParams.get('filename') || 'capture.bin';
        const mimeType = req.headers['content-type'] || 'application/octet-stream';
        const id = String(++seq).padStart(32, '0');
        const out = {
          captureId: id,
          filename,
          mimeType,
          resourceUri: `playtest://captures/${id}/${filename}`,
          filePath: `/tmp/${id}/${filename}`,
          bytesWritten: buf.length,
        };
        captures.push({ ...out, bytes: buf });
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify(out));
      });
      return;
    }

    if (url.pathname === '/playtest/session/register' && req.method === 'POST') {
      const chunks = [];
      req.on('data', (c) => chunks.push(c));
      req.on('end', () => {
        registeredClient = JSON.parse(Buffer.concat(chunks).toString('utf8'));
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify(registeredClient));
      });
      return;
    }

    if (url.pathname === '/playtest/session/unregister' && req.method === 'POST') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ ok: true }));
      return;
    }

    if (url.pathname === '/playtest/session/poll' && req.method === 'GET') {
      if (pendingCommands.length > 0) {
        const cmd = pendingCommands.shift();
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify(cmd));
        return;
      }
      setTimeout(() => {
        if (pendingCommands.length > 0) {
          const cmd = pendingCommands.shift();
          res.writeHead(200, { 'Content-Type': 'application/json' });
          res.end(JSON.stringify(cmd));
        } else {
          res.writeHead(204);
          res.end();
        }
      }, 60);
      return;
    }

    if (url.pathname === '/playtest/session/reply' && req.method === 'POST') {
      const chunks = [];
      req.on('data', (c) => chunks.push(c));
      req.on('end', () => {
        const rep = JSON.parse(Buffer.concat(chunks).toString('utf8'));
        const resolver = pendingReplies.get(rep.id);
        if (resolver) {
          pendingReplies.delete(rep.id);
          resolver(rep);
        }
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ ok: true, matched: Boolean(resolver) }));
      });
      return;
    }

    res.writeHead(404);
    res.end('Not Found');
  });

  function dispatch(action, params = {}) {
    const id = `cmd-${++seq}`;
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        pendingReplies.delete(id);
        reject(new Error(`Command ${action} timed out`));
      }, 15_000);
      pendingReplies.set(id, (rep) => {
        clearTimeout(timer);
        if (!rep.ok) reject(new Error(rep.error || `Command ${action} failed`));
        else resolve(rep.result);
      });
      pendingCommands.push({ id, action, params });
    });
  }

  return new Promise((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve({
        origin: `http://127.0.0.1:${addr.port}`,
        captures,
        dispatch,
        hasClient: () => Boolean(registeredClient),
        close: () => new Promise((r) => server.close(r)),
      });
    });
  });
}

test('Playwright E2E: lightweight headless host skips full PlaytestStudioUI and supports stepping, snapshots, and captures', async (t) => {
  const executablePath = findChromiumExecutable();
  if (!executablePath) {
    t.skip('No local Chromium binary found for Playwright E2E test');
    return;
  }

  const srv = await startMockPlaytestServer();
  const browser = await chromium.launch({ executablePath, headless: true });

  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 720 } });
    const url =
      `${srv.origin}/playtest/headless?headless=1&demo=1&paused=1&pacingMode=headless&pace=1` +
      `&clientId=pw-headless-1&token=${TOKEN}`;
    await page.goto(url, { waitUntil: 'domcontentloaded' });

    for (let i = 0; i < 60 && !srv.hasClient(); i++) {
      await page.waitForTimeout(100);
    }
    assert.equal(srv.hasClient(), true, 'Headless bridge client should register');

    // Confirm full PlaytestStudioUI chrome was NOT instantiated in headless mode
    const hasUiReadout = await page.evaluate(() => Boolean(document.querySelector('#playtest-frame-readout')));
    assert.equal(hasUiReadout, false, 'Headless mode should skip instantiating PlaytestStudioUI');

    const stepRes = await srv.dispatch('step_frames', {
      frames: 10,
      pacingMode: 'headless',
      inputs: [{ kind: 'key', action: 'hold', code: 'ArrowRight', frame: 0, durationFrames: 10 }],
    });
    assert.equal(stepRes.telemetry.frameIndex, 10);

    // Screenshot uploads directly through /playtest/captures (not base64 JSON)
    const capRes = await srv.dispatch('capture_screenshot', { filename: 'headless_check.png' });
    assert.ok(capRes.capture?.filePath, 'capture_screenshot should return staged capture metadata');
    assert.equal(capRes.screenshotDataUrl, undefined, 'capture_screenshot should not return base64 JSON');
  } finally {
    await browser.close();
    await srv.close();
  }
});

test('Playwright E2E: copilot UI parity via real MCP App host, dark mode backdrop, thumbnail retention, 2.0x/Fast pacing, EXEC queue, branching snapshots, PNG capture, and MP4 export', async (t) => {
  const executablePath = findChromiumExecutable();
  if (!executablePath) {
    t.skip('No local Chromium binary found for Playwright E2E test');
    return;
  }

  const srv = await startMockPlaytestServer();
  const browser = await chromium.launch({ executablePath, headless: true });

  try {
    const page = await browser.newPage({ viewport: { width: 460, height: 820 } });
    // Explicitly emulate OS Light Mode while the Playtest app runs in Dark Mode to
    // catch any iframe color-scheme mismatch that would paint an opaque white backdrop.
    await page.emulateMedia({ colorScheme: 'light' });
    await page.goto(`${srv.origin}/test-mcp-host?theme=dark`, { waitUntil: 'domcontentloaded' });

    const studioFrame = page.frameLocator('#studio-frame');
    await studioFrame.locator('#playtest-frame-readout').waitFor({ state: 'attached' });

    for (let i = 0; i < 60 && !srv.hasClient(); i++) {
      await page.waitForTimeout(100);
    }
    assert.equal(srv.hasClient(), true, 'Playtest UI bridge client should register via real MCP App handshake');

    // Launch demo session via bridge with explicit runnerUrl (matching Go playtest_session start)
    await srv.dispatch('launch_session', {
      demo: true,
      runnerUrl: `${srv.origin}/playtest/runner?demo=1&token=${TOKEN}`,
      initialPaused: true,
      pacingMode: 'headless',
      pace: 1,
    });
    await studioFrame.locator('#playtest-frame-readout').waitFor({ state: 'visible' });

    // 0. Verify Dark Mode runner iframe and parent .wasm-runner-iframe lock to matching
    // color-scheme: dark with transparent background, and assert actual unpaused pixels
    // above/below the game canvas are dark (never an opaque white backdrop under OS Light Mode).
    const iframeColorScheme = await studioFrame
      .locator('iframe.wasm-runner-iframe')
      .evaluate((el) => getComputedStyle(el).colorScheme);
    assert.equal(iframeColorScheme, 'dark', `.wasm-runner-iframe must lock color-scheme to dark, got "${iframeColorScheme}"`);

    const runnerStyle = await studioFrame
      .frameLocator('iframe.wasm-runner-iframe')
      .locator('html')
      .evaluate((el) => {
        const cs = getComputedStyle(el);
        return {
          colorScheme: cs.colorScheme,
          backgroundColor: cs.backgroundColor,
        };
      });
    assert.equal(
      runnerStyle.colorScheme,
      'dark',
      `runner.html must lock color-scheme to dark, got "${runnerStyle.colorScheme}"`
    );
    assert.equal(runnerStyle.backgroundColor, 'rgba(0, 0, 0, 0)', 'runner.html root background must be transparent');

    // Unpause briefly so .annotation-stage hides and the live runner iframe is directly visible,
    // then sample real composited pixels in the letterbox margin above the 16:9 canvas.
    await srv.dispatch('set_paused', { paused: false });
    await page.waitForTimeout(100);
    const liveIframePng = await studioFrame.locator('iframe.wasm-runner-iframe').screenshot();
    const topMarginPixel = await page.evaluate(async (b64) => {
      const res = await fetch(`data:image/png;base64,${b64}`);
      const bmp = await createImageBitmap(await res.blob());
      const c = document.createElement('canvas');
      c.width = bmp.width;
      c.height = bmp.height;
      const ctx = c.getContext('2d');
      ctx.drawImage(bmp, 0, 0);
      const top = ctx.getImageData(Math.floor(bmp.width / 2), 4, 1, 1).data;
      const bottom = ctx.getImageData(Math.floor(bmp.width / 2), Math.max(0, bmp.height - 5), 1, 1).data;
      return {
        top: [top[0], top[1], top[2]],
        bottom: [bottom[0], bottom[1], bottom[2]],
      };
    }, liveIframePng.toString('base64'));
    assert.ok(
      topMarginPixel.top[0] < 80 && topMarginPixel.top[1] < 80 && topMarginPixel.top[2] < 80,
      `Unpaused Dark Mode top iframe letterbox must be dark under OS Light Mode, got RGB(${topMarginPixel.top.join(',')})`
    );
    assert.ok(
      topMarginPixel.bottom[0] < 80 && topMarginPixel.bottom[1] < 80 && topMarginPixel.bottom[2] < 80,
      `Unpaused Dark Mode bottom iframe letterbox must be dark under OS Light Mode, got RGB(${topMarginPixel.bottom.join(',')})`
    );
    await srv.dispatch('set_paused', { paused: true });
    // Re-launch cleanly at frame 0 so downstream frame assertions start from 0
    await srv.dispatch('launch_session', {
      demo: true,
      runnerUrl: `${srv.origin}/playtest/runner?demo=1&token=${TOKEN}`,
      initialPaused: true,
      pacingMode: 'headless',
      pace: 1,
    });
    await studioFrame.locator('#playtest-frame-readout').waitFor({ state: 'visible' });

    // 1. Verify dvr_start at frame 0 (simTimeMs === 0) does NOT drop frames & headless fast stepping is unthrottled
    await srv.dispatch('dvr_start');
    const fastStart = Date.now();
    const fastRes = await srv.dispatch('step_frames', {
      frames: 15,
      pacingMode: 'headless',
      inputs: [{ kind: 'key', action: 'hold', code: 'ArrowRight', frame: 0, durationFrames: 15 }],
    });
    const fastElapsed = Date.now() - fastStart;
    assert.equal(fastRes.telemetry.frameIndex, 15);
    assert.ok(fastElapsed < 2000, `headless 15-frame step should be fast, took ${fastElapsed}ms`);
    assert.ok(
      (fastRes.telemetry.dvr?.totalFrames ?? 0) >= 10,
      `dvr_start at frame 0 must record live frames, got ${fastRes.telemetry.dvr?.totalFrames}`
    );

    // 2. Verify concurrent EXEC calls serialize cleanly via promise queue without losing frames
    const [concA, concB] = await Promise.all([
      srv.dispatch('step_frames', { frames: 5, pacingMode: 'headless' }),
      srv.dispatch('step_frames', { frames: 5, pacingMode: 'headless' }),
    ]);
    assert.equal(concA.telemetry.frameIndex, 20);
    assert.equal(concB.telemetry.frameIndex, 25);

    // 3. Verify human-paced copilot stepping at 0.5x takes real watchable time AND hides .annotation-stage while stepping
    const copilotStart = Date.now();
    const copilotPromise = srv.dispatch('step_frames', {
      frames: 10,
      pacingMode: 'copilot',
      pace: 0.5,
      inputs: [{ kind: 'key', action: 'hold', code: 'Space', frame: 0, durationFrames: 4 }],
    });
    await page.waitForTimeout(120);
    const hiddenDuringCopilot = await studioFrame
      .locator('#annotation-stage')
      .evaluate((el) => el.classList.contains('hidden'));
    assert.equal(hiddenDuringCopilot, true, 'annotation-stage must be hidden during active copilot playback');
    const copilotRes = await copilotPromise;
    const copilotElapsed = Date.now() - copilotStart;
    assert.equal(copilotRes.telemetry.frameIndex, 35);
    assert.ok(
      copilotElapsed >= 250,
      `copilot 0.5x 10-frame step should be human-paced (>= 250ms), took ${copilotElapsed}ms`
    );

    // 4. Human UI Parity: verify frame readout updated live to F 35, open Snapshots drawer, save snapshot
    await studioFrame.locator('#playtest-frame-readout').evaluate(async () => {});
    const studioFrameHandle = await page.locator('#studio-frame').elementHandle();
    const frameObj = await studioFrameHandle.contentFrame();
    await frameObj.waitForFunction(
      () => document.querySelector('#playtest-frame-readout')?.textContent === 'F 35'
    );

    const readAnnotatorDataUrl = () =>
      frameObj.evaluate(() => {
        const c = document.querySelector('#annotation-base-canvas');
        return c ? c.toDataURL('image/png') : '';
      });

    await studioFrame.locator('#btn-snapshots-toggle').click();
    await studioFrame.locator('#snapshot-name-input').fill('branch-root');
    await studioFrame.locator('#btn-snapshot-save').click();
    await studioFrame.locator('.snapshot-row .snapshot-name').waitFor();
    const savedLabel = await studioFrame.locator('.snapshot-row .snapshot-name').textContent();
    assert.equal(savedLabel?.trim(), 'branch-root');

    // Verify thumbnail is rendered AND survives subsequent AI commands (includeThumbnails: false)
    const thumbBeforeAI = await studioFrame
      .locator('.snapshot-row img.snapshot-thumb')
      .getAttribute('src');
    assert.ok(thumbBeforeAI && thumbBeforeAI.startsWith('data:image/png;base64,'), 'snapshot thumbnail must render');

    await srv.dispatch('get_telemetry');
    const thumbAfterAI = await studioFrame
      .locator('.snapshot-row img.snapshot-thumb')
      .getAttribute('src');
    assert.equal(thumbAfterAI, thumbBeforeAI, 'AI commands must not wipe snapshot thumbnails in live drawer');

    const waitForRefreshedAnnotator = async () => {
      await frameObj.waitForFunction(
        () => !document.querySelector('#annotation-stage')?.classList.contains('hidden')
      );
      return await readAnnotatorDataUrl();
    };

    const beforeStepCanvas = await waitForRefreshedAnnotator();

    // Branch A via UI Step button (Shift+Click steps 10 frames -> F 45)
    await studioFrame.locator('#btn-step-frame').click({ modifiers: ['Shift'] });
    await frameObj.waitForFunction(
      () => document.querySelector('#playtest-frame-readout')?.textContent === 'F 45'
    );
    const afterStepCanvas = await waitForRefreshedAnnotator();
    assert.notEqual(afterStepCanvas, beforeStepCanvas, 'annotator canvas must refresh after UI Step while paused');

    // Restore snapshot via UI Restore button -> jumps back to F 35
    await studioFrame.locator('button[data-snap-action="restore"]').click();
    await frameObj.waitForFunction(
      () => document.querySelector('#playtest-frame-readout')?.textContent === 'F 35'
    );
    const afterRestoreCanvas = await waitForRefreshedAnnotator();
    assert.equal(afterRestoreCanvas, beforeStepCanvas, 'annotator canvas must match checkpoint after UI Restore');

    // Branch B via AI scripted step (ArrowLeft) + UI Rewind button
    await srv.dispatch('step_frames', {
      frames: 8,
      pacingMode: 'headless',
      inputs: [{ kind: 'key', action: 'hold', code: 'ArrowLeft', frame: 0, durationFrames: 8 }],
    });
    await frameObj.waitForFunction(
      () => document.querySelector('#playtest-frame-readout')?.textContent === 'F 43'
    );
    const beforeRewindCanvas = await waitForRefreshedAnnotator();
    await studioFrame.locator('#btn-rewind-frame').click();
    await frameObj.waitForFunction(
      () => document.querySelector('#playtest-frame-readout')?.textContent === 'F 42'
    );
    const afterRewindCanvas = await waitForRefreshedAnnotator();
    assert.notEqual(afterRewindCanvas, beforeRewindCanvas, 'annotator canvas must refresh after UI Rewind while paused');

    // 5. Verify live 2.0x pacing advances faster than 1.0x when unpaused
    await srv.dispatch('set_pacing', { pacingMode: 'copilot', pace: 1.0 });
    await srv.dispatch('set_paused', { paused: false });
    const f1Start = (await srv.dispatch('get_telemetry')).telemetry.frameIndex;
    await page.waitForTimeout(250);
    const f1End = (await srv.dispatch('get_telemetry')).telemetry.frameIndex;
    const framesAt1x = f1End - f1Start;

    await srv.dispatch('set_pacing', { pacingMode: 'copilot', pace: 2.0 });
    const f2Start = (await srv.dispatch('get_telemetry')).telemetry.frameIndex;
    await page.waitForTimeout(250);
    const f2End = (await srv.dispatch('get_telemetry')).telemetry.frameIndex;
    const framesAt2x = f2End - f2Start;

    await srv.dispatch('set_paused', { paused: true });
    assert.ok(
      framesAt2x > framesAt1x,
      `live 2.0x pacing (${framesAt2x} frames) must advance faster than 1.0x (${framesAt1x} frames)`
    );

    // Switch pacing selector via UI
    await studioFrame.locator('#playtest-pace-select').selectOption('copilot:0.5');
    const telAfterPace = await srv.dispatch('get_telemetry');
    assert.equal(telAfterPace.telemetry.pacingMode, 'copilot');
    assert.equal(telAfterPace.telemetry.pace, 0.5);

    // Capture on-demand PNG screenshot via UI button
    await studioFrame.locator('#btn-screenshot-now').click();
    for (let i = 0; i < 30 && srv.captures.length === 0; i++) {
      await page.waitForTimeout(100);
    }
    assert.ok(srv.captures.length >= 1, 'UI screenshot button should upload PNG capture');
    assert.equal(srv.captures[0].bytes[0], 0x89);
    assert.equal(srv.captures[0].bytes[1], 0x50); // 'P'

    // Export DVR MP4 via bridge
    await srv.dispatch('dvr_stop');
    const dvrExport = await srv.dispatch('dvr_export', {
      exportMode: 'realtime',
      filename: 'e2e_branch_b.mp4',
    });
    assert.ok(dvrExport.capture.resourceUri.startsWith('playtest://captures/'));
    const mp4Capture = srv.captures.find((c) => c.filename === 'e2e_branch_b.mp4');
    assert.ok(mp4Capture, 'DVR export should upload MP4 capture');
    assert.ok(mp4Capture.bytes.subarray(0, 64).includes(Buffer.from('ftyp')));

    // Delete snapshot via UI button
    await studioFrame.locator('button[data-snap-action="delete"]').click();
    await studioFrame.locator('.snapshots-empty').waitFor();

    // Stop copilot session via bridge and verify Ready state resets simulation controls & frame readout
    await srv.dispatch('stop_session');
    await frameObj.waitForFunction(
      () => document.querySelector('#playtest-frame-readout')?.textContent === 'F 0'
    );
    const stepDisabled = await studioFrame
      .locator('#btn-step-frame')
      .evaluate((el) => el.disabled === true);
    assert.equal(stepDisabled, true, 'showReadyStateView should disable simulation controls');
  } finally {
    await browser.close();
    await srv.close();
  }
});

test('Playwright E2E: Building card streams compiler stderr with live elapsed timer and build-error toast forwards full Build Error payload', async (t) => {
  const executablePath = findChromiumExecutable();
  if (!executablePath) {
    t.skip('No local Chromium binary found for Playwright E2E test');
    return;
  }

  const compilerOutput = [
    '# example.com/mygame/cmd/game',
    './internal/game/player.go:42:10: cannot use velocityX (variable of type float64) as int value in struct literal',
    './internal/game/physics.go:108:14: cannot use gravityScale (constant 9.81 of type float64) as int value in assignment',
    './internal/game/input.go:214:9: undefined: playerDashCooldownTimer',
    './internal/game/render.go:309:18: undefined: finalDiagnosticMarkerAtEndOfOutput',
  ].join('\n');

  const srv = await startMockPlaytestServer({
    mockBuildFailure: {
      workspace: '/Users/dev/projects/mygame',
      pkg: './cmd/game',
      progressLine: './internal/game/player.go:42:10: cannot use velocityX (variable of type float64) as int value in struct literal',
      compilerOutput,
      delayMs: 1350,
    },
  });
  const browser = await chromium.launch({ executablePath, headless: true });

  try {
    const page = await browser.newPage({ viewport: { width: 460, height: 820 } });
    await page.goto(`${srv.origin}/test-mcp-host?theme=dark`, { waitUntil: 'domcontentloaded' });

    const studioFrame = page.frameLocator('#studio-frame');
    await studioFrame.locator('#btn-ready-build').waitFor({ state: 'visible' });
    await studioFrame.locator('#btn-ready-build').click();

    await studioFrame.locator('#viewport-building-state').waitFor({ state: 'visible' });

    const studioFrameHandle = await page.locator('#studio-frame').elementHandle();
    const frameObj = await studioFrameHandle.contentFrame();

    // Verify streamed compiler stderr line renders on the Building card while build is in flight.
    await frameObj.waitForFunction(() =>
      (document.querySelector('#building-state-subtitle')?.textContent || '').includes('cannot use velocityX')
    );

    // Verify live 1-second elapsed timer ticks on the Building card while build is still in flight.
    await frameObj.waitForFunction(() =>
      /\(\d+s\)/.test(document.querySelector('#building-pct-label')?.textContent || '')
    );

    // Once build fails, Error card appears with complete traceback.
    await studioFrame.locator('#viewport-error-state').waitFor({ state: 'visible' });
    const tracebackText = await studioFrame.locator('#error-state-traceback').textContent();
    assert.equal(tracebackText, compilerOutput);

    // Inspect the Shadow-DOM build-error toast and click its "Send to Agent" button.
    const toastInfo = await frameObj.evaluate(() => {
      const host = document.querySelector('.kit-toast-host');
      const root = host?.shadowRoot;
      if (!root) return null;
      const bodyText = root.textContent || '';
      const sendBtn = [...root.querySelectorAll('button')].find((b) =>
        (b.textContent || '').includes('Send to Agent')
      );
      if (sendBtn) sendBtn.click();
      return { bodyText, clicked: Boolean(sendBtn) };
    });

    assert.ok(toastInfo && toastInfo.clicked, 'Expected error toast with Send to Agent button');
    assert.ok(
      toastInfo.bodyText.includes('cannot use velocityX'),
      `Expected concise first-line build error in toast, got: ${toastInfo.bodyText}`
    );
    assert.ok(
      !toastInfo.bodyText.includes('finalDiagnosticMarkerAtEndOfOutput'),
      'Toast body should remain a concise summary rather than dumping the entire traceback'
    );

    // Verify host received full untruncated [Game Studio · Build Error] message (not Studio Error).
    await page.waitForFunction(() => Array.isArray(window.__sentMessages) && window.__sentMessages.length > 0);
    const sent = await page.evaluate(() => window.__sentMessages);
    const text = sent[0]?.content?.[0]?.text || '';
    assert.ok(
      text.startsWith('[Game Studio · Build Error]'),
      `Expected [Game Studio · Build Error] envelope, got: ${text.slice(0, 80)}`
    );
    assert.ok(
      text.includes('Target: Go WASM · pkg ./cmd/game'),
      `Expected Go WASM target line in forwarded build error, got: ${text}`
    );
    assert.ok(
      text.includes('finalDiagnosticMarkerAtEndOfOutput'),
      `Expected complete untruncated compiler output in forwarded build error, got: ${text}`
    );
  } finally {
    await browser.close();
    await srv.close();
  }
});
