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
  AuthSetupController,
  createConfigureAISupportDialog,
  ensureAIAuth,
  type ConfigureAISupportDialogHandle,
} from '@danicat/mcp-app-kit-ui/auth-setup';
import {
  createWorkspaceBindControl,
  DEFAULT_BIND_REJECT_REASON,
  isScratchWorkspacePath,
  type BindWaitBurstResult,
  type WorkspaceBindControlHandle,
} from '@danicat/mcp-app-kit-ui/bind';
import {
  createToastRegion,
  dismissKitTooltips,
  initKitTooltips,
  type KitTooltipsHandle,
  type ToastAction,
  type ToastRegionHandle,
  type ToastTone,
} from '@danicat/mcp-app-kit-ui/feedback';
import {
  createFilePickerDialog,
  type FilePickerDialogHandle,
  type FilePickerEntry,
} from '@danicat/mcp-app-kit-ui/file-picker';
import { getDefaultModalStack } from '@danicat/mcp-app-kit-ui/modal';
import {
  resolveEffectiveSettings,
  type SettingsScope,
  type TwoTierSettingsSnapshot,
} from '@danicat/mcp-app-kit-ui/settings';
import {
  createResponsiveToolbar,
  isToolbarLayout,
  type ResponsiveToolbarHandle,
  type ToolbarLayout,
} from '@danicat/mcp-app-kit-ui/toolbar';
import {
  DEFAULT_GAME_STUDIO_PREFERENCES,
  getWorkspacePath,
  isWorkspaceBound,
  setWorkspaceBound,
  setWorkspacePath,
  setWorkspaceGitMeta,
  setCaptureUploadConfig,
  clearCaptureUploadConfig,
  clearAttachedChatContext,
  buildDemoRunnerUrl,
  buildWasm,
  inspectWorkspace,
  listDirectory,
  sendBugToChat,
  attachBugToChat,
  saveCapture,
  saveLooseAsset,
  sendBuildErrorToChat,
  attachBuildErrorToChat,
  sendStudioErrorToChat,
  sendSpriteContextToChat,
  awaitWorkspaceBind,
  fetchTwoTierSettings,
  normalizeTwoTierSettingsResponse,
  saveTwoTierSettings,
  appGetSettings,
  appConfigureEnterpriseAuth,
  appRefreshAuth,
  testImageModel,
  toAuthStatusSnapshot,
  type AppSettingsOutput,
  type BuildWasmFailure,
  type GameStudioPreferences,
  type GitWorkspaceMeta,
  type OpenPlaytestPayload,
  type PlaytestAwaitBindPayload,
  type PlaytestStatePayload,
  type SpriteProjectListItem,
  type WorkspaceInfo,
} from '../utils/api.ts';
import {
  getHostCapabilities,
  getThemePreference,
  normalizeThemePreference,
  requestPlaytestDisplayMode,
  sendPlaytestMessage,
  setThemePreference,
  type PlaytestHostCapabilities,
  type StudioThemePreference,
} from '../utils/mcpApp.ts';
import {
  BugAnnotator,
  QA_COLOR_SWATCHES,
  type AnnotationTool,
} from '../engine/BugAnnotator.ts';
import { WasmRunner } from '../engine/WasmRunner.ts';
import { PlaytestSessionBridgeClient } from '../engine/SessionBridgeClient.ts';
import type {
  PlaytestInputAction,
  PlaytestPacingMode,
  PlaytestSnapshotSummary,
  PlaytestTelemetry,
} from '../runner/types.ts';
import { detectActiveViewportBounds } from '../engine/ViewportBounds.ts';
import {
  encodeMp4Video,
  exportDvrVideoTrackToMp4,
  computeVideoExportLayout,
  resolveDvrExportRange,
  sliceInputTimelineForWindow,
  H264FrameScrubber,
  INSPECTION_MAX_FRAMES,
  INSPECTION_MAX_REALTIME_SEC,
  MAX_DVR_CAPTURE_SEC,
  type DvrExportMode,
  type EncodeMp4Result,
  type Mp4FrameInput,
} from '../engine/Mp4Encoder.ts';
import {
  closeStudioSettingsDialog,
  isStudioSettingsDialogOpen,
  openStudioSettingsDialog,
} from './StudioModals.ts';
import { ICONS, renderBrandLogoSvg } from './icons.ts';
import { SpriteEditorView } from './SpriteEditorView.ts';

async function copyTextWithFallback(text: string): Promise<void> {
  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return;
    } catch {
      // Fall through to execCommand fallback inside sandboxed iframes
    }
  }
  const ta = document.createElement('textarea');
  ta.value = text;
  ta.setAttribute('readonly', '');
  ta.style.position = 'fixed';
  ta.style.opacity = '0';
  document.body.appendChild(ta);
  ta.select();
  const ok = document.execCommand('copy');
  ta.remove();
  if (!ok) {
    throw new Error('Clipboard copy is blocked here.');
  }
}

function escapeHtmlStatic(str: string): string {
  return String(str)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

export class StudioNotifier {
  private static toastRegion: ToastRegionHandle | null = null;
  private static errorLogSink: ((line: string) => void) | null = null;
  private static recoveryHandler: (() => Promise<void> | void) | null = null;

  public static setErrorLogSink(sink: ((line: string) => void) | null): void {
    this.errorLogSink = sink;
  }

  public static setRecoveryHandler(handler: (() => Promise<void> | void) | null): void {
    this.recoveryHandler = handler;
  }

  public static teardown(): void {
    this.toastRegion?.destroy();
    this.toastRegion = null;
  }

  private static emitErrorLog(message: string, detail?: string): void {
    const line =
      detail && detail.trim() && detail.trim() !== message.trim()
        ? `${message}: ${detail.trim()}`
        : message;
    this.errorLogSink?.(line);
  }

  private static canSendErrorToChat(): boolean {
    return getHostCapabilities().canMessage;
  }

  private static getToastRegion(): ToastRegionHandle {
    if (!this.toastRegion) {
      this.toastRegion = createToastRegion({
        document,
        mountParent: document.body,
        ariaLabel: 'Game Studio notifications',
      });
    }
    return this.toastRegion;
  }

  public static show(
    message: string,
    type: 'info' | 'success' | 'error' = 'info',
    duration = 4000,
    detail?: string
  ): () => void {
    const region = this.getToastRegion();
    const tone: ToastTone =
      type === 'success' ? 'success' : type === 'error' ? 'danger' : 'info';
    const cleanDetail = (detail || '').trim();
    const actions: ToastAction[] = [];

    if (type === 'error' && this.canSendErrorToChat()) {
      actions.push({
        label: 'Send to Agent',
        primary: true,
        onClick: async (dismiss) => {
          try {
            await sendStudioErrorToChat({
              errorTitle: message,
              errorDetail: cleanDetail || message,
            });
            dismiss();
            this.success('Sent error to Agent.', 2400);
          } catch (err: any) {
            const errMsg = err?.message || String(err);
            console.error('[StudioNotifier] Failed to send error to agent:', {
              message,
              error: errMsg,
              raw: err,
            });
            this.emitErrorLog(`Send to Agent failed for "${message}"`, errMsg);
            region.show({
              tone: 'danger',
              title: `Send to Agent failed for "${message}"`,
              message: cleanDetail
                ? `${cleanDetail}\n\n[Send to Agent failed]\n${errMsg}`
                : `[Send to Agent failed]\n${errMsg}`,
              durationMs: 0,
            });
          }
        },
      });
    }

    const item = region.show({
      tone,
      title: cleanDetail ? message : undefined,
      message: cleanDetail || message,
      actions: actions.length > 0 ? actions : undefined,
      durationMs: duration,
    });

    return () => {
      item.dismiss();
    };
  }

  public static info(message: string, duration = 3000): () => void {
    return this.show(message, 'info', duration);
  }

  public static success(message: string, duration = 3800): void {
    this.show(message, 'success', duration);
  }

  public static error(message: string, detail?: string): void {
    console.error('[Game Studio Error]', {
      timestamp: new Date().toISOString(),
      message,
      detail: detail || '',
    });
    this.emitErrorLog(message, detail);
    this.show(message, 'error', 0, detail);
  }

  public static fatal(title: string, error: unknown, context?: string): void {
    console.error('[Game Studio FATAL]', title, error, context ?? '');
    const existing = document.getElementById('fatal-error-overlay');
    if (existing) {
      existing.remove();
    }

    const overlay = document.createElement('div');
    overlay.id = 'fatal-error-overlay';
    overlay.className = 'modal-overlay';
    overlay.setAttribute('role', 'alertdialog');
    overlay.setAttribute('aria-modal', 'true');

    const errorMessage =
      error instanceof Error ? `${error.name}: ${error.message}` : String(error);
    const errorStack = error instanceof Error && error.stack ? error.stack : '';

    const detailLines = [
      context ? `[Context] ${context}` : '',
      errorMessage,
      errorStack && errorStack !== errorMessage ? errorStack : '',
    ]
      .filter(Boolean)
      .join('\n\n');

    overlay.innerHTML = `
      <div class="fatal-dialog">
        <div class="fatal-icon-wrap">${ICONS.alert}</div>
        <h2 class="fatal-title"></h2>
        <p class="fatal-desc">Game Studio encountered a critical error:</p>
        <pre class="fatal-pre"></pre>
        <div class="fatal-actions">
          ${this.canSendErrorToChat() ? `<button type="button" class="btn btn-sm btn-primary" id="fatal-send-agent-btn">${ICONS.sendUp}<span>Send to Agent</span></button>` : ''}
          <button type="button" class="btn btn-sm btn-danger" id="fatal-reconnect-btn">Reconnect</button>
          <button type="button" class="btn btn-sm btn-outline" id="fatal-dismiss-btn">Dismiss (Esc)</button>
        </div>
      </div>
    `;

    const titleNode = overlay.querySelector('.fatal-title');
    if (titleNode) titleNode.textContent = title;
    const preNode = overlay.querySelector('.fatal-pre');
    if (preNode) preNode.textContent = detailLines;

    const cleanup = () => {
      window.removeEventListener('keydown', onEsc);
      overlay.remove();
    };
    const onEsc = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        cleanup();
      }
    };
    window.addEventListener('keydown', onEsc);

    const fatalSendBtn = overlay.querySelector('#fatal-send-agent-btn') as HTMLButtonElement | null;
    fatalSendBtn?.addEventListener('click', async () => {
      if (!fatalSendBtn) return;
      fatalSendBtn.disabled = true;
      fatalSendBtn.innerHTML = `${ICONS.spinner}<span>Sending...</span>`;
      try {
        await sendStudioErrorToChat({ errorTitle: title, errorDetail: detailLines });
        fatalSendBtn.innerHTML = `${ICONS.check}<span>Sent to Agent</span>`;
      } catch (err) {
        fatalSendBtn.disabled = false;
        fatalSendBtn.innerHTML = `${ICONS.sendUp}<span>Retry Send</span>`;
        console.error('[StudioNotifier] Failed to send fatal error to agent:', err);
      }
    });

    const reconnectBtn = overlay.querySelector('#fatal-reconnect-btn') as HTMLButtonElement | null;
    reconnectBtn?.addEventListener('click', async () => {
      if (!reconnectBtn) return;
      if (!this.recoveryHandler) {
        cleanup();
        return;
      }
      reconnectBtn.disabled = true;
      reconnectBtn.textContent = 'Reconnecting...';
      try {
        await this.recoveryHandler();
        cleanup();
      } catch (err) {
        reconnectBtn.disabled = false;
        reconnectBtn.textContent = 'Retry Reconnect';
        const errText = err instanceof Error ? err.message : String(err);
        if (preNode) {
          preNode.textContent = `${detailLines}\n\n[Reconnect failed]\n${errText}`;
        }
        console.error('[StudioNotifier] Recovery reconnect failed:', err);
      }
    });
    overlay.querySelector('#fatal-dismiss-btn')?.addEventListener('click', cleanup);

    document.body.appendChild(overlay);
  }
}

export class PlaytestStudioUI {
  private appRootEl: HTMLElement;
  private headerEl: HTMLElement;
  private annotationBarEl: HTMLElement;
  private viewportEl: HTMLElement;
  private bugBarEl: HTMLElement;
  private readonly tooltips: KitTooltipsHandle;
  private playtestPrimaryToolbar!: ResponsiveToolbarHandle;
  private playtestAnnotationToolbar!: ResponsiveToolbarHandle;
  private previewFolderPicker!: FilePickerDialogHandle;
  private captureSavePicker!: FilePickerDialogHandle;
  private pendingCaptureSave: {
    sourcePath: string;
    filename: string;
    summaryLabel: string;
  } | null = null;
  private toolbarLayout: ToolbarLayout = 'wrap';

  public readonly annotator: BugAnnotator;
  public readonly runner: WasmRunner;
  private readonly h264Scrubber = new H264FrameScrubber();

  private activePkg = '.';
  private discoveredPackages: string[] = ['.'];
  private activeGitMeta: GitWorkspaceMeta | null = null;
  private previewWorkspacePath = '';
  private isDemoRunning = false;
  private workspaceSpriteProjects: SpriteProjectListItem[] = [];
  private checkoutDrawerOpen = false;
  private isOpeningAuthSetup = false;
  private activeDvrIndex = 0;
  private dvrTrimStartIndex = 0;
  private dvrTrimEndIndex = 0;
  private annotatedDvrIndex: number | null = null;
  private prevAnnotationCount = 0;
  private pauseSyncPromise: Promise<void> | null = null;
  private keypadVisible = false;
  private logsDrawerVisible = false;
  private snapshotsDrawerVisible = false;
  private latestSnapshots: PlaytestSnapshotSummary[] = [];
  private sessionBridgeClient: PlaytestSessionBridgeClient | null = null;
  private isBuilding = false;
  private isDockBusy = false;
  private lastBuildFailure: BuildWasmFailure | null = null;
  private hostCaps: PlaytestHostCapabilities = getHostCapabilities();
  private appSettings: AppSettingsOutput | null = null;
  private settingsSnapshot: TwoTierSettingsSnapshot<GameStudioPreferences> =
    resolveEffectiveSettings(DEFAULT_GAME_STUDIO_PREFERENCES, {}, {}, { workspaceBound: false });
  private authSetupController!: AuthSetupController;
  private authSetupDialog!: ConfigureAISupportDialogHandle;
  private bindControl!: WorkspaceBindControlHandle<PlaytestAwaitBindPayload>;
  private studioMode: 'playtest' | 'sprites' = 'playtest';
  private lastPlaytestPanel: 'ready' | 'building' | 'game' | 'error' = 'ready';
  private spriteEditor!: SpriteEditorView;

  // Zone 4 Agent Dock state
  private captureMode: 'frame' | 'clip' = 'frame';
  private dvrExportMode: DvrExportMode = 'realtime';
  private includeLogs = true;
  private includeSpriteContext = true;
  private attachedSummary: string | null = null;

  private runnerMountEl!: HTMLElement;
  private viewportFrameEl!: HTMLElement;
  private dvrDockEl!: HTMLElement;
  private annotationStageEl!: HTMLElement;
  private readyStateEl!: HTMLElement;
  private buildingStateEl!: HTMLElement;
  private errorStateEl!: HTMLElement;
  private gameStageEl!: HTMLElement;
  private spriteEditorStageEl!: HTMLElement;
  private focusPillEl!: HTMLElement;
  private keypadOverlayEl!: HTMLElement;
  private logsDrawerEl!: HTMLElement;
  private snapshotsDrawerEl!: HTMLElement;

  constructor(containers: {
    appRootEl: HTMLElement;
    headerEl: HTMLElement;
    annotationBarEl: HTMLElement;
    viewportEl: HTMLElement;
    bugBarEl: HTMLElement;
  }) {
    this.appRootEl = containers.appRootEl;
    this.headerEl = containers.headerEl;
    this.annotationBarEl = containers.annotationBarEl;
    this.viewportEl = containers.viewportEl;
    this.bugBarEl = containers.bugBarEl;
    this.tooltips = initKitTooltips({ root: document, mountParent: document.body });

    // Shadow-DOM Lazy App AI auth dialog: starts closed, always dismissible back to non-AI mode
    this.authSetupController = new AuthSetupController({
      status: toAuthStatusSnapshot(null),
      open: false,
      allowDismiss: true,
      mandatory: false,
      bridge: {
        configureEnterpriseAuth: async ({ project, location }) => {
          const updated = await appConfigureEnterpriseAuth({ project, location });
          this.appSettings = updated;
          return {
            status: toAuthStatusSnapshot(updated),
            message: 'Saved. Select Test to verify your connection.',
          };
        },
        refreshAuth: async ({ expected_backend }) => {
          const fresh = await appRefreshAuth(expected_backend);
          this.appSettings = fresh;
          const snap = toAuthStatusSnapshot(fresh);
          return {
            ok: snap.configured,
            status: snap,
            message: snap.detail || undefined,
          };
        },
      },
    });
    this.authSetupDialog = createConfigureAISupportDialog({
      controller: this.authSetupController,
      mountParent: document.body,
      copyText: copyTextWithFallback,
    });

    this.renderHeader();
    this.mountWorkspaceBindControl();
    this.renderAnnotationBar();
    this.renderViewport();
    this.mountPreviewFolderPicker();
    this.mountCaptureSavePicker();
    this.renderAgentDock();

    const spritesToolbarEl = this.annotationBarEl.querySelector(
      '#zone2-sprites-toolbar'
    ) as HTMLElement;
    this.spriteEditor = new SpriteEditorView(this.spriteEditorStageEl, {
      toolbarEl: spritesToolbarEl,
      toolbarLayout: this.toolbarLayout,
      onStateChange: () => this.syncDockUI(),
      ensureAppAIAuth: (reason) => this.ensureAppAIAuth(reason),
    });
    this.applyToolbarLayout(this.toolbarLayout);

    const baseCanvas = this.viewportEl.querySelector(
      '#annotation-base-canvas'
    ) as HTMLCanvasElement;
    const overlayCanvas = this.viewportEl.querySelector(
      '#annotation-overlay-canvas'
    ) as HTMLCanvasElement;

    this.annotator = new BugAnnotator({
      baseCanvas,
      overlayCanvas,
      width: 640,
      height: 360,
      onHistoryChange: () => {
        const count = this.annotator.getShapes().length;
        if (count > this.prevAnnotationCount) {
          this.annotatedDvrIndex = this.activeDvrIndex;
          const total = this.getDvrTotalFrames();
          if (total > 0) {
            const last = total - 1;
            const targetEnd = Math.max(0, Math.min(last, this.annotatedDvrIndex));
            this.dvrTrimEndIndex = targetEnd;
            if (this.dvrTrimStartIndex > targetEnd) {
              this.dvrTrimStartIndex =
                this.dvrExportMode === 'inspection'
                  ? Math.max(0, targetEnd - INSPECTION_MAX_FRAMES + 1)
                  : 0;
            } else if (
              this.dvrExportMode === 'inspection' &&
              targetEnd - this.dvrTrimStartIndex + 1 > INSPECTION_MAX_FRAMES
            ) {
              this.dvrTrimStartIndex = Math.max(0, targetEnd - INSPECTION_MAX_FRAMES + 1);
            }
            this.updateDvrScrubberUI();
            this.syncDockUI();
          }
        } else if (count === 0 && !this.annotator.canRedo()) {
          this.annotatedDvrIndex = null;
        }
        this.prevAnnotationCount = count;
        this.updateAnnotationControlsUI();
      },
    });

    this.runner = new WasmRunner(this.runnerMountEl, {
      onFrameRecorded: () => {
        if (!this.runner.isPaused()) {
          const total = this.getDvrTotalFrames();
          this.activeDvrIndex = Math.max(0, total - 1);
          this.resetDvrTrimToFullRange();
        }
        this.updateDvrScrubberUI();
        if (
          this.runner.isPaused() &&
          !this.annotator.hasFrozenFrame() &&
          this.annotator.getShapes().length === 0
        ) {
          const liveCanvas = this.runner.getFrozenCanvas();
          if (liveCanvas && liveCanvas.width > 0 && liveCanvas.height > 0) {
            this.loadAnnotatorFromLiveCanvas(liveCanvas);
          }
        }
      },
      onPauseChange: (paused) => {
        this.handlePauseStateChanged(paused);
      },
      onFocusChange: (focused) => {
        this.updateFocusPillUI(focused);
      },
      onTelemetry: (telemetry) => {
        this.syncTelemetryUI(telemetry);
      },
      onLog: (_level, _line, allLogs) => {
        this.updateLogsUI(allLogs);
      },
      onPanic: (message, allLogs) => {
        this.updateLogsUI(allLogs);
        this.showRuntimePanicView(message);
      },
    });
    StudioNotifier.setErrorLogSink((line) => this.runner.appendLog('error', line));

    this.bindEvents();
    this.setHostCapabilities(this.hostCaps);
    this.syncContextualStripUI();
    this.syncDockUI();
  }

  public setHostCapabilities(caps: PlaytestHostCapabilities): void {
    this.hostCaps = caps;
    this.bindControl?.setCanSendMessage(caps.canMessage);
    this.updateChatCapabilitiesUI();
  }

  private hasSpriteContext(): boolean {
    const ctx = this.spriteEditor?.getContextSummary();
    return Boolean(ctx && (ctx.atlasPngPath || ctx.activePngPath || ctx.refPath));
  }

  private hasActionableContext(): boolean {
    if (this.studioMode === 'sprites') {
      const note = this.getComposerElement()?.value.trim() || '';
      return (this.includeSpriteContext && this.hasSpriteContext()) || note.length > 0;
    }
    return this.runner.isRunning() || this.lastBuildFailure !== null;
  }

  private isBuildErrorMode(): boolean {
    return this.studioMode === 'playtest' && this.lastBuildFailure !== null && !this.runner.isRunning();
  }

  private updateChatCapabilitiesUI(): void {
    const { canFullscreen, displayMode } = this.hostCaps;

    const fullscreenBtn = this.annotationBarEl.querySelector(
      '#btn-fullscreen-toggle'
    ) as HTMLButtonElement | null;
    if (fullscreenBtn) {
      const isFs = displayMode === 'fullscreen';
      fullscreenBtn.classList.toggle('hidden', !canFullscreen);
      fullscreenBtn.disabled = !canFullscreen;
      fullscreenBtn.innerHTML = isFs ? ICONS.exitFullscreen : ICONS.fullscreen;
      const tip = isFs ? 'Exit Fullscreen' : 'Fullscreen Playtest';
      fullscreenBtn.setAttribute('data-kit-tooltip', tip);
      fullscreenBtn.setAttribute('aria-label', tip);
      fullscreenBtn.setAttribute('aria-pressed', String(isFs));
    }

    const sendBuildErrBtn = this.viewportEl.querySelector(
      '#btn-send-build-error'
    ) as HTMLButtonElement | null;
    if (sendBuildErrBtn) {
      sendBuildErrBtn.classList.toggle('hidden', !this.hostCaps.canMessage);
      sendBuildErrBtn.disabled = !this.hostCaps.canMessage;
    }

    this.updateHeaderInputsUI();
    this.syncDockUI();
  }

  private syncDockUI(): void {
    const { canMessage, canUpdateModelContext, canCallServerTools } = this.hostCaps;
    const hasAnyDockCap = canMessage || canUpdateModelContext;
    this.bugBarEl.classList.toggle('hidden', !hasAnyDockCap);

    const isSprites = this.studioMode === 'sprites';
    const actionable = this.hasActionableContext();
    const buildErrMode = this.isBuildErrorMode();
    const canCaptureGame = !isSprites && this.runner.isRunning();

    // (a) Conditional 24px Attached-State Banner
    const attachedBanner = this.bugBarEl.querySelector('#dock-attached-banner') as HTMLElement | null;
    const attachedLabel = this.bugBarEl.querySelector('#dock-attached-label') as HTMLElement | null;
    if (attachedBanner && attachedLabel) {
      const showAttached = Boolean(this.attachedSummary && canUpdateModelContext);
      attachedBanner.classList.toggle('hidden', !showAttached);
      attachedLabel.textContent = this.attachedSummary
        ? `Attached to next chat message · ${this.attachedSummary}`
        : 'Attached to next chat message';
    }

    // (b) M3 Input Chip Context Tray
    const spriteChip = this.bugBarEl.querySelector('#chip-sprite-context') as HTMLButtonElement | null;
    const spriteLabel = this.bugBarEl.querySelector('#chip-sprite-label') as HTMLElement | null;
    const buildErrChip = this.bugBarEl.querySelector('#chip-build-error') as HTMLButtonElement | null;
    const frameChip = this.bugBarEl.querySelector('#chip-frame') as HTMLButtonElement | null;
    const clipChip = this.bugBarEl.querySelector('#chip-clip') as HTMLButtonElement | null;
    const trimChip = this.bugBarEl.querySelector('#chip-clip-trim') as HTMLButtonElement | null;
    const inspectionChip = this.bugBarEl.querySelector('#chip-clip-inspection') as HTMLButtonElement | null;
    const logsChip = this.bugBarEl.querySelector('#chip-logs') as HTMLButtonElement | null;
    const downloadBtn = this.bugBarEl.querySelector('#btn-dock-download') as HTMLButtonElement | null;

    if (spriteChip) {
      const hasSprite = this.hasSpriteContext();
      spriteChip.classList.toggle('hidden', !isSprites);
      spriteChip.setAttribute('aria-pressed', String(hasSprite && this.includeSpriteContext));
      spriteChip.disabled = !hasSprite || this.isDockBusy;
      if (spriteLabel) {
        const ctx = this.spriteEditor?.getContextSummary();
        if (ctx?.atlasPngPath) {
          spriteLabel.textContent = `${ctx.characterName} · atlas`;
        } else if (ctx?.activePngPath) {
          spriteLabel.textContent = `${ctx.characterName} · ${ctx.activeAction || 'strip'}`;
        } else if (ctx?.refPath) {
          spriteLabel.textContent = `${ctx.characterName} · ref`;
        } else {
          spriteLabel.textContent = 'Sprite Studio';
        }
      }
    }

    if (buildErrChip) {
      buildErrChip.classList.toggle('hidden', isSprites || !buildErrMode);
      buildErrChip.setAttribute('aria-pressed', String(buildErrMode));
      buildErrChip.disabled = this.isDockBusy;
    }

    if (frameChip) {
      frameChip.classList.toggle('hidden', isSprites);
      const frameActive = canCaptureGame && this.captureMode === 'frame';
      frameChip.setAttribute('aria-pressed', String(frameActive));
      frameChip.disabled = !canCaptureGame || this.isDockBusy;
    }

    if (clipChip) {
      clipChip.classList.toggle('hidden', isSprites);
      const clipActive = canCaptureGame && this.captureMode === 'clip';
      clipChip.setAttribute('aria-pressed', String(clipActive));
      clipChip.disabled = !canCaptureGame || this.isDockBusy;
    }

    if (trimChip) {
      const showTrimChip = !isSprites && canCaptureGame && this.captureMode === 'clip' && !this.runner.isPaused();
      trimChip.classList.toggle('hidden', !showTrimChip);
      trimChip.disabled = !canCaptureGame || this.isDockBusy;
    }

    const isInspection = this.dvrExportMode === 'inspection';
    if (inspectionChip) {
      inspectionChip.classList.toggle('hidden', isSprites || this.captureMode !== 'clip');
      inspectionChip.setAttribute('aria-pressed', String(canCaptureGame && isInspection));
      inspectionChip.disabled = !canCaptureGame || this.isDockBusy;
    }

    if (logsChip) {
      logsChip.classList.toggle('hidden', isSprites);
      logsChip.setAttribute('aria-pressed', String(canCaptureGame && this.includeLogs));
      logsChip.disabled = !canCaptureGame || this.isDockBusy;
    }

    const clipLabel = this.getClipDescription(true);

    if (downloadBtn) {
      downloadBtn.classList.toggle('hidden', isSprites || !canCallServerTools);
      downloadBtn.disabled = isSprites || !canCallServerTools || !canCaptureGame || this.isDockBusy;
      const dlTip =
        this.captureMode === 'clip'
          ? `Save ${clipLabel} (.mp4)`
          : 'Save Annotated Frame (.png)';
      downloadBtn.setAttribute('data-kit-tooltip', dlTip);
      downloadBtn.setAttribute('aria-label', dlTip);
    }

    // (c) Composer + Strictly 2 Action Buttons (Attach & Send)
    const composer = this.bugBarEl.querySelector('#bug-note-input') as HTMLTextAreaElement | null;
    const attachBtn = this.bugBarEl.querySelector('#btn-dock-attach') as HTMLButtonElement | null;
    const sendBtn = this.bugBarEl.querySelector('#btn-dock-send') as HTMLButtonElement | null;

    if (composer) {
      composer.placeholder = isSprites
        ? 'Ask agent to wire this sprite sheet into Go, or tweak animations...'
        : buildErrMode
          ? 'Add context about this build error...'
          : canCaptureGame
            ? 'Describe bug or note...'
            : 'Run a game to capture frames, clips, or logs...';
    }

    if (attachBtn) {
      attachBtn.classList.toggle('hidden', !canUpdateModelContext);
      attachBtn.disabled = !canUpdateModelContext || !actionable || this.isDockBusy;
      const attachTip = isSprites
        ? 'Attach Sprite Studio context to next chat message'
        : buildErrMode
          ? 'Attach Build Error to next chat message'
          : this.captureMode === 'clip'
            ? `Attach ${clipLabel} to next chat message`
            : 'Attach Annotated Frame to next chat message';
      attachBtn.setAttribute('data-kit-tooltip', attachTip);
      attachBtn.setAttribute('aria-label', `${attachTip} (Shift+Cmd+Enter)`);
    }

    if (sendBtn) {
      sendBtn.classList.toggle('hidden', !canMessage);
      sendBtn.disabled = !canMessage || !actionable || this.isDockBusy;
      const sendTip = isSprites
        ? 'Send Sprite Studio context to chat'
        : buildErrMode
          ? 'Send Build Error to chat now'
          : this.captureMode === 'clip'
            ? `Send ${clipLabel} to chat`
            : 'Send Annotated Frame to chat';
      sendBtn.setAttribute('data-kit-tooltip', sendTip);
      sendBtn.setAttribute('aria-label', `${sendTip} (Cmd+Enter)`);
    }
  }

  private applyWorkspaceBinding(
    info: WorkspaceInfo | null,
    spriteProjects: SpriteProjectListItem[] | undefined,
    forceReset = false
  ): void {
    const prevWS = getWorkspacePath().trim();
    const rawWS = (info?.workspace || '').trim();
    const nextWS = isScratchWorkspacePath(rawWS) ? '' : rawWS;
    const safeInfo = nextWS ? info : null;
    const workspaceChanged = nextWS !== prevWS || (Boolean(nextWS) && !isWorkspaceBound());

    if (nextWS) {
      this.previewWorkspacePath = '';
      this.isDemoRunning = false;
    } else if (isWorkspaceBound() || isScratchWorkspacePath(rawWS)) {
      setWorkspaceBound(false);
      this.bindControl?.setState({ bound: false });
    }

    if (workspaceChanged || forceReset) {
      // Switching checkouts always resets both Playtest and Sprite Studio cleanly
      // so stale state, running WASM, build errors, or sprite sheets never leak across checkouts.
      this.runner.destroy();
      this.runner.clearConsoleLogs();
      this.updateLogsUI([]);
      this.lastBuildFailure = null;
      this.attachedSummary = null;
      this.activeDvrIndex = 0;
      this.dvrTrimStartIndex = 0;
      this.dvrTrimEndIndex = 0;
      this.annotatedDvrIndex = null;
      this.prevAnnotationCount = 0;
      this.h264Scrubber.cancel();
      this.annotator.resetHistory();
      this.checkoutDrawerOpen = false;
      this.lastPlaytestPanel = 'ready';
      const pauseBtn = this.annotationBarEl.querySelector('#btn-pause-toggle') as HTMLButtonElement | null;
      if (pauseBtn) {
        pauseBtn.disabled = true;
        pauseBtn.innerHTML = ICONS.pause;
        pauseBtn.setAttribute('aria-pressed', 'false');
      }
      if (this.studioMode === 'playtest') {
        this.annotationStageEl.classList.add('hidden');
        this.dvrDockEl.classList.add('hidden');
        this.viewportFrameEl.classList.remove('is-annotating');
        this.buildingStateEl.classList.add('hidden');
        this.gameStageEl.classList.add('hidden');
        this.errorStateEl.classList.add('hidden');
        this.readyStateEl.classList.remove('hidden');
      }
    }

    this.activeGitMeta = safeInfo?.git ?? null;
    setWorkspaceGitMeta(this.activeGitMeta);
    this.workspaceSpriteProjects = Array.isArray(spriteProjects) ? [...spriteProjects] : [];

    if (safeInfo && nextWS) {
      this.discoveredPackages =
        Array.isArray(safeInfo.packages) && safeInfo.packages.length > 0
          ? [...safeInfo.packages]
          : [safeInfo.pkg || '.'];
      this.activePkg = (safeInfo.pkg || '.').trim() || '.';
    } else {
      this.discoveredPackages = ['.'];
      this.activePkg = '.';
    }

    if (nextWS !== prevWS) {
      setWorkspacePath(nextWS);
    }
    if (nextWS && !isScratchWorkspacePath(nextWS)) {
      setWorkspaceBound(true);
      const repoName =
        this.activeGitMeta?.repoName || nextWS.split('/').filter(Boolean).pop() || nextWS;
      this.bindControl?.setState({
        bound: true,
        workspace: nextWS,
        repoName,
        branch: this.activeGitMeta?.branch,
        isLinkedWorktree: Boolean(this.activeGitMeta?.isWorktree),
      });
    } else {
      setWorkspaceBound(false);
      this.bindControl?.setState({ bound: false });
    }

    if (workspaceChanged || forceReset) {
      this.spriteEditor.resetForWorkspace(nextWS, this.workspaceSpriteProjects);
    } else if (Array.isArray(spriteProjects)) {
      this.spriteEditor.setWorkspaceSpriteProjects(this.workspaceSpriteProjects);
    }

    this.updateHeaderInputsUI();
    this.syncContextualStripUI();
    this.renderCheckoutDrawer();
    this.syncDockUI();

    if (nextWS && this.hostCaps.canCallServerTools) {
      void this.syncTwoTierSettings();
    }
  }

  public applyOpenPlaytestPayload(payload: OpenPlaytestPayload): void {
    const bindErr = (payload.bindError ?? payload.bind_error ?? '').trim();
    if (bindErr) {
      this.bindControl?.notifyExternalBindFailed(bindErr);
      return;
    }

    if (typeof payload.runnerOrigin === 'string' && payload.runnerOrigin.trim()) {
      this.runner.setTrustedRunnerOrigin(payload.runnerOrigin);
    }
    if (typeof payload.muted === 'boolean') {
      this.applyMutedState(payload.muted);
    }
    if (payload.theme) {
      setThemePreference(normalizeThemePreference(payload.theme));
    }
    if (isToolbarLayout(payload.toolbarLayout)) {
      this.applyToolbarLayout(payload.toolbarLayout);
    }
    const rawWS = typeof payload.workspace === 'string' ? payload.workspace.trim() : '';
    const ws = isScratchWorkspacePath(rawWS) ? '' : rawWS;
    if (payload.twoTierSettings) {
      this.applyTwoTierSettingsSnapshot(
        normalizeTwoTierSettingsResponse(payload.twoTierSettings, Boolean(ws))
      );
    }

    if (ws && this.bindControl?.isBinding()) {
      this.bindControl.notifyExternalBound({
        bound: true,
        ...payload,
        workspace: ws,
      });
      return;
    }

    const info: WorkspaceInfo | null = ws
      ? {
          workspace: ws,
          pkg: (payload.pkg || '.').trim() || '.',
          packages:
            Array.isArray(payload.packages) && payload.packages.length > 0
              ? payload.packages
              : [(payload.pkg || '.').trim() || '.'],
          hasGoMod: Boolean(payload.hasGoMod),
          git: payload.git,
        }
      : null;

    this.applyWorkspaceBinding(info, payload.workspaceSpriteProjects, false);

    if (payload.autoBuild && isWorkspaceBound() && !this.isBuilding) {
      void this.handleBuildAndRun();
    }
  }

  public applyPlaytestState(state: PlaytestStatePayload): void {
    if (typeof state.captureUploadUrl === 'string' && typeof state.uploadToken === 'string') {
      setCaptureUploadConfig(state.captureUploadUrl, state.uploadToken);
    }
    if (typeof state.runnerOrigin === 'string' && state.runnerOrigin.trim()) {
      this.runner.setTrustedRunnerOrigin(state.runnerOrigin);
      if (typeof state.uploadToken === 'string' && state.uploadToken.trim()) {
        this.startLiveSessionBridge(state.runnerOrigin.trim(), state.uploadToken.trim());
      }
    }
    if (state.settings) {
      this.applyAppSettings(state.settings);
    }
    if (typeof state.muted === 'boolean') {
      this.applyMutedState(state.muted);
    }
    if (state.theme) {
      setThemePreference(normalizeThemePreference(state.theme));
    }
    if (isToolbarLayout(state.toolbarLayout)) {
      this.applyToolbarLayout(state.toolbarLayout);
    }
    const rawIncomingWS = typeof state.workspace === 'string' ? state.workspace.trim() : '';
    const incomingWS = isScratchWorkspacePath(rawIncomingWS) ? '' : rawIncomingWS;
    if (state.twoTierSettings) {
      this.applyTwoTierSettingsSnapshot(
        normalizeTwoTierSettingsResponse(
          state.twoTierSettings,
          isWorkspaceBound() || Boolean(incomingWS)
        )
      );
    }

    if (!isWorkspaceBound() && incomingWS) {
      this.applyWorkspaceBinding(
        {
          workspace: incomingWS,
          pkg: (state.pkg || '.').trim() || '.',
          packages:
            Array.isArray(state.packages) && state.packages.length > 0
              ? state.packages
              : [(state.pkg || '.').trim() || '.'],
          hasGoMod: Boolean(state.hasGoMod),
          git: state.git,
        },
        state.workspaceSpriteProjects,
        false
      );
      return;
    }
    if (incomingWS && isWorkspaceBound() && incomingWS === getWorkspacePath().trim()) {
      if (state.git !== undefined) {
        this.activeGitMeta = state.git ?? null;
        setWorkspaceGitMeta(this.activeGitMeta);
      }
      if (Array.isArray(state.packages) && state.packages.length > 0) {
        this.discoveredPackages = [...state.packages];
      }
      if (Array.isArray(state.workspaceSpriteProjects)) {
        this.workspaceSpriteProjects = [...state.workspaceSpriteProjects];
        this.spriteEditor.setWorkspaceSpriteProjects(this.workspaceSpriteProjects);
      }
    }
    this.updateHeaderInputsUI();
    this.syncContextualStripUI();
    this.renderCheckoutDrawer();
  }

  public async syncTwoTierSettings(): Promise<void> {
    if (!this.hostCaps.canCallServerTools) return;
    try {
      const snap = await fetchTwoTierSettings(isWorkspaceBound() ? getWorkspacePath() : undefined);
      this.applyTwoTierSettingsSnapshot(snap);
    } catch {
      // Non-fatal: retain current effective defaults if server does not have persisted settings yet
    }
  }

  private applyTwoTierSettingsSnapshot(
    snapshot: TwoTierSettingsSnapshot<GameStudioPreferences>
  ): void {
    this.settingsSnapshot = snapshot;
    const eff = snapshot.effective;
    if (typeof eff.muted === 'boolean') {
      this.applyMutedState(eff.muted);
    }
    if (eff.theme) {
      setThemePreference(normalizeThemePreference(eff.theme));
    }
    if (isToolbarLayout(eff.toolbarLayout)) {
      this.applyToolbarLayout(eff.toolbarLayout);
    }
    const nextDefaultPkg = typeof eff.defaultPkg === 'string' ? eff.defaultPkg.trim() : '';
    if (nextDefaultPkg && nextDefaultPkg !== this.activePkg) {
      this.activePkg = nextDefaultPkg;
      this.updateHeaderInputsUI();
      this.renderCheckoutDrawer();
    }
  }

  private applyToolbarLayout(layout: ToolbarLayout): void {
    this.toolbarLayout = layout;
    this.playtestPrimaryToolbar?.setLayout(layout);
    this.playtestAnnotationToolbar?.setLayout(layout);
    this.spriteEditor?.setToolbarLayout(layout);
  }

  private applyMutedState(muted: boolean): void {
    this.runner.setMuted(muted);
    const muteBtn = this.annotationBarEl.querySelector('#btn-mute-toggle') as HTMLButtonElement | null;
    if (muteBtn) {
      muteBtn.innerHTML = muted ? ICONS.volumeOff : ICONS.volume;
      muteBtn.setAttribute('aria-pressed', String(muted));
      const tip = muted ? 'Unmute Game Audio' : 'Mute Game Audio';
      muteBtn.setAttribute('data-kit-tooltip', tip);
      muteBtn.setAttribute('aria-label', tip);
    }
  }

  public resetStudioState(): void {
    this.cancelPendingBind();
    this.isBuilding = false;
    this.isDockBusy = false;
    this.pauseSyncPromise = null;
    this.activeDvrIndex = 0;
    this.dvrTrimStartIndex = 0;
    this.dvrTrimEndIndex = 0;
    this.annotatedDvrIndex = null;
    this.prevAnnotationCount = 0;
    this.attachedSummary = null;
    this.h264Scrubber.cancel();
    clearCaptureUploadConfig();
    this.annotator.resetHistory();
    this.showReadyStateView();
    this.setBuildButtonsLoading(false);
    this.updateDvrScrubberUI();
    this.updateChatCapabilitiesUI();
  }

  public teardown(): void {
    this.sessionBridgeClient?.stop();
    this.sessionBridgeClient = null;
    this.cancelPendingBind();
    this.bindControl?.destroy();
    this.authSetupDialog?.destroy();
    this.previewFolderPicker?.destroy();
    this.captureSavePicker?.destroy();
    this.pendingCaptureSave = null;
    this.tooltips?.destroy();
    StudioNotifier.teardown();
    this.isBuilding = false;
    this.isDockBusy = false;
    this.isDemoRunning = false;
    this.pauseSyncPromise = null;
    this.h264Scrubber.cancel();
    this.spriteEditor.destroy();
    this.runner.destroy();
    clearCaptureUploadConfig();
  }

  private getEffectivePlaytestWorkspace(): string {
    return (isWorkspaceBound() ? getWorkspacePath() : this.previewWorkspacePath).trim();
  }

  /**
   * Compact Zone 1 package label for bound or previewed projects.
   */
  private formatProjectBadgeLabel(workspacePath: string, pkg: string): string {
    const trimmed = (workspacePath || '').trim().replace(/\/+$/, '');
    if (!trimmed) {
      return '';
    }
    const cleanPkg = (pkg || '.').trim() || '.';
    if (cleanPkg !== '.') {
      return cleanPkg.replace(/^\.\//, '');
    }
    const parts = trimmed.split('/').filter(Boolean);
    return parts[parts.length - 1] || trimmed;
  }

  private toggleCheckoutDrawer(): void {
    dismissKitTooltips(document);
    const ws = this.getEffectivePlaytestWorkspace();
    if (!ws) {
      return;
    }
    this.checkoutDrawerOpen = !this.checkoutDrawerOpen;
    this.renderCheckoutDrawer();
  }

  private renderCheckoutDrawer(): void {
    const drawerEl = this.viewportEl.querySelector('#workspace-checkout-drawer') as HTMLElement | null;
    const projectPillEl = this.headerEl.querySelector('#playtest-project-label') as HTMLElement | null;
    if (!drawerEl) return;
    const ws = this.getEffectivePlaytestWorkspace();
    if (!ws || !this.checkoutDrawerOpen) {
      drawerEl.classList.add('hidden');
      drawerEl.innerHTML = '';
      projectPillEl?.setAttribute('aria-expanded', 'false');
      return;
    }
    projectPillEl?.setAttribute('aria-expanded', 'true');

    const repoLabel = this.activeGitMeta?.repoName || ws.split('/').filter(Boolean).pop() || ws;
    const branchLabel = this.activeGitMeta?.branch || '';
    const gitMetaLine = this.activeGitMeta?.isWorktree
      ? `${repoLabel} · ${branchLabel || 'detached'} (linked worktree)`
      : branchLabel
        ? `${repoLabel} · ${branchLabel}`
        : repoLabel;

    const pkgItems = (this.discoveredPackages.length > 0 ? this.discoveredPackages : [this.activePkg || '.'])
      .map((pkg) => {
        const active = pkg === this.activePkg;
        return `<button type="button" class="checkout-drawer-item${active ? ' is-active' : ''}" data-checkout-pkg="${this.escapeAttr(pkg)}"><span class="checkout-drawer-title">${ICONS.packageBox}<span class="mono">${this.escapeHtml(pkg)}</span></span>${active ? ICONS.check : ''}</button>`;
      })
      .join('');

    const spriteItems =
      this.workspaceSpriteProjects.length > 0
        ? this.workspaceSpriteProjects
            .map(
              (sp) =>
                `<button type="button" class="checkout-drawer-item" data-checkout-sprite="${this.escapeAttr(sp.path)}"><span>${this.escapeHtml(sp.characterName || sp.filename)}</span><span class="checkout-drawer-sub mono">${this.escapeHtml(sp.relPath)}</span></button>`
            )
            .join('')
        : '<div class="checkout-drawer-empty">No saved sprite projects in this checkout yet.</div>';

    drawerEl.classList.remove('hidden');
    drawerEl.innerHTML = `
      <div class="checkout-drawer-head">
        <div class="checkout-drawer-title">
          ${this.activeGitMeta?.isWorktree ? `<span class="project-wt-icon">${ICONS.gitBranch}</span>` : ICONS.folder}
          <span>${this.escapeHtml(gitMetaLine)}</span>
        </div>
        <button type="button" id="btn-close-checkout-drawer" class="icon-btn" aria-label="Close checkout drawer">${ICONS.close}</button>
      </div>
      <div class="checkout-drawer-body">
        <div class="checkout-drawer-group">
          <div class="checkout-drawer-label">Runnable Go Packages</div>
          <div class="checkout-drawer-list">${pkgItems}</div>
        </div>
        <div class="checkout-drawer-group">
          <div class="checkout-drawer-label">Sprite Projects</div>
          <div class="checkout-drawer-list">${spriteItems}</div>
        </div>
      </div>
    `;

    drawerEl.querySelector('#btn-close-checkout-drawer')?.addEventListener('click', () => {
      this.checkoutDrawerOpen = false;
      this.renderCheckoutDrawer();
    });
    drawerEl.querySelectorAll<HTMLButtonElement>('[data-checkout-pkg]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const nextPkg = (btn.dataset.checkoutPkg || '.').trim() || '.';
        this.activePkg = nextPkg;
        this.checkoutDrawerOpen = false;
        this.updateHeaderInputsUI();
        this.renderCheckoutDrawer();
        StudioNotifier.info(`Selected package ${nextPkg}`, 1800);
      });
    });
    drawerEl.querySelectorAll<HTMLButtonElement>('[data-checkout-sprite]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const projPath = (btn.dataset.checkoutSprite || '').trim();
        if (!projPath) return;
        this.checkoutDrawerOpen = false;
        this.renderCheckoutDrawer();
        this.setStudioMode('sprites');
        void this.spriteEditor.openProjectAtPath(projPath);
      });
    });
  }

  private readonly callBindWaitTool = async (
    params: { bind_token: string; timeout_ms: number },
    signal: AbortSignal
  ): Promise<BindWaitBurstResult<PlaytestAwaitBindPayload>> => {
    if (!this.hostCaps.canCallServerTools) {
      return { status: 'error', message: 'MCP server tool calls are unavailable in this host.' };
    }
    const res = await awaitWorkspaceBind(params.bind_token, params.timeout_ms, signal);
    if (res?.rejected) {
      return {
        status: 'rejected',
        reason: (res.reason || '').trim() || DEFAULT_BIND_REJECT_REASON,
      };
    }
    if (
      res?.bound &&
      typeof res.workspace === 'string' &&
      res.workspace.trim() &&
      !isScratchWorkspacePath(res.workspace)
    ) {
      return { status: 'bound', payload: res };
    }
    return { status: 'pending' };
  };

  private mountWorkspaceBindControl(): void {
    this.headerEl.classList.add('kit-zone-header');

    const bindSlot = this.headerEl.querySelector('#zone1-bind-slot') as HTMLElement | null;
    this.bindControl = createWorkspaceBindControl<PlaytestAwaitBindPayload>({
      appName: 'Game Studio',
      entrypointTool: 'open_playtest',
      unboundMode: 'readonly-preview',
      canSendMessage: this.hostCaps.canMessage,
      lockTarget: this.appRootEl,
      overlayParent: document.body,
      autoMountNoticeSlot: true,
      sendMessage: async (text) => {
        await sendPlaytestMessage(text);
        StudioNotifier.info('Waiting for Host AI to bind workspace...', 2600);
      },
      callWaitTool: this.callBindWaitTool,
      burstMs: 15_000,
      maxWaitMs: 45_000,
      onBound: (payload) => {
        const incomingWS = typeof payload?.workspace === 'string' ? payload.workspace.trim() : '';
        if (!incomingWS || isScratchWorkspacePath(incomingWS)) {
          return;
        }
        if (isWorkspaceBound() && incomingWS === getWorkspacePath().trim()) {
          return;
        }
        this.applyOpenPlaytestPayload(payload);
        StudioNotifier.success(
          `Bound workspace ${this.formatProjectBadgeLabel(incomingWS, payload.pkg || '.')}.`,
          2400
        );
      },
    });
    if (bindSlot) {
      bindSlot.innerHTML = '';
      bindSlot.appendChild(this.bindControl.element);
    }
  }

  private mountPreviewFolderPicker(): void {
    this.previewFolderPicker = createFilePickerDialog({
      mode: 'open',
      title: 'Preview Local Game Folder',
      workspaceBound: false,
      modalStack: getDefaultModalStack(),
      mountParent: document.body,
      listDirectory: async (dirPath) => {
        const listing = await listDirectory({
          dirPath: dirPath || undefined,
          dirsOnly: true,
        });
        const cleanCurrent = (listing.currentDir || '').trim();
        if (
          cleanCurrent &&
          !listing.entries.some((entry) => entry.path === cleanCurrent && entry.kind === 'file')
        ) {
          const baseName =
            cleanCurrent.replace(/[\\/]+$/, '').split(/[\\/]/).pop() || cleanCurrent;
          const selectCurrentEntry: FilePickerEntry = {
            name: `Select this folder (${baseName})`,
            path: cleanCurrent,
            kind: 'file',
          };
          return {
            ...listing,
            entries: [selectCurrentEntry, ...listing.entries],
          };
        }
        return listing;
      },
      onConfirm: async (targetPath) => {
        const inputEl = this.viewportEl.querySelector<HTMLInputElement>('#input-preview-folder');
        if (inputEl) {
          inputEl.value = targetPath;
        }
        void this.handlePreviewLocalGame();
      },
    });
  }

  private mountCaptureSavePicker(): void {
    this.captureSavePicker = createFilePickerDialog({
      mode: 'save',
      title: 'Save Capture Under $HOME',
      workspaceBound: false,
      modalStack: getDefaultModalStack(),
      mountParent: document.body,
      listDirectory: async (dirPath) => {
        return await listDirectory({
          dirPath: dirPath || undefined,
          workspace: isWorkspaceBound() ? getWorkspacePath() : undefined,
        });
      },
      onConfirm: async (targetPath) => {
        const pending = this.pendingCaptureSave;
        if (!pending) {
          throw new Error('No Playtest capture is ready to save. Capture a frame or clip and try again.');
        }
        const res = await saveLooseAsset({
          sourcePath: pending.sourcePath,
          destinationPath: targetPath,
          workspace: isWorkspaceBound() ? getWorkspacePath() : undefined,
        });
        const savedPath = res.savedPath || targetPath;
        this.pendingCaptureSave = null;
        StudioNotifier.success(`Saved ${pending.summaryLabel} to ${savedPath}`);
        return {
          savedPath,
          message: `Saved ${pending.summaryLabel}`,
        };
      },
      onCancel: () => {
        if (this.pendingCaptureSave) {
          this.pendingCaptureSave = null;
          StudioNotifier.info('Save cancelled.', 2200);
        }
      },
    });
  }

  private async openPreviewFolderPicker(): Promise<void> {
    dismissKitTooltips(document);
    const inputEl = this.viewportEl.querySelector<HTMLInputElement>('#input-preview-folder');
    const initialDir = (inputEl?.value || '').trim() || null;
    await this.previewFolderPicker.open({
      mode: 'open',
      title: 'Preview Local Game Folder',
      initialDir,
    });
  }

  private cancelPendingBind(): void {
    this.bindControl?.cancelBind();
  }

  public applyAppSettings(settings: AppSettingsOutput): void {
    this.appSettings = settings;
    this.authSetupController.receiveStatusUpdate(toAuthStatusSnapshot(settings));
  }

  private async ensureAppAIAuth(reason: string): Promise<boolean> {
    if (
      !this.authSetupController.getSnapshot().status.configured &&
      this.hostCaps.canCallServerTools
    ) {
      try {
        const fresh = await appGetSettings();
        this.applyAppSettings(fresh);
      } catch {
        // Proceed to modal so the user can configure or inspect App AI credentials
      }
    }
    const verified = await ensureAIAuth(this.authSetupDialog, { reason });
    return Boolean(verified?.configured);
  }

  private async openAppAIAuthFromSettings(): Promise<void> {
    if (this.isOpeningAuthSetup) {
      return;
    }
    this.isOpeningAuthSetup = true;
    try {
      if (this.hostCaps.canCallServerTools) {
        try {
          const fresh = await appGetSettings();
          this.applyAppSettings(fresh);
        } catch {
          // Keep cached status and open Configure AI support cleanly
        }
      }
      const snap = toAuthStatusSnapshot(this.appSettings);
      void this.authSetupDialog.openConfigureAISupport({
        tab: snap.backend === 'gemini_api' ? 'api_key' : 'enterprise',
      });
    } finally {
      this.isOpeningAuthSetup = false;
    }
  }

  private openSettings(): void {
    if (this.authSetupDialog.isOpen()) {
      return;
    }
    dismissKitTooltips(document);
    const ws = isWorkspaceBound() ? getWorkspacePath().trim() : '';
    const workspaceLabel = ws
      ? this.activeGitMeta?.repoName || ws.split('/').filter(Boolean).pop() || ws
      : undefined;

    openStudioSettingsDialog({
      workspaceBound: isWorkspaceBound(),
      workspaceLabel,
      packages: this.discoveredPackages,
      settingsSnapshot: this.settingsSnapshot,
      appSettings: this.appSettings,
      refreshAppSettings: async () => {
        if (!this.hostCaps.canCallServerTools) {
          return this.appSettings ?? undefined;
        }
        const fresh = await appGetSettings();
        this.applyAppSettings(fresh);
        return fresh;
      },
      refreshPreferences: async () => {
        if (!this.hostCaps.canCallServerTools) {
          return this.settingsSnapshot;
        }
        const fresh = await fetchTwoTierSettings(ws || undefined);
        this.applyTwoTierSettingsSnapshot(fresh);
        return fresh;
      },
      onSaveSetting: async (
        scope: SettingsScope,
        patch: Partial<Record<keyof GameStudioPreferences, unknown>>
      ) => {
        if (this.hostCaps.canCallServerTools) {
          const updated = await saveTwoTierSettings({
            scope,
            workspace: ws || undefined,
            patch,
          });
          this.applyTwoTierSettingsSnapshot(updated);
          return updated;
        }
        const nextGlobal = { ...this.settingsSnapshot.global };
        const nextWorkspace = { ...this.settingsSnapshot.workspace };
        const target = scope === 'workspace' ? nextWorkspace : nextGlobal;
        for (const [k, v] of Object.entries(patch)) {
          if (v === null || v === undefined) {
            delete target[k as keyof GameStudioPreferences];
          } else {
            (target as Record<string, unknown>)[k] = v;
          }
        }
        const localSnap = resolveEffectiveSettings(
          DEFAULT_GAME_STUDIO_PREFERENCES,
          nextGlobal,
          nextWorkspace,
          { workspaceBound: isWorkspaceBound() }
        );
        this.applyTwoTierSettingsSnapshot(localSnap);
        return localSnap;
      },
      onTestImageModel: async (modelId: string) => {
        return await testImageModel(modelId);
      },
      onOpenAuthSetup: () => {
        void this.openAppAIAuthFromSettings();
      },
    });
  }

  private renderHeader(): void {
    this.headerEl.classList.add('kit-zone-header');
    this.headerEl.innerHTML = `
      <div class="zone-top-left">
        <button
          type="button"
          id="btn-home-ready"
          class="brand-home-btn"
          data-kit-tooltip="Playtest Home"
          data-kit-tooltip-placement="bottom"
          aria-label="Game Studio Home"
        >
          ${renderBrandLogoSvg(20, 'hdr')}
        </button>

        <div id="zone1-bind-slot" class="zone1-bind-slot"></div>

        <button
          type="button"
          id="playtest-project-label"
          class="project-pill hidden"
          aria-expanded="false"
          data-kit-tooltip="Packages and sprite projects"
          data-kit-tooltip-placement="bottom"
          aria-label="Inspect project packages and sprite projects"
        >
          ${ICONS.packageBox}
          <span id="playtest-project-text" class="project-pill-text">.</span>
        </button>
      </div>

      <div class="zone-top-right" role="toolbar" focusgroup="toolbar wrap" aria-label="Studio workspace and settings">
        <div class="seg-control studio-mode-switch" role="group" aria-label="Studio workspace">
          <button
            type="button"
            id="btn-mode-playtest"
            class="seg-btn"
            data-studio-mode="playtest"
            aria-pressed="true"
          >Playtest</button>
          <button
            type="button"
            id="btn-mode-sprites"
            class="seg-btn"
            data-studio-mode="sprites"
            aria-pressed="false"
          >Sprites</button>
        </div>

        <button
          type="button"
          id="btn-open-settings"
          class="icon-btn"
          data-kit-tooltip="Settings"
          data-kit-tooltip-kbd="⌘,"
          data-kit-tooltip-placement="bottom"
          aria-label="Settings (Cmd+,)"
        >
          ${ICONS.settings}
        </button>
      </div>
    `;
  }

  private renderAnnotationBar(): void {
    const swatchesHtml = QA_COLOR_SWATCHES.map(
      (s, idx) => `
        <button
          type="button"
          class="qa-color-swatch"
          data-color="${s.hex}"
          style="background-color: ${s.hex};"
          aria-pressed="${String(idx === 0)}"
          data-kit-tooltip="${this.escapeAttr(s.name)}"
          data-kit-tooltip-placement="bottom"
          aria-label="Annotation color ${this.escapeAttr(s.name)}"
        ></button>
      `
    ).join('');

    this.annotationBarEl.innerHTML = `
      <div id="zone2-playtest-controls" class="zone2-playtest-controls"></div>
      <div id="zone2-sprites-bar" class="zone2-sprites-bar hidden">
        <div id="zone2-sprites-toolbar" class="zone2-sprites-toolbar"></div>
      </div>
    `;

    const playtestWrap = this.annotationBarEl.querySelector(
      '#zone2-playtest-controls'
    ) as HTMLElement;

    this.playtestPrimaryToolbar = createResponsiveToolbar({
      layout: this.toolbarLayout,
      ariaLabel: 'Playtest controls',
      className: 'zone2-primary-row',
    });
    this.playtestPrimaryToolbar.element.innerHTML = `
      <div class="zone2-row-left">
        <div id="playtest-playback-group" class="palette-group" role="group" aria-label="Playback controls">
          <button
            type="button"
            id="btn-build-run"
            class="icon-btn icon-btn-primary"
            data-kit-tooltip="Play"
            data-kit-tooltip-placement="bottom"
            aria-label="Play"
          >
            ${ICONS.play}
          </button>

          <button
            type="button"
            id="btn-pause-toggle"
            class="icon-btn icon-btn-warning"
            disabled
            aria-pressed="false"
            data-kit-tooltip="Pause"
            data-kit-tooltip-kbd="F8"
            data-kit-tooltip-placement="bottom"
            aria-label="Pause (F8)"
          >
            ${ICONS.pause}
          </button>

          <button
            type="button"
            id="btn-rewind-frame"
            class="icon-btn"
            disabled
            data-kit-tooltip="Rewind 1 frame (Shift: 10 frames)"
            data-kit-tooltip-placement="bottom"
            aria-label="Rewind frame"
          >
            ${ICONS.stepBack}
          </button>

          <button
            type="button"
            id="btn-step-frame"
            class="icon-btn"
            disabled
            data-kit-tooltip="Step 1 frame (Shift: 10 frames)"
            data-kit-tooltip-placement="bottom"
            aria-label="Step frame"
          >
            ${ICONS.stepFwd}
          </button>

          <span id="playtest-frame-readout" class="playtest-frame-readout mono" aria-live="off">F 0</span>

          <select
            id="playtest-pace-select"
            class="playtest-pace-select"
            disabled
            aria-label="Playback pace"
            data-kit-tooltip="Playback pace"
            data-kit-tooltip-placement="bottom"
          >
            <option value="copilot:0.5">0.5x</option>
            <option value="copilot:1" selected>1.0x</option>
            <option value="copilot:2">2.0x</option>
            <option value="headless:1">Fast</option>
          </select>

          <button
            type="button"
            id="btn-dvr-record-toggle"
            class="icon-btn"
            disabled
            aria-pressed="true"
            data-kit-tooltip="DVR Recording"
            data-kit-tooltip-placement="bottom"
            aria-label="Toggle DVR Recording"
          >
            ${ICONS.record}
          </button>

          <button
            type="button"
            id="btn-screenshot-now"
            class="icon-btn"
            disabled
            data-kit-tooltip="Capture Screenshot"
            data-kit-tooltip-placement="bottom"
            aria-label="Capture Screenshot"
          >
            ${ICONS.camera}
          </button>

          <button
            type="button"
            id="btn-mute-toggle"
            class="icon-btn"
            aria-pressed="false"
            data-kit-tooltip="Mute Audio"
            data-kit-tooltip-placement="bottom"
            aria-label="Mute Game Audio"
          >
            ${ICONS.volume}
          </button>
        </div>
      </div>

      <div class="zone2-row-right">
        <div class="palette-group" role="group" aria-label="Viewport tools">
          <button
            type="button"
            id="btn-snapshots-toggle"
            class="icon-btn icon-btn-badge"
            aria-pressed="false"
            data-kit-tooltip="Snapshots"
            data-kit-tooltip-placement="bottom"
            aria-label="Toggle Snapshots"
          >
            ${ICONS.gitBranch}
            <span id="snapshots-count-badge" class="badge-count hidden"></span>
          </button>

          <button
            type="button"
            id="btn-logs-toggle"
            class="icon-btn icon-btn-badge"
            aria-pressed="false"
            data-kit-tooltip="Console Logs"
            data-kit-tooltip-placement="bottom"
            aria-label="Toggle Console Logs"
          >
            ${ICONS.terminal}
            <span id="logs-count-badge" class="badge-count hidden"></span>
          </button>

          <button
            type="button"
            id="btn-keypad-toggle"
            class="icon-btn"
            aria-pressed="false"
            data-kit-tooltip="Virtual Gamepad"
            data-kit-tooltip-placement="bottom"
            aria-label="Toggle Virtual Gamepad"
          >
            ${ICONS.gamepad}
          </button>

          <button
            type="button"
            id="btn-fullscreen-toggle"
            class="icon-btn hidden"
            aria-pressed="false"
            data-kit-tooltip="Fullscreen"
            data-kit-tooltip-placement="bottom"
            aria-label="Toggle Fullscreen"
          >
            ${ICONS.fullscreen}
          </button>
        </div>
      </div>
    `;

    this.playtestAnnotationToolbar = createResponsiveToolbar({
      layout: this.toolbarLayout,
      ariaLabel: 'Annotation tools',
      className: 'zone2-annotation-row hidden',
    });
    this.playtestAnnotationToolbar.element.id = 'playtest-dvr-cluster';
    this.playtestAnnotationToolbar.element.innerHTML = `
      <div class="zone2-row-left">
        <div class="palette-group" role="group" aria-label="Drawing tools">
          <button
            type="button"
            class="icon-btn ann-tool-btn"
            data-tool="box"
            aria-pressed="true"
            data-kit-tooltip="Box"
            data-kit-tooltip-kbd="B"
            data-kit-tooltip-placement="bottom"
            aria-label="Box Tool (B)"
          >${ICONS.box}</button>
          <button
            type="button"
            class="icon-btn ann-tool-btn"
            data-tool="arrow"
            aria-pressed="false"
            data-kit-tooltip="Arrow"
            data-kit-tooltip-kbd="A"
            data-kit-tooltip-placement="bottom"
            aria-label="Arrow Tool (A)"
          >${ICONS.arrow}</button>
          <button
            type="button"
            class="icon-btn ann-tool-btn"
            data-tool="pen"
            aria-pressed="false"
            data-kit-tooltip="Pen"
            data-kit-tooltip-kbd="P"
            data-kit-tooltip-placement="bottom"
            aria-label="Pen Tool (P)"
          >${ICONS.pen}</button>
          <button
            type="button"
            class="icon-btn ann-tool-btn"
            data-tool="text"
            aria-pressed="false"
            data-kit-tooltip="Note"
            data-kit-tooltip-kbd="T"
            data-kit-tooltip-placement="bottom"
            aria-label="Callout Note Tool (T)"
          >${ICONS.text}</button>
        </div>

        <div class="qa-swatch-group" role="group" aria-label="Annotation colors">
          ${swatchesHtml}
        </div>
      </div>

      <div class="zone2-row-right">
        <div class="palette-group" role="group" aria-label="Annotation history">
          <button
            type="button"
            id="btn-ann-undo"
            class="icon-btn"
            disabled
            data-kit-tooltip="Undo"
            data-kit-tooltip-kbd="⌘Z"
            data-kit-tooltip-placement="bottom"
            aria-label="Undo Annotation (Cmd+Z)"
          >${ICONS.undo}</button>
          <button
            type="button"
            id="btn-ann-redo"
            class="icon-btn"
            disabled
            data-kit-tooltip="Redo"
            data-kit-tooltip-kbd="⇧⌘Z"
            data-kit-tooltip-placement="bottom"
            aria-label="Redo Annotation (Shift+Cmd+Z)"
          >${ICONS.redo}</button>
          <button
            type="button"
            id="btn-ann-clear"
            class="icon-btn"
            disabled
            data-kit-tooltip="Clear Annotations"
            data-kit-tooltip-placement="bottom"
            aria-label="Clear Annotations"
          >${ICONS.clear}</button>
        </div>
      </div>
    `;

    playtestWrap.appendChild(this.playtestPrimaryToolbar.element);
    playtestWrap.appendChild(this.playtestAnnotationToolbar.element);
  }

  private syncContextualStripUI(): void {
    const playtestWrap = this.annotationBarEl.querySelector('#zone2-playtest-controls') as HTMLElement | null;
    const dvrCluster = this.annotationBarEl.querySelector('#playtest-dvr-cluster') as HTMLElement | null;
    const spritesBar = this.annotationBarEl.querySelector('#zone2-sprites-bar') as HTMLElement | null;
    const hasPlaytestTarget = Boolean(this.getEffectivePlaytestWorkspace()) || this.isDemoRunning || this.runner.isRunning();

    if (this.studioMode === 'sprites') {
      playtestWrap?.classList.add('hidden');
      spritesBar?.classList.remove('hidden');
      this.annotationBarEl.classList.remove('hidden');
      return;
    }

    spritesBar?.classList.add('hidden');
    playtestWrap?.classList.toggle('hidden', !hasPlaytestTarget);
    const showDvr = hasPlaytestTarget && this.runner.isRunning() && this.runner.isPaused();
    dvrCluster?.classList.toggle('hidden', !showDvr);
    this.dvrDockEl?.classList.toggle('hidden', !showDvr);
    this.viewportFrameEl?.classList.toggle('is-annotating', showDvr);
    this.annotationBarEl.classList.toggle('hidden', !hasPlaytestTarget);
  }

  private renderViewport(): void {
    const bound = isWorkspaceBound();
    this.viewportEl.innerHTML = `
      <!-- 0. Inline Single-Checkout Drawer (Zone 3, strictly scoped to active project) -->
      <div id="workspace-checkout-drawer" class="checkout-drawer studio-drawer hidden" role="region" aria-label="Checkout packages and sprite projects"></div>

      <!-- 1. Ready / Preview State -->
      <div id="viewport-ready-state" class="viewport-state-panel">
        <div class="ready-card">
          <div class="ready-header">
            <div class="ready-logo-chip">${renderBrandLogoSvg(24, 'ready')}</div>
            <div>
              <h2 class="ready-title">Playtest</h2>
              <span id="ready-mode-badge" class="ready-preview-badge${bound ? ' hidden' : ''}">Preview</span>
            </div>
          </div>

          <div id="ready-unbound-panel" class="ready-unbound-panel${bound ? ' hidden' : ''}">
            <p class="ready-subtitle">
              Preview any local Go / Ebitengine game folder under your home directory, or try the built-in Playtest Demo. Use <strong>Bind to Workspace</strong> in the top bar to connect this conversation for saving and editing.
            </p>
            <div class="ready-preview-row">
              <input
                type="text"
                id="input-preview-folder"
                class="settings-text-input mono"
                placeholder="~/projects/my-game"
                aria-label="Local Go game folder path"
                spellcheck="false"
              />
              <button
                type="button"
                id="btn-browse-preview-folder"
                class="btn btn-outline btn-sm"
                data-kit-tooltip="Browse folders under $HOME"
                data-kit-tooltip-placement="bottom"
              >
                ${ICONS.folder}<span>Browse…</span>
              </button>
              <button type="button" id="btn-preview-local-game" class="btn btn-primary btn-sm">
                ${ICONS.play}<span>Preview Game</span>
              </button>
            </div>
            <div class="ready-actions">
              <button type="button" id="btn-try-demo" class="btn btn-outline btn-sm">
                ${ICONS.gamepad}<span>Try Demo</span>
              </button>
            </div>
          </div>

          <div id="ready-bound-panel" class="ready-bound-panel${bound ? '' : ' hidden'}">
            <div class="ready-bound-target">
              <span id="ready-bound-icon">${ICONS.folder}</span>
              <span id="ready-bound-name" class="mono"></span>
            </div>
            <div class="ready-actions">
              <button type="button" id="btn-ready-build" class="btn btn-primary btn-lg">
                ${ICONS.play}<span>Play</span>
              </button>
              <button type="button" id="btn-ready-switch-pkg" class="btn btn-outline btn-lg hidden">
                ${ICONS.packageBox}<span>Switch Package</span>
              </button>
            </div>
            <p class="ready-subtitle stage-hint">
              Press <kbd>F8</kbd> while playing to pause.
            </p>
          </div>
        </div>
      </div>

      <!-- 2. Building / Loading State (theme-matched Cat-Verse card, zero dark flash) -->
      <div id="viewport-building-state" class="viewport-state-panel hidden" role="status" aria-live="polite">
        <div class="building-card loading-card">
          <div class="building-header loading-header">
            <div class="building-spinner-chip">${ICONS.spinner}</div>
            <div>
              <h2 id="building-state-title" class="building-title">Building</h2>
              <p id="building-state-subtitle" class="building-subtitle">Compiling game package.</p>
            </div>
          </div>
          <div class="building-progress-track loading-progress-track" role="progressbar" aria-valuemin="0" aria-valuemax="100" aria-label="Build progress">
            <div id="building-progress-fill" class="building-progress-fill loading-progress-fill is-indeterminate"></div>
          </div>
          <div class="loading-meta-row">
            <span id="building-pkg-label" class="mono">.</span>
            <span id="building-pct-label" class="mono">Compiling...</span>
          </div>
        </div>
      </div>

      <!-- 3. Build Error / Runtime Panic State -->
      <div id="viewport-error-state" class="viewport-state-panel hidden">
        <div class="error-card">
          <div class="error-card-header">
            <div class="error-title-wrap">
              <span class="error-icon-wrap">${ICONS.alert}</span>
              <div>
                <h3 id="error-state-title" class="error-card-title">Build Failed</h3>
                <div id="error-state-meta" class="error-card-meta"></div>
              </div>
            </div>
            <div class="error-card-actions">
              <button type="button" id="btn-retry-build" class="btn btn-sm btn-outline">
                ${ICONS.rebuild}<span>Retry</span>
              </button>
              <button type="button" id="btn-send-build-error" class="btn btn-sm btn-danger">
                ${ICONS.sendUp}<span>Fix with Agent</span>
              </button>
            </div>
          </div>
          <pre id="error-state-traceback" class="error-traceback-pre"></pre>
        </div>
      </div>

      <!-- 4. Active Game Stage + Elevated Artboard Bezel + Inline DVR/Clip Dock -->
      <div id="viewport-game-stage" class="viewport-game-stage studio-stage-mat hidden">
        <div class="viewport-stage-canvas-area">
          <div id="playtest-viewport-frame" class="viewport-frame studio-stage-frame">
            <div id="wasm-runner-mount" class="wasm-runner-mount"></div>

            <div id="annotation-stage" class="annotation-stage hidden">
              <div class="annotation-canvas-wrapper">
                <canvas id="annotation-base-canvas" class="annotation-base-canvas"></canvas>
                <canvas id="annotation-overlay-canvas" class="annotation-overlay-canvas"></canvas>
              </div>
            </div>

            <!-- Subtle Floating Focus & State Pill -->
            <button type="button" id="focus-status-pill" class="focus-status-pill unfocused">
              ${ICONS.gamepad}<span>Click to play</span>
            </button>

            <!-- Collapsible On-Screen Virtual Gamepad Overlay -->
            <div id="virtual-keypad-overlay" class="virtual-keypad-overlay hidden" aria-label="On-Screen Virtual Gamepad">
              <div class="keypad-dpad">
                <button type="button" class="keypad-btn dpad-up" data-code="ArrowUp" data-key="ArrowUp" aria-label="Up">${ICONS.chevronUp}</button>
                <div class="dpad-mid-row">
                  <button type="button" class="keypad-btn dpad-left" data-code="ArrowLeft" data-key="ArrowLeft" aria-label="Left">${ICONS.chevronLeft}</button>
                  <button type="button" class="keypad-btn dpad-down" data-code="ArrowDown" data-key="ArrowDown" aria-label="Down">${ICONS.chevronDown}</button>
                  <button type="button" class="keypad-btn dpad-right" data-code="ArrowRight" data-key="ArrowRight" aria-label="Right">${ICONS.chevronRight}</button>
                </div>
              </div>
              <div class="keypad-actions">
                <button type="button" class="keypad-btn action-btn" data-code="KeyZ" data-key="z">Z</button>
                <button type="button" class="keypad-btn action-btn" data-code="KeyX" data-key="x">X</button>
                <button type="button" class="keypad-btn action-btn action-space" data-code="Space" data-key=" ">SPACE</button>
              </div>
            </div>
          </div>
        </div>

        <!-- Inline DVR Scrubber & Clip Trimmer Dock (shown while paused / annotating) -->
        <div id="playtest-dvr-dock" class="studio-playback-dock stage-dock hidden" role="region" aria-label="Replay scrubber and clip trimmer">
          <div class="playback-dock-row">
            <button
              type="button"
              id="btn-dvr-prev"
              class="icon-btn"
              disabled
              data-kit-tooltip="Previous Frame"
              data-kit-tooltip-kbd="←"
              data-kit-tooltip-placement="top"
              aria-label="Step Back 1 Frame (Left Arrow)"
            >${ICONS.stepBack}</button>
            <div class="dvr-slider-track-wrap">
              <div id="dvr-scrubber-selection" class="dvr-trim-fill" aria-hidden="true"></div>
              <input
                type="range"
                id="dvr-scrubber-slider"
                class="dvr-slider playback-slider"
                min="0"
                max="0"
                step="1"
                value="0"
                disabled
                aria-label="Scrub recorded gameplay frames"
              />
            </div>
            <button
              type="button"
              id="btn-dvr-next"
              class="icon-btn"
              disabled
              data-kit-tooltip="Next Frame"
              data-kit-tooltip-kbd="→"
              data-kit-tooltip-placement="top"
              aria-label="Step Forward 1 Frame (Right Arrow)"
            >${ICONS.stepFwd}</button>
            <span
              id="dvr-frame-badge"
              class="dvr-frame-badge"
              data-kit-tooltip="Live (0.0s)"
              data-kit-tooltip-placement="top"
            >0.0s</span>
          </div>

          <div class="playback-dock-row dvr-trim-row">
            <span class="dvr-trim-label">Section</span>
            <div class="dvr-dual-range" id="dvr-trim-range">
              <div class="dvr-dual-track" aria-hidden="true"></div>
              <div id="dvr-trim-fill" class="dvr-trim-fill" aria-hidden="true"></div>
              <input
                type="range"
                id="dvr-trim-start-slider"
                class="dvr-range-input dvr-range-start"
                min="0"
                max="0"
                step="1"
                value="0"
                disabled
                aria-label="Clip start frame"
              />
              <input
                type="range"
                id="dvr-trim-end-slider"
                class="dvr-range-input dvr-range-end"
                min="0"
                max="0"
                step="1"
                value="0"
                disabled
                aria-label="Clip end frame"
              />
            </div>
            <span
              id="dvr-trim-summary"
              class="dvr-trim-summary mono"
              data-kit-tooltip="Full recorded clip"
              data-kit-tooltip-placement="top"
            >0.0s</span>
          </div>

          <div class="playback-dock-meta">
            <div class="dvr-trim-actions" role="group" aria-label="Clip cut points">
              <button
                type="button"
                id="btn-dvr-set-start"
                class="btn btn-xs btn-outline"
                disabled
                data-kit-tooltip="Set clip start to current frame"
                data-kit-tooltip-kbd="["
                data-kit-tooltip-placement="top"
              >Set Start</button>
              <button
                type="button"
                id="btn-dvr-set-end"
                class="btn btn-xs btn-outline"
                disabled
                data-kit-tooltip="Set clip end to current frame"
                data-kit-tooltip-kbd="]"
                data-kit-tooltip-placement="top"
              >Set End</button>
              <button
                type="button"
                id="btn-dvr-trim-reset"
                class="btn btn-xs btn-ghost"
                disabled
                data-kit-tooltip="Reset to full recording (up to 120s)"
                data-kit-tooltip-placement="top"
              >Reset</button>
            </div>

            <button
              type="button"
              id="btn-dvr-resume"
              class="btn btn-xs btn-tonal"
              data-kit-tooltip="Resume live play"
              data-kit-tooltip-kbd="F8"
              data-kit-tooltip-placement="top"
            >
              ${ICONS.play}<span>Resume</span>
            </button>
          </div>
        </div>
      </div>

      <!-- 5. Collapsible Console Logs Inline Drawer (accessible across Playtest states) -->
      <div id="logs-drawer" class="logs-drawer hidden" role="region" aria-label="Console logs">
        <div class="logs-drawer-header">
          <span>Console Logs</span>
          <div class="logs-drawer-actions">
            <button type="button" id="btn-clear-logs" class="btn btn-xs btn-ghost">Clear</button>
            <button type="button" id="btn-close-logs" class="icon-btn" aria-label="Close console logs">${ICONS.close}</button>
          </div>
        </div>
        <pre id="logs-drawer-content" class="logs-drawer-pre">No console output yet.</pre>
      </div>

      <!-- 5b. Collapsible Named Snapshots Drawer for Branch Testing -->
      <div id="snapshots-drawer" class="snapshots-drawer hidden" role="region" aria-label="Named snapshots">
        <div class="snapshots-drawer-header">
          <span>Snapshots</span>
          <button type="button" id="btn-close-snapshots" class="icon-btn" aria-label="Close snapshots">${ICONS.close}</button>
        </div>
        <div class="snapshots-create-row">
          <input
            type="text"
            id="snapshot-name-input"
            class="snapshots-name-input"
            placeholder="Snapshot name"
            aria-label="Snapshot name"
          />
          <button type="button" id="btn-snapshot-save" class="btn btn-xs btn-primary" disabled>Save</button>
        </div>
        <div id="snapshot-list" class="snapshots-list">
          <div class="snapshots-empty">No snapshots saved yet.</div>
        </div>
      </div>

      <!-- 6. Interactive Sprite & Animation Editor Stage -->
      <div id="viewport-sprite-editor" class="sprite-editor-stage hidden"></div>
    `;

    this.readyStateEl = this.viewportEl.querySelector('#viewport-ready-state') as HTMLElement;
    this.buildingStateEl = this.viewportEl.querySelector('#viewport-building-state') as HTMLElement;
    this.errorStateEl = this.viewportEl.querySelector('#viewport-error-state') as HTMLElement;
    this.gameStageEl = this.viewportEl.querySelector('#viewport-game-stage') as HTMLElement;
    this.viewportFrameEl = this.viewportEl.querySelector('#playtest-viewport-frame') as HTMLElement;
    this.dvrDockEl = this.viewportEl.querySelector('#playtest-dvr-dock') as HTMLElement;
    this.spriteEditorStageEl = this.viewportEl.querySelector('#viewport-sprite-editor') as HTMLElement;
    this.runnerMountEl = this.viewportEl.querySelector('#wasm-runner-mount') as HTMLElement;
    this.annotationStageEl = this.viewportEl.querySelector('#annotation-stage') as HTMLElement;
    this.focusPillEl = this.viewportEl.querySelector('#focus-status-pill') as HTMLElement;
    this.keypadOverlayEl = this.viewportEl.querySelector('#virtual-keypad-overlay') as HTMLElement;
    this.logsDrawerEl = this.viewportEl.querySelector('#logs-drawer') as HTMLElement;
    this.snapshotsDrawerEl = this.viewportEl.querySelector('#snapshots-drawer') as HTMLElement;
  }

  private renderAgentDock(): void {
    this.bugBarEl.innerHTML = `
      <!-- (a) Conditional 24px Attached-State Banner -->
      <div id="dock-attached-banner" class="attached-banner hidden">
        <span class="attached-banner-info">
          ${ICONS.attach}
          <span id="dock-attached-label">Attached to next chat message</span>
        </span>
        <button type="button" id="btn-clear-attached" class="attached-clear-btn">Clear</button>
      </div>

      <!-- (b) M3 Input Chip Context Tray + Save Local Copy -->
      <div class="dock-tray">
        <div class="dock-chips" role="group" aria-label="Context attachments">
          <button
            type="button"
            id="chip-sprite-context"
            class="m3-chip hidden"
            aria-pressed="true"
            data-kit-tooltip="Include active Sprite Studio character and files"
            data-kit-tooltip-placement="top"
          >
            ${ICONS.sprites}<span id="chip-sprite-label">Sprite Studio</span>
          </button>

          <button
            type="button"
            id="chip-build-error"
            class="m3-chip chip-danger hidden"
            aria-pressed="false"
          >
            ${ICONS.alert}<span>Build Error</span>
          </button>

          <button
            type="button"
            id="chip-frame"
            class="m3-chip"
            aria-pressed="true"
            data-kit-tooltip="Include annotated PNG frame"
            data-kit-tooltip-placement="top"
          >
            ${ICONS.frameCap}<span>Frame</span>
          </button>

          <button
            type="button"
            id="chip-clip"
            class="m3-chip"
            aria-pressed="false"
            data-kit-tooltip="Include H.264 DVR clip (records up to 120s)"
            data-kit-tooltip-placement="top"
          >
            ${ICONS.dvrClip}<span>Clip</span>
          </button>

          <button
            type="button"
            id="chip-clip-trim"
            class="m3-chip hidden"
            data-kit-tooltip="Pause and cut clip start and end before sending"
            data-kit-tooltip-placement="top"
          >
            ${ICONS.scissors}<span>Trim</span>
          </button>

          <button
            type="button"
            id="chip-clip-inspection"
            class="m3-chip hidden"
            aria-pressed="false"
            data-kit-tooltip="60 Hz Frame-by-Frame Inspection (24 FPS, 2.5x slow motion, up to 10s / 600 frames)"
            data-kit-tooltip-placement="top"
          >
            ${ICONS.stepFwd}<span>Frame Inspect</span>
          </button>

          <button
            type="button"
            id="chip-logs"
            class="m3-chip"
            aria-pressed="true"
            data-kit-tooltip="Include console logs"
            data-kit-tooltip-placement="top"
          >
            ${ICONS.terminal}<span id="chip-logs-label">Logs</span>
          </button>
        </div>

        <button
          type="button"
          id="btn-dock-download"
          class="icon-btn hidden"
          data-kit-tooltip="Save Annotated Frame (.png)"
          data-kit-tooltip-placement="top"
          aria-label="Save local copy"
        >
          ${ICONS.download}
        </button>
      </div>

      <!-- (c) Auto-Growing IME-Safe Composer + Strictly 2 Actions (Attach & Send) -->
      <div class="dock-composer-row">
        <textarea
          id="bug-note-input"
          class="dock-composer"
          rows="1"
          placeholder="Run a game to capture frames, clips, or logs..."
          aria-label="Message or bug note for agent"
        ></textarea>

        <div class="dock-actions">
          <button
            type="button"
            id="btn-dock-attach"
            class="btn btn-sm btn-tonal"
            data-kit-tooltip="Attach to next chat message"
            data-kit-tooltip-kbd="⇧⌘↵"
            data-kit-tooltip-placement="top"
            aria-label="Attach to next chat message (Shift+Cmd+Enter)"
          >
            ${ICONS.attach}<span class="dock-btn-label">Attach</span>
          </button>

          <button
            type="button"
            id="btn-dock-send"
            class="btn btn-sm btn-primary"
            data-kit-tooltip="Send to chat now"
            data-kit-tooltip-kbd="⌘↵"
            data-kit-tooltip-placement="top"
            aria-label="Send to chat now (Cmd+Enter)"
          >
            ${ICONS.sendUp}<span class="dock-btn-label">Send</span>
          </button>
        </div>
      </div>
    `;
  }

  private autoResizeComposer(el: HTMLTextAreaElement): void {
    el.style.height = 'auto';
    el.style.height = `${Math.min(76, Math.max(30, el.scrollHeight))}px`;
  }

  private bindEvents(): void {
    this.headerEl.querySelector('#playtest-project-label')?.addEventListener('click', () => {
      this.toggleCheckoutDrawer();
    });
    this.headerEl.querySelector('#btn-open-settings')?.addEventListener('click', () => {
      this.openSettings();
    });

    this.headerEl.querySelectorAll<HTMLButtonElement>('[data-studio-mode]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const mode = btn.dataset.studioMode === 'sprites' ? 'sprites' : 'playtest';
        this.setStudioMode(mode);
      });
    });

    // Build & Run buttons (Zone 2 + Ready Card)
    this.annotationBarEl.querySelector('#btn-build-run')?.addEventListener('click', () => {
      void this.handleBuildAndRun();
    });
    this.viewportEl.querySelector('#btn-ready-build')?.addEventListener('click', () => {
      void this.handleBuildAndRun();
    });
    this.viewportEl.querySelector('#btn-ready-switch-pkg')?.addEventListener('click', () => {
      this.toggleCheckoutDrawer();
    });
    this.viewportEl.querySelector('#btn-retry-build')?.addEventListener('click', () => {
      void this.handleBuildAndRun();
    });

    // Quick Send Build Error button inside error card
    this.viewportEl.querySelector('#btn-send-build-error')?.addEventListener('click', () => {
      void this.handleSendBuildErrorToChat();
    });

    // Preview local folder + Browse + Try Demo buttons (Zone 3 Ready Card)
    this.viewportEl.querySelector('#btn-browse-preview-folder')?.addEventListener('click', () => {
      void this.openPreviewFolderPicker();
    });
    this.viewportEl.querySelector('#btn-preview-local-game')?.addEventListener('click', () => {
      void this.handlePreviewLocalGame();
    });
    this.viewportEl.querySelector<HTMLInputElement>('#input-preview-folder')?.addEventListener('keydown', (e) => {
      if (e.key === 'Enter') {
        e.preventDefault();
        void this.handlePreviewLocalGame();
      }
    });
    this.viewportEl.querySelector('#btn-try-demo')?.addEventListener('click', () => {
      void this.handleLaunchDemo();
    });

    // Pause toggle button (Zone 2)
    this.annotationBarEl.querySelector('#btn-pause-toggle')?.addEventListener('click', () => {
      this.runner.togglePause();
    });

    // Frame rewind button (Zone 2)
    this.annotationBarEl.querySelector('#btn-rewind-frame')?.addEventListener('click', (e) => {
      const mouseEv = e as MouseEvent;
      const frames = mouseEv.shiftKey ? 10 : 1;
      void this.runner.rewindFrames({ frames }).then((res) => {
        if (!res.ok && res.error) {
          StudioNotifier.error('Rewind failed', res.error);
        }
      });
    });

    // Frame step button (Zone 2)
    this.annotationBarEl.querySelector('#btn-step-frame')?.addEventListener('click', (e) => {
      const mouseEv = e as MouseEvent;
      const frames = mouseEv.shiftKey ? 10 : 1;
      void this.runner.stepFrames({ frames }).then((res) => {
        if (!res.ok && res.error) {
          StudioNotifier.error('Step failed', res.error);
        }
      });
    });

    // Pacing selector (Zone 2)
    this.annotationBarEl.querySelector('#playtest-pace-select')?.addEventListener('change', (e) => {
      const val = (e.target as HTMLSelectElement).value;
      const [modeRaw, paceRaw] = val.split(':');
      const pacingMode: PlaytestPacingMode = modeRaw === 'headless' ? 'headless' : 'copilot';
      const pace = Number.parseFloat(paceRaw || '1') || 1;
      void this.runner.setPacing({ pacingMode, pace });
    });

    // DVR record toggle (Zone 2)
    this.annotationBarEl.querySelector('#btn-dvr-record-toggle')?.addEventListener('click', () => {
      const btn = this.annotationBarEl.querySelector('#btn-dvr-record-toggle');
      const isRec = btn?.getAttribute('aria-pressed') === 'true';
      void (isRec ? this.runner.stopDvr() : this.runner.startDvr()).then((res) => {
        if (!res.ok && res.error) {
          StudioNotifier.error('DVR toggle failed', res.error);
        }
      });
    });

    // On-demand screenshot button (Zone 2)
    this.annotationBarEl.querySelector('#btn-screenshot-now')?.addEventListener('click', () => {
      void this.handleCaptureScreenshotNow();
    });

    // Snapshots drawer toggle (Zone 2)
    this.annotationBarEl.querySelector('#btn-snapshots-toggle')?.addEventListener('click', () => {
      this.snapshotsDrawerVisible = !this.snapshotsDrawerVisible;
      this.snapshotsDrawerEl.classList.toggle('hidden', !this.snapshotsDrawerVisible);
      this.annotationBarEl
        .querySelector('#btn-snapshots-toggle')
        ?.setAttribute('aria-pressed', String(this.snapshotsDrawerVisible));
      if (this.snapshotsDrawerVisible && this.runner.isRunning()) {
        void this.runner.listSnapshots();
      }
    });
    this.viewportEl.querySelector('#btn-close-snapshots')?.addEventListener('click', () => {
      this.snapshotsDrawerVisible = false;
      this.snapshotsDrawerEl.classList.add('hidden');
      this.annotationBarEl
        .querySelector('#btn-snapshots-toggle')
        ?.setAttribute('aria-pressed', 'false');
    });
    this.viewportEl.querySelector('#btn-snapshot-save')?.addEventListener('click', () => {
      void this.handleSaveSnapshotFromUI();
    });
    this.viewportEl.querySelector('#snapshot-name-input')?.addEventListener('keydown', (e) => {
      if ((e as KeyboardEvent).key === 'Enter') {
        e.preventDefault();
        void this.handleSaveSnapshotFromUI();
      }
    });
    this.viewportEl.querySelector('#snapshot-list')?.addEventListener('click', (e) => {
      const target = (e.target as HTMLElement | null)?.closest('button[data-snap-action]') as HTMLButtonElement | null;
      if (!target) return;
      const action = target.dataset.snapAction;
      const snapId = target.dataset.snapId || '';
      if (!snapId) return;
      if (action === 'restore') {
        void this.runner.restoreSnapshot(snapId).then((res) => {
          if (res.ok) {
            StudioNotifier.success('Snapshot restored', 2000);
          } else if (res.error) {
            StudioNotifier.error('Restore snapshot failed', res.error);
          }
        });
      } else if (action === 'delete') {
        void this.runner.deleteSnapshot(snapId).then((res) => {
          if (!res.ok && res.error) {
            StudioNotifier.error('Delete snapshot failed', res.error);
          }
        });
      }
    });

    // Home button (return to Ready Card)
    this.headerEl.querySelector('#btn-home-ready')?.addEventListener('click', () => {
      this.showReadyStateView();
    });

    // Keypad toggle (Zone 2)
    this.annotationBarEl.querySelector('#btn-keypad-toggle')?.addEventListener('click', () => {
      this.keypadVisible = !this.keypadVisible;
      this.keypadOverlayEl.classList.toggle('hidden', !this.keypadVisible);
      this.annotationBarEl
        .querySelector('#btn-keypad-toggle')
        ?.setAttribute('aria-pressed', String(this.keypadVisible));
    });

    // Mute toggle (Zone 2)
    this.annotationBarEl.querySelector('#btn-mute-toggle')?.addEventListener('click', () => {
      const muted = this.runner.toggleMuted();
      this.applyMutedState(muted);
      if (this.hostCaps.canCallServerTools) {
        void saveTwoTierSettings({
          scope: 'global',
          workspace: isWorkspaceBound() ? getWorkspacePath() : undefined,
          patch: { muted },
        })
          .then((snap) => {
            this.settingsSnapshot = snap;
          })
          .catch((err) => {
            console.warn('[PlaytestStudioUI] Failed to persist mute state:', err);
          });
      }
    });

    // Logs drawer toggle (Zone 2)
    this.annotationBarEl.querySelector('#btn-logs-toggle')?.addEventListener('click', () => {
      this.logsDrawerVisible = !this.logsDrawerVisible;
      this.logsDrawerEl.classList.toggle('hidden', !this.logsDrawerVisible);
      this.annotationBarEl
        .querySelector('#btn-logs-toggle')
        ?.setAttribute('aria-pressed', String(this.logsDrawerVisible));
    });
    this.annotationBarEl.querySelector('#btn-fullscreen-toggle')?.addEventListener('click', () => {
      void this.handleToggleDisplayMode();
    });
    this.viewportEl.querySelector('#btn-close-logs')?.addEventListener('click', () => {
      this.logsDrawerVisible = false;
      this.logsDrawerEl.classList.add('hidden');
      this.annotationBarEl.querySelector('#btn-logs-toggle')?.setAttribute('aria-pressed', 'false');
    });
    this.viewportEl.querySelector('#btn-clear-logs')?.addEventListener('click', () => {
      this.runner.clearConsoleLogs();
      this.updateLogsUI([]);
    });

    // Focus pill click focuses game
    this.focusPillEl.addEventListener('click', () => {
      if (!this.runner.isPaused()) {
        this.runner.focus();
      }
    });

    // Virtual Keypad buttons
    const keypadBtns = this.keypadOverlayEl.querySelectorAll('.keypad-btn');
    keypadBtns.forEach((btn) => {
      const el = btn as HTMLElement;
      const code = el.dataset.code || 'Space';
      const key = el.dataset.key || ' ';

      const press = (e: Event) => {
        e.preventDefault();
        el.classList.add('pressed');
        this.runner.dispatchVirtualKey(code, key, 'keydown');
      };
      const release = (e: Event) => {
        e.preventDefault();
        if (el.classList.contains('pressed')) {
          el.classList.remove('pressed');
          this.runner.dispatchVirtualKey(code, key, 'keyup');
        }
      };

      el.addEventListener('pointerdown', press);
      el.addEventListener('pointerup', release);
      el.addEventListener('pointerleave', release);
      el.addEventListener('pointercancel', release);
    });

    // Annotation Tool buttons
    const toolBtns = this.annotationBarEl.querySelectorAll('.ann-tool-btn');
    toolBtns.forEach((btn) => {
      btn.addEventListener('click', () => {
        const tool = (btn as HTMLElement).dataset.tool as AnnotationTool;
        if (tool) {
          this.selectAnnotationTool(tool);
        }
      });
    });

    // Annotation Color Swatches
    const swatches = this.annotationBarEl.querySelectorAll('.qa-color-swatch');
    swatches.forEach((sw) => {
      sw.addEventListener('click', () => {
        const hex = (sw as HTMLElement).dataset.color;
        if (hex) {
          this.annotator.setColor(hex);
          swatches.forEach((s) => s.setAttribute('aria-pressed', String(s === sw)));
        }
      });
    });

    // Annotation Undo / Redo / Clear
    this.annotationBarEl.querySelector('#btn-ann-undo')?.addEventListener('click', () => {
      this.annotator.undo();
    });
    this.annotationBarEl.querySelector('#btn-ann-redo')?.addEventListener('click', () => {
      this.annotator.redo();
    });
    this.annotationBarEl.querySelector('#btn-ann-clear')?.addEventListener('click', () => {
      this.annotator.clearAnnotations();
    });

    // DVR Frame Scrubber & Clip Trimmer controls (Zone 3 inline playback dock)
    const dvrSlider = this.dvrDockEl.querySelector(
      '#dvr-scrubber-slider'
    ) as HTMLInputElement;
    dvrSlider.addEventListener('input', () => {
      const idx = Number.parseInt(dvrSlider.value, 10);
      void this.scrubToDvrFrame(idx);
    });

    this.dvrDockEl.querySelector('#btn-dvr-prev')?.addEventListener('click', () => {
      if (this.getDvrTotalFrames() > 0) {
        const nextIdx = Math.max(0, this.activeDvrIndex - 1);
        void this.scrubToDvrFrame(nextIdx);
      }
    });

    this.dvrDockEl.querySelector('#btn-dvr-next')?.addEventListener('click', () => {
      const total = this.getDvrTotalFrames();
      if (total > 0) {
        const nextIdx = Math.min(total - 1, this.activeDvrIndex + 1);
        void this.scrubToDvrFrame(nextIdx);
      }
    });

    this.dvrDockEl.querySelector('#btn-dvr-resume')?.addEventListener('click', () => {
      if (this.runner.isRunning() && this.runner.isPaused()) {
        this.runner.setPaused(false);
      }
    });

    const trimStartSlider = this.dvrDockEl.querySelector(
      '#dvr-trim-start-slider'
    ) as HTMLInputElement;
    trimStartSlider.addEventListener('input', () => {
      const idx = Number.parseInt(trimStartSlider.value, 10);
      if (Number.isFinite(idx)) {
        this.setDvrTrimStart(idx, true);
      }
    });

    const trimEndSlider = this.dvrDockEl.querySelector(
      '#dvr-trim-end-slider'
    ) as HTMLInputElement;
    trimEndSlider.addEventListener('input', () => {
      const idx = Number.parseInt(trimEndSlider.value, 10);
      if (Number.isFinite(idx)) {
        this.setDvrTrimEnd(idx, true);
      }
    });

    this.dvrDockEl.querySelector('#btn-dvr-set-start')?.addEventListener('click', () => {
      if (this.getDvrTotalFrames() > 0) {
        this.setDvrTrimStart(this.activeDvrIndex, false);
      }
    });

    this.dvrDockEl.querySelector('#btn-dvr-set-end')?.addEventListener('click', () => {
      if (this.getDvrTotalFrames() > 0) {
        this.setDvrTrimEnd(this.activeDvrIndex, false);
      }
    });

    this.dvrDockEl.querySelector('#btn-dvr-trim-reset')?.addEventListener('click', () => {
      if (this.getDvrTotalFrames() > 0) {
        this.resetDvrTrimToFullRange();
        this.updateDvrScrubberUI();
        this.syncDockUI();
      }
    });

    // Zone 4: Attached banner Clear button
    this.bugBarEl.querySelector('#btn-clear-attached')?.addEventListener('click', () => {
      void this.handleClearAttachedContext();
    });

    // Zone 4: Context chips
    this.bugBarEl.querySelector('#chip-sprite-context')?.addEventListener('click', () => {
      this.includeSpriteContext = !this.includeSpriteContext;
      this.syncDockUI();
    });
    this.bugBarEl.querySelector('#chip-frame')?.addEventListener('click', () => {
      this.captureMode = 'frame';
      this.syncDockUI();
    });
    this.bugBarEl.querySelector('#chip-clip')?.addEventListener('click', () => {
      this.captureMode = 'clip';
      this.syncDockUI();
    });
    this.bugBarEl.querySelector('#chip-clip-trim')?.addEventListener('click', () => {
      this.captureMode = 'clip';
      if (this.runner.isRunning() && !this.runner.isPaused()) {
        this.runner.setPaused(true);
      }
      this.syncDockUI();
    });
    this.bugBarEl.querySelector('#chip-clip-inspection')?.addEventListener('click', () => {
      this.setDvrExportMode(this.dvrExportMode === 'inspection' ? 'realtime' : 'inspection');
    });
    this.bugBarEl.querySelector('#chip-logs')?.addEventListener('click', () => {
      this.includeLogs = !this.includeLogs;
      this.syncDockUI();
    });

    // Zone 4: Save Local Copy button
    this.bugBarEl.querySelector('#btn-dock-download')?.addEventListener('click', () => {
      if (this.captureMode === 'clip') {
        void this.handleDownloadVideo();
      } else {
        void this.handleDownloadFrame();
      }
    });

    // Zone 4: Auto-growing IME-safe composer + Attach / Send buttons
    const composer = this.bugBarEl.querySelector('#bug-note-input') as HTMLTextAreaElement;
    composer.addEventListener('input', () => {
      this.autoResizeComposer(composer);
      if (this.studioMode === 'sprites') {
        this.syncDockUI();
      }
    });
    composer.addEventListener('keydown', (e: KeyboardEvent) => {
      if (e.isComposing || e.keyCode === 229) return;
      if (e.key !== 'Enter') return;

      const hasMod = e.metaKey || e.ctrlKey;
      if (hasMod && e.shiftKey) {
        e.preventDefault();
        if (this.hostCaps.canUpdateModelContext && this.hasActionableContext()) {
          void this.handleDockAttach();
        }
        return;
      }

      if (hasMod || !e.shiftKey) {
        e.preventDefault();
        if (this.hostCaps.canMessage && this.hasActionableContext()) {
          void this.handleDockSend();
        }
      }
    });

    this.bugBarEl.querySelector('#btn-dock-attach')?.addEventListener('click', () => {
      void this.handleDockAttach();
    });
    this.bugBarEl.querySelector('#btn-dock-send')?.addEventListener('click', () => {
      void this.handleDockSend();
    });

    // Global capture-phase hotkeys: Cmd+, (Settings), F8/Backquote (Pause), and paused-mode annotation shortcuts
    window.addEventListener(
      'keydown',
      (e: KeyboardEvent) => {
        if ((e.metaKey || e.ctrlKey) && e.key === ',') {
          if (this.authSetupDialog.isOpen()) {
            return;
          }
          e.preventDefault();
          e.stopPropagation();
          if (isStudioSettingsDialogOpen()) {
            closeStudioSettingsDialog();
          } else {
            this.openSettings();
          }
          return;
        }

        const target = e.target as HTMLElement | null;
        const isInput =
          target &&
          (target.tagName === 'INPUT' ||
            target.tagName === 'TEXTAREA' ||
            target.tagName === 'SELECT' ||
            target.isContentEditable);

        if (e.code === 'F8' || (!isInput && e.code === 'Backquote')) {
          if (this.runner.isRunning()) {
            e.preventDefault();
            e.stopPropagation();
            this.runner.togglePause();
          }
          return;
        }

        if (isInput || !this.runner.isPaused()) {
          return;
        }

        if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'z') {
          e.preventDefault();
          if (e.shiftKey) {
            this.annotator.redo();
          } else {
            this.annotator.undo();
          }
          return;
        }

        if (e.code === 'KeyP') {
          e.preventDefault();
          this.selectAnnotationTool('pen');
        } else if (e.code === 'KeyA') {
          e.preventDefault();
          this.selectAnnotationTool('arrow');
        } else if (e.code === 'KeyB') {
          e.preventDefault();
          this.selectAnnotationTool('box');
        } else if (e.code === 'KeyT') {
          e.preventDefault();
          this.selectAnnotationTool('text');
        } else if (e.code === 'ArrowLeft') {
          e.preventDefault();
          void this.scrubToDvrFrame(Math.max(0, this.activeDvrIndex - 1));
        } else if (e.code === 'ArrowRight') {
          e.preventDefault();
          const total = this.getDvrTotalFrames();
          if (total > 0) {
            void this.scrubToDvrFrame(Math.min(total - 1, this.activeDvrIndex + 1));
          }
        } else if (e.code === 'BracketLeft') {
          e.preventDefault();
          if (this.getDvrTotalFrames() > 0) {
            this.setDvrTrimStart(this.activeDvrIndex, false);
          }
        } else if (e.code === 'BracketRight') {
          e.preventDefault();
          if (this.getDvrTotalFrames() > 0) {
            this.setDvrTrimEnd(this.activeDvrIndex, false);
          }
        }
      },
      { capture: true }
    );
  }

  private async handleClearAttachedContext(): Promise<void> {
    try {
      await clearAttachedChatContext();
      this.attachedSummary = null;
      this.syncDockUI();
      StudioNotifier.info('Cleared attached chat context.', 2200);
    } catch (err: any) {
      StudioNotifier.error('Failed to clear attached context', err?.message || String(err));
    }
  }

  private async handleDockSend(): Promise<void> {
    if (!this.hasActionableContext() || this.isDockBusy) return;
    if (this.studioMode === 'sprites') {
      await this.handleSendOrAttachSpriteContext('send');
      return;
    }
    if (this.isBuildErrorMode()) {
      await this.handleSendBuildErrorToChat();
      return;
    }
    if (this.captureMode === 'clip') {
      await this.handleSendVideoToChat();
    } else {
      await this.handleSendBugToChat();
    }
  }

  private async handleDockAttach(): Promise<void> {
    if (!this.hasActionableContext() || this.isDockBusy) return;
    if (this.studioMode === 'sprites') {
      await this.handleSendOrAttachSpriteContext('attach');
      return;
    }
    if (this.isBuildErrorMode()) {
      await this.handleAttachBuildErrorToChat();
      return;
    }
    if (this.captureMode === 'clip') {
      await this.handleAttachVideoToChat();
    } else {
      await this.handleAttachBugToChat();
    }
  }

  private async handleSendOrAttachSpriteContext(mode: 'send' | 'attach'): Promise<void> {
    const note = this.getComposerElement()?.value.trim() || '';
    const ctx = this.spriteEditor.getContextSummary();
    const includeFiles = this.includeSpriteContext && this.hasSpriteContext();
    const spriteParams = {
      characterName: ctx.characterName,
      style: ctx.style,
      refPath: includeFiles ? ctx.refPath : undefined,
      atlasPngPath: includeFiles ? ctx.atlasPngPath : undefined,
      atlasJsonPath: includeFiles ? ctx.atlasJsonPath : undefined,
      activeAction: includeFiles ? ctx.activeAction : undefined,
      activePngPath: includeFiles ? ctx.activePngPath : undefined,
      tags: includeFiles ? ctx.tags : undefined,
      note,
    };

    this.setDockBusy(true, mode);
    try {
      await sendSpriteContextToChat(spriteParams, mode);
      if (mode === 'attach') {
        this.attachedSummary = `Sprite (${ctx.characterName})`;
        StudioNotifier.success(`Attached Sprite Studio context for ${ctx.characterName}.`);
      } else {
        StudioNotifier.success(`Sent Sprite Studio context for ${ctx.characterName} to chat.`);
      }
      this.clearComposer();
    } catch (err: any) {
      StudioNotifier.error(
        mode === 'attach' ? 'Failed to attach Sprite Studio context' : 'Failed to send Sprite Studio context',
        err?.message || String(err)
      );
    } finally {
      this.setDockBusy(false);
    }
  }

  private async handleToggleDisplayMode(): Promise<void> {
    if (!this.hostCaps.canFullscreen) {
      return;
    }
    const targetMode = this.hostCaps.displayMode === 'fullscreen' ? 'inline' : 'fullscreen';
    try {
      const actualMode = await requestPlaytestDisplayMode(targetMode);
      this.hostCaps = { ...this.hostCaps, displayMode: actualMode };
      this.updateChatCapabilitiesUI();
    } catch (err: any) {
      StudioNotifier.error('Failed to switch display mode', err?.message || String(err));
    }
  }

  private async handlePreviewLocalGame(): Promise<void> {
    if (this.isBuilding) return;
    const inputEl = this.viewportEl.querySelector<HTMLInputElement>('#input-preview-folder');
    const folderPath = (inputEl?.value || '').trim();
    if (!folderPath) {
      StudioNotifier.info('Enter a local Go / Ebitengine game folder path under your home directory.', 2400);
      inputEl?.focus();
      return;
    }

    try {
      const inspected = await inspectWorkspace(folderPath);
      const resolvedWS = (inspected.workspace || '').trim();
      if (!resolvedWS) {
        throw new Error(`Could not inspect "${folderPath}".`);
      }
      this.previewWorkspacePath = resolvedWS;
      this.isDemoRunning = false;
      this.discoveredPackages =
        Array.isArray(inspected.packages) && inspected.packages.length > 0
          ? [...inspected.packages]
          : [(inspected.pkg || '.').trim() || '.'];
      this.activePkg = (inspected.pkg || '.').trim() || '.';
      this.activeGitMeta = inspected.git ?? null;
      this.updateHeaderInputsUI();
      this.syncContextualStripUI();
      await this.handleBuildAndRun();
    } catch (err: any) {
      StudioNotifier.error('Could not preview local game', err?.message || String(err));
    }
  }

  private async handleLaunchDemo(): Promise<void> {
    if (this.isBuilding) return;
    this.isBuilding = true;
    this.lastBuildFailure = null;
    this.setBuildButtonsLoading(true);
    this.showBuildingStateView('demo', 'Starting Demo', 'Loading built-in Playtest calibration scene.');
    this.syncDockUI();

    try {
      const { runnerUrl, runnerOrigin } = await buildDemoRunnerUrl(
        MAX_DVR_CAPTURE_SEC,
        this.runner.isMuted()
      );
      this.runner.setTrustedRunnerOrigin(runnerOrigin);
      this.isDemoRunning = true;
      this.showActiveGameStage();
      if (this.focusPillEl) {
        this.focusPillEl.className = 'focus-status-pill paused';
        this.focusPillEl.innerHTML = `${ICONS.spinner}<span>Starting demo...</span>`;
      }
      this.h264Scrubber.cancel();
      this.annotator.resetHistory();
      await this.runner.launchBuild('demo', runnerUrl);

      const pauseBtn = this.annotationBarEl.querySelector('#btn-pause-toggle') as HTMLButtonElement | null;
      if (pauseBtn) {
        pauseBtn.disabled = false;
      }
      this.setSimulationControlsEnabled(true);
      this.updateFocusPillUI(this.runner.isFocused());
      StudioNotifier.success('Playtest Demo running');
      this.runner.focus();
    } catch (err: any) {
      this.isDemoRunning = false;
      if (!this.runner.isRunning()) {
        this.showReadyStateView();
      }
      StudioNotifier.error('Failed to launch Playtest Demo', err?.message || String(err));
    } finally {
      this.isBuilding = false;
      this.setBuildButtonsLoading(false);
      this.syncContextualStripUI();
      this.syncDockUI();
    }
  }

  public async handleBuildAndRun(): Promise<void> {
    if (this.isBuilding) {
      return;
    }

    const workspace = this.getEffectivePlaytestWorkspace();
    if (!workspace) {
      if (this.isDemoRunning) {
        await this.handleLaunchDemo();
        return;
      }
      StudioNotifier.info(
        'Enter a local Go game folder to preview, try the Demo, or click Bind to Workspace in the top bar.',
        2800
      );
      return;
    }

    this.isBuilding = true;
    this.isDemoRunning = false;
    this.lastBuildFailure = null;
    this.setBuildButtonsLoading(true);
    this.showBuildingStateView(this.activePkg || '.', 'Building', 'Compiling game package.');
    this.syncDockUI();

    try {
      const headerBtn = this.annotationBarEl.querySelector('#btn-build-run') as HTMLButtonElement | null;
      const result = await buildWasm({
        workspace,
        pkg: this.activePkg,
        preview: !isWorkspaceBound(),
        onProgress: ({ progress, total }) => {
          if (typeof total === 'number' && total > 0 && progress > 0 && progress < total) {
            const pct = Math.min(99, Math.round((progress / total) * 100));
            headerBtn?.setAttribute('data-kit-tooltip', `Building (${pct}%)`);
            this.updateBuildingProgress(this.activePkg || '.', pct, `${pct}%`);
          }
        },
      });

      if (!result.ok) {
        this.lastBuildFailure = result;
        this.showBuildErrorView(result);
        StudioNotifier.error(
          'Go WebAssembly build failed',
          result.compilerOutput.slice(0, 240)
        );
        return;
      }

      this.activePkg = result.pkg || '.';
      if (!this.discoveredPackages.includes(this.activePkg)) {
        this.discoveredPackages = [this.activePkg, ...this.discoveredPackages];
      }
      this.updateHeaderInputsUI();
      this.updateBuildingProgress(this.activePkg, 100, 'Starting game...');
      this.showActiveGameStage();
      if (this.focusPillEl) {
        this.focusPillEl.className = 'focus-status-pill paused';
        this.focusPillEl.innerHTML = `${ICONS.spinner}<span>Starting runtime...</span>`;
      }
      this.h264Scrubber.cancel();
      this.annotator.resetHistory();
      await this.runner.launchBuild(result.buildId, result.runnerUrl);

      const pauseBtn = this.annotationBarEl.querySelector('#btn-pause-toggle') as HTMLButtonElement | null;
      if (pauseBtn) {
        pauseBtn.disabled = false;
      }
      this.setSimulationControlsEnabled(true);
      this.updateFocusPillUI(this.runner.isFocused());

      StudioNotifier.success(`Game running (${result.pkg})`);
      this.runner.focus();
    } catch (err: any) {
      if (!this.runner.isRunning() && this.lastBuildFailure === null) {
        this.showReadyStateView();
      }
      StudioNotifier.error('Build or launch failed', err?.message || String(err));
    } finally {
      this.isBuilding = false;
      this.setBuildButtonsLoading(false);
      this.syncDockUI();
    }
  }

  private handlePauseStateChanged(paused: boolean): void {
    const pauseBtn = this.annotationBarEl.querySelector('#btn-pause-toggle') as HTMLButtonElement | null;

    if (paused) {
      if (pauseBtn) {
        pauseBtn.innerHTML = ICONS.play;
        pauseBtn.setAttribute('aria-pressed', 'true');
        pauseBtn.setAttribute('data-kit-tooltip', 'Resume Play');
        pauseBtn.setAttribute('aria-label', 'Resume Play (F8)');
      }

      this.syncContextualStripUI();
      this.annotationStageEl.classList.remove('hidden');

      void this.ensurePausedFrameLoaded(true);

      this.activeDvrIndex = Math.max(0, this.getDvrTotalFrames() - 1);
      this.resetDvrTrimToFullRange();
      this.updateDvrScrubberUI();
      this.updateFocusPillUI(false);
      this.syncDockUI();
    } else {
      if (pauseBtn) {
        pauseBtn.innerHTML = ICONS.pause;
        pauseBtn.setAttribute('aria-pressed', 'false');
        pauseBtn.setAttribute('data-kit-tooltip', 'Pause');
        pauseBtn.setAttribute('aria-label', 'Pause and Scrub Replay (F8)');
      }

      this.h264Scrubber.cancel();
      this.annotatedDvrIndex = null;
      this.prevAnnotationCount = 0;
      this.annotator.resetHistory();
      this.syncContextualStripUI();
      this.annotationStageEl.classList.add('hidden');
      this.syncDockUI();
      this.runner.focus();
    }
  }

  private getDvrTotalFrames(): number {
    const track = this.runner.getDvrVideoTrack();
    return track ? track.chunks.length : 0;
  }

  private getDvrRelativeSec(index: number): number | null {
    const track = this.runner.getDvrVideoTrack();
    if (!track || track.chunks.length === 0) {
      return null;
    }
    const clamped = Math.max(0, Math.min(track.chunks.length - 1, Math.floor(index)));
    const lastTsUs = track.chunks[track.chunks.length - 1].timestampUs;
    const curTsUs = track.chunks[clamped].timestampUs;
    const raw = (curTsUs - lastTsUs) / 1_000_000;
    return Math.abs(raw) < 0.005 ? 0 : Number(raw.toFixed(2));
  }

  private resetDvrTrimToFullRange(): void {
    const total = this.getDvrTotalFrames();
    const last = Math.max(0, total - 1);
    this.dvrTrimEndIndex = last;
    this.dvrTrimStartIndex =
      this.dvrExportMode === 'inspection' && total > INSPECTION_MAX_FRAMES
        ? Math.max(0, last - INSPECTION_MAX_FRAMES + 1)
        : 0;
  }

  private getDvrTrimDurationSec(): number | null {
    const track = this.runner.getDvrVideoTrack();
    if (!track || track.chunks.length === 0) {
      return null;
    }
    const last = track.chunks.length - 1;
    const start = Math.max(0, Math.min(last, this.dvrTrimStartIndex));
    const end = Math.max(start, Math.min(last, this.dvrTrimEndIndex));
    const startUs = track.chunks[start].timestampUs;
    const endChunk = track.chunks[end];
    const endUs = endChunk.timestampUs + Math.max(1_000, endChunk.durationUs || 16_667);
    const spanSec = Math.max(0.02, (endUs - startUs) / 1_000_000);
    return Number(spanSec.toFixed(1));
  }

  public setDvrTrimStart(index: number, scrubPreview = true): void {
    const total = this.getDvrTotalFrames();
    if (total === 0) return;
    const last = total - 1;
    const start = Math.max(0, Math.min(last, Math.floor(index)));
    let end = Math.max(start, Math.min(last, this.dvrTrimEndIndex));
    if (this.dvrExportMode === 'inspection' && end - start + 1 > INSPECTION_MAX_FRAMES) {
      end = Math.min(last, start + INSPECTION_MAX_FRAMES - 1);
    }
    this.dvrTrimStartIndex = start;
    this.dvrTrimEndIndex = end;
    this.captureMode = 'clip';
    this.updateDvrScrubberUI();
    this.syncDockUI();
    if (scrubPreview) {
      void this.scrubToDvrFrame(start);
    }
  }

  public setDvrTrimEnd(index: number, scrubPreview = true): void {
    const total = this.getDvrTotalFrames();
    if (total === 0) return;
    const last = total - 1;
    const end = Math.max(0, Math.min(last, Math.floor(index)));
    let start = Math.max(0, Math.min(end, this.dvrTrimStartIndex));
    if (this.dvrExportMode === 'inspection' && end - start + 1 > INSPECTION_MAX_FRAMES) {
      start = Math.max(0, end - INSPECTION_MAX_FRAMES + 1);
    }
    this.dvrTrimStartIndex = start;
    this.dvrTrimEndIndex = end;
    this.captureMode = 'clip';
    this.updateDvrScrubberUI();
    this.syncDockUI();
    if (scrubPreview) {
      void this.scrubToDvrFrame(end);
    }
  }

  public setDvrExportMode(mode: DvrExportMode): void {
    this.dvrExportMode = mode === 'inspection' ? 'inspection' : 'realtime';
    const total = this.getDvrTotalFrames();
    if (this.dvrExportMode === 'inspection') {
      this.captureMode = 'clip';
      if (total > 0) {
        const hasAnnotations = this.annotator.getShapes().length > 0;
        const last = total - 1;
        const anchorEnd = Math.max(
          0,
          Math.min(
            last,
            hasAnnotations ? (this.annotatedDvrIndex ?? this.activeDvrIndex) : this.dvrTrimEndIndex
          )
        );
        if (hasAnnotations) {
          this.dvrTrimEndIndex = anchorEnd;
        }
        if (
          this.dvrTrimStartIndex > anchorEnd ||
          anchorEnd - this.dvrTrimStartIndex + 1 > INSPECTION_MAX_FRAMES
        ) {
          this.dvrTrimStartIndex = Math.max(0, anchorEnd - INSPECTION_MAX_FRAMES + 1);
        }
      }
    }
    this.updateDvrScrubberUI();
    this.syncDockUI();
  }

  private loadAnnotatorFromLiveCanvas(liveCanvas: HTMLCanvasElement): void {
    const videoTrack = this.runner.getDvrVideoTrack();
    if (videoTrack && videoTrack.width > 0 && videoTrack.height > 0) {
      this.annotator.loadBaseFromCanvas(liveCanvas, videoTrack.width, videoTrack.height);
    } else {
      this.annotator.loadBaseFromCanvas(liveCanvas);
    }
  }

  private resolveDvrExportRange(
    totalFrames: number,
    hasAnnotations: boolean
  ): { startIndex: number; endIndex: number } {
    return resolveDvrExportRange({
      totalFrames,
      trimStartIndex: this.dvrTrimStartIndex,
      trimEndIndex: this.dvrTrimEndIndex,
      hasAnnotations,
      annotatedIndex: this.annotatedDvrIndex,
      activeIndex: this.activeDvrIndex,
      exportMode: this.dvrExportMode,
    });
  }

  public async scrubToDvrFrame(index: number): Promise<void> {
    const videoTrack = this.runner.getDvrVideoTrack();
    if (!videoTrack || videoTrack.chunks.length === 0) {
      return;
    }
    const clampedIdx = Math.max(0, Math.min(videoTrack.chunks.length - 1, Math.floor(index)));
    this.activeDvrIndex = clampedIdx;
    this.updateDvrScrubberUI();
    if (clampedIdx === videoTrack.chunks.length - 1) {
      const liveCanvas = this.runner.getFrozenCanvas();
      if (liveCanvas && liveCanvas.width > 0 && liveCanvas.height > 0) {
        this.loadAnnotatorFromLiveCanvas(liveCanvas);
        return;
      }
    }
    await this.h264Scrubber.decodeFrame(videoTrack, clampedIdx, (vf) => {
      this.annotator.loadBaseFromVideoFrame(vf, videoTrack.width, videoTrack.height);
    });
  }

  private updateDvrScrubberUI(): void {
    const slider = this.dvrDockEl.querySelector(
      '#dvr-scrubber-slider'
    ) as HTMLInputElement | null;
    const badge = this.dvrDockEl.querySelector('#dvr-frame-badge');
    const prevBtn = this.dvrDockEl.querySelector(
      '#btn-dvr-prev'
    ) as HTMLButtonElement | null;
    const nextBtn = this.dvrDockEl.querySelector(
      '#btn-dvr-next'
    ) as HTMLButtonElement | null;
    const trimStartSlider = this.dvrDockEl.querySelector(
      '#dvr-trim-start-slider'
    ) as HTMLInputElement | null;
    const trimEndSlider = this.dvrDockEl.querySelector(
      '#dvr-trim-end-slider'
    ) as HTMLInputElement | null;
    const trimFill = this.dvrDockEl.querySelector('#dvr-trim-fill') as HTMLElement | null;
    const scrubberSel = this.dvrDockEl.querySelector('#dvr-scrubber-selection') as HTMLElement | null;
    const trimSummary = this.dvrDockEl.querySelector('#dvr-trim-summary');
    const setStartBtn = this.dvrDockEl.querySelector('#btn-dvr-set-start') as HTMLButtonElement | null;
    const setEndBtn = this.dvrDockEl.querySelector('#btn-dvr-set-end') as HTMLButtonElement | null;
    const resetBtn = this.dvrDockEl.querySelector('#btn-dvr-trim-reset') as HTMLButtonElement | null;

    const total = this.getDvrTotalFrames();
    if (total === 0) {
      if (slider) {
        slider.min = '0';
        slider.max = '0';
        slider.value = '0';
        slider.disabled = true;
      }
      if (trimStartSlider) {
        trimStartSlider.min = '0';
        trimStartSlider.max = '0';
        trimStartSlider.value = '0';
        trimStartSlider.disabled = true;
      }
      if (trimEndSlider) {
        trimEndSlider.min = '0';
        trimEndSlider.max = '0';
        trimEndSlider.value = '0';
        trimEndSlider.disabled = true;
      }
      if (trimFill) {
        trimFill.style.left = '0%';
        trimFill.style.width = '0%';
      }
      if (scrubberSel) {
        scrubberSel.style.left = '0%';
        scrubberSel.style.width = '0%';
      }
      if (trimSummary) {
        trimSummary.textContent = '0.0s';
        trimSummary.setAttribute('data-kit-tooltip', 'No recorded frames yet');
      }
      if (badge) {
        badge.textContent = '0.0s';
        badge.setAttribute('data-kit-tooltip', 'Live (0.0s)');
      }
      if (prevBtn) prevBtn.disabled = true;
      if (nextBtn) nextBtn.disabled = true;
      if (setStartBtn) setStartBtn.disabled = true;
      if (setEndBtn) setEndBtn.disabled = true;
      if (resetBtn) resetBtn.disabled = true;
      return;
    }

    const last = total - 1;
    const clampedIdx = Math.max(0, Math.min(last, this.activeDvrIndex));
    const trimEnd = Math.max(0, Math.min(last, this.dvrTrimEndIndex));
    const trimStart = Math.max(0, Math.min(trimEnd, this.dvrTrimStartIndex));
    this.dvrTrimStartIndex = trimStart;
    this.dvrTrimEndIndex = trimEnd;

    const relSec = this.getDvrRelativeSec(clampedIdx);
    const startSec = this.getDvrRelativeSec(trimStart);
    const endSec = this.getDvrRelativeSec(trimEnd);
    const spanSec = this.getDvrTrimDurationSec() ?? 0;

    if (slider) {
      slider.disabled = false;
      slider.min = '0';
      slider.max = String(last);
      slider.value = String(clampedIdx);
    }
    if (prevBtn) prevBtn.disabled = clampedIdx <= 0;
    if (nextBtn) nextBtn.disabled = clampedIdx >= last;

    const disableTrimSliders = total <= 1;
    if (trimStartSlider) {
      trimStartSlider.disabled = disableTrimSliders;
      trimStartSlider.min = '0';
      trimStartSlider.max = String(last);
      trimStartSlider.value = String(trimStart);
      trimStartSlider.style.zIndex = trimStart >= last ? '4' : '2';
    }
    if (trimEndSlider) {
      trimEndSlider.disabled = disableTrimSliders;
      trimEndSlider.min = '0';
      trimEndSlider.max = String(last);
      trimEndSlider.value = String(trimEnd);
      trimEndSlider.style.zIndex = trimStart >= last ? '2' : '3';
    }

    const startPct = last > 0 ? (trimStart / last) * 100 : 0;
    const endPct = last > 0 ? (trimEnd / last) * 100 : 100;
    const widthPct = Math.max(0, endPct - startPct);
    if (trimFill) {
      trimFill.style.left = `${startPct}%`;
      trimFill.style.width = `${widthPct}%`;
    }
    if (scrubberSel) {
      scrubberSel.style.left = `${startPct}%`;
      scrubberSel.style.width = `${widthPct}%`;
    }

    const defaultStart =
      this.dvrExportMode === 'inspection' && total > INSPECTION_MAX_FRAMES
        ? Math.max(0, last - INSPECTION_MAX_FRAMES + 1)
        : 0;
    const isFullRange = trimStart === defaultStart && trimEnd === last;

    if (setStartBtn) setStartBtn.disabled = false;
    if (setEndBtn) setEndBtn.disabled = false;
    if (resetBtn) resetBtn.disabled = isFullRange;

    if (trimSummary) {
      const frameSpan = trimEnd - trimStart + 1;
      const startLabel = startSec !== null ? (startSec === 0 ? '0.0s' : `${startSec.toFixed(1)}s`) : '0.0s';
      const endLabel = endSec !== null ? (endSec === 0 ? '0.0s' : `${endSec.toFixed(1)}s`) : '0.0s';
      trimSummary.textContent = `${spanSec.toFixed(1)}s`;
      trimSummary.setAttribute(
        'data-kit-tooltip',
        `Selected section: ${startLabel} to ${endLabel} (${frameSpan} frames)`
      );
    }

    if (badge && relSec !== null) {
      const shortLabel = relSec === 0 ? '0.0s' : `${relSec.toFixed(1)}s`;
      const fullTooltip =
        relSec === 0
          ? `Live (0.0s) · Frame ${clampedIdx + 1}/${total}`
          : `${relSec.toFixed(2)}s · Frame ${clampedIdx + 1}/${total}`;
      badge.textContent = shortLabel;
      badge.setAttribute('data-kit-tooltip', fullTooltip);
    }
  }

  private selectAnnotationTool(tool: AnnotationTool): void {
    this.annotator.setTool(tool);
    const toolBtns = this.annotationBarEl.querySelectorAll('.ann-tool-btn');
    toolBtns.forEach((btn) => {
      const t = (btn as HTMLElement).dataset.tool;
      btn.setAttribute('aria-pressed', String(t === tool));
    });
  }

  private updateAnnotationControlsUI(): void {
    const undoBtn = this.annotationBarEl.querySelector(
      '#btn-ann-undo'
    ) as HTMLButtonElement | null;
    const redoBtn = this.annotationBarEl.querySelector(
      '#btn-ann-redo'
    ) as HTMLButtonElement | null;
    const clearBtn = this.annotationBarEl.querySelector(
      '#btn-ann-clear'
    ) as HTMLButtonElement | null;

    if (undoBtn) undoBtn.disabled = !this.annotator.canUndo();
    if (redoBtn) redoBtn.disabled = !this.annotator.canRedo();
    if (clearBtn) clearBtn.disabled = this.annotator.getShapes().length === 0;
  }

  private updateFocusPillUI(focused: boolean): void {
    if (!this.focusPillEl) return;

    if (this.runner.isPaused()) {
      this.focusPillEl.className = 'focus-status-pill paused';
      this.focusPillEl.innerHTML = `${ICONS.pause}<span>Paused</span>`;
      return;
    }

    if (focused) {
      this.focusPillEl.className = 'focus-status-pill focused';
      this.focusPillEl.innerHTML =
        '<span class="focus-dot" aria-hidden="true"></span><span>Live · F8 to pause</span>';
    } else {
      this.focusPillEl.className = 'focus-status-pill unfocused';
      this.focusPillEl.innerHTML = `${ICONS.gamepad}<span>Click to play</span>`;
    }
  }

  private updateLogsUI(logs: string[]): void {
    const badge = this.annotationBarEl.querySelector('#logs-count-badge');
    if (badge) {
      badge.textContent = logs.length > 0 ? String(logs.length) : '';
      badge.classList.toggle('hidden', logs.length === 0);
    }
    const chipLogsLabel = this.bugBarEl.querySelector('#chip-logs-label');
    if (chipLogsLabel) {
      chipLogsLabel.textContent = logs.length > 0 ? `Logs (${logs.length})` : 'Logs';
    }
    const pre = this.viewportEl.querySelector('#logs-drawer-content');
    if (pre) {
      pre.textContent =
        logs.length > 0 ? logs.join('\n') : 'No console output yet.';
      pre.scrollTop = pre.scrollHeight;
    }
  }

  public setStudioMode(mode: 'playtest' | 'sprites'): void {
    this.studioMode = mode;
    dismissKitTooltips(document);

    this.headerEl.querySelectorAll<HTMLButtonElement>('[data-studio-mode]').forEach((btn) => {
      const selected = btn.dataset.studioMode === mode;
      btn.setAttribute('aria-pressed', String(selected));
    });

    if (mode === 'sprites') {
      if (this.runner.isRunning() && !this.runner.isPaused()) {
        this.runner.togglePause();
      }
      this.readyStateEl.classList.add('hidden');
      this.buildingStateEl.classList.add('hidden');
      this.errorStateEl.classList.add('hidden');
      this.gameStageEl.classList.add('hidden');
      this.logsDrawerEl.classList.add('hidden');
      this.spriteEditorStageEl.classList.remove('hidden');
      this.syncContextualStripUI();
      this.syncDockUI();
      void this.spriteEditor.activate();
      return;
    }

    this.spriteEditor.deactivate();
    this.spriteEditorStageEl.classList.add('hidden');
    this.logsDrawerEl.classList.toggle('hidden', !this.logsDrawerVisible);

    if (this.lastPlaytestPanel === 'game') {
      this.gameStageEl.classList.remove('hidden');
    } else if (this.lastPlaytestPanel === 'building') {
      this.buildingStateEl.classList.remove('hidden');
    } else if (this.lastPlaytestPanel === 'error') {
      this.errorStateEl.classList.remove('hidden');
    } else {
      this.readyStateEl.classList.remove('hidden');
    }
    this.syncContextualStripUI();
    this.syncDockUI();
  }

  private showBuildingStateView(pkg: string, title: string, subtitle: string): void {
    this.lastPlaytestPanel = 'building';
    if (this.studioMode !== 'playtest') {
      this.setStudioMode('playtest');
    }
    this.readyStateEl.classList.add('hidden');
    this.errorStateEl.classList.add('hidden');
    this.gameStageEl.classList.add('hidden');
    this.spriteEditorStageEl.classList.add('hidden');
    this.buildingStateEl.classList.remove('hidden');

    const titleEl = this.buildingStateEl.querySelector('#building-state-title');
    const subEl = this.buildingStateEl.querySelector('#building-state-subtitle');
    if (titleEl) titleEl.textContent = title;
    if (subEl) subEl.textContent = subtitle;
    this.updateBuildingProgress(pkg, null, 'Compiling...');
    this.syncContextualStripUI();
  }

  private updateBuildingProgress(pkg: string, pct: number | null, statusLabel: string): void {
    const pkgEl = this.buildingStateEl.querySelector('#building-pkg-label');
    const pctEl = this.buildingStateEl.querySelector('#building-pct-label');
    const fillEl = this.buildingStateEl.querySelector('#building-progress-fill') as HTMLElement | null;
    if (pkgEl) pkgEl.textContent = pkg || '.';
    if (pctEl) pctEl.textContent = statusLabel;
    if (fillEl) {
      if (pct === null) {
        fillEl.classList.add('is-indeterminate');
        fillEl.style.width = '';
      } else {
        fillEl.classList.remove('is-indeterminate');
        fillEl.style.width = `${Math.max(4, Math.min(100, pct))}%`;
      }
    }
  }

  public showReadyStateView(): void {
    this.lastPlaytestPanel = 'ready';
    if (this.studioMode !== 'playtest') {
      this.setStudioMode('playtest');
    }
    this.runner.destroy();
    this.isDemoRunning = false;
    this.lastBuildFailure = null;
    this.annotationStageEl.classList.add('hidden');
    this.dvrDockEl.classList.add('hidden');
    this.viewportFrameEl.classList.remove('is-annotating');
    this.buildingStateEl.classList.add('hidden');
    this.gameStageEl.classList.add('hidden');
    this.errorStateEl.classList.add('hidden');
    this.spriteEditorStageEl.classList.add('hidden');
    this.readyStateEl.classList.remove('hidden');

    const pauseBtn = this.annotationBarEl.querySelector('#btn-pause-toggle') as HTMLButtonElement | null;
    if (pauseBtn) {
      pauseBtn.disabled = true;
      pauseBtn.innerHTML = ICONS.pause;
      pauseBtn.setAttribute('aria-pressed', 'false');
      pauseBtn.setAttribute('data-kit-tooltip', 'Pause');
      pauseBtn.setAttribute('aria-label', 'Pause and Scrub Replay (F8)');
    }

    this.setBuildButtonsLoading(false);
    this.updateHeaderInputsUI();
    this.syncContextualStripUI();
    this.syncDockUI();
  }

  private showActiveGameStage(): void {
    this.lastPlaytestPanel = 'game';
    if (this.studioMode !== 'playtest') {
      this.setStudioMode('playtest');
    }
    this.readyStateEl.classList.add('hidden');
    this.buildingStateEl.classList.add('hidden');
    this.errorStateEl.classList.add('hidden');
    this.spriteEditorStageEl.classList.add('hidden');
    this.gameStageEl.classList.remove('hidden');
    this.syncContextualStripUI();
    this.syncDockUI();
  }

  private showBuildErrorView(failure: BuildWasmFailure): void {
    this.lastPlaytestPanel = 'error';
    if (this.studioMode !== 'playtest') {
      this.setStudioMode('playtest');
    }
    this.runner.destroy();
    this.readyStateEl.classList.add('hidden');
    this.buildingStateEl.classList.add('hidden');
    this.gameStageEl.classList.add('hidden');
    this.spriteEditorStageEl.classList.add('hidden');
    this.errorStateEl.classList.remove('hidden');

    const pauseBtn = this.annotationBarEl.querySelector('#btn-pause-toggle') as HTMLButtonElement | null;
    if (pauseBtn) {
      pauseBtn.disabled = true;
      pauseBtn.setAttribute('aria-pressed', 'false');
    }
    this.syncContextualStripUI();

    const titleEl = this.viewportEl.querySelector('#error-state-title');
    const metaEl = this.viewportEl.querySelector('#error-state-meta');
    const preEl = this.viewportEl.querySelector('#error-state-traceback');

    if (titleEl) titleEl.textContent = failure.error || 'Build Failed';
    if (metaEl) {
      metaEl.textContent = `${failure.workspace} · pkg ${failure.pkg} · exit ${failure.exitCode}`;
    }
    if (preEl) {
      preEl.textContent = failure.compilerOutput;
    }

    this.syncDockUI();
  }

  private showRuntimePanicView(panicMessage: string): void {
    const ws = this.getEffectivePlaytestWorkspace() || 'demo';
    this.lastBuildFailure = {
      ok: false,
      status: 422,
      error: 'Go WASM Runtime Panic',
      compilerOutput: [panicMessage, '', ...this.runner.getConsoleLogs().slice(-30)].join('\n'),
      workspace: ws,
      pkg: this.activePkg,
      exitCode: 2,
    };
    this.showBuildErrorView(this.lastBuildFailure);
  }

  private getComposerElement(): HTMLTextAreaElement | null {
    return this.bugBarEl.querySelector('#bug-note-input') as HTMLTextAreaElement | null;
  }

  private clearComposer(): void {
    const composer = this.getComposerElement();
    if (composer) {
      composer.value = '';
      this.autoResizeComposer(composer);
    }
  }

  private async handleSendBuildErrorToChat(): Promise<void> {
    if (!this.lastBuildFailure) {
      return;
    }

    this.setDockBusy(true);
    const btn = this.viewportEl.querySelector('#btn-send-build-error') as HTMLButtonElement | null;
    if (btn) btn.disabled = true;

    try {
      const note = this.getComposerElement()?.value.trim() || '';
      await sendBuildErrorToChat({
        buildError: this.lastBuildFailure.compilerOutput,
        note,
        workspace: this.lastBuildFailure.workspace,
        pkg: this.lastBuildFailure.pkg,
      });

      this.clearComposer();
      StudioNotifier.success('Sent Go WASM error traceback to chat.');
    } catch (err: any) {
      StudioNotifier.error('Failed to send build error to chat', err?.message || String(err));
    } finally {
      this.setDockBusy(false);
      this.updateChatCapabilitiesUI();
    }
  }

  private async handleAttachBuildErrorToChat(): Promise<void> {
    if (!this.lastBuildFailure) {
      return;
    }

    this.setDockBusy(true);
    try {
      const note = this.getComposerElement()?.value.trim() || '';
      await attachBuildErrorToChat({
        buildError: this.lastBuildFailure.compilerOutput,
        note,
        workspace: this.lastBuildFailure.workspace,
        pkg: this.lastBuildFailure.pkg,
      });

      this.attachedSummary = `Build Error (${this.lastBuildFailure.pkg})`;
      this.clearComposer();
      StudioNotifier.success('Attached build error to your next chat message.');
    } catch (err: any) {
      StudioNotifier.error('Failed to attach build error', err?.message || String(err));
    } finally {
      this.setDockBusy(false);
    }
  }

  private async ensurePausedFrameLoaded(forceSync = false): Promise<void> {
    if (
      !forceSync &&
      this.runner.isPaused() &&
      this.getDvrTotalFrames() > 0 &&
      this.annotator.hasFrozenFrame()
    ) {
      return;
    }
    if (this.pauseSyncPromise) {
      await this.pauseSyncPromise;
      return;
    }

    const run = async () => {
      if (this.runner.isRunning() && !this.runner.isPaused()) {
        this.runner.setPaused(true);
      }
      await this.runner.syncDvrFromChild();
      this.activeDvrIndex = Math.max(0, this.getDvrTotalFrames() - 1);
      this.resetDvrTrimToFullRange();
      this.updateDvrScrubberUI();
      this.syncDockUI();

      if (!this.annotator.hasFrozenFrame() || forceSync) {
        const liveCanvas = this.runner.getFrozenCanvas();
        if (liveCanvas && liveCanvas.width > 0 && liveCanvas.height > 0) {
          this.loadAnnotatorFromLiveCanvas(liveCanvas);
        } else {
          const videoTrack = this.runner.getDvrVideoTrack();
          if (videoTrack && videoTrack.chunks.length > 0) {
            await this.h264Scrubber.decodeFrame(videoTrack, this.activeDvrIndex, (vf) => {
              this.annotator.loadBaseFromVideoFrame(vf, videoTrack.width, videoTrack.height);
            });
          }
        }
      }
    };

    this.pauseSyncPromise = run().finally(() => {
      this.pauseSyncPromise = null;
    });
    await this.pauseSyncPromise;
  }

  private setDockBusy(busy: boolean, busyTarget?: 'attach' | 'send' | 'download', pct?: number): void {
    this.isDockBusy = busy;
    const attachBtn = this.bugBarEl.querySelector('#btn-dock-attach') as HTMLButtonElement | null;
    const sendBtn = this.bugBarEl.querySelector('#btn-dock-send') as HTMLButtonElement | null;
    const downloadBtn = this.bugBarEl.querySelector('#btn-dock-download') as HTMLButtonElement | null;

    if (!busy) {
      if (attachBtn) {
        attachBtn.innerHTML = `${ICONS.attach}<span class="dock-btn-label">Attach</span>`;
      }
      if (sendBtn) {
        sendBtn.innerHTML = `${ICONS.sendUp}<span class="dock-btn-label">Send</span>`;
      }
      if (downloadBtn) {
        downloadBtn.innerHTML = ICONS.download;
      }
    } else if (busyTarget) {
      const label = typeof pct === 'number' ? `${pct}%` : '...';
      if (busyTarget === 'attach' && attachBtn) {
        attachBtn.innerHTML = `${ICONS.spinner}<span class="dock-btn-label">${label}</span>`;
      } else if (busyTarget === 'send' && sendBtn) {
        sendBtn.innerHTML = `${ICONS.spinner}<span class="dock-btn-label">${label}</span>`;
      } else if (busyTarget === 'download' && downloadBtn) {
        downloadBtn.innerHTML = ICONS.spinner;
      }
    }

    this.syncDockUI();
  }

  private getClipDescription(titleCase = false, overrideSec?: number | null): string {
    const trimmedSec =
      typeof overrideSec === 'number' && Number.isFinite(overrideSec)
        ? overrideSec
        : this.getDvrTrimDurationSec();
    if (this.dvrExportMode === 'inspection') {
      const sec =
        trimmedSec !== null ? Math.min(trimmedSec, INSPECTION_MAX_REALTIME_SEC) : null;
      const prefix = sec !== null ? `${sec.toFixed(1)}s ` : '';
      return titleCase ? `${prefix}60Hz Inspection Clip (24 FPS)` : `${prefix}60Hz inspection clip`;
    }
    const prefix = trimmedSec !== null ? `${trimmedSec.toFixed(1)}s ` : '';
    return titleCase ? `${prefix}DVR Clip` : `${prefix}DVR clip`;
  }

  private async buildDvrMp4(
    onProgress?: (encoded: number, total: number) => void
  ): Promise<EncodeMp4Result> {
    await this.ensurePausedFrameLoaded();

    const shapes = this.annotator.getShapes();
    const baseDims = this.annotator.getDimensions();

    const videoTrack = this.runner.getDvrVideoTrack();
    if (videoTrack && videoTrack.chunks.length > 0) {
      const scaleX = baseDims.width > 0 ? videoTrack.width / baseDims.width : 1;
      const scaleY = baseDims.height > 0 ? videoTrack.height / baseDims.height : 1;
      const { startIndex, endIndex } = this.resolveDvrExportRange(
        videoTrack.chunks.length,
        shapes.length > 0
      );

      return await exportDvrVideoTrackToMp4({
        videoTrack,
        startIndex,
        endIndex,
        maxDurationSec: MAX_DVR_CAPTURE_SEC,
        exportMode: this.dvrExportMode,
        audio: this.runner.getDvrAudio(),
        holdDurationMs: shapes.length > 0 ? 1500 : 0,
        onDrawFinalFrame:
          shapes.length > 0
            ? (ctx) => {
                ctx.save();
                if (scaleX !== 1 || scaleY !== 1) {
                  ctx.scale(scaleX, scaleY);
                }
                for (const shape of shapes) {
                  this.annotator.renderShape(ctx, shape);
                }
                ctx.restore();
              }
            : undefined,
        onProgress,
      });
    }

    const encoderErr = this.runner.getDvrEncoderError();
    if (encoderErr) {
      throw new Error(encoderErr);
    }

    const liveCanvas = this.runner.getFrozenCanvas();
    if (!liveCanvas || liveCanvas.width <= 0 || liveCanvas.height <= 0) {
      throw new Error('No live game canvas or DVR frames captured yet to encode MP4.');
    }
    const liveW = liveCanvas.width;
    const liveH = liveCanvas.height;
    let liveGameBounds = { x: 0, y: 0, width: liveW, height: liveH };
    const liveCtx = liveCanvas.getContext('2d');
    if (liveCtx) {
      const liveData = liveCtx.getImageData(0, 0, liveW, liveH);
      liveGameBounds = detectActiveViewportBounds(liveData.data, liveW, liveH);
    }

    const scaleX = baseDims.width > 0 ? liveW / baseDims.width : 1;
    const scaleY = baseDims.height > 0 ? liveH / baseDims.height : 1;
    const { crop, targetWidth, targetHeight } = computeVideoExportLayout({
      srcWidth: liveW,
      srcHeight: liveH,
      gameBounds: liveGameBounds,
    });

    const mp4Frames: Mp4FrameInput[] = [
      {
        source: liveCanvas,
        timestampMs: performance.now(),
        durationMs: shapes.length > 0 ? 1500 : 900,
      },
    ];

    return await encodeMp4Video({
      width: targetWidth,
      height: targetHeight,
      crop,
      frames: mp4Frames,
      audio: this.runner.getDvrAudio(),
      framerate: 60,
      onDrawFinalFrame:
        shapes.length > 0
          ? (ctx) => {
              ctx.save();
              if (scaleX !== 1 || scaleY !== 1) {
                ctx.scale(scaleX, scaleY);
              }
              for (const shape of shapes) {
                this.annotator.renderShape(ctx, shape);
              }
              ctx.restore();
            }
          : undefined,
      onProgress,
    });
  }

  private async exportVideoBugPayload(busyTarget: 'attach' | 'send' | 'download') {
    const mp4Result = await this.buildDvrMp4((encoded, total) => {
      if (total > 0) {
        const pct = Math.min(100, Math.round((encoded / total) * 100));
        this.setDockBusy(true, busyTarget, pct);
      }
    });

    const note = this.getComposerElement()?.value.trim() || '';
    const consoleLogs = this.includeLogs ? this.runner.getConsoleLogs() : [];
    const inputTimeline = sliceInputTimelineForWindow(
      this.runner.getDvrInputEvents(),
      mp4Result.windowStartMs,
      mp4Result.realtimeDurationSec,
      mp4Result.sourceFps
    );

    const { endIndex } = this.resolveDvrExportRange(
      this.getDvrTotalFrames(),
      this.annotator.getShapes().length > 0
    );
    const relSec = this.getDvrRelativeSec(endIndex);
    const endOffset =
      relSec !== null
        ? relSec === 0
          ? 'live (0.0s)'
          : `${relSec.toFixed(2)}s`
        : 'live';

    const isInspection = mp4Result.exportMode === 'inspection';
    const audioTag = mp4Result.hasAudio ? ' + AAC audio' : '';
    const modeTag = isInspection ? '2.5x slow-mo 60Hz inspection' : `DVR${audioTag}`;
    const filename = isInspection
      ? `playtest-inspect-${Date.now()}.mp4`
      : `playtest-clip-${Date.now()}.mp4`;
    return {
      filename,
      audioTag,
      mp4Result,
      payload: {
        filename,
        captureBytes: mp4Result.bytes,
        mimeType: 'video/mp4',
        note,
        consoleLogs,
        workspace: this.getEffectivePlaytestWorkspace() || (this.isDemoRunning ? 'demo' : '.'),
        pkg: this.activePkg,
        frameOffset: `${mp4Result.frameCount}f @ ${mp4Result.fps}fps (${mp4Result.durationSec}s ${modeTag} -> ${endOffset})`,
        resolution: `${mp4Result.width}x${mp4Result.height}`,
        nativeResolution: `${mp4Result.nativeWidth}x${mp4Result.nativeHeight}`,
        scaleFactor: mp4Result.scaleFactor,
        clipDurationSec: mp4Result.durationSec,
        realtimeDurationSec: mp4Result.realtimeDurationSec,
        exportMode: mp4Result.exportMode,
        inputTimeline: inputTimeline.length > 0 ? inputTimeline : undefined,
        width: mp4Result.width,
        height: mp4Result.height,
      },
    };
  }

  private async handleSendVideoToChat(): Promise<void> {
    this.setDockBusy(true, 'send');
    let clipDesc = this.getClipDescription();

    try {
      StudioNotifier.info(`Exporting ${clipDesc} (.mp4)...`, 2200);
      const { filename, audioTag, mp4Result, payload } = await this.exportVideoBugPayload('send');
      clipDesc = this.getClipDescription(
        false,
        mp4Result.exportMode === 'inspection' ? mp4Result.realtimeDurationSec : mp4Result.durationSec
      );
      const res = await sendBugToChat(payload);
      StudioNotifier.success(
        `Sent ${clipDesc} "${res.filename || filename}" (${mp4Result.frameCount} frames @ ${mp4Result.fps}fps${audioTag}) to chat.`
      );
      this.clearComposer();
    } catch (err: any) {
      StudioNotifier.error(
        `Failed to encode or send ${clipDesc}`,
        err?.message || String(err)
      );
    } finally {
      this.setDockBusy(false);
    }
  }

  private async handleAttachVideoToChat(): Promise<void> {
    this.setDockBusy(true, 'attach');
    const isInspection = this.dvrExportMode === 'inspection';
    let clipDesc = this.getClipDescription();

    try {
      StudioNotifier.info(`Exporting ${clipDesc} (.mp4) to attach...`, 2200);
      const { filename, audioTag, mp4Result, payload } = await this.exportVideoBugPayload('attach');
      clipDesc = this.getClipDescription(
        false,
        mp4Result.exportMode === 'inspection' ? mp4Result.realtimeDurationSec : mp4Result.durationSec
      );
      const res = await attachBugToChat(payload);
      const logsSuffix = this.includeLogs ? ' + Logs' : '';
      this.attachedSummary = isInspection
        ? `60Hz Inspect Clip (${mp4Result.realtimeDurationSec}s)${logsSuffix}`
        : `${mp4Result.durationSec}s Clip${logsSuffix}`;
      StudioNotifier.success(
        `Attached ${clipDesc} "${res.filename || filename}" (${mp4Result.frameCount} frames @ ${mp4Result.fps}fps${audioTag}).`
      );
      this.clearComposer();
    } catch (err: any) {
      StudioNotifier.error(
        `Failed to attach ${clipDesc}`,
        err?.message || String(err)
      );
    } finally {
      this.setDockBusy(false);
    }
  }

  private async handleDownloadVideo(): Promise<void> {
    if (!this.hostCaps.canCallServerTools || !this.runner.isRunning()) {
      return;
    }
    this.setDockBusy(true, 'download');
    let clipDesc = this.getClipDescription();

    try {
      StudioNotifier.info(`Exporting ${clipDesc} (.mp4) to save...`, 2200);
      const { filename, audioTag, mp4Result, payload } = await this.exportVideoBugPayload('download');
      clipDesc = this.getClipDescription(
        false,
        mp4Result.exportMode === 'inspection' ? mp4Result.realtimeDurationSec : mp4Result.durationSec
      );
      const saved = await saveCapture(payload);
      const finalName = saved.filename || filename;
      this.pendingCaptureSave = {
        sourcePath: saved.filePath,
        filename: finalName,
        summaryLabel: `${clipDesc} (${mp4Result.frameCount} frames @ ${mp4Result.fps}fps${audioTag})`,
      };
      dismissKitTooltips(document);
      await this.captureSavePicker.open({
        mode: 'save',
        title: 'Save DVR Clip Under $HOME',
        defaultFileName: finalName,
      });
    } catch (err: any) {
      this.pendingCaptureSave = null;
      StudioNotifier.error(
        `Failed to save ${clipDesc}`,
        err?.message || String(err)
      );
    } finally {
      this.setDockBusy(false);
    }
  }

  private async handleDownloadFrame(): Promise<void> {
    if (!this.hostCaps.canCallServerTools || !this.runner.isRunning()) {
      return;
    }
    this.setDockBusy(true, 'download');

    try {
      await this.ensurePausedFrameLoaded();
      const { filename, params } = this.collectFrameBugPayload();
      const saved = await saveCapture(params);
      const finalName = saved.filename || filename;
      this.pendingCaptureSave = {
        sourcePath: saved.filePath,
        filename: finalName,
        summaryLabel: 'annotated frame',
      };
      dismissKitTooltips(document);
      await this.captureSavePicker.open({
        mode: 'save',
        title: 'Save Frame Under $HOME',
        defaultFileName: finalName,
      });
    } catch (err: any) {
      this.pendingCaptureSave = null;
      StudioNotifier.error('Failed to save annotated frame', err?.message || String(err));
    } finally {
      this.setDockBusy(false);
    }
  }

  private collectFrameBugPayload() {
    const note = this.getComposerElement()?.value.trim() || '';
    const consoleLogs = this.includeLogs ? this.runner.getConsoleLogs() : [];

    const smartExport = this.annotator.exportSmartComposite();
    const relSec = this.getDvrRelativeSec(this.activeDvrIndex);
    const frameOffset =
      relSec !== null
        ? relSec === 0
          ? 'live (0.0s)'
          : `${relSec.toFixed(2)}s`
        : 'live';

    const filename = `playtest-bug-${Date.now()}.png`;
    return {
      filename,
      params: {
        filename,
        imageDataUrl: smartExport.dataUrl,
        note,
        consoleLogs,
        workspace: this.getEffectivePlaytestWorkspace() || (this.isDemoRunning ? 'demo' : '.'),
        pkg: this.activePkg,
        frameOffset,
        resolution: `${smartExport.width}x${smartExport.height}`,
        width: smartExport.width,
        height: smartExport.height,
      },
    };
  }

  private async handleAttachBugToChat(): Promise<void> {
    this.setDockBusy(true, 'attach');

    try {
      await this.ensurePausedFrameLoaded();
      const { filename, params } = this.collectFrameBugPayload();
      const res = await attachBugToChat(params);
      const logsSuffix = this.includeLogs ? ' + Logs' : '';
      this.attachedSummary = `Frame${logsSuffix}`;
      StudioNotifier.success(`Attached "${res.filename || filename}" to your next chat message.`);
      this.clearComposer();
    } catch (err: any) {
      StudioNotifier.error('Failed to attach frame to chat context', err?.message || String(err));
    } finally {
      this.setDockBusy(false);
    }
  }

  private async handleSendBugToChat(): Promise<void> {
    this.setDockBusy(true, 'send');

    try {
      await this.ensurePausedFrameLoaded();
      const { filename, params } = this.collectFrameBugPayload();
      const res = await sendBugToChat(params);
      StudioNotifier.success(`Sent "${res.filename || filename}" to chat.`);
      this.clearComposer();
    } catch (err: any) {
      StudioNotifier.error('Failed to send annotated frame', err?.message || String(err));
    } finally {
      this.setDockBusy(false);
    }
  }

  private setBuildButtonsLoading(loading: boolean): void {
    const headerBtn = this.annotationBarEl.querySelector('#btn-build-run') as HTMLButtonElement | null;
    const readyBtn = this.viewportEl.querySelector('#btn-ready-build') as HTMLButtonElement | null;

    if (headerBtn) {
      headerBtn.disabled = loading;
      if (loading) {
        headerBtn.innerHTML = ICONS.spinner;
        headerBtn.setAttribute('data-kit-tooltip', 'Building...');
        headerBtn.setAttribute('aria-label', 'Building');
      } else if (this.runner.isRunning()) {
        headerBtn.innerHTML = ICONS.rebuild;
        headerBtn.setAttribute('data-kit-tooltip', 'Rebuild');
        headerBtn.setAttribute('aria-label', 'Rebuild');
      } else {
        headerBtn.innerHTML = ICONS.play;
        headerBtn.setAttribute('data-kit-tooltip', 'Play');
        headerBtn.setAttribute('aria-label', 'Play');
      }
    }

    if (readyBtn) {
      readyBtn.disabled = loading;
      readyBtn.innerHTML = loading
        ? `${ICONS.spinner}<span>Building...</span>`
        : `${ICONS.play}<span>Play</span>`;
    }
  }

  private updateHeaderInputsUI(): void {
    const bound = isWorkspaceBound();
    const ws = this.getEffectivePlaytestWorkspace();
    const projectPillEl = this.headerEl.querySelector(
      '#playtest-project-label'
    ) as HTMLElement | null;
    const projectTextEl = this.headerEl.querySelector(
      '#playtest-project-text'
    ) as HTMLElement | null;

    const showPkgPill =
      Boolean(ws) &&
      (this.discoveredPackages.length > 1 ||
        this.activePkg !== '.' ||
        this.workspaceSpriteProjects.length > 0 ||
        (!bound && Boolean(this.previewWorkspacePath)));

    if (projectTextEl) {
      projectTextEl.textContent = this.activePkg !== '.'
        ? this.activePkg.replace(/^\.\//, '')
        : this.formatProjectBadgeLabel(ws, this.activePkg) || '.';
    }
    if (projectPillEl) {
      projectPillEl.classList.toggle('hidden', !showPkgPill);
      const tip = ws ? `${ws} (${this.activePkg || '.'})` : 'Packages and sprite projects';
      projectPillEl.setAttribute('data-kit-tooltip', tip);
      projectPillEl.setAttribute('aria-label', `Inspect project packages: ${tip}`);
    }

    const modeBadge = this.viewportEl.querySelector('#ready-mode-badge') as HTMLElement | null;
    const unboundPanel = this.viewportEl.querySelector('#ready-unbound-panel') as HTMLElement | null;
    const boundPanel = this.viewportEl.querySelector('#ready-bound-panel') as HTMLElement | null;
    if (modeBadge) modeBadge.classList.toggle('hidden', bound);
    if (unboundPanel) unboundPanel.classList.toggle('hidden', bound);
    if (boundPanel) boundPanel.classList.toggle('hidden', !bound);

    const switchPkgBtn = this.viewportEl.querySelector('#btn-ready-switch-pkg') as HTMLButtonElement | null;
    if (switchPkgBtn) {
      switchPkgBtn.classList.toggle('hidden', !bound || this.discoveredPackages.length <= 1);
    }

    const boundIcon = this.viewportEl.querySelector('#ready-bound-icon') as HTMLElement | null;
    const boundName = this.viewportEl.querySelector('#ready-bound-name') as HTMLElement | null;
    if (boundIcon) {
      boundIcon.innerHTML =
        bound && this.activeGitMeta?.isWorktree ? ICONS.gitBranch : ICONS.folder;
    }
    if (boundName && bound) {
      const boundWS = getWorkspacePath().trim();
      const repo = this.activeGitMeta?.repoName || boundWS.split('/').filter(Boolean).pop() || boundWS;
      const pkgSuffix = this.activePkg && this.activePkg !== '.' ? ` (${this.activePkg})` : '';
      const branchSuffix =
        this.activeGitMeta?.isWorktree && this.activeGitMeta?.branch
          ? ` · ${this.activeGitMeta.branch}`
          : '';
      boundName.textContent = `${repo}${pkgSuffix}${branchSuffix}`;
    }
  }

  private setSimulationControlsEnabled(enabled: boolean): void {
    const ids = [
      '#btn-rewind-frame',
      '#btn-step-frame',
      '#playtest-pace-select',
      '#btn-dvr-record-toggle',
      '#btn-screenshot-now',
    ];
    for (const sel of ids) {
      const el = this.annotationBarEl.querySelector(sel) as HTMLButtonElement | HTMLSelectElement | null;
      if (el) {
        el.disabled = !enabled;
      }
    }
    const saveSnapBtn = this.viewportEl.querySelector('#btn-snapshot-save') as HTMLButtonElement | null;
    if (saveSnapBtn) {
      saveSnapBtn.disabled = !enabled;
    }
  }

  private syncTelemetryUI(telemetry: PlaytestTelemetry): void {
    this.setSimulationControlsEnabled(telemetry.running);

    const frameEl = this.annotationBarEl.querySelector('#playtest-frame-readout') as HTMLElement | null;
    if (frameEl) {
      frameEl.textContent = `F ${telemetry.frameIndex}`;
    }

    const paceSelect = this.annotationBarEl.querySelector('#playtest-pace-select') as HTMLSelectElement | null;
    if (paceSelect) {
      const desiredVal =
        telemetry.pacingMode === 'headless'
          ? 'headless:1'
          : `copilot:${telemetry.pace <= 0.65 ? '0.5' : telemetry.pace >= 1.5 ? '2' : '1'}`;
      if (paceSelect.value !== desiredVal) {
        paceSelect.value = desiredVal;
      }
    }

    const dvrRecBtn = this.annotationBarEl.querySelector('#btn-dvr-record-toggle') as HTMLButtonElement | null;
    if (dvrRecBtn && telemetry.dvr) {
      dvrRecBtn.setAttribute('aria-pressed', String(Boolean(telemetry.dvr.recording)));
    }

    if (Array.isArray(telemetry.snapshots)) {
      this.latestSnapshots = telemetry.snapshots;
      this.renderSnapshotList(telemetry.snapshots);
    }
  }

  private renderSnapshotList(snapshots: PlaytestSnapshotSummary[]): void {
    const badge = this.annotationBarEl.querySelector('#snapshots-count-badge') as HTMLElement | null;
    if (badge) {
      if (snapshots.length > 0) {
        badge.textContent = String(snapshots.length);
        badge.classList.remove('hidden');
      } else {
        badge.textContent = '';
        badge.classList.add('hidden');
      }
    }

    const listEl = this.viewportEl.querySelector('#snapshot-list') as HTMLElement | null;
    if (!listEl) return;
    if (snapshots.length === 0) {
      listEl.innerHTML = '<div class="snapshots-empty">No snapshots saved yet.</div>';
      return;
    }

    listEl.innerHTML = snapshots
      .map((snap) => {
        const thumbHtml = snap.thumbnailDataUrl
          ? `<img class="snapshot-thumb" src="${this.escapeAttr(snap.thumbnailDataUrl)}" alt="${this.escapeAttr(snap.name)}" />`
          : `<div class="snapshot-thumb"></div>`;
        return `
          <div class="snapshot-row" data-snap-id="${this.escapeAttr(snap.id)}">
            ${thumbHtml}
            <div class="snapshot-meta">
              <span class="snapshot-name">${this.escapeHtml(snap.name)}</span>
              <span class="snapshot-frame mono">Frame ${snap.frameIndex}</span>
            </div>
            <div class="snapshot-actions">
              <button type="button" class="btn btn-xs btn-tonal" data-snap-action="restore" data-snap-id="${this.escapeAttr(snap.id)}">Restore</button>
              <button type="button" class="btn btn-xs btn-ghost" data-snap-action="delete" data-snap-id="${this.escapeAttr(snap.id)}" aria-label="Delete ${this.escapeAttr(snap.name)}">${ICONS.clear}</button>
            </div>
          </div>
        `;
      })
      .join('');
  }

  private async handleSaveSnapshotFromUI(): Promise<void> {
    if (!this.runner.isRunning()) return;
    const inputEl = this.viewportEl.querySelector('#snapshot-name-input') as HTMLInputElement | null;
    const rawName = (inputEl?.value || '').trim();
    const frameIdx = this.runner.getTelemetryCache()?.frameIndex ?? 0;
    const name = rawName || `snapshot-${frameIdx}`;
    const res = await this.runner.saveSnapshot(name);
    if (!res.ok) {
      StudioNotifier.error('Save snapshot failed', res.error || 'Unknown error');
      return;
    }
    if (inputEl) {
      inputEl.value = '';
    }
    if (res.snapshots) {
      this.latestSnapshots = res.snapshots;
      this.renderSnapshotList(res.snapshots);
    }
    StudioNotifier.success(`Saved snapshot "${name}"`, 2000);
  }

  private async handleCaptureScreenshotNow(): Promise<void> {
    if (!this.runner.isRunning()) return;
    const res = await this.runner.captureScreenshotDataUrl();
    if (!res.ok || !res.screenshotDataUrl) {
      StudioNotifier.error('Screenshot failed', res.error || 'No frame available');
      return;
    }
    try {
      const frameIdx = res.telemetry?.frameIndex ?? this.runner.getTelemetryCache()?.frameIndex ?? 0;
      const saved = await saveCapture({
        filename: `playtest_frame_${frameIdx}.png`,
        imageDataUrl: res.screenshotDataUrl,
        mimeType: 'image/png',
      });
      StudioNotifier.success(`Saved ${saved.filename}`, 2200);
    } catch (err: any) {
      StudioNotifier.error('Screenshot save failed', err?.message || String(err));
    }
  }

  public startLiveSessionBridge(origin: string, token: string): void {
    const cleanOrigin = origin.trim();
    const cleanToken = token.trim();
    if (!cleanOrigin || !cleanToken) return;
    if (
      this.sessionBridgeClient &&
      this.sessionBridgeClient.getOrigin() === cleanOrigin &&
      this.sessionBridgeClient.getToken() === cleanToken
    ) {
      return;
    }
    this.sessionBridgeClient?.stop();
    this.sessionBridgeClient = new PlaytestSessionBridgeClient({
      origin: cleanOrigin,
      token: cleanToken,
      clientKind: 'ui',
      mode: 'copilot',
      workspace: this.getEffectivePlaytestWorkspace(),
      pkg: this.activePkg,
      onCommand: (action, params) => this.handleBridgeCommand(action, params),
    });
    void this.sessionBridgeClient.start().catch((err) => {
      console.warn('[PlaytestStudioUI] Failed to start live session bridge:', err);
    });
  }

  public async startHeadlessHost(opts: {
    origin: string;
    token: string;
    clientId: string;
    buildId?: string;
    demo?: boolean;
    pacingMode?: PlaytestPacingMode;
    pace?: number;
    initialPaused?: boolean;
    workspace?: string;
    pkg?: string;
  }): Promise<void> {
    const cleanOrigin = opts.origin.trim();
    const cleanToken = opts.token.trim();
    setCaptureUploadConfig(`${cleanOrigin}/playtest/captures`, cleanToken);
    this.runner.setTrustedRunnerOrigin(cleanOrigin);
    this.showActiveGameStage();

    const runnerUrl = opts.demo
      ? `${cleanOrigin}/playtest/runner?demo=1&token=${encodeURIComponent(cleanToken)}`
      : `${cleanOrigin}/playtest/runner?buildId=${encodeURIComponent(opts.buildId || '')}&token=${encodeURIComponent(cleanToken)}`;

    this.isDemoRunning = Boolean(opts.demo);
    await this.runner.launchBuild(opts.demo ? 'demo' : opts.buildId || 'headless', runnerUrl, {
      initialPaused: opts.initialPaused ?? true,
      pacingMode: opts.pacingMode ?? 'headless',
      pace: opts.pace ?? 1.0,
    });
    this.setSimulationControlsEnabled(true);
    this.syncContextualStripUI();

    this.sessionBridgeClient?.stop();
    this.sessionBridgeClient = new PlaytestSessionBridgeClient({
      origin: cleanOrigin,
      token: cleanToken,
      clientId: opts.clientId,
      clientKind: 'headless',
      mode: opts.pacingMode ?? 'headless',
      workspace: opts.workspace || '',
      pkg: opts.pkg || '',
      buildId: opts.buildId || '',
      demo: Boolean(opts.demo),
      onCommand: (action, params) => this.handleBridgeCommand(action, params),
    });
    await this.sessionBridgeClient.start();
  }

  private async handleBridgeCommand(
    action: string,
    params: Record<string, unknown>
  ): Promise<Record<string, unknown>> {
    switch (action) {
      case 'launch_session': {
        const demo = Boolean(params.demo);
        const buildId = typeof params.buildId === 'string' ? params.buildId : '';
        const pacingMode: PlaytestPacingMode =
          params.pacingMode === 'headless' ? 'headless' : 'copilot';
        const pace =
          typeof params.pace === 'number' && Number.isFinite(params.pace) ? params.pace : 1.0;
        const initialPaused = Boolean(params.initialPaused);

        let runnerUrl = typeof params.runnerUrl === 'string' ? params.runnerUrl : '';
        if (demo && !runnerUrl) {
          const demoInfo = await buildDemoRunnerUrl(MAX_DVR_CAPTURE_SEC, this.runner.isMuted());
          this.runner.setTrustedRunnerOrigin(demoInfo.runnerOrigin);
          runnerUrl = demoInfo.runnerUrl;
        }
        if (!runnerUrl) {
          throw new Error('launch_session requires either demo=true or runnerUrl.');
        }

        this.isDemoRunning = demo;
        this.showActiveGameStage();
        this.h264Scrubber.cancel();
        this.annotator.resetHistory();
        await this.runner.launchBuild(demo ? 'demo' : buildId || 'build', runnerUrl, {
          initialPaused,
          pacingMode,
          pace,
        });
        const pauseBtn = this.annotationBarEl.querySelector('#btn-pause-toggle') as HTMLButtonElement | null;
        if (pauseBtn) {
          pauseBtn.disabled = false;
        }
        this.setSimulationControlsEnabled(true);
        this.syncContextualStripUI();
        const telRes = await this.runner.getTelemetry();
        return { telemetry: telRes.telemetry ?? this.runner.getTelemetryCache() };
      }

      case 'get_telemetry': {
        const res = await this.runner.getTelemetry();
        if (!res.ok) throw new Error(res.error || 'Failed to get telemetry.');
        return { telemetry: res.telemetry };
      }

      case 'set_paused': {
        const paused = Boolean(params.paused);
        this.runner.setPaused(paused);
        const res = await this.runner.getTelemetry();
        return { telemetry: res.telemetry ?? this.runner.getTelemetryCache() };
      }

      case 'set_pacing': {
        const pacingMode =
          params.pacingMode === 'headless' || params.pacingMode === 'copilot'
            ? (params.pacingMode as PlaytestPacingMode)
            : undefined;
        const pace =
          typeof params.pace === 'number' && Number.isFinite(params.pace) ? params.pace : undefined;
        const res = await this.runner.setPacing({ pacingMode, pace });
        if (!res.ok) throw new Error(res.error || 'Failed to update pacing.');
        return { telemetry: res.telemetry };
      }

      case 'inject_input': {
        const events = Array.isArray(params.events) ? (params.events as PlaytestInputAction[]) : [];
        const stepFrames =
          typeof params.stepFrames === 'number' && params.stepFrames > 0 ? params.stepFrames : 0;
        const res = await this.runner.injectInput(events, stepFrames);
        if (!res.ok) throw new Error(res.error || 'Failed to inject inputs.');
        return { telemetry: res.telemetry };
      }

      case 'step_frames': {
        const frames = typeof params.frames === 'number' ? params.frames : 1;
        const inputs = Array.isArray(params.inputs)
          ? (params.inputs as PlaytestInputAction[])
          : undefined;
        const pacingMode =
          params.pacingMode === 'headless' || params.pacingMode === 'copilot'
            ? (params.pacingMode as PlaytestPacingMode)
            : undefined;
        const pace =
          typeof params.pace === 'number' && Number.isFinite(params.pace) ? params.pace : undefined;
        const res = await this.runner.stepFrames({ frames, inputs, pacingMode, pace });
        if (!res.ok) throw new Error(res.error || 'Failed to step frames.');
        return { telemetry: res.telemetry };
      }

      case 'rewind_frames': {
        const targetFrame =
          typeof params.targetFrame === 'number' ? params.targetFrame : undefined;
        const frames = typeof params.frames === 'number' ? params.frames : undefined;
        const res = await this.runner.rewindFrames({ targetFrame, frames });
        if (!res.ok) throw new Error(res.error || 'Failed to rewind frames.');
        return { telemetry: res.telemetry };
      }

      case 'snapshot_save': {
        const name = typeof params.name === 'string' ? params.name : '';
        const notes = typeof params.notes === 'string' ? params.notes : undefined;
        const res = await this.runner.saveSnapshot(name, notes);
        if (!res.ok) throw new Error(res.error || 'Failed to save snapshot.');
        return {
          snapshot: res.snapshot,
          snapshots: res.snapshots,
          telemetry: res.telemetry,
        };
      }

      case 'snapshot_list': {
        const res = await this.runner.listSnapshots();
        if (!res.ok) throw new Error(res.error || 'Failed to list snapshots.');
        return {
          snapshots: res.snapshots,
          telemetry: res.telemetry,
        };
      }

      case 'snapshot_restore': {
        const nameOrId = typeof params.nameOrId === 'string' ? params.nameOrId : '';
        const res = await this.runner.restoreSnapshot(nameOrId);
        if (!res.ok) throw new Error(res.error || 'Failed to restore snapshot.');
        return { telemetry: res.telemetry };
      }

      case 'snapshot_delete': {
        const nameOrId = typeof params.nameOrId === 'string' ? params.nameOrId : '';
        const res = await this.runner.deleteSnapshot(nameOrId);
        if (!res.ok) throw new Error(res.error || 'Failed to delete snapshot.');
        return {
          snapshots: res.snapshots,
          telemetry: res.telemetry,
        };
      }

      case 'capture_screenshot': {
        const res = await this.runner.captureScreenshotDataUrl();
        if (!res.ok || !res.screenshotDataUrl) {
          throw new Error(res.error || 'Failed to capture screenshot.');
        }
        return {
          screenshotDataUrl: res.screenshotDataUrl,
          telemetry: res.telemetry,
        };
      }

      case 'dvr_start': {
        const res = await this.runner.startDvr();
        if (!res.ok) throw new Error(res.error || 'Failed to start DVR recording.');
        return { dvr: res.dvr, telemetry: res.telemetry };
      }

      case 'dvr_stop': {
        const res = await this.runner.stopDvr();
        if (!res.ok) throw new Error(res.error || 'Failed to stop DVR recording.');
        return { dvr: res.dvr, telemetry: res.telemetry };
      }

      case 'dvr_export': {
        const exportMode: DvrExportMode =
          params.exportMode === 'inspection' ? 'inspection' : 'realtime';
        const filename =
          typeof params.filename === 'string' && params.filename.trim()
            ? params.filename.trim()
            : `playtest_dvr_${exportMode}.mp4`;

        await this.runner.syncDvrFromChild();
        const telRes = await this.runner.getTelemetry();
        const videoTrack = this.runner.getDvrVideoTrack();
        if (!videoTrack || videoTrack.chunks.length === 0) {
          const encErr = this.runner.getDvrEncoderError();
          throw new Error(
            encErr || 'No DVR video frames recorded yet. Step or run the game before exporting.'
          );
        }

        const total = videoTrack.chunks.length;
        const dvrStatus = telRes.telemetry?.dvr;
        const defaultStart =
          typeof dvrStatus?.startChunkIndex === 'number' && dvrStatus.startChunkIndex >= 0
            ? Math.min(dvrStatus.startChunkIndex, total - 1)
            : 0;
        const defaultEnd =
          typeof dvrStatus?.endChunkIndex === 'number' && dvrStatus.endChunkIndex >= defaultStart
            ? Math.min(dvrStatus.endChunkIndex, total - 1)
            : total - 1;

        const startIndex =
          typeof params.startFrame === 'number'
            ? Math.max(0, Math.min(total - 1, Math.floor(params.startFrame)))
            : defaultStart;
        const endIndex =
          typeof params.endFrame === 'number'
            ? Math.max(startIndex, Math.min(total - 1, Math.floor(params.endFrame)))
            : defaultEnd;

        const mp4 = await exportDvrVideoTrackToMp4({
          videoTrack,
          startIndex,
          endIndex,
          maxDurationSec: MAX_DVR_CAPTURE_SEC,
          exportMode,
          audio: this.runner.getDvrAudio(),
          holdDurationMs: 0,
        });

        const saved = await saveCapture({
          filename,
          captureBytes: mp4.bytes,
          mimeType: 'video/mp4',
        });

        return {
          capture: saved,
          exportMode,
          durationSec: mp4.durationSec,
          realtimeDurationSec: mp4.realtimeDurationSec,
          frameCount: mp4.frameCount,
          width: mp4.width,
          height: mp4.height,
          telemetry: telRes.telemetry ?? this.runner.getTelemetryCache(),
        };
      }

      default:
        throw new Error(`Unsupported playtest bridge action: ${action}`);
    }
  }

  private escapeHtml(str: string): string {
    return escapeHtmlStatic(str);
  }

  private escapeAttr(str: string): string {
    return escapeHtmlStatic(str).replace(/'/g, '&#39;');
  }
}
