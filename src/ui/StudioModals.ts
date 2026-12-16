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
  EnvStatus,
  OpenEnvFileResult,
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
  initialTab?: 'general' | 'ai';
  refreshState?: () => Promise<PlaytestStatePayload | undefined>;
  onPkgChange: (pkg: string) => Promise<void> | void;
  onDvrDurationChange: (sec: number) => Promise<void> | void;
  onMutedChange: (muted: boolean) => Promise<void> | void;
  onThemeChange: (theme: StudioThemePreference) => Promise<void> | void;
  onOpenEnvFile?: () => Promise<OpenEnvFileResult>;
  onReloadMcpServer?: () => Promise<PlaytestStatePayload>;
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

/**
 * Single native <dialog closedby="any"> Settings modal (Cmd+,) with General and AI & Runtime tabs:
 *   - General: active checkout Go package (in-memory) and Layer 3 ergonomics saved in preferences.json
 *   - AI & Runtime: strictly read-only Layer 1 AI Authentication card (${PLUGIN_DATA}/.env + Open .env + Refresh)
 *     and read-only Go WebAssembly toolchain status.
 * Layer 1 auth settings and secrets are never overridden or entered from the iframe.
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
  const genAiMode = env?.genAiMode || 'Checking...';
  const genAiBackend = env?.genAiBackend || 'Checking...';
  const genAiSource = env?.genAiSource || 'None';
  const genAiEnvPath = env?.genAiEnvPath || '~/.gemini/antigravity/plugin_data/agy-game-studio/.env';
  const genAiOk = Boolean(env?.genAiConfigured);
  const genAiDetail =
    env?.genAiDetail ||
    'Read-only Layer 1 credentials from ${PLUGIN_DATA}/.env (mode 0600) or process environment.';
  const goToolchain = env?.goToolchain || 'Checking...';
  const wasmReady = env?.wasmReady ?? false;
  const prefsPathHint = options.preferencesPath || '${PLUGIN_DATA}/preferences.json';

  const pkgChoices =
    options.packages && options.packages.length > 0
      ? options.packages.includes(options.pkg)
        ? options.packages
        : [options.pkg || '.', ...options.packages]
      : [options.pkg || '.'];

  const dvrChoices = [10, 30, 60, 120];
  let currentDvr = options.dvrDurationSec;
  let currentTheme = options.theme;
  let activeTab: 'general' | 'ai' = options.initialTab === 'ai' ? 'ai' : 'general';
  let isReloadingMcp = false;
  let isOpeningEnv = false;

  dialog.innerHTML = `
    <div class="dialog-header">
      <div class="dialog-title" id="studio-settings-title">
        ${renderBrandLogoSvg(18, 'set')}
        <span>Game Studio Settings</span>
      </div>
      <button type="button" class="icon-btn" id="btn-settings-close" aria-label="Close settings">
        ${ICONS.close}
      </button>
    </div>

    <div class="settings-tabs-bar" role="tablist" aria-label="Settings sections">
      <button type="button" role="tab" id="tab-settings-general" class="settings-tab-btn" data-settings-tab="general" aria-selected="${String(activeTab === 'general')}" aria-controls="panel-settings-general">General</button>
      <button type="button" role="tab" id="tab-settings-ai" class="settings-tab-btn" data-settings-tab="ai" aria-selected="${String(activeTab === 'ai')}" aria-controls="panel-settings-ai">AI &amp; Runtime</button>
    </div>

    <div class="dialog-body">
      <div id="panel-settings-general" class="settings-tab-panel" role="tabpanel" aria-labelledby="tab-settings-general"${activeTab === 'general' ? '' : ' hidden'}>
        <section class="settings-section" aria-label="Active checkout">
          <div class="settings-section-title">Active Checkout (${escapeHtml(wsName)})</div>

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
          <p class="env-status-hint">Applies only to this bound checkout in memory. Never saved across repositories.</p>
        </section>

        <hr class="settings-divider" />

        <section class="settings-section" aria-label="Personal preferences">
          <div class="settings-section-title">Preferences (preferences.json)</div>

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
          <p class="env-status-hint">Writes personal UI preferences to <span class="mono">${escapeHtml(prefsPathHint)}</span>.</p>
        </section>
      </div>

      <div id="panel-settings-ai" class="settings-tab-panel" role="tabpanel" aria-labelledby="tab-settings-ai"${activeTab === 'ai' ? '' : ' hidden'}>
        <section class="settings-section" aria-label="AI authentication">
          <div class="settings-section-title">AI Authentication (Read-Only)</div>
          <div class="env-status-card" id="settings-ai-auth-card">
            <div class="env-status-row">
              <span class="env-status-label">Status</span>
              <span data-env-genai-pill class="env-status-pill ${genAiOk ? 'ok' : ''}">${escapeHtml(genAiMode)}</span>
            </div>
            <div class="env-status-row">
              <span class="env-status-label">Active backend</span>
              <span data-env-genai-backend class="env-status-value">${escapeHtml(genAiBackend)}</span>
            </div>
            <div class="env-status-row">
              <span class="env-status-label">Resolved source</span>
              <span data-env-genai-source class="env-status-value mono">${escapeHtml(genAiSource)}</span>
            </div>
            <div class="env-status-row env-status-row-stack">
              <span class="env-status-label">.env file</span>
              <span data-env-genai-path class="env-status-path mono">${escapeHtml(genAiEnvPath)}</span>
            </div>
            <p data-env-genai-detail class="env-status-hint">${escapeHtml(genAiDetail)}</p>

            <div class="settings-mcp-actions">
              <button type="button" class="btn btn-sm btn-primary" id="btn-open-env">
                ${ICONS.folder}
                <span id="btn-open-env-label">Open .env</span>
              </button>
              <button type="button" class="btn btn-sm btn-outline" id="btn-mcp-reload">
                ${ICONS.rebuild}
                <span id="btn-mcp-reload-label">Refresh Status</span>
              </button>
            </div>
          </div>
          <p class="env-status-hint">Reads Layer 1 credentials from <span class="mono">.env</span> (mode 0600) with process environment overrides for CLI/CI. Never paste raw API keys into chat; ask chat to run <span class="mono">setup-ai</span> or edit <span class="mono">.env</span> directly.</p>
        </section>

        <hr class="settings-divider" />

        <section class="settings-section" aria-label="Go WebAssembly toolchain">
          <div class="settings-section-title">Go Compiler (Read-Only)</div>
          <div class="env-status-card">
            <div class="env-status-row">
              <span class="env-status-label">Go WebAssembly</span>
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

  const setActiveTab = (nextTab: 'general' | 'ai') => {
    activeTab = nextTab;
    tabButtons.forEach((btn) => {
      const isSelected = btn.dataset.settingsTab === activeTab;
      btn.setAttribute('aria-selected', String(isSelected));
    });
    if (generalPanel) generalPanel.hidden = activeTab !== 'general';
    if (aiPanel) aiPanel.hidden = activeTab !== 'ai';
  };

  tabButtons.forEach((btn) => {
    btn.addEventListener('click', () => {
      const target = btn.dataset.settingsTab === 'ai' ? 'ai' : 'general';
      setActiveTab(target);
    });
  });

  const openEnvBtn = dialog.querySelector('#btn-open-env') as HTMLButtonElement | null;
  const reloadMcpBtn = dialog.querySelector('#btn-mcp-reload') as HTMLButtonElement | null;

  const updateEnvDom = (nextEnv?: EnvStatus) => {
    if (!nextEnv) return;
    const genaiPill = dialog.querySelector('[data-env-genai-pill]') as HTMLElement | null;
    const genaiBackend = dialog.querySelector('[data-env-genai-backend]') as HTMLElement | null;
    const genaiSource = dialog.querySelector('[data-env-genai-source]') as HTMLElement | null;
    const genaiPath = dialog.querySelector('[data-env-genai-path]') as HTMLElement | null;
    const genaiDetail = dialog.querySelector('[data-env-genai-detail]') as HTMLElement | null;
    const goPill = dialog.querySelector('[data-env-go-pill]') as HTMLElement | null;
    if (genaiPill) {
      genaiPill.textContent = nextEnv.genAiMode || 'Not configured';
      genaiPill.className = `env-status-pill ${nextEnv.genAiConfigured ? 'ok' : ''}`;
    }
    if (genaiBackend) {
      genaiBackend.textContent = nextEnv.genAiBackend || 'Not configured';
    }
    if (genaiSource) {
      genaiSource.textContent = nextEnv.genAiSource || 'None';
    }
    if (genaiPath && nextEnv.genAiEnvPath) {
      genaiPath.textContent = nextEnv.genAiEnvPath;
    }
    if (genaiDetail) {
      genaiDetail.textContent = nextEnv.genAiDetail || '';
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
    dialog.addEventListener('click', (e) => {
      if (e.target === dialog) {
        closeDialog();
      }
    });
  }

  dialog.querySelector('#btn-settings-close')?.addEventListener('click', closeDialog);
  dialog.querySelector('#btn-settings-done')?.addEventListener('click', closeDialog);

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

  openEnvBtn?.addEventListener('click', async () => {
    if (!options.onOpenEnvFile || isOpeningEnv) return;
    isOpeningEnv = true;
    openEnvBtn.disabled = true;
    const labelEl = dialog.querySelector('#btn-open-env-label');
    if (labelEl) labelEl.textContent = 'Opening...';
    setStatus('Opening .env...');
    try {
      const res = await options.onOpenEnvFile();
      if (res.openedInHost) {
        setStatus(res.created ? 'Created & opened .env' : 'Opened .env');
        StudioNotifier.info(
          res.created
            ? 'Created mode 0600 .env template and opened it in Antigravity.'
            : 'Opened .env in Antigravity.',
          2600
        );
      } else {
        setStatus('Template ready');
        StudioNotifier.info(
          `Edit ${res.path} (mode 0600), then click Refresh Status.`,
          4200
        );
      }
    } catch (err: any) {
      setStatus('Open failed');
      StudioNotifier.error('Failed to open .env', err?.message || String(err));
    } finally {
      isOpeningEnv = false;
      openEnvBtn.disabled = false;
      if (labelEl) labelEl.textContent = 'Open .env';
    }
  });

  reloadMcpBtn?.addEventListener('click', async () => {
    if (!options.onReloadMcpServer || isReloadingMcp) return;
    isReloadingMcp = true;
    reloadMcpBtn.disabled = true;
    const labelEl = dialog.querySelector('#btn-mcp-reload-label');
    if (labelEl) labelEl.textContent = 'Refreshing...';
    setStatus('Refreshing .env...');
    try {
      const fresh = await options.onReloadMcpServer();
      updateEnvDom(fresh.envStatus);
      setStatus('Status refreshed');
      StudioNotifier.info(
        fresh.envStatus?.genAiConfigured
          ? `AI ready (${fresh.envStatus.genAiBackend}).`
          : 'Refreshed Layer 1 credentials from .env.',
        2400
      );
    } catch (err: any) {
      setStatus('Refresh failed');
      StudioNotifier.error('Failed to refresh credentials', err?.message || String(err));
    } finally {
      isReloadingMcp = false;
      reloadMcpBtn.disabled = false;
      if (labelEl) labelEl.textContent = 'Refresh Status';
    }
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
