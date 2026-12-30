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

export interface SessionBridgeCommand {
  id: string;
  action: string;
  params?: Record<string, unknown>;
}

export interface SessionBridgeOptions {
  origin: string;
  token: string;
  clientId?: string;
  clientKind: 'ui' | 'headless';
  mode: 'copilot' | 'headless';
  workspace?: string;
  pkg?: string;
  buildId?: string;
  demo?: boolean;
  onCommand: (
    action: string,
    params: Record<string, unknown>
  ) => Promise<Record<string, unknown>>;
}

function makeClientId(prefix: string): string {
  const rand =
    typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function'
      ? crypto.randomUUID().slice(0, 12)
      : Math.random().toString(36).slice(2, 14);
  return `${prefix}-${rand}`;
}

/**
 * Long-polling loopback HTTP client connecting either the live Playtest Studio UI
 * side panel or a headless Chromium host to the Go MCP server's SessionBridge.
 */
export class PlaytestSessionBridgeClient {
  private readonly opts: SessionBridgeOptions;
  private readonly clientId: string;
  private abortController: AbortController | null = null;
  private running = false;
  private pagehideHandler: (() => void) | null = null;

  constructor(opts: SessionBridgeOptions) {
    this.opts = opts;
    this.clientId = (opts.clientId || '').trim() || makeClientId(opts.clientKind);
  }

  public getClientId(): string {
    return this.clientId;
  }

  public getOrigin(): string {
    return this.opts.origin;
  }

  public getToken(): string {
    return this.opts.token;
  }

  private headers(): Record<string, string> {
    return {
      Authorization: `Bearer ${this.opts.token}`,
      'X-Playtest-Token': this.opts.token,
      'Content-Type': 'application/json',
    };
  }

  private async register(): Promise<void> {
    const res = await fetch(`${this.opts.origin}/playtest/session/register`, {
      method: 'POST',
      headers: this.headers(),
      body: JSON.stringify({
        clientId: this.clientId,
        clientKind: this.opts.clientKind,
        mode: this.opts.mode,
        workspace: this.opts.workspace || '',
        pkg: this.opts.pkg || '',
        buildId: this.opts.buildId || '',
        demo: Boolean(this.opts.demo),
      }),
      signal: this.abortController?.signal,
    });
    if (!res.ok) {
      throw new Error(`Session bridge register failed (HTTP ${res.status})`);
    }
  }

  private async sendReply(
    id: string,
    ok: boolean,
    result?: Record<string, unknown>,
    error?: string
  ): Promise<void> {
    await fetch(`${this.opts.origin}/playtest/session/reply`, {
      method: 'POST',
      headers: this.headers(),
      body: JSON.stringify({
        id,
        ok,
        error: error || undefined,
        result: result ?? undefined,
      }),
      signal: this.abortController?.signal,
    });
  }

  public async start(): Promise<void> {
    if (this.running) return;
    this.running = true;
    this.abortController = new AbortController();

    this.pagehideHandler = () => {
      this.stop();
    };
    window.addEventListener('pagehide', this.pagehideHandler);

    await this.register();
    void this.pollLoop();
  }

  private async pollLoop(): Promise<void> {
    let backoffMs = 250;
    while (this.running && this.abortController && !this.abortController.signal.aborted) {
      try {
        const url = `${this.opts.origin}/playtest/session/poll?clientId=${encodeURIComponent(this.clientId)}&timeoutMs=15000`;
        const res = await fetch(url, {
          method: 'GET',
          headers: {
            Authorization: `Bearer ${this.opts.token}`,
            'X-Playtest-Token': this.opts.token,
          },
          signal: this.abortController.signal,
        });

        if (res.status === 204) {
          backoffMs = 250;
          continue;
        }
        if (res.status === 404) {
          await this.register();
          backoffMs = 250;
          continue;
        }
        if (!res.ok) {
          throw new Error(`Session poll failed (HTTP ${res.status})`);
        }

        backoffMs = 250;
        const cmd = (await res.json()) as SessionBridgeCommand;
        if (!cmd || !cmd.id || !cmd.action) {
          continue;
        }
        try {
          const result = await this.opts.onCommand(cmd.action, cmd.params || {});
          await this.sendReply(cmd.id, true, result);
        } catch (err) {
          const msg = err instanceof Error ? err.message : String(err);
          await this.sendReply(cmd.id, false, undefined, msg);
        }
      } catch (err) {
        if (!this.running || this.abortController?.signal.aborted) {
          break;
        }
        console.warn('[PlaytestSessionBridge] poll error, retrying:', err);
        await new Promise((resolve) => window.setTimeout(resolve, backoffMs));
        backoffMs = Math.min(3000, backoffMs * 2);
      }
    }
  }

  public stop(): void {
    if (!this.running) return;
    this.running = false;
    if (this.pagehideHandler) {
      window.removeEventListener('pagehide', this.pagehideHandler);
      this.pagehideHandler = null;
    }
    if (this.abortController) {
      this.abortController.abort();
      this.abortController = null;
    }
    try {
      void fetch(`${this.opts.origin}/playtest/session/unregister`, {
        method: 'POST',
        headers: this.headers(),
        body: JSON.stringify({ clientId: this.clientId }),
        keepalive: true,
      }).catch(() => {});
    } catch {
      // Ignore teardown network errors
    }
  }
}
