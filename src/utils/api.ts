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
  DEFAULT_BIND_REJECT_REASON,
  formatConnectMessage,
  isScratchWorkspacePath,
} from '@danicat/mcp-app-kit-ui/bind';
import type { AuthStatusSnapshot } from '@danicat/mcp-app-kit-ui/auth-setup';
import type { FilePickerDirectoryListing } from '@danicat/mcp-app-kit-ui/file-picker';
import {
  fetchLoopback,
  LoopbackFetchError,
} from '@danicat/mcp-app-kit-ui/loopback';
import {
  resolveEffectiveSettings,
  type SettingsScope,
  type TwoTierSettingsSnapshot,
} from '@danicat/mcp-app-kit-ui/settings';
import {
  isToolbarLayout,
  type ToolbarLayout,
} from '@danicat/mcp-app-kit-ui/toolbar';
import {
  attachPlaytestContext,
  callPlaytestTool,
  clearPlaytestContext,
  getHostCapabilities,
  sendPlaytestMessage,
  type RequestOptions,
  type ResourceLink,
  type StudioThemePreference,
} from './mcpApp.ts';

export type AuthBackendId = 'gemini_enterprise' | 'gemini_api' | 'none';

export interface AuthSettingsInfo {
  configured: boolean;
  backend: AuthBackendId;
  source?: string;
  project?: string;
  location?: string;
  detail: string;
}

export interface AppSettingsOutput {
  env_path: string;
  env_exists: boolean;
  auth: AuthSettingsInfo;
}

export const DEFAULT_ENV_PATH = '~/.gemini/antigravity/plugin_data/game-studio/.env';

export function toAuthStatusSnapshot(settings?: AppSettingsOutput | null): AuthStatusSnapshot {
  return {
    configured: Boolean(settings?.auth?.configured),
    backend: settings?.auth?.backend ?? 'none',
    envPath: settings?.env_path || DEFAULT_ENV_PATH,
    envExists: Boolean(settings?.env_exists),
    source: settings?.auth?.source,
    project: settings?.auth?.project,
    location: settings?.auth?.location,
    detail: settings?.auth?.detail,
  };
}

export interface GitWorkspaceMeta {
  inGitRepo: boolean;
  repoRoot?: string;
  repoName?: string;
  branch?: string;
  isWorktree: boolean;
  relativePath?: string;
}

export interface SpriteProjectListItem {
  characterName: string;
  filename: string;
  path: string;
  relPath: string;
  style?: '2d-hd' | 'pixel-art';
  actionCount?: number;
  updatedAt?: string;
  thumbnailUrl?: string;
}

export interface WorkspaceInfo {
  workspace: string;
  pkg: string;
  packages: string[];
  hasGoMod: boolean;
  git?: GitWorkspaceMeta;
}

export interface OpenPlaytestPayload {
  workspace?: string;
  needsWorkspace?: boolean;
  bindError?: string;
  bind_error?: string;
  pkg?: string;
  packages?: string[];
  hasGoMod?: boolean;
  git?: GitWorkspaceMeta;
  workspaceSpriteProjects?: SpriteProjectListItem[];
  autoBuild?: boolean;
  muted?: boolean;
  dvrDurationSec?: number;
  theme?: StudioThemePreference;
  toolbarLayout?: ToolbarLayout;
  imageModel?: string;
  runnerOrigin?: string;
  twoTierSettings?: RawTwoTierSettingsPayload;
}

export interface PlaytestStatePayload extends OpenPlaytestPayload {
  captureUploadUrl?: string;
  uploadToken?: string;
  settings?: AppSettingsOutput;
  goToolchain?: string;
  wasmReady?: boolean;
}

export interface BuildWasmSuccess {
  ok: true;
  status: 200;
  buildId: string;
  workspace: string;
  pkg: string;
  wasmBytes: number;
  durationMs: number;
  runnerUrl: string;
  wasmUrl: string;
}

export interface BuildWasmFailure {
  ok: false;
  status: 422;
  error: string;
  compilerOutput: string;
  workspace: string;
  pkg: string;
  exitCode: number;
}

export type BuildWasmResult = BuildWasmSuccess | BuildWasmFailure;

export interface SaveCaptureResult {
  captureId: string;
  filename: string;
  mimeType: string;
  resourceUri: string;
  filePath: string;
  bytesWritten: number;
}

export interface SendBugToChatParams {
  filename?: string;
  imageDataUrl?: string;
  captureBytes?: Uint8Array;
  mimeType?: string;
  note?: string;
  consoleLogs?: string[];
  workspace?: string;
  worktreeBranch?: string;
  pkg?: string;
  frameOffset?: string;
  resolution?: string;
  nativeResolution?: string;
  scaleFactor?: number;
  clipDurationSec?: number;
  realtimeDurationSec?: number;
  exportMode?: 'realtime' | 'inspection';
  inputTimeline?: string[];
  width?: number;
  height?: number;
}

export interface SendBuildErrorToChatParams {
  buildError: string;
  note?: string;
  workspace?: string;
  worktreeBranch?: string;
  pkg?: string;
}

export interface SendStudioErrorToChatParams {
  errorTitle: string;
  errorDetail?: string;
  workspace?: string;
  worktreeBranch?: string;
}

export interface SendToChatResponse {
  success: boolean;
  mode: 'screenshot' | 'build-error' | 'studio-error';
  filePath?: string;
  filename?: string;
  resourceUri?: string;
}

export { DEFAULT_BIND_REJECT_REASON };

let activeWorkspacePath = '';
let activeWorkspaceBound = false;
let activeWorkspaceGitMeta: GitWorkspaceMeta | null = null;
const workspaceChangeListeners: Array<(workspace: string) => void> = [];

export function getWorkspacePath(): string {
  return activeWorkspacePath;
}

export function isWorkspaceBound(): boolean {
  return (
    activeWorkspaceBound &&
    Boolean(activeWorkspacePath.trim()) &&
    !isScratchWorkspacePath(activeWorkspacePath)
  );
}

export function setWorkspaceBound(bound: boolean): void {
  if (bound && isScratchWorkspacePath(activeWorkspacePath)) {
    activeWorkspaceBound = false;
    return;
  }
  activeWorkspaceBound = Boolean(bound);
}

export function getWorkspaceGitMeta(): GitWorkspaceMeta | null {
  return activeWorkspaceGitMeta;
}

export function setWorkspaceGitMeta(meta: GitWorkspaceMeta | null | undefined): void {
  activeWorkspaceGitMeta = meta ?? null;
}

export function setWorkspacePath(workspacePath: string): void {
  const trimmed = workspacePath.trim();
  if (isScratchWorkspacePath(trimmed)) {
    activeWorkspacePath = '';
    activeWorkspaceBound = false;
    activeWorkspaceGitMeta = null;
    for (const cb of workspaceChangeListeners) {
      cb('');
    }
    return;
  }
  activeWorkspacePath = trimmed;
  if (!trimmed) {
    activeWorkspaceBound = false;
    activeWorkspaceGitMeta = null;
  }
  for (const cb of workspaceChangeListeners) {
    cb(trimmed);
  }
}

export function onWorkspaceChange(cb: (workspace: string) => void): void {
  workspaceChangeListeners.push(cb);
}

function linkedWorktreeLine(explicitBranch?: string): string | null {
  const branch = (explicitBranch || '').trim();
  if (branch) {
    return `Worktree: ${branch} (linked)`;
  }
  if (activeWorkspaceGitMeta?.isWorktree) {
    return `Worktree: ${activeWorkspaceGitMeta.branch || 'detached'} (linked)`;
  }
  return null;
}

export interface PlaytestAwaitBindPayload extends OpenPlaytestPayload {
  bound: boolean;
  rejected?: boolean;
  reason?: string;
}

export function formatConnectWorkspaceMessage(bindToken: string): string {
  return formatConnectMessage('Game Studio', 'open_playtest', bindToken);
}

export async function awaitWorkspaceBind(
  bindToken: string,
  timeoutMs = 15000,
  signal?: AbortSignal
): Promise<PlaytestAwaitBindPayload> {
  return await callPlaytestTool<PlaytestAwaitBindPayload>(
    'playtest_await_bind',
    { bind_token: bindToken, timeout_ms: timeoutMs },
    signal ? { signal } : undefined
  );
}

export const DEFAULT_IMAGE_MODEL = 'gemini-nano-banana-3';

export interface GameStudioPreferences extends Record<string, unknown> {
  defaultPkg: string;
  dvrDurationSec: number;
  muted: boolean;
  theme: StudioThemePreference;
  toolbarLayout: ToolbarLayout;
  imageModel: string;
}

export const DEFAULT_GAME_STUDIO_PREFERENCES: GameStudioPreferences = {
  defaultPkg: '.',
  dvrDurationSec: 120,
  muted: false,
  theme: 'host',
  toolbarLayout: 'wrap',
  imageModel: DEFAULT_IMAGE_MODEL,
};

function sanitizePreferencesTier(
  tier: Partial<GameStudioPreferences> | null | undefined
): Partial<GameStudioPreferences> {
  if (!tier || typeof tier !== 'object') {
    return {};
  }
  const out: Partial<GameStudioPreferences> = { ...tier };
  if (out.toolbarLayout !== undefined && !isToolbarLayout(out.toolbarLayout)) {
    delete out.toolbarLayout;
  }
  if (typeof out.imageModel === 'string') {
    const trimmed = out.imageModel.trim();
    if (trimmed) {
      out.imageModel = trimmed;
    } else {
      delete out.imageModel;
    }
  } else if (out.imageModel !== undefined) {
    delete out.imageModel;
  }
  return out;
}

export interface RawTwoTierSettingsPayload {
  global?: Partial<GameStudioPreferences> | null;
  workspace?: Partial<GameStudioPreferences> | null;
  workspaceBound?: boolean;
  workspace_bound?: boolean;
  globalPath?: string;
  global_path?: string;
  workspacePath?: string;
  workspace_path?: string;
}

export function normalizeTwoTierSettingsResponse(
  raw: RawTwoTierSettingsPayload | null | undefined,
  fallbackBound: boolean
): TwoTierSettingsSnapshot<GameStudioPreferences> {
  const workspacePath = raw?.workspacePath ?? raw?.workspace_path;
  const rawBound =
    typeof raw?.workspaceBound === 'boolean'
      ? raw.workspaceBound
      : typeof raw?.workspace_bound === 'boolean'
        ? raw.workspace_bound
        : fallbackBound;
  const workspaceBound = rawBound && !isScratchWorkspacePath(workspacePath);
  return resolveEffectiveSettings<GameStudioPreferences>(
    DEFAULT_GAME_STUDIO_PREFERENCES,
    sanitizePreferencesTier(raw?.global),
    sanitizePreferencesTier(raw?.workspace),
    {
      workspaceBound,
      globalPath: raw?.globalPath ?? raw?.global_path,
      workspacePath,
    }
  );
}

export async function fetchTwoTierSettings(
  workspace?: string
): Promise<TwoTierSettingsSnapshot<GameStudioPreferences>> {
  const ws = (workspace ?? (isWorkspaceBound() ? getWorkspacePath() : '')).trim();
  const args: Record<string, unknown> = {};
  if (ws) {
    args.workspace = ws;
  }
  const raw = await callPlaytestTool<RawTwoTierSettingsPayload>('playtest_get_settings', args);
  return normalizeTwoTierSettingsResponse(raw, Boolean(ws));
}

export async function saveTwoTierSettings(params: {
  scope: SettingsScope;
  workspace?: string;
  patch: Partial<Record<keyof GameStudioPreferences, unknown>>;
}): Promise<TwoTierSettingsSnapshot<GameStudioPreferences>> {
  const ws = (params.workspace ?? (isWorkspaceBound() ? getWorkspacePath() : '')).trim();
  const args: Record<string, unknown> = {
    scope: params.scope,
    patch: params.patch,
  };
  if (ws) {
    args.workspace = ws;
  }
  const raw = await callPlaytestTool<RawTwoTierSettingsPayload>('playtest_save_settings', args);
  return normalizeTwoTierSettingsResponse(raw, Boolean(ws));
}

export interface InspectWorkspaceOutput extends WorkspaceInfo {
  workspaceSpriteProjects?: SpriteProjectListItem[];
  readOnlyPreview?: boolean;
}

export async function inspectWorkspace(
  workspace: string,
  pkg?: string,
  preview = true
): Promise<InspectWorkspaceOutput> {
  const trimmed = workspace.trim();
  if (!trimmed) {
    throw new Error('Enter a local Go game folder path under your home directory.');
  }
  const args: Record<string, unknown> = {
    workspace: trimmed,
    preview,
  };
  if (pkg && pkg.trim()) {
    args.pkg = pkg.trim();
  }
  const res = await callPlaytestTool<InspectWorkspaceOutput>('playtest_inspect_workspace', args);
  if (!res.workspace || !res.workspace.trim()) {
    throw new Error(
      `Could not open "${trimmed}" as a Go project directory. Check that the folder exists under your home directory.`
    );
  }
  return res;
}

export async function buildDemoRunnerUrl(
  dvrDurationSec = 120,
  muted = false
): Promise<{ runnerUrl: string; runnerOrigin: string }> {
  const cfg = await resolveCaptureUploadConfig();
  const origin = new URL(cfg.url).origin;
  const url = new URL('/playtest/runner', origin);
  url.searchParams.set('demo', '1');
  url.searchParams.set('dvrDurationSec', String(Math.max(5, Math.min(120, Math.round(dvrDurationSec)))));
  url.searchParams.set('muted', muted ? '1' : '0');
  url.searchParams.set('token', cfg.token);
  return {
    runnerUrl: url.toString(),
    runnerOrigin: origin,
  };
}

export async function appGetSettings(): Promise<AppSettingsOutput> {
  return await callPlaytestTool<AppSettingsOutput>('app_get_settings', {});
}

export async function appConfigureEnterpriseAuth(params: {
  project: string;
  location?: string;
}): Promise<AppSettingsOutput> {
  return await callPlaytestTool<AppSettingsOutput>('app_configure_enterprise_auth', {
    project: params.project.trim(),
    location: (params.location || 'global').trim() || 'global',
  });
}

export async function appRefreshAuth(
  expectedBackend?: 'gemini_enterprise' | 'gemini_api'
): Promise<AppSettingsOutput> {
  const args: Record<string, unknown> = {};
  if (expectedBackend) {
    args.expected_backend = expectedBackend;
  }
  return await callPlaytestTool<AppSettingsOutput>('app_refresh_auth', args);
}

export interface ListDirectoryParams {
  dirPath?: string;
  workspace?: string;
  dirsOnly?: boolean;
}

export async function listDirectory(
  params: ListDirectoryParams = {}
): Promise<FilePickerDirectoryListing> {
  const args: Record<string, unknown> = {};
  if (params.dirPath && params.dirPath.trim()) {
    args.dirPath = params.dirPath.trim();
  }
  const ws = (params.workspace ?? '').trim();
  if (ws && !isScratchWorkspacePath(ws)) {
    args.workspace = ws;
  }
  if (params.dirsOnly) {
    args.dirsOnly = true;
  }
  const res = await callPlaytestTool<FilePickerDirectoryListing>('playtest_list_directory', args);
  return {
    currentDir: typeof res?.currentDir === 'string' ? res.currentDir : '',
    parentDir: typeof res?.parentDir === 'string' ? res.parentDir : null,
    rootLabel: typeof res?.rootLabel === 'string' ? res.rootLabel : undefined,
    entries: Array.isArray(res?.entries) ? res.entries : [],
  };
}

export interface TestImageModelResponse {
  model?: string;
  verified: boolean;
  detail?: string;
  latency_ms?: number;
}

export async function testImageModel(modelId: string): Promise<TestImageModelResponse> {
  const cleanId = modelId.trim();
  if (!cleanId) {
    throw new Error('Model ID is required.');
  }
  return await callPlaytestTool<TestImageModelResponse>('playtest_test_model', {
    modelId: cleanId,
  });
}

export async function clearAttachedChatContext(): Promise<void> {
  await clearPlaytestContext();
}

export interface BuildWasmProgress {
  progress: number;
  total?: number;
  message?: string;
}

export async function buildWasm(params: {
  workspace: string;
  pkg?: string;
  preview?: boolean;
  signal?: AbortSignal;
  onProgress?: (progress: BuildWasmProgress) => void;
}): Promise<BuildWasmResult> {
  const workspace = params.workspace.trim();
  if (!workspace) {
    throw new Error('Workspace path is required to compile Go WASM.');
  }
  const pkg = params.pkg?.trim() || undefined;
  const callOptions: RequestOptions = {
    signal: params.signal,
    timeout: 120_000,
    resetTimeoutOnProgress: true,
    onprogress: params.onProgress
      ? (p) => {
          params.onProgress?.({
            progress: p.progress,
            total: p.total,
            message: p.message,
          });
        }
      : undefined,
  };
  const raw = await callPlaytestTool<Record<string, any>>(
    'playtest_build',
    {
      workspace,
      pkg,
      preview: Boolean(params.preview),
    },
    callOptions
  );

  if (raw.ok === false || raw.status === 422) {
    return {
      ok: false,
      status: 422,
      error: raw.error || 'Go WASM compilation failed',
      compilerOutput: raw.compilerOutput || raw.error || 'Unknown compilation error',
      workspace: raw.workspace || workspace,
      pkg: raw.pkg || pkg || '.',
      exitCode: typeof raw.exitCode === 'number' ? raw.exitCode : 1,
    };
  }

  return {
    ok: true,
    status: 200,
    buildId: String(raw.buildId || ''),
    workspace: String(raw.workspace || workspace),
    pkg: String(raw.pkg || pkg || '.'),
    wasmBytes: Number(raw.wasmBytes ?? 0),
    durationMs: Number(raw.durationMs ?? 0),
    runnerUrl: String(raw.runnerUrl || ''),
    wasmUrl: String(raw.wasmUrl || ''),
  };
}

export type HostHandoffMode = 'send' | 'attach';

export const GAME_STUDIO_SCRATCH_SCHEME = 'game-studio-scratch';

/**
 * Normalizes a local disk path and strips any accidental `file://` URL prefix so
 * plain-text handoffs never emit raw `file://` URLs.
 */
export function normalizeLocalFilePath(rawPath?: string): string {
  const trimmed = (rawPath || '').trim();
  if (!trimmed) return '';
  if (/^file:\/\//i.test(trimmed)) {
    try {
      const parsed = new URL(trimmed);
      if (parsed.protocol === 'file:') {
        return decodeURIComponent(parsed.pathname);
      }
    } catch {
      return trimmed.replace(/^file:\/\//i, '');
    }
  }
  return trimmed;
}

/**
 * Converts a plugin-owned scratch disk path (`.../scratch/<sessionId>/<relPath>`)
 * into its canonical MCP resource URI (`game-studio-scratch://scratch/<sessionId>/<relPath>`).
 * Returns `undefined` for user-owned workspace or `$HOME` paths.
 */
export function scratchPathToResourceUri(filePath?: string): string | undefined {
  const clean = normalizeLocalFilePath(filePath);
  if (!clean || !isScratchWorkspacePath(clean)) {
    return undefined;
  }
  const normalized = clean.replace(/\\/g, '/');
  const match = /(?:^|\/)scratch\/([^/]+)\/(.+)$/i.exec(normalized);
  if (!match) {
    return undefined;
  }
  const sessionId = match[1].trim();
  const relPath = match[2].replace(/^\/+/, '').trim();
  if (!sessionId || !relPath) {
    return undefined;
  }
  const segments = relPath.split('/').filter(Boolean);
  if (segments.length === 0 || segments.some((seg) => seg === '.' || seg === '..')) {
    return undefined;
  }
  const encodedPath = segments.map((seg) => encodeURIComponent(seg)).join('/');
  return `${GAME_STUDIO_SCRATCH_SCHEME}://scratch/${encodeURIComponent(sessionId)}/${encodedPath}`;
}

function basenameOfPathOrUri(pathOrUri: string): string {
  const clean = pathOrUri.replace(/\\/g, '/').replace(/\/+$/, '');
  const parts = clean.split('/');
  const last = parts[parts.length - 1] || clean;
  try {
    return decodeURIComponent(last);
  } catch {
    return last;
  }
}

/**
 * Canonical plain-text wire envelope for Playtest Frame (.png) and DVR MP4 captures.
 * Strictly plain text with zero Markdown syntax (`###`, `**`, backticks, or code fences).
 * Follows the one-canonical-pointer standard: staged local captures emit `File:` only
 * so Host AI can inspect PNG/MP4 directly in one file read (falling back to `Resource:`
 * only when no local `filePath` is present).
 * Send (`ui/message`) and Attach (`ui/update-model-context`) always emit distinct envelopes:
 * Send carries an immediate action request; Attach carries passive reference context.
 */
export function formatCaptureMessage(
  saved: SaveCaptureResult,
  params: SendBugToChatParams,
  mode: HostHandoffMode = 'send'
): string {
  const isMp4 =
    saved.filename.toLowerCase().endsWith('.mp4') ||
    saved.mimeType.toLowerCase() === 'video/mp4';
  const kind = isMp4 ? 'DVR MP4' : 'Playtest Frame';
  const fmt = isMp4 ? 'MP4' : 'PNG';
  const resolution = params.resolution || 'canvas';
  const frameOffset = params.frameOffset || 'live';
  const workspace = (params.workspace || getWorkspacePath()).trim();
  const pkg = params.pkg || '.';
  const note = params.note?.trim() || '';
  const cleanFilePath = normalizeLocalFilePath(saved.filePath);
  const cleanResourceUri = (saved.resourceUri || '').trim();

  const lines: string[] = [
    mode === 'attach' ? `[Game Studio · ${kind} Context]` : `[Game Studio · ${kind}]`,
  ];
  if (note) {
    lines.push(mode === 'attach' ? `Note: ${note}` : note);
  }
  lines.push('');
  if (cleanFilePath) {
    lines.push(`File: ${cleanFilePath}`);
  } else if (cleanResourceUri) {
    lines.push(`Resource: ${cleanResourceUri}`);
  }
  const wtLine = linkedWorktreeLine(params.worktreeBranch);
  if (wtLine) lines.push(wtLine);
  lines.push(`Target: ${resolution} ${fmt} (${frameOffset}) · pkg ${pkg}`);
  if (params.nativeResolution) {
    const scale =
      typeof params.scaleFactor === 'number' && params.scaleFactor > 1
        ? `${params.scaleFactor}x nearest-neighbor -> ${resolution}`
        : '1x';
    lines.push(`Native: ${params.nativeResolution} (${scale})`);
  }
  if (typeof params.clipDurationSec === 'number' && params.clipDurationSec > 0) {
    if (params.exportMode === 'inspection') {
      const rtSec =
        typeof params.realtimeDurationSec === 'number' && params.realtimeDurationSec > 0
          ? params.realtimeDurationSec
          : params.clipDurationSec / 2.5;
      lines.push(
        `Clip: ${params.clipDurationSec.toFixed(2)}s @ 24fps (2.5x slow-motion inspection of ${rtSec.toFixed(2)}s @ 60Hz, zero dropped frames)`
      );
    } else {
      lines.push(`Clip: ${params.clipDurationSec.toFixed(2)}s real-time @ 60fps`);
    }
  }
  if (workspace) {
    lines.push(`Workspace: ${workspace}`);
  }

  const inputTimeline = Array.isArray(params.inputTimeline) ? params.inputTimeline : [];
  if (inputTimeline.length > 0) {
    lines.push('', 'Input Timeline:', ...inputTimeline);
  }

  const logs = Array.isArray(params.consoleLogs) ? params.consoleLogs.slice(-50) : [];
  if (mode === 'attach') {
    lines.push(
      '',
      'Context:',
      `${kind} attached for reference in the user's next message.`,
      ...logs
    );
  } else if (logs.length > 0) {
    lines.push('', 'Context:', ...logs);
  }

  return lines.join('\n');
}

let cachedCaptureUploadUrl = '';
let cachedCaptureUploadToken = '';

export function setCaptureUploadConfig(url: string, token: string): void {
  cachedCaptureUploadUrl = url.trim();
  cachedCaptureUploadToken = token.trim();
}

export function clearCaptureUploadConfig(): void {
  cachedCaptureUploadUrl = '';
  cachedCaptureUploadToken = '';
}

export async function fetchPlaytestSessionState(
  workspace?: string,
  pkg?: string
): Promise<PlaytestStatePayload> {
  const ws = (workspace ?? getWorkspacePath()).trim();
  const args: Record<string, unknown> = {};
  if (ws) args.workspace = ws;
  if (pkg && pkg.trim()) args.pkg = pkg.trim();
  const state = await callPlaytestTool<PlaytestStatePayload>('playtest_get_state', args);
  if (typeof state.captureUploadUrl === 'string' && typeof state.uploadToken === 'string') {
    setCaptureUploadConfig(state.captureUploadUrl, state.uploadToken);
  }
  return state;
}

async function resolveCaptureUploadConfig(): Promise<{ url: string; token: string }> {
  if ((!cachedCaptureUploadUrl || !cachedCaptureUploadToken) && getHostCapabilities().canCallServerTools) {
    await fetchPlaytestSessionState();
  }
  if (!cachedCaptureUploadUrl || !cachedCaptureUploadToken) {
    throw new Error(
      'Capture HTTP upload endpoint and token were not provided by playtest_get_state.'
    );
  }
  return { url: cachedCaptureUploadUrl, token: cachedCaptureUploadToken };
}

function decodeBase64DataUrl(dataUrl: string): { mimeType: string; bytes: Uint8Array } {
  const trimmed = dataUrl.trim();
  const match = /^data:(image\/(?:png|gif|jpeg|webp)|video\/mp4);base64,([A-Za-z0-9+/=\s]+)$/i.exec(
    trimmed
  );
  if (!match) {
    throw new Error(
      'Invalid capture payload: expected base64 data:image/(png|gif|jpeg|webp);base64,... or data:video/mp4;base64,...'
    );
  }
  const mimeType = match[1].toLowerCase();
  const cleanB64 = match[2].replace(/\s+/g, '');
  const binStr = atob(cleanB64);
  const bytes = new Uint8Array(binStr.length);
  for (let i = 0; i < binStr.length; i++) {
    bytes[i] = binStr.charCodeAt(i);
  }
  if (bytes.byteLength === 0) {
    throw new Error('Capture payload is empty.');
  }
  return { mimeType, bytes };
}

export function rebaseLoopbackUrl(rawUrl: string, liveOrigin: string): string {
  const trimmed = (rawUrl || '').trim();
  if (!trimmed) {
    throw new Error('Loopback asset URL is empty.');
  }
  const cleanLiveOrigin = new URL(liveOrigin).origin;
  if (trimmed.startsWith('/')) {
    return `${cleanLiveOrigin}${trimmed}`;
  }
  const parsed = new URL(trimmed);
  if (
    parsed.protocol === 'http:' &&
    (parsed.hostname === '127.0.0.1' || parsed.hostname === 'localhost')
  ) {
    return `${cleanLiveOrigin}${parsed.pathname}${parsed.search}${parsed.hash}`;
  }
  return parsed.toString();
}

function isRetryableLoopbackError(err: unknown): err is LoopbackFetchError {
  return (
    err instanceof LoopbackFetchError &&
    (err.causeKind === 'network' || err.causeKind === 'auth' || err.causeKind === 'cors')
  );
}

export async function uploadCaptureToUrl(
  baseUrl: string,
  params: SendBugToChatParams,
  uploadToken: string
): Promise<SaveCaptureResult> {
  const token = (uploadToken || '').trim();
  if (!token) {
    throw new Error('Capture upload token is required for X-Playtest-Token authentication.');
  }

  let mimeType = (params.mimeType || '').trim();
  let bytes: Uint8Array;

  if (params.captureBytes && params.captureBytes.byteLength > 0) {
    bytes = params.captureBytes;
    if (!mimeType) {
      mimeType = params.filename?.toLowerCase().endsWith('.mp4') ? 'video/mp4' : 'image/png';
    }
  } else if (params.imageDataUrl) {
    const decoded = decodeBase64DataUrl(params.imageDataUrl);
    bytes = decoded.bytes;
    if (!mimeType) {
      mimeType = decoded.mimeType;
    }
  } else {
    throw new Error('Capture bytes or data URL is required to save a Playtest capture.');
  }

  const filename =
    params.filename ||
    (mimeType === 'video/mp4'
      ? `playtest-clip-${Date.now()}.mp4`
      : `playtest-bug-${Date.now()}.png`);

  const targetUrl = new URL(baseUrl);
  targetUrl.searchParams.set('filename', filename);

  const response = await fetchLoopback(targetUrl.toString(), {
    method: 'POST',
    token,
    headers: {
      'Content-Type': mimeType,
      'X-Playtest-Token': token,
    },
    body: bytes as BufferSource,
    action: 'Capture upload',
  });

  const text = await response.text();
  let jsonBody: Record<string, any> | null = null;
  if (text) {
    try {
      jsonBody = JSON.parse(text) as Record<string, any>;
    } catch {
      jsonBody = null;
    }
  }

  if (!jsonBody) {
    throw new Error('Capture HTTP upload returned invalid JSON.');
  }
  return jsonBody as SaveCaptureResult;
}

export async function saveCapture(params: SendBugToChatParams): Promise<SaveCaptureResult> {
  const { url, token } = await resolveCaptureUploadConfig();
  return uploadCaptureToUrl(url, params, token);
}

const MAX_INLINE_MESSAGE_IMAGE_BYTES = 512 * 1024;

function extractInlineImageForMessage(
  params: SendBugToChatParams
): { data: string; mimeType: string } | undefined {
  if (!getHostCapabilities().canMessageImage || !params.imageDataUrl) {
    return undefined;
  }
  const trimmed = params.imageDataUrl.trim();
  const match = /^data:(image\/(?:png|jpeg|webp));base64,([A-Za-z0-9+/=\s]+)$/i.exec(trimmed);
  if (!match) {
    return undefined;
  }
  const cleanB64 = match[2].replace(/\s+/g, '');
  const estimatedBytes = Math.floor((cleanB64.length * 3) / 4);
  if (estimatedBytes <= 0 || estimatedBytes > MAX_INLINE_MESSAGE_IMAGE_BYTES) {
    return undefined;
  }
  return {
    mimeType: match[1].toLowerCase(),
    data: cleanB64,
  };
}

export async function sendBugToChat(params: SendBugToChatParams): Promise<SendToChatResponse> {
  const saved = await saveCapture(params);
  const messageText = formatCaptureMessage(saved, params, 'send');
  const inlineImage = extractInlineImageForMessage(params);
  await sendPlaytestMessage(messageText, inlineImage);
  return {
    success: true,
    mode: 'screenshot',
    filePath: saved.filePath,
    filename: saved.filename,
    resourceUri: saved.resourceUri,
  };
}

/**
 * Returns a fallback `resource_link` for a Playtest capture only when no local `filePath` is
 * available. Staged local PNG and MP4 captures use a single primary `File:` pointer only.
 */
export function buildCaptureResourceLink(
  saved: SaveCaptureResult,
  note?: string
): ResourceLink | undefined {
  if (normalizeLocalFilePath(saved.filePath)) {
    return undefined;
  }
  const uri = (saved.resourceUri || '').trim();
  if (!uri) {
    return undefined;
  }
  const defaultDesc =
    saved.mimeType === 'video/mp4'
      ? 'Playtest DVR MP4 attached from Game Studio'
      : 'Playtest screenshot attached from Game Studio';
  return {
    type: 'resource_link',
    uri,
    name: saved.filename,
    mimeType: saved.mimeType,
    description: note?.trim() || defaultDesc,
  };
}

export async function attachBugToChat(params: SendBugToChatParams): Promise<SendToChatResponse> {
  const saved = await saveCapture(params);
  await attachPlaytestContext(
    formatCaptureMessage(saved, params, 'attach'),
    buildCaptureResourceLink(saved, params.note),
    `Game Studio · ${saved.filename}`
  );
  return {
    success: true,
    mode: 'screenshot',
    filePath: saved.filePath,
    filename: saved.filename,
    resourceUri: saved.resourceUri,
  };
}

export function formatBuildErrorMessage(
  params: SendBuildErrorToChatParams,
  mode: HostHandoffMode = 'send'
): string {
  const workspace = (params.workspace || getWorkspacePath()).trim();
  const pkg = params.pkg || '.';
  const note = params.note?.trim() || '';
  const lines: string[] = [
    mode === 'attach' ? '[Game Studio · Build Error Context]' : '[Game Studio · Build Error]',
  ];
  if (note) {
    lines.push(mode === 'attach' ? `Note: ${note}` : note);
  }
  lines.push('');
  const wtLine = linkedWorktreeLine(params.worktreeBranch);
  if (wtLine) lines.push(wtLine);
  lines.push(`Target: Go WASM · pkg ${pkg}`);
  if (workspace) lines.push(`Workspace: ${workspace}`);
  if (mode === 'attach') {
    lines.push(
      '',
      'Context:',
      "Go WASM build error attached for reference in the user's next message.",
      params.buildError.trim()
    );
  } else {
    lines.push('', 'Context:', params.buildError.trim());
  }
  return lines.join('\n');
}

export async function sendBuildErrorToChat(
  params: SendBuildErrorToChatParams
): Promise<SendToChatResponse> {
  await sendPlaytestMessage(formatBuildErrorMessage(params, 'send'));
  return {
    success: true,
    mode: 'build-error',
  };
}

export async function attachBuildErrorToChat(
  params: SendBuildErrorToChatParams
): Promise<SendToChatResponse> {
  await attachPlaytestContext(
    formatBuildErrorMessage(params, 'attach'),
    undefined,
    `Game Studio · Build Error (${params.pkg || '.'})`
  );
  return {
    success: true,
    mode: 'build-error',
  };
}

export function formatStudioErrorMessage(params: SendStudioErrorToChatParams): string {
  const errorTitle = params.errorTitle.trim() || 'Game Studio Error';
  const detail = (params.errorDetail && params.errorDetail.trim()) || errorTitle;
  const workspace = (params.workspace || getWorkspacePath()).trim();
  const lines: string[] = ['[Game Studio · Studio Error]', errorTitle, ''];
  const wtLine = linkedWorktreeLine(params.worktreeBranch);
  if (wtLine) lines.push(wtLine);
  if (workspace) lines.push(`Workspace: ${workspace}`);
  lines.push('', 'Context:', detail);
  return lines.join('\n');
}

export async function sendStudioErrorToChat(
  params: SendStudioErrorToChatParams
): Promise<SendToChatResponse> {
  await sendPlaytestMessage(formatStudioErrorMessage(params));
  return {
    success: true,
    mode: 'studio-error',
  };
}

export type SpriteTagDirection = 'forward' | 'reverse' | 'pingpong';

export interface SpriteFrameSpec {
  index: number;
  x: number;
  y: number;
  w: number;
  h: number;
  durationMs: number;
}

export interface SpriteTagSpec {
  name: string;
  from: number;
  to: number;
  direction: SpriteTagDirection;
}

export interface SpriteSheetData {
  name: string;
  pngPath: string;
  jsonPath: string;
  hasJson: boolean;
  imageUrl: string;
  sheetWidth: number;
  sheetHeight: number;
  frameWidth: number;
  frameHeight: number;
  cols: number;
  rows: number;
  frames: SpriteFrameSpec[];
  tags: SpriteTagSpec[];
}

export interface SpriteNormalizeReport {
  passed: boolean;
  error?: string;
  totalFrames: number;
  fillRatioPct: number;
  opaquePixelPct: number;
  centerOfMassX: number;
  centerOfMassY: number;
  issues?: string[];
}

export interface GaitQCReport {
  passed: boolean;
  frameCount: number;
  headPixelBoilPct: number;
  hatTipWobblePx: number;
  headWidthJitterPx: number;
  torsoCxWobblePx: number;
  neckShearSpanPx: number;
  floatingFootAlert: boolean;
  minFootSpanPx: number;
  bobSpanPx: number;
  clipFrames: number;
  emptyFrames: number;
  issues: string[];
}

export async function uploadSpriteImportFile(params: {
  file: File;
  kind: 'image' | 'video';
  workspace?: string;
  scratchSessionId?: string;
  characterName: string;
  action?: string;
}): Promise<{ path: string; filename: string; url: string }> {
  const runUpload = async (cfg: { url: string; token: string }) => {
    const origin = new URL(cfg.url).origin;
    const endpoint = new URL('/playtest/sprite-import', origin);
    const ws = (params.workspace || '').trim();
    if (ws) {
      endpoint.searchParams.set('workspace', ws);
    }
    if (params.scratchSessionId && params.scratchSessionId.trim()) {
      endpoint.searchParams.set('scratchSessionId', params.scratchSessionId.trim());
    }
    endpoint.searchParams.set('kind', params.kind);
    endpoint.searchParams.set('character', params.characterName || 'hero');
    if (params.action) {
      endpoint.searchParams.set('action', params.action);
    }
    endpoint.searchParams.set(
      'filename',
      params.file.name || (params.kind === 'image' ? 'import.png' : 'import.mp4')
    );

    const res = await fetchLoopback(endpoint.toString(), {
      method: 'POST',
      token: cfg.token,
      headers: {
        'Content-Type': params.file.type || 'application/octet-stream',
        'X-Playtest-Token': cfg.token,
      },
      body: params.file,
      action: 'Sprite import',
    });
    const body = await res.json().catch(() => null);
    if (!body || typeof body !== 'object') {
      throw new Error('Sprite import returned invalid JSON.');
    }
    return body as { path: string; filename: string; url: string };
  };

  const cfg = await resolveCaptureUploadConfig();
  try {
    return await runUpload(cfg);
  } catch (err) {
    if (isRetryableLoopbackError(err) && getHostCapabilities().canCallServerTools) {
      clearCaptureUploadConfig();
      const fresh = await resolveCaptureUploadConfig();
      return await runUpload(fresh);
    }
    throw err;
  }
}

export type SpriteStylePreset = '2d-hd' | 'pixel-art';
export type SpritePipelineMode = 'omni' | 'grid';

export interface SpriteGenerateRefResponse {
  characterName: string;
  refPath: string;
  imageUrl: string;
  width: number;
  height: number;
}

export interface SpriteGenerateActionResponse {
  action: string;
  pipeline?: SpritePipelineMode;
  anchorPosePath?: string;
  videoPath?: string;
  sampledIndices?: number[];
  chromaPngPath: string;
  chromaImageUrl: string;
  chromaKey: string;
  cols: number;
  rows: number;
  sprite: SpriteSheetData;
  gait_qc?: GaitQCReport;
}

export interface SpritePackActionSpec {
  path: string;
  cols: number;
  rows?: number;
  chromaKey?: string;
  tag: string;
  durationMs?: number;
  loop?: SpriteTagDirection;
  excludedFrames?: number[];
}

export interface SpritePackAtlasResponse {
  atlasPngPath: string;
  atlasJsonPath: string;
  sprite: SpriteSheetData;
  report: SpriteNormalizeReport;
  gait_qc?: GaitQCReport;
}

export type PixelDitherMode = 'none' | 'bayer2' | 'bayer4';

export interface PixelProcessQAReport {
  width: number;
  height: number;
  opaquePixels: number;
  mixelScore: number;
  orphanPixels: number;
  uniqueColors: number;
  chromaLeakPct: number;
  wrapErrorX: number;
  wrapErrorY: number;
  warnings?: string[];
}

export interface PixelProcessResult {
  inputPath: string;
  width: number;
  height: number;
  slotCols: number;
  slotRows: number;
  pitch?: { stepX: number; stepY: number; confidence?: number };
  detectedKey?: string;
  palette?: string[];
  qa: PixelProcessQAReport;
  outPngPath?: string;
  outJsonPath?: string;
}

export interface PlaytestPixelProcessResponse {
  result: PixelProcessResult;
  sprite: SpriteSheetData;
  gait_qc?: GaitQCReport;
}

export async function runPixelProcess(params: {
  workspace?: string;
  scratchSessionId?: string;
  characterName?: string;
  action?: string;
  filePath: string;
  outPngPath?: string;
  outJsonPath?: string;
  slotCols?: number;
  slotRows?: number;
  targetCellW?: number;
  targetCellH?: number;
  chromaKey?: string;
  rgb333?: boolean;
  dither?: PixelDitherMode;
  maxColors?: number;
  durationMs?: number;
  stabilize?: boolean;
}): Promise<PlaytestPixelProcessResponse> {
  return callPlaytestTool<PlaytestPixelProcessResponse>(
    'playtest_pixel_process',
    {
      workspace: (params.workspace ?? (isWorkspaceBound() ? getWorkspacePath() : '')).trim() || undefined,
      scratchSessionId: params.scratchSessionId?.trim() || undefined,
      characterName: params.characterName || undefined,
      action: params.action || undefined,
      filePath: params.filePath,
      outPngPath: params.outPngPath || undefined,
      outJsonPath: params.outJsonPath || undefined,
      slotCols: params.slotCols,
      slotRows: params.slotRows,
      targetCellW: params.targetCellW,
      targetCellH: params.targetCellH,
      chromaKey: params.chromaKey || undefined,
      rgb333: Boolean(params.rgb333),
      dither: params.dither || 'none',
      maxColors: params.maxColors,
      durationMs: params.durationMs,
      stabilize: Boolean(params.stabilize),
    },
    { timeout: 120_000 }
  );
}

export async function generateSpriteReference(params: {
  workspace?: string;
  scratchSessionId?: string;
  characterName: string;
  prompt: string;
  sourceImagePath?: string;
  style: SpriteStylePreset;
}): Promise<SpriteGenerateRefResponse> {
  return callPlaytestTool<SpriteGenerateRefResponse>(
    'playtest_sprite_generate_ref',
    {
      workspace: (params.workspace ?? (isWorkspaceBound() ? getWorkspacePath() : '')).trim() || undefined,
      scratchSessionId: params.scratchSessionId?.trim() || undefined,
      characterName: params.characterName,
      prompt: params.prompt,
      sourceImagePath: params.sourceImagePath || undefined,
      style: params.style,
    },
    { timeout: 180_000 }
  );
}

export async function maskEditSpriteFrame(params: {
  workspace?: string;
  scratchSessionId?: string;
  characterName?: string;
  action?: string;
  chromaPngPath: string;
  outPngPath?: string;
  cols: number;
  rows: number;
  chromaKey?: string;
  style: SpriteStylePreset;
  durationMs?: number;
  frameIndex: number;
  maskPngBase64: string;
  prompt: string;
  refPath?: string;
}): Promise<SpriteGenerateActionResponse> {
  return callPlaytestTool<SpriteGenerateActionResponse>(
    'playtest_sprite_mask_edit',
    {
      workspace: (params.workspace ?? (isWorkspaceBound() ? getWorkspacePath() : '')).trim() || undefined,
      scratchSessionId: params.scratchSessionId?.trim() || undefined,
      characterName: params.characterName || undefined,
      action: params.action || undefined,
      chromaPngPath: params.chromaPngPath,
      outPngPath: params.outPngPath || undefined,
      cols: params.cols,
      rows: params.rows,
      chromaKey: params.chromaKey || undefined,
      style: params.style,
      durationMs: params.durationMs,
      frameIndex: params.frameIndex,
      maskPngBase64: params.maskPngBase64,
      prompt: params.prompt,
      refPath: params.refPath || undefined,
    },
    { timeout: 180_000 }
  );
}

export async function packSpriteMasterAtlas(params: {
  workspace?: string;
  scratchSessionId?: string;
  characterName: string;
  style: SpriteStylePreset;
  chromaKey?: string;
  actions: SpritePackActionSpec[];
}): Promise<SpritePackAtlasResponse> {
  return callPlaytestTool<SpritePackAtlasResponse>('playtest_sprite_pack_atlas', {
    workspace: (params.workspace ?? (isWorkspaceBound() ? getWorkspacePath() : '')).trim() || undefined,
    scratchSessionId: params.scratchSessionId?.trim() || undefined,
    characterName: params.characterName,
    style: params.style,
    chromaKey: params.chromaKey || undefined,
    actions: params.actions,
  });
}

export interface SpriteContextMessageParams {
  characterName: string;
  style: SpriteStylePreset;
  refPath?: string;
  atlasPngPath?: string;
  atlasJsonPath?: string;
  activeAction?: string;
  activePngPath?: string;
  tags?: string[];
  note?: string;
  workspace?: string;
  worktreeBranch?: string;
}

function resolveSpritePrimaryPointer(params: SpriteContextMessageParams): {
  kind: 'file' | 'resource' | 'none';
  filePath?: string;
  resourceUri?: string;
  isScratch: boolean;
} {
  const primaryClean = normalizeLocalFilePath(
    params.atlasPngPath || params.activePngPath || params.refPath || ''
  );
  if (!primaryClean) {
    return { kind: 'none', isScratch: false };
  }
  const scratchUri = scratchPathToResourceUri(primaryClean);
  if (scratchUri) {
    return {
      kind: 'resource',
      resourceUri: scratchUri,
      isScratch: true,
    };
  }
  return {
    kind: 'file',
    filePath: primaryClean,
    isScratch: false,
  };
}

export function formatSpriteContextMessage(params: SpriteContextMessageParams): string {
  const workspace = (params.workspace || getWorkspacePath()).trim();
  const pointer = resolveSpritePrimaryPointer(params);
  const lines: string[] = ['[Game Studio · Sprite Studio]'];
  if (params.note && params.note.trim()) {
    lines.push(params.note.trim());
  }
  lines.push('');
  if (pointer.kind === 'resource' && pointer.resourceUri) {
    lines.push(`Resource: ${pointer.resourceUri}`);
  } else if (pointer.kind === 'file' && pointer.filePath) {
    lines.push(`File: ${pointer.filePath}`);
    const cleanJsonPath = normalizeLocalFilePath(params.atlasJsonPath);
    if (params.atlasPngPath && cleanJsonPath && !isScratchWorkspacePath(cleanJsonPath)) {
      lines.push(`Manifest: ${cleanJsonPath}`);
    }
  }
  const wtLine = linkedWorktreeLine(params.worktreeBranch);
  if (wtLine) lines.push(wtLine);
  const cleanRefPath = normalizeLocalFilePath(params.refPath);
  if (
    !pointer.isScratch &&
    cleanRefPath &&
    !isScratchWorkspacePath(cleanRefPath) &&
    cleanRefPath !== normalizeLocalFilePath(params.atlasPngPath) &&
    cleanRefPath !== normalizeLocalFilePath(params.activePngPath)
  ) {
    lines.push(`Reference: ${cleanRefPath}`);
  }
  const tagSummary =
    params.tags && params.tags.length > 0 ? params.tags.join(', ') : params.activeAction || 'none';
  lines.push(
    `Target: ${params.characterName || 'hero'} (${params.style}) · animations: ${tagSummary}`
  );
  if (workspace && !isScratchWorkspacePath(workspace)) {
    lines.push(`Workspace: ${workspace}`);
  }
  return lines.join('\n');
}

/**
 * Returns a `resource_link` for plugin-owned Sprite Studio scratch assets, or `undefined` for
 * user-owned files on disk (which emit a single `File:` pointer only).
 */
export function buildSpriteResourceLink(
  params: SpriteContextMessageParams
): ResourceLink | undefined {
  const pointer = resolveSpritePrimaryPointer(params);
  if (pointer.kind !== 'resource' || !pointer.resourceUri) {
    return undefined;
  }
  return {
    type: 'resource_link',
    uri: pointer.resourceUri,
    name: basenameOfPathOrUri(pointer.resourceUri),
    mimeType: 'image/png',
    description:
      params.note?.trim() ||
      `Sprite Studio scratch asset for ${params.characterName || 'hero'}`,
  };
}

export async function sendSpriteContextToChat(
  params: SpriteContextMessageParams,
  mode: 'send' | 'attach'
): Promise<void> {
  const payload = formatSpriteContextMessage(params);
  if (mode === 'attach') {
    await attachPlaytestContext(
      payload,
      buildSpriteResourceLink(params),
      `Game Studio · ${params.characterName || 'Sprite Studio'}`
    );
  } else {
    await sendPlaytestMessage(payload);
  }
}

export interface SpriteGenerateVideoResponse {
  action: string;
  anchorPosePath: string;
  videoPath: string;
  videoUrl: string;
  chromaKey: string;
  bytesWritten: number;
  durationSec: number;
}

export type SpriteExportFormat = 'aseprite' | 'gif' | 'png-json';

export interface SpriteExportResponse {
  format: SpriteExportFormat;
  filePath: string;
  jsonPath?: string;
  filename: string;
  mimeType: string;
  downloadUrl: string;
  bytesWritten: number;
}

export async function generateSpriteVideo(params: {
  workspace?: string;
  scratchSessionId?: string;
  characterName: string;
  refPath: string;
  anchorPosePath?: string;
  action: string;
  prompt?: string;
  style: SpriteStylePreset;
  chromaKey?: string;
  onProgress?: (progress: BuildWasmProgress) => void;
}): Promise<SpriteGenerateVideoResponse> {
  return callPlaytestTool<SpriteGenerateVideoResponse>(
    'playtest_sprite_generate_video',
    {
      workspace: (params.workspace ?? (isWorkspaceBound() ? getWorkspacePath() : '')).trim() || undefined,
      scratchSessionId: params.scratchSessionId?.trim() || undefined,
      characterName: params.characterName,
      refPath: params.refPath,
      anchorPosePath: params.anchorPosePath || undefined,
      action: params.action,
      prompt: params.prompt?.trim() || undefined,
      style: params.style,
      chromaKey: params.chromaKey || undefined,
    },
    {
      timeout: 300_000,
      resetTimeoutOnProgress: true,
      onprogress: params.onProgress
        ? (p) => {
            params.onProgress?.({
              progress: p.progress,
              total: p.total,
              message: p.message,
            });
          }
        : undefined,
    }
  );
}

export async function extractSpriteAction(params: {
  workspace?: string;
  scratchSessionId?: string;
  characterName: string;
  action: string;
  videoPath: string;
  frames: number;
  style: SpriteStylePreset;
  chromaKey?: string;
  durationMs?: number;
  looping?: boolean;
  onProgress?: (progress: BuildWasmProgress) => void;
}): Promise<SpriteGenerateActionResponse> {
  return callPlaytestTool<SpriteGenerateActionResponse>(
    'playtest_sprite_extract_action',
    {
      workspace: (params.workspace ?? (isWorkspaceBound() ? getWorkspacePath() : '')).trim() || undefined,
      scratchSessionId: params.scratchSessionId?.trim() || undefined,
      characterName: params.characterName,
      action: params.action,
      videoPath: params.videoPath,
      frames: params.frames,
      style: params.style,
      chromaKey: params.chromaKey || undefined,
      durationMs: params.durationMs,
      looping: params.looping,
    },
    {
      timeout: 120_000,
      resetTimeoutOnProgress: true,
      onprogress: params.onProgress
        ? (p) => {
            params.onProgress?.({
              progress: p.progress,
              total: p.total,
              message: p.message,
            });
          }
        : undefined,
    }
  );
}

export interface SpriteProjectActionSpec {
  name: string;
  prompt?: string;
  framesCount: number;
  fps: number;
  videoPath?: string;
  videoFilename?: string;
  chromaPngPath?: string;
  chromaKey?: string;
  chromaCols?: number;
  chromaRows?: number;
  spritePngPath?: string;
  excludedFrames?: number[];
}

export interface SpriteProjectSaveResponse {
  projectPath: string;
  dir: string;
  filename: string;
  savedAt: string;
}

export interface SpriteProjectActionHydrated {
  name: string;
  prompt: string;
  framesCount: number;
  fps: number;
  videoPath?: string;
  videoUrl?: string;
  videoFilename?: string;
  chromaPngPath?: string;
  chromaImageUrl?: string;
  chromaKey?: string;
  chromaCols?: number;
  chromaRows?: number;
  sprite?: SpriteSheetData;
  excludedFrames?: number[];
}

export interface SpriteProjectLoadResponse {
  projectPath: string;
  projectWorkspace?: string;
  dir?: string;
  filename: string;
  savedAt?: string;
  characterName: string;
  style: SpriteStylePreset;
  refPrompt?: string;
  sourceRefPath?: string;
  refPath?: string;
  refImageUrl?: string;
  anchorPosePath?: string;
  atlasPngPath?: string;
  atlasJsonPath?: string;
  atlasSprite?: SpriteSheetData;
  activeAction: string;
  actions: SpriteProjectActionHydrated[];
  missingAssets?: string[];
}

export async function saveSpriteProject(params: {
  workspace?: string;
  projectPath?: string;
  characterName: string;
  style: SpriteStylePreset;
  refPrompt?: string;
  sourceRefPath?: string;
  refPath?: string;
  anchorPosePath?: string;
  atlasPngPath?: string;
  atlasJsonPath?: string;
  activeAction?: string;
  actions: SpriteProjectActionSpec[];
}): Promise<SpriteProjectSaveResponse> {
  return callPlaytestTool<SpriteProjectSaveResponse>('playtest_sprite_project_save', {
    workspace: (params.workspace ?? getWorkspacePath()).trim() || undefined,
    projectPath: params.projectPath || undefined,
    characterName: params.characterName,
    style: params.style,
    refPrompt: params.refPrompt?.trim() || undefined,
    sourceRefPath: params.sourceRefPath || undefined,
    refPath: params.refPath || undefined,
    anchorPosePath: params.anchorPosePath || undefined,
    atlasPngPath: params.atlasPngPath || undefined,
    atlasJsonPath: params.atlasJsonPath || undefined,
    activeAction: params.activeAction || undefined,
    actions: params.actions,
  });
}

export async function loadSpriteProject(params: {
  workspace?: string;
  projectPath?: string;
  projectJson?: string;
  filename?: string;
}): Promise<SpriteProjectLoadResponse> {
  return callPlaytestTool<SpriteProjectLoadResponse>('playtest_sprite_project_load', {
    workspace: (params.workspace ?? getWorkspacePath()).trim() || undefined,
    projectPath: params.projectPath || undefined,
    projectJson: params.projectJson || undefined,
    filename: params.filename || undefined,
  });
}

export interface SaveLooseAssetParams {
  sourcePath: string;
  destinationPath: string;
  workspace?: string;
  scratchSessionId?: string;
}

export interface SaveLooseAssetResponse {
  savedPath: string;
  filename?: string;
  bytesWritten?: number;
}

export async function saveLooseAsset(
  params: SaveLooseAssetParams
): Promise<SaveLooseAssetResponse> {
  const sourcePath = params.sourcePath.trim();
  const destinationPath = params.destinationPath.trim();
  if (!sourcePath) {
    throw new Error('Source asset path is required to save a loose copy.');
  }
  if (!destinationPath) {
    throw new Error('Destination path under your home directory is required.');
  }
  return callPlaytestTool<SaveLooseAssetResponse>('playtest_save_loose_asset', {
    sourcePath,
    destinationPath,
    workspace: (params.workspace ?? (isWorkspaceBound() ? getWorkspacePath() : '')).trim() || undefined,
    scratchSessionId: params.scratchSessionId?.trim() || undefined,
  });
}

export async function exportSpriteFile(params: {
  workspace?: string;
  scratchSessionId?: string;
  characterName: string;
  spritePngPath: string;
  format: SpriteExportFormat;
  outPath?: string;
}): Promise<SpriteExportResponse> {
  return callPlaytestTool<SpriteExportResponse>('playtest_sprite_export', {
    workspace: (params.workspace ?? (isWorkspaceBound() ? getWorkspacePath() : '')).trim() || undefined,
    scratchSessionId: params.scratchSessionId?.trim() || undefined,
    characterName: params.characterName,
    spritePngPath: params.spritePngPath,
    format: params.format,
    outPath: params.outPath || undefined,
  });
}

export async function fetchRefTemplateBlobUrl(): Promise<string> {
  const runFetch = async (cfg: { url: string; token: string }) => {
    const origin = new URL(cfg.url).origin;
    const target = new URL('/playtest/ref-template', origin);
    target.searchParams.set('_t', String(Date.now()));
    const resp = await fetchLoopback(target.toString(), {
      method: 'GET',
      token: cfg.token,
      headers: {
        'X-Playtest-Token': cfg.token,
      },
      action: 'Load character reference template',
    });
    const blob = await resp.blob();
    return URL.createObjectURL(blob);
  };

  const cfg = await resolveCaptureUploadConfig();
  try {
    return await runFetch(cfg);
  } catch (err) {
    if (isRetryableLoopbackError(err) && getHostCapabilities().canCallServerTools) {
      clearCaptureUploadConfig();
      const fresh = await resolveCaptureUploadConfig();
      return await runFetch(fresh);
    }
    throw err;
  }
}

export interface FetchSpriteImageOptions {
  fetchImpl?: typeof fetch;
  refreshConfig?: () => Promise<{ url: string; token: string }>;
}

export async function fetchSpriteImageBlobUrl(
  imageUrl: string,
  opts?: FetchSpriteImageOptions
): Promise<string> {
  const cleanImageUrl = (imageUrl || '').trim();
  if (!cleanImageUrl) {
    throw new Error('Load sprite image failed: image URL is empty.');
  }

  const doFetch = async (cfg: { url: string; token: string }) => {
    const liveOrigin = new URL(cfg.url).origin;
    const rebased = rebaseLoopbackUrl(cleanImageUrl, liveOrigin);
    const sep = rebased.includes('?') ? '&' : '?';
    const resp = await fetchLoopback(`${rebased}${sep}_t=${Date.now()}`, {
      method: 'GET',
      token: cfg.token,
      headers: {
        'X-Playtest-Token': cfg.token,
      },
      action: 'Load sprite image',
      fetchImpl: opts?.fetchImpl,
    });
    const blob = await resp.blob();
    return URL.createObjectURL(blob);
  };

  const cfg = await resolveCaptureUploadConfig();
  try {
    return await doFetch(cfg);
  } catch (err) {
    const canRefresh = Boolean(opts?.refreshConfig) || getHostCapabilities().canCallServerTools;
    if (isRetryableLoopbackError(err) && canRefresh) {
      clearCaptureUploadConfig();
      const fresh = opts?.refreshConfig
        ? await opts.refreshConfig()
        : await resolveCaptureUploadConfig();
      setCaptureUploadConfig(fresh.url, fresh.token);
      return await doFetch(fresh);
    }
    throw err;
  }
}
