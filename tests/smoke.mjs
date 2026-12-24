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

import assert from 'node:assert/strict';
import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { detectHeadlessBrowser, runSmokeChecks } from '@danicat/mcp-app-kit-ui/smoke';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const repoRoot = path.resolve(__dirname, '..');

const htmlPath = 'mcp/playtest/assets/app.html';
// Fail closed in real Chromium by default; set REQUIRE_BROWSER=0 only in browserless Tier-1 CI.
const requireBrowser = process.env.REQUIRE_BROWSER !== '0';
const screenshotsDir = process.env.SMOKE_SCREENSHOTS_DIR || undefined;
const videoDir = process.env.VIDEO_DIR || undefined;

const report = await runSmokeChecks(htmlPath, {
  requireKitTokens: true,
  requireContainerQueries: true,
  requireSettingsDialog: true,
  requireThemeRules: true,
  requireBrowser,
  screenshotsDir,
  videoDir,
  screenshotPrefix: 'game-studio',
  interactions: [
    {
      name: 'switch-to-sprites',
      click: '#btn-mode-sprites',
      expectVisible: '#viewport-sprite-editor',
      expectHidden: '#viewport-ready-state',
      expectText: 'Character Reference',
    },
    {
      name: 'switch-back-playtest',
      click: '#btn-mode-playtest',
      expectVisible: '#viewport-ready-state',
      expectHidden: '#viewport-sprite-editor',
      expectText: 'Preview',
    },
    {
      name: 'open-preview-file-picker',
      click: '#btn-browse-preview-folder',
      expectVisible: 'dialog.kit-file-picker-dialog[open]',
      expectText: 'Preview Local Game Folder',
    },
    {
      name: 'close-preview-file-picker',
      click: '[data-kit-file-picker-cancel]',
      expectHidden: 'dialog.kit-file-picker-dialog[open]',
    },
    {
      name: 'open-settings-dialog',
      click: '#btn-open-settings',
      expectVisible: 'dialog.kit-settings-dialog[open]',
      expectHidden: '#tab-settings-compiler',
      expectText: 'System',
    },
    {
      name: 'verify-model-picker',
      click: '[data-kit-model-picker] [data-model-id="gemini-nano-banana-2.1"]',
      expectVisible: '[data-kit-model-picker]',
      expectText: 'App AI Image Model',
    },
    {
      name: 'verify-toolbar-layout-scroll',
      click: '[data-kit-toolbar-setting] [data-layout-option="scroll"]',
      expectVisible: '[data-kit-toolbar-setting]',
      expectText: 'Tool bar layout',
    },
    {
      name: 'verify-toolbar-layout-wrap',
      click: '[data-kit-toolbar-setting] [data-layout-option="wrap"]',
      expectVisible: '[data-kit-toolbar-setting]',
      expectText: 'Wrap',
    },
    {
      name: 'open-lazy-app-ai',
      click: '[data-kit-ai-auth-card] button',
      expectVisible: 'dialog.kit-auth-dialog[open]',
      expectText: 'Configure App AI',
    },
  ],
  captureStates: [
    {
      name: 'playtest-preview',
      themes: ['light', 'dark'],
    },
    {
      name: 'preview-file-picker',
      click: '#btn-browse-preview-folder',
      themes: ['light', 'dark'],
    },
    {
      name: 'sprite-studio',
      click: '#btn-mode-sprites',
      themes: ['light', 'dark'],
    },
    {
      name: 'settings-dialog',
      click: '#btn-open-settings',
      themes: ['light', 'dark'],
    },
    {
      name: 'lazy-app-ai',
      setupScript: "document.querySelector('#btn-open-settings')?.click();",
      click: '[data-kit-ai-auth-card] button',
      themes: ['light', 'dark'],
    },
  ],
});

/**
 * Tier-2 real Chromium compliance QA:
 * 1. Explicit Dark Mode override while host injects Light-mode inline CSS vars + WCAG >= 4.5:1 / >= 3:1 contrast.
 * 2. Zone 1 Bind -> inert lock + visible Cancel -> fast bind_error unlock with inline rejection notice.
 * 3. Zero console.error and zero pageerror.
 */
async function runTier2ChromiumComplianceChecks() {
  const detected = await detectHeadlessBrowser();
  if (detected.kind !== 'playwright' || !detected.executablePath) {
    if (requireBrowser) {
      throw new Error(
        'Fail-closed Tier-2 QA requires Playwright + a local Chromium executable. Install Chromium or set PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH.'
      );
    }
    return { status: 'skipped', reason: 'REQUIRE_BROWSER=0 and no browser detected' };
  }

  const pw = await import(detected.packageName || 'playwright-core');
  const appHtml = fs.readFileSync(path.join(repoRoot, htmlPath), 'utf-8');

  const LIGHT_HOST_VARS = {
    '--color-background-primary': '#ffffff',
    '--color-background-secondary': '#f1f5f9',
    '--color-text-primary': '#0f172a',
    '--color-text-secondary': '#334155',
    '--color-text-tertiary': '#475569',
    '--color-border-primary': '#cbd5e1',
    '--color-border-secondary': '#94a3b8',
    '--color-ring-primary': '#2563eb',
  };

  const hostHtml = `<!DOCTYPE html>
<html lang="en">
<head><meta charset="UTF-8"><title>Mock MCP Host</title>
<style>html,body,iframe{margin:0;padding:0;width:100%;height:100%;border:0;display:block;}</style>
</head>
<body>
<iframe id="app-frame" src="/app.html"></iframe>
<script>
const frame = document.getElementById('app-frame');
window.__sentMessages = [];
window.__pendingBindCalls = [];
window.__pushHostContextChanged = (ctx) => {
  frame.contentWindow.postMessage({
    jsonrpc: '2.0',
    method: 'ui/notifications/host-context-changed',
    params: ctx,
  }, '*');
};
window.__resolvePendingBind = (payload) => {
  const pending = window.__pendingBindCalls.shift();
  if (!pending) return false;
  frame.contentWindow.postMessage({
    jsonrpc: '2.0',
    id: pending.id,
    result: {
      structuredContent: payload,
      content: [{ type: 'text', text: JSON.stringify(payload) }],
    },
  }, '*');
  return true;
};

let savedTheme = 'host';
const LIGHT_VARS = ${JSON.stringify(LIGHT_HOST_VARS)};

window.addEventListener('message', (event) => {
  if (event.source !== frame.contentWindow) return;
  const msg = event.data;
  if (!msg || msg.jsonrpc !== '2.0') return;
  const reply = (result) => {
    if (msg.id === undefined) return;
    frame.contentWindow.postMessage({ jsonrpc: '2.0', id: msg.id, result }, '*');
  };

  if (msg.method === 'ui/initialize') {
    reply({
      protocolVersion: (msg.params && msg.params.protocolVersion) || '2025-11-21',
      hostInfo: { name: 'tier2-qa-light-host', version: '1.0.0' },
      hostCapabilities: {
        message: { text: {}, image: {} },
        updateModelContext: { text: {}, resourceLink: {} },
        serverTools: {},
        serverResources: {},
      },
      hostContext: {
        theme: 'light',
        displayMode: 'inline',
        availableDisplayModes: ['inline', 'fullscreen'],
        styles: { variables: LIGHT_VARS },
      },
    });
    return;
  }

  if (msg.method === 'ui/notifications/initialized') {
    return;
  }

  if (msg.method === 'ui/message') {
    window.__sentMessages.push(msg.params);
    reply({ isError: false });
    return;
  }

  if (msg.method === 'ui/update-model-context') {
    reply({});
    return;
  }

  if (msg.method === 'tools/call') {
    const name = msg.params && msg.params.name;
    const args = (msg.params && msg.params.arguments) || {};
    const ok = (structured) => reply({
      structuredContent: structured,
      content: [{ type: 'text', text: JSON.stringify(structured) }],
    });

    if (name === 'playtest_get_state') {
      ok({
        workspace: '',
        pkg: '.',
        connected: true,
        packages: ['.'],
        demoAvailable: true,
      });
      return;
    }
    if (name === 'playtest_get_settings' || name === 'playtest_save_settings' || name === 'game_studio_settings') {
      if (
        (name === 'playtest_save_settings' || (name === 'game_studio_settings' && args.action === 'update')) &&
        args.patch &&
        typeof args.patch.theme === 'string'
      ) {
        savedTheme = args.patch.theme;
      }
      ok({
        global: {
          defaultPkg: '.',
          dvrDurationSec: 30,
          muted: false,
          theme: savedTheme,
          toolbarLayout: 'wrap',
          imageModel: 'gemini-nano-banana-3',
          videoModel: 'gemini-omni-1.2-flash',
        },
        workspace: {},
        effective: {
          defaultPkg: '.',
          dvrDurationSec: 30,
          muted: false,
          theme: savedTheme,
          toolbarLayout: 'wrap',
          imageModel: 'gemini-nano-banana-3',
          videoModel: 'gemini-omni-1.2-flash',
        },
        overrides: [],
        workspaceBound: false,
        auth: { configured: false, backend: 'none' },
      });
      return;
    }
    if (name === 'app_get_settings') {
      ok({
        configured: false,
        activeBackend: 'none',
        envPath: '',
        detail: 'App AI is not configured.',
      });
      return;
    }
    if (name === 'playtest_await_bind') {
      window.__pendingBindCalls.push({ id: msg.id, args });
      return;
    }
    ok({});
  }
});
</script>
</body>
</html>`;

  const server = http.createServer((req, res) => {
    if (req.url === '/app.html') {
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
      res.end(appHtml);
      return;
    }
    res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
    res.end(hostHtml);
  });

  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  const port = server.address().port;
  const hostUrl = `http://127.0.0.1:${port}/`;

  const browser = await pw.chromium.launch({
    executablePath: detected.executablePath,
    headless: true,
  });

  const consoleErrors = [];
  const pageErrors = [];

  try {
    const context = await browser.newContext({ viewport: { width: 420, height: 800 } });
    const page = await context.newPage();
    page.on('console', (msg) => {
      if (msg.type() === 'error') {
        consoleErrors.push(msg.text());
      }
    });
    page.on('pageerror', (err) => {
      pageErrors.push(String(err));
    });

    await page.emulateMedia({ colorScheme: 'light' });
    await page.goto(hostUrl, { waitUntil: 'networkidle' });

    const appFrame = page.frames().find((f) => f.url().endsWith('/app.html'));
    assert.ok(appFrame, 'Expected /app.html iframe to mount');

    // Wait for initial Light-host handshake to settle in System mode.
    await appFrame.waitForFunction(
      () =>
        document.documentElement.getAttribute('data-theme') === 'light' &&
        document.documentElement.style.getPropertyValue('--color-background-primary').trim() === '#ffffff',
      null,
      { timeout: 5000 }
    );

    // Verify no "Read-Only Preview" meta-commentary badge exists.
    const initialBadge = await appFrame.locator('#ready-mode-badge').textContent();
    assert.equal((initialBadge || '').trim(), 'Preview', 'Ready badge must read "Preview"');

    // Open Settings -> verify "System" label -> click explicit "Dark" override.
    await appFrame.locator('#btn-open-settings').click();
    await appFrame.waitForFunction(
      () => {
        const walk = (root) => {
          const dlg = root.querySelector('dialog.kit-settings-dialog[open]');
          if (dlg) return dlg;
          for (const el of root.querySelectorAll('*')) {
            if (el.shadowRoot) {
              const found = walk(el.shadowRoot);
              if (found) return found;
            }
          }
          return null;
        };
        return Boolean(walk(document));
      },
      null,
      { timeout: 5000 }
    );

    const themeLabels = await appFrame.evaluate(() => {
      const buttons = [];
      const walk = (root) => {
        for (const el of root.querySelectorAll('[data-theme-pref]')) {
          buttons.push({ pref: el.getAttribute('data-theme-pref'), text: (el.textContent || '').trim() });
        }
        for (const el of root.querySelectorAll('*')) {
          if (el.shadowRoot) walk(el.shadowRoot);
        }
      };
      walk(document);
      return buttons;
    });
    assert.deepEqual(themeLabels, [
      { pref: 'host', text: 'System' },
      { pref: 'light', text: 'Light' },
      { pref: 'dark', text: 'Dark' },
    ]);

    // Click Dark override while host is Light + injecting light CSS variables.
    await appFrame.evaluate(() => {
      const walk = (root) => {
        const btn = root.querySelector('[data-theme-pref="dark"]');
        if (btn) {
          btn.click();
          return true;
        }
        for (const el of root.querySelectorAll('*')) {
          if (el.shadowRoot && walk(el.shadowRoot)) return true;
        }
        return false;
      };
      if (!walk(document)) throw new Error('Dark theme button not found in Settings');
    });

    await appFrame.waitForFunction(
      () =>
        document.documentElement.getAttribute('data-theme') === 'dark' &&
        document.documentElement.getAttribute('data-theme-source') === 'user',
      null,
      { timeout: 3000 }
    );

    // Push a second Light host-context-changed notification to prove explicit Dark stays immune.
    await page.evaluate((vars) => {
      window.__pushHostContextChanged({
        theme: 'light',
        styles: { variables: vars },
      });
    }, LIGHT_HOST_VARS);
    await page.waitForTimeout(150);

    // Audit theme isolation, surface range (#181A20-#282C36), and WCAG contrast inside Settings dialog + main view.
    const auditWcag = async (label) =>
      appFrame.evaluate((scopeLabel) => {
        const parseColor = (raw) => {
          const m = /rgba?\(\s*([\d.]+)\s*,\s*([\d.]+)\s*,\s*([\d.]+)(?:\s*[,/]\s*([\d.]+))?\s*\)/i.exec(raw || '');
          if (!m) return null;
          return {
            r: Number(m[1]),
            g: Number(m[2]),
            b: Number(m[3]),
            a: m[4] === undefined ? 1 : Number(m[4]),
          };
        };
        const blend = (fg, bg) => {
          const a = fg.a;
          return {
            r: fg.r * a + bg.r * (1 - a),
            g: fg.g * a + bg.g * (1 - a),
            b: fg.b * a + bg.b * (1 - a),
            a: 1,
          };
        };
        const relLum = (c) => {
          const lin = (v) => {
            const s = v / 255;
            return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
          };
          return 0.2126 * lin(c.r) + 0.7152 * lin(c.g) + 0.0722 * lin(c.b);
        };
        const contrastRatio = (c1, c2) => {
          const l1 = relLum(c1);
          const l2 = relLum(c2);
          return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
        };

        const resolveEffectiveBg = (el) => {
          const layers = [];
          let cur = el;
          while (cur) {
            if (cur.nodeType === 1) {
              const bg = parseColor(getComputedStyle(cur).backgroundColor);
              if (bg && bg.a > 0) {
                layers.push(bg);
                if (bg.a >= 0.999) break;
              }
            }
            if (cur.assignedSlot) {
              cur = cur.assignedSlot;
            } else if (cur.parentElement) {
              cur = cur.parentElement;
            } else if (cur.getRootNode && cur.getRootNode() instanceof ShadowRoot) {
              cur = cur.getRootNode().host;
            } else {
              cur = null;
            }
          }
          let acc = parseColor(getComputedStyle(document.body).backgroundColor) || { r: 24, g: 26, b: 32, a: 1 };
          for (let i = layers.length - 1; i >= 0; i--) {
            acc = blend(layers[i], acc);
          }
          return acc;
        };

        const inlineColorVars = [];
        for (let i = 0; i < document.documentElement.style.length; i++) {
          const prop = document.documentElement.style.item(i);
          if (prop.startsWith('--color-')) inlineColorVars.push(prop);
        }

        const rootStyle = getComputedStyle(document.documentElement);
        const bodyBg = parseColor(getComputedStyle(document.body).backgroundColor);
        const uiBgBase = rootStyle.getPropertyValue('--ui-bg-base').trim();

        const textFailures = [];
        const nonTextFailures = [];
        let textChecked = 0;
        let nonTextChecked = 0;
        let minTextRatio = Infinity;
        let minNonTextRatio = Infinity;

        const isVisible = (el) => {
          const cs = getComputedStyle(el);
          if (cs.display === 'none' || cs.visibility === 'hidden' || Number(cs.opacity) === 0) return false;
          const rect = el.getBoundingClientRect();
          return rect.width > 1 && rect.height > 1;
        };

        const walk = (root) => {
          for (const el of root.querySelectorAll('*')) {
            if (el.tagName === 'DIALOG' && !el.hasAttribute('open')) continue;
            if (isVisible(el)) {
              const cs = getComputedStyle(el);
              const isDisabled = el.hasAttribute('disabled') || el.getAttribute('aria-disabled') === 'true';

              // Check direct non-empty text nodes on this element
              let hasDirectText = false;
              for (const child of el.childNodes) {
                if (child.nodeType === 3 && (child.textContent || '').trim().length > 0) {
                  hasDirectText = true;
                  break;
                }
              }
              if (hasDirectText && !isDisabled) {
                const fg = parseColor(cs.color);
                const bg = resolveEffectiveBg(el);
                if (fg && bg) {
                  const blendedFg = blend(fg, bg);
                  const ratio = contrastRatio(blendedFg, bg);
                  textChecked++;
                  if (ratio < minTextRatio) minTextRatio = ratio;
                  const fontSize = parseFloat(cs.fontSize) || 12;
                  const fontWeight = parseInt(cs.fontWeight, 10) || 400;
                  const isLarge = fontSize >= 18.66 || (fontSize >= 14 && fontWeight >= 700);
                  const threshold = isLarge ? 3.0 : 4.5;
                  if (ratio < threshold) {
                    textFailures.push({
                      scope: scopeLabel,
                      tag: el.tagName.toLowerCase(),
                      id: el.id || '',
                      cls: typeof el.className === 'string' ? el.className.slice(0, 60) : '',
                      text: (el.textContent || '').trim().slice(0, 40),
                      ratio: Number(ratio.toFixed(2)),
                      threshold,
                      fg: cs.color,
                      bg: `rgb(${Math.round(bg.r)}, ${Math.round(bg.g)}, ${Math.round(bg.b)})`,
                    });
                  }
                }
              }

              // Check interactive control boundaries (inputs, visible bordered buttons)
              const tag = el.tagName.toLowerCase();
              if (!isDisabled && (tag === 'input' || tag === 'textarea' || tag === 'select' || tag === 'button')) {
                const borderW = parseFloat(cs.borderTopWidth) || 0;
                const borderCol = parseColor(cs.borderTopColor);
                const bgSelf = parseColor(cs.backgroundColor);
                const parentBg = el.parentElement ? resolveEffectiveBg(el.parentElement) : bodyBg;
                if (parentBg) {
                  let bestControlRatio = 0;
                  if (borderW >= 1 && borderCol && borderCol.a > 0.1) {
                    bestControlRatio = Math.max(
                      bestControlRatio,
                      contrastRatio(blend(borderCol, parentBg), parentBg)
                    );
                  }
                  if (bgSelf && bgSelf.a > 0.1) {
                    bestControlRatio = Math.max(
                      bestControlRatio,
                      contrastRatio(blend(bgSelf, parentBg), parentBg)
                    );
                  }
                  if (bestControlRatio > 0 && (tag === 'input' || tag === 'textarea' || tag === 'select')) {
                    nonTextChecked++;
                    if (bestControlRatio < minNonTextRatio) minNonTextRatio = bestControlRatio;
                    if (bestControlRatio < 3.0) {
                      nonTextFailures.push({
                        scope: scopeLabel,
                        tag,
                        id: el.id || '',
                        ratio: Number(bestControlRatio.toFixed(2)),
                        border: cs.borderTopColor,
                        bg: cs.backgroundColor,
                        parentBg: `rgb(${Math.round(parentBg.r)}, ${Math.round(parentBg.g)}, ${Math.round(parentBg.b)})`,
                      });
                    }
                  }
                }
              }
            }
            if (el.shadowRoot) walk(el.shadowRoot);
          }
        };

        walk(document);
        return {
          theme: document.documentElement.getAttribute('data-theme'),
          themeSource: document.documentElement.getAttribute('data-theme-source'),
          uiBgBase,
          bodyBg,
          inlineColorVars,
          textChecked,
          minTextRatio: Number.isFinite(minTextRatio) ? Number(minTextRatio.toFixed(2)) : null,
          nonTextChecked,
          minNonTextRatio: Number.isFinite(minNonTextRatio) ? Number(minNonTextRatio.toFixed(2)) : null,
          textFailures,
          nonTextFailures,
        };
      }, label);

    const settingsAudit = await auditWcag('settings-dark-under-light-host');
    assert.equal(settingsAudit.theme, 'dark');
    assert.equal(settingsAudit.themeSource, 'user');
    assert.deepEqual(
      settingsAudit.inlineColorVars,
      [],
      `Explicit Dark Mode must strip all host --color-* inline variables, found: ${settingsAudit.inlineColorVars.join(', ')}`
    );
    assert.equal(settingsAudit.uiBgBase.toUpperCase(), '#181A20');
    assert.ok(
      settingsAudit.bodyBg &&
        settingsAudit.bodyBg.r >= 24 &&
        settingsAudit.bodyBg.r <= 40 &&
        settingsAudit.bodyBg.g >= 26 &&
        settingsAudit.bodyBg.g <= 44 &&
        settingsAudit.bodyBg.b >= 32 &&
        settingsAudit.bodyBg.b <= 54,
      `Body background in Dark Mode must be in #181A20-#282C36, got ${JSON.stringify(settingsAudit.bodyBg)}`
    );
    assert.equal(
      settingsAudit.textFailures.length,
      0,
      `WCAG text contrast failures in Settings Dark Mode: ${JSON.stringify(settingsAudit.textFailures, null, 2)}`
    );
    assert.equal(
      settingsAudit.nonTextFailures.length,
      0,
      `WCAG non-text contrast failures in Settings Dark Mode: ${JSON.stringify(settingsAudit.nonTextFailures, null, 2)}`
    );

    const tier2Screenshots = [];
    if (screenshotsDir) {
      fs.mkdirSync(screenshotsDir, { recursive: true });
      await appFrame.evaluate(() => {
        const walk = (root) => {
          const btn = root.querySelector('[data-theme-pref="dark"]');
          if (btn) {
            btn.scrollIntoView({ block: 'center' });
            return true;
          }
          for (const el of root.querySelectorAll('*')) {
            if (el.shadowRoot && walk(el.shadowRoot)) return true;
          }
          return false;
        };
        walk(document);
      });
      await page.waitForTimeout(80);
      const p = path.join(screenshotsDir, 'game-studio-tier2-settings-dark-on-light-host.png');
      await page.screenshot({ path: p, fullPage: false });
      tier2Screenshots.push(p);
    }

    // Close Settings dialog and audit main Playtest view in Dark Mode under Light host.
    await appFrame.evaluate(() => {
      const walk = (root) => {
        const btn = root.querySelector('#btn-settings-done');
        if (btn) {
          btn.click();
          return true;
        }
        for (const el of root.querySelectorAll('*')) {
          if (el.shadowRoot && walk(el.shadowRoot)) return true;
        }
        return false;
      };
      walk(document);
    });
    await page.waitForTimeout(100);

    const playtestAudit = await auditWcag('playtest-dark-under-light-host');
    if (screenshotsDir) {
      const p = path.join(screenshotsDir, 'game-studio-tier2-playtest-dark-on-light-host.png');
      await page.screenshot({ path: p, fullPage: false });
      tier2Screenshots.push(p);
    }
    assert.equal(
      playtestAudit.textFailures.length,
      0,
      `WCAG text contrast failures in Playtest Dark Mode: ${JSON.stringify(playtestAudit.textFailures, null, 2)}`
    );
    assert.equal(
      playtestAudit.nonTextFailures.length,
      0,
      `WCAG non-text contrast failures in Playtest Dark Mode: ${JSON.stringify(playtestAudit.nonTextFailures, null, 2)}`
    );

    // Check B: Zone 1 Bind -> inert lock + visible Cancel -> fast bind_error unlock with inline notice.
    await appFrame.evaluate(() => {
      const slot = document.querySelector('#zone1-bind-slot');
      const btn = slot?.querySelector('button');
      if (!btn) throw new Error('Zone 1 Bind button not found');
      btn.click();
    });

    await appFrame.waitForFunction(
      () => {
        const root = document.getElementById('app-root');
        return Boolean(root && root.inert === true);
      },
      null,
      { timeout: 4000 }
    );

    // Confirm waiting overlay has a visible Cancel button and host received Connect Workspace message + bind_token.
    const bindLockedState = await appFrame.evaluate(() => {
      const cancelButtons = [];
      const walk = (root) => {
        for (const btn of root.querySelectorAll('button')) {
          if (/cancel/i.test((btn.textContent || '').trim())) {
            const rect = btn.getBoundingClientRect();
            if (rect.width > 0 && rect.height > 0) {
              cancelButtons.push((btn.textContent || '').trim());
            }
          }
        }
        for (const el of root.querySelectorAll('*')) {
          if (el.shadowRoot) walk(el.shadowRoot);
        }
      };
      walk(document);
      return {
        inert: document.getElementById('app-root')?.inert === true,
        cancelButtons,
      };
    });
    assert.equal(bindLockedState.inert, true, '#app-root must be inert while waiting for Bind');
    assert.ok(bindLockedState.cancelButtons.length > 0, 'Bind waiting overlay must expose a visible Cancel button');

    await page.waitForFunction(
      () => window.__sentMessages.length > 0 && window.__pendingBindCalls.length > 0,
      null,
      { timeout: 4000 }
    );
    const connectEnvelope = await page.evaluate(() => {
      const msg = window.__sentMessages[window.__sentMessages.length - 1];
      return msg?.content?.[0]?.text || '';
    });
    assert.match(connectEnvelope, /\[Game Studio · Connect Workspace\]/);
    assert.match(connectEnvelope, /bind_token "/);

    // Deliver immediate bind_error rejection from the mock host.
    const rejectReason = 'No active workspace is attached to this conversation.';
    const resolved = await page.evaluate((reason) => {
      return window.__resolvePendingBind({
        bound: false,
        rejected: true,
        reason,
      });
    }, rejectReason);
    assert.equal(resolved, true, 'Expected pending playtest_await_bind call to resolve');

    // Assert immediate unlock (inert === false) and visible inline rejection notice.
    await appFrame.waitForFunction(
      (expectedText) => {
        const root = document.getElementById('app-root');
        if (!root || root.inert) return false;
        let foundNotice = false;
        const walk = (node) => {
          for (const el of node.querySelectorAll('*')) {
            if ((el.textContent || '').includes(expectedText)) {
              const rect = el.getBoundingClientRect();
              if (rect.width > 0 && rect.height > 0) {
                foundNotice = true;
                return;
              }
            }
            if (el.shadowRoot) walk(el.shadowRoot);
          }
        };
        walk(document);
        return foundNotice;
      },
      rejectReason,
      { timeout: 4000 }
    );

    assert.deepEqual(consoleErrors, [], `Unexpected console.error messages: ${consoleErrors.join('; ')}`);
    assert.deepEqual(pageErrors, [], `Unexpected pageerror exceptions: ${pageErrors.join('; ')}`);

    if (screenshotsDir) {
      const p = path.join(screenshotsDir, 'game-studio-tier2-bind-error-unlocked.png');
      await page.screenshot({ path: p, fullPage: false });
      tier2Screenshots.push(p);
    }

    return {
      status: 'passed',
      screenshots: tier2Screenshots,
      settingsDarkUnderLightHost: {
        uiBgBase: settingsAudit.uiBgBase,
        textChecked: settingsAudit.textChecked,
        minTextRatio: settingsAudit.minTextRatio,
        nonTextChecked: settingsAudit.nonTextChecked,
        minNonTextRatio: settingsAudit.minNonTextRatio,
        inlineColorVarsRemaining: settingsAudit.inlineColorVars.length,
      },
      playtestDarkUnderLightHost: {
        uiBgBase: playtestAudit.uiBgBase,
        textChecked: playtestAudit.textChecked,
        minTextRatio: playtestAudit.minTextRatio,
        nonTextChecked: playtestAudit.nonTextChecked,
        minNonTextRatio: playtestAudit.minNonTextRatio,
      },
      bindErrorUnlock: {
        lockedInert: true,
        cancelVisible: true,
        unlockedImmediately: true,
        inlineNoticeVisible: true,
      },
      consoleErrors: 0,
      pageErrors: 0,
    };
  } finally {
    await browser.close();
    await new Promise((resolve) => server.close(resolve));
  }
}

let tier2 = null;
let tier2Error = null;
if (report.ok) {
  try {
    tier2 = await runTier2ChromiumComplianceChecks();
  } catch (err) {
    tier2Error = err instanceof Error ? err.message : String(err);
  }
}

const overallOk = Boolean(report.ok && !tier2Error);

console.log(
  JSON.stringify(
    {
      ok: overallOk,
      byteSize: report.audit.byteSize,
      issues: report.audit.issues,
      browser: {
        status: report.browser.status,
        executed: report.browser.executed,
        reason: report.browser.reason,
        details: report.browser.details,
        screenshots: report.browser.screenshots,
        videos: report.browser.videos,
      },
      tier2Compliance: tier2Error ? { status: 'failed', error: tier2Error } : tier2,
    },
    null,
    2
  )
);

if (!overallOk) {
  process.exit(1);
}
