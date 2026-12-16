/**
 * Copyright 2026 Daniela Petruzalek
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

import {
  exportSpriteFile,
  extractSpriteAction,
  fetchRefTemplateBlobUrl,
  fetchSpriteImageBlobUrl,
  generateSpriteReference,
  generateSpriteVideo,
  getWorkspacePath,
  loadSpriteProject,
  loadSpriteSheet,
  maskEditSpriteFrame,
  packSpriteMasterAtlas,
  pickNativeFile,
  pickNativeSaveFile,
  runPixelProcess,
  saveSpriteProject,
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

type PreviewBackdrop = 'checker' | 'dark' | 'light' | 'green';

interface ActionEntry {
  name: string;
  prompt: string;
  framesCount: number;
  fps: number;
  // Step 2a: Video reference (Omni 1.2 generated or imported from disk)
  videoPath?: string;
  videoUrl?: string;
  videoFilename?: string;
  // Step 2b: Extracted Layer 2 chroma sheet + Layer 3 transparent animated sprite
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
 * Top-to-bottom 4-step Sprite Studio pipeline:
 * 1. Character Reference (template + Open Image dialog + NB3 generate)
 * 2. Actions (default empty idle + '+' to add; per-action 2a Video Reference -> 2b Extract & Preview)
 * 3. Generate Master Sheet
 * 4. Export Sprite (.aseprite, PNG + JSON, GIF)
 */
export class SpriteEditorView {
  private readonly rootEl: HTMLElement;
  private readonly onStateChange?: () => void;

  // Project persistence state (.spriteproj.json)
  private projectPath = '';
  private projectWorkspace = '';
  private projectFilename = '';
  private lastProjectDir = '';
  private lastMediaDir = '';
  private lastExportDir = '';
  private workspaceSpriteProjects: SpriteProjectListItem[] = [];
  private isDirty = false;
  private isSavingProject = false;
  private isLoadingProject = false;

  // Step 1: Character reference state
  private characterName = 'hero';
  private style: SpriteStylePreset = '2d-hd';
  private refPrompt = '';
  private sourceRefPath = '';
  private refPath = '';
  private anchorPosePath = '';
  private refBlobUrl: string | null = null;
  private templateBlobUrl: string | null = null;

  // Step 2: Actions state (starts with a single empty 'idle' action)
  private actions: ActionEntry[] = [this.createActionEntry('idle')];
  private activeActionName = 'idle';

  // Step 3: Master Sheet state
  private atlasPngPath = '';
  private atlasJsonPath = '';
  private atlasSprite: SpriteSheetData | null = null;
  private atlasGaitQc: GaitQCReport | null = null;
  private atlasActiveTag: string | null = null;
  private viewingAtlas = false;

  // Pixel Art toolkit state (visible when style === 'pixel-art')
  private pixelRgb333 = false;
  private pixelDither: PixelDitherMode = 'none';
  private pixelStabilize = true;
  private isProcessingPixel = false;

  // Active media blobs
  private loadedVideoBlobUrl: string | null = null;
  private loadedVideoKey = '';
  private loadedImg: HTMLImageElement | null = null;
  private loadedBlobUrl: string | null = null;
  private loadedPngKey = '';
  private loadedChromaImg: HTMLImageElement | null = null;
  private loadedChromaBlobUrl: string | null = null;
  private loadedChromaKey = '';

  // Preview controls
  private previewLayer: 'sprite' | 'chroma' = 'sprite';
  private previewBackdrop: PreviewBackdrop = 'checker';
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

  // Async flags
  private isGeneratingRef = false;
  private isImportingRef = false;
  private isImportingVideo = false;
  private isPackingAtlas = false;
  private isApplyingMask = false;
  private exportingFormat: SpriteExportFormat | null = null;
  private aiAuthConfigured = true;
  private aiAuthHint = '';

  private rafId: number | null = null;
  private lastTickMs = 0;
  private elapsedInFrameMs = 0;

  constructor(rootEl: HTMLElement, options?: { onStateChange?: () => void }) {
    this.rootEl = rootEl;
    this.onStateChange = options?.onStateChange;
    this.maskCanvas = document.createElement('canvas');
    this.maskCanvas.width = 256;
    this.maskCanvas.height = 256;
    this.renderShell();
    this.bindEvents();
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

  public setAiAuthStatus(configured: boolean, detail?: string): void {
    this.aiAuthConfigured = Boolean(configured);
    this.aiAuthHint =
      (detail || '').trim() ||
      'Configure Layer 1 credentials in Settings -> Open .env or run setup-ai.';
    this.syncReferenceControls();
    this.syncUI();
  }

  public async activate(): Promise<void> {
    this.startLoop();
    this.syncUI();
  }

  public deactivate(): void {
    this.stopLoop();
  }

  public destroy(): void {
    this.stopLoop();
    this.revokePreviewBlob();
    this.revokeChromaBlob();
    this.revokeRefBlob();
    this.revokeVideoBlob();
    if (this.templateBlobUrl) {
      URL.revokeObjectURL(this.templateBlobUrl);
      this.templateBlobUrl = null;
    }
  }

  public async onWorkspaceChanged(): Promise<void> {
    if (!this.projectPath) {
      this.projectWorkspace = '';
    }
    if (this.rootEl.classList.contains('hidden')) return;
    this.syncUI();
  }

  public setWorkspaceSpriteProjects(projects: SpriteProjectListItem[]): void {
    this.workspaceSpriteProjects = Array.isArray(projects) ? [...projects] : [];
    this.renderWorkspaceProjectsBar();
  }

  public resetForWorkspace(_workspace: string, spriteProjects: SpriteProjectListItem[] = []): void {
    this.workspaceSpriteProjects = Array.isArray(spriteProjects) ? [...spriteProjects] : [];
    this.lastProjectDir = '';
    this.lastMediaDir = '';
    this.lastExportDir = '';
    this.resetProjectState(true);
    this.renderWorkspaceProjectsBar();
  }

  public getContextSummary(): SpriteStudioContextSummary {
    const readyActions = this.actions.filter((a) => Boolean(a.sprite)).map((a) => a.name);
    const active = this.getActiveAction();
    return {
      characterName: this.characterName,
      style: this.style,
      refPath: this.refPath || undefined,
      atlasPngPath: this.atlasPngPath || undefined,
      atlasJsonPath: this.atlasJsonPath || undefined,
      activeAction: this.viewingAtlas ? this.atlasActiveTag || 'master' : active?.name,
      activePngPath: this.viewingAtlas
        ? this.atlasPngPath || undefined
        : active?.sprite?.pngPath || undefined,
      tags: this.atlasSprite?.tags?.map((t) => t.name) || readyActions,
    };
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
    this.loadedChromaImg = null;
    this.loadedChromaKey = '';
  }

  private revokeRefBlob(): void {
    if (this.refBlobUrl) {
      URL.revokeObjectURL(this.refBlobUrl);
      this.refBlobUrl = null;
    }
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

  private getActiveAction(): ActionEntry {
    return this.actions.find((a) => a.name === this.activeActionName) || this.actions[0];
  }

  private getCurrentSpriteData(): SpriteSheetData | null {
    if (this.viewingAtlas && this.atlasSprite) {
      return this.atlasSprite;
    }
    return this.getActiveAction()?.sprite || null;
  }

  private renderShell(): void {
    this.rootEl.innerHTML = `
      <div class="sprite-studio-scroll">
        <!-- Project Session Bar (Open / Save / Save As / New) -->
        <div class="sprite-project-bar" aria-label="Sprite project">
          <div class="sprite-project-meta">
            <span id="sprite-project-dot" class="sprite-pill-dot"></span>
            <span id="sprite-project-name" class="sprite-project-name mono">hero.spriteproj.json</span>
            <span id="sprite-project-state" class="sprite-sub-hint">New</span>
          </div>
          <div class="sprite-project-actions">
            <button type="button" id="btn-project-new" class="btn btn-xs btn-ghost" data-tip="Start a new empty sprite project" data-axis="bottom">New</button>
            <button type="button" id="btn-project-open" class="btn btn-xs btn-outline" data-tip="Open a .spriteproj.json project from disk" data-axis="bottom">
              ${ICONS.folder}<span>Open...</span>
            </button>
            <button type="button" id="btn-project-save" class="btn btn-xs btn-primary" data-tip="Save sprite project (Cmd/Ctrl+S)" data-axis="bottom">
              ${ICONS.save}<span>Save</span>
            </button>
            <button type="button" id="btn-project-save-as" class="btn btn-xs btn-outline" data-tip="Save sprite project to a chosen folder..." data-axis="bottom">
              ${ICONS.download}<span>Save As...</span>
            </button>
          </div>
        </div>

        <!-- Workspace-Scoped Sprite Projects Strip (1-click open strictly for active workspace) -->
        <div id="sprite-workspace-projects" class="sprite-workspace-projects hidden" aria-label="Sprite projects in active workspace"></div>

        <!-- Step 1: Character Reference -->
        <section class="sprite-card sprite-ref-card" aria-label="1. Character Reference">
          <div class="sprite-card-head">
            <span class="sprite-step-label">1. Character Reference</span>
            <div class="seg-control" role="group" aria-label="Art style preset">
              <button type="button" class="seg-btn" data-sprite-style="2d-hd" aria-pressed="true">2D HD</button>
              <button type="button" class="seg-btn" data-sprite-style="pixel-art" aria-pressed="false">Pixel Art</button>
            </div>
          </div>

          <div class="sprite-ref-body">
            <button type="button" class="sprite-ref-thumb-box" id="sprite-ref-thumb-box" data-tip="Click to import character reference image" data-axis="bottom" aria-label="Character reference preview">
              <img id="sprite-ref-thumb" class="sprite-ref-thumb hidden" alt="Character reference" />
              <span id="sprite-ref-placeholder" class="sprite-ref-placeholder">${ICONS.sprites}</span>
            </button>

            <div class="sprite-ref-controls">
              <div class="sprite-ref-top-row">
                <input
                  type="text"
                  id="input-char-name"
                  class="settings-text-input sprite-char-input mono"
                  value="hero"
                  placeholder="hero"
                  aria-label="Character name"
                  spellcheck="false"
                />
                <button type="button" id="btn-view-ref" class="btn btn-sm btn-outline" disabled data-tip="Inspect full Character Reference sheet" data-axis="bottom">
                  <span>View</span>
                </button>
                <button type="button" id="btn-import-ref" class="btn btn-sm btn-outline" data-tip="Open an existing character sheet or image from disk" data-axis="bottom">
                  ${ICONS.folder}<span>Import...</span>
                </button>
                <button type="button" id="btn-open-template" class="btn btn-sm btn-ghost" data-tip="View or download the 1920x1080 character turnaround template" data-axis="bottom">
                  ${ICONS.grid}<span>Template</span>
                </button>
              </div>

              <div class="sprite-ref-prompt-row">
                <input
                  type="text"
                  id="input-ref-prompt"
                  class="settings-text-input"
                  placeholder="Describe character to generate with Nano Banana 3..."
                  aria-label="Character description prompt"
                />
                <button type="button" id="btn-gen-ref" class="btn btn-sm btn-primary">
                  <span>Generate</span>
                </button>
              </div>
              <span id="sprite-ref-status" class="sprite-sub-hint">Import an image or generate a 4-view turnaround sheet from the built-in template.</span>
            </div>
          </div>
        </section>

        <!-- Step 2: Actions -->
        <section class="sprite-card sprite-anim-card" aria-label="2. Actions">
          <div class="sprite-card-head">
            <span class="sprite-step-label">2. Actions</span>
            <span id="sprite-action-badge" class="sprite-sub-hint mono">idle</span>
          </div>

          <!-- Action Tabs Bar (starts with idle + '+' button) -->
          <div id="sprite-action-pills" class="sprite-action-pills" role="tablist" aria-label="Character actions"></div>

          <!-- Inline '+' Add Action Bar -->
          <div id="custom-action-bar" class="sprite-custom-action-bar hidden">
            <div class="sprite-quick-presets">
              <button type="button" class="btn btn-xs btn-tonal" data-quick-action="run">+ run</button>
              <button type="button" class="btn btn-xs btn-tonal" data-quick-action="jump">+ jump</button>
              <button type="button" class="btn btn-xs btn-tonal" data-quick-action="attack">+ attack</button>
              <button type="button" class="btn btn-xs btn-tonal" data-quick-action="hit">+ hit</button>
              <button type="button" class="btn btn-xs btn-tonal" data-quick-action="death">+ death</button>
            </div>
            <div class="sprite-tweak-row">
              <input type="text" id="input-custom-action-name" class="settings-text-input mono" placeholder="Or custom action (e.g. dash, cast)" aria-label="New action name" />
              <button type="button" id="btn-confirm-custom-action" class="btn btn-sm btn-primary">Add</button>
              <button type="button" id="btn-cancel-custom-action" class="icon-btn" aria-label="Cancel">${ICONS.close}</button>
            </div>
          </div>

          <!-- Per-Action Pipeline Body (hidden when inspecting Master Sheet) -->
          <div id="sprite-action-pipeline" class="sprite-action-pipeline">
            <!-- Step 2a: Video Reference -->
            <div class="sprite-substep" id="sprite-video-substep">
              <div class="sprite-substep-head">
                <span class="sprite-substep-title">a. Video Reference</span>
                <span id="sprite-video-filename" class="sprite-sub-hint mono">No video yet</span>
              </div>
              <div class="sprite-tweak-row">
                <input
                  type="text"
                  id="input-video-prompt"
                  class="settings-text-input"
                  placeholder="Describe the motion for Gemini Omni 1.2..."
                  aria-label="Action motion prompt"
                />
              </div>
              <div class="sprite-video-actions">
                <button type="button" id="btn-gen-video" class="btn btn-sm btn-primary">
                  ${ICONS.dvrClip}<span>Generate with Omni</span>
                </button>
                <button type="button" id="btn-import-video" class="btn btn-sm btn-outline" data-tip="Open an MP4, MOV, or WebM video from disk" data-axis="bottom">
                  ${ICONS.folder}<span>Open Video...</span>
                </button>
                <span id="sprite-video-status" class="sprite-sub-hint"></span>
              </div>
              <div id="sprite-video-preview-wrap" class="sprite-video-preview-wrap hidden">
                <video id="sprite-video-player" class="sprite-video-player" controls loop muted autoplay playsinline></video>
              </div>
            </div>

            <!-- Step 2b: Extract & Preview Action -->
            <div class="sprite-substep" id="sprite-extract-substep">
              <div class="sprite-substep-head">
                <span class="sprite-substep-title">b. Extract Action</span>
                <div class="sprite-extract-controls">
                  <label class="sprite-inline-field">
                    <span>Frames</span>
                    <select id="select-action-frames" class="select-compact sprite-frames-select" aria-label="Number of frames to extract">
                      <option value="4">4</option>
                      <option value="6" selected>6</option>
                      <option value="8">8</option>
                      <option value="10">10</option>
                      <option value="12">12</option>
                    </select>
                  </label>
                  <button type="button" id="btn-extract-action" class="btn btn-sm btn-primary" disabled>
                    <span>Extract Frames</span>
                  </button>
                </div>
              </div>
              <p id="sprite-extract-hint" class="sprite-sub-hint">Generate or open a video reference above, then extract frames into an editable sprite.</p>
            </div>

            <!-- Pixel Art Toolkit (shown strictly when Style === 'pixel-art') -->
            <div class="sprite-substep sprite-pixel-toolkit hidden" id="sprite-pixel-toolkit">
              <div class="sprite-substep-head">
                <span class="sprite-substep-title">c. Pixel Art Tools (Native Pitch &amp; Palette)</span>
              </div>
              <div class="sprite-pixel-row sprite-pixel-process-row">
                <label class="sprite-inline-check" data-tip="Snap palette channels to retro Mega Drive 3-bit RGB333 steps" data-axis="bottom">
                  <input type="checkbox" id="chk-pixel-rgb333" />
                  <span>RGB333</span>
                </label>
                <label class="sprite-inline-field">
                  <span>Dither</span>
                  <select id="select-pixel-dither" class="select-compact sprite-pixel-dither" aria-label="Ordered Bayer dithering mode">
                    <option value="none" selected>none</option>
                    <option value="bayer2">bayer2</option>
                    <option value="bayer4">bayer4</option>
                  </select>
                </label>
                <label class="sprite-inline-check" data-tip="Align frames with 2D core-band stabilization after pixel extraction" data-axis="bottom">
                  <input type="checkbox" id="chk-pixel-stabilize" checked />
                  <span>Stabilize</span>
                </label>
                <button type="button" id="btn-pixel-process" class="btn btn-sm btn-primary" disabled data-tip="Extract native 1x virtual-pixel pitch and quantize active action strip" data-axis="bottom">
                  <span>Pixel Process</span>
                </button>
              </div>
            </div>
          </div>

          <!-- Live Sprite Preview Stage (shown for active extracted action OR packed Master Sheet) -->
          <div id="sprite-live-stage" class="sprite-live-stage hidden">
            <div class="sprite-stage-bar">
              <div class="sprite-stage-left">
                <div class="seg-control sprite-layer-switch" id="sprite-layer-switch" role="group" aria-label="Pipeline layer view">
                  <button type="button" class="seg-btn" data-preview-layer="sprite" aria-pressed="true" data-tip="Transparent animation" data-axis="bottom">Sprite</button>
                  <button type="button" class="seg-btn" data-preview-layer="chroma" aria-pressed="false" data-tip="Editable chroma sheet" data-axis="bottom">Chroma</button>
                </div>
                <span id="sprite-stage-readout" class="sprite-stage-readout mono">idle · 1/6 · 8 fps</span>
                <span id="sprite-gait-qc-pill" class="sprite-qc-pill hidden mono" data-axis="bottom"></span>
              </div>
              <div class="sprite-stage-tools">
                <button type="button" id="btn-sprite-compare" class="btn btn-sm btn-outline" aria-pressed="false" disabled data-tip="Compare side-by-side against Character Reference" data-axis="bottom">
                  <span>Compare Ref</span>
                </button>
                <button type="button" id="btn-sprite-mask" class="btn btn-sm btn-outline" aria-pressed="false" data-tip="Paint over a flawed part on the Chroma layer to fix with AI" data-axis="bottom">
                  ${ICONS.pen}<span>Fix Frame</span>
                </button>
                <button type="button" id="btn-sprite-guides" class="icon-btn" aria-pressed="true" data-tip="Foot &amp; Center Guides" data-axis="bottom" aria-label="Toggle alignment guides">${ICONS.grid}</button>
                <button type="button" id="btn-sprite-onion" class="icon-btn" aria-pressed="false" data-tip="Onion Skin" data-axis="bottom" aria-label="Toggle onion skin">${ICONS.onion}</button>
                <button type="button" id="btn-sprite-flipx" class="icon-btn" aria-pressed="false" data-tip="Flip Horizontal" data-axis="bottom" aria-label="Flip horizontal">${ICONS.flipX}</button>
              </div>
            </div>

            <div class="sprite-canvas-wrap" id="sprite-canvas-wrap">
              <div id="sprite-compare-pane" class="sprite-compare-pane hidden">
                <img id="sprite-compare-img" class="sprite-compare-img" alt="Character reference comparison" />
                <span class="sprite-compare-badge">Reference</span>
              </div>
              <canvas id="sprite-preview-canvas" class="sprite-preview-canvas"></canvas>
            </div>

            <!-- Inline Binary Mask Fix Bar (shown only when Fix Frame is toggled) -->
            <div id="sprite-mask-bar" class="sprite-mask-bar hidden">
              <span id="sprite-mask-hint" class="sprite-mask-hint">Editing Chroma Layer: paint over what to fix, then Apply AI Fix to cascade.</span>
              <div class="sprite-tweak-row">
                <input type="text" id="input-mask-prompt" class="settings-text-input" placeholder="e.g. match wings to reference, fix sword angle" aria-label="Mask edit prompt" />
                <button type="button" id="btn-mask-clear" class="btn btn-sm btn-ghost">Clear</button>
                <button type="button" id="btn-mask-apply" class="btn btn-sm btn-primary">Apply AI Fix</button>
              </div>
            </div>

            <!-- Playback + FPS + Backdrop Row -->
            <div class="sprite-playback-row">
              <div class="sprite-playback-btns">
                <button type="button" id="btn-sprite-prev" class="icon-btn" data-tip="Previous Frame" data-axis="top" aria-label="Previous frame">${ICONS.stepBack}</button>
                <button type="button" id="btn-sprite-play" class="icon-btn icon-btn-primary" data-tip="Pause" data-axis="top" aria-label="Play or pause">${ICONS.pause}</button>
                <button type="button" id="btn-sprite-next" class="icon-btn" data-tip="Next Frame" data-axis="top" aria-label="Next frame">${ICONS.stepFwd}</button>
              </div>

              <label class="sprite-fps-control">
                <span class="sprite-fps-label">FPS</span>
                <input type="range" id="slider-sprite-fps" class="sprite-fps-slider" min="4" max="24" step="1" value="8" aria-label="Preview frames per second" />
                <span id="sprite-fps-value" class="sprite-fps-val mono">8 fps</span>
              </label>

              <div class="seg-control sprite-bg-switch" role="group" aria-label="Preview background">
                <button type="button" class="seg-btn" data-preview-bg="checker" aria-pressed="true">Check</button>
                <button type="button" class="seg-btn" data-preview-bg="dark" aria-pressed="false">Dark</button>
                <button type="button" class="seg-btn" data-preview-bg="light" aria-pressed="false">Light</button>
                <button type="button" class="seg-btn" data-preview-bg="green" aria-pressed="false">Green</button>
              </div>
            </div>

            <!-- Atlas Tag Filter Pills (only shown when previewing Master Sheet) -->
            <div id="sprite-atlas-tags" class="sprite-atlas-tags hidden" role="group" aria-label="Master sheet animations"></div>

            <!-- Filmstrip (click to inspect, click X to drop/restore a bad frame) -->
            <div id="sprite-filmstrip" class="sprite-filmstrip" role="listbox" aria-label="Animation frames"></div>
          </div>
        </section>

        <!-- Step 3: Generate Master Sheet -->
        <section class="sprite-card sprite-master-card" aria-label="3. Generate Master Sheet">
          <div class="sprite-export-row">
            <div class="sprite-export-info">
              <span class="sprite-step-label">3. Generate Master Sheet</span>
              <span id="sprite-master-summary" class="sprite-export-summary">Extract at least one action above to pack a uniform-scale master sheet.</span>
            </div>
            <div class="sprite-head-actions">
              <button type="button" id="btn-preview-master" class="btn btn-sm btn-outline hidden">
                <span>Preview</span>
              </button>
              <button type="button" id="btn-pack-atlas" class="btn btn-sm btn-primary" disabled>
                ${ICONS.save}<span>Generate Master Sheet</span>
              </button>
            </div>
          </div>
        </section>

        <!-- Step 4: Export Sprite -->
        <section class="sprite-card sprite-export-card" aria-label="4. Export Sprite">
          <div class="sprite-card-head">
            <span class="sprite-step-label">4. Export Sprite</span>
            <span id="sprite-export-target" class="sprite-sub-hint mono">No sheet ready</span>
          </div>
          <div class="sprite-export-actions">
            <button type="button" id="btn-export-aseprite" class="btn btn-sm btn-primary" disabled>
              ${ICONS.download}<span>Export .aseprite</span>
            </button>
            <button type="button" id="btn-export-png-json" class="btn btn-sm btn-outline" disabled>
              ${ICONS.download}<span>PNG + JSON</span>
            </button>
            <button type="button" id="btn-export-gif" class="btn btn-sm btn-outline" disabled>
              ${ICONS.download}<span>Animated GIF</span>
            </button>
          </div>
        </section>

        <!-- Character Reference Full-Size Inline Drawer (Zone 3, never a popup dialog) -->
        <section id="drawer-ref-preview" class="sprite-card sprite-inline-drawer hidden" aria-labelledby="ref-preview-title">
          <div class="sprite-card-head">
            <span id="ref-preview-title" class="sprite-step-label">Character Reference</span>
            <div class="sprite-inline-drawer-actions">
              <button type="button" id="btn-replace-ref-from-preview" class="btn btn-xs btn-outline">
                ${ICONS.folder}<span>Replace Image...</span>
              </button>
              <button type="button" id="btn-download-ref-preview" class="btn btn-xs btn-primary">
                ${ICONS.download}<span>Download PNG</span>
              </button>
              <button type="button" id="btn-close-ref-preview" class="icon-btn" aria-label="Close">${ICONS.close}</button>
            </div>
          </div>
          <div class="sprite-template-body">
            <img id="img-ref-preview-full" class="sprite-template-img" alt="Full character reference sheet" />
          </div>
        </section>

        <!-- Character Reference Template Inline Drawer (Zone 3, never a popup dialog) -->
        <section id="drawer-ref-template" class="sprite-card sprite-inline-drawer hidden" aria-labelledby="template-dialog-title">
          <div class="sprite-card-head">
            <span id="template-dialog-title" class="sprite-step-label">Character Reference Template (1920x1080)</span>
            <div class="sprite-inline-drawer-actions">
              <button type="button" id="btn-download-template" class="btn btn-xs btn-primary">
                ${ICONS.download}<span>Download Template PNG</span>
              </button>
              <button type="button" id="btn-close-template" class="icon-btn" aria-label="Close">${ICONS.close}</button>
            </div>
          </div>
          <div class="sprite-template-body">
            <p class="sprite-sub-hint">Draw your character inside the 4 aligned views and color swatches, then import it in Step 1. Generating with Nano Banana 3 uses this template automatically.</p>
            <img id="img-ref-template" class="sprite-template-img" alt="Character reference turnaround template" />
          </div>
        </section>
      </div>
    `;
  }

  private bindEvents(): void {
    // Project bar: New / Open... / Save / Save As...
    this.rootEl.querySelector('#btn-project-new')?.addEventListener('click', () => {
      this.handleNewProject();
    });
    this.rootEl.querySelector('#btn-project-open')?.addEventListener('click', () => {
      void this.handleOpenProjectDialog();
    });
    this.rootEl.querySelector('#btn-project-save')?.addEventListener('click', () => {
      void this.handleSaveProject(false);
    });
    this.rootEl.querySelector('#btn-project-save-as')?.addEventListener('click', () => {
      void this.handleSaveProject(true);
    });
    this.rootEl.addEventListener('keydown', (e) => {
      const ke = e as KeyboardEvent;
      if ((ke.metaKey || ke.ctrlKey) && ke.key.toLowerCase() === 's') {
        ke.preventDefault();
        void this.handleSaveProject(false);
      }
    });

    // Step 1: Style preset toggle
    this.rootEl.querySelectorAll<HTMLButtonElement>('[data-sprite-style]').forEach((btn) => {
      btn.addEventListener('click', () => {
        this.style = btn.dataset.spriteStyle === 'pixel-art' ? 'pixel-art' : '2d-hd';
        this.anchorPosePath = '';
        this.markDirty();
        this.rootEl.querySelectorAll<HTMLButtonElement>('[data-sprite-style]').forEach((b) =>
          b.setAttribute('aria-pressed', String(b.dataset.spriteStyle === this.style))
        );
        this.syncPixelToolkitUI();
        this.onStateChange?.();
      });
    });

    const charNameInput = this.rootEl.querySelector('#input-char-name') as HTMLInputElement | null;
    charNameInput?.addEventListener('input', () => {
      const next = charNameInput.value.trim() || 'hero';
      if (next !== this.characterName) {
        this.anchorPosePath = '';
        this.projectPath = '';
        this.projectFilename = '';
      }
      this.characterName = next;
      this.markDirty();
      this.updateMasterAndExportCards();
      this.onStateChange?.();
    });

    const refPromptInput = this.rootEl.querySelector('#input-ref-prompt') as HTMLInputElement | null;
    refPromptInput?.addEventListener('input', () => {
      this.refPrompt = refPromptInput.value;
      this.markDirty();
    });

    // True native OS Open File Dialog for Reference Image + Full-Size Reference Viewer
    const openRefPicker = () => {
      void this.handleImportRefDialog();
    };
    const openRefPreview = () => {
      if (!this.refBlobUrl) {
        openRefPicker();
        return;
      }
      const drawer = this.rootEl.querySelector('#drawer-ref-preview') as HTMLElement | null;
      const imgEl = this.rootEl.querySelector('#img-ref-preview-full') as HTMLImageElement | null;
      const titleEl = this.rootEl.querySelector('#ref-preview-title');
      if (imgEl) imgEl.src = this.refBlobUrl;
      if (titleEl) {
        const base = this.refPath.split('/').pop() || `${this.characterName}_reference.png`;
        titleEl.textContent = `Character Reference · ${base}`;
      }
      drawer?.classList.remove('hidden');
      drawer?.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
    };
    this.rootEl.querySelector('#btn-import-ref')?.addEventListener('click', openRefPicker);
    this.rootEl.querySelector('#btn-view-ref')?.addEventListener('click', openRefPreview);
    this.rootEl.querySelector('#sprite-ref-thumb-box')?.addEventListener('click', openRefPreview);
    this.rootEl.querySelector('#btn-close-ref-preview')?.addEventListener('click', () => {
      this.rootEl.querySelector('#drawer-ref-preview')?.classList.add('hidden');
    });
    this.rootEl.querySelector('#btn-replace-ref-from-preview')?.addEventListener('click', () => {
      this.rootEl.querySelector('#drawer-ref-preview')?.classList.add('hidden');
      openRefPicker();
    });
    this.rootEl.querySelector('#btn-download-ref-preview')?.addEventListener('click', () => {
      if (!this.refBlobUrl) return;
      const a = document.createElement('a');
      a.href = this.refBlobUrl;
      a.download = this.refPath.split('/').pop() || `${this.characterName}_reference.png`;
      document.body.appendChild(a);
      a.click();
      a.remove();
    });

    // Character Reference Template inline drawer & download
    this.rootEl.querySelector('#btn-open-template')?.addEventListener('click', () => {
      void this.handleOpenTemplateDialog();
    });
    this.rootEl.querySelector('#btn-close-template')?.addEventListener('click', () => {
      this.rootEl.querySelector('#drawer-ref-template')?.classList.add('hidden');
    });
    this.rootEl.querySelector('#btn-download-template')?.addEventListener('click', () => {
      void this.handleDownloadTemplate();
    });

    // Generate Reference with Nano Banana 3
    this.rootEl.querySelector('#btn-gen-ref')?.addEventListener('click', () => {
      void this.handleGenerateRef();
    });
    this.rootEl.querySelector('#input-ref-prompt')?.addEventListener('keydown', (e) => {
      if ((e as KeyboardEvent).key === 'Enter') {
        e.preventDefault();
        void this.handleGenerateRef();
      }
    });

    // Step 2: '+' Add Action bar
    const customBar = this.rootEl.querySelector('#custom-action-bar') as HTMLElement | null;
    const customNameInput = this.rootEl.querySelector('#input-custom-action-name') as HTMLInputElement | null;
    this.rootEl.querySelector('#btn-cancel-custom-action')?.addEventListener('click', () => {
      customBar?.classList.add('hidden');
    });
    const addActionByName = (rawName: string) => {
      const clean = rawName.trim().toLowerCase().replace(/[^a-z0-9_-]+/g, '_');
      if (!clean) return;
      if (!this.actions.some((a) => a.name === clean)) {
        this.actions.push(this.createActionEntry(clean));
      }
      this.viewingAtlas = false;
      this.activeActionName = clean;
      if (customNameInput) customNameInput.value = '';
      customBar?.classList.add('hidden');
      this.markDirty();
      this.syncUI();
    };
    this.rootEl.querySelectorAll<HTMLButtonElement>('[data-quick-action]').forEach((btn) => {
      btn.addEventListener('click', () => {
        addActionByName(btn.dataset.quickAction || '');
      });
    });
    this.rootEl.querySelector('#btn-confirm-custom-action')?.addEventListener('click', () => {
      addActionByName(customNameInput?.value || '');
    });
    customNameInput?.addEventListener('keydown', (e) => {
      if ((e as KeyboardEvent).key === 'Enter') {
        e.preventDefault();
        addActionByName(customNameInput.value);
      }
    });

    // Step 2a: Video Reference prompt, Generate with Omni, and True Open Video Dialog
    const videoPromptInput = this.rootEl.querySelector('#input-video-prompt') as HTMLInputElement | null;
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
    this.rootEl.querySelector('#btn-gen-video')?.addEventListener('click', () => {
      void this.handleGenerateVideo(this.getActiveAction());
    });

    this.rootEl.querySelector('#btn-import-video')?.addEventListener('click', () => {
      void this.handleImportVideoDialog(this.getActiveAction());
    });

    // Step 2b: Frame count selector & Extract Frames
    const framesSelect = this.rootEl.querySelector('#select-action-frames') as HTMLSelectElement | null;
    framesSelect?.addEventListener('change', () => {
      const active = this.getActiveAction();
      if (active) {
        active.framesCount = Math.max(3, Math.min(12, Number.parseInt(framesSelect.value || '6', 10) || 6));
        this.markDirty();
      }
    });
    this.rootEl.querySelector('#btn-extract-action')?.addEventListener('click', () => {
      void this.handleExtractAction(this.getActiveAction());
    });

    // Step 2c: Pixel Art Toolkit (Native-Pitch Pixel Process)
    const rgb333Chk = this.rootEl.querySelector('#chk-pixel-rgb333') as HTMLInputElement | null;
    rgb333Chk?.addEventListener('change', () => {
      this.pixelRgb333 = Boolean(rgb333Chk.checked);
    });
    const ditherSelect = this.rootEl.querySelector('#select-pixel-dither') as HTMLSelectElement | null;
    ditherSelect?.addEventListener('change', () => {
      this.pixelDither = (ditherSelect.value as PixelDitherMode) || 'none';
    });
    const stabChk = this.rootEl.querySelector('#chk-pixel-stabilize') as HTMLInputElement | null;
    stabChk?.addEventListener('change', () => {
      this.pixelStabilize = Boolean(stabChk.checked);
    });
    this.rootEl.querySelector('#btn-pixel-process')?.addEventListener('click', () => {
      void this.handleRunPixelProcess(this.getActiveAction());
    });

    // Playback, FPS, Backdrop, and visual toggles
    this.rootEl.querySelector('#btn-sprite-play')?.addEventListener('click', () => {
      this.isPlaying = !this.isPlaying;
      this.elapsedInFrameMs = 0;
      this.syncPlaybackButton();
    });
    this.rootEl.querySelector('#btn-sprite-prev')?.addEventListener('click', () => this.stepFrame(-1));
    this.rootEl.querySelector('#btn-sprite-next')?.addEventListener('click', () => this.stepFrame(1));

    const fpsSlider = this.rootEl.querySelector('#slider-sprite-fps') as HTMLInputElement | null;
    fpsSlider?.addEventListener('input', () => {
      const fps = Math.max(4, Math.min(24, Number.parseInt(fpsSlider.value || '10', 10) || 10));
      const active = this.getActiveAction();
      if (active && !this.viewingAtlas) {
        active.fps = fps;
        this.markDirty();
      }
      const valEl = this.rootEl.querySelector('#sprite-fps-value');
      if (valEl) valEl.textContent = `${fps} fps`;
      this.updateReadout();
    });

    this.rootEl.querySelectorAll<HTMLButtonElement>('[data-preview-bg]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const bg = btn.dataset.previewBg as PreviewBackdrop;
        this.previewBackdrop = bg || 'checker';
        this.rootEl.querySelectorAll<HTMLButtonElement>('[data-preview-bg]').forEach((b) =>
          b.setAttribute('aria-pressed', String(b.dataset.previewBg === this.previewBackdrop))
        );
        this.drawPreview();
      });
    });

    this.rootEl.querySelector('#btn-sprite-compare')?.addEventListener('click', () => {
      if (!this.refBlobUrl) return;
      this.compareRef = !this.compareRef;
      this.syncCompareRefUI();
      requestAnimationFrame(() => this.drawPreview());
    });
    this.rootEl.querySelector('#btn-sprite-guides')?.addEventListener('click', (e) => {
      this.showGuides = !this.showGuides;
      (e.currentTarget as HTMLElement).setAttribute('aria-pressed', String(this.showGuides));
      this.drawPreview();
    });
    this.rootEl.querySelector('#btn-sprite-onion')?.addEventListener('click', (e) => {
      this.onionSkin = !this.onionSkin;
      (e.currentTarget as HTMLElement).setAttribute('aria-pressed', String(this.onionSkin));
      this.drawPreview();
    });
    this.rootEl.querySelector('#btn-sprite-flipx')?.addEventListener('click', (e) => {
      this.flipX = !this.flipX;
      (e.currentTarget as HTMLElement).setAttribute('aria-pressed', String(this.flipX));
      this.drawPreview();
    });

    // Layer view toggle: Sprite | Chroma
    this.rootEl.querySelectorAll<HTMLButtonElement>('[data-preview-layer]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const nextLayer = btn.dataset.previewLayer === 'chroma' ? 'chroma' : 'sprite';
        if (nextLayer === 'chroma' && !this.getActiveAction()?.chromaPngPath) return;
        this.previewLayer = nextLayer;
        this.syncLayerSwitchUI();
        if (nextLayer === 'chroma') {
          const act = this.getActiveAction();
          if (act?.chromaImageUrl) {
            void this.ensureChromaLoaded(act, false).then(() => this.drawPreview());
          }
        } else {
          this.drawPreview();
        }
      });
    });

    // Mask-Fix brush mode on Layer 2 Chroma Sheet
    this.rootEl.querySelector('#btn-sprite-mask')?.addEventListener('click', () => {
      this.setMaskMode(!this.maskMode);
    });
    this.rootEl.querySelector('#btn-mask-clear')?.addEventListener('click', () => {
      this.clearMask();
      this.drawPreview();
    });
    this.rootEl.querySelector('#btn-mask-apply')?.addEventListener('click', () => {
      void this.handleApplyMaskEdit();
    });
    this.rootEl.querySelector('#input-mask-prompt')?.addEventListener('keydown', (e) => {
      if ((e as KeyboardEvent).key === 'Enter') {
        e.preventDefault();
        void this.handleApplyMaskEdit();
      }
    });

    const previewCanvas = this.rootEl.querySelector('#sprite-preview-canvas') as HTMLCanvasElement | null;
    if (previewCanvas) {
      previewCanvas.addEventListener('pointerdown', (e) => {
        if (this.maskMode) {
          this.isPaintingMask = true;
          previewCanvas.setPointerCapture(e.pointerId);
          this.paintMaskAtEvent(e, previewCanvas);
          return;
        }
        if (this.previewLayer === 'chroma' && !this.viewingAtlas) {
          this.selectChromaCellAtEvent(e, previewCanvas);
        }
      });
      previewCanvas.addEventListener('pointermove', (e) => {
        if (!this.maskMode || !this.isPaintingMask) return;
        this.paintMaskAtEvent(e, previewCanvas);
      });
      const endPaint = () => {
        this.isPaintingMask = false;
      };
      previewCanvas.addEventListener('pointerup', endPaint);
      previewCanvas.addEventListener('pointercancel', endPaint);
    }

    // Step 3: Generate & Preview Master Sheet
    this.rootEl.querySelector('#btn-pack-atlas')?.addEventListener('click', () => {
      void this.handlePackAtlas(false);
    });
    this.rootEl.querySelector('#btn-preview-master')?.addEventListener('click', () => {
      if (!this.atlasSprite) return;
      this.viewingAtlas = !this.viewingAtlas;
      this.setMaskMode(false);
      this.syncUI();
      if (this.viewingAtlas) {
        void this.ensurePreviewLoaded(this.atlasSprite, false);
      } else {
        const act = this.getActiveAction();
        if (act?.sprite) void this.ensurePreviewLoaded(act.sprite, false);
      }
    });

    // Step 4: Export Sprite (.aseprite, PNG + JSON, Animated GIF)
    this.rootEl.querySelector('#btn-export-aseprite')?.addEventListener('click', () => {
      void this.handleExport('aseprite');
    });
    this.rootEl.querySelector('#btn-export-png-json')?.addEventListener('click', () => {
      void this.handleExport('png-json');
    });
    this.rootEl.querySelector('#btn-export-gif')?.addEventListener('click', () => {
      void this.handleExport('gif');
    });
  }

  private markDirty(): void {
    this.isDirty = true;
    this.updateProjectBar();
  }

  private async maybeAutoSave(): Promise<void> {
    this.markDirty();
    if (this.projectPath && !this.isSavingProject) {
      await this.handleSaveProject(false, true);
    }
  }

  private dirnameOfPath(p: string): string {
    const trimmed = p.trim();
    if (!trimmed) return '';
    const idx = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'));
    return idx > 0 ? trimmed.slice(0, idx) : '';
  }

  private getProjectDir(): string {
    return this.dirnameOfPath(this.projectPath) || this.lastProjectDir;
  }

  private getSpriteWorkspace(): string {
    return this.projectWorkspace || getWorkspacePath();
  }

  private updateProjectBar(): void {
    const dot = this.rootEl.querySelector('#sprite-project-dot');
    const nameEl = this.rootEl.querySelector('#sprite-project-name');
    const stateEl = this.rootEl.querySelector('#sprite-project-state');
    const saveBtn = this.rootEl.querySelector('#btn-project-save') as HTMLButtonElement | null;
    const saveAsBtn = this.rootEl.querySelector('#btn-project-save-as') as HTMLButtonElement | null;

    const displayName = this.projectFilename || `${this.characterName || 'hero'}.spriteproj.json`;
    if (nameEl) {
      nameEl.textContent = displayName;
      if (this.projectPath) {
        nameEl.setAttribute('data-tip', this.projectPath);
        nameEl.setAttribute('data-axis', 'bottom');
        nameEl.setAttribute('title', this.projectPath);
      } else {
        nameEl.removeAttribute('data-tip');
        nameEl.removeAttribute('title');
      }
    }
    if (dot) {
      dot.className = this.isDirty
        ? 'sprite-pill-dot dirty'
        : this.projectPath
          ? 'sprite-pill-dot ready'
          : 'sprite-pill-dot';
    }
    if (stateEl) {
      stateEl.textContent = this.isSavingProject
        ? 'Saving...'
        : this.isLoadingProject
          ? 'Opening...'
          : this.isDirty
            ? 'Unsaved'
            : this.projectPath
              ? 'Saved'
              : 'New';
    }
    if (saveBtn) saveBtn.disabled = this.isSavingProject || this.isLoadingProject;
    if (saveAsBtn) saveAsBtn.disabled = this.isSavingProject || this.isLoadingProject;
  }

  private renderWorkspaceProjectsBar(): void {
    const bar = this.rootEl.querySelector('#sprite-workspace-projects') as HTMLElement | null;
    if (!bar) return;
    const list = this.workspaceSpriteProjects;
    if (!list || list.length === 0) {
      bar.classList.add('hidden');
      bar.innerHTML = '';
      return;
    }
    bar.classList.remove('hidden');
    bar.innerHTML = '<span class="sprite-sub-hint">In workspace:</span>';
    for (const item of list) {
      const btn = document.createElement('button');
      btn.type = 'button';
      const isActive = this.projectPath !== '' && this.projectPath === item.path;
      btn.className = `btn btn-xs ${isActive ? 'btn-tonal' : 'btn-outline'} sprite-ws-proj-chip`;
      btn.textContent = item.filename;
      btn.setAttribute('data-tip', `Open ${item.relPath}`);
      btn.setAttribute('data-axis', 'bottom');
      btn.addEventListener('click', () => {
        void this.handleOpenProjectPath(item.path);
      });
      bar.appendChild(btn);
    }
  }

  private handleNewProject(): void {
    this.resetProjectState(false);
  }

  private resetProjectState(silent: boolean): void {
    this.projectPath = '';
    this.projectWorkspace = '';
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
    this.viewingAtlas = false;
    this.actions = [this.createActionEntry('idle')];
    this.activeActionName = 'idle';
    this.revokeRefBlob();
    this.revokeVideoBlob();
    this.revokeChromaBlob();
    this.revokePreviewBlob();
    this.loadedImg = null;

    const nameInput = this.rootEl.querySelector('#input-char-name') as HTMLInputElement | null;
    if (nameInput) nameInput.value = 'hero';
    const refPromptInput = this.rootEl.querySelector('#input-ref-prompt') as HTMLInputElement | null;
    if (refPromptInput) refPromptInput.value = '';
    const imgEl = this.rootEl.querySelector('#sprite-ref-thumb') as HTMLImageElement | null;
    const phEl = this.rootEl.querySelector('#sprite-ref-placeholder') as HTMLElement | null;
    const viewBtn = this.rootEl.querySelector('#btn-view-ref') as HTMLButtonElement | null;
    const statusEl = this.rootEl.querySelector('#sprite-ref-status');
    imgEl?.classList.add('hidden');
    phEl?.classList.remove('hidden');
    if (viewBtn) viewBtn.disabled = true;
    if (statusEl) {
      statusEl.textContent = 'Import an image or generate a 4-view turnaround sheet from the built-in template.';
    }
    this.rootEl.querySelectorAll<HTMLButtonElement>('[data-sprite-style]').forEach((b) =>
      b.setAttribute('aria-pressed', String(b.dataset.spriteStyle === '2d-hd'))
    );
    this.setMaskMode(false);
    this.renderWorkspaceProjectsBar();
    this.syncUI();
    this.onStateChange?.();
    if (!silent) {
      StudioNotifier.info('Started new sprite project', 1800);
    }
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
      excludedFrames: a.excludedFrames.size > 0 ? Array.from(a.excludedFrames).sort((x, y) => x - y) : undefined,
    }));
  }

  private async handleSaveProject(promptLocation: boolean, silent = false): Promise<void> {
    if (this.isSavingProject) return;
    this.isSavingProject = true;
    this.updateProjectBar();
    try {
      const refPromptInput = this.rootEl.querySelector('#input-ref-prompt') as HTMLInputElement | null;
      if (refPromptInput) this.refPrompt = refPromptInput.value;

      let targetPath = this.projectPath;
      if ((promptLocation || !targetPath) && !silent) {
        const picked = await pickNativeSaveFile({
          kind: 'project',
          workspace: this.getSpriteWorkspace() || undefined,
          characterName: this.characterName,
          defaultDir: this.getProjectDir() || undefined,
          defaultName: this.projectFilename || `${this.characterName || 'hero'}.spriteproj.json`,
        });
        if (picked.cancelled || !picked.path) {
          return;
        }
        targetPath = picked.path;
        if (picked.dir) {
          this.lastProjectDir = picked.dir;
        }
      }

      const res = await saveSpriteProject({
        workspace: this.getSpriteWorkspace() || undefined,
        projectPath: targetPath || undefined,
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
      this.lastProjectDir = res.dir || this.dirnameOfPath(res.projectPath) || this.lastProjectDir;
      this.isDirty = false;
      if (!silent) {
        StudioNotifier.success(`Saved ${res.filename} (${res.projectPath})`, 3200);
      }
    } catch (err: any) {
      if (!silent) {
        StudioNotifier.error('Failed to save sprite project', err?.message || String(err));
      }
    } finally {
      this.isSavingProject = false;
      this.updateProjectBar();
    }
  }

  private async handleOpenProjectDialog(): Promise<void> {
    if (this.isLoadingProject) return;
    this.isLoadingProject = true;
    this.updateProjectBar();
    try {
      const picked = await pickNativeFile({
        kind: 'project',
        workspace: this.getSpriteWorkspace() || undefined,
        characterName: this.characterName,
        defaultDir: this.getProjectDir() || undefined,
      });
      if (picked.cancelled || !picked.path) {
        return;
      }
      await this.loadProjectAtPath(picked.path);
    } catch (err: any) {
      StudioNotifier.error('Failed to open sprite project', err?.message || String(err));
    } finally {
      this.isLoadingProject = false;
      this.updateProjectBar();
    }
  }

  private async handleOpenProjectPath(projectPath: string): Promise<void> {
    if (this.isLoadingProject || !projectPath.trim()) return;
    this.isLoadingProject = true;
    this.updateProjectBar();
    try {
      await this.loadProjectAtPath(projectPath);
    } catch (err: any) {
      StudioNotifier.error('Failed to open sprite project', err?.message || String(err));
    } finally {
      this.isLoadingProject = false;
      this.updateProjectBar();
    }
  }

  public async openProjectAtPath(projectPath: string): Promise<void> {
    if (this.isLoadingProject) return;
    this.isLoadingProject = true;
    this.updateProjectBar();
    try {
      await this.loadProjectAtPath(projectPath);
    } catch (err: any) {
      StudioNotifier.error('Failed to open sprite project', err?.message || String(err));
    } finally {
      this.isLoadingProject = false;
      this.updateProjectBar();
    }
  }

  private async loadProjectAtPath(projectPath: string): Promise<void> {
    const loaded = await loadSpriteProject({
      workspace: this.getSpriteWorkspace() || undefined,
      projectPath,
    });
    const loadErrors = await this.hydrateLoadedProject(loaded);
    this.renderWorkspaceProjectsBar();
    const problems: string[] = [];
    if (loaded.missingAssets && loaded.missingAssets.length > 0) {
      problems.push(`Missing assets: ${loaded.missingAssets.join(', ')}`);
    }
    if (loadErrors.length > 0) {
      problems.push(loadErrors.join('; '));
    }
    if (problems.length > 0) {
      StudioNotifier.error(`Opened ${loaded.filename} with asset issues`, problems.join(' | '));
    } else {
      StudioNotifier.success(`Opened ${loaded.filename}`, 2800);
    }
  }

  private async hydrateLoadedProject(loaded: SpriteProjectLoadResponse): Promise<string[]> {
    this.revokeRefBlob();
    this.revokeVideoBlob();
    this.revokeChromaBlob();
    this.revokePreviewBlob();
    this.loadedImg = null;

    this.projectPath = loaded.projectPath || '';
    this.projectWorkspace = loaded.projectWorkspace || '';
    this.projectFilename = loaded.filename || `${loaded.characterName}.spriteproj.json`;
    this.lastProjectDir = loaded.dir || this.dirnameOfPath(this.projectPath) || this.lastProjectDir;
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
    this.viewingAtlas = false;

    const nameInput = this.rootEl.querySelector('#input-char-name') as HTMLInputElement | null;
    if (nameInput) nameInput.value = this.characterName;
    const refPromptInput = this.rootEl.querySelector('#input-ref-prompt') as HTMLInputElement | null;
    if (refPromptInput) refPromptInput.value = this.refPrompt;
    this.rootEl.querySelectorAll<HTMLButtonElement>('[data-sprite-style]').forEach((b) =>
      b.setAttribute('aria-pressed', String(b.dataset.spriteStyle === this.style))
    );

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

    // Populate all text fields, action tabs, and visible stage containers immediately
    // before awaiting media blob downloads.
    this.setMaskMode(false);
    this.syncUI();

    const loadErrors: string[] = [];
    if (loaded.refPath && loaded.refImageUrl) {
      try {
        await this.setReferenceImage(loaded.refPath, loaded.refImageUrl);
      } catch (err: any) {
        loadErrors.push(`reference image: ${err?.message || String(err)}`);
      }
    } else {
      this.refPath = '';
      this.rootEl.querySelector('#sprite-ref-thumb')?.classList.add('hidden');
      this.rootEl.querySelector('#sprite-ref-placeholder')?.classList.remove('hidden');
      const viewBtn = this.rootEl.querySelector('#btn-view-ref') as HTMLButtonElement | null;
      if (viewBtn) viewBtn.disabled = true;
    }

    const active = this.getActiveAction();
    if (active.videoPath && active.videoUrl) {
      try {
        await this.ensureVideoLoaded(active, true);
      } catch (err: any) {
        loadErrors.push(`${active.name} video: ${err?.message || String(err)}`);
      }
    } else {
      this.rootEl.querySelector('#sprite-video-preview-wrap')?.classList.add('hidden');
    }

    if (active.chromaImageUrl) {
      try {
        await this.ensureChromaLoaded(active, true);
      } catch (err: any) {
        loadErrors.push(`${active.name} chroma sheet: ${err?.message || String(err)}`);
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

  private async handleOpenTemplateDialog(): Promise<void> {
    const drawer = this.rootEl.querySelector('#drawer-ref-template') as HTMLElement | null;
    const imgEl = this.rootEl.querySelector('#img-ref-template') as HTMLImageElement | null;
    if (!drawer) return;
    try {
      if (!this.templateBlobUrl) {
        this.templateBlobUrl = await fetchRefTemplateBlobUrl();
      }
      if (imgEl) imgEl.src = this.templateBlobUrl;
      drawer.classList.remove('hidden');
      drawer.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
    } catch (err: any) {
      StudioNotifier.error('Failed to load template', err?.message || String(err));
    }
  }

  private async handleDownloadTemplate(): Promise<void> {
    try {
      if (!this.templateBlobUrl) {
        this.templateBlobUrl = await fetchRefTemplateBlobUrl();
      }
      const a = document.createElement('a');
      a.href = this.templateBlobUrl;
      a.download = 'character_reference_template.png';
      document.body.appendChild(a);
      a.click();
      a.remove();
      StudioNotifier.success('Downloaded character_reference_template.png', 2000);
    } catch (err: any) {
      StudioNotifier.error('Failed to download template', err?.message || String(err));
    }
  }

  private async handleImportRefDialog(): Promise<void> {
    if (this.isImportingRef) return;
    this.isImportingRef = true;
    const btn = this.rootEl.querySelector('#btn-import-ref') as HTMLButtonElement | null;
    if (btn) {
      btn.disabled = true;
      btn.innerHTML = `${ICONS.spinner}<span>Importing...</span>`;
    }
    try {
      const picked = await pickNativeFile({
        kind: 'image',
        workspace: this.getSpriteWorkspace() || undefined,
        characterName: this.characterName,
        defaultDir: this.lastMediaDir || this.getProjectDir() || undefined,
      });
      if (picked.cancelled || !picked.path) {
        return;
      }
      if (picked.dir) {
        this.lastMediaDir = picked.dir;
      }
      this.sourceRefPath = picked.path;
      await this.setReferenceImage(picked.path, picked.url);
      await this.maybeAutoSave();
      this.syncUI();
      const label = picked.filename || picked.path.split('/').pop() || 'reference image';
      StudioNotifier.success(
        `Imported ${label}. Use directly or enter instructions and click Normalize (NB3).`,
        3200
      );
    } catch (err: any) {
      StudioNotifier.error('Failed to import reference image', err?.message || String(err));
    } finally {
      this.isImportingRef = false;
      if (btn) {
        btn.disabled = false;
        btn.innerHTML = `${ICONS.folder}<span>Import...</span>`;
      }
    }
  }

  private async setReferenceImage(pngPath: string, imageUrl?: string): Promise<void> {
    if (pngPath !== this.refPath) {
      this.anchorPosePath = '';
    }
    let resolvedUrl = imageUrl || '';
    if (!resolvedUrl) {
      const sheet = await loadSpriteSheet(pngPath);
      this.refPath = sheet.pngPath;
      resolvedUrl = sheet.imageUrl;
    } else {
      this.refPath = pngPath;
    }
    const blobUrl = await fetchSpriteImageBlobUrl(resolvedUrl);
    this.revokeRefBlob();
    this.refBlobUrl = blobUrl;

    const imgEl = this.rootEl.querySelector('#sprite-ref-thumb') as HTMLImageElement | null;
    const phEl = this.rootEl.querySelector('#sprite-ref-placeholder') as HTMLElement | null;
    const thumbBox = this.rootEl.querySelector('#sprite-ref-thumb-box') as HTMLButtonElement | null;
    const viewBtn = this.rootEl.querySelector('#btn-view-ref') as HTMLButtonElement | null;
    const compareImg = this.rootEl.querySelector('#sprite-compare-img') as HTMLImageElement | null;
    const statusEl = this.rootEl.querySelector('#sprite-ref-status');
    if (imgEl) {
      imgEl.src = blobUrl;
      imgEl.classList.remove('hidden');
    }
    if (compareImg) compareImg.src = blobUrl;
    if (phEl) phEl.classList.add('hidden');
    if (thumbBox) thumbBox.setAttribute('data-tip', 'Click to view full Character Reference sheet');
    if (viewBtn) viewBtn.disabled = false;
    if (statusEl) {
      const base = this.refPath.split('/').pop() || this.refPath;
      statusEl.textContent = `Active reference: ${base}`;
    }
    this.syncCompareRefUI();
    this.onStateChange?.();
  }

  private syncReferenceControls(): void {
    const promptInput = this.rootEl.querySelector('#input-ref-prompt') as HTMLInputElement | null;
    const genBtn = this.rootEl.querySelector('#btn-gen-ref') as HTMLButtonElement | null;
    const statusEl = this.rootEl.querySelector('#sprite-ref-status');
    const hasSource = Boolean(this.sourceRefPath);
    const isNormalized = hasSource && Boolean(this.refPath) && this.refPath !== this.sourceRefPath;

    if (promptInput) {
      promptInput.placeholder = hasSource
        ? 'Normalize imported image (e.g. paprika in chibi form)...'
        : 'Describe character to generate with Nano Banana 3...';
    }
    if (genBtn && !this.isGeneratingRef) {
      genBtn.disabled = !this.aiAuthConfigured;
      genBtn.innerHTML = hasSource ? '<span>Normalize (NB3)</span>' : '<span>Generate</span>';
      genBtn.setAttribute(
        'data-tip',
        !this.aiAuthConfigured
          ? this.aiAuthHint
          : hasSource
            ? 'Convert the imported image into the standardized 4-view right-facing template with Nano Banana 3'
            : 'Generate a 4-view turnaround sheet from text with Nano Banana 3'
      );
    }
    if (statusEl) {
      if (isNormalized) {
        const srcName = this.sourceRefPath.split('/').pop() || 'source';
        statusEl.textContent = `Normalized to 4-view template from ${srcName}. Edit prompt to re-normalize anytime.`;
      } else if (hasSource) {
        const srcName = this.sourceRefPath.split('/').pop() || 'source';
        statusEl.textContent = `Imported ${srcName}. Add instructions (e.g. "chibi form") and click Normalize (NB3), or use directly.`;
      } else if (this.refPath) {
        const base = this.refPath.split('/').pop() || this.refPath;
        statusEl.textContent = `Active reference: ${base}`;
      } else {
        statusEl.textContent = 'Import any image to convert with NB3, or describe a character to generate from scratch.';
      }
    }
  }

  private async handleGenerateRef(): Promise<void> {
    if (this.isGeneratingRef) return;
    const promptInput = this.rootEl.querySelector('#input-ref-prompt') as HTMLInputElement | null;
    const prompt = (promptInput?.value || '').trim();
    const hasSource = Boolean(this.sourceRefPath);
    if (!prompt && !hasSource) {
      StudioNotifier.info('Describe your character first, or click Import... to load a reference image.', 2500);
      promptInput?.focus();
      return;
    }

    this.isGeneratingRef = true;
    const btn = this.rootEl.querySelector('#btn-gen-ref') as HTMLButtonElement | null;
    if (btn) {
      btn.disabled = true;
      btn.innerHTML = `${ICONS.spinner}<span>${hasSource ? 'Normalizing...' : 'Generating...'}</span>`;
    }
    try {
      const res = await generateSpriteReference({
        workspace: this.getSpriteWorkspace() || undefined,
        characterName: this.characterName,
        prompt,
        sourceImagePath: this.sourceRefPath || undefined,
        style: this.style,
      });
      this.characterName = res.characterName;
      const nameInput = this.rootEl.querySelector('#input-char-name') as HTMLInputElement | null;
      if (nameInput) nameInput.value = res.characterName;
      await this.setReferenceImage(res.refPath, res.imageUrl);
      await this.maybeAutoSave();
      this.syncUI();
      StudioNotifier.success(
        hasSource
          ? `Normalized ${res.characterName} into 4-view turnaround template`
          : `Generated Character Reference for ${res.characterName}`,
        2600
      );
    } catch (err: any) {
      StudioNotifier.error(
        hasSource ? 'Reference normalization failed' : 'Character reference generation failed',
        err?.message || String(err)
      );
    } finally {
      this.isGeneratingRef = false;
      if (btn) {
        btn.disabled = false;
      }
      this.syncReferenceControls();
    }
  }

  private async handleGenerateVideo(action: ActionEntry): Promise<void> {
    if (action.generatingVideo) return;
    if (!this.refPath) {
      StudioNotifier.info('Import or generate a Character Reference in Step 1 first.', 2800);
      return;
    }

    action.generatingVideo = true;
    action.statusMessage = 'Preparing chroma anchor + Omni 1.2 video...';
    this.viewingAtlas = false;
    this.syncUI();

    try {
      const res = await generateSpriteVideo({
        workspace: this.getSpriteWorkspace() || undefined,
        characterName: this.characterName,
        refPath: this.refPath,
        anchorPosePath: this.anchorPosePath || undefined,
        action: action.name,
        prompt: action.prompt,
        style: this.style,
        chromaKey: action.chromaKey,
        onProgress: (p) => {
          if (p.message) {
            action.statusMessage = p.message;
            if (this.activeActionName === action.name) {
              const st = this.rootEl.querySelector('#sprite-video-status');
              if (st) st.textContent = p.message;
            }
          }
        },
      });
      this.anchorPosePath = res.anchorPosePath;
      action.videoPath = res.videoPath;
      action.videoUrl = res.videoUrl;
      action.videoFilename = res.videoPath.split('/').pop() || `${action.name}_omni.mp4`;
      action.chromaKey = res.chromaKey;
      action.statusMessage = '';
      if (this.activeActionName === action.name) {
        await this.ensureVideoLoaded(action, true);
      }
      await this.maybeAutoSave();
      StudioNotifier.success(`Generated ${action.name} motion video (${res.durationSec}s Omni 1.2)`, 2400);
    } catch (err: any) {
      action.statusMessage = '';
      StudioNotifier.error(`Omni 1.2 video failed for ${action.name}`, err?.message || String(err));
    } finally {
      action.generatingVideo = false;
      this.syncUI();
    }
  }

  private async handleImportVideoDialog(action: ActionEntry): Promise<void> {
    if (this.isImportingVideo) return;
    this.isImportingVideo = true;
    const btn = this.rootEl.querySelector('#btn-import-video') as HTMLButtonElement | null;
    if (btn) {
      btn.disabled = true;
      btn.innerHTML = `${ICONS.spinner}<span>Opening...</span>`;
    }
    try {
      const picked = await pickNativeFile({
        kind: 'video',
        workspace: this.getSpriteWorkspace() || undefined,
        characterName: this.characterName,
        action: action.name,
        defaultDir: this.lastMediaDir || this.getProjectDir() || undefined,
      });
      if (picked.cancelled || !picked.path) {
        return;
      }
      if (picked.dir) {
        this.lastMediaDir = picked.dir;
      }
      action.videoPath = picked.path;
      action.videoUrl = picked.url;
      action.videoFilename = picked.filename || picked.path.split('/').pop() || `${action.name}_video.mp4`;
      action.chromaKey = undefined; // Auto-detect from imported video corners
      await this.ensureVideoLoaded(action, true);
      await this.maybeAutoSave();
      this.syncUI();
      StudioNotifier.success(`Loaded video reference (${action.videoFilename}) for ${action.name}`, 2400);
    } catch (err: any) {
      StudioNotifier.error('Failed to open video file', err?.message || String(err));
    } finally {
      this.isImportingVideo = false;
      if (btn) {
        btn.disabled = false;
        btn.innerHTML = `${ICONS.folder}<span>Open Video...</span>`;
      }
    }
  }

  private async ensureVideoLoaded(action: ActionEntry, forceReload = false): Promise<void> {
    const player = this.rootEl.querySelector('#sprite-video-player') as HTMLVideoElement | null;
    const wrap = this.rootEl.querySelector('#sprite-video-preview-wrap') as HTMLElement | null;
    if (!action.videoPath || !action.videoUrl || !player || !wrap) {
      wrap?.classList.add('hidden');
      return;
    }
    const key = `${action.name}::${action.videoPath}`;
    if (!forceReload && this.loadedVideoKey === key && this.loadedVideoBlobUrl) {
      wrap.classList.remove('hidden');
      return;
    }
    const blobUrl = await fetchSpriteImageBlobUrl(action.videoUrl);
    this.revokeVideoBlob();
    this.loadedVideoBlobUrl = blobUrl;
    this.loadedVideoKey = key;
    player.src = blobUrl;
    wrap.classList.remove('hidden');
    void player.play().catch(() => {});
  }

  private async handleExtractAction(action: ActionEntry): Promise<void> {
    if (action.extracting) return;
    if (!action.videoPath) {
      StudioNotifier.info('Generate or open a video reference in Step 2a first.', 2400);
      return;
    }

    action.extracting = true;
    this.viewingAtlas = false;
    this.syncUI();

    try {
      const res = await extractSpriteAction({
        workspace: this.getSpriteWorkspace() || undefined,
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
      this.previewLayer = 'sprite';

      if (this.activeActionName === action.name && !this.viewingAtlas) {
        await this.ensureChromaLoaded(action, true);
        await this.ensurePreviewLoaded(res.sprite, true);
      }
      this.onStateChange?.();
      StudioNotifier.success(
        `Extracted ${res.sprite.frames.length} transparent frames for ${action.name} (${res.cols}x${res.rows})`,
        2400
      );
      if (this.atlasPngPath) {
        await this.handlePackAtlas(true);
      }
      await this.maybeAutoSave();
    } catch (err: any) {
      StudioNotifier.error(`Failed to extract frames for ${action.name}`, err?.message || String(err));
    } finally {
      action.extracting = false;
      this.syncUI();
    }
  }

  private async handleApplyMaskEdit(): Promise<void> {
    if (this.isApplyingMask) return;
    const active = this.getActiveAction();
    if (!active || !active.chromaPngPath || !active.sprite) return;
    if (!this.hasMaskStrokes) {
      StudioNotifier.info('Paint over the part of the Chroma frame you want AI to fix first.', 2400);
      return;
    }
    const promptInput = this.rootEl.querySelector('#input-mask-prompt') as HTMLInputElement | null;
    const prompt = (promptInput?.value || '').trim();
    if (!prompt) {
      StudioNotifier.info('Describe what to fix inside the painted region.', 2400);
      promptInput?.focus();
      return;
    }

    this.isApplyingMask = true;
    const applyBtn = this.rootEl.querySelector('#btn-mask-apply') as HTMLButtonElement | null;
    if (applyBtn) {
      applyBtn.disabled = true;
      applyBtn.innerHTML = `${ICONS.spinner}<span>Fixing...</span>`;
    }
    try {
      const updated = await maskEditSpriteFrame({
        workspace: this.getSpriteWorkspace() || undefined,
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
      await this.ensureChromaLoaded(active, true);
      await this.ensurePreviewLoaded(updated.sprite, true);
      this.setMaskMode(false);
      if (promptInput) promptInput.value = '';
      this.syncUI();
      StudioNotifier.success(`Updated Frame #${this.selectedFrameIndex + 1} and cascaded to Sprite`, 2400);
      if (this.atlasPngPath) {
        await this.handlePackAtlas(true);
      }
      await this.maybeAutoSave();
    } catch (err: any) {
      StudioNotifier.error('AI mask edit failed', err?.message || String(err));
    } finally {
      this.isApplyingMask = false;
      if (applyBtn) {
        applyBtn.disabled = false;
        applyBtn.textContent = 'Apply AI Fix';
      }
    }
  }

  private async handlePackAtlas(silentCascade = false): Promise<void> {
    if (this.isPackingAtlas) return;
    const ready = this.actions.filter((a) => Boolean(a.sprite && a.chromaPngPath));
    if (ready.length === 0) {
      if (!silentCascade) StudioNotifier.info('Extract at least one action first.', 2400);
      return;
    }

    this.isPackingAtlas = true;
    const btn = this.rootEl.querySelector('#btn-pack-atlas') as HTMLButtonElement | null;
    if (btn) {
      btn.disabled = true;
      btn.innerHTML = `${ICONS.spinner}<span>Packing...</span>`;
    }
    try {
      const specs: SpritePackActionSpec[] = ready.map((a) => ({
        path: a.chromaPngPath!,
        cols: a.chromaCols || a.sprite!.cols || a.framesCount,
        rows: a.chromaRows || 1,
        chromaKey: a.chromaKey,
        tag: a.name,
        durationMs: Math.round(1000 / Math.max(4, a.fps)),
        loop: 'forward',
        excludedFrames: a.excludedFrames.size > 0 ? Array.from(a.excludedFrames).sort((x, y) => x - y) : undefined,
      }));
      const res = await packSpriteMasterAtlas({
        workspace: this.getSpriteWorkspace() || undefined,
        characterName: this.characterName,
        style: this.style,
        chromaKey: ready[0].chromaKey,
        actions: specs,
      });
      this.atlasPngPath = res.atlasPngPath;
      this.atlasJsonPath = res.atlasJsonPath;
      this.atlasSprite = res.sprite;
      this.atlasGaitQc = res.gait_qc || null;
      this.atlasActiveTag = res.sprite.tags?.[0]?.name ?? null;
      if (!silentCascade) {
        this.viewingAtlas = true;
        await this.ensurePreviewLoaded(res.sprite, true);
      }
      this.syncUI();
      this.onStateChange?.();
      if (!silentCascade) {
        StudioNotifier.success(
          `Generated Master Sheet (${res.report.totalFrames} frames) at internal/assets/${this.characterName}.png`,
          3000
        );
      }
      await this.maybeAutoSave();
    } catch (err: any) {
      StudioNotifier.error('Failed to generate Master Sheet', err?.message || String(err));
    } finally {
      this.isPackingAtlas = false;
      if (btn) {
        btn.innerHTML = `${ICONS.save}<span>Generate Master Sheet</span>`;
        this.updateMasterAndExportCards();
      }
    }
  }

  private async handleExport(format: SpriteExportFormat): Promise<void> {
    if (this.exportingFormat) return;
    const targetPng = this.atlasPngPath || this.getActiveAction()?.sprite?.pngPath || '';
    if (!targetPng) {
      StudioNotifier.info('Generate a Master Sheet (Step 3) or extract an action first.', 2400);
      return;
    }

    this.exportingFormat = format;
    this.updateMasterAndExportCards();
    try {
      const saveKind = format === 'png-json' ? 'png' : format;
      const ext = format === 'png-json' ? 'png' : format;
      const picked = await pickNativeSaveFile({
        kind: saveKind,
        workspace: this.getSpriteWorkspace() || undefined,
        characterName: this.characterName,
        defaultDir: this.lastExportDir || undefined,
        defaultName: `${this.characterName || 'hero'}.${ext}`,
      });
      if (picked.cancelled || !picked.path) {
        return;
      }
      if (picked.dir) {
        this.lastExportDir = picked.dir;
      }

      const res = await exportSpriteFile({
        workspace: this.getSpriteWorkspace() || undefined,
        characterName: this.characterName,
        spritePngPath: targetPng,
        format,
        outPath: picked.path,
      });
      const extra = format === 'png-json' && res.jsonPath ? ' + JSON manifest' : '';
      StudioNotifier.success(`Exported ${res.filename}${extra} (${res.filePath})`, 3400);
    } catch (err: any) {
      StudioNotifier.error(`Failed to export ${format}`, err?.message || String(err));
    } finally {
      this.exportingFormat = null;
      this.updateMasterAndExportCards();
    }
  }

  private syncLayerSwitchUI(): void {
    const active = this.getActiveAction();
    const hasChroma = !this.viewingAtlas && Boolean(active?.chromaPngPath);
    if (!hasChroma && this.previewLayer === 'chroma') {
      this.previewLayer = 'sprite';
    }
    const switchEl = this.rootEl.querySelector('#sprite-layer-switch') as HTMLElement | null;
    if (switchEl) {
      switchEl.classList.toggle('hidden', !hasChroma);
      switchEl.querySelectorAll<HTMLButtonElement>('[data-preview-layer]').forEach((b) => {
        b.setAttribute('aria-pressed', String(b.dataset.previewLayer === this.previewLayer));
      });
    }
    const maskBtn = this.rootEl.querySelector('#btn-sprite-mask') as HTMLButtonElement | null;
    if (maskBtn) {
      maskBtn.disabled = !hasChroma;
    }
  }

  private syncCompareRefUI(): void {
    const hasRef = Boolean(this.refBlobUrl);
    if (!hasRef) this.compareRef = false;
    const btn = this.rootEl.querySelector('#btn-sprite-compare') as HTMLButtonElement | null;
    const pane = this.rootEl.querySelector('#sprite-compare-pane') as HTMLElement | null;
    const wrap = this.rootEl.querySelector('#sprite-canvas-wrap') as HTMLElement | null;
    if (btn) {
      btn.disabled = !hasRef;
      btn.setAttribute('aria-pressed', String(this.compareRef));
    }
    if (pane) pane.classList.toggle('hidden', !this.compareRef);
    if (wrap) wrap.classList.toggle('is-comparing', this.compareRef);
  }

  private setMaskMode(enabled: boolean): void {
    const active = this.getActiveAction();
    if (enabled && (this.viewingAtlas || !active?.chromaPngPath)) {
      StudioNotifier.info('Extract an action first to edit frames on the Chroma layer.', 2500);
      return;
    }
    this.maskMode = enabled;
    const btn = this.rootEl.querySelector('#btn-sprite-mask') as HTMLButtonElement | null;
    const bar = this.rootEl.querySelector('#sprite-mask-bar') as HTMLElement | null;
    const hint = this.rootEl.querySelector('#sprite-mask-hint') as HTMLElement | null;
    const canvas = this.rootEl.querySelector('#sprite-preview-canvas') as HTMLCanvasElement | null;
    if (btn) btn.setAttribute('aria-pressed', String(enabled));
    if (bar) bar.classList.toggle('hidden', !enabled);
    if (hint && enabled) {
      hint.textContent = `Editing Chroma Layer (Frame #${this.selectedFrameIndex + 1}): paint over what to fix, then Apply AI Fix.`;
    }
    if (canvas) canvas.classList.toggle('mask-brush-cursor', enabled);
    if (enabled) {
      this.isPlaying = false;
      this.syncPlaybackButton();
      this.clearMask();
      if (active?.chromaImageUrl) {
        void this.ensureChromaLoaded(active, false).then(() => this.drawPreview());
      }
    }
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

    const mx = (this.maskMode ? u : this.flipX ? 1 - u : u) * this.maskCanvas.width;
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
    if (!forceReload && this.loadedChromaKey === key && this.loadedChromaImg) {
      return;
    }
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
    if (!forceReload && this.loadedPngKey === key && this.loadedImg) {
      return;
    }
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

  private getActiveTagSpec(): SpriteTagSpec | null {
    const sprite = this.getCurrentSpriteData();
    if (!sprite) return null;
    if (this.viewingAtlas && this.atlasActiveTag) {
      return sprite.tags.find((t) => t.name === this.atlasActiveTag) || null;
    }
    return null;
  }

  private getActiveSequence(): number[] {
    const sprite = this.getCurrentSpriteData();
    if (!sprite) return [];
    const excluded = this.viewingAtlas ? undefined : this.getActiveAction()?.excludedFrames;
    return buildPlaybackSequence(sprite.frames.length, this.getActiveTagSpec(), excluded);
  }

  private getEffectiveFrameDurationMs(frameIdx: number): number {
    const sprite = this.getCurrentSpriteData();
    if (!sprite) return 100;
    if (!this.viewingAtlas) {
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
    this.updateProjectBar();
    this.syncReferenceControls();
    this.renderActionPills();
    this.syncActionPanel();
    this.syncPixelToolkitUI();
    this.syncGaitQCPill();
    this.syncLayerSwitchUI();
    this.syncCompareRefUI();
    this.updateMasterAndExportCards();
    this.syncPlaybackButton();
    this.updateReadout();
  }

  private renderGaitQCPillEl(el: HTMLElement | null, qc: GaitQCReport | null | undefined): void {
    if (!el) return;
    const formatted = formatGaitQCPill(qc);
    if (!formatted) {
      el.classList.add('hidden');
      el.textContent = '';
      el.removeAttribute('data-tip');
      el.classList.remove('is-pass', 'is-fail');
      return;
    }
    el.classList.remove('hidden');
    el.classList.toggle('is-pass', formatted.passed);
    el.classList.toggle('is-fail', !formatted.passed);
    el.textContent = formatted.label;
    el.setAttribute('data-tip', formatted.tip);
  }

  private syncGaitQCPill(): void {
    const stagePill = this.rootEl.querySelector('#sprite-gait-qc-pill') as HTMLElement | null;
    const qc = this.viewingAtlas ? this.atlasGaitQc : this.getActiveAction()?.gaitQc;
    this.renderGaitQCPillEl(stagePill, qc);
  }

  private syncPixelToolkitUI(): void {
    const panel = this.rootEl.querySelector('#sprite-pixel-toolkit') as HTMLElement | null;
    const isPixel = this.style === 'pixel-art';
    if (panel) {
      panel.classList.toggle('hidden', !isPixel);
    }
    if (!isPixel) return;

    const active = this.getActiveAction();
    const hasStrip = Boolean(active?.chromaPngPath || active?.sprite?.pngPath);
    const pxBtn = this.rootEl.querySelector('#btn-pixel-process') as HTMLButtonElement | null;
    if (pxBtn) {
      pxBtn.disabled = this.isProcessingPixel || !hasStrip;
      pxBtn.innerHTML = this.isProcessingPixel
        ? `${ICONS.spinner}<span>Processing...</span>`
        : '<span>Pixel Process</span>';
    }
  }

  private async handleRunPixelProcess(action: ActionEntry): Promise<void> {
    if (this.isProcessingPixel) return;
    const srcPath = action.chromaPngPath || action.sprite?.pngPath || '';
    if (!srcPath) {
      StudioNotifier.info('Extract an action strip first before running Pixel Process.', 2400);
      return;
    }
    this.isProcessingPixel = true;
    this.syncPixelToolkitUI();
    try {
      const slotCols = action.chromaCols || action.sprite?.cols || action.framesCount || 1;
      const slotRows = action.chromaRows || action.sprite?.rows || 1;
      const res = await runPixelProcess({
        workspace: this.getSpriteWorkspace() || undefined,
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
      this.previewLayer = 'sprite';
      if (this.activeActionName === action.name && !this.viewingAtlas) {
        await this.ensurePreviewLoaded(res.sprite, true);
      }
      this.syncUI();
      this.onStateChange?.();
      const rgbNote = this.pixelRgb333 ? ', RGB333' : '';
      const ditherNote = this.pixelDither !== 'none' ? `, ${this.pixelDither}` : '';
      StudioNotifier.success(
        `Pixel processed ${action.name} (${res.result.width}x${res.result.height}, ${res.result.qa.uniqueColors} colors${rgbNote}${ditherNote})`,
        3000
      );
      await this.maybeAutoSave();
    } catch (err: any) {
      StudioNotifier.error(`Pixel process failed for ${action.name}`, err?.message || String(err));
    } finally {
      this.isProcessingPixel = false;
      this.syncPixelToolkitUI();
    }
  }

  private renderActionPills(): void {
    const container = this.rootEl.querySelector('#sprite-action-pills');
    if (!container) return;
    container.innerHTML = '';

    for (const act of this.actions) {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.role = 'tab';
      const isSelected = !this.viewingAtlas && act.name === this.activeActionName;
      btn.className = 'sprite-action-pill';
      btn.setAttribute('aria-selected', String(isSelected));
      const dotCls = act.sprite ? 'sprite-pill-dot ready' : act.videoPath ? 'sprite-pill-dot has-video' : 'sprite-pill-dot';
      const busy = act.generatingVideo || act.extracting;
      btn.innerHTML = busy
        ? `${ICONS.spinner}<span>${this.escapeHtml(act.name)}</span>`
        : `<span class="${dotCls}"></span><span>${this.escapeHtml(act.name)}</span>`;
      btn.addEventListener('click', () => {
        this.viewingAtlas = false;
        this.activeActionName = act.name;
        this.setMaskMode(false);
        this.syncUI();
        if (act.videoPath && act.videoUrl) {
          void this.ensureVideoLoaded(act, false);
        } else {
          this.rootEl.querySelector('#sprite-video-preview-wrap')?.classList.add('hidden');
        }
        if (act.sprite) {
          void this.ensurePreviewLoaded(act.sprite, false);
        }
        if (act.chromaImageUrl) {
          void this.ensureChromaLoaded(act, false);
        }
      });
      container.appendChild(btn);
    }

    // Master Sheet pill (shown once built)
    if (this.atlasSprite) {
      const mBtn = document.createElement('button');
      mBtn.type = 'button';
      mBtn.role = 'tab';
      mBtn.className = 'sprite-action-pill is-atlas';
      mBtn.setAttribute('aria-selected', String(this.viewingAtlas));
      mBtn.innerHTML = `<span class="sprite-pill-dot ready"></span><span>Master Sheet</span>`;
      mBtn.addEventListener('click', () => {
        this.viewingAtlas = true;
        this.setMaskMode(false);
        this.syncUI();
        if (this.atlasSprite) {
          void this.ensurePreviewLoaded(this.atlasSprite, false);
        }
      });
      container.appendChild(mBtn);
    }

    // Crisp '+' button to add new action
    const addBtn = document.createElement('button');
    addBtn.type = 'button';
    addBtn.id = 'btn-add-action-plus';
    addBtn.className = 'sprite-action-pill sprite-add-pill';
    addBtn.setAttribute('data-tip', 'Add new action');
    addBtn.setAttribute('data-axis', 'bottom');
    addBtn.setAttribute('aria-label', 'Add action');
    addBtn.innerHTML = `${ICONS.plus}`;
    addBtn.addEventListener('click', () => {
      const bar = this.rootEl.querySelector('#custom-action-bar') as HTMLElement | null;
      if (!bar) return;
      const hidden = bar.classList.toggle('hidden');
      if (!hidden) {
        (this.rootEl.querySelector('#input-custom-action-name') as HTMLInputElement | null)?.focus();
      }
    });
    container.appendChild(addBtn);
  }

  private syncActionPanel(): void {
    const active = this.getActiveAction();
    const badge = this.rootEl.querySelector('#sprite-action-badge');
    const pipelineEl = this.rootEl.querySelector('#sprite-action-pipeline');
    const stageEl = this.rootEl.querySelector('#sprite-live-stage');
    const atlasTagsEl = this.rootEl.querySelector('#sprite-atlas-tags') as HTMLElement | null;

    if (badge) {
      badge.textContent = this.viewingAtlas ? 'Master Sheet' : active.name;
    }
    pipelineEl?.classList.toggle('hidden', this.viewingAtlas);

    if (!this.viewingAtlas) {
      const meta = defaultMetaForAction(active.name);
      const promptInput = this.rootEl.querySelector('#input-video-prompt') as HTMLInputElement | null;
      if (promptInput) {
        promptInput.placeholder = meta.defaultPrompt;
        if (promptInput.value !== active.prompt) {
          promptInput.value = active.prompt;
        }
      }

      const vidName = this.rootEl.querySelector('#sprite-video-filename');
      if (vidName) {
        vidName.textContent = active.videoFilename || 'No video yet';
      }

      const genVidBtn = this.rootEl.querySelector('#btn-gen-video') as HTMLButtonElement | null;
      if (genVidBtn) {
        genVidBtn.disabled = !this.aiAuthConfigured || active.generatingVideo || !this.refPath;
        genVidBtn.setAttribute(
          'data-tip',
          !this.aiAuthConfigured
            ? this.aiAuthHint
            : 'Generate a 3s 720p motion video reference with Gemini Omni 1.2'
        );
        genVidBtn.innerHTML = active.generatingVideo
          ? `${ICONS.spinner}<span>Generating...</span>`
          : `${ICONS.dvrClip}<span>${active.videoPath ? 'Regenerate with Omni' : 'Generate with Omni'}</span>`;
      }

      const maskApplyBtn = this.rootEl.querySelector('#btn-mask-apply') as HTMLButtonElement | null;
      if (maskApplyBtn && !this.isApplyingMask) {
        maskApplyBtn.disabled = !this.aiAuthConfigured;
        maskApplyBtn.setAttribute(
          'data-tip',
          !this.aiAuthConfigured
            ? this.aiAuthHint
            : 'Apply AI mask edit with Nano Banana 3'
        );
      }

      const vidStatus = this.rootEl.querySelector('#sprite-video-status');
      if (vidStatus) {
        vidStatus.textContent = active.statusMessage || '';
      }

      const videoWrap = this.rootEl.querySelector('#sprite-video-preview-wrap');
      if (active.videoPath && active.videoUrl) {
        void this.ensureVideoLoaded(active, false);
      } else {
        videoWrap?.classList.add('hidden');
      }

      const framesSelect = this.rootEl.querySelector('#select-action-frames') as HTMLSelectElement | null;
      if (framesSelect) {
        framesSelect.value = String(active.framesCount);
      }

      const extractBtn = this.rootEl.querySelector('#btn-extract-action') as HTMLButtonElement | null;
      if (extractBtn) {
        extractBtn.disabled = !active.videoPath || active.extracting || active.generatingVideo;
        extractBtn.innerHTML = active.extracting
          ? `${ICONS.spinner}<span>Extracting...</span>`
          : `<span>${active.sprite ? 'Re-Extract Frames' : 'Extract Frames'}</span>`;
      }

      const extractHint = this.rootEl.querySelector('#sprite-extract-hint');
      if (extractHint) {
        if (active.sprite) {
          extractHint.textContent = `Extracted ${active.sprite.frames.length} frames (${active.chromaCols || active.sprite.cols}x${active.chromaRows || 1}). Adjust frame count anytime to re-extract with zero API calls.`;
        } else if (active.videoPath) {
          extractHint.textContent = `Video ready. Choose how many frames you want and click Extract Frames.`;
        } else {
          extractHint.textContent = `Generate with Omni or open a video file above, then extract frames.`;
        }
      }
    }

    const sprite = this.getCurrentSpriteData();
    stageEl?.classList.toggle('hidden', !sprite);

    if (sprite) {
      const fps = this.viewingAtlas
        ? Math.max(4, Math.min(24, Math.round(1000 / Math.max(16, sprite.frames[0]?.durationMs || 100))))
        : active.fps;
      const slider = this.rootEl.querySelector('#slider-sprite-fps') as HTMLInputElement | null;
      const valEl = this.rootEl.querySelector('#sprite-fps-value');
      if (slider) slider.value = String(fps);
      if (valEl) valEl.textContent = `${fps} fps`;

      if (atlasTagsEl) {
        atlasTagsEl.classList.toggle('hidden', !this.viewingAtlas || sprite.tags.length === 0);
        if (this.viewingAtlas && sprite.tags.length > 0) {
          this.renderAtlasTagPills(atlasTagsEl, sprite.tags);
        }
      }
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
    const strip = this.rootEl.querySelector('#sprite-filmstrip');
    const sprite = this.getCurrentSpriteData();
    if (!strip || !sprite || !this.loadedImg) return;

    strip.innerHTML = '';
    const active = this.getActiveAction();
    const activeTag = this.getActiveTagSpec();

    for (let i = 0; i < sprite.frames.length; i++) {
      const fr = sprite.frames[i];
      const excluded = !this.viewingAtlas && Boolean(active?.excludedFrames.has(i));
      const inTag = !activeTag || (i >= activeTag.from && i <= activeTag.to);

      const wrap = document.createElement('div');
      wrap.className = `sprite-thumb-wrap${excluded ? ' is-excluded' : ''}`;

      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = `sprite-thumb-btn${i === this.selectedFrameIndex ? ' active' : ''}${!inTag ? ' outside-tag' : ''}`;
      btn.dataset.frameIdx = String(i);

      const cv = document.createElement('canvas');
      cv.width = 44;
      cv.height = 44;
      cv.className = 'sprite-thumb-canvas';
      const ctx = cv.getContext('2d');
      if (ctx) {
        const s = Math.min(40 / Math.max(1, fr.w), 40 / Math.max(1, fr.h));
        const dw = fr.w * s;
        const dh = fr.h * s;
        ctx.imageSmoothingEnabled = fr.w >= 96;
        ctx.drawImage(this.loadedImg, fr.x, fr.y, fr.w, fr.h, (44 - dw) / 2, (44 - dh) / 2, dw, dh);
      }

      const meta = document.createElement('span');
      meta.className = 'sprite-thumb-meta mono';
      meta.textContent = `#${i + 1}`;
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

      if (!this.viewingAtlas && active && sprite.frames.length > 1) {
        const dropBtn = document.createElement('button');
        dropBtn.type = 'button';
        dropBtn.className = 'sprite-thumb-drop';
        dropBtn.title = excluded ? 'Restore frame' : 'Drop bad frame';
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
      btn.classList.toggle('active', idx === this.selectedFrameIndex);
    });
  }

  private syncPlaybackButton(): void {
    const btn = this.rootEl.querySelector('#btn-sprite-play') as HTMLButtonElement | null;
    if (!btn) return;
    btn.innerHTML = this.isPlaying ? ICONS.pause : ICONS.play;
    btn.setAttribute('data-tip', this.isPlaying ? 'Pause' : 'Play');
  }

  private updateReadout(): void {
    const el = this.rootEl.querySelector('#sprite-stage-readout');
    const sprite = this.getCurrentSpriteData();
    if (!el || !sprite) return;
    const seq = this.getActiveSequence();
    const label = this.viewingAtlas ? this.atlasActiveTag || 'master' : this.getActiveAction().name;
    const fps = this.viewingAtlas
      ? Math.max(4, Math.min(24, Math.round(1000 / Math.max(16, sprite.frames[0]?.durationMs || 100))))
      : this.getActiveAction().fps;
    el.textContent = `${label} · ${this.selectedFrameIndex + 1}/${sprite.frames.length} (${seq.length} active) · ${fps} fps`;
  }

  private updateMasterAndExportCards(): void {
    const ready = this.actions.filter((a) => Boolean(a.sprite && a.chromaPngPath));
    const summaryEl = this.rootEl.querySelector('#sprite-master-summary');
    const packBtn = this.rootEl.querySelector('#btn-pack-atlas') as HTMLButtonElement | null;
    const previewBtn = this.rootEl.querySelector('#btn-preview-master') as HTMLButtonElement | null;

    if (summaryEl) {
      if (this.atlasPngPath && this.atlasSprite) {
        const names = this.atlasSprite.tags.map((t) => `${t.name} (${t.to - t.from + 1}f)`).join(', ');
        summaryEl.textContent = `Ready: internal/assets/${this.characterName}.png · ${names}`;
      } else if (ready.length > 0) {
        const list = ready
          .map((a) => `${a.name} (${a.sprite!.frames.length - a.excludedFrames.size}f)`)
          .join(', ');
        summaryEl.textContent = `Ready to pack: ${list}`;
      } else {
        summaryEl.textContent = 'Extract at least one action above to pack a uniform-scale master sheet.';
      }
    }
    if (packBtn && !this.isPackingAtlas) {
      packBtn.disabled = ready.length === 0;
    }
    if (previewBtn) {
      previewBtn.classList.toggle('hidden', !this.atlasSprite);
      previewBtn.textContent = this.viewingAtlas ? 'Back to Action' : 'Preview Sheet';
    }

    // Step 4: Export Sprite card
    const hasExportable = Boolean(this.atlasPngPath || this.getActiveAction()?.sprite?.pngPath);
    const exportTarget = this.rootEl.querySelector('#sprite-export-target');
    if (exportTarget) {
      if (this.atlasPngPath) {
        exportTarget.textContent = `${this.characterName} (Master Sheet)`;
      } else if (this.getActiveAction()?.sprite) {
        exportTarget.textContent = `${this.characterName}_${this.getActiveAction().name}`;
      } else {
        exportTarget.textContent = 'No sheet ready';
      }
    }
    const btns: Array<[string, SpriteExportFormat]> = [
      ['#btn-export-aseprite', 'aseprite'],
      ['#btn-export-png-json', 'png-json'],
      ['#btn-export-gif', 'gif'],
    ];
    for (const [sel, fmt] of btns) {
      const b = this.rootEl.querySelector(sel) as HTMLButtonElement | null;
      if (!b) continue;
      b.disabled = !hasExportable || this.exportingFormat !== null;
    }
  }

  private startLoop(): void {
    if (this.rafId !== null) return;
    this.lastTickMs = performance.now();
    const tick = (now: number) => {
      const dt = Math.min(250, Math.max(0, now - this.lastTickMs));
      this.lastTickMs = now;
      if (this.isPlaying && !this.maskMode && this.previewLayer === 'sprite') {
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

  private drawBackdrop(ctx: CanvasRenderingContext2D, cssW: number, cssH: number): void {
    if (this.previewBackdrop === 'dark') {
      ctx.fillStyle = '#14171f';
      ctx.fillRect(0, 0, cssW, cssH);
      return;
    }
    if (this.previewBackdrop === 'light') {
      ctx.fillStyle = '#eef1f6';
      ctx.fillRect(0, 0, cssW, cssH);
      return;
    }
    if (this.previewBackdrop === 'green') {
      ctx.fillStyle = '#1f5c3a';
      ctx.fillRect(0, 0, cssW, cssH);
      return;
    }
    const checker = 12;
    const isDark = document.documentElement.getAttribute('data-theme') === 'dark';
    const c1 = isDark ? '#25262b' : '#f1f3f5';
    const c2 = isDark ? '#1c1d21' : '#e4e7ec';
    for (let y = 0; y < cssH; y += checker) {
      for (let x = 0; x < cssW; x += checker) {
        ctx.fillStyle = ((x / checker + y / checker) & 1) === 0 ? c1 : c2;
        ctx.fillRect(x, y, checker, checker);
      }
    }
  }

  private drawPreview(): void {
    const canvas = this.rootEl.querySelector('#sprite-preview-canvas') as HTMLCanvasElement | null;
    const sprite = this.getCurrentSpriteData();
    if (!canvas || !sprite || !this.loadedImg || sprite.frames.length === 0) return;

    const cssW = Math.max(220, Math.floor(canvas.clientWidth || canvas.parentElement?.clientWidth || 340));
    const cssH = Math.max(180, Math.floor(canvas.clientHeight || canvas.parentElement?.clientHeight || 220));
    const dpr = Math.min(2, window.devicePixelRatio || 1);

    const targetW = Math.round(cssW * dpr);
    const targetH = Math.round(cssH * dpr);
    if (canvas.width !== targetW || canvas.height !== targetH) {
      canvas.width = targetW;
      canvas.height = targetH;
    }

    const ctx = canvas.getContext('2d');
    if (!ctx) return;

    ctx.save();
    ctx.scale(dpr, dpr);
    ctx.clearRect(0, 0, cssW, cssH);
    this.drawBackdrop(ctx, cssW, cssH);

    const active = this.getActiveAction();

    // 1. Layer 2 Fix Frame mode
    if (this.maskMode && !this.viewingAtlas && active?.chromaPngPath && this.loadedChromaImg) {
      const cols = Math.max(1, active.chromaCols || sprite.cols || 1);
      const rows = Math.max(1, active.chromaRows || 1);
      const cw = Math.max(1, Math.floor(this.loadedChromaImg.naturalWidth / cols));
      const ch = Math.max(1, Math.floor(this.loadedChromaImg.naturalHeight / rows));
      const colIdx = this.selectedFrameIndex % cols;
      const rowIdx = Math.floor(this.selectedFrameIndex / cols);
      const scale = Math.min((cssW - 16) / cw, (cssH - 16) / ch);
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

    // 2. Layer 2 full Chroma Sheet view
    if (this.previewLayer === 'chroma' && !this.viewingAtlas && active?.chromaPngPath && this.loadedChromaImg) {
      const sw = Math.max(1, this.loadedChromaImg.naturalWidth);
      const sh = Math.max(1, this.loadedChromaImg.naturalHeight);
      const cols = Math.max(1, active.chromaCols || sprite.cols || 1);
      const rows = Math.max(1, active.chromaRows || 1);
      const scale = Math.min((cssW - 12) / sw, (cssH - 12) / sh);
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

    let scale = Math.min((cssW - 24) / Math.max(1, fr.w), (cssH - 24) / Math.max(1, fr.h));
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
      ctx.strokeStyle = 'rgba(59, 130, 246, 0.45)';
      ctx.beginPath();
      ctx.moveTo(cx, dy);
      ctx.lineTo(cx, dy + drawH);
      ctx.stroke();

      const baseY = Math.floor(dy + drawH - 2 * scale) + 0.5;
      ctx.strokeStyle = 'rgba(239, 68, 68, 0.72)';
      ctx.beginPath();
      ctx.moveTo(dx, baseY);
      ctx.lineTo(dx + drawW, baseY);
      ctx.stroke();
      ctx.restore();
    }

    ctx.restore();
  }
}
