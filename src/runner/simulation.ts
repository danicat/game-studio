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
  PlaytestActiveInputs,
  PlaytestInputAction,
  PlaytestSnapshotSummary,
} from './types.ts';

export const NOMINAL_FRAME_MS = 1000 / 60;

export const KEY_CODE_MAP: Record<string, { key: string; keyCode: number }> = {
  ArrowUp: { key: 'ArrowUp', keyCode: 38 },
  ArrowDown: { key: 'ArrowDown', keyCode: 40 },
  ArrowLeft: { key: 'ArrowLeft', keyCode: 37 },
  ArrowRight: { key: 'ArrowRight', keyCode: 39 },
  Space: { key: ' ', keyCode: 32 },
  Enter: { key: 'Enter', keyCode: 13 },
  Escape: { key: 'Escape', keyCode: 27 },
  Tab: { key: 'Tab', keyCode: 9 },
  ShiftLeft: { key: 'Shift', keyCode: 16 },
  ShiftRight: { key: 'Shift', keyCode: 16 },
  ControlLeft: { key: 'Control', keyCode: 17 },
  ControlRight: { key: 'Control', keyCode: 17 },
  AltLeft: { key: 'Alt', keyCode: 18 },
  AltRight: { key: 'Alt', keyCode: 18 },
  Backspace: { key: 'Backspace', keyCode: 8 },
};

export function resolveKeyboardDescriptor(
  code?: string,
  key?: string
): { code: string; key: string; keyCode: number } {
  const cleanCode = (code || '').trim() || (key === ' ' ? 'Space' : key || 'Space');
  const mapped = KEY_CODE_MAP[cleanCode];
  if (mapped) {
    return {
      code: cleanCode,
      key: key && key.length > 0 ? key : mapped.key,
      keyCode: mapped.keyCode,
    };
  }
  if (/^Key([A-Z])$/.test(cleanCode)) {
    const ch = cleanCode.slice(3);
    return {
      code: cleanCode,
      key: key && key.length > 0 ? key : ch.toLowerCase(),
      keyCode: ch.charCodeAt(0),
    };
  }
  if (/^Digit([0-9])$/.test(cleanCode)) {
    const d = cleanCode.slice(5);
    return {
      code: cleanCode,
      key: key && key.length > 0 ? key : d,
      keyCode: d.charCodeAt(0),
    };
  }
  const fallbackKey = key && key.length > 0 ? key : cleanCode;
  return {
    code: cleanCode,
    key: fallbackKey,
    keyCode: fallbackKey.toUpperCase().charCodeAt(0) || 0,
  };
}

export function normalizeMouseButton(button?: number | 'left' | 'middle' | 'right'): number {
  if (typeof button === 'number' && Number.isFinite(button)) {
    return Math.max(0, Math.min(4, Math.floor(button)));
  }
  switch (String(button || 'left').toLowerCase()) {
    case 'middle':
      return 1;
    case 'right':
      return 2;
    default:
      return 0;
  }
}

export function mouseButtonBitmask(button: number): number {
  if (button === 0) return 1;
  if (button === 1) return 4;
  if (button === 2) return 2;
  return 1 << button;
}

export const GAMEPAD_BUTTON_ALIASES: Record<string, number> = {
  a: 0,
  cross: 0,
  south: 0,
  b: 1,
  circle: 1,
  east: 1,
  x: 2,
  square: 2,
  west: 2,
  y: 3,
  triangle: 3,
  north: 3,
  lb: 4,
  l1: 4,
  rb: 5,
  r1: 5,
  lt: 6,
  l2: 6,
  rt: 7,
  r2: 7,
  select: 8,
  back: 8,
  share: 8,
  start: 9,
  options: 9,
  l3: 10,
  r3: 11,
  dpadup: 12,
  up: 12,
  dpaddown: 13,
  down: 13,
  dpadleft: 14,
  left: 14,
  dpadright: 15,
  right: 15,
  home: 16,
  guide: 16,
};

export function resolveGamepadButtonIndex(nameOrIndex: string): number {
  const trimmed = nameOrIndex.trim();
  if (/^\d+$/.test(trimmed)) {
    const idx = Number.parseInt(trimmed, 10);
    return idx >= 0 && idx < 17 ? idx : -1;
  }
  const normalized = trimmed.toLowerCase().replace(/[\s_-]+/g, '');
  const idx = GAMEPAD_BUTTON_ALIASES[normalized];
  return typeof idx === 'number' ? idx : -1;
}

export interface VirtualGamepadState {
  connected: boolean;
  buttons: number[];
  axes: [number, number, number, number];
  timestamp: number;
}

export function createVirtualGamepadState(): VirtualGamepadState {
  return {
    connected: false,
    buttons: new Array<number>(17).fill(0),
    axes: [0, 0, 0, 0],
    timestamp: 0,
  };
}

export function applyGamepadAction(
  state: VirtualGamepadState,
  action: PlaytestInputAction,
  timestampMs: number
): boolean {
  const wasConnected = state.connected;
  const act = (action.action || 'set').toLowerCase();
  if (act === 'reset') {
    state.buttons.fill(0);
    state.axes = [0, 0, 0, 0];
    state.timestamp = timestampMs;
    return false;
  }

  state.connected = true;
  state.timestamp = timestampMs;

  if (action.buttons && typeof action.buttons === 'object') {
    for (const [key, val] of Object.entries(action.buttons)) {
      const idx = resolveGamepadButtonIndex(key);
      if (idx < 0) continue;
      if (act === 'release') {
        state.buttons[idx] = 0;
      } else if (typeof val === 'boolean') {
        state.buttons[idx] = val ? 1 : 0;
      } else if (typeof val === 'number' && Number.isFinite(val)) {
        state.buttons[idx] = Math.max(0, Math.min(1, val));
      } else {
        state.buttons[idx] = act === 'press' ? 1 : 0;
      }
    }
  }

  if (action.axes) {
    if (Array.isArray(action.axes)) {
      for (let i = 0; i < Math.min(4, action.axes.length); i++) {
        const v = Number(action.axes[i]);
        if (Number.isFinite(v)) {
          state.axes[i] = Math.max(-1, Math.min(1, v));
        }
      }
    } else if (typeof action.axes === 'object') {
      const a = action.axes;
      if (typeof a.leftX === 'number' && Number.isFinite(a.leftX)) {
        state.axes[0] = Math.max(-1, Math.min(1, a.leftX));
      }
      if (typeof a.leftY === 'number' && Number.isFinite(a.leftY)) {
        state.axes[1] = Math.max(-1, Math.min(1, a.leftY));
      }
      if (typeof a.rightX === 'number' && Number.isFinite(a.rightX)) {
        state.axes[2] = Math.max(-1, Math.min(1, a.rightX));
      }
      if (typeof a.rightY === 'number' && Number.isFinite(a.rightY)) {
        state.axes[3] = Math.max(-1, Math.min(1, a.rightY));
      }
    }
  }

  return !wasConnected && state.connected;
}

export function snapshotGamepadButtons(state: VirtualGamepadState): Record<string, number> {
  const out: Record<string, number> = {};
  for (let i = 0; i < state.buttons.length; i++) {
    if (state.buttons[i] > 0) {
      out[String(i)] = Number(state.buttons[i].toFixed(3));
    }
  }
  return out;
}

/**
 * Expands a list of relative-frame input actions (with optional `durationFrames`)
 * into a map keyed by relative frame offset (0 .. totalFrames) for deterministic execution.
 */
export function buildInputSchedule(
  inputs: PlaytestInputAction[] | undefined,
  totalFrames: number
): Map<number, PlaytestInputAction[]> {
  const schedule = new Map<number, PlaytestInputAction[]>();
  if (!Array.isArray(inputs) || inputs.length === 0) {
    return schedule;
  }

  const pushAt = (offset: number, item: PlaytestInputAction) => {
    const clamped = Math.max(0, Math.min(totalFrames, Math.floor(offset)));
    let list = schedule.get(clamped);
    if (!list) {
      list = [];
      schedule.set(clamped, list);
    }
    list.push(item);
  };

  for (const raw of inputs) {
    if (!raw || typeof raw !== 'object') continue;
    const startOffset =
      typeof raw.frame === 'number' && Number.isFinite(raw.frame) ? Math.max(0, Math.floor(raw.frame)) : 0;
    const dur =
      typeof raw.durationFrames === 'number' && Number.isFinite(raw.durationFrames)
        ? Math.max(1, Math.floor(raw.durationFrames))
        : 0;

    if (raw.kind === 'key') {
      const act = (raw.action || 'press').toLowerCase();
      if (act === 'press') {
        const holdDur = dur > 0 ? dur : 1;
        pushAt(startOffset, { ...raw, action: 'hold' });
        pushAt(startOffset + holdDur, { ...raw, action: 'release' });
      } else if (act === 'hold' && dur > 0) {
        pushAt(startOffset, { ...raw, action: 'hold' });
        pushAt(startOffset + dur, { ...raw, action: 'release' });
      } else {
        pushAt(startOffset, raw);
      }
      continue;
    }

    if (raw.kind === 'mouse') {
      const act = (raw.action || 'move').toLowerCase();
      if (act === 'click') {
        const holdDur = dur > 0 ? dur : 1;
        pushAt(startOffset, { ...raw, action: 'down' });
        pushAt(startOffset + holdDur, { ...raw, action: 'up' });
      } else if (act === 'down' && dur > 0) {
        pushAt(startOffset, { ...raw, action: 'down' });
        pushAt(startOffset + dur, { ...raw, action: 'up' });
      } else {
        pushAt(startOffset, raw);
      }
      continue;
    }

    if (raw.kind === 'gamepad') {
      const act = (raw.action || 'set').toLowerCase();
      if ((act === 'press' || act === 'set') && dur > 0) {
        pushAt(startOffset, { ...raw, action: 'set' });
        pushAt(startOffset + dur, {
          kind: 'gamepad',
          action: 'release',
          buttons: raw.buttons,
          axes: raw.axes ? [0, 0, 0, 0] : undefined,
        });
      } else {
        pushAt(startOffset, raw);
      }
      continue;
    }

    pushAt(startOffset, raw);
  }

  return schedule;
}

export interface TimelineEntry {
  frameIndex: number;
  action: PlaytestInputAction;
}

export interface StoredSnapshot {
  summary: PlaytestSnapshotSummary;
  stateData: unknown;
  inputHistory: TimelineEntry[];
  activeInputs: PlaytestActiveInputs;
}

export interface FrameHistoryRecord {
  frameIndex: number;
  simTimeMs: number;
  stateData: unknown;
  activeInputs: PlaytestActiveInputs;
  inputHistoryLen: number;
}

function deepClone<T>(value: T): T {
  if (value === undefined || value === null) return value;
  return JSON.parse(JSON.stringify(value)) as T;
}

function slugifySnapshotName(name: string): string {
  const slug = name
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, '-')
    .replace(/^-+|-+$/g, '');
  return slug || 'snapshot';
}

export class SnapshotStore {
  private readonly snapshots = new Map<string, StoredSnapshot>();
  private seq = 0;

  public save(params: {
    name: string;
    notes?: string;
    frameIndex: number;
    simTimeMs: number;
    viewport: { width: number; height: number };
    thumbnailDataUrl?: string;
    stateData: unknown;
    hasStateHook: boolean;
    inputHistory: TimelineEntry[];
    activeInputs: PlaytestActiveInputs;
  }): StoredSnapshot {
    const cleanName = params.name.trim();
    if (!cleanName) {
      throw new Error('Snapshot name is required.');
    }

    // Overwrite existing snapshot with the exact same name (case-insensitive) so repeated
    // saves of "checkpoint-1" stay clean and predictable.
    const existing = this.find(cleanName);
    const id = existing
      ? existing.summary.id
      : `${slugifySnapshotName(cleanName)}-${++this.seq}`;

    const summary: PlaytestSnapshotSummary = {
      id,
      name: cleanName,
      frameIndex: params.frameIndex,
      simTimeMs: Number(params.simTimeMs.toFixed(3)),
      createdAt: new Date().toISOString(),
      notes: params.notes?.trim() || undefined,
      viewport: {
        width: params.viewport.width,
        height: params.viewport.height,
      },
      thumbnailDataUrl: params.thumbnailDataUrl,
      hasStateHook: params.hasStateHook,
    };

    const stored: StoredSnapshot = {
      summary,
      stateData: deepClone(params.stateData),
      inputHistory: params.hasStateHook ? [] : deepClone(params.inputHistory),
      activeInputs: deepClone(params.activeInputs),
    };

    this.snapshots.set(id, stored);
    return stored;
  }

  public find(nameOrId: string): StoredSnapshot | null {
    const needle = nameOrId.trim();
    if (!needle) return null;
    const direct = this.snapshots.get(needle);
    if (direct) return direct;
    const lower = needle.toLowerCase();
    for (const snap of this.snapshots.values()) {
      if (snap.summary.name.toLowerCase() === lower || snap.summary.id.toLowerCase() === lower) {
        return snap;
      }
    }
    return null;
  }

  public list(includeThumbnails = true): PlaytestSnapshotSummary[] {
    const out: PlaytestSnapshotSummary[] = [];
    for (const snap of this.snapshots.values()) {
      const copy = { ...snap.summary, viewport: { ...snap.summary.viewport } };
      if (!includeThumbnails) {
        delete copy.thumbnailDataUrl;
      }
      out.push(copy);
    }
    return out;
  }

  public delete(nameOrId: string): boolean {
    const found = this.find(nameOrId);
    if (!found) return false;
    return this.snapshots.delete(found.summary.id);
  }

  public clear(): void {
    this.snapshots.clear();
  }

  public exportAll(): { seq: number; snapshots: StoredSnapshot[] } {
    return {
      seq: this.seq,
      snapshots: deepClone(Array.from(this.snapshots.values())),
    };
  }

  public importAll(data: { seq?: number; snapshots?: StoredSnapshot[] } | null | undefined): void {
    this.snapshots.clear();
    if (!data || typeof data !== 'object') return;
    if (typeof data.seq === 'number' && Number.isFinite(data.seq) && data.seq >= 0) {
      this.seq = Math.floor(data.seq);
    }
    if (Array.isArray(data.snapshots)) {
      for (const raw of data.snapshots) {
        if (raw && raw.summary && typeof raw.summary.id === 'string' && raw.summary.id) {
          this.snapshots.set(raw.summary.id, deepClone(raw));
        }
      }
    }
  }
}

export class FrameHistoryBuffer {
  private readonly maxEntries: number;
  private entries: FrameHistoryRecord[] = [];

  constructor(maxEntries = 600) {
    this.maxEntries = Math.max(10, maxEntries);
  }

  public push(record: FrameHistoryRecord): void {
    // Drop any future records if we rewound and started a new branch.
    while (this.entries.length > 0 && this.entries[this.entries.length - 1].frameIndex >= record.frameIndex) {
      this.entries.pop();
    }
    this.entries.push({
      frameIndex: record.frameIndex,
      simTimeMs: record.simTimeMs,
      stateData: deepClone(record.stateData),
      activeInputs: deepClone(record.activeInputs),
      inputHistoryLen: record.inputHistoryLen,
    });
    if (this.entries.length > this.maxEntries) {
      this.entries.splice(0, this.entries.length - this.maxEntries);
    }
  }

  public findClosestAtOrBefore(targetFrame: number): FrameHistoryRecord | null {
    for (let i = this.entries.length - 1; i >= 0; i--) {
      if (this.entries[i].frameIndex <= targetFrame) {
        return {
          ...this.entries[i],
          stateData: deepClone(this.entries[i].stateData),
          activeInputs: deepClone(this.entries[i].activeInputs),
        };
      }
    }
    return null;
  }

  public truncateAfter(frameIndex: number): void {
    while (this.entries.length > 0 && this.entries[this.entries.length - 1].frameIndex > frameIndex) {
      this.entries.pop();
    }
  }

  public clear(): void {
    this.entries = [];
  }
}
