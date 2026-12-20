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
  createSettingsDialog,
  renderAIAuthCard,
  type SettingsDialogHandle,
} from '@danicat/mcp-app-kit-ui/settings-dialog';
import { toAuthStatusSnapshot, type AppSettingsOutput } from '../utils/api.ts';
import type { StudioThemePreference } from '../utils/mcpApp.ts';
import { StudioNotifier } from './PlaytestStudioUI.ts';
import { ICONS, renderBrandLogoSvg } from './icons.ts';

export interface StudioSettingsDialogOptions {
  workspace: string;
  pkg: string;
  packages: string[];
  dvrDurationSec: number;
  muted: boolean;
  theme: StudioThemePreference;
  appSettings?: AppSettingsOutput | null;
  goToolchain?: string;
  wasmReady?: boolean;
  initialTab?: 'general' | 'ai' | 'compiler';
  refreshSettings?: () => Promise<AppSettingsOutput | undefined>;
  onPkgChange: (pkg: string) => Promise<void> | void;
  onDvrDurationChange: (sec: number) => Promise<void> | void;
  onMutedChange: (muted: boolean) => Promise<void> | void;
  onThemeChange: (theme: StudioThemePreference) => Promise<void> | void;
  onOpenAuthSetup: () => void;
}

let activeSettingsDialog: SettingsDialogHandle | null = null;

function escapeHtml(str: string): string {
  return String(str)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

function escapeAttr(str: string): string {
  return escapeHtml(str).replace(/'/g, '&#39;');
}

function workspaceBaseName(workspacePath: string): string {
  const trimmed = (workspacePath || '').trim().replace(/\/+$/, '');
  if (!trimmed) return 'No workspace';
  const parts = trimmed.split('/').filter(Boolean);
  return parts[parts.length - 1] || trimmed;
}

export function isStudioSettingsDialogOpen(): boolean {
  return Boolean(activeSettingsDialog?.dialog.open);
}

export function closeStudioSettingsDialog(): void {
  if (activeSettingsDialog) {
    activeSettingsDialog.close();
  }
}

/**
 * Single native <dialog closedby="any"> Settings modal (Cmd+,) built on
 * `@danicat/mcp-app-kit-ui/settings-dialog` with General, AI, and Compiler tabs:
 *   - General: active workspace Go package and personal ergonomics
 *   - AI: kit `renderAIAuthCard` with Configure AI support launcher
 *   - Compiler: Go WebAssembly toolchain status
 */
export function openStudioSettingsDialog(options: StudioSettingsDialogOptions): void {
  if (activeSettingsDialog) {
    activeSettingsDialog.destroy();
    activeSettingsDialog = null;
  }

  const handle = createSettingsDialog({
    title: 'Game Studio Settings',
    titleId: 'studio-settings-title',
    bindShortcut: false,
    onClose: () => {
      if (activeSettingsDialog === handle) {
        activeSettingsDialog = null;
      }
      handle.destroy();
    },
  });
  activeSettingsDialog = handle;

  const { dialog, body } = handle;
  dialog.id = 'studio-settings-dialog';
  dialog.classList.add('studio-dialog');

  const titleEl = dialog.querySelector('#studio-settings-title');
  if (titleEl) {
    titleEl.innerHTML = `${renderBrandLogoSvg(20, 'set')}<span>Game Studio Settings</span>`;
  }

  const shell = dialog.querySelector('.kit-settings-shell') as HTMLElement | null;
  const wsName = workspaceBaseName(options.workspace);
  const goToolchain = (options.goToolchain || '').trim() || 'Checking...';
  const wasmReady = Boolean(options.wasmReady);

  const pkgChoices =
    options.packages && options.packages.length > 0
      ? options.packages.includes(options.pkg)
        ? options.packages
        : [options.pkg || '.', ...options.packages]
      : [options.pkg || '.'];

  const dvrChoices = [10, 30, 60, 120];
  let currentDvr = options.dvrDurationSec;
  let currentTheme = options.theme;
  let activeTab: 'general' | 'ai' | 'compiler' =
    options.initialTab === 'ai'
      ? 'ai'
      : options.initialTab === 'compiler'
        ? 'compiler'
        : 'general';

  const tabsBar = document.createElement('div');
  tabsBar.className = 'settings-tabs-bar';
  tabsBar.setAttribute('role', 'tablist');
  tabsBar.setAttribute('aria-label', 'Settings sections');
  tabsBar.innerHTML = `
    <button type="button" role="tab" id="tab-settings-general" class="settings-tab-btn" data-settings-tab="general" aria-selected="${String(activeTab === 'general')}" aria-controls="panel-settings-general">General</button>
    <button type="button" role="tab" id="tab-settings-ai" class="settings-tab-btn" data-settings-tab="ai" aria-selected="${String(activeTab === 'ai')}" aria-controls="panel-settings-ai">AI</button>
    <button type="button" role="tab" id="tab-settings-compiler" class="settings-tab-btn" data-settings-tab="compiler" aria-selected="${String(activeTab === 'compiler')}" aria-controls="panel-settings-compiler">Compiler</button>
  `;
  if (shell) {
    shell.insertBefore(tabsBar, body);
  }

  body.innerHTML = `
    <div id="panel-settings-general" class="settings-tab-panel" role="tabpanel" aria-labelledby="tab-settings-general"${activeTab === 'general' ? '' : ' hidden'}>
      <section class="settings-section" aria-label="Active session">
        <div class="settings-section-title">Active session</div>

        <div class="settings-row">
          <span>Project</span>
          <span class="env-status-value mono">${escapeHtml(wsName)}</span>
        </div>

        <label class="settings-row">
          <span>Game package</span>
          <select id="settings-pkg-select" class="select-compact" aria-label="Game package" ${options.workspace ? '' : 'disabled'}>
            ${pkgChoices
              .map(
                (p) =>
                  `<option value="${escapeAttr(p)}" ${p === options.pkg ? 'selected' : ''}>${escapeHtml(p)}</option>`
              )
              .join('')}
          </select>
        </label>
      </section>

      <hr class="settings-divider" />

      <section class="settings-section" aria-label="Saved preferences">
        <div class="settings-section-title">Saved preferences</div>

        <div class="settings-row">
          <span>Replay clip length</span>
          <div class="seg-control" role="group" aria-label="Replay clip length">
            ${dvrChoices
              .map(
                (sec) =>
                  `<button type="button" class="seg-btn mono" data-dvr-sec="${sec}" aria-pressed="${String(currentDvr === sec)}">${sec}s</button>`
              )
              .join('')}
          </div>
        </div>

        <label class="settings-row">
          <span>Start muted</span>
          <input type="checkbox" id="settings-muted-checkbox" class="settings-checkbox" ${options.muted ? 'checked' : ''} />
        </label>

        <div class="settings-row">
          <span>Theme</span>
          <div class="seg-control" role="group" aria-label="Theme preference">
            <button type="button" class="seg-btn" data-theme-pref="host" aria-pressed="${String(currentTheme === 'host')}">Follow Host</button>
            <button type="button" class="seg-btn" data-theme-pref="light" aria-pressed="${String(currentTheme === 'light')}">Light</button>
            <button type="button" class="seg-btn" data-theme-pref="dark" aria-pressed="${String(currentTheme === 'dark')}">Dark</button>
          </div>
        </div>
      </section>
    </div>

    <div id="panel-settings-ai" class="settings-tab-panel" role="tabpanel" aria-labelledby="tab-settings-ai"${activeTab === 'ai' ? '' : ' hidden'}>
      <div id="settings-ai-auth-slot"></div>
    </div>

    <div id="panel-settings-compiler" class="settings-tab-panel" role="tabpanel" aria-labelledby="tab-settings-compiler"${activeTab === 'compiler' ? '' : ' hidden'}>
      <section class="settings-section" aria-label="Go compiler">
        <div class="settings-section-title">Go Compiler</div>
        <div class="env-status-card">
          <div class="env-status-row">
            <span class="env-status-label">WebAssembly</span>
            <span data-env-go-pill class="env-status-pill ${wasmReady ? 'ok' : 'warn'}">${escapeHtml(goToolchain)}</span>
          </div>
        </div>
      </section>
    </div>
  `;

  const footer = document.createElement('div');
  footer.className = 'dialog-footer';
  footer.innerHTML = `
    <div class="dialog-save-status" id="settings-save-status">
      ${ICONS.check}
      <span id="settings-save-status-text">Saved</span>
    </div>
    <button type="button" class="btn btn-sm btn-primary" id="btn-settings-done">Done</button>
  `;
  if (shell) {
    shell.appendChild(footer);
  }

  const aiAuthSlot = body.querySelector('#settings-ai-auth-slot') as HTMLElement | null;
  const mountAIAuthCard = (nextSettings?: AppSettingsOutput | null) => {
    if (!aiAuthSlot) return;
    aiAuthSlot.innerHTML = '';
    const card = renderAIAuthCard(toAuthStatusSnapshot(nextSettings), () => {
      handle.close();
      options.onOpenAuthSetup();
    });
    aiAuthSlot.appendChild(card);
  };
  mountAIAuthCard(options.appSettings);

  const statusTextEl = footer.querySelector('#settings-save-status-text') as HTMLElement | null;
  const setStatus = (msg: string) => {
    if (statusTextEl) statusTextEl.textContent = msg;
  };

  const tabButtons = tabsBar.querySelectorAll<HTMLButtonElement>('[data-settings-tab]');
  const generalPanel = body.querySelector('#panel-settings-general') as HTMLElement | null;
  const aiPanel = body.querySelector('#panel-settings-ai') as HTMLElement | null;
  const compilerPanel = body.querySelector('#panel-settings-compiler') as HTMLElement | null;

  const setActiveTab = (nextTab: 'general' | 'ai' | 'compiler') => {
    activeTab = nextTab;
    tabButtons.forEach((btn) => {
      const isSelected = btn.dataset.settingsTab === activeTab;
      btn.setAttribute('aria-selected', String(isSelected));
    });
    if (generalPanel) generalPanel.hidden = activeTab !== 'general';
    if (aiPanel) aiPanel.hidden = activeTab !== 'ai';
    if (compilerPanel) compilerPanel.hidden = activeTab !== 'compiler';
  };

  tabButtons.forEach((btn) => {
    btn.addEventListener('click', () => {
      const raw = btn.dataset.settingsTab;
      const target = raw === 'ai' ? 'ai' : raw === 'compiler' ? 'compiler' : 'general';
      setActiveTab(target);
    });
  });

  footer.querySelector('#btn-settings-done')?.addEventListener('click', () => {
    handle.close();
  });

  const pkgSelect = body.querySelector('#settings-pkg-select') as HTMLSelectElement | null;
  pkgSelect?.addEventListener('change', async () => {
    setStatus('Updating...');
    try {
      await options.onPkgChange(pkgSelect.value);
      setStatus('Updated');
    } catch (err: any) {
      setStatus('Update failed');
      StudioNotifier.error('Failed to change package', err?.message || String(err));
    }
  });

  const dvrButtons = body.querySelectorAll<HTMLButtonElement>('[data-dvr-sec]');
  dvrButtons.forEach((btn) => {
    btn.addEventListener('click', async () => {
      const sec = Number(btn.dataset.dvrSec || '30');
      if (!Number.isFinite(sec) || sec === currentDvr) return;
      currentDvr = sec;
      dvrButtons.forEach((b) => b.setAttribute('aria-pressed', String(Number(b.dataset.dvrSec) === sec)));
      setStatus('Saving...');
      try {
        await options.onDvrDurationChange(sec);
        setStatus('Saved');
      } catch (err: any) {
        setStatus('Save failed');
        StudioNotifier.error('Failed to update replay clip length', err?.message || String(err));
      }
    });
  });

  const mutedCheckbox = body.querySelector('#settings-muted-checkbox') as HTMLInputElement | null;
  mutedCheckbox?.addEventListener('change', async () => {
    setStatus('Saving...');
    try {
      await options.onMutedChange(mutedCheckbox.checked);
      setStatus('Saved');
    } catch (err: any) {
      setStatus('Save failed');
      StudioNotifier.error('Failed to update mute setting', err?.message || String(err));
    }
  });

  const themeButtons = body.querySelectorAll<HTMLButtonElement>('[data-theme-pref]');
  themeButtons.forEach((btn) => {
    btn.addEventListener('click', async () => {
      const next = (btn.dataset.themePref as StudioThemePreference) || 'host';
      if (next === currentTheme) return;
      currentTheme = next;
      themeButtons.forEach((b) => b.setAttribute('aria-pressed', String(b.dataset.themePref === next)));
      setStatus('Saving...');
      try {
        await options.onThemeChange(next);
        setStatus('Saved');
      } catch (err: any) {
        setStatus('Save failed');
        StudioNotifier.error('Failed to update theme', err?.message || String(err));
      }
    });
  });

  handle.open();

  if (options.refreshSettings) {
    void options
      .refreshSettings()
      .then((fresh) => {
        if (!dialog.isConnected || !fresh) return;
        mountAIAuthCard(fresh);
      })
      .catch(() => {
        // Non-fatal: keep cached status displayed
      });
  }
}
