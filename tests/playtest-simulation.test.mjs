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

import test from 'node:test';
import assert from 'node:assert/strict';

import {
  applyGamepadAction,
  buildInputSchedule,
  createVirtualGamepadState,
  FrameHistoryBuffer,
  mouseButtonBitmask,
  normalizeMouseButton,
  resolveGamepadButtonIndex,
  resolveKeyboardDescriptor,
  snapshotGamepadButtons,
  SnapshotStore,
} from '../src/runner/simulation.ts';
import { parseRunnerBootstrapConfig } from '../src/runner/types.ts';

test('resolveKeyboardDescriptor maps named keys, letters, digits, and fallbacks', () => {
  assert.deepEqual(resolveKeyboardDescriptor('ArrowRight'), {
    code: 'ArrowRight',
    key: 'ArrowRight',
    keyCode: 39,
  });
  assert.deepEqual(resolveKeyboardDescriptor('Space'), {
    code: 'Space',
    key: ' ',
    keyCode: 32,
  });
  assert.deepEqual(resolveKeyboardDescriptor('KeyD'), {
    code: 'KeyD',
    key: 'd',
    keyCode: 68,
  });
  assert.deepEqual(resolveKeyboardDescriptor('Digit5'), {
    code: 'Digit5',
    key: '5',
    keyCode: 53,
  });
});

test('mouse and gamepad helpers normalize buttons, bitmasks, and analog axes', () => {
  assert.equal(normalizeMouseButton('left'), 0);
  assert.equal(normalizeMouseButton('middle'), 1);
  assert.equal(normalizeMouseButton('right'), 2);
  assert.equal(mouseButtonBitmask(0), 1);
  assert.equal(mouseButtonBitmask(1), 4);
  assert.equal(mouseButtonBitmask(2), 2);

  assert.equal(resolveGamepadButtonIndex('a'), 0);
  assert.equal(resolveGamepadButtonIndex('dpad_right'), 15);
  assert.equal(resolveGamepadButtonIndex('start'), 9);
  assert.equal(resolveGamepadButtonIndex('unknown_btn'), -1);

  const gp = createVirtualGamepadState();
  const newlyConnected = applyGamepadAction(
    gp,
    {
      kind: 'gamepad',
      action: 'set',
      buttons: { a: true, rt: 0.75 },
      axes: { leftX: 0.8, leftY: -2.0 },
    },
    100
  );
  assert.equal(newlyConnected, true);
  assert.equal(gp.connected, true);
  assert.equal(gp.axes[0], 0.8);
  assert.equal(gp.axes[1], -1);
  assert.deepEqual(snapshotGamepadButtons(gp), { '0': 1, '7': 0.75 });

  applyGamepadAction(gp, { kind: 'gamepad', action: 'reset' }, 116);
  assert.deepEqual(snapshotGamepadButtons(gp), {});
  assert.deepEqual(gp.axes, [0, 0, 0, 0]);
});

test('buildInputSchedule expands press, hold+duration, click, and gamepad durations cleanly', () => {
  const schedule = buildInputSchedule(
    [
      { kind: 'key', action: 'press', code: 'Space', frame: 2, durationFrames: 4 },
      { kind: 'mouse', action: 'click', x: 100, y: 120, frame: 5 },
      { kind: 'gamepad', action: 'press', buttons: { a: true }, axes: [1, 0, 0, 0], frame: 1, durationFrames: 3 },
    ],
    20
  );

  assert.equal(schedule.get(2)?.[0]?.action, 'hold');
  assert.equal(schedule.get(6)?.[0]?.action, 'release');
  assert.equal(schedule.get(5)?.[0]?.action, 'down');
  assert.equal(schedule.get(6)?.[1]?.action, 'up');
  assert.equal(schedule.get(1)?.[0]?.action, 'set');
  assert.equal(schedule.get(4)?.[0]?.action, 'release');
});

test('SnapshotStore saves, overwrites by name, lists with optional thumbnails, and deletes cleanly', () => {
  const store = new SnapshotStore();
  const emptyInputs = {
    keys: ['ArrowRight'],
    mouse: { x: 10, y: 20, buttons: 0 },
    gamepad: { connected: false, buttons: {}, axes: [0, 0, 0, 0] },
  };

  const first = store.save({
    name: 'before-jump',
    notes: 'Right before gap',
    frameIndex: 30,
    simTimeMs: 500,
    viewport: { width: 640, height: 360 },
    thumbnailDataUrl: 'data:image/png;base64,AAA',
    stateData: { playerX: 200 },
    hasStateHook: true,
    inputHistory: [],
    activeInputs: emptyInputs,
  });
  assert.equal(first.summary.name, 'before-jump');
  assert.equal(store.find('BEFORE-JUMP')?.summary.id, first.summary.id);

  // Overwriting by same name preserves ID and updates frame
  const updated = store.save({
    name: 'before-jump',
    frameIndex: 45,
    simTimeMs: 750,
    viewport: { width: 640, height: 360 },
    thumbnailDataUrl: 'data:image/png;base64,BBB',
    stateData: { playerX: 260 },
    hasStateHook: true,
    inputHistory: [],
    activeInputs: emptyInputs,
  });
  assert.equal(updated.summary.id, first.summary.id);
  assert.equal(store.list(true).length, 1);
  assert.equal(store.list(false)[0].thumbnailDataUrl, undefined);

  assert.equal(store.delete('before-jump'), true);
  assert.equal(store.delete('before-jump'), false);
  assert.equal(store.list().length, 0);
});

test('FrameHistoryBuffer stores frame states, truncates future branches on rewind, and caps size', () => {
  const buf = new FrameHistoryBuffer(10);
  const baseInputs = {
    keys: [],
    mouse: { x: 0, y: 0, buttons: 0 },
    gamepad: { connected: false, buttons: {}, axes: [0, 0, 0, 0] },
  };

  for (let i = 0; i < 15; i++) {
    buf.push({
      frameIndex: i,
      simTimeMs: i * 16.6667,
      stateData: { x: i * 10 },
      activeInputs: baseInputs,
      inputHistoryLen: i,
    });
  }

  // Ring buffer kept frames 5..14
  assert.equal(buf.findClosestAtOrBefore(4), null);
  assert.deepEqual(buf.findClosestAtOrBefore(10)?.stateData, { x: 100 });

  // Truncate after frame 8 (simulating rewind + new branch)
  buf.truncateAfter(8);
  assert.equal(buf.findClosestAtOrBefore(12)?.frameIndex, 8);
});

test('parseRunnerBootstrapConfig parses initialPaused, pacingMode, and clamped pace', () => {
  const cfg = parseRunnerBootstrapConfig(
    JSON.stringify({
      runnerId: 2,
      demoMode: true,
      initialPaused: true,
      pacingMode: 'headless',
      pace: 0.5,
    })
  );
  assert.equal(cfg.initialPaused, true);
  assert.equal(cfg.pacingMode, 'headless');
  assert.equal(cfg.pace, 0.5);
});
