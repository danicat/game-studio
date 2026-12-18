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
  appConfigureEnterpriseAuth,
  appRefreshAuth,
  type AppSettingsOutput,
} from '../utils/api.ts';
import { ICONS, renderBrandLogoSvg } from './icons.ts';

export interface AuthSetupViewCallbacks {
  onInteractionStart: () => void;
  onSettingsUpdated: (settings: AppSettingsOutput) => void;
  onContinue: () => void;
  onCancel?: () => void;
}

function escapeHtml(str: string): string {
  return String(str)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

async function copyTextToClipboard(text: string): Promise<boolean> {
  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Fall through to execCommand fallback inside sandboxed iframes
    }
  }
  try {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand('copy');
    ta.remove();
    return ok;
  } catch {
    return false;
  }
}

/**
 * Centered 2-tab Configure AI support screen (Enterprise / ADC vs. API Key)
 * with orthogonal single-purpose buttons and zero silent auto-close.
 */
export class AuthSetupView {
  private readonly hostEl: HTMLElement;
  private readonly callbacks: AuthSetupViewCallbacks;

  private activeTab: 'enterprise' | 'apikey' = 'enterprise';
  private settings: AppSettingsOutput | null = null;
  private canCancel = false;
  private visible = false;
  private enterpriseVerified = false;
  private apiKeyVerified = false;
  private busy = false;
  private projectDraft = '';
  private locationDraft = 'global';
  private enterpriseStatus: { kind: 'idle' | 'info' | 'ok' | 'err'; text: string } = {
    kind: 'idle',
    text: '',
  };
  private apiKeyStatus: { kind: 'idle' | 'info' | 'ok' | 'err'; text: string } = {
    kind: 'idle',
    text: '',
  };
  private copiedTimer: ReturnType<typeof setTimeout> | null = null;
  private copiedPath = false;

  constructor(hostEl: HTMLElement, callbacks: AuthSetupViewCallbacks) {
    this.hostEl = hostEl;
    this.callbacks = callbacks;
  }

  public isVisible(): boolean {
    return this.visible;
  }

  public open(settings: AppSettingsOutput, options?: { canCancel?: boolean }): void {
    this.settings = settings;
    this.canCancel = Boolean(options?.canCancel);
    this.projectDraft = settings.auth?.project || '';
    this.locationDraft = settings.auth?.location || 'global';
    this.activeTab = settings.auth?.backend === 'gemini_api' ? 'apikey' : 'enterprise';
    this.enterpriseVerified = false;
    this.apiKeyVerified = false;
    this.enterpriseStatus = { kind: 'idle', text: '' };
    this.apiKeyStatus = { kind: 'idle', text: '' };
    this.visible = true;
    this.render();
  }

  public updateSettings(settings: AppSettingsOutput): void {
    this.settings = settings;
    if (!this.projectDraft && settings.auth?.project) {
      this.projectDraft = settings.auth.project;
    }
    if (!this.locationDraft && settings.auth?.location) {
      this.locationDraft = settings.auth.location;
    }
    if (this.visible) {
      this.render();
    }
  }

  public hide(): void {
    this.visible = false;
    this.hostEl.classList.add('hidden');
    this.hostEl.innerHTML = '';
    if (this.copiedTimer) {
      clearTimeout(this.copiedTimer);
      this.copiedTimer = null;
    }
  }

  private render(): void {
    if (!this.visible) {
      this.hostEl.classList.add('hidden');
      return;
    }

    const envPath =
      this.settings?.env_path || '~/.gemini/antigravity/plugin_data/game-studio/.env';
    const envSnippet = 'GOOGLE_GENAI_USE_ENTERPRISE=false\nGEMINI_API_KEY="your-api-key"';

    this.hostEl.classList.remove('hidden');
    this.hostEl.innerHTML = `
      <div class="auth-setup-backdrop studio-stage-mat">
        <div class="auth-setup-card" role="region" aria-labelledby="auth-setup-title">
          <div class="auth-setup-header">
            <div class="auth-setup-brand">
              ${renderBrandLogoSvg(28, 'auth-setup')}
              <div>
                <h1 id="auth-setup-title" class="auth-setup-title">Configure AI support</h1>
                <p class="auth-setup-subtitle">Choose how Game Studio connects to Gemini models.</p>
              </div>
            </div>
            ${
              this.canCancel
                ? `<button type="button" class="icon-btn" id="btn-auth-setup-close" aria-label="Close AI setup">${ICONS.close}</button>`
                : ''
            }
          </div>

          <div class="settings-tabs-bar auth-setup-tabs" role="tablist" aria-label="Authentication method">
            <button
              type="button"
              role="tab"
              id="tab-auth-enterprise"
              class="settings-tab-btn"
              data-auth-tab="enterprise"
              aria-selected="${String(this.activeTab === 'enterprise')}"
              aria-controls="panel-auth-enterprise"
            >Enterprise / ADC</button>
            <button
              type="button"
              role="tab"
              id="tab-auth-apikey"
              class="settings-tab-btn"
              data-auth-tab="apikey"
              aria-selected="${String(this.activeTab === 'apikey')}"
              aria-controls="panel-auth-apikey"
            >API Key</button>
          </div>

          <div class="auth-setup-body">
            <section
              id="panel-auth-enterprise"
              class="auth-setup-panel"
              role="tabpanel"
              aria-labelledby="tab-auth-enterprise"
              ${this.activeTab === 'enterprise' ? '' : 'hidden'}
            >
              <p class="auth-setup-copy">
                Use Google Cloud Application Default Credentials after running <span class="mono">gcloud auth application-default login</span>.
              </p>

              <label class="auth-field">
                <span class="auth-field-label">Project ID</span>
                <input
                  type="text"
                  id="auth-enterprise-project"
                  class="studio-input mono"
                  placeholder="my-gcp-project"
                  value="${escapeHtml(this.projectDraft)}"
                  autocomplete="off"
                  spellcheck="false"
                  ${this.busy ? 'disabled' : ''}
                />
              </label>

              <label class="auth-field">
                <span class="auth-field-label">Location</span>
                <input
                  type="text"
                  id="auth-enterprise-location"
                  class="studio-input mono"
                  placeholder="global"
                  value="${escapeHtml(this.locationDraft)}"
                  autocomplete="off"
                  spellcheck="false"
                  ${this.busy ? 'disabled' : ''}
                />
              </label>

              <div
                id="auth-enterprise-status"
                class="auth-status-banner auth-status-${this.enterpriseStatus.kind}"
                role="status"
                aria-live="polite"
                ${this.enterpriseStatus.text ? '' : 'hidden'}
              >${escapeHtml(this.enterpriseStatus.text)}</div>

              <div class="auth-setup-actions">
                <button
                  type="button"
                  id="btn-auth-enterprise-save"
                  class="btn btn-sm btn-outline"
                  ${this.busy ? 'disabled' : ''}
                >Save</button>
                <button
                  type="button"
                  id="btn-auth-enterprise-test"
                  class="btn btn-sm btn-outline"
                  ${this.busy ? 'disabled' : ''}
                >Test</button>
                <button
                  type="button"
                  id="btn-auth-enterprise-continue"
                  class="btn btn-sm btn-primary"
                  ${this.busy || !this.enterpriseVerified ? 'disabled' : ''}
                >Continue</button>
              </div>
            </section>

            <section
              id="panel-auth-apikey"
              class="auth-setup-panel"
              role="tabpanel"
              aria-labelledby="tab-auth-apikey"
              ${this.activeTab === 'apikey' ? '' : 'hidden'}
            >
              <p class="auth-setup-copy">
                Save your Gemini API key in the credentials file below, then click Refresh.
              </p>

              <div class="auth-path-box">
                <div class="auth-path-header">
                  <span class="auth-field-label">Credentials file</span>
                  <button
                    type="button"
                    id="btn-auth-copy-path"
                    class="btn btn-xs btn-outline"
                  >
                    ${this.copiedPath ? ICONS.check : ICONS.copy}
                    <span>${this.copiedPath ? 'Copied' : 'Copy path'}</span>
                  </button>
                </div>
                <code id="auth-env-path" class="auth-path-value mono">${escapeHtml(envPath)}</code>
              </div>

              <div class="auth-snippet-box">
                <span class="auth-field-label">.env snippet</span>
                <pre class="auth-snippet-pre mono">${escapeHtml(envSnippet)}</pre>
              </div>

              <div
                id="auth-apikey-status"
                class="auth-status-banner auth-status-${this.apiKeyStatus.kind}"
                role="status"
                aria-live="polite"
                ${this.apiKeyStatus.text ? '' : 'hidden'}
              >${escapeHtml(this.apiKeyStatus.text)}</div>

              <div class="auth-setup-actions">
                <button
                  type="button"
                  id="btn-auth-apikey-refresh"
                  class="btn btn-sm btn-outline"
                  ${this.busy ? 'disabled' : ''}
                >Refresh</button>
                <button
                  type="button"
                  id="btn-auth-apikey-continue"
                  class="btn btn-sm btn-primary"
                  ${this.busy || !this.apiKeyVerified ? 'disabled' : ''}
                >Continue</button>
              </div>
            </section>
          </div>
        </div>
      </div>
    `;

    this.bindEvents(envPath);
  }

  private bindEvents(envPath: string): void {
    this.hostEl.querySelector('#btn-auth-setup-close')?.addEventListener('click', () => {
      if (this.canCancel) {
        this.callbacks.onCancel?.();
      }
    });

    this.hostEl.querySelectorAll<HTMLButtonElement>('[data-auth-tab]').forEach((btn) => {
      btn.addEventListener('click', () => {
        if (this.busy) return;
        const tab = btn.dataset.authTab === 'apikey' ? 'apikey' : 'enterprise';
        if (tab === this.activeTab) return;
        this.activeTab = tab;
        this.render();
      });
    });

    const projectInput = this.hostEl.querySelector('#auth-enterprise-project') as HTMLInputElement | null;
    const locationInput = this.hostEl.querySelector('#auth-enterprise-location') as HTMLInputElement | null;

    projectInput?.addEventListener('input', () => {
      this.projectDraft = projectInput.value;
      if (this.enterpriseVerified) {
        this.enterpriseVerified = false;
        const contBtn = this.hostEl.querySelector('#btn-auth-enterprise-continue') as HTMLButtonElement | null;
        if (contBtn) contBtn.disabled = true;
      }
    });

    locationInput?.addEventListener('input', () => {
      this.locationDraft = locationInput.value;
      if (this.enterpriseVerified) {
        this.enterpriseVerified = false;
        const contBtn = this.hostEl.querySelector('#btn-auth-enterprise-continue') as HTMLButtonElement | null;
        if (contBtn) contBtn.disabled = true;
      }
    });

    this.hostEl.querySelector('#btn-auth-enterprise-save')?.addEventListener('click', () => {
      void this.handleEnterpriseSave();
    });

    this.hostEl.querySelector('#btn-auth-enterprise-test')?.addEventListener('click', () => {
      void this.handleEnterpriseTest();
    });

    this.hostEl.querySelector('#btn-auth-enterprise-continue')?.addEventListener('click', () => {
      if (!this.enterpriseVerified || this.busy) return;
      this.callbacks.onContinue();
    });

    this.hostEl.querySelector('#btn-auth-copy-path')?.addEventListener('click', () => {
      void this.handleCopyPath(envPath);
    });

    this.hostEl.querySelector('#btn-auth-apikey-refresh')?.addEventListener('click', () => {
      void this.handleApiKeyRefresh();
    });

    this.hostEl.querySelector('#btn-auth-apikey-continue')?.addEventListener('click', () => {
      if (!this.apiKeyVerified || this.busy) return;
      this.callbacks.onContinue();
    });
  }

  private async handleEnterpriseSave(): Promise<void> {
    if (this.busy) return;
    this.callbacks.onInteractionStart();

    const project = this.projectDraft.trim();
    const location = this.locationDraft.trim() || 'global';
    if (!project) {
      this.enterpriseVerified = false;
      this.enterpriseStatus = { kind: 'err', text: 'Enter a Google Cloud Project ID first.' };
      this.render();
      return;
    }

    this.busy = true;
    this.enterpriseVerified = false;
    this.enterpriseStatus = { kind: 'info', text: 'Saving configuration...' };
    this.render();

    try {
      const updated = await appConfigureEnterpriseAuth({ project, location });
      this.settings = updated;
      this.projectDraft = updated.auth?.project || project;
      this.locationDraft = updated.auth?.location || location;
      this.callbacks.onSettingsUpdated(updated);
      this.enterpriseStatus = {
        kind: 'info',
        text: 'Saved. Click Test to verify your connection.',
      };
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      this.enterpriseStatus = { kind: 'err', text: msg };
    } finally {
      this.busy = false;
      this.render();
    }
  }

  private async handleEnterpriseTest(): Promise<void> {
    if (this.busy) return;
    this.callbacks.onInteractionStart();

    this.busy = true;
    this.enterpriseVerified = false;
    this.enterpriseStatus = { kind: 'info', text: 'Testing Enterprise / ADC connection...' };
    this.render();

    try {
      const fresh = await appRefreshAuth('gemini_enterprise');
      this.settings = fresh;
      this.callbacks.onSettingsUpdated(fresh);
      this.enterpriseVerified = Boolean(fresh.auth?.configured);
      this.enterpriseStatus = this.enterpriseVerified
        ? {
            kind: 'ok',
            text: fresh.auth.detail || 'Connected to Vertex AI / Gemini Enterprise.',
          }
        : {
            kind: 'err',
            text: fresh.auth?.detail || 'Enterprise credentials are not configured.',
          };
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      this.enterpriseVerified = false;
      this.enterpriseStatus = { kind: 'err', text: msg };
    } finally {
      this.busy = false;
      this.render();
    }
  }

  private async handleCopyPath(envPath: string): Promise<void> {
    const ok = await copyTextToClipboard(envPath);
    if (!ok) {
      this.apiKeyStatus = {
        kind: 'err',
        text: 'Clipboard copy is blocked here. Select and copy the path above.',
      };
      this.render();
      return;
    }
    this.copiedPath = true;
    if (this.copiedTimer) clearTimeout(this.copiedTimer);
    this.render();
    this.copiedTimer = setTimeout(() => {
      this.copiedPath = false;
      this.copiedTimer = null;
      if (this.visible) this.render();
    }, 1800);
  }

  private async handleApiKeyRefresh(): Promise<void> {
    if (this.busy) return;
    this.callbacks.onInteractionStart();

    this.busy = true;
    this.apiKeyVerified = false;
    this.apiKeyStatus = { kind: 'info', text: 'Checking API key...' };
    this.render();

    try {
      const fresh = await appRefreshAuth('gemini_api');
      this.settings = fresh;
      this.callbacks.onSettingsUpdated(fresh);
      this.apiKeyVerified = Boolean(fresh.auth?.configured);
      this.apiKeyStatus = this.apiKeyVerified
        ? {
            kind: 'ok',
            text: fresh.auth.detail || 'Connected to Gemini Developer API.',
          }
        : {
            kind: 'err',
            text: fresh.auth?.detail || 'Gemini API key is not configured.',
          };
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      this.apiKeyVerified = false;
      this.apiKeyStatus = { kind: 'err', text: msg };
    } finally {
      this.busy = false;
      this.render();
    }
  }
}
