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
  attachPlaytestContext,
  callPlaytestTool,
  clearPlaytestContext,
  downloadPlaytestFile,
  getHostCapabilities,
  sendPlaytestMessage,
  type RequestOptions,
  type StudioThemePreference,
} from './mcpApp.ts';

export type AuthBackendId = 'gemini_enterprise' | 'gemini_api' | 'none';

export interface AuthSettingsInfo {
  configured: boolean;
  backend: AuthBackendId;
  source: string;
  project: string;
  location: string;
  detail: string;
}

export interface AppSettingsOutput {
  env_path: string;
  env_exists: boolean;
  auth: AuthSettingsInfo;
  go_toolchain?: string;
  wasm_ready?: boolean;
}

export interface EnvStatus {
  genAiMode: string;
  genAiBackend: string;
  genAiBackendId?: AuthBackendId;
  genAiSource: string;
  genAiProject?: string;
  genAiLocation?: string;
  genAiEnvPath: string;
  genAiEnvExists: boolean;
  genAiConfigured: boolean;
  genAiDetail: string;
  goToolchain: string;
  wasmReady: boolean;
}

export interface GitWorktreeEntry {
  path: string;
  targetPath: string;
  branch: string;
  head?: string;
  isMain: boolean;
  isCurrent: boolean;
  detached?: boolean;
}

export interface GitWorkspaceMeta {
  inGitRepo: boolean;
  repoRoot?: string;
  repoName?: string;
  commonDir?: string;
  branch?: string;
  isWorktree: boolean;
  relativePath?: string;
  worktrees?: GitWorktreeEntry[];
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
  pkg?: string;
  packages?: string[];
  hasGoMod?: boolean;
  git?: GitWorkspaceMeta;
  workspaceSpriteProjects?: SpriteProjectListItem[];
  autoBuild?: boolean;
  muted?: boolean;
  dvrDurationSec?: number;
  theme?: StudioThemePreference;
  runnerOrigin?: string;
}

export interface PlaytestStatePayload extends OpenPlaytestPayload {
  preferencesPath?: string;
  captureUploadUrl?: string;
  refTemplateUrl?: string;
  uploadToken?: string;
  envStatus?: EnvStatus;
  reloadedAt?: string;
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

let activeWorkspacePath = '';
let activeWorkspaceGitMeta: GitWorkspaceMeta | null = null;
const workspaceChangeListeners: Array<(workspace: string) => void> = [];

export function getWorkspacePath(): string {
  return activeWorkspacePath;
}

export function getWorkspaceGitMeta(): GitWorkspaceMeta | null {
  return activeWorkspaceGitMeta;
}

export function setWorkspaceGitMeta(meta: GitWorkspaceMeta | null | undefined): void {
  activeWorkspaceGitMeta = meta ?? null;
}

export function setWorkspacePath(workspacePath: string): void {
  const trimmed = workspacePath.trim();
  activeWorkspacePath = trimmed;
  if (!trimmed) {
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
}

export function generateBindToken(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID();
  }
  if (typeof crypto !== 'undefined' && typeof crypto.getRandomValues === 'function') {
    const bytes = new Uint8Array(16);
    crypto.getRandomValues(bytes);
    return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
  }
  throw new Error('Secure Web Crypto API is unavailable for workspace bind token generation.');
}

export function formatConnectWorkspaceMessage(bindToken?: string): string {
  const cleanToken = (bindToken || '').trim();
  const instruction = cleanToken
    ? `Open this conversation's active workspace in Game Studio by calling open_playtest with the active workspace path and bind_token "${cleanToken}".`
    : "Open this conversation's active workspace in Game Studio by calling open_playtest with the active workspace path.";
  return ['[Game Studio · Connect Workspace]', instruction].join('\n');
}

export async function requestBindWorkspaceFromAgent(bindToken?: string): Promise<void> {
  await sendPlaytestMessage(formatConnectWorkspaceMessage(bindToken));
}

export async function awaitWorkspaceBind(
  bindToken: string,
  timeoutMs = 15000,
  signal?: AbortSignal
): Promise<PlaytestAwaitBindPayload> {
  return await callPlaytestTool<PlaytestAwaitBindPayload>(
    'playtest_await_bind',
    { bind_token: bindToken, timeoutMs },
    signal ? { signal } : undefined
  );
}

export async function savePreferences(prefs: {
  muted?: boolean;
  dvrDurationSec?: number;
  theme?: StudioThemePreference;
}): Promise<void> {
  if (!getHostCapabilities().connected) return;
  await callPlaytestTool('playtest_set_preferences', prefs);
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

/**
 * Canonical plain-text wire envelope for Playtest Frame (.png) and DVR MP4 captures.
 * Strictly plain text with zero Markdown syntax (`###`, `**`, backticks, or code fences).
 */
export function formatCaptureMessage(
  saved: SaveCaptureResult,
  params: SendBugToChatParams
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

  const lines: string[] = [`[Game Studio · ${kind}]`];
  if (params.note && params.note.trim()) {
    lines.push(params.note.trim());
  }
  lines.push('', `File: ${saved.filePath}`);
  const wtLine = linkedWorktreeLine(params.worktreeBranch);
  if (wtLine) lines.push(wtLine);
  lines.push(
    `Resource: ${saved.resourceUri}`,
    `Target: ${resolution} ${fmt} (${frameOffset}) · pkg ${pkg}`
  );
  if (workspace) {
    lines.push(`Workspace: ${workspace}`);
  }

  const logs = Array.isArray(params.consoleLogs) ? params.consoleLogs.slice(-50) : [];
  if (logs.length > 0) {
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

  const response = await fetch(targetUrl.toString(), {
    method: 'POST',
    headers: {
      'Content-Type': mimeType,
      'X-Playtest-Token': token,
    },
    body: bytes as BufferSource,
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

  if (!response.ok) {
    const detail = jsonBody?.error || text || `HTTP ${response.status}`;
    throw new Error(`Failed to upload capture (${response.status}): ${detail}`);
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
  const messageText = formatCaptureMessage(saved, params);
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

export interface DownloadCaptureResponse {
  downloaded: boolean;
  cancelled: boolean;
  filename: string;
  resourceUri: string;
  filePath: string;
}

export async function downloadCaptureFile(
  params: SendBugToChatParams
): Promise<DownloadCaptureResponse> {
  const saved = await saveCapture(params);
  const defaultDesc =
    saved.mimeType === 'video/mp4'
      ? 'Playtest DVR MP4 capture from Game Studio'
      : 'Playtest screenshot capture from Game Studio';
  const result = await downloadPlaytestFile([
    {
      type: 'resource_link',
      uri: saved.resourceUri,
      name: saved.filename,
      mimeType: saved.mimeType,
      description: params.note?.trim() || defaultDesc,
    },
  ]);
  return {
    downloaded: result.downloaded,
    cancelled: result.cancelled,
    filename: saved.filename,
    resourceUri: saved.resourceUri,
    filePath: saved.filePath,
  };
}

export async function attachBugToChat(params: SendBugToChatParams): Promise<SendToChatResponse> {
  const saved = await saveCapture(params);
  const summary = formatCaptureMessage(saved, params);
  const defaultDesc =
    saved.mimeType === 'video/mp4'
      ? 'Playtest DVR MP4 attached from Game Studio'
      : 'Playtest screenshot attached from Game Studio';
  const chipLabel =
    saved.mimeType === 'video/mp4'
      ? `Game Studio · ${saved.filename}`
      : `Game Studio · ${saved.filename}`;
  await attachPlaytestContext(
    summary,
    {
      type: 'resource_link',
      uri: saved.resourceUri,
      name: saved.filename,
      mimeType: saved.mimeType,
      description: params.note?.trim() || defaultDesc,
    },
    chipLabel
  );
  return {
    success: true,
    mode: 'screenshot',
    filePath: saved.filePath,
    filename: saved.filename,
    resourceUri: saved.resourceUri,
  };
}

export function formatBuildErrorMessage(params: SendBuildErrorToChatParams): string {
  const workspace = (params.workspace || getWorkspacePath()).trim();
  const pkg = params.pkg || '.';
  const lines: string[] = ['[Game Studio · Build Error]'];
  if (params.note && params.note.trim()) {
    lines.push(params.note.trim());
  }
  lines.push('');
  const wtLine = linkedWorktreeLine(params.worktreeBranch);
  if (wtLine) lines.push(wtLine);
  lines.push(`Target: Go WASM · pkg ${pkg}`);
  if (workspace) lines.push(`Workspace: ${workspace}`);
  lines.push('', 'Context:', params.buildError.trim());
  return lines.join('\n');
}

export async function sendBuildErrorToChat(
  params: SendBuildErrorToChatParams
): Promise<SendToChatResponse> {
  await sendPlaytestMessage(formatBuildErrorMessage(params));
  return {
    success: true,
    mode: 'build-error',
  };
}

export async function attachBuildErrorToChat(
  params: SendBuildErrorToChatParams
): Promise<SendToChatResponse> {
  await attachPlaytestContext(
    formatBuildErrorMessage(params),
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
  workspace: string;
  characterName: string;
  action?: string;
}): Promise<{ path: string; filename: string; url: string }> {
  const cfg = await resolveCaptureUploadConfig();
  const origin = new URL(cfg.url).origin;
  const endpoint = new URL('/playtest/sprite-import', origin);
  endpoint.searchParams.set('workspace', params.workspace);
  endpoint.searchParams.set('kind', params.kind);
  endpoint.searchParams.set('character', params.characterName || 'hero');
  if (params.action) {
    endpoint.searchParams.set('action', params.action);
  }
  endpoint.searchParams.set('filename', params.file.name || (params.kind === 'image' ? 'import.png' : 'import.mp4'));

  const res = await fetch(endpoint.toString(), {
    method: 'POST',
    headers: {
      'Content-Type': params.file.type || 'application/octet-stream',
      'X-Playtest-Token': cfg.token,
    },
    body: params.file,
  });
  const body = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error((body as { error?: string })?.error || `Sprite import failed (HTTP ${res.status}).`);
  }
  return body as { path: string; filename: string; url: string };
}

export async function loadSpriteSheet(path: string): Promise<SpriteSheetData> {
  return callPlaytestTool<SpriteSheetData>('playtest_sprite_load', { path });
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
      workspace: (params.workspace ?? getWorkspacePath()).trim() || undefined,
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
  characterName: string;
  prompt: string;
  sourceImagePath?: string;
  style: SpriteStylePreset;
}): Promise<SpriteGenerateRefResponse> {
  return callPlaytestTool<SpriteGenerateRefResponse>(
    'playtest_sprite_generate_ref',
    {
      workspace: (params.workspace ?? getWorkspacePath()).trim() || undefined,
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
      workspace: (params.workspace ?? getWorkspacePath()).trim() || undefined,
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
  characterName: string;
  style: SpriteStylePreset;
  chromaKey?: string;
  actions: SpritePackActionSpec[];
}): Promise<SpritePackAtlasResponse> {
  return callPlaytestTool<SpritePackAtlasResponse>('playtest_sprite_pack_atlas', {
    workspace: (params.workspace ?? getWorkspacePath()).trim() || undefined,
    characterName: params.characterName,
    style: params.style,
    chromaKey: params.chromaKey || undefined,
    actions: params.actions,
  });
}

export function formatSpriteContextMessage(params: {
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
}): string {
  const workspace = (params.workspace || getWorkspacePath()).trim();
  const lines: string[] = ['[Game Studio · Sprite Studio]'];
  if (params.note && params.note.trim()) {
    lines.push(params.note.trim());
  }
  lines.push('');
  if (params.atlasPngPath) {
    lines.push(`File: ${params.atlasPngPath}`);
    if (params.atlasJsonPath) {
      lines.push(`Manifest: ${params.atlasJsonPath}`);
    }
  } else if (params.activePngPath) {
    lines.push(`File: ${params.activePngPath}`);
  } else if (params.refPath) {
    lines.push(`File: ${params.refPath}`);
  }
  const wtLine = linkedWorktreeLine(params.worktreeBranch);
  if (wtLine) lines.push(wtLine);
  if (params.refPath && params.refPath !== params.atlasPngPath && params.refPath !== params.activePngPath) {
    lines.push(`Reference: ${params.refPath}`);
  }
  const tagSummary = params.tags && params.tags.length > 0 ? params.tags.join(', ') : params.activeAction || 'none';
  lines.push(
    `Target: ${params.characterName || 'hero'} (${params.style}) · animations: ${tagSummary}`
  );
  if (workspace) {
    lines.push(`Workspace: ${workspace}`);
  }
  return lines.join('\n');
}

export async function sendSpriteContextToChat(
  message: string,
  mode: 'send' | 'attach',
  label?: string
): Promise<void> {
  if (mode === 'attach') {
    await attachPlaytestContext(message, undefined, label || 'Game Studio · Sprite Studio');
  } else {
    await sendPlaytestMessage(message);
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
  jsonUrl?: string;
  bytesWritten: number;
}

export async function generateSpriteVideo(params: {
  workspace?: string;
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
      workspace: (params.workspace ?? getWorkspacePath()).trim() || undefined,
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
      workspace: (params.workspace ?? getWorkspacePath()).trim() || undefined,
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
  downloadUrl: string;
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

export async function exportSpriteFile(params: {
  workspace?: string;
  characterName: string;
  spritePngPath: string;
  format: SpriteExportFormat;
  outPath?: string;
}): Promise<SpriteExportResponse> {
  return callPlaytestTool<SpriteExportResponse>('playtest_sprite_export', {
    workspace: (params.workspace ?? getWorkspacePath()).trim() || undefined,
    characterName: params.characterName,
    spritePngPath: params.spritePngPath,
    format: params.format,
    outPath: params.outPath || undefined,
  });
}

export type NativeFilePickerKind = 'project' | 'image' | 'video';
export type NativeFileSaveKind = 'project' | 'aseprite' | 'gif' | 'png';

export interface NativePickFileResponse {
  cancelled: boolean;
  path?: string;
  sourcePath?: string;
  dir?: string;
  filename?: string;
  url?: string;
  startDir?: string;
}

export interface NativeSaveFileResponse {
  cancelled: boolean;
  path?: string;
  dir?: string;
  filename?: string;
  startDir?: string;
}

export async function pickNativeFile(params: {
  kind: NativeFilePickerKind;
  workspace?: string;
  characterName?: string;
  action?: string;
  defaultDir?: string;
  title?: string;
}): Promise<NativePickFileResponse> {
  return callPlaytestTool<NativePickFileResponse>(
    'playtest_fs_pick_file',
    {
      kind: params.kind,
      workspace: (params.workspace ?? getWorkspacePath()).trim() || undefined,
      characterName: params.characterName || undefined,
      action: params.action || undefined,
      defaultDir: params.defaultDir || undefined,
      title: params.title || undefined,
    },
    { timeout: 300_000 }
  );
}

export interface ResolveWorkspaceResponse {
  info: WorkspaceInfo;
  spriteProjects?: SpriteProjectListItem[];
}

export async function resolveWorkspace(params: {
  workspace: string;
  pkg?: string;
}): Promise<ResolveWorkspaceResponse> {
  return callPlaytestTool<ResolveWorkspaceResponse>('playtest_resolve_workspace', {
    workspace: params.workspace.trim(),
    pkg: params.pkg?.trim() || undefined,
  });
}

export async function pickNativeSaveFile(params: {
  kind: NativeFileSaveKind;
  workspace?: string;
  characterName?: string;
  defaultDir?: string;
  defaultName?: string;
  title?: string;
}): Promise<NativeSaveFileResponse> {
  return callPlaytestTool<NativeSaveFileResponse>(
    'playtest_fs_save_file',
    {
      kind: params.kind,
      workspace: (params.workspace ?? getWorkspacePath()).trim() || undefined,
      characterName: params.characterName || undefined,
      defaultDir: params.defaultDir || undefined,
      defaultName: params.defaultName || undefined,
      title: params.title || undefined,
    },
    { timeout: 300_000 }
  );
}

export async function fetchRefTemplateBlobUrl(): Promise<string> {
  const { url, token } = await resolveCaptureUploadConfig();
  const target = new URL('/playtest/ref-template', url);
  const resp = await fetch(target.toString(), {
    method: 'GET',
    headers: { 'X-Playtest-Token': token },
    cache: 'no-store',
  });
  if (!resp.ok) {
    throw new Error(`Failed to load character reference template (HTTP ${resp.status})`);
  }
  const blob = await resp.blob();
  return URL.createObjectURL(blob);
}

export async function fetchSpriteImageBlobUrl(imageUrl: string): Promise<string> {
  const { token } = await resolveCaptureUploadConfig();
  const sep = imageUrl.includes('?') ? '&' : '?';
  const resp = await fetch(`${imageUrl}${sep}_t=${Date.now()}`, {
    method: 'GET',
    headers: {
      'X-Playtest-Token': token,
    },
    cache: 'no-store',
  });
  if (!resp.ok) {
    const body = await resp.text().catch(() => '');
    throw new Error(`Failed to load sprite image (HTTP ${resp.status}): ${body || resp.statusText}`);
  }
  const blob = await resp.blob();
  return URL.createObjectURL(blob);
}
