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

import { runSmokeChecks } from '@danicat/mcp-app-kit-ui/smoke';

const htmlPath = 'mcp/playtest/assets/app.html';
const requireBrowser = process.env.REQUIRE_BROWSER === '1';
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
      expectText: 'Read-Only Preview',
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
      expectText: 'Game Studio Settings',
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

console.log(
  JSON.stringify(
    {
      ok: report.ok,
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
    },
    null,
    2
  )
);

if (!report.ok) {
  process.exit(1);
}
