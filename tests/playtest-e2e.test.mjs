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

function startMockPlaytestServer() {
  const appHtml = fs.readFileSync(
    path.resolve('mcp/playtest/assets/app.html'),
    'utf8'
  );
  const runnerTmpl = fs.readFileSync(
    path.resolve('mcp/playtest/assets/runner.html'),
    'utf8'
  );

  const captures = [];
  const pendingCommands = [];
  const pendingReplies = new Map();
  let registeredClient = null;
  let seq = 0;

  const server = http.createServer((req, res) => {
    const url = new URL(req.url || '/', 'http://127.0.0.1');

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

test('Playwright E2E: copilot UI parity, unobstructed live playback, paused step refresh, branching snapshots, PNG capture, and MP4 export', async (t) => {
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
      `${srv.origin}/playtest/headless?copilot=1&demo=1&paused=1&pacingMode=headless&pace=1` +
      `&token=${TOKEN}`;
    await page.goto(url, { waitUntil: 'domcontentloaded' });

    // Wait for PlaytestStudioUI + WasmRunner + SessionBridgeClient to register
    await page.waitForSelector('#playtest-frame-readout');
    for (let i = 0; i < 60 && !srv.hasClient(); i++) {
      await page.waitForTimeout(100);
    }
    assert.equal(srv.hasClient(), true, 'Playtest UI bridge client should register');

    // 1. Verify headless fast stepping is unthrottled (< 2000ms for 15 frames)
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

    // 2. Verify human-paced copilot stepping at 0.5x takes real watchable time AND hides .annotation-stage while stepping
    const copilotStart = Date.now();
    const copilotPromise = srv.dispatch('step_frames', {
      frames: 10,
      pacingMode: 'copilot',
      pace: 0.5,
      inputs: [{ kind: 'key', action: 'hold', code: 'Space', frame: 0, durationFrames: 4 }],
    });
    // Wait briefly so stepping is actively in flight and confirm annotation overlay is hidden
    await page.waitForTimeout(120);
    const hiddenDuringCopilot = await page.evaluate(() =>
      document.querySelector('#annotation-stage')?.classList.contains('hidden')
    );
    assert.equal(hiddenDuringCopilot, true, 'annotation-stage must be hidden during active copilot playback');
    const copilotRes = await copilotPromise;
    const copilotElapsed = Date.now() - copilotStart;
    assert.equal(copilotRes.telemetry.frameIndex, 25);
    assert.ok(
      copilotElapsed >= 250,
      `copilot 0.5x 10-frame step should be human-paced (>= 250ms), took ${copilotElapsed}ms`
    );

    // 3. Human UI Parity: verify frame readout updated live to F 25, then use UI controls
    await page.waitForFunction(
      () => document.querySelector('#playtest-frame-readout')?.textContent === 'F 25'
    );

    const readAnnotatorDataUrl = () =>
      page.evaluate(() => {
        const c = document.querySelector('#annotation-base-canvas');
        return c ? c.toDataURL('image/png') : '';
      });

    // Open Snapshots drawer via UI button & save named snapshot "branch-root"
    await page.click('#btn-snapshots-toggle');
    await page.fill('#snapshot-name-input', 'branch-root');
    await page.click('#btn-snapshot-save');
    await page.waitForSelector('.snapshot-row .snapshot-name');
    const savedLabel = await page.textContent('.snapshot-row .snapshot-name');
    assert.equal(savedLabel?.trim(), 'branch-root');

    const waitForRefreshedAnnotator = async () => {
      await page.waitForFunction(
        () => !document.querySelector('#annotation-stage')?.classList.contains('hidden')
      );
      return await readAnnotatorDataUrl();
    };

    const beforeStepCanvas = await waitForRefreshedAnnotator();

    // Branch A via UI Step button (Shift+Click steps 10 frames -> F 35) and verify annotator canvas refreshed
    await page.click('#btn-step-frame', { modifiers: ['Shift'] });
    await page.waitForFunction(
      () => document.querySelector('#playtest-frame-readout')?.textContent === 'F 35'
    );
    const afterStepCanvas = await waitForRefreshedAnnotator();
    assert.notEqual(afterStepCanvas, beforeStepCanvas, 'annotator canvas must refresh after UI Step while paused');

    // Restore snapshot via UI Restore button -> jumps back to F 25 and refreshes annotator canvas
    await page.click('button[data-snap-action="restore"]');
    await page.waitForFunction(
      () => document.querySelector('#playtest-frame-readout')?.textContent === 'F 25'
    );
    const afterRestoreCanvas = await waitForRefreshedAnnotator();
    assert.equal(afterRestoreCanvas, beforeStepCanvas, 'annotator canvas must match checkpoint after UI Restore');

    // Branch B via AI scripted step (ArrowLeft) + UI Rewind button
    await srv.dispatch('step_frames', {
      frames: 8,
      pacingMode: 'headless',
      inputs: [{ kind: 'key', action: 'hold', code: 'ArrowLeft', frame: 0, durationFrames: 8 }],
    });
    await page.waitForFunction(
      () => document.querySelector('#playtest-frame-readout')?.textContent === 'F 33'
    );
    const beforeRewindCanvas = await waitForRefreshedAnnotator();
    await page.click('#btn-rewind-frame');
    await page.waitForFunction(
      () => document.querySelector('#playtest-frame-readout')?.textContent === 'F 32'
    );
    const afterRewindCanvas = await waitForRefreshedAnnotator();
    assert.notEqual(afterRewindCanvas, beforeRewindCanvas, 'annotator canvas must refresh after UI Rewind while paused');

    // Switch pacing selector via UI
    await page.selectOption('#playtest-pace-select', 'copilot:0.5');
    const telAfterPace = await srv.dispatch('get_telemetry');
    assert.equal(telAfterPace.telemetry.pacingMode, 'copilot');
    assert.equal(telAfterPace.telemetry.pace, 0.5);

    // Capture on-demand PNG screenshot via UI button
    await page.click('#btn-screenshot-now');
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
    await page.click('button[data-snap-action="delete"]');
    await page.waitForSelector('.snapshots-empty');

    // Stop copilot session via bridge and verify Ready state resets simulation controls & frame readout
    await srv.dispatch('stop_session');
    await page.waitForFunction(
      () => document.querySelector('#playtest-frame-readout')?.textContent === 'F 0'
    );
    const stepDisabled = await page.evaluate(
      () => document.querySelector('#btn-step-frame')?.disabled === true
    );
    assert.equal(stepDisabled, true, 'showReadyStateView should disable simulation controls');
  } finally {
    await browser.close();
    await srv.close();
  }
});
