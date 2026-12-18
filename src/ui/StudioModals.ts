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

import type {
  AppSettingsOutput,
  EnvStatus,
  PlaytestStatePayload,
} from '../utils/api.ts';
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
  preferencesPath?: string;
  envStatus?: EnvStatus;
  appSettings?: AppSettingsOutput | null;
  initialTab?: 'general' | 'ai' | 'compiler';
  refreshState?: () => Promise<PlaytestStatePayload | undefined>;
  onPkgChange: (pkg: string) => Promise<void> | void;
  onDvrDurationChange: (sec: number) => Promise<void> | void;
  onMutedChange: (muted: boolean) => Promise<void> | void;
  onThemeChange: (theme: StudioThemePreference) => Promise<void> | void;
  onOpenAuthSetup: () => void;
}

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

function formatBackendPill(
  appSettings?: AppSettingsOutput | null,
  env?: EnvStatus
): { label: string; ok: boolean; detail: string } {
  if (appSettings?.auth) {
    const { configured, backend, project, location, detail } = appSettings.auth;
    if (backend === 'gemini_enterprise') {
      const summary =
        detail ||
        (project ? `Project ${project} (${location || 'global'})` : 'Vertex AI / Gemini Enterprise');
      return { label: configured ? 'Enterprise / ADC' : 'Not configured', ok: configured, detail: summary };
    }
    if (backend === 'gemini_api') {
      return {
        label: configured ? 'Gemini API' : 'Not configured',
        ok: configured,
        detail: detail || 'Gemini API key configured.',
      };
    }
    return {
      label: 'Not configured',
      ok: false,
      detail: detail || 'Choose Enterprise / ADC or Gemini API key to enable AI media tools.',
    };
  }
  const ok = Boolean(env?.genAiConfigured);
  return {
    label: env?.genAiMode || 'Checking...',
    ok,
    detail: env?.genAiDetail || '',
  };
}

/**
 * Single native <dialog closedby="any"> Settings modal (Cmd+,) with General, AI, and Compiler tabs:
 *   - General: active workspace Go package and personal ergonomics
 *   - AI: compact AI Authentication card with Configure AI support launcher
 *   - Compiler: Go WebAssembly toolchain status
 */
export function openStudioSettingsDialog(options: StudioSettingsDialogOptions): void {
  const existing = document.getElementById('studio-settings-dialog') as HTMLDialogElement | null;
  if (existing) {
    existing.close();
    existing.remove();
  }

  const dialog = document.createElement('dialog');
  dialog.id = 'studio-settings-dialog';
  dialog.className = 'studio-dialog';
  dialog.setAttribute('closedby', 'any');
  dialog.setAttribute('aria-labelledby', 'studio-settings-title');

  const wsName = workspaceBaseName(options.workspace);
  const env = options.envStatus;
  const authSummary = formatBackendPill(options.appSettings, env);
  const goToolchain = options.appSettings?.go_toolchain || env?.goToolchain || 'Checking...';
  const wasmReady = options.appSettings?.wasm_ready ?? env?.wasmReady ?? false;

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

  dialog.innerHTML = `
    <div class="dialog-header">
      <div class="dialog-title" id="studio-settings-title">
        ${renderBrandLogoSvg(20, 'set')}
        <span>Game Studio Settings</span>
      </div>
      <button type="button" class="icon-btn" id="btn-settings-close" aria-label="Close settings">
        ${ICONS.close}
      </button>
    </div>

    <div class="settings-tabs-bar" role="tablist" aria-label="Settings sections">
      <button type="button" role="tab" id="tab-settings-general" class="settings-tab-btn" data-settings-tab="general" aria-selected="${String(activeTab === 'general')}" aria-controls="panel-settings-general">General</button>
      <button type="button" role="tab" id="tab-settings-ai" class="settings-tab-btn" data-settings-tab="ai" aria-selected="${String(activeTab === 'ai')}" aria-controls="panel-settings-ai">AI</button>
      <button type="button" role="tab" id="tab-settings-compiler" class="settings-tab-btn" data-settings-tab="compiler" aria-selected="${String(activeTab === 'compiler')}" aria-controls="panel-settings-compiler">Compiler</button>
    </div>

    <div class="dialog-body">
      <div id="panel-settings-general" class="settings-tab-panel" role="tabpanel" aria-labelledby="tab-settings-general"${activeTab === 'general' ? '' : ' hidden'}>
        <section class="settings-section" aria-label="Workspace">
          <div class="settings-section-title">Workspace</div>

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

        <section class="settings-section" aria-label="Preferences">
          <div class="settings-section-title">Preferences</div>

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
        <section class="settings-section" aria-label="AI authentication">
          <div class="settings-section-title">AI Authentication</div>
          <div class="env-status-card" id="settings-ai-auth-card">
            <div class="env-status-row">
              <span class="env-status-label">Backend</span>
              <span data-env-genai-pill class="env-status-pill ${authSummary.ok ? 'ok' : ''}">${escapeHtml(authSummary.label)}</span>
            </div>
            <p data-env-genai-detail class="env-status-hint"${authSummary.detail ? '' : ' hidden'}>${escapeHtml(authSummary.detail)}</p>

            <div class="settings-mcp-actions">
              <button type="button" class="btn btn-sm btn-primary" id="btn-configure-ai-support">
                <span>Configure AI support</span>
              </button>
            </div>
          </div>
        </section>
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
    </div>

    <div class="dialog-footer">
      <div class="dialog-save-status" id="settings-save-status">
        ${ICONS.check}
        <span id="settings-save-status-text">Saved</span>
      </div>
      <button type="button" class="btn btn-sm btn-primary" id="btn-settings-done">Done</button>
    </div>
  `;

  document.body.appendChild(dialog);

  const statusTextEl = dialog.querySelector('#settings-save-status-text') as HTMLElement | null;
  const setStatus = (msg: string) => {
    if (statusTextEl) statusTextEl.textContent = msg;
  };

  const tabButtons = dialog.querySelectorAll<HTMLButtonElement>('[data-settings-tab]');
  const generalPanel = dialog.querySelector('#panel-settings-general') as HTMLElement | null;
  const aiPanel = dialog.querySelector('#panel-settings-ai') as HTMLElement | null;
  const compilerPanel = dialog.querySelector('#panel-settings-compiler') as HTMLElement | null;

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

  const updateEnvDom = (nextEnv?: EnvStatus) => {
    if (!nextEnv) return;
    const summary = formatBackendPill(undefined, nextEnv);
    const genaiPill = dialog.querySelector('[data-env-genai-pill]') as HTMLElement | null;
    const genaiDetail = dialog.querySelector('[data-env-genai-detail]') as HTMLElement | null;
    const goPill = dialog.querySelector('[data-env-go-pill]') as HTMLElement | null;
    if (genaiPill) {
      genaiPill.textContent = summary.label;
      genaiPill.className = `env-status-pill ${summary.ok ? 'ok' : ''}`;
    }
    if (genaiDetail) {
      genaiDetail.textContent = summary.detail;
      genaiDetail.hidden = !summary.detail;
    }
    if (goPill) {
      goPill.textContent = nextEnv.goToolchain || 'Unknown';
      goPill.className = `env-status-pill ${nextEnv.wasmReady ? 'ok' : 'warn'}`;
    }
  };

  const closeDialog = () => {
    if (dialog.open) dialog.close();
  };

  dialog.addEventListener('close', () => {
    dialog.remove();
  });

  // Fallback backdrop click dismissal for browsers without native closedby="any" support.
  if (!('closedBy' in HTMLDialogElement.prototype)) {
    dialog.addEventListener('click', (event) => {
      if (event.target !== dialog) return;
      const rect = dialog.getBoundingClientRect();
      const isDialogContent =
        rect.top <= event.clientY &&
        event.clientY <= rect.top + rect.height &&
        rect.left <= event.clientX &&
        event.clientX <= rect.left + rect.width;
      if (isDialogContent) return;
      closeDialog();
    });
  }

  dialog.querySelector('#btn-settings-close')?.addEventListener('click', closeDialog);
  dialog.querySelector('#btn-settings-done')?.addEventListener('click', closeDialog);

  dialog.querySelector('#btn-configure-ai-support')?.addEventListener('click', () => {
    closeDialog();
    options.onOpenAuthSetup();
  });

  const pkgSelect = dialog.querySelector('#settings-pkg-select') as HTMLSelectElement | null;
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

  const dvrButtons = dialog.querySelectorAll<HTMLButtonElement>('[data-dvr-sec]');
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

  const mutedCheckbox = dialog.querySelector('#settings-muted-checkbox') as HTMLInputElement | null;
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

  const themeButtons = dialog.querySelectorAll<HTMLButtonElement>('[data-theme-pref]');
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

  dialog.showModal();

  if (options.refreshState) {
    void options
      .refreshState()
      .then((fresh) => {
        if (!dialog.isConnected || !fresh) return;
        updateEnvDom(fresh.envStatus);
      })
      .catch(() => {
        // Non-fatal: keep cached status displayed
      });
  }
}
