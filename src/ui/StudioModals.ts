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
  renderWorkspaceOverrideIndicator,
  type SettingsDialogHandle,
} from '@danicat/mcp-app-kit-ui/settings-dialog';
import {
  getScopedSettingValue,
  isWorkspaceOverridden,
  type SettingsScope,
  type TwoTierSettingsSnapshot,
} from '@danicat/mcp-app-kit-ui/settings';
import {
  toAuthStatusSnapshot,
  type AppSettingsOutput,
  type GameStudioPreferences,
} from '../utils/api.ts';
import type { StudioThemePreference } from '../utils/mcpApp.ts';
import { StudioNotifier } from './PlaytestStudioUI.ts';
import { ICONS } from './icons.ts';

export interface StudioSettingsDialogOptions {
  workspaceBound: boolean;
  workspaceLabel?: string;
  packages: string[];
  settingsSnapshot: TwoTierSettingsSnapshot<GameStudioPreferences>;
  appSettings?: AppSettingsOutput | null;
  refreshAppSettings?: () => Promise<AppSettingsOutput | undefined>;
  refreshPreferences?: () => Promise<TwoTierSettingsSnapshot<GameStudioPreferences> | undefined>;
  onSaveSetting: (
    scope: SettingsScope,
    patch: Partial<Record<keyof GameStudioPreferences, unknown>>
  ) => Promise<TwoTierSettingsSnapshot<GameStudioPreferences>>;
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

export function isStudioSettingsDialogOpen(): boolean {
  return Boolean(activeSettingsDialog?.dialog.open);
}

export function closeStudioSettingsDialog(): void {
  if (activeSettingsDialog) {
    activeSettingsDialog.close();
  }
}

/**
 * Shadow-DOM native `<dialog closedby="any">` Settings modal (Cmd+,) built on
 * `@danicat/mcp-app-kit-ui/settings-dialog` with two-tier preference scopes
 * (`General` + `This Workspace` overrides) and the built-in App AI status card.
 */
export function openStudioSettingsDialog(options: StudioSettingsDialogOptions): void {
  if (activeSettingsDialog) {
    activeSettingsDialog.destroy();
    activeSettingsDialog = null;
  }

  let snapshot = options.settingsSnapshot;
  let activeScope: SettingsScope = 'global';
  let statusMessage = 'Saved';

  const handle = createSettingsDialog({
    title: 'Game Studio Settings',
    titleId: 'studio-settings-title',
    bindShortcut: false,
    mountParent: document.body,
    onConfigureAuth: () => {
      options.onOpenAuthSetup();
    },
    scopes: {
      workspaceBound: options.workspaceBound,
      workspaceLabel: options.workspaceLabel,
      initialScope: 'global',
      onScopeChange: (nextScope) => {
        activeScope = nextScope;
        renderPreferencesBody();
      },
    },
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

  handle.setAuthStatus(toAuthStatusSnapshot(options.appSettings), () => {
    options.onOpenAuthSetup();
  });

  const dvrChoices = [10, 30, 60, 120];
  const pkgChoices = Array.from(
    new Set(['.', ...(options.packages || [])].map((p) => (p || '.').trim() || '.'))
  );

  const setStatus = (msg: string) => {
    statusMessage = msg;
    const statusTextEl = body.querySelector('#settings-save-status-text') as HTMLElement | null;
    if (statusTextEl) {
      statusTextEl.textContent = msg;
    }
  };

  const applySave = async (
    scope: SettingsScope,
    patch: Partial<Record<keyof GameStudioPreferences, unknown>>,
    successLabel = 'Saved'
  ) => {
    setStatus('Saving...');
    try {
      snapshot = await options.onSaveSetting(scope, patch);
      setStatus(successLabel);
      renderPreferencesBody();
    } catch (err: any) {
      setStatus('Save failed');
      StudioNotifier.error('Failed to save preference', err?.message || String(err));
    }
  };

  const handleResetKey = async (key: keyof GameStudioPreferences & string) => {
    if (!snapshot.workspaceBound) return;
    await applySave('workspace', { [key]: null }, 'Reset to General');
  };

  const renderPreferencesBody = () => {
    const currentPkg = String(getScopedSettingValue(snapshot, activeScope, 'defaultPkg') || '.');
    const currentDvr = Number(getScopedSettingValue(snapshot, activeScope, 'dvrDurationSec') || 30);
    const currentMuted = Boolean(getScopedSettingValue(snapshot, activeScope, 'muted'));
    const currentTheme = (getScopedSettingValue(snapshot, activeScope, 'theme') ||
      'host') as StudioThemePreference;

    body.innerHTML = `
      <div class="studio-settings-body">
        <section class="settings-section" aria-label="Preferences">
          <div class="settings-section-title">${activeScope === 'workspace' ? 'Workspace Overrides' : 'Preferences'}</div>

          <div class="settings-pref-item" data-pref-key="defaultPkg">
            <label class="settings-row" for="settings-default-pkg">
              <span>Game package</span>
              <input
                type="text"
                id="settings-default-pkg"
                class="settings-text-input settings-pkg-input mono"
                list="settings-pkg-datalist"
                value="${escapeAttr(currentPkg)}"
                placeholder="."
                aria-label="Default Go main package"
                spellcheck="false"
              />
              <datalist id="settings-pkg-datalist">
                ${pkgChoices.map((p) => `<option value="${escapeAttr(p)}"></option>`).join('')}
              </datalist>
            </label>
            <div class="settings-override-slot" data-override-slot="defaultPkg"></div>
          </div>

          <div class="settings-pref-item" data-pref-key="dvrDurationSec">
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
            <div class="settings-override-slot" data-override-slot="dvrDurationSec"></div>
          </div>

          <div class="settings-pref-item" data-pref-key="muted">
            <label class="settings-row" for="settings-muted-checkbox">
              <span>Start muted</span>
              <input
                type="checkbox"
                id="settings-muted-checkbox"
                class="settings-checkbox"
                ${currentMuted ? 'checked' : ''}
              />
            </label>
            <div class="settings-override-slot" data-override-slot="muted"></div>
          </div>

          <div class="settings-pref-item" data-pref-key="theme">
            <div class="settings-row">
              <span>Theme</span>
              <div class="seg-control" role="group" aria-label="Theme preference">
                <button type="button" class="seg-btn" data-theme-pref="host" aria-pressed="${String(currentTheme === 'host')}">Follow Host</button>
                <button type="button" class="seg-btn" data-theme-pref="light" aria-pressed="${String(currentTheme === 'light')}">Light</button>
                <button type="button" class="seg-btn" data-theme-pref="dark" aria-pressed="${String(currentTheme === 'dark')}">Dark</button>
              </div>
            </div>
            <div class="settings-override-slot" data-override-slot="theme"></div>
          </div>
        </section>

        <div class="settings-footer-row">
          <div class="dialog-save-status" id="settings-save-status">
            ${ICONS.check}
            <span id="settings-save-status-text">${escapeHtml(statusMessage)}</span>
          </div>
          <button type="button" class="btn btn-sm btn-primary" id="btn-settings-done">Done</button>
        </div>
      </div>
    `;

    const keys: Array<'defaultPkg' | 'dvrDurationSec' | 'muted' | 'theme'> = [
      'defaultPkg',
      'dvrDurationSec',
      'muted',
      'theme',
    ];
    for (const key of keys) {
      const slot = body.querySelector(`[data-override-slot="${key}"]`) as HTMLElement | null;
      if (!slot) continue;
      const overridden = isWorkspaceOverridden(snapshot, key);
      const indicator = renderWorkspaceOverrideIndicator(overridden, () => {
        void handleResetKey(key);
      });
      slot.innerHTML = '';
      slot.appendChild(indicator);
    }

    const pkgInput = body.querySelector('#settings-default-pkg') as HTMLInputElement | null;
    if (pkgInput) {
      const commitPkg = () => {
        const nextPkg = pkgInput.value.trim() || '.';
        if (nextPkg === currentPkg) return;
        void applySave(activeScope, { defaultPkg: nextPkg });
      };
      pkgInput.addEventListener('change', commitPkg);
      pkgInput.addEventListener('keydown', (e) => {
        if (e.key === 'Enter') {
          e.preventDefault();
          commitPkg();
        }
      });
    }

    body.querySelectorAll<HTMLButtonElement>('[data-dvr-sec]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const sec = Number(btn.dataset.dvrSec || '30');
        if (!Number.isFinite(sec) || sec === currentDvr) return;
        void applySave(activeScope, { dvrDurationSec: sec });
      });
    });

    const mutedCheckbox = body.querySelector('#settings-muted-checkbox') as HTMLInputElement | null;
    mutedCheckbox?.addEventListener('change', () => {
      void applySave(activeScope, { muted: mutedCheckbox.checked });
    });

    body.querySelectorAll<HTMLButtonElement>('[data-theme-pref]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const next = (btn.dataset.themePref as StudioThemePreference) || 'host';
        if (next === currentTheme) return;
        void applySave(activeScope, { theme: next });
      });
    });

    body.querySelector('#btn-settings-done')?.addEventListener('click', () => {
      handle.close();
    });
  };

  renderPreferencesBody();
  handle.open();

  if (options.refreshAppSettings) {
    void options
      .refreshAppSettings()
      .then((fresh) => {
        if (!dialog.isConnected || !fresh) return;
        handle.setAuthStatus(toAuthStatusSnapshot(fresh), () => {
          options.onOpenAuthSetup();
        });
      })
      .catch(() => {
        // Non-fatal: keep cached App AI status displayed
      });
  }

  if (options.refreshPreferences) {
    void options
      .refreshPreferences()
      .then((freshSnapshot) => {
        if (!dialog.isConnected || !freshSnapshot) return;
        snapshot = freshSnapshot;
        handle.setWorkspaceBound(freshSnapshot.workspaceBound, options.workspaceLabel);
        renderPreferencesBody();
      })
      .catch(() => {
        // Non-fatal: keep cached preferences displayed
      });
  }
}
