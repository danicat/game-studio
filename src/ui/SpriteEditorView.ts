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

import { dismissKitTooltips } from '@danicat/mcp-app-kit-ui/feedback';
import {
  createFilePickerDialog,
  formatPathWithSlashBreaks,
  type FilePickerDialogHandle,
} from '@danicat/mcp-app-kit-ui/file-picker';
import { getDefaultModalStack } from '@danicat/mcp-app-kit-ui/modal';
import {
  createResponsiveToolbar,
  type ResponsiveToolbarHandle,
  type ToolbarLayout,
} from '@danicat/mcp-app-kit-ui/toolbar';
import {
  exportSpriteFile,
  extractSpriteAction,
  fetchRefTemplateBlobUrl,
  fetchSpriteImageBlobUrl,
  generateSpriteReference,
  generateSpriteVideo,
  getWorkspacePath,
  isWorkspaceBound,
  listDirectory,
  loadSpriteProject,
  maskEditSpriteFrame,
  packSpriteMasterAtlas,
  runPixelProcess,
  saveLooseAsset,
  saveSpriteProject,
  uploadSpriteImportFile,
  type GaitQCReport,
  type PixelDitherMode,
  type SpriteExportFormat,
  type SpriteFrameSpec,
  type SpritePackActionSpec,
  type SpriteProjectActionSpec,
  type SpriteProjectListItem,
  type SpriteProjectLoadResponse,
  type SpriteSheetData,
  type SpriteStylePreset,
  type SpriteTagDirection,
  type SpriteTagSpec,
} from '../utils/api.ts';
import { ICONS } from './icons.ts';
import { StudioNotifier } from './PlaytestStudioUI.ts';

export interface SpriteStudioContextSummary {
  characterName: string;
  style: SpriteStylePreset;
  refPath?: string;
  atlasPngPath?: string;
  atlasJsonPath?: string;
  activeAction?: string;
  activePngPath?: string;
  tags: string[];
}

type PreviewBackdrop = 'auto' | 'light' | 'dark' | 'checker';
type StageView = 'ref' | 'action' | 'master';
type ActionLayer = 'sprite' | 'chroma' | 'video';

interface ActionEntry {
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
  gaitQc?: GaitQCReport;
  excludedFrames: Set<number>;
  generatingVideo: boolean;
  extracting: boolean;
  statusMessage?: string;
}

const ACTION_PRESETS: Record<string, { frames: number; fps: number; defaultPrompt: string }> = {
  idle: {
    frames: 6,
    fps: 8,
    defaultPrompt: 'Idle animation: relaxed combat stance facing right, gentle rhythmic breathing and subtle cloth sway',
  },
  run: {
    frames: 10,
    fps: 12,
    defaultPrompt: 'Run animation: brisk two-leg alternating stride in place facing right, arms pumping and secondary cloth motion',
  },
  jump: {
    frames: 6,
    fps: 10,
    defaultPrompt: 'Jump animation: anticipation crouch, upward spring launch, mid-air tuck, and braced landing facing right',
  },
  attack: {
    frames: 6,
    fps: 12,
    defaultPrompt: 'Attack animation: snappy windup, decisive forward strike with full follow-through arc, recovery to guard facing right',
  },
  hit: {
    frames: 4,
    fps: 11,
    defaultPrompt: 'Hit animation: sharp backward impact flinch, brief stagger, quick return to balanced stance facing right',
  },
  death: {
    frames: 6,
    fps: 9,
    defaultPrompt: 'Death animation: stagger backward, knees buckling, clean collapse onto the ground plane facing right',
  },
};

function defaultMetaForAction(name: string): { frames: number; fps: number; defaultPrompt: string } {
  const key = name.trim().toLowerCase();
  const label = key ? key.charAt(0).toUpperCase() + key.slice(1) : 'Custom';
  return (
    ACTION_PRESETS[key] || {
      frames: 6,
      fps: 10,
      defaultPrompt: `${label} animation: smooth side-view ${key || 'custom'} motion in place facing right with clear silhouette and follow-through`,
    }
  );
}

/**
 * Computes the playback frame sequence for a tag's [from..to] range and direction.
 * Exported as a pure function for deterministic unit testing.
 */
export function buildPlaybackSequence(
  totalFrames: number,
  tag: SpriteTagSpec | null,
  excluded?: Set<number>
): number[] {
  if (totalFrames <= 0) return [];
  const from = tag ? Math.max(0, Math.min(totalFrames - 1, tag.from)) : 0;
  const to = tag ? Math.max(from, Math.min(totalFrames - 1, tag.to)) : totalFrames - 1;
  const dir: SpriteTagDirection = tag?.direction || 'forward';

  const forward: number[] = [];
  for (let i = from; i <= to; i++) {
    if (!excluded || !excluded.has(i)) {
      forward.push(i);
    }
  }
  if (forward.length === 0) return [];
  if (dir === 'reverse') {
    return [...forward].reverse();
  }
  if (dir === 'pingpong' && forward.length > 2) {
    const bounce = forward.slice(1, -1).reverse();
    return [...forward, ...bounce];
  }
  return forward;
}

/**
 * Formats a compact Gait QC status pill label and tooltip from a GaitQCReport.
 * Exported as a pure helper for deterministic unit testing.
 */
export function formatGaitQCPill(
  qc: GaitQCReport | null | undefined
): { label: string; tip: string; passed: boolean } | null {
  if (!qc) return null;
  const metrics = `Boil ${qc.headPixelBoilPct.toFixed(1)}% | Torso ${qc.torsoCxWobblePx.toFixed(1)}px | Shear ${qc.neckShearSpanPx.toFixed(1)}px | Bob ${qc.bobSpanPx}px`;
  if (qc.passed) {
    return {
      label: 'QC PASS',
      tip: `Gait QC passed (${qc.frameCount}f) - ${metrics}`,
      passed: true,
    };
  }
  const issues = Array.isArray(qc.issues) ? qc.issues : [];
  const tags: string[] = [];
  if (qc.floatingFootAlert) tags.push('float foot');
  if (qc.neckShearSpanPx > 2.5) tags.push('neck shear');
  if (qc.torsoCxWobblePx > 2.5) tags.push('wobble');
  if (qc.headPixelBoilPct > 18) tags.push('head boil');
  if (qc.clipFrames > 0) tags.push('clip');
  if (qc.emptyFrames > 0) tags.push('empty');
  const summary =
    tags.length > 0
      ? tags.slice(0, 2).join(', ')
      : `${issues.length || 1} defect${issues.length === 1 ? '' : 's'}`;
  return {
    label: `QC: ${summary}`,
    tip: issues.length > 0 ? `${issues.join('; ')} (${metrics})` : `Gait QC failed (${metrics})`,
    passed: false,
  };
}

/**
 * Visual-first Sprite Studio matching Playtest's four-zone Cat-Verse / Material 3 design language:
 * - Zone 2 toolbar: Character Gallery pill, 2D HD | Pixel switch, and monochrome icon tools
 * - Zone 3 full-bleed stage: [Ref] | [actions...] [+] | [Master] driving one live visual canvas,
 *   horizontal filmstrip, collapsible Motion & Pixel drawers, and instant browser file import / drag-and-drop.
 * - Canonical checkout storage: <checkout>/assets/raw/<character>/<character>.spriteproj.json
 *   and 1-click checkout export to <checkout>/assets/sprites/<character>/.
 */
export class SpriteEditorView {
  private readonly rootEl: HTMLElement;
  private readonly toolbarEl: HTMLElement | null;
  private readonly onStateChange?: () => void;
  private readonly ensureAppAIAuth?: (reason: string) => Promise<boolean>;
  private toolbarLayout: ToolbarLayout = 'wrap';
  private zone2Toolbar: ResponsiveToolbarHandle | null = null;
  private looseSavePicker: FilePickerDialogHandle | null = null;

  // Canonical checkout project state
  private projectPath = '';
  private projectWorkspace = '';
  private projectFilename = '';
  private scratchSessionId = '';
  private looseSaveSourcePath = '';
  private isSavingLooseAsset = false;
  private workspaceSpriteProjects: SpriteProjectListItem[] = [];
  private galleryThumbBlobs = new Map<string, string>();
  private galleryOpen = false;
  private hasAutoOpenedCheckoutProject = false;
  private isDirty = false;
  private isSavingProject = false;
  private isLoadingProject = false;

  // Active stage view & collapsible drawers
  private stageView: StageView = 'ref';
  private actionLayer: ActionLayer = 'sprite';
  private motionPanelOpen = true;
  private pixelPanelOpen = false;

  // Character reference state
  private characterName = 'hero';
  private style: SpriteStylePreset = '2d-hd';
  private refPrompt = '';
  private sourceRefPath = '';
  private refPath = '';
  private anchorPosePath = '';
  private refBlobUrl: string | null = null;
  private templateBlobUrl: string | null = null;

  // Actions state
  private actions: ActionEntry[] = [this.createActionEntry('idle')];
  private activeActionName = 'idle';

  // Master Sheet state
  private atlasPngPath = '';
  private atlasJsonPath = '';
  private atlasSprite: SpriteSheetData | null = null;
  private atlasGaitQc: GaitQCReport | null = null;
  private atlasActiveTag: string | null = null;

  // Pixel Art toolkit state
  private pixelRgb333 = false;
  private pixelDither: PixelDitherMode = 'none';
  private pixelStabilize = true;
  private isProcessingPixel = false;

  // Media blob caches
  private loadedVideoBlobUrl: string | null = null;
  private loadedVideoKey = '';
  private loadedImg: HTMLImageElement | null = null;
  private loadedBlobUrl: string | null = null;
  private loadedPngKey = '';
  private loadedChromaImg: HTMLImageElement | null = null;
  private loadedChromaBlobUrl: string | null = null;
  private loadedChromaKey = '';

  // Preview controls
  private previewBackdrop: PreviewBackdrop = 'auto';
  private lastChromaSheetRect = { dx: 0, dy: 0, drawW: 1, drawH: 1, cols: 1, rows: 1 };
  private isPlaying = true;
  private seqIndex = 0;
  private selectedFrameIndex = 0;
  private flipX = false;
  private showGuides = true;
  private onionSkin = false;
  private compareRef = false;

  // Layer 2 Mask-Fix brush state
  private maskMode = false;
  private isPaintingMask = false;
  private hasMaskStrokes = false;
  private maskCanvas: HTMLCanvasElement;
  private lastDrawRect = { dx: 0, dy: 0, drawW: 1, drawH: 1, frameW: 1, frameH: 1 };

  // Async & AI auth flags
  private isGeneratingRef = false;
  private isImportingRef = false;
  private isImportingVideo = false;
  private isPackingAtlas = false;
  private isApplyingMask = false;
  private exportingFormat: SpriteExportFormat | null = null;

  private rafId: number | null = null;
  private lastTickMs = 0;
  private elapsedInFrameMs = 0;

  constructor(
    rootEl: HTMLElement,
    options?: {
      toolbarEl?: HTMLElement | null;
      toolbarLayout?: ToolbarLayout;
      onStateChange?: () => void;
      ensureAppAIAuth?: (reason: string) => Promise<boolean>;
    }
  ) {
    this.rootEl = rootEl;
    this.toolbarEl = options?.toolbarEl ?? null;
    this.toolbarLayout = options?.toolbarLayout ?? 'wrap';
    this.onStateChange = options?.onStateChange;
    this.ensureAppAIAuth = options?.ensureAppAIAuth;
    this.maskCanvas = document.createElement('canvas');
    this.maskCanvas.width = 256;
    this.maskCanvas.height = 256;
    this.renderToolbar();
    this.renderShell();
    this.mountLooseSavePicker();
    this.bindEvents();
    this.syncUI();
  }

  public setToolbarLayout(layout: ToolbarLayout): void {
    this.toolbarLayout = layout;
    this.zone2Toolbar?.setLayout(layout);
  }

  private createActionEntry(name: string): ActionEntry {
    const meta = defaultMetaForAction(name);
    return {
      name,
      prompt: meta.defaultPrompt,
      framesCount: meta.frames,
      fps: meta.fps,
      excludedFrames: new Set<number>(),
      generatingVideo: false,
      extracting: false,
    };
  }

  public async activate(): Promise<void> {
    this.startLoop();
    if (
      !this.hasAutoOpenedCheckoutProject &&
      !this.projectPath &&
      !this.refPath &&
      this.workspaceSpriteProjects.length > 0
    ) {
      this.hasAutoOpenedCheckoutProject = true;
      await this.openProjectAtPath(this.workspaceSpriteProjects[0].path);
      return;
    }
    this.syncUI();
  }

  public deactivate(): void {
    this.stopLoop();
  }

  public setWorkspaceSpriteProjects(projects: SpriteProjectListItem[] | undefined): void {
    this.workspaceSpriteProjects = Array.isArray(projects) ? [...projects] : [];
    if (this.galleryOpen) {
      void this.renderGalleryDrawer();
    }
  }

  public resetForWorkspace(workspace: string, projects?: SpriteProjectListItem[]): void {
    this.projectWorkspace = (workspace || '').trim();
    this.workspaceSpriteProjects = Array.isArray(projects) ? [...projects] : [];
    this.hasAutoOpenedCheckoutProject = false;
    this.galleryOpen = false;
    this.looseSavePicker?.setWorkspaceBound(this.isBoundWorkspace());
    this.revokeGalleryThumbs();
    this.resetProjectState(true);
  }

  public async onWorkspaceChanged(): Promise<void> {
    const ws = getWorkspacePath().trim();
    if (ws !== this.projectWorkspace) {
      this.resetForWorkspace(ws, []);
    } else {
      this.syncUI();
    }
  }

  public destroy(): void {
    this.stopLoop();
    this.looseSavePicker?.destroy();
    this.looseSavePicker = null;
    this.zone2Toolbar?.destroy();
    this.zone2Toolbar = null;
    this.revokeRefBlob();
    this.revokeVideoBlob();
    this.revokeChromaBlob();
    this.revokePreviewBlob();
    this.revokeGalleryThumbs();
    if (this.templateBlobUrl) {
      URL.revokeObjectURL(this.templateBlobUrl);
      this.templateBlobUrl = null;
    }
  }

  public getContextSummary(): SpriteStudioContextSummary {
    const active = this.getActiveAction();
    return {
      characterName: this.characterName || 'hero',
      style: this.style,
      refPath: this.refPath || undefined,
      atlasPngPath: this.atlasPngPath || undefined,
      atlasJsonPath: this.atlasJsonPath || undefined,
      activeAction: this.stageView === 'master' ? 'master' : active?.name || 'idle',
      activePngPath:
        this.stageView === 'master'
          ? this.atlasPngPath || undefined
          : active?.sprite?.pngPath || undefined,
      tags: this.actions.filter((a) => Boolean(a.sprite)).map((a) => a.name),
    };
  }

  public async openProjectAtPath(projectPath: string): Promise<void> {
    if (this.isLoadingProject || !projectPath.trim()) return;
    this.isLoadingProject = true;
    this.galleryOpen = false;
    this.syncToolbarUI();
    try {
      await this.loadProjectAtPath(projectPath);
    } catch (err: any) {
      StudioNotifier.error('Failed to open sprite project', err?.message || String(err));
    } finally {
      this.isLoadingProject = false;
      this.syncUI();
    }
  }

  private revokeGalleryThumbs(): void {
    for (const url of this.galleryThumbBlobs.values()) {
      URL.revokeObjectURL(url);
    }
    this.galleryThumbBlobs.clear();
  }

  private revokeRefBlob(): void {
    if (this.refBlobUrl) {
      URL.revokeObjectURL(this.refBlobUrl);
      this.refBlobUrl = null;
    }
  }

  private revokePreviewBlob(): void {
    if (this.loadedBlobUrl) {
      URL.revokeObjectURL(this.loadedBlobUrl);
      this.loadedBlobUrl = null;
    }
    this.loadedPngKey = '';
  }

  private revokeChromaBlob(): void {
    if (this.loadedChromaBlobUrl) {
      URL.revokeObjectURL(this.loadedChromaBlobUrl);
      this.loadedChromaBlobUrl = null;
    }
    this.loadedChromaKey = '';
    this.loadedChromaImg = null;
  }

  private revokeVideoBlob(): void {
    if (this.loadedVideoBlobUrl) {
      URL.revokeObjectURL(this.loadedVideoBlobUrl);
      this.loadedVideoBlobUrl = null;
    }
    this.loadedVideoKey = '';
  }

  private escapeHtml(str: string): string {
    return String(str)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;');
  }

  private escapeAttr(str: string): string {
    return this.escapeHtml(str).replace(/'/g, '&#39;');
  }

  private getActiveAction(): ActionEntry {
    return this.actions.find((a) => a.name === this.activeActionName) || this.actions[0];
  }

  private getCurrentSpriteData(): SpriteSheetData | null {
    if (this.stageView === 'master') {
      return this.atlasSprite;
    }
    return this.getActiveAction()?.sprite || null;
  }

  private hasPersistedAssets(): boolean {
    return Boolean(
      this.projectPath ||
        this.refPath ||
        this.sourceRefPath ||
        this.atlasPngPath ||
        this.actions.some((a) => Boolean(a.videoPath || a.sprite || a.chromaPngPath))
    );
  }

  private getSpriteWorkspace(): string {
    if (!isWorkspaceBound()) {
      return '';
    }
    return this.projectWorkspace || getWorkspacePath().trim();
  }

  private isBoundWorkspace(): boolean {
    return isWorkspaceBound() && Boolean(this.getSpriteWorkspace());
  }

  private ensureScratchSessionId(): string {
    if (!this.scratchSessionId) {
      const bytes = new Uint8Array(12);
      if (typeof globalThis.crypto?.getRandomValues === 'function') {
        globalThis.crypto.getRandomValues(bytes);
      } else {
        for (let i = 0; i < bytes.length; i++) {
          bytes[i] = Math.floor(Math.random() * 256);
        }
      }
      this.scratchSessionId =
        'scratch-' + Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
    }
    return this.scratchSessionId;
  }

  private activeScratchSessionId(): string | undefined {
    return this.isBoundWorkspace() ? undefined : this.ensureScratchSessionId();
  }

  private getActiveExportableAsset(): { sourcePath: string; suggestedFilename: string; title: string } | null {
    const slug =
      (this.characterName || 'hero')
        .trim()
        .toLowerCase()
        .replace(/[^a-z0-9_-]+/g, '_') || 'hero';
    if (this.stageView === 'master' && this.atlasPngPath) {
      return {
        sourcePath: this.atlasPngPath,
        suggestedFilename: `${slug}_master.png`,
        title: 'Save Master Sheet under $HOME',
      };
    }
    const active = this.getActiveAction();
    if (this.stageView === 'action' && active?.sprite?.pngPath) {
      return {
        sourcePath: active.sprite.pngPath,
        suggestedFilename: `${slug}_${active.name}.png`,
        title: `Save ${active.name} Sprite under $HOME`,
      };
    }
    if (this.refPath) {
      return {
        sourcePath: this.refPath,
        suggestedFilename: `${slug}_reference.png`,
        title: 'Save Character Reference under $HOME',
      };
    }
    if (this.atlasPngPath) {
      return {
        sourcePath: this.atlasPngPath,
        suggestedFilename: `${slug}_master.png`,
        title: 'Save Master Sheet under $HOME',
      };
    }
    if (active?.sprite?.pngPath) {
      return {
        sourcePath: active.sprite.pngPath,
        suggestedFilename: `${slug}_${active.name}.png`,
        title: `Save ${active.name} Sprite under $HOME`,
      };
    }
    return null;
  }

  private renderSurfaceSwitchMarkup(id: string): string {
    return `
      <div id="${id}" class="seg-control sprite-surface-switch" role="group" aria-label="Preview surface">
        <button type="button" class="seg-btn" data-preview-bg="auto" aria-pressed="true" data-kit-tooltip="Auto surface" data-kit-tooltip-placement="bottom" aria-label="Auto preview surface">${ICONS.autoSurface}</button>
        <button type="button" class="seg-btn" data-preview-bg="light" aria-pressed="false" data-kit-tooltip="Light surface" data-kit-tooltip-placement="bottom" aria-label="Light preview surface">${ICONS.sun}</button>
        <button type="button" class="seg-btn" data-preview-bg="dark" aria-pressed="false" data-kit-tooltip="Dark surface" data-kit-tooltip-placement="bottom" aria-label="Dark preview surface">${ICONS.moon}</button>
        <button type="button" class="seg-btn" data-preview-bg="checker" aria-pressed="false" data-kit-tooltip="Checkerboard" data-kit-tooltip-placement="bottom" aria-label="Checkerboard preview surface">${ICONS.checker}</button>
      </div>
    `;
  }

  private renderToolbar(): void {
    if (!this.toolbarEl) return;
    this.zone2Toolbar?.destroy();
    this.zone2Toolbar = createResponsiveToolbar({
      layout: this.toolbarLayout,
      ariaLabel: 'Sprite Studio controls',
      className: 'zone2-primary-row',
    });
    this.zone2Toolbar.element.innerHTML = `
      <div class="zone2-row-left">
        <button
          type="button"
          id="btn-sprite-gallery"
          class="project-pill sprite-char-pill"
          data-kit-tooltip="Characters"
          data-kit-tooltip-placement="bottom"
          aria-expanded="false"
        >
          <span id="sprite-project-dot" class="sprite-pill-dot"></span>
          <span id="sprite-toolbar-char" class="project-pill-text">hero</span>
          ${ICONS.chevronDown}
        </button>

        <div class="seg-control" role="group" aria-label="Art style">
          <button type="button" class="seg-btn" data-sprite-style="2d-hd" aria-pressed="true">2D HD</button>
          <button type="button" class="seg-btn" data-sprite-style="pixel-art" aria-pressed="false">Pixel</button>
        </div>
      </div>

      <div class="zone2-row-right">
        <div class="palette-group" role="group" aria-label="Sprite canvas tools">
          <button type="button" id="btn-project-save" class="icon-btn" data-kit-tooltip="Save Project" data-kit-tooltip-kbd="⌘S" data-kit-tooltip-placement="bottom" aria-label="Save Sprite Project">${ICONS.save}</button>
          <button type="button" id="btn-save-loose-asset" class="icon-btn" disabled data-kit-tooltip="Save copy under $HOME" data-kit-tooltip-placement="bottom" aria-label="Save asset copy under $HOME">${ICONS.download}</button>
          <button type="button" id="btn-sprite-compare" class="icon-btn" aria-pressed="false" disabled data-kit-tooltip="Compare Reference" data-kit-tooltip-placement="bottom" aria-label="Compare against Character Reference">${ICONS.compare}</button>
          <button type="button" id="btn-sprite-mask" class="icon-btn" aria-pressed="false" disabled data-kit-tooltip="Mask Fix" data-kit-tooltip-placement="bottom" aria-label="Paint mask on chroma layer">${ICONS.pen}</button>
          <button type="button" id="btn-sprite-guides" class="icon-btn" aria-pressed="true" data-kit-tooltip="Alignment Guides" data-kit-tooltip-placement="bottom" aria-label="Toggle foot and center guides">${ICONS.grid}</button>
          <button type="button" id="btn-sprite-onion" class="icon-btn" aria-pressed="false" data-kit-tooltip="Onion Skin" data-kit-tooltip-placement="bottom" aria-label="Toggle onion skin">${ICONS.onion}</button>
          <button type="button" id="btn-sprite-flipx" class="icon-btn" aria-pressed="false" data-kit-tooltip="Flip Horizontal" data-kit-tooltip-placement="bottom" aria-label="Flip horizontal">${ICONS.flipX}</button>
        </div>
      </div>
    `;
    this.toolbarEl.innerHTML = '';
    this.toolbarEl.appendChild(this.zone2Toolbar.element);
  }

  private renderShell(): void {
    this.rootEl.innerHTML = `
      <div class="sprite-workbench">
        <!-- Hidden instant native browser file inputs (zero osascript lag) -->
        <input type="file" id="input-import-ref-file" class="hidden" accept=".png,.jpg,.jpeg,.webp,image/png,image/jpeg,image/webp" />
        <input type="file" id="input-import-video-file" class="hidden" accept=".mp4,.mov,.m4v,.webm,video/mp4,video/quicktime,video/webm" />

        <!-- Inline Checkout Character Gallery Drawer (same opaque drawer style as Playtest) -->
        <div id="sprite-gallery-drawer" class="checkout-drawer studio-drawer hidden" role="region" aria-label="Characters in this checkout"></div>

        <!-- Inline Character Reference Template Drawer -->
        <div id="drawer-ref-template" class="checkout-drawer studio-drawer hidden" role="region" aria-label="Turnaround template">
          <div class="checkout-drawer-head">
            <div class="checkout-drawer-title">${ICONS.grid}<span>Turnaround Template</span></div>
            <div class="sprite-inline-drawer-actions">
              <button type="button" id="btn-download-template" class="btn btn-xs btn-primary">${ICONS.download}<span>Save Copy</span></button>
              <button type="button" id="btn-close-template" class="icon-btn" aria-label="Close template">${ICONS.close}</button>
            </div>
          </div>
          <img id="img-ref-template" class="sprite-template-img" alt="Character turnaround template" />
        </div>

        <!-- Inline Saved Copy Confirmation Banner (formatted via formatPathWithSlashBreaks) -->
        <div id="sprite-saved-path-banner" class="checkout-drawer studio-drawer hidden" role="status" aria-live="polite">
          <div class="checkout-drawer-head">
            <div class="checkout-drawer-title">${ICONS.check}<span>Saved copy: </span><span id="sprite-saved-path-value" class="mono"></span></div>
            <button type="button" id="btn-close-saved-path" class="icon-btn" aria-label="Dismiss saved path notice">${ICONS.close}</button>
          </div>
        </div>

        <!-- Unified Visual Tab Bar: [Ref] | [idle] [run] [+] | [Master] -->
        <div class="sprite-tab-strip stage-tab-strip" role="tablist" aria-label="Sprite studio views">
          <button type="button" role="tab" id="btn-tab-ref" class="sprite-action-pill" aria-selected="true">
            ${ICONS.image}<span>Ref</span>
          </button>
          <div class="strip-divider" role="separator" aria-orientation="vertical"></div>
          <div id="sprite-action-pills" class="sprite-action-pills"></div>
          <div class="strip-divider" role="separator" aria-orientation="vertical"></div>
          <button type="button" role="tab" id="btn-tab-master" class="sprite-action-pill is-atlas" aria-selected="false">
            ${ICONS.layers}<span>Master</span>
          </button>
        </div>

        <!-- Inline '+' Add Action Bar (only visible when '+' is clicked) -->
        <div id="custom-action-bar" class="sprite-inline-popbar hidden">
          <div class="sprite-quick-presets">
            <button type="button" class="btn btn-xs btn-tonal" data-quick-action="run">+ run</button>
            <button type="button" class="btn btn-xs btn-tonal" data-quick-action="jump">+ jump</button>
            <button type="button" class="btn btn-xs btn-tonal" data-quick-action="attack">+ attack</button>
            <button type="button" class="btn btn-xs btn-tonal" data-quick-action="hit">+ hit</button>
            <button type="button" class="btn btn-xs btn-tonal" data-quick-action="death">+ death</button>
          </div>
          <div class="sprite-inline-row">
            <input type="text" id="input-custom-action-name" class="settings-text-input mono" placeholder="Custom action (e.g. dash)" aria-label="New action name" />
            <button type="button" id="btn-confirm-custom-action" class="btn btn-xs btn-primary">Add</button>
            <button type="button" id="btn-cancel-custom-action" class="icon-btn" aria-label="Cancel">${ICONS.close}</button>
          </div>
        </div>

        <!-- PRIMARY STUDIO STAGE (matches Playtest Cat-Verse studio mat + elevated artboard bezel) -->
        <div class="sprite-stage-area" id="sprite-stage-area">

          <!-- VIEW A: Character Reference Stage -->
          <div id="sprite-view-ref" class="sprite-stage-view">
            <div id="sprite-ref-dropzone" class="sprite-stage-canvas-host studio-stage-mat sprite-ref-stage">
              <div id="sprite-ref-frame" class="sprite-preview-surface studio-stage-frame" data-surface="auto">
                <div id="sprite-ref-floating-top" class="sprite-stage-floating-top hidden">
                  ${this.renderSurfaceSwitchMarkup('sprite-ref-surface-switch')}
                </div>
                <img id="sprite-ref-stage-img" class="sprite-ref-stage-img hidden" alt="Character turnaround reference" />
                <div id="sprite-ref-empty" class="sprite-stage-empty">
                  <div class="sprite-empty-icon">${ICONS.image}</div>
                  <div class="sprite-empty-title">Character Reference</div>
                  <p class="sprite-empty-hint">Drop an image here or describe a character below.</p>
                  <div class="sprite-empty-actions">
                    <button type="button" id="btn-import-ref-empty" class="btn btn-sm btn-primary">${ICONS.upload}<span>Import Image</span></button>
                    <button type="button" id="btn-open-template-empty" class="btn btn-sm btn-outline">${ICONS.grid}<span>Template</span></button>
                  </div>
                </div>
              </div>
            </div>

            <div class="sprite-stage-dock stage-dock">
              <div class="sprite-inline-row">
                <input type="text" id="input-char-name" class="settings-text-input sprite-char-input mono" value="hero" placeholder="hero" aria-label="Character name" spellcheck="false" />
                <input type="text" id="input-ref-prompt" class="settings-text-input" placeholder="Describe character..." aria-label="Character prompt" />
                <button type="button" id="btn-gen-ref" class="btn btn-sm btn-primary" data-kit-tooltip="Generate reference" data-kit-tooltip-placement="top">${ICONS.wand}<span id="btn-gen-ref-label">Generate</span></button>
                <button type="button" id="btn-import-ref" class="icon-btn" data-kit-tooltip="Import image" data-kit-tooltip-placement="top" aria-label="Import image">${ICONS.upload}</button>
                <button type="button" id="btn-open-template" class="icon-btn" data-kit-tooltip="Turnaround template" data-kit-tooltip-placement="top" aria-label="View turnaround template">${ICONS.grid}</button>
              </div>
            </div>
          </div>

          <!-- VIEW B & C: Action & Master Live Stage -->
          <div id="sprite-view-canvas" class="sprite-stage-view hidden">
            <div class="sprite-stage-canvas-host studio-stage-mat" id="sprite-canvas-wrap">
              <!-- Side-by-side Reference Comparison Pane -->
              <div id="sprite-compare-pane" class="sprite-compare-pane hidden">
                <img id="sprite-compare-img" class="sprite-compare-img" alt="Character reference" />
              </div>

              <!-- Elevated Sprite Artboard Frame (matches Playtest .studio-stage-frame) -->
              <div id="sprite-preview-surface" class="sprite-preview-surface studio-stage-frame" data-surface="auto">
                <!-- Floating Top HUD Bar inside artboard -->
                <div class="sprite-stage-floating-top">
                  <div class="seg-control sprite-layer-switch" id="sprite-layer-switch" role="group" aria-label="Layer view">
                    <button type="button" class="seg-btn" data-preview-layer="sprite" aria-pressed="true">Sprite</button>
                    <button type="button" class="seg-btn" data-preview-layer="chroma" aria-pressed="false">Chroma</button>
                    <button type="button" class="seg-btn" data-preview-layer="video" aria-pressed="false">Video</button>
                  </div>
                  <span id="sprite-stage-readout" class="sprite-stage-pill mono"></span>
                  <span id="sprite-gait-qc-pill" class="sprite-qc-pill hidden mono" data-kit-tooltip-placement="bottom"></span>
                  ${this.renderSurfaceSwitchMarkup('sprite-surface-switch')}
                </div>

                <!-- Animated Sprite / Chroma Canvas -->
                <canvas id="sprite-preview-canvas" class="sprite-preview-canvas hidden"></canvas>

                <!-- Motion Video Preview -->
                <div id="sprite-video-preview-wrap" class="sprite-video-stage hidden">
                  <video id="sprite-video-player" class="sprite-video-stage-player" controls loop muted autoplay playsinline></video>
                </div>

                <!-- Empty Action / Empty Master Centered Prompt -->
                <div id="sprite-action-empty" class="sprite-stage-empty hidden">
                  <div class="sprite-empty-icon">${ICONS.sprites}</div>
                  <div id="sprite-empty-title" class="sprite-empty-title">No Motion Yet</div>
                  <p id="sprite-empty-hint" class="sprite-empty-hint">Generate a motion clip or drop a video here.</p>
                  <div id="sprite-empty-actions-row" class="sprite-empty-actions">
                    <button type="button" id="btn-empty-gen-video" class="btn btn-sm btn-primary">${ICONS.dvrClip}<span>Generate Motion</span></button>
                    <button type="button" id="btn-empty-import-video" class="btn btn-sm btn-outline">${ICONS.upload}<span>Import Video</span></button>
                  </div>
                  <div id="sprite-empty-master-row" class="sprite-empty-actions hidden">
                    <button type="button" id="btn-empty-pack-master" class="btn btn-sm btn-primary">${ICONS.layers}<span>Pack Master Sheet</span></button>
                  </div>
                </div>

                <!-- Floating Mask Fix Bar (only visible when Mask Fix tool is active) -->
                <div id="sprite-mask-bar" class="sprite-mask-bar hidden">
                  <input type="text" id="input-mask-prompt" class="settings-text-input" placeholder="Paint mask, then describe fix (e.g. match wings to ref)..." aria-label="Mask edit prompt" />
                  <button type="button" id="btn-mask-clear" class="icon-btn" data-kit-tooltip="Clear mask" data-kit-tooltip-placement="top" aria-label="Clear mask">${ICONS.clear}</button>
                  <button type="button" id="btn-mask-apply" class="btn btn-xs btn-primary">${ICONS.wand}<span>Apply</span></button>
                </div>
              </div>
            </div>

            <!-- Flush Bottom Workbench Dock (matches Playtest .studio-playback-dock) -->
            <div class="sprite-stage-dock stage-dock">
              <!-- Master Atlas Tag Pills (only in Master view) -->
              <div id="sprite-atlas-tags" class="sprite-atlas-tags hidden" role="group" aria-label="Animations"></div>

              <!-- Playback + Drawer Toggles Row -->
              <div id="sprite-playback-row" class="sprite-playback-row hidden">
                <div class="palette-group" role="group" aria-label="Frame playback">
                  <button type="button" id="btn-sprite-prev" class="icon-btn" data-kit-tooltip="Previous frame" data-kit-tooltip-placement="top" aria-label="Previous frame">${ICONS.stepBack}</button>
                  <button type="button" id="btn-sprite-play" class="icon-btn icon-btn-primary" data-kit-tooltip="Pause" data-kit-tooltip-placement="top" aria-label="Pause">${ICONS.pause}</button>
                  <button type="button" id="btn-sprite-next" class="icon-btn" data-kit-tooltip="Next frame" data-kit-tooltip-placement="top" aria-label="Next frame">${ICONS.stepFwd}</button>
                </div>

                <label class="sprite-fps-control">
                  <input type="range" id="slider-sprite-fps" class="sprite-fps-slider playback-slider" min="4" max="24" step="1" value="8" aria-label="Frames per second" />
                  <span id="sprite-fps-value" class="sprite-fps-val mono">8 fps</span>
                </label>

                <div class="sprite-dock-right">
                  <button type="button" id="btn-toggle-motion-panel" class="icon-btn" aria-pressed="false" data-kit-tooltip="Motion" data-kit-tooltip-placement="top" aria-label="Toggle motion tools">${ICONS.scissors}</button>
                  <button type="button" id="btn-toggle-pixel-panel" class="icon-btn hidden" aria-pressed="false" data-kit-tooltip="Pixel Art Controls" data-kit-tooltip-placement="top" aria-label="Toggle pixel art tools">${ICONS.sliders}</button>
                </div>
              </div>

              <!-- Horizontal Visual Filmstrip -->
              <div id="sprite-filmstrip" class="sprite-filmstrip hidden" role="listbox" aria-label="Frames"></div>

              <!-- Collapsible Action Motion & Extract Bar (auto-collapses once frames exist) -->
              <div id="sprite-motion-panel" class="sprite-tool-drawer stage-tool-drawer hidden">
                <div class="sprite-inline-row">
                  <input type="text" id="input-video-prompt" class="settings-text-input" placeholder="Describe motion for this action..." aria-label="Motion prompt" />
                  <button type="button" id="btn-gen-video" class="btn btn-xs btn-primary" data-kit-tooltip="Generate motion clip" data-kit-tooltip-placement="top">${ICONS.dvrClip}<span>Generate</span></button>
                  <button type="button" id="btn-import-video" class="icon-btn" data-kit-tooltip="Import video" data-kit-tooltip-placement="top" aria-label="Import video">${ICONS.upload}</button>
                  <select id="select-action-frames" class="select-compact sprite-frames-select" aria-label="Frame count" data-kit-tooltip="Frames to extract" data-kit-tooltip-placement="top">
                    <option value="4">4f</option>
                    <option value="6" selected>6f</option>
                    <option value="8">8f</option>
                    <option value="10">10f</option>
                    <option value="12">12f</option>
                  </select>
                  <button type="button" id="btn-extract-action" class="btn btn-xs btn-tonal" disabled data-kit-tooltip="Extract frames from video" data-kit-tooltip-placement="top">${ICONS.scissors}<span>Extract</span></button>
                </div>
              </div>

              <!-- Collapsible Pixel Art Bar (only in Pixel Art style) -->
              <div id="sprite-pixel-panel" class="sprite-tool-drawer stage-tool-drawer hidden">
                <div class="sprite-inline-row sprite-pixel-row">
                  <label class="sprite-inline-check" data-kit-tooltip="Snap palette to Mega Drive RGB333" data-kit-tooltip-placement="top">
                    <input type="checkbox" id="chk-pixel-rgb333" />
                    <span>RGB333</span>
                  </label>
                  <select id="select-pixel-dither" class="select-compact sprite-pixel-dither" aria-label="Dither">
                    <option value="none" selected>No dither</option>
                    <option value="bayer2">Bayer 2x2</option>
                    <option value="bayer4">Bayer 4x4</option>
                  </select>
                  <label class="sprite-inline-check" data-kit-tooltip="Stabilize head and torso between frames" data-kit-tooltip-placement="top">
                    <input type="checkbox" id="chk-pixel-stabilize" checked />
                    <span>Stabilize</span>
                  </label>
                  <button type="button" id="btn-pixel-process" class="btn btn-xs btn-primary" disabled>Process</button>
                </div>
              </div>

              <!-- Master Pack & Direct Checkout Export Bar (only in Master view) -->
              <div id="sprite-master-bar" class="sprite-tool-drawer stage-tool-drawer hidden">
                <div class="sprite-inline-row sprite-master-row">
                  <button type="button" id="btn-pack-atlas" class="btn btn-xs btn-primary" disabled>${ICONS.layers}<span>Pack Master</span></button>
                  <div class="strip-divider"></div>
                  <button type="button" id="btn-export-aseprite" class="btn btn-xs btn-outline" disabled data-kit-tooltip="Export to assets/sprites/<character>/" data-kit-tooltip-placement="top">${ICONS.download}<span>.aseprite</span></button>
                  <button type="button" id="btn-export-png-json" class="btn btn-xs btn-outline" disabled data-kit-tooltip="Export PNG and JSON to assets/sprites/<character>/" data-kit-tooltip-placement="top">${ICONS.download}<span>Sprite Sheet</span></button>
                  <button type="button" id="btn-export-gif" class="btn btn-xs btn-outline" disabled data-kit-tooltip="Export GIF to assets/sprites/<character>/" data-kit-tooltip-placement="top">${ICONS.download}<span>GIF</span></button>
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>
    `;
  }

  private q<T extends Element = HTMLElement>(selector: string): T | null {
    return (this.toolbarEl?.querySelector(selector) as T | null) || (this.rootEl.querySelector(selector) as T | null);
  }

  private bindEvents(): void {
    // Zone 2 toolbar events
    this.q('#btn-sprite-gallery')?.addEventListener('click', () => {
      this.galleryOpen = !this.galleryOpen;
      void this.renderGalleryDrawer();
      this.syncToolbarUI();
    });

    this.toolbarEl?.querySelectorAll<HTMLButtonElement>('[data-sprite-style]').forEach((btn) => {
      btn.addEventListener('click', () => {
        this.style = btn.dataset.spriteStyle === 'pixel-art' ? 'pixel-art' : '2d-hd';
        this.anchorPosePath = '';
        if (this.style !== 'pixel-art') this.pixelPanelOpen = false;
        this.markDirty();
        this.syncUI();
        this.onStateChange?.();
      });
    });

    this.q('#btn-project-save')?.addEventListener('click', () => {
      void this.handleSaveProject(false);
    });
    this.q('#btn-save-loose-asset')?.addEventListener('click', () => {
      const target = this.getActiveExportableAsset();
      if (!target) {
        StudioNotifier.info('Generate or import a sprite asset first.', 2200);
        return;
      }
      void this.openLooseSavePicker({
        sourcePath: target.sourcePath,
        suggestedFilename: target.suggestedFilename,
        title: 'Save Asset Under $HOME',
      });
    });
    this.q('#btn-close-saved-path')?.addEventListener('click', () => {
      this.q('#sprite-saved-path-banner')?.classList.add('hidden');
    });

    this.rootEl.addEventListener('keydown', (e) => {
      const ke = e as KeyboardEvent;
      if ((ke.metaKey || ke.ctrlKey) && ke.key.toLowerCase() === 's') {
        ke.preventDefault();
        void this.handleSaveProject(false);
      }
    });

    // Stage tabs: Ref / Master + Arrow-key tab navigation
    const tabStrip = this.q('.sprite-tab-strip');
    tabStrip?.addEventListener('keydown', (e) => {
      const ke = e as KeyboardEvent;
      if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(ke.key)) return;
      const tabs = Array.from(tabStrip.querySelectorAll<HTMLButtonElement>('[role="tab"]'));
      const currentIdx = tabs.indexOf(document.activeElement as HTMLButtonElement);
      if (currentIdx < 0 || tabs.length === 0) return;
      ke.preventDefault();
      let nextIdx = currentIdx;
      if (ke.key === 'ArrowRight') nextIdx = (currentIdx + 1) % tabs.length;
      else if (ke.key === 'ArrowLeft') nextIdx = (currentIdx - 1 + tabs.length) % tabs.length;
      else if (ke.key === 'Home') nextIdx = 0;
      else if (ke.key === 'End') nextIdx = tabs.length - 1;
      const nextTab = tabs[nextIdx];
      nextTab.focus();
      nextTab.click();
    });

    this.q('#btn-tab-ref')?.addEventListener('click', () => {
      this.stageView = 'ref';
      this.setMaskMode(false);
      this.syncUI();
      this.q('#btn-tab-ref')?.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    });
    this.q('#btn-tab-master')?.addEventListener('click', () => {
      this.stageView = 'master';
      this.setMaskMode(false);
      this.syncUI();
      this.q('#btn-tab-master')?.scrollIntoView({ block: 'nearest', inline: 'nearest' });
      if (this.atlasSprite) {
        void this.ensurePreviewLoaded(this.atlasSprite, false);
      }
    });

    // Character name & ref prompt
    const charNameInput = this.q<HTMLInputElement>('#input-char-name');
    charNameInput?.addEventListener('input', () => {
      const next = charNameInput.value.trim() || 'hero';
      if (next !== this.characterName) {
        this.anchorPosePath = '';
        this.projectPath = '';
        this.projectFilename = '';
      }
      this.characterName = next;
      this.markDirty();
      this.syncToolbarUI();
      this.onStateChange?.();
    });

    const refPromptInput = this.q<HTMLInputElement>('#input-ref-prompt');
    refPromptInput?.addEventListener('input', () => {
      this.refPrompt = refPromptInput.value;
      this.markDirty();
    });
    refPromptInput?.addEventListener('keydown', (e) => {
      if ((e as KeyboardEvent).key === 'Enter') {
        e.preventDefault();
        void this.handleGenerateRef();
      }
    });

    // Instant native <input type="file"> pickers (works in both bound workspaces and unbound scratch)
    const refFileInput = this.q<HTMLInputElement>('#input-import-ref-file');
    const videoFileInput = this.q<HTMLInputElement>('#input-import-video-file');
    const triggerRefPick = () => {
      if (refFileInput) {
        refFileInput.value = '';
        refFileInput.click();
      }
    };
    const triggerVideoPick = () => {
      if (videoFileInput) {
        videoFileInput.value = '';
        videoFileInput.click();
      }
    };

    refFileInput?.addEventListener('change', () => {
      const file = refFileInput.files?.[0];
      if (file) void this.handleImportRefFile(file);
    });
    videoFileInput?.addEventListener('change', () => {
      const file = videoFileInput.files?.[0];
      if (file) void this.handleImportVideoFile(this.getActiveAction(), file);
    });

    this.q('#btn-import-ref')?.addEventListener('click', triggerRefPick);
    this.q('#btn-import-ref-empty')?.addEventListener('click', triggerRefPick);
    this.q('#btn-import-video')?.addEventListener('click', triggerVideoPick);
    this.q('#btn-empty-import-video')?.addEventListener('click', triggerVideoPick);

    // Drag & Drop image/video directly onto the stage
    const stageArea = this.q('#sprite-stage-area');
    stageArea?.addEventListener('dragover', (e) => {
      e.preventDefault();
      stageArea.classList.add('is-drag-over');
    });
    stageArea?.addEventListener('dragleave', () => {
      stageArea.classList.remove('is-drag-over');
    });
    stageArea?.addEventListener('drop', (e) => {
      e.preventDefault();
      stageArea.classList.remove('is-drag-over');
      const file = (e as DragEvent).dataTransfer?.files?.[0];
      if (!file) return;
      const lower = (file.name || '').toLowerCase();
      if (/\.(png|jpe?g|webp)$/.test(lower) || file.type.startsWith('image/')) {
        this.stageView = 'ref';
        void this.handleImportRefFile(file);
      } else if (/\.(mp4|mov|m4v|webm)$/.test(lower) || file.type.startsWith('video/')) {
        if (this.stageView !== 'action') this.stageView = 'action';
        void this.handleImportVideoFile(this.getActiveAction(), file);
      }
    });

    // Template drawer
    this.q('#btn-open-template')?.addEventListener('click', () => void this.handleOpenTemplateDrawer());
    this.q('#btn-open-template-empty')?.addEventListener('click', () => void this.handleOpenTemplateDrawer());
    this.q('#btn-close-template')?.addEventListener('click', () => {
      this.q('#drawer-ref-template')?.classList.add('hidden');
    });
    this.q('#btn-download-template')?.addEventListener('click', () => void this.handleDownloadTemplate());

    // Generate Reference (NB3)
    this.q('#btn-gen-ref')?.addEventListener('click', () => void this.handleGenerateRef());

    // Add Action inline bar
    const customBar = this.q('#custom-action-bar');
    const customNameInput = this.q<HTMLInputElement>('#input-custom-action-name');
    this.q('#btn-cancel-custom-action')?.addEventListener('click', () => {
      customBar?.classList.add('hidden');
      this.q('#btn-add-action-plus')?.setAttribute('aria-expanded', 'false');
    });
    const addActionByName = (rawName: string) => {
      const clean = rawName.trim().toLowerCase().replace(/[^a-z0-9_-]+/g, '_');
      if (!clean) return;
      if (!this.actions.some((a) => a.name === clean)) {
        this.actions.push(this.createActionEntry(clean));
      }
      this.stageView = 'action';
      this.activeActionName = clean;
      this.motionPanelOpen = true;
      if (customNameInput) customNameInput.value = '';
      customBar?.classList.add('hidden');
      this.q('#btn-add-action-plus')?.setAttribute('aria-expanded', 'false');
      this.markDirty();
      this.syncUI();
    };
    this.rootEl.querySelectorAll<HTMLButtonElement>('[data-quick-action]').forEach((btn) => {
      btn.addEventListener('click', () => addActionByName(btn.dataset.quickAction || ''));
    });
    this.q('#btn-confirm-custom-action')?.addEventListener('click', () => addActionByName(customNameInput?.value || ''));
    customNameInput?.addEventListener('keydown', (e) => {
      if ((e as KeyboardEvent).key === 'Enter') {
        e.preventDefault();
        addActionByName(customNameInput.value);
      }
    });

    // Motion & Extract controls
    const videoPromptInput = this.q<HTMLInputElement>('#input-video-prompt');
    videoPromptInput?.addEventListener('input', () => {
      const active = this.getActiveAction();
      if (active) {
        active.prompt = videoPromptInput.value;
        this.markDirty();
      }
    });
    videoPromptInput?.addEventListener('keydown', (e) => {
      if ((e as KeyboardEvent).key === 'Enter') {
        e.preventDefault();
        void this.handleGenerateVideo(this.getActiveAction());
      }
    });
    this.q('#btn-gen-video')?.addEventListener('click', () => void this.handleGenerateVideo(this.getActiveAction()));
    this.q('#btn-empty-gen-video')?.addEventListener('click', () => void this.handleGenerateVideo(this.getActiveAction()));

    const framesSelect = this.q<HTMLSelectElement>('#select-action-frames');
    framesSelect?.addEventListener('change', () => {
      const active = this.getActiveAction();
      if (active) {
        active.framesCount = Math.max(3, Math.min(12, Number.parseInt(framesSelect.value || '6', 10) || 6));
        this.markDirty();
      }
    });
    this.q('#btn-extract-action')?.addEventListener('click', () => void this.handleExtractAction(this.getActiveAction()));

    // Drawer toggles in playback row
    this.q('#btn-toggle-motion-panel')?.addEventListener('click', () => {
      this.motionPanelOpen = !this.motionPanelOpen;
      this.syncCanvasView();
    });
    this.q('#btn-toggle-pixel-panel')?.addEventListener('click', () => {
      this.pixelPanelOpen = !this.pixelPanelOpen;
      this.syncCanvasView();
    });

    // Pixel Art controls
    this.q<HTMLInputElement>('#chk-pixel-rgb333')?.addEventListener('change', (e) => {
      this.pixelRgb333 = Boolean((e.target as HTMLInputElement).checked);
    });
    this.q<HTMLSelectElement>('#select-pixel-dither')?.addEventListener('change', (e) => {
      this.pixelDither = ((e.target as HTMLSelectElement).value as PixelDitherMode) || 'none';
    });
    this.q<HTMLInputElement>('#chk-pixel-stabilize')?.addEventListener('change', (e) => {
      this.pixelStabilize = Boolean((e.target as HTMLInputElement).checked);
    });
    this.q('#btn-pixel-process')?.addEventListener('click', () => void this.handleRunPixelProcess(this.getActiveAction()));

    // Layer switch (Sprite | Chroma | Video)
    this.rootEl.querySelectorAll<HTMLButtonElement>('[data-preview-layer]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const next = (btn.dataset.previewLayer as ActionLayer) || 'sprite';
        this.actionLayer = next;
        if (next !== 'chroma') this.setMaskMode(false);
        this.syncCanvasView();
        const active = this.getActiveAction();
        if (next === 'chroma' && active?.chromaImageUrl) {
          void this.ensureChromaLoaded(active, false).then(() => this.drawPreview());
        } else if (next === 'video' && active?.videoUrl) {
          void this.ensureVideoLoaded(active, false);
        } else {
          this.drawPreview();
        }
      });
    });

    // Zone 2 visual tool toggles
    this.q('#btn-sprite-compare')?.addEventListener('click', () => {
      if (!this.refBlobUrl) return;
      this.compareRef = !this.compareRef;
      this.syncToolbarUI();
      this.syncCanvasView();
      requestAnimationFrame(() => this.drawPreview());
    });
    this.q('#btn-sprite-mask')?.addEventListener('click', () => {
      this.setMaskMode(!this.maskMode);
    });
    this.q('#btn-sprite-guides')?.addEventListener('click', () => {
      this.showGuides = !this.showGuides;
      this.syncToolbarUI();
      this.drawPreview();
    });
    this.q('#btn-sprite-onion')?.addEventListener('click', () => {
      this.onionSkin = !this.onionSkin;
      this.syncToolbarUI();
      this.drawPreview();
    });
    this.q('#btn-sprite-flipx')?.addEventListener('click', () => {
      this.flipX = !this.flipX;
      this.syncToolbarUI();
      this.drawPreview();
    });

    // Playback controls
    this.q('#btn-sprite-play')?.addEventListener('click', () => {
      this.isPlaying = !this.isPlaying;
      this.elapsedInFrameMs = 0;
      this.syncPlaybackButton();
    });
    this.q('#btn-sprite-prev')?.addEventListener('click', () => this.stepFrame(-1));
    this.q('#btn-sprite-next')?.addEventListener('click', () => this.stepFrame(1));

    const fpsSlider = this.q<HTMLInputElement>('#slider-sprite-fps');
    fpsSlider?.addEventListener('input', () => {
      const fps = Math.max(4, Math.min(24, Number.parseInt(fpsSlider.value || '8', 10) || 8));
      const valEl = this.q('#sprite-fps-value');
      if (valEl) valEl.textContent = `${fps} fps`;
      if (this.stageView === 'action') {
        const active = this.getActiveAction();
        if (active) {
          active.fps = fps;
          this.markDirty();
        }
      }
      this.updateReadout();
    });

    this.rootEl.querySelectorAll<HTMLButtonElement>('[data-preview-bg]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const next = (btn.dataset.previewBg as PreviewBackdrop) || 'auto';
        this.previewBackdrop = next;
        this.syncSurfaceUI();
        this.drawPreview();
      });
    });

    // Mask Fix actions
    this.q('#btn-mask-clear')?.addEventListener('click', () => {
      this.clearMask();
      this.drawPreview();
    });
    this.q('#btn-mask-apply')?.addEventListener('click', () => void this.handleApplyMaskEdit());
    this.q<HTMLInputElement>('#input-mask-prompt')?.addEventListener('keydown', (e) => {
      if ((e as KeyboardEvent).key === 'Enter') {
        e.preventDefault();
        void this.handleApplyMaskEdit();
      }
    });

    // Canvas pointer interaction (Mask painting & Chroma cell selection)
    const canvas = this.q<HTMLCanvasElement>('#sprite-preview-canvas');
    if (canvas) {
      canvas.addEventListener('pointerdown', (e) => {
        if (!this.maskMode) {
          if (this.actionLayer === 'chroma' && this.stageView === 'action') {
            this.selectChromaCellAtEvent(e, canvas);
          }
          return;
        }
        e.preventDefault();
        canvas.setPointerCapture(e.pointerId);
        this.isPaintingMask = true;
        this.paintMaskAtEvent(e, canvas);
      });
      canvas.addEventListener('pointermove', (e) => {
        if (!this.maskMode || !this.isPaintingMask) return;
        e.preventDefault();
        this.paintMaskAtEvent(e, canvas);
      });
      const endPaint = () => {
        this.isPaintingMask = false;
      };
      canvas.addEventListener('pointerup', endPaint);
      canvas.addEventListener('pointercancel', endPaint);
    }

    // Master Pack & Direct Checkout Export
    this.q('#btn-pack-atlas')?.addEventListener('click', () => void this.handlePackAtlas(false));
    this.q('#btn-empty-pack-master')?.addEventListener('click', () => void this.handlePackAtlas(false));
    this.q('#btn-export-aseprite')?.addEventListener('click', () => void this.handleExport('aseprite'));
    this.q('#btn-export-png-json')?.addEventListener('click', () => void this.handleExport('png-json'));
    this.q('#btn-export-gif')?.addEventListener('click', () => void this.handleExport('gif'));
  }

  private markDirty(): void {
    this.isDirty = true;
    this.syncToolbarUI();
  }

  /**
   * Eagerly persists to <checkout>/assets/raw/<character>/<character>.spriteproj.json ONLY after
   * real asset mutations so Antigravity iframe teardown never loses generated/imported work.
   */
  private async maybePersistOnAssetMutation(): Promise<void> {
    this.markDirty();
    if (!this.isBoundWorkspace() || !this.hasPersistedAssets() || this.isSavingProject) {
      return;
    }
    await this.handleSaveProject(true);
  }

  private async handleSaveProject(silent = false): Promise<void> {
    if (this.isSavingProject) return;
    if (!this.isBoundWorkspace()) {
      if (!silent) {
        StudioNotifier.info(
          'Bind a workspace in the top bar to save sprite projects into a repository.',
          2600
        );
      }
      return;
    }
    const ws = this.getSpriteWorkspace();
    this.isSavingProject = true;
    this.syncToolbarUI();
    try {
      const refPromptInput = this.q<HTMLInputElement>('#input-ref-prompt');
      if (refPromptInput) this.refPrompt = refPromptInput.value;

      const res = await saveSpriteProject({
        workspace: ws,
        projectPath: this.projectPath || undefined,
        characterName: this.characterName,
        style: this.style,
        refPrompt: this.refPrompt,
        sourceRefPath: this.sourceRefPath || undefined,
        refPath: this.refPath || undefined,
        anchorPosePath: this.anchorPosePath || undefined,
        atlasPngPath: this.atlasPngPath || undefined,
        atlasJsonPath: this.atlasJsonPath || undefined,
        activeAction: this.activeActionName,
        actions: this.serializeProjectActions(),
      });
      this.projectPath = res.projectPath;
      this.projectFilename = res.filename;
      this.isDirty = false;
      this.upsertCheckoutProjectListItem(res.projectPath, res.filename);
      if (!silent) {
        StudioNotifier.success(`Saved assets/raw/${this.characterName}/${res.filename}`, 2400);
      }
    } catch (err: any) {
      if (!silent) {
        StudioNotifier.error('Failed to save sprite project', err?.message || String(err));
      }
    } finally {
      this.isSavingProject = false;
      this.syncToolbarUI();
    }
  }

  private upsertCheckoutProjectListItem(projectPath: string, filename: string): void {
    const clean = projectPath.trim();
    if (!clean) return;
    const existing = this.workspaceSpriteProjects.find((p) => p.path === clean);
    const updated: SpriteProjectListItem = {
      characterName: this.characterName,
      filename,
      path: clean,
      relPath: existing?.relPath || `assets/raw/${this.characterName}/${filename}`,
      style: this.style,
      actionCount: this.actions.length,
      updatedAt: new Date().toISOString(),
      thumbnailUrl: existing?.thumbnailUrl,
    };
    this.workspaceSpriteProjects = [
      updated,
      ...this.workspaceSpriteProjects.filter((p) => p.path !== clean),
    ];
  }

  private serializeProjectActions(): SpriteProjectActionSpec[] {
    return this.actions.map((a) => ({
      name: a.name,
      prompt: a.prompt,
      framesCount: a.framesCount,
      fps: a.fps,
      videoPath: a.videoPath || undefined,
      videoFilename: a.videoFilename || undefined,
      chromaPngPath: a.chromaPngPath || undefined,
      chromaKey: a.chromaKey || undefined,
      chromaCols: a.chromaCols || undefined,
      chromaRows: a.chromaRows || undefined,
      spritePngPath: a.sprite?.pngPath || undefined,
      excludedFrames:
        a.excludedFrames.size > 0
          ? Array.from(a.excludedFrames).sort((x, y) => x - y)
          : undefined,
    }));
  }

  private resetProjectState(silent: boolean): void {
    this.projectPath = '';
    this.projectFilename = '';
    this.isDirty = false;
    this.characterName = 'hero';
    this.style = '2d-hd';
    this.refPrompt = '';
    this.sourceRefPath = '';
    this.refPath = '';
    this.anchorPosePath = '';
    this.atlasPngPath = '';
    this.atlasJsonPath = '';
    this.atlasSprite = null;
    this.atlasGaitQc = null;
    this.atlasActiveTag = null;
    this.stageView = 'ref';
    this.actionLayer = 'sprite';
    this.motionPanelOpen = true;
    this.pixelPanelOpen = false;
    this.actions = [this.createActionEntry('idle')];
    this.activeActionName = 'idle';
    this.revokeRefBlob();
    this.revokeVideoBlob();
    this.revokeChromaBlob();
    this.revokePreviewBlob();
    this.loadedImg = null;

    const nameInput = this.q<HTMLInputElement>('#input-char-name');
    if (nameInput) nameInput.value = 'hero';
    const refPromptInput = this.q<HTMLInputElement>('#input-ref-prompt');
    if (refPromptInput) refPromptInput.value = '';
    this.setMaskMode(false);
    this.syncUI();
    this.onStateChange?.();
    if (!silent) {
      StudioNotifier.info('New character ready', 1600);
    }
  }

  private async renderGalleryDrawer(): Promise<void> {
    const drawer = this.q('#sprite-gallery-drawer');
    if (!drawer) return;
    if (!this.galleryOpen) {
      drawer.classList.add('hidden');
      drawer.innerHTML = '';
      return;
    }

    drawer.classList.remove('hidden');
    const items = this.workspaceSpriteProjects;
    const cardsHtml = items
      .map((item) => {
        const isActive = Boolean(this.projectPath && this.projectPath === item.path);
        const blobUrl = this.galleryThumbBlobs.get(item.path) || '';
        const thumbMarkup = blobUrl
          ? `<img class="sprite-gallery-img" src="${this.escapeAttr(blobUrl)}" alt="${this.escapeAttr(item.characterName)}" />`
          : `<span class="sprite-gallery-ph">${ICONS.sprites}</span>`;
        const actCount = item.actionCount ?? 0;
        const meta = `${item.style === 'pixel-art' ? 'Pixel' : '2D HD'} · ${actCount} ${actCount === 1 ? 'action' : 'actions'}`;
        return `
          <button type="button" class="sprite-gallery-card${isActive ? ' is-active' : ''}" data-gallery-open="${this.escapeAttr(item.path)}" data-kit-tooltip="${this.escapeAttr(item.relPath)}" data-kit-tooltip-placement="bottom">
            <div class="sprite-gallery-thumb" data-gallery-thumb="${this.escapeAttr(item.path)}">${thumbMarkup}</div>
            <span class="sprite-gallery-name mono">${this.escapeHtml(item.characterName)}</span>
            <span class="sprite-gallery-meta">${this.escapeHtml(meta)}</span>
          </button>
        `;
      })
      .join('');

    drawer.innerHTML = `
      <div class="checkout-drawer-head">
        <div class="checkout-drawer-title">${ICONS.sprites}<span>Characters in Checkout</span></div>
        <button type="button" id="btn-close-sprite-gallery" class="icon-btn" aria-label="Close character gallery">${ICONS.close}</button>
      </div>
      <div class="sprite-gallery-grid">
        ${cardsHtml}
        <button type="button" id="btn-gallery-new" class="sprite-gallery-card sprite-gallery-new">
          <div class="sprite-gallery-thumb">${ICONS.plus}</div>
          <span class="sprite-gallery-name">New Character</span>
          <span class="sprite-gallery-meta">assets/raw/</span>
        </button>
      </div>
    `;

    drawer.querySelector('#btn-close-sprite-gallery')?.addEventListener('click', () => {
      this.galleryOpen = false;
      void this.renderGalleryDrawer();
      this.syncToolbarUI();
    });
    drawer.querySelector('#btn-gallery-new')?.addEventListener('click', () => {
      this.galleryOpen = false;
      this.resetProjectState(false);
      void this.renderGalleryDrawer();
    });
    drawer.querySelectorAll<HTMLButtonElement>('[data-gallery-open]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const p = (btn.dataset.galleryOpen || '').trim();
        if (p) void this.openProjectAtPath(p);
      });
    });

    // Hydrate authenticated loopback thumbnails asynchronously
    for (const item of items) {
      if (!item.thumbnailUrl || this.galleryThumbBlobs.has(item.path)) continue;
      void fetchSpriteImageBlobUrl(item.thumbnailUrl)
        .then((blobUrl) => {
          this.galleryThumbBlobs.set(item.path, blobUrl);
          const slot = drawer.querySelector(
            `[data-gallery-thumb="${CSS.escape(item.path)}"]`
          ) as HTMLElement | null;
          if (slot && this.galleryOpen) {
            slot.innerHTML = `<img class="sprite-gallery-img" src="${this.escapeAttr(blobUrl)}" alt="${this.escapeAttr(item.characterName)}" />`;
          }
        })
        .catch(() => {
          // Keep placeholder icon on decode failure
        });
    }
  }

  private async loadProjectAtPath(projectPath: string): Promise<void> {
    const loaded = await loadSpriteProject({
      workspace: this.getSpriteWorkspace() || undefined,
      projectPath,
    });
    const loadErrors = await this.hydrateLoadedProject(loaded);
    const problems: string[] = [];
    if (loaded.missingAssets && loaded.missingAssets.length > 0) {
      problems.push(`Missing assets: ${loaded.missingAssets.join(', ')}`);
    }
    if (loadErrors.length > 0) {
      problems.push(loadErrors.join('; '));
    }
    if (problems.length > 0) {
      StudioNotifier.error(`Opened ${loaded.characterName} with missing assets`, problems.join(' | '));
    }
  }

  private async hydrateLoadedProject(loaded: SpriteProjectLoadResponse): Promise<string[]> {
    this.revokeRefBlob();
    this.revokeVideoBlob();
    this.revokeChromaBlob();
    this.revokePreviewBlob();
    this.loadedImg = null;

    this.projectPath = loaded.projectPath || '';
    this.projectWorkspace = loaded.projectWorkspace || this.getSpriteWorkspace();
    this.projectFilename = loaded.filename || `${loaded.characterName}.spriteproj.json`;
    this.isDirty = false;
    this.characterName = loaded.characterName || 'hero';
    this.style = loaded.style === 'pixel-art' ? 'pixel-art' : '2d-hd';
    this.refPrompt = loaded.refPrompt || '';
    this.sourceRefPath = loaded.sourceRefPath || '';
    this.refPath = loaded.refPath || '';
    this.anchorPosePath = loaded.anchorPosePath || '';
    this.atlasPngPath = loaded.atlasPngPath || '';
    this.atlasJsonPath = loaded.atlasJsonPath || '';
    this.atlasSprite = loaded.atlasSprite || null;
    this.atlasActiveTag = loaded.atlasSprite?.tags?.[0]?.name ?? null;

    const nameInput = this.q<HTMLInputElement>('#input-char-name');
    if (nameInput) nameInput.value = this.characterName;
    const refPromptInput = this.q<HTMLInputElement>('#input-ref-prompt');
    if (refPromptInput) refPromptInput.value = this.refPrompt;

    this.actions =
      loaded.actions && loaded.actions.length > 0
        ? loaded.actions.map((a) => ({
            name: a.name,
            prompt: a.prompt || defaultMetaForAction(a.name).defaultPrompt,
            framesCount: a.framesCount || defaultMetaForAction(a.name).frames,
            fps: a.fps || defaultMetaForAction(a.name).fps,
            videoPath: a.videoPath,
            videoUrl: a.videoUrl,
            videoFilename: a.videoFilename,
            chromaPngPath: a.chromaPngPath,
            chromaImageUrl: a.chromaImageUrl,
            chromaKey: a.chromaKey,
            chromaCols: a.chromaCols,
            chromaRows: a.chromaRows,
            sprite: a.sprite,
            excludedFrames: new Set<number>(a.excludedFrames || []),
            generatingVideo: false,
            extracting: false,
          }))
        : [this.createActionEntry('idle')];

    this.activeActionName = this.actions.some((a) => a.name === loaded.activeAction)
      ? loaded.activeAction
      : this.actions[0].name;

    const active = this.getActiveAction();
    if (active.sprite) {
      this.stageView = 'action';
      this.actionLayer = 'sprite';
      this.motionPanelOpen = false;
    } else if (active.videoPath) {
      this.stageView = 'action';
      this.actionLayer = 'video';
      this.motionPanelOpen = true;
    } else {
      this.stageView = 'ref';
      this.motionPanelOpen = true;
    }

    this.setMaskMode(false);
    this.syncUI();

    const loadErrors: string[] = [];
    if (loaded.refPath && loaded.refImageUrl) {
      try {
        await this.setReferenceImage(loaded.refPath, loaded.refImageUrl);
      } catch (err: any) {
        loadErrors.push(`reference: ${err?.message || String(err)}`);
      }
    }
    if (active.videoPath && active.videoUrl) {
      try {
        await this.ensureVideoLoaded(active, true);
      } catch (err: any) {
        loadErrors.push(`${active.name} video: ${err?.message || String(err)}`);
      }
    }
    if (active.chromaImageUrl) {
      try {
        await this.ensureChromaLoaded(active, true);
      } catch (err: any) {
        loadErrors.push(`${active.name} chroma: ${err?.message || String(err)}`);
      }
    }
    if (active.sprite) {
      try {
        await this.ensurePreviewLoaded(active.sprite, true);
      } catch (err: any) {
        loadErrors.push(`${active.name} sprite: ${err?.message || String(err)}`);
      }
    }

    this.syncUI();
    this.onStateChange?.();
    return loadErrors;
  }

  private async handleOpenTemplateDrawer(): Promise<void> {
    const drawer = this.q('#drawer-ref-template');
    const imgEl = this.q<HTMLImageElement>('#img-ref-template');
    if (!drawer) return;
    try {
      if (!this.templateBlobUrl) {
        this.templateBlobUrl = await fetchRefTemplateBlobUrl();
      }
      if (imgEl) imgEl.src = this.templateBlobUrl;
      drawer.classList.remove('hidden');
    } catch (err: any) {
      StudioNotifier.error('Failed to load template', err?.message || String(err));
    }
  }

  private mountLooseSavePicker(): void {
    this.looseSavePicker?.destroy();
    this.looseSavePicker = createFilePickerDialog({
      mode: 'save',
      title: 'Save Asset Under $HOME',
      workspaceBound: isWorkspaceBound(),
      modalStack: getDefaultModalStack(),
      mountParent: document.body,
      listDirectory: async (dirPath) => {
        return await listDirectory({
          dirPath: dirPath || undefined,
          workspace: this.isBoundWorkspace() ? this.getSpriteWorkspace() : undefined,
        });
      },
      onConfirm: async (targetPath) => {
        if (!this.looseSaveSourcePath) {
          throw new Error('No source sprite asset is selected to save.');
        }
        this.isSavingLooseAsset = true;
        this.syncToolbarUI();
        try {
          const res = await saveLooseAsset({
            sourcePath: this.looseSaveSourcePath,
            destinationPath: targetPath,
            workspace: this.isBoundWorkspace() ? this.getSpriteWorkspace() : undefined,
            scratchSessionId: this.activeScratchSessionId(),
          });
          const savedPath = res.savedPath || targetPath;
          this.showSavedPathConfirmation(savedPath);
          StudioNotifier.success(`Saved copy to ${savedPath}`, 3200);
          return {
            savedPath,
            message: 'Saved copy',
          };
        } finally {
          this.isSavingLooseAsset = false;
          this.syncToolbarUI();
        }
      },
    });
  }

  private showSavedPathConfirmation(savedPath: string): void {
    const banner = this.q('#sprite-saved-path-banner');
    const pathEl = this.q('#sprite-saved-path-value');
    if (!banner || !pathEl) return;
    pathEl.innerHTML = '';
    pathEl.appendChild(formatPathWithSlashBreaks(savedPath, document));
    banner.classList.remove('hidden');
  }

  private async openLooseSavePicker(opts: {
    sourcePath: string;
    suggestedFilename: string;
    title: string;
  }): Promise<void> {
    dismissKitTooltips(document);
    this.looseSaveSourcePath = opts.sourcePath;
    if (!this.looseSavePicker) {
      this.mountLooseSavePicker();
    }
    this.looseSavePicker?.setWorkspaceBound(isWorkspaceBound());
    await this.looseSavePicker?.open({
      mode: 'save',
      title: opts.title,
      defaultFileName: opts.suggestedFilename,
    });
  }

  private async handleDownloadTemplate(): Promise<void> {
    this.q('#drawer-ref-template')?.classList.add('hidden');
    await this.openLooseSavePicker({
      sourcePath: 'ref-template',
      suggestedFilename: 'character_reference_template.png',
      title: 'Save Template Under $HOME',
    });
  }

  private async handleImportRefFile(file: File): Promise<void> {
    if (this.isImportingRef) return;
    const ws = this.isBoundWorkspace() ? this.getSpriteWorkspace() : '';
    const scratchSessionId = this.activeScratchSessionId();
    this.isImportingRef = true;
    try {
      const imported = await uploadSpriteImportFile({
        file,
        kind: 'image',
        workspace: ws || undefined,
        scratchSessionId,
        characterName: this.characterName,
      });
      this.sourceRefPath = imported.path;
      await this.setReferenceImage(imported.path, imported.url);
      await this.maybePersistOnAssetMutation();
      this.syncUI();
      StudioNotifier.success(`Imported ${imported.filename}`, 2200);
    } catch (err: any) {
      StudioNotifier.error('Failed to import reference image', err?.message || String(err));
    } finally {
      this.isImportingRef = false;
    }
  }

  private async setReferenceImage(pngPath: string, imageUrl: string): Promise<void> {
    if (pngPath !== this.refPath) {
      this.anchorPosePath = '';
    }
    this.refPath = pngPath;
    const blobUrl = await fetchSpriteImageBlobUrl(imageUrl);
    this.revokeRefBlob();
    this.refBlobUrl = blobUrl;

    const stageImg = this.q<HTMLImageElement>('#sprite-ref-stage-img');
    const compareImg = this.q<HTMLImageElement>('#sprite-compare-img');
    if (stageImg) stageImg.src = blobUrl;
    if (compareImg) compareImg.src = blobUrl;
    this.onStateChange?.();
  }

  private async handleGenerateRef(): Promise<void> {
    if (this.isGeneratingRef) return;
    const promptInput = this.q<HTMLInputElement>('#input-ref-prompt');
    const prompt = (promptInput?.value || '').trim();
    const hasSource = Boolean(this.sourceRefPath);
    if (!prompt && !hasSource) {
      StudioNotifier.info('Describe a character or import an image first.', 2200);
      promptInput?.focus();
      return;
    }
    if (this.ensureAppAIAuth) {
      const authorized = await this.ensureAppAIAuth(
        hasSource
          ? 'Normalizing an imported reference sheet requires App AI.'
          : 'Generating a character reference sheet requires App AI.'
      );
      if (!authorized) {
        return;
      }
    }
    this.isGeneratingRef = true;
    this.syncRefView();
    try {
      const res = await generateSpriteReference({
        workspace: this.isBoundWorkspace() ? this.getSpriteWorkspace() : undefined,
        scratchSessionId: this.activeScratchSessionId(),
        characterName: this.characterName,
        prompt,
        sourceImagePath: this.sourceRefPath || undefined,
        style: this.style,
      });
      this.characterName = res.characterName;
      const nameInput = this.q<HTMLInputElement>('#input-char-name');
      if (nameInput) nameInput.value = res.characterName;
      await this.setReferenceImage(res.refPath, res.imageUrl);
      await this.maybePersistOnAssetMutation();
      this.syncUI();
      StudioNotifier.success(`Reference ready (${res.width}x${res.height})`, 2200);
    } catch (err: any) {
      StudioNotifier.error('Reference generation failed', err?.message || String(err));
    } finally {
      this.isGeneratingRef = false;
      this.syncRefView();
    }
  }

  private async handleGenerateVideo(action: ActionEntry): Promise<void> {
    if (!action || action.generatingVideo) return;
    if (!this.refPath) {
      StudioNotifier.info('Add a Character Reference on the Ref tab first.', 2400);
      this.stageView = 'ref';
      this.syncUI();
      return;
    }
    if (this.ensureAppAIAuth) {
      const authorized = await this.ensureAppAIAuth(
        'Generating a motion animation clip requires App AI.'
      );
      if (!authorized) {
        return;
      }
    }

    action.generatingVideo = true;
    action.statusMessage = 'Generating video...';
    this.stageView = 'action';
    this.syncUI();

    try {
      const promptInput = this.q<HTMLInputElement>('#input-video-prompt');
      if (promptInput && this.activeActionName === action.name) {
        action.prompt = promptInput.value.trim() || defaultMetaForAction(action.name).defaultPrompt;
      }
      const res = await generateSpriteVideo({
        workspace: this.isBoundWorkspace() ? this.getSpriteWorkspace() : undefined,
        scratchSessionId: this.activeScratchSessionId(),
        characterName: this.characterName,
        action: action.name,
        refPath: this.refPath,
        anchorPosePath: this.anchorPosePath || undefined,
        prompt: action.prompt,
        style: this.style,
      });
      if (res.anchorPosePath) this.anchorPosePath = res.anchorPosePath;
      action.videoPath = res.videoPath;
      action.videoUrl = res.videoUrl;
      action.videoFilename = res.videoPath.split('/').pop() || `${action.name}.mp4`;
      action.chromaKey = res.chromaKey;
      action.statusMessage = '';
      this.actionLayer = 'video';
      this.motionPanelOpen = true;
      await this.ensureVideoLoaded(action, true);
      await this.maybePersistOnAssetMutation();
      StudioNotifier.success(`Video ready for ${action.name} (${res.durationSec}s)`, 2200);
    } catch (err: any) {
      action.statusMessage = '';
      StudioNotifier.error(`Video generation failed (${action.name})`, err?.message || String(err));
    } finally {
      action.generatingVideo = false;
      this.syncUI();
    }
  }

  private async handleImportVideoFile(action: ActionEntry, file: File): Promise<void> {
    if (!action || this.isImportingVideo) return;
    const ws = this.isBoundWorkspace() ? this.getSpriteWorkspace() : '';
    const scratchSessionId = this.activeScratchSessionId();
    this.isImportingVideo = true;
    try {
      const imported = await uploadSpriteImportFile({
        file,
        kind: 'video',
        workspace: ws || undefined,
        scratchSessionId,
        characterName: this.characterName,
        action: action.name,
      });
      action.videoPath = imported.path;
      action.videoUrl = imported.url;
      action.videoFilename = imported.filename;
      action.chromaKey = undefined;
      this.actionLayer = 'video';
      this.motionPanelOpen = true;
      await this.ensureVideoLoaded(action, true);
      await this.maybePersistOnAssetMutation();
      this.syncUI();
      StudioNotifier.success(`Imported ${imported.filename}`, 2200);
    } catch (err: any) {
      StudioNotifier.error('Failed to import video', err?.message || String(err));
    } finally {
      this.isImportingVideo = false;
    }
  }

  private async ensureVideoLoaded(action: ActionEntry, forceReload = false): Promise<void> {
    const player = this.q<HTMLVideoElement>('#sprite-video-player');
    if (!action.videoPath || !action.videoUrl || !player) return;
    const key = `${action.name}::${action.videoPath}`;
    if (!forceReload && this.loadedVideoKey === key && this.loadedVideoBlobUrl) {
      return;
    }
    const blobUrl = await fetchSpriteImageBlobUrl(action.videoUrl);
    this.revokeVideoBlob();
    this.loadedVideoBlobUrl = blobUrl;
    this.loadedVideoKey = key;
    player.src = blobUrl;
    void player.play().catch(() => {});
  }

  private async handleExtractAction(action: ActionEntry): Promise<void> {
    if (!action || action.extracting) return;
    if (!action.videoPath) {
      StudioNotifier.info('Generate or import a motion video first.', 2200);
      return;
    }

    action.extracting = true;
    this.stageView = 'action';
    this.syncUI();

    try {
      const res = await extractSpriteAction({
        workspace: this.isBoundWorkspace() ? this.getSpriteWorkspace() : undefined,
        scratchSessionId: this.activeScratchSessionId(),
        characterName: this.characterName,
        action: action.name,
        videoPath: action.videoPath,
        frames: action.framesCount,
        style: this.style,
        chromaKey: action.chromaKey,
        durationMs: Math.round(1000 / Math.max(4, action.fps)),
      });
      action.chromaPngPath = res.chromaPngPath;
      action.chromaImageUrl = res.chromaImageUrl;
      action.chromaKey = res.chromaKey;
      action.chromaCols = res.cols;
      action.chromaRows = res.rows;
      action.framesCount = res.sprite.frames.length;
      action.sprite = res.sprite;
      action.gaitQc = res.gait_qc;
      action.excludedFrames.clear();
      this.actionLayer = 'sprite';
      this.motionPanelOpen = false; // Auto-collapse to maximize live canvas

      if (this.activeActionName === action.name && this.stageView === 'action') {
        await this.ensureChromaLoaded(action, true);
        await this.ensurePreviewLoaded(res.sprite, true);
      }
      this.onStateChange?.();
      StudioNotifier.success(`Extracted ${res.sprite.frames.length}f for ${action.name}`, 2200);
      if (this.atlasPngPath) {
        await this.handlePackAtlas(true);
      }
      await this.maybePersistOnAssetMutation();
    } catch (err: any) {
      StudioNotifier.error(`Extraction failed (${action.name})`, err?.message || String(err));
    } finally {
      action.extracting = false;
      this.syncUI();
    }
  }

  private async handleApplyMaskEdit(): Promise<void> {
    if (this.isApplyingMask) return;
    const active = this.getActiveAction();
    if (!active?.chromaPngPath || !active.sprite) return;
    if (!this.hasMaskStrokes) {
      StudioNotifier.info('Paint over the region to fix first.', 2000);
      return;
    }
    const promptInput = this.q<HTMLInputElement>('#input-mask-prompt');
    const prompt = (promptInput?.value || '').trim();
    if (!prompt) {
      StudioNotifier.info('Describe what to fix in the painted area.', 2000);
      promptInput?.focus();
      return;
    }

    if (this.ensureAppAIAuth) {
      const authorized = await this.ensureAppAIAuth(
        'Fixing masked sprite regions requires App AI.'
      );
      if (!authorized) {
        return;
      }
    }

    this.isApplyingMask = true;
    const applyBtn = this.q<HTMLButtonElement>('#btn-mask-apply');
    if (applyBtn) {
      applyBtn.disabled = true;
      applyBtn.innerHTML = `${ICONS.spinner}<span>Fixing...</span>`;
    }
    try {
      const updated = await maskEditSpriteFrame({
        workspace: this.isBoundWorkspace() ? this.getSpriteWorkspace() : undefined,
        scratchSessionId: this.activeScratchSessionId(),
        characterName: this.characterName,
        action: active.name,
        chromaPngPath: active.chromaPngPath,
        outPngPath: active.sprite.pngPath,
        cols: active.chromaCols || active.sprite.cols || active.framesCount,
        rows: active.chromaRows || 1,
        chromaKey: active.chromaKey,
        style: this.style,
        durationMs: Math.round(1000 / Math.max(4, active.fps)),
        frameIndex: this.selectedFrameIndex,
        maskPngBase64: this.exportBinaryMaskBase64(),
        prompt,
        refPath: this.refPath || undefined,
      });
      active.chromaPngPath = updated.chromaPngPath;
      active.chromaImageUrl = updated.chromaImageUrl;
      active.chromaKey = updated.chromaKey;
      active.sprite = updated.sprite;
      active.gaitQc = updated.gait_qc;
      this.clearMask();
      this.setMaskMode(false);
      await this.ensureChromaLoaded(active, true);
      await this.ensurePreviewLoaded(updated.sprite, true);
      if (this.atlasPngPath) {
        await this.handlePackAtlas(true);
      }
      await this.maybePersistOnAssetMutation();
      StudioNotifier.success(`Updated frame #${this.selectedFrameIndex + 1}`, 2200);
    } catch (err: any) {
      StudioNotifier.error('Mask AI fix failed', err?.message || String(err));
    } finally {
      this.isApplyingMask = false;
      if (applyBtn) {
        applyBtn.disabled = false;
        applyBtn.innerHTML = `${ICONS.wand}<span>Apply</span>`;
      }
    }
  }

  private async handleRunPixelProcess(action: ActionEntry): Promise<void> {
    if (!action || this.isProcessingPixel) return;
    const srcPath = action.chromaPngPath || action.sprite?.pngPath || '';
    if (!srcPath) return;

    this.isProcessingPixel = true;
    this.syncCanvasView();
    try {
      const slotCols = action.chromaCols || action.sprite?.cols || action.framesCount || 1;
      const slotRows = action.chromaRows || action.sprite?.rows || 1;
      const res = await runPixelProcess({
        workspace: this.isBoundWorkspace() ? this.getSpriteWorkspace() : undefined,
        scratchSessionId: this.activeScratchSessionId(),
        characterName: this.characterName,
        action: action.name,
        filePath: srcPath,
        outPngPath: action.sprite?.pngPath || undefined,
        slotCols,
        slotRows,
        targetCellW: action.sprite?.frameWidth || 64,
        targetCellH: action.sprite?.frameHeight || 64,
        chromaKey: action.chromaPngPath ? action.chromaKey || 'auto' : 'none',
        rgb333: this.pixelRgb333,
        dither: this.pixelDither,
        durationMs: Math.round(1000 / Math.max(4, action.fps)),
        stabilize: this.pixelStabilize,
      });
      action.sprite = res.sprite;
      action.gaitQc = res.gait_qc;
      this.actionLayer = 'sprite';
      if (this.activeActionName === action.name && this.stageView === 'action') {
        await this.ensurePreviewLoaded(res.sprite, true);
      }
      this.syncUI();
      this.onStateChange?.();
      await this.maybePersistOnAssetMutation();
      StudioNotifier.success(
        `Processed ${action.name} (${res.result.width}x${res.result.height}, ${res.result.qa.uniqueColors} colors)`,
        2600
      );
    } catch (err: any) {
      StudioNotifier.error(`Pixel process failed (${action.name})`, err?.message || String(err));
    } finally {
      this.isProcessingPixel = false;
      this.syncCanvasView();
    }
  }

  private async handlePackAtlas(silent: boolean): Promise<void> {
    if (this.isPackingAtlas) return;
    const ready = this.actions.filter((a) => Boolean(a.sprite && a.chromaPngPath));
    if (ready.length === 0) {
      if (!silent) StudioNotifier.info('Extract at least one action first.', 2200);
      return;
    }

    this.isPackingAtlas = true;
    this.syncCanvasView();
    try {
      const specs: SpritePackActionSpec[] = ready.map((a) => ({
        path: a.chromaPngPath!,
        cols: a.chromaCols || a.sprite!.cols || a.framesCount,
        rows: a.chromaRows || 1,
        chromaKey: a.chromaKey || '#FF00FF',
        tag: a.name,
        durationMs: Math.round(1000 / Math.max(4, a.fps)),
        loop: 'forward',
        excludedFrames: a.excludedFrames.size > 0 ? Array.from(a.excludedFrames) : undefined,
      }));
      const packed = await packSpriteMasterAtlas({
        workspace: this.isBoundWorkspace() ? this.getSpriteWorkspace() : undefined,
        scratchSessionId: this.activeScratchSessionId(),
        characterName: this.characterName,
        style: this.style,
        actions: specs,
      });
      this.atlasPngPath = packed.atlasPngPath;
      this.atlasJsonPath = packed.atlasJsonPath;
      this.atlasSprite = packed.sprite;
      this.atlasGaitQc = packed.gait_qc || null;
      this.atlasActiveTag = packed.sprite.tags[0]?.name ?? null;
      if (!silent) {
        this.stageView = 'master';
        await this.ensurePreviewLoaded(packed.sprite, true);
        StudioNotifier.success(`Packed master sheet (${packed.sprite.frames.length}f)`, 2400);
      }
      await this.maybePersistOnAssetMutation();
      this.onStateChange?.();
    } catch (err: any) {
      if (!silent) StudioNotifier.error('Master pack failed', err?.message || String(err));
    } finally {
      this.isPackingAtlas = false;
      this.syncUI();
    }
  }

  /**
   * 1-click checkout export directly into <checkout>/assets/sprites/<character>/ (zero osascript lag).
   */
  private async handleExport(format: SpriteExportFormat): Promise<void> {
    if (this.exportingFormat) return;
    if (!this.isBoundWorkspace()) {
      StudioNotifier.info(
        'Bind a workspace in the top bar to export directly into assets/sprites/, or use Save Copy under $HOME.',
        2800
      );
      return;
    }
    const ws = this.getSpriteWorkspace();
    const targetPng = this.atlasPngPath || this.getActiveAction()?.sprite?.pngPath || '';
    if (!targetPng) {
      StudioNotifier.info('Pack a master sheet or extract an action first.', 2200);
      return;
    }

    const ext = format === 'png-json' ? 'png' : format;
    const slug = (this.characterName || 'hero').trim().toLowerCase().replace(/[^a-z0-9_-]+/g, '_') || 'hero';
    const outPath = `${ws.replace(/\/+$/, '')}/assets/sprites/${slug}/${slug}.${ext}`;

    this.exportingFormat = format;
    this.syncCanvasView();
    try {
      const res = await exportSpriteFile({
        workspace: ws,
        characterName: slug,
        spritePngPath: targetPng,
        format,
        outPath,
      });
      const extra = format === 'png-json' && res.jsonPath ? ' + JSON' : '';
      StudioNotifier.success(`Exported assets/sprites/${slug}/${res.filename}${extra}`, 2800);
    } catch (err: any) {
      StudioNotifier.error(`Export ${format} failed`, err?.message || String(err));
    } finally {
      this.exportingFormat = null;
      this.syncCanvasView();
    }
  }

  private exportBinaryMaskBase64(): string {
    const whiteMask = document.createElement('canvas');
    whiteMask.width = this.maskCanvas.width;
    whiteMask.height = this.maskCanvas.height;
    const wctx = whiteMask.getContext('2d');
    if (!wctx) return '';
    wctx.drawImage(this.maskCanvas, 0, 0);
    wctx.globalCompositeOperation = 'source-in';
    wctx.fillStyle = '#ffffff';
    wctx.fillRect(0, 0, whiteMask.width, whiteMask.height);

    const out = document.createElement('canvas');
    out.width = this.maskCanvas.width;
    out.height = this.maskCanvas.height;
    const ctx = out.getContext('2d');
    if (!ctx) return '';
    ctx.fillStyle = '#000000';
    ctx.fillRect(0, 0, out.width, out.height);
    ctx.drawImage(whiteMask, 0, 0);
    return out.toDataURL('image/png');
  }

  private async ensureChromaLoaded(action: ActionEntry, forceReload = false): Promise<void> {
    if (!action.chromaPngPath || !action.chromaImageUrl) return;
    const key = `${action.chromaPngPath}::${action.chromaCols}x${action.chromaRows}`;
    if (!forceReload && this.loadedChromaKey === key && this.loadedChromaImg) return;
    const blobUrl = await fetchSpriteImageBlobUrl(action.chromaImageUrl);
    const img = await new Promise<HTMLImageElement>((resolve, reject) => {
      const el = new Image();
      el.onload = () => resolve(el);
      el.onerror = () => reject(new Error(`Failed to decode chroma sheet ${action.name}`));
      el.src = blobUrl;
    });
    this.revokeChromaBlob();
    this.loadedChromaBlobUrl = blobUrl;
    this.loadedChromaImg = img;
    this.loadedChromaKey = key;
  }

  private async ensurePreviewLoaded(sprite: SpriteSheetData, forceReload = false): Promise<void> {
    const key = `${sprite.pngPath}::${sprite.sheetWidth}x${sprite.sheetHeight}`;
    if (!forceReload && this.loadedPngKey === key && this.loadedImg) return;
    const blobUrl = await fetchSpriteImageBlobUrl(sprite.imageUrl);
    const img = await new Promise<HTMLImageElement>((resolve, reject) => {
      const el = new Image();
      el.onload = () => resolve(el);
      el.onerror = () => reject(new Error(`Failed to decode ${sprite.name}`));
      el.src = blobUrl;
    });
    this.revokePreviewBlob();
    this.loadedBlobUrl = blobUrl;
    this.loadedImg = img;
    this.loadedPngKey = key;

    this.seqIndex = 0;
    const seq = this.getActiveSequence();
    this.selectedFrameIndex = seq[0] ?? 0;
    this.elapsedInFrameMs = 0;
    this.renderFilmstrip();
    this.drawPreview();
  }

  private setMaskMode(enabled: boolean): void {
    const active = this.getActiveAction();
    if (enabled && (this.stageView !== 'action' || !active?.chromaPngPath)) {
      return;
    }
    this.maskMode = enabled;
    const bar = this.q('#sprite-mask-bar');
    const canvas = this.q<HTMLCanvasElement>('#sprite-preview-canvas');
    const surface = this.q('#sprite-preview-surface');
    bar?.classList.toggle('hidden', !enabled);
    canvas?.classList.toggle('mask-brush-cursor', enabled);
    surface?.classList.toggle('is-annotating', enabled);
    if (enabled) {
      this.actionLayer = 'chroma';
      this.isPlaying = false;
      this.syncPlaybackButton();
      this.clearMask();
      if (active?.chromaImageUrl) {
        void this.ensureChromaLoaded(active, false).then(() => this.drawPreview());
      }
    }
    this.syncToolbarUI();
    this.drawPreview();
  }

  private selectChromaCellAtEvent(e: PointerEvent, canvas: HTMLCanvasElement): void {
    const rect = canvas.getBoundingClientRect();
    const cx = e.clientX - rect.left;
    const cy = e.clientY - rect.top;
    const { dx, dy, drawW, drawH, cols, rows } = this.lastChromaSheetRect;
    if (drawW <= 0 || drawH <= 0) return;
    const u = (cx - dx) / drawW;
    const v = (cy - dy) / drawH;
    if (u < 0 || u >= 1 || v < 0 || v >= 1) return;
    const col = Math.min(cols - 1, Math.max(0, Math.floor(u * cols)));
    const row = Math.min(rows - 1, Math.max(0, Math.floor(v * rows)));
    const idx = row * cols + col;
    const sprite = this.getCurrentSpriteData();
    if (!sprite || idx >= sprite.frames.length) return;
    this.isPlaying = false;
    this.selectedFrameIndex = idx;
    const seq = this.getActiveSequence();
    const pos = seq.indexOf(idx);
    if (pos >= 0) this.seqIndex = pos;
    this.syncPlaybackButton();
    this.updateFilmstripSelection();
    this.updateReadout();
    this.drawPreview();
  }

  private clearMask(): void {
    const ctx = this.maskCanvas.getContext('2d');
    if (ctx) ctx.clearRect(0, 0, this.maskCanvas.width, this.maskCanvas.height);
    this.hasMaskStrokes = false;
  }

  private paintMaskAtEvent(e: PointerEvent, canvas: HTMLCanvasElement): void {
    const rect = canvas.getBoundingClientRect();
    const cx = e.clientX - rect.left;
    const cy = e.clientY - rect.top;
    const { dx, dy, drawW, drawH, frameW, frameH } = this.lastDrawRect;
    if (drawW <= 0 || drawH <= 0) return;

    const u = (cx - dx) / drawW;
    const v = (cy - dy) / drawH;
    if (u < 0 || u > 1 || v < 0 || v > 1) return;

    if (this.maskCanvas.width !== frameW || this.maskCanvas.height !== frameH) {
      this.maskCanvas.width = Math.max(32, frameW);
      this.maskCanvas.height = Math.max(32, frameH);
    }

    const mx = u * this.maskCanvas.width;
    const my = v * this.maskCanvas.height;
    const radius = Math.max(8, Math.round(Math.min(this.maskCanvas.width, this.maskCanvas.height) * 0.08));

    const mctx = this.maskCanvas.getContext('2d');
    if (!mctx) return;
    mctx.fillStyle = '#ef4444';
    mctx.beginPath();
    mctx.arc(mx, my, radius, 0, Math.PI * 2);
    mctx.fill();
    this.hasMaskStrokes = true;
    this.drawPreview();
  }

  private getActiveTagSpec(): SpriteTagSpec | null {
    const sprite = this.getCurrentSpriteData();
    if (!sprite) return null;
    if (this.stageView === 'master' && this.atlasActiveTag) {
      return sprite.tags.find((t) => t.name === this.atlasActiveTag) || null;
    }
    return null;
  }

  private getActiveSequence(): number[] {
    const sprite = this.getCurrentSpriteData();
    if (!sprite) return [];
    const excluded = this.stageView === 'master' ? undefined : this.getActiveAction()?.excludedFrames;
    return buildPlaybackSequence(sprite.frames.length, this.getActiveTagSpec(), excluded);
  }

  private getEffectiveFrameDurationMs(frameIdx: number): number {
    const sprite = this.getCurrentSpriteData();
    if (!sprite) return 100;
    if (this.stageView === 'action') {
      const active = this.getActiveAction();
      if (active) return Math.max(16, Math.round(1000 / Math.max(4, active.fps)));
    }
    return Math.max(16, sprite.frames[frameIdx]?.durationMs || 100);
  }

  private stepFrame(delta: number): void {
    const seq = this.getActiveSequence();
    if (seq.length === 0) return;
    this.isPlaying = false;
    this.elapsedInFrameMs = 0;
    this.seqIndex = (this.seqIndex + delta + seq.length) % seq.length;
    this.selectedFrameIndex = seq[this.seqIndex];
    this.syncPlaybackButton();
    this.updateFilmstripSelection();
    this.updateReadout();
    this.drawPreview();
  }

  private syncUI(): void {
    this.syncToolbarUI();
    this.renderActionPills();
    this.syncSurfaceUI();
    this.syncRefView();
    this.syncCanvasView();
    this.syncPlaybackButton();
    this.updateReadout();
  }

  private syncSurfaceUI(): void {
    this.q('#sprite-preview-surface')?.setAttribute('data-surface', this.previewBackdrop);
    this.q('#sprite-ref-frame')?.setAttribute('data-surface', this.previewBackdrop);
    this.rootEl.querySelectorAll<HTMLButtonElement>('[data-preview-bg]').forEach((b) =>
      b.setAttribute('aria-pressed', String(b.dataset.previewBg === this.previewBackdrop))
    );
  }

  private syncToolbarUI(): void {
    const charEl = this.q('#sprite-toolbar-char');
    const dot = this.q('#sprite-project-dot');
    const galleryBtn = this.q<HTMLButtonElement>('#btn-sprite-gallery');
    const saveBtn = this.q<HTMLButtonElement>('#btn-project-save');
    const compareBtn = this.q<HTMLButtonElement>('#btn-sprite-compare');
    const maskBtn = this.q<HTMLButtonElement>('#btn-sprite-mask');
    const guidesBtn = this.q<HTMLButtonElement>('#btn-sprite-guides');
    const onionBtn = this.q<HTMLButtonElement>('#btn-sprite-onion');
    const flipBtn = this.q<HTMLButtonElement>('#btn-sprite-flipx');

    if (charEl) charEl.textContent = this.characterName || 'hero';
    if (dot) {
      dot.className = this.isDirty
        ? 'sprite-pill-dot dirty'
        : this.projectPath
          ? 'sprite-pill-dot ready'
          : 'sprite-pill-dot';
    }
    galleryBtn?.setAttribute('aria-expanded', String(this.galleryOpen));
    this.toolbarEl?.querySelectorAll<HTMLButtonElement>('[data-sprite-style]').forEach((b) =>
      b.setAttribute('aria-pressed', String(b.dataset.spriteStyle === this.style))
    );

    const onCanvas = this.stageView !== 'ref' && Boolean(this.getCurrentSpriteData());
    const active = this.getActiveAction();
    const hasChroma = this.stageView === 'action' && Boolean(active?.chromaPngPath);
    const bound = this.isBoundWorkspace();
    const looseBtn = this.q<HTMLButtonElement>('#btn-save-loose-asset');

    if (saveBtn) {
      saveBtn.disabled = !bound || this.isSavingProject || this.isLoadingProject;
      saveBtn.setAttribute(
        'data-kit-tooltip',
        bound
          ? 'Save Project'
          : 'Bind a workspace in the top bar to save projects to a repository'
      );
    }
    if (looseBtn) {
      looseBtn.disabled = !this.getActiveExportableAsset() || this.isSavingLooseAsset;
    }
    if (compareBtn) {
      compareBtn.disabled = !onCanvas || !this.refBlobUrl;
      compareBtn.setAttribute('aria-pressed', String(this.compareRef && Boolean(this.refBlobUrl)));
    }
    if (maskBtn) {
      maskBtn.disabled = !hasChroma;
      maskBtn.setAttribute('aria-pressed', String(this.maskMode));
    }
    if (guidesBtn) {
      guidesBtn.disabled = !onCanvas;
      guidesBtn.setAttribute('aria-pressed', String(this.showGuides));
    }
    if (onionBtn) {
      onionBtn.disabled = !onCanvas;
      onionBtn.setAttribute('aria-pressed', String(this.onionSkin));
    }
    if (flipBtn) {
      flipBtn.disabled = !onCanvas;
      flipBtn.setAttribute('aria-pressed', String(this.flipX));
    }
  }

  private renderActionPills(): void {
    this.q('#btn-tab-ref')?.setAttribute('aria-selected', String(this.stageView === 'ref'));
    this.q('#btn-tab-master')?.setAttribute('aria-selected', String(this.stageView === 'master'));

    const container = this.q('#sprite-action-pills');
    if (!container) return;
    container.innerHTML = '';

    for (const act of this.actions) {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.role = 'tab';
      const isSelected = this.stageView === 'action' && act.name === this.activeActionName;
      btn.className = 'sprite-action-pill';
      btn.setAttribute('aria-selected', String(isSelected));
      const dotCls = act.sprite
        ? 'sprite-pill-dot ready'
        : act.videoPath
          ? 'sprite-pill-dot has-video'
          : 'sprite-pill-dot';
      const busy = act.generatingVideo || act.extracting;
      btn.innerHTML = busy
        ? `${ICONS.spinner}<span>${this.escapeHtml(act.name)}</span>`
        : `<span class="${dotCls}"></span><span>${this.escapeHtml(act.name)}</span>`;
      btn.addEventListener('click', () => {
        this.stageView = 'action';
        this.activeActionName = act.name;
        this.motionPanelOpen = !act.sprite;
        this.actionLayer = act.sprite ? 'sprite' : act.videoPath ? 'video' : 'sprite';
        this.setMaskMode(false);
        this.syncUI();
        btn.scrollIntoView({ block: 'nearest', inline: 'nearest' });
        if (act.videoPath && act.videoUrl) void this.ensureVideoLoaded(act, false);
        if (act.sprite) void this.ensurePreviewLoaded(act.sprite, false);
        if (act.chromaImageUrl) void this.ensureChromaLoaded(act, false);
      });
      container.appendChild(btn);
    }

    const addBtn = document.createElement('button');
    addBtn.type = 'button';
    addBtn.id = 'btn-add-action-plus';
    addBtn.className = 'sprite-action-pill sprite-add-pill';
    addBtn.setAttribute('data-kit-tooltip', 'Add action');
    addBtn.setAttribute('data-kit-tooltip-placement', 'bottom');
    addBtn.setAttribute('aria-label', 'Add action');
    const customBarOpen = Boolean(this.q('#custom-action-bar') && !this.q('#custom-action-bar')?.classList.contains('hidden'));
    addBtn.setAttribute('aria-expanded', String(customBarOpen));
    addBtn.innerHTML = ICONS.plus;
    addBtn.addEventListener('click', () => {
      const bar = this.q('#custom-action-bar');
      if (!bar) return;
      const hidden = bar.classList.toggle('hidden');
      addBtn.setAttribute('aria-expanded', String(!hidden));
      if (!hidden) this.q<HTMLInputElement>('#input-custom-action-name')?.focus();
    });
    container.appendChild(addBtn);
  }

  private syncRefView(): void {
    const refView = this.q('#sprite-view-ref');
    const canvasView = this.q('#sprite-view-canvas');
    refView?.classList.toggle('hidden', this.stageView !== 'ref');
    canvasView?.classList.toggle('hidden', this.stageView === 'ref');

    const imgEl = this.q<HTMLImageElement>('#sprite-ref-stage-img');
    const emptyEl = this.q('#sprite-ref-empty');
    const refTopBar = this.q('#sprite-ref-floating-top');
    const hasRef = Boolean(this.refBlobUrl);
    imgEl?.classList.toggle('hidden', !hasRef);
    emptyEl?.classList.toggle('hidden', hasRef);
    refTopBar?.classList.toggle('hidden', !hasRef);

    const hasSource = Boolean(this.sourceRefPath);
    const promptInput = this.q<HTMLInputElement>('#input-ref-prompt');
    if (promptInput) {
      promptInput.placeholder = hasSource
        ? 'Normalize imported art (e.g. chibi proportions)...'
        : 'Describe character to generate a turnaround sheet...';
    }
    const genBtn = this.q<HTMLButtonElement>('#btn-gen-ref');
    const genLabel = this.q('#btn-gen-ref-label');
    if (genBtn) {
      genBtn.disabled = this.isGeneratingRef;
      genBtn.setAttribute(
        'data-kit-tooltip',
        hasSource
          ? 'Normalize imported image into 4-view template'
          : 'Generate 4-view reference sheet'
      );
      if (this.isGeneratingRef) {
        genBtn.innerHTML = `${ICONS.spinner}<span>${hasSource ? 'Normalizing...' : 'Generating...'}</span>`;
      } else {
        genBtn.innerHTML = `${ICONS.wand}<span id="btn-gen-ref-label">${hasSource ? 'Normalize' : 'Generate'}</span>`;
      }
    } else if (genLabel) {
      genLabel.textContent = hasSource ? 'Normalize' : 'Generate';
    }
  }

  private syncCanvasView(): void {
    if (this.stageView === 'ref') return;

    const isMaster = this.stageView === 'master';
    const active = this.getActiveAction();
    const sprite = this.getCurrentSpriteData();
    const hasVideo = !isMaster && Boolean(active?.videoPath);
    const hasChroma = !isMaster && Boolean(active?.chromaPngPath);

    if (!hasChroma && this.actionLayer === 'chroma') this.actionLayer = 'sprite';
    if (!hasVideo && this.actionLayer === 'video') this.actionLayer = 'sprite';

    const showVideo = !isMaster && hasVideo && (this.actionLayer === 'video' || !sprite);
    const showCanvas = Boolean(sprite) && !showVideo;
    const showEmpty = !showCanvas && !showVideo;

    // Top floating overlay controls
    const layerSwitch = this.q('#sprite-layer-switch');
    layerSwitch?.classList.toggle('hidden', isMaster || (!hasChroma && !hasVideo));
    layerSwitch?.querySelectorAll<HTMLButtonElement>('[data-preview-layer]').forEach((b) => {
      const layer = b.dataset.previewLayer as ActionLayer;
      const available =
        layer === 'sprite' ? Boolean(sprite) : layer === 'chroma' ? hasChroma : hasVideo;
      b.classList.toggle('hidden', !available);
      b.setAttribute('aria-pressed', String(layer === (showVideo ? 'video' : this.actionLayer)));
    });

    const qcPill = this.q('#sprite-gait-qc-pill');
    const qc = isMaster ? this.atlasGaitQc : active?.gaitQc;
    const formattedQc = formatGaitQCPill(qc);
    if (qcPill) {
      if (!formattedQc || !showCanvas) {
        qcPill.classList.add('hidden');
      } else {
        qcPill.classList.remove('hidden');
        qcPill.classList.toggle('is-pass', formattedQc.passed);
        qcPill.classList.toggle('is-fail', !formattedQc.passed);
        qcPill.textContent = formattedQc.label;
        qcPill.setAttribute('data-kit-tooltip', formattedQc.tip);
      }
    }

    // Surface switch (visible inside the sprite artboard frame when inspecting sprites)
    this.q('#sprite-surface-switch')?.classList.toggle('hidden', !showCanvas);

    // Main stage elements
    this.q('#sprite-preview-canvas')?.classList.toggle('hidden', !showCanvas);
    this.q('#sprite-video-preview-wrap')?.classList.toggle('hidden', !showVideo);
    this.q('#sprite-action-empty')?.classList.toggle('hidden', !showEmpty);
    this.q('#sprite-empty-actions-row')?.classList.toggle('hidden', isMaster);
    this.q('#sprite-empty-master-row')?.classList.toggle('hidden', !isMaster);

    const emptyTitle = this.q('#sprite-empty-title');
    const emptyHint = this.q('#sprite-empty-hint');
    if (emptyTitle) {
      emptyTitle.textContent = isMaster
        ? 'Master Sprite Sheet'
        : `Add ${active?.name || 'Action'} Motion`;
    }
    if (emptyHint) {
      emptyHint.textContent = isMaster
        ? 'Pack extracted actions into one sprite atlas for your game.'
        : 'Generate a motion clip or drop a video here.';
    }

    const comparePane = this.q('#sprite-compare-pane');
    const wrap = this.q('#sprite-canvas-wrap');
    const showCompare = showCanvas && this.compareRef && Boolean(this.refBlobUrl);
    comparePane?.classList.toggle('hidden', !showCompare);
    wrap?.classList.toggle('is-comparing', showCompare);

    // Playback row & filmstrip
    this.q('#sprite-playback-row')?.classList.toggle('hidden', !showCanvas);
    this.q('#sprite-filmstrip')?.classList.toggle('hidden', !showCanvas);

    // Motion / Pixel / Master bottom drawers
    const toggleMotionBtn = this.q<HTMLButtonElement>('#btn-toggle-motion-panel');
    const togglePixelBtn = this.q<HTMLButtonElement>('#btn-toggle-pixel-panel');
    toggleMotionBtn?.classList.toggle('hidden', isMaster);
    toggleMotionBtn?.setAttribute('aria-pressed', String(this.motionPanelOpen));

    const showPixelToggle = !isMaster && this.style === 'pixel-art';
    togglePixelBtn?.classList.toggle('hidden', !showPixelToggle);
    togglePixelBtn?.setAttribute('aria-pressed', String(this.pixelPanelOpen));

    const showMotionPanel = !isMaster && (this.motionPanelOpen || !sprite);
    this.q('#sprite-motion-panel')?.classList.toggle('hidden', !showMotionPanel);
    this.q('#sprite-pixel-panel')?.classList.toggle('hidden', !showPixelToggle || !this.pixelPanelOpen);
    this.q('#sprite-master-bar')?.classList.toggle('hidden', !isMaster);

    // Action motion bar inputs & button states
    if (!isMaster && active) {
      const promptInput = this.q<HTMLInputElement>('#input-video-prompt');
      if (promptInput) {
        promptInput.placeholder = defaultMetaForAction(active.name).defaultPrompt;
        if (promptInput.value !== active.prompt) promptInput.value = active.prompt;
      }
      const framesSelect = this.q<HTMLSelectElement>('#select-action-frames');
      if (framesSelect) framesSelect.value = String(active.framesCount);

      for (const sel of ['#btn-gen-video', '#btn-empty-gen-video']) {
        const b = this.q<HTMLButtonElement>(sel);
        if (!b) continue;
        b.disabled = active.generatingVideo || !this.refPath;
        b.setAttribute(
          'data-kit-tooltip',
          !this.refPath
            ? 'Add a Character Reference on the Ref tab first'
            : 'Generate 3s motion video with Gemini Omni 1.2'
        );
        if (sel === '#btn-gen-video') {
          b.innerHTML = active.generatingVideo
            ? `${ICONS.spinner}<span>Generating...</span>`
            : `${ICONS.dvrClip}<span>Generate</span>`;
        }
      }

      const extractBtn = this.q<HTMLButtonElement>('#btn-extract-action');
      if (extractBtn) {
        extractBtn.disabled = !active.videoPath || active.extracting || active.generatingVideo;
        extractBtn.innerHTML = active.extracting
          ? `${ICONS.spinner}<span>Extracting...</span>`
          : `${ICONS.scissors}<span>Extract</span>`;
      }

      const pxBtn = this.q<HTMLButtonElement>('#btn-pixel-process');
      if (pxBtn) {
        pxBtn.disabled = this.isProcessingPixel || !(active.chromaPngPath || active.sprite?.pngPath);
        pxBtn.textContent = this.isProcessingPixel ? 'Processing...' : 'Process';
      }

      const maskApplyBtn = this.q<HTMLButtonElement>('#btn-mask-apply');
      if (maskApplyBtn && !this.isApplyingMask) {
        maskApplyBtn.disabled = false;
      }
    }

    // Master pack & export button states
    const readyCount = this.actions.filter((a) => Boolean(a.sprite && a.chromaPngPath)).length;
    for (const sel of ['#btn-pack-atlas', '#btn-empty-pack-master']) {
      const packBtn = this.q<HTMLButtonElement>(sel);
      if (!packBtn) continue;
      packBtn.disabled = readyCount === 0 || this.isPackingAtlas;
      packBtn.innerHTML = this.isPackingAtlas
        ? `${ICONS.spinner}<span>Packing...</span>`
        : `${ICONS.layers}<span>Pack Master</span>`;
    }
    const hasExportable = Boolean(this.atlasPngPath || active?.sprite?.pngPath);
    const bound = this.isBoundWorkspace();
    for (const sel of ['#btn-export-aseprite', '#btn-export-png-json', '#btn-export-gif']) {
      const b = this.q<HTMLButtonElement>(sel);
      if (b) {
        b.disabled = !bound || !hasExportable || this.exportingFormat !== null;
        b.setAttribute(
          'data-kit-tooltip',
          bound
            ? 'Export to assets/sprites/<character>/'
            : 'Bind a workspace in the top bar to export directly to assets/sprites/'
        );
      }
    }

    // Atlas tag pills & FPS slider
    const atlasTagsEl = this.q('#sprite-atlas-tags');
    if (atlasTagsEl) {
      atlasTagsEl.classList.toggle('hidden', !isMaster || !sprite || sprite.tags.length === 0);
      if (isMaster && sprite && sprite.tags.length > 0) {
        this.renderAtlasTagPills(atlasTagsEl, sprite.tags);
      }
    }

    if (showCanvas && sprite) {
      const fps = isMaster
        ? Math.max(4, Math.min(24, Math.round(1000 / Math.max(16, sprite.frames[0]?.durationMs || 100))))
        : active.fps;
      const slider = this.q<HTMLInputElement>('#slider-sprite-fps');
      const valEl = this.q('#sprite-fps-value');
      if (slider) slider.value = String(fps);
      if (valEl) valEl.textContent = `${fps} fps`;
      this.renderFilmstrip();
      requestAnimationFrame(() => this.drawPreview());
    }
  }

  private renderAtlasTagPills(container: HTMLElement, tags: SpriteTagSpec[]): void {
    container.innerHTML = '';
    for (const t of tags) {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'sprite-tag-pill';
      btn.setAttribute('aria-pressed', String(this.atlasActiveTag === t.name));
      btn.textContent = `${t.name} (${t.to - t.from + 1}f)`;
      btn.addEventListener('click', () => {
        this.atlasActiveTag = t.name;
        this.seqIndex = 0;
        const seq = this.getActiveSequence();
        this.selectedFrameIndex = seq[0] ?? t.from;
        this.renderAtlasTagPills(container, tags);
        this.updateFilmstripSelection();
        this.updateReadout();
        this.drawPreview();
      });
      container.appendChild(btn);
    }
  }

  private renderFilmstrip(): void {
    const strip = this.q('#sprite-filmstrip');
    const sprite = this.getCurrentSpriteData();
    if (!strip || !sprite || !this.loadedImg) return;

    strip.innerHTML = '';
    const isMaster = this.stageView === 'master';
    const active = this.getActiveAction();
    const activeTag = this.getActiveTagSpec();

    for (let i = 0; i < sprite.frames.length; i++) {
      const fr = sprite.frames[i];
      const excluded = !isMaster && Boolean(active?.excludedFrames.has(i));
      const inTag = !activeTag || (i >= activeTag.from && i <= activeTag.to);

      const wrap = document.createElement('div');
      wrap.className = `sprite-thumb-wrap${excluded ? ' is-excluded' : ''}`;

      const btn = document.createElement('button');
      btn.type = 'button';
      btn.role = 'option';
      btn.className = `sprite-thumb-btn${i === this.selectedFrameIndex ? ' active' : ''}${!inTag ? ' outside-tag' : ''}`;
      btn.setAttribute('aria-selected', String(i === this.selectedFrameIndex));
      btn.dataset.frameIdx = String(i);

      const cv = document.createElement('canvas');
      cv.width = 40;
      cv.height = 40;
      cv.className = 'sprite-thumb-canvas';
      const ctx = cv.getContext('2d');
      if (ctx) {
        const s = Math.min(36 / Math.max(1, fr.w), 36 / Math.max(1, fr.h));
        const dw = fr.w * s;
        const dh = fr.h * s;
        ctx.imageSmoothingEnabled = fr.w >= 96;
        ctx.drawImage(this.loadedImg, fr.x, fr.y, fr.w, fr.h, (40 - dw) / 2, (40 - dh) / 2, dw, dh);
      }

      const meta = document.createElement('span');
      meta.className = 'sprite-thumb-meta mono';
      meta.textContent = `${i + 1}`;
      btn.appendChild(cv);
      btn.appendChild(meta);
      btn.addEventListener('click', () => {
        this.isPlaying = false;
        this.selectedFrameIndex = i;
        const seq = this.getActiveSequence();
        const pos = seq.indexOf(i);
        if (pos >= 0) this.seqIndex = pos;
        this.syncPlaybackButton();
        this.updateFilmstripSelection();
        this.updateReadout();
        this.drawPreview();
      });
      wrap.appendChild(btn);

      if (!isMaster && active && sprite.frames.length > 1) {
        const dropBtn = document.createElement('button');
        dropBtn.type = 'button';
        dropBtn.className = 'sprite-thumb-drop';
        const dropLabel = excluded ? 'Restore frame' : 'Drop frame';
        dropBtn.setAttribute('data-kit-tooltip', dropLabel);
        dropBtn.setAttribute('data-kit-tooltip-placement', 'top');
        dropBtn.setAttribute('aria-label', `${dropLabel} ${i + 1}`);
        dropBtn.innerHTML = excluded ? ICONS.plus : ICONS.close;
        dropBtn.addEventListener('click', (e) => {
          e.stopPropagation();
          if (active.excludedFrames.has(i)) {
            active.excludedFrames.delete(i);
          } else if (sprite.frames.length - active.excludedFrames.size > 1) {
            active.excludedFrames.add(i);
          }
          const seq = this.getActiveSequence();
          if (!seq.includes(this.selectedFrameIndex) && seq.length > 0) {
            this.seqIndex = 0;
            this.selectedFrameIndex = seq[0];
          }
          this.markDirty();
          this.renderFilmstrip();
          this.updateReadout();
          this.drawPreview();
        });
        wrap.appendChild(dropBtn);
      }

      strip.appendChild(wrap);
    }
  }

  private updateFilmstripSelection(): void {
    this.rootEl.querySelectorAll<HTMLButtonElement>('.sprite-thumb-btn').forEach((btn) => {
      const idx = Number.parseInt(btn.dataset.frameIdx || '-1', 10);
      const selected = idx === this.selectedFrameIndex;
      btn.classList.toggle('active', selected);
      btn.setAttribute('aria-selected', String(selected));
    });
  }

  private syncPlaybackButton(): void {
    const btn = this.q<HTMLButtonElement>('#btn-sprite-play');
    if (!btn) return;
    btn.innerHTML = this.isPlaying ? ICONS.pause : ICONS.play;
    btn.setAttribute('data-kit-tooltip', this.isPlaying ? 'Pause' : 'Play');
  }

  private updateReadout(): void {
    const el = this.q('#sprite-stage-readout');
    const sprite = this.getCurrentSpriteData();
    if (!el) return;
    if (!sprite || this.actionLayer === 'video') {
      el.classList.add('hidden');
      return;
    }
    el.classList.remove('hidden');
    const fps =
      this.stageView === 'master'
        ? Math.max(4, Math.min(24, Math.round(1000 / Math.max(16, sprite.frames[0]?.durationMs || 100))))
        : this.getActiveAction().fps;
    el.textContent = `${this.selectedFrameIndex + 1}/${sprite.frames.length} · ${fps} fps`;
  }

  private startLoop(): void {
    if (this.rafId !== null) return;
    this.lastTickMs = performance.now();
    const tick = (now: number) => {
      const dt = Math.min(250, Math.max(0, now - this.lastTickMs));
      this.lastTickMs = now;
      if (this.stageView !== 'ref' && this.isPlaying && !this.maskMode && this.actionLayer === 'sprite') {
        const seq = this.getActiveSequence();
        if (seq.length > 1) {
          this.elapsedInFrameMs += dt;
          const dur = this.getEffectiveFrameDurationMs(this.selectedFrameIndex);
          if (this.elapsedInFrameMs >= dur) {
            this.elapsedInFrameMs %= dur;
            this.seqIndex = (this.seqIndex + 1) % seq.length;
            this.selectedFrameIndex = seq[this.seqIndex];
            this.updateFilmstripSelection();
            this.updateReadout();
            this.drawPreview();
          }
        }
      }
      this.rafId = requestAnimationFrame(tick);
    };
    this.rafId = requestAnimationFrame(tick);
  }

  private stopLoop(): void {
    if (this.rafId !== null) {
      cancelAnimationFrame(this.rafId);
      this.rafId = null;
    }
  }

  private isEffectiveSurfaceDark(): boolean {
    if (this.previewBackdrop === 'dark') return true;
    if (this.previewBackdrop === 'light') return false;
    return document.documentElement.getAttribute('data-theme') === 'dark';
  }

  private drawPreview(): void {
    const canvas = this.q<HTMLCanvasElement>('#sprite-preview-canvas');
    const sprite = this.getCurrentSpriteData();
    if (!canvas || !sprite || !this.loadedImg || sprite.frames.length === 0) return;

    const cssW = Math.max(200, Math.floor(canvas.clientWidth || canvas.parentElement?.clientWidth || 340));
    const cssH = Math.max(160, Math.floor(canvas.clientHeight || canvas.parentElement?.clientHeight || 240));
    const dpr = Math.min(2, window.devicePixelRatio || 1);

    const targetW = Math.round(cssW * dpr);
    const targetH = Math.round(cssH * dpr);
    if (canvas.width !== targetW || canvas.height !== targetH) {
      canvas.width = targetW;
      canvas.height = targetH;
    }

    const ctx = canvas.getContext('2d');
    if (!ctx) return;

    // Leave canvas background transparent so the theme-matched CSS artboard surface
    // (.sprite-preview-surface[data-surface="auto|light|dark|checker"]) shows through cleanly.
    ctx.save();
    ctx.scale(dpr, dpr);
    ctx.clearRect(0, 0, cssW, cssH);

    const active = this.getActiveAction();
    const isMaster = this.stageView === 'master';

    // 1. Mask-Fix frame brush view
    if (this.maskMode && !isMaster && active?.chromaPngPath && this.loadedChromaImg) {
      const cols = Math.max(1, active.chromaCols || sprite.cols || 1);
      const rows = Math.max(1, active.chromaRows || 1);
      const cw = Math.max(1, Math.floor(this.loadedChromaImg.naturalWidth / cols));
      const ch = Math.max(1, Math.floor(this.loadedChromaImg.naturalHeight / rows));
      const colIdx = this.selectedFrameIndex % cols;
      const rowIdx = Math.floor(this.selectedFrameIndex / cols);
      const scale = Math.min((cssW - 20) / cw, (cssH - 20) / ch);
      const drawW = cw * scale;
      const drawH = ch * scale;
      const dx = Math.floor((cssW - drawW) / 2);
      const dy = Math.floor((cssH - drawH) / 2);
      this.lastDrawRect = { dx, dy, drawW, drawH, frameW: cw, frameH: ch };

      ctx.imageSmoothingEnabled = true;
      ctx.drawImage(this.loadedChromaImg, colIdx * cw, rowIdx * ch, cw, ch, dx, dy, drawW, drawH);

      if (this.hasMaskStrokes) {
        ctx.save();
        ctx.globalAlpha = 0.5;
        ctx.drawImage(this.maskCanvas, dx, dy, drawW, drawH);
        ctx.restore();
      }
      ctx.restore();
      return;
    }

    // 2. Full Layer 2 Chroma Sheet view
    if (this.actionLayer === 'chroma' && !isMaster && active?.chromaPngPath && this.loadedChromaImg) {
      const sw = Math.max(1, this.loadedChromaImg.naturalWidth);
      const sh = Math.max(1, this.loadedChromaImg.naturalHeight);
      const cols = Math.max(1, active.chromaCols || sprite.cols || 1);
      const rows = Math.max(1, active.chromaRows || 1);
      const scale = Math.min((cssW - 16) / sw, (cssH - 16) / sh);
      const drawW = sw * scale;
      const drawH = sh * scale;
      const dx = Math.floor((cssW - drawW) / 2);
      const dy = Math.floor((cssH - drawH) / 2);
      this.lastChromaSheetRect = { dx, dy, drawW, drawH, cols, rows };

      ctx.imageSmoothingEnabled = true;
      ctx.drawImage(this.loadedChromaImg, dx, dy, drawW, drawH);

      const cellW = drawW / cols;
      const cellH = drawH / rows;
      ctx.save();
      ctx.strokeStyle = 'rgba(255, 255, 255, 0.45)';
      ctx.lineWidth = 1;
      for (let c = 1; c < cols; c++) {
        const gx = Math.floor(dx + c * cellW) + 0.5;
        ctx.beginPath();
        ctx.moveTo(gx, dy);
        ctx.lineTo(gx, dy + drawH);
        ctx.stroke();
      }
      for (let r = 1; r < rows; r++) {
        const gy = Math.floor(dy + r * cellH) + 0.5;
        ctx.beginPath();
        ctx.moveTo(dx, gy);
        ctx.lineTo(dx + drawW, gy);
        ctx.stroke();
      }
      const actCol = this.selectedFrameIndex % cols;
      const actRow = Math.floor(this.selectedFrameIndex / cols);
      ctx.strokeStyle = '#3b82f6';
      ctx.lineWidth = 2;
      ctx.strokeRect(dx + actCol * cellW + 1, dy + actRow * cellH + 1, cellW - 2, cellH - 2);
      ctx.restore();
      ctx.restore();
      return;
    }

    // 3. Layer 3 transparent animated sprite view
    const fr = sprite.frames[this.selectedFrameIndex] || sprite.frames[0];
    if (!fr) {
      ctx.restore();
      return;
    }

    let scale = Math.min((cssW - 28) / Math.max(1, fr.w), (cssH - 28) / Math.max(1, fr.h));
    if (fr.w <= 64 && fr.h <= 64 && scale >= 1) {
      scale = Math.max(1, Math.floor(scale));
    }

    const drawW = fr.w * scale;
    const drawH = fr.h * scale;
    const dx = Math.floor((cssW - drawW) / 2);
    const dy = Math.floor((cssH - drawH) / 2);
    this.lastDrawRect = { dx, dy, drawW, drawH, frameW: fr.w, frameH: fr.h };

    ctx.imageSmoothingEnabled = fr.w >= 96 && scale <= 1.25;

    const drawFrame = (frame: SpriteFrameSpec, alpha: number) => {
      ctx.save();
      ctx.globalAlpha = alpha;
      if (this.flipX) {
        ctx.translate(dx + drawW, dy);
        ctx.scale(-1, 1);
        ctx.drawImage(this.loadedImg!, frame.x, frame.y, frame.w, frame.h, 0, 0, drawW, drawH);
      } else {
        ctx.drawImage(this.loadedImg!, frame.x, frame.y, frame.w, frame.h, dx, dy, drawW, drawH);
      }
      ctx.restore();
    };

    if (this.onionSkin) {
      const seq = this.getActiveSequence();
      if (seq.length > 1) {
        const prevSeqIdx = (this.seqIndex - 1 + seq.length) % seq.length;
        const prevFrame = sprite.frames[seq[prevSeqIdx]];
        if (prevFrame) drawFrame(prevFrame, 0.28);
      }
    }

    drawFrame(fr, 1);

    if (this.showGuides) {
      ctx.save();
      const cx = Math.floor(dx + drawW / 2) + 0.5;
      ctx.strokeStyle = this.isEffectiveSurfaceDark()
        ? 'rgba(199, 210, 254, 0.55)'
        : 'rgba(74, 53, 94, 0.42)';
      ctx.beginPath();
      ctx.moveTo(cx, dy);
      ctx.lineTo(cx, dy + drawH);
      ctx.stroke();

      const baseY = Math.floor(dy + drawH - 2 * scale) + 0.5;
      ctx.strokeStyle = 'rgba(220, 38, 38, 0.72)';
      ctx.beginPath();
      ctx.moveTo(dx, baseY);
      ctx.lineTo(dx + drawW, baseY);
      ctx.stroke();
      ctx.restore();
    }

    ctx.restore();
  }
}
