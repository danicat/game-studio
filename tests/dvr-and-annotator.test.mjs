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
  BugAnnotator,
  QA_COLOR_SWATCHES,
  hexToRgba
} from '../src/engine/BugAnnotator.ts';
import { detectActiveViewportBounds } from '../src/engine/ViewportBounds.ts';

test('BugAnnotator: manages shape history (add / undo / redo / clear) without mutation leaks', () => {
  let historyNotifications = 0;
  const annotator = new BugAnnotator({
    width: 640,
    height: 360,
    onHistoryChange: () => {
      historyNotifications++;
    }
  });

  assert.equal(annotator.canUndo(), false);
  assert.equal(annotator.canRedo(), false);
  assert.equal(annotator.getShapes().length, 0);

  const boxShape = {
    id: 'box-1',
    type: 'box',
    color: QA_COLOR_SWATCHES[0].hex,
    strokeWidth: 3,
    x: 100,
    y: 120,
    width: 80,
    height: 60
  };
  annotator.addShape(boxShape);

  assert.equal(annotator.getShapes().length, 1);
  assert.equal(annotator.canUndo(), true);
  assert.equal(annotator.canRedo(), false);
  assert.equal(historyNotifications, 1);

  const arrowShape = {
    id: 'arrow-1',
    type: 'arrow',
    color: QA_COLOR_SWATCHES[1].hex,
    strokeWidth: 3,
    startX: 40,
    startY: 40,
    endX: 95,
    endY: 115
  };
  annotator.addShape(arrowShape);

  const textShape = annotator.addTextAnnotation(200, 150, 'Collider offset by 6px');
  assert.ok(textShape);
  assert.equal(annotator.getShapes().length, 3);

  // Undo text annotation
  assert.equal(annotator.undo(), true);
  assert.equal(annotator.getShapes().length, 2);
  assert.equal(annotator.canRedo(), true);

  // Undo arrow annotation
  assert.equal(annotator.undo(), true);
  assert.equal(annotator.getShapes().length, 1);
  assert.equal(annotator.getShapes()[0].id, 'box-1');

  // Redo arrow annotation
  assert.equal(annotator.redo(), true);
  assert.equal(annotator.getShapes().length, 2);
  assert.equal(annotator.getShapes()[1].id, 'arrow-1');

  // Adding a new pen shape after undo clears the redo stack
  annotator.addShape({
    id: 'pen-1',
    type: 'pen',
    color: QA_COLOR_SWATCHES[2].hex,
    strokeWidth: 3,
    points: [
      { x: 10, y: 10 },
      { x: 20, y: 25 }
    ]
  });
  assert.equal(annotator.canRedo(), false);
  assert.equal(annotator.getShapes().length, 3);

  // Clear all annotations (and verify clear itself is undoable!)
  annotator.clearAnnotations();
  assert.equal(annotator.getShapes().length, 0);
  assert.equal(annotator.canUndo(), true);

  assert.equal(annotator.undo(), true);
  assert.equal(annotator.getShapes().length, 3);
});

test('BugAnnotator: exports composite PNG dataUrl combining baseCanvas and vector shapes', () => {
  const ops = [];
  const fakeBaseCanvas = { width: 640, height: 360 };
  const fakeOffscreenCanvas = {
    width: 0,
    height: 0,
    getContext(type) {
      assert.equal(type, '2d');
      return {
        save() { ops.push('save'); },
        restore() { ops.push('restore'); },
        beginPath() { ops.push('beginPath'); },
        closePath() { ops.push('closePath'); },
        moveTo(x, y) { ops.push(`moveTo:${x},${y}`); },
        lineTo(x, y) { ops.push(`lineTo:${Math.round(x)},${Math.round(y)}`); },
        stroke() { ops.push('stroke'); },
        fill() { ops.push('fill'); },
        fillRect(x, y, w, h) { ops.push(`fillRect:${x},${y},${w},${h}`); },
        strokeRect(x, y, w, h) { ops.push(`strokeRect:${x},${y},${w},${h}`); },
        roundRect(x, y, w, h) { ops.push(`roundRect:${x},${y},${w},${h}`); },
        fillText(text) { ops.push(`fillText:${text}`); },
        measureText(text) { return { width: text.length * 7 }; },
        drawImage(src, x, y, w, h) {
          assert.equal(src, fakeBaseCanvas);
          ops.push(`drawImage:${x},${y},${w},${h}`);
        }
      };
    },
    toDataURL(mime) {
      assert.equal(mime, 'image/png');
      return 'data:image/png;base64,COMPOSITE_OK';
    }
  };

  const annotator = new BugAnnotator({
    baseCanvas: fakeBaseCanvas,
    width: 640,
    height: 360
  });

  annotator.addShape({
    id: 'b1',
    type: 'box',
    color: '#EF4444',
    strokeWidth: 3,
    x: 50,
    y: 60,
    width: 100,
    height: 80
  });
  annotator.addTextAnnotation(120, 90, 'Sprite clipping');

  const dataUrl = annotator.exportCompositeDataUrl(fakeOffscreenCanvas);
  assert.equal(dataUrl, 'data:image/png;base64,COMPOSITE_OK');
  assert.ok(ops.includes('drawImage:0,0,640,360'));
  assert.ok(ops.includes('fillRect:50,60,100,80'));
  assert.ok(ops.includes('fillText:Sprite clipping'));
  assert.equal(hexToRgba('#EF4444', 0.14), 'rgba(239, 68, 68, 0.14)');
});

test('ViewportBounds: detectActiveViewportBounds crops transparent and black letterbox bars to true game resolution', () => {
  const fullW = 480;
  const fullH = 625;
  const gameY = 177;
  const gameH = 270;

  // 1. Transparent letterbox bars (alpha=0 outside 480x270 game viewport)
  const alphaRgba = new Uint8ClampedArray(fullW * fullH * 4);
  for (let y = gameY; y < gameY + gameH; y++) {
    for (let x = 0; x < fullW; x++) {
      const idx = (y * fullW + x) * 4;
      alphaRgba[idx] = 0;
      alphaRgba[idx + 1] = 0;
      alphaRgba[idx + 2] = 0;
      alphaRgba[idx + 3] = 255; // even pure-black game pixels have alpha=255
    }
  }
  const alphaCrop = detectActiveViewportBounds(alphaRgba, fullW, fullH);
  assert.deepEqual(alphaCrop, { x: 0, y: gameY, width: fullW, height: gameH });

  // 2. Opaque black letterbox bars (alpha=255 everywhere, rgb(0,0,0) outside game viewport)
  const blackRgba = new Uint8ClampedArray(fullW * fullH * 4);
  for (let i = 0; i < fullW * fullH; i++) {
    blackRgba[i * 4 + 3] = 255;
  }
  for (let y = gameY; y < gameY + gameH; y++) {
    for (let x = 0; x < fullW; x++) {
      const idx = (y * fullW + x) * 4;
      blackRgba[idx] = 16;
      blackRgba[idx + 1] = 23;
      blackRgba[idx + 2] = 38;
    }
  }
  const blackCrop = detectActiveViewportBounds(blackRgba, fullW, fullH);
  assert.deepEqual(blackCrop, { x: 0, y: gameY, width: fullW, height: gameH });

  // 3. Centered retro 320x224 viewport inside padded 1610x1894 side-pane canvas
  const paneW = 1610;
  const paneH = 1894;
  const retroX = 645;
  const retroY = 835;
  const retroW = 320;
  const retroH = 224;
  const paddedRgba = new Uint8ClampedArray(paneW * paneH * 4);
  for (let i = 0; i < paneW * paneH; i++) {
    paddedRgba[i * 4 + 3] = 255;
  }
  for (let y = retroY; y < retroY + retroH; y++) {
    for (let x = retroX; x < retroX + retroW; x++) {
      const idx = (y * paneW + x) * 4;
      paddedRgba[idx] = 40;
      paddedRgba[idx + 1] = 180;
      paddedRgba[idx + 2] = 90;
    }
  }
  const retroCrop = detectActiveViewportBounds(paddedRgba, paneW, paneH);
  assert.deepEqual(retroCrop, { x: retroX, y: retroY, width: retroW, height: retroH });
});

test('BugAnnotator: rescales shapes and history on dimension changes and supports scaled loadBaseFromCanvas', () => {
  let smoothingFlag = true;
  let lastDraw = null;
  const fakeBaseCanvas = {
    width: 320,
    height: 224,
    getContext() {
      return {
        set imageSmoothingEnabled(v) { smoothingFlag = v; },
        get imageSmoothingEnabled() { return smoothingFlag; },
        clearRect() {},
        drawImage(src, x, y, w, h) {
          lastDraw = { src, x, y, w, h };
        }
      };
    }
  };
  const annotator = new BugAnnotator({
    baseCanvas: fakeBaseCanvas,
    width: 320,
    height: 224
  });

  annotator.addShape({
    id: 'b1',
    type: 'box',
    color: '#EF4444',
    strokeWidth: 3,
    x: 10,
    y: 20,
    width: 40,
    height: 30
  });
  annotator.addShape({
    id: 'a1',
    type: 'arrow',
    color: '#FACC15',
    strokeWidth: 3,
    startX: 5,
    startY: 10,
    endX: 50,
    endY: 60
  });
  annotator.addShape({
    id: 'p1',
    type: 'pen',
    color: '#06B6D4',
    strokeWidth: 3,
    points: [{ x: 12, y: 14 }, { x: 24, y: 28 }]
  });
  annotator.addTextAnnotation(100, 50, 'Hitbox');

  // Undo text so redoStack also holds a shape
  assert.equal(annotator.undo(), true);

  // Load native 320x224 canvas into 3x scaled 960x672 coordinate space
  const nativeLiveCanvas = { width: 320, height: 224 };
  annotator.loadBaseFromCanvas(nativeLiveCanvas, 960, 672);

  assert.deepEqual(annotator.getDimensions(), { width: 960, height: 672 });
  assert.equal(smoothingFlag, false);
  assert.deepEqual(lastDraw, { src: nativeLiveCanvas, x: 0, y: 0, w: 960, h: 672 });

  const shapes = annotator.getShapes();
  assert.equal(shapes.length, 3);
  assert.deepEqual(
    { x: shapes[0].x, y: shapes[0].y, w: shapes[0].width, h: shapes[0].height },
    { x: 30, y: 60, w: 120, h: 90 }
  );
  assert.deepEqual(
    { sx: shapes[1].startX, sy: shapes[1].startY, ex: shapes[1].endX, ey: shapes[1].endY },
    { sx: 15, sy: 30, ex: 150, ey: 180 }
  );
  assert.deepEqual(shapes[2].points, [{ x: 36, y: 42 }, { x: 72, y: 84 }]);

  // Redo restores the text annotation at scaled coordinates as well
  assert.equal(annotator.redo(), true);
  const afterRedo = annotator.getShapes();
  assert.equal(afterRedo.length, 4);
  assert.equal(afterRedo[3].x, 300);
  assert.equal(afterRedo[3].y, 150);
});
