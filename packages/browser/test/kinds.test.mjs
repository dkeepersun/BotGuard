// node --test packages/browser/test/*.test.mjs
import { test, beforeEach, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { $, flush, gateway, layout, setup, solveAll, solutions, state, teardown, tick, widget } from './harness.mjs';

beforeEach(setup);
afterEach(teardown);

const pointer = (target, type, x, y, t, id = 1) => {
  const e = new PointerEvent(type, { pointerId: id, clientX: x, clientY: y, pointerType: 'touch', button: 0, isPrimary: true, bubbles: true, cancelable: true });
  Object.defineProperty(e, 'timeStamp', { value: t });
  target.dispatchEvent(e);
};

test('jigsaw: dropping one tile on another swaps them and answers with the pair and the path', async () => {
  gateway.kind = 'jigsaw';
  const el = widget();
  el.verify().catch(() => {});
  await flush();
  assert.equal(state(el), 'puzzle');
  assert.equal($(el, '.jigsaw-ui').hidden, false);
  assert.equal($(el, '.slider-ui').hidden, true);
  const stage = $(el, '.jstage');
  const tiles = stage.querySelectorAll('.tile');
  assert.equal(tiles.length, 8);
  const before1 = tiles[1].style.backgroundPosition, before6 = tiles[6].style.backgroundPosition;
  // Tile 1 is (120, 50); tile 6 is (200, 150). Dropping on itself does nothing.
  pointer(stage, 'pointerdown', 120, 50, 0);
  pointer(stage, 'pointerup', 122, 52, 300);
  assert.match($(el, '.msg').textContent, /另一块/);
  assert.equal(solutions().length, 0);
  pointer(stage, 'pointerdown', 120, 50, 1000);
  for (let i = 1; i <= 30; i++) {
    const p = i / 30, e = p * p * (3 - 2 * p);
    pointer(stage, 'pointermove', 120 + 80 * e + Math.sin(i) * 2, 50 + 100 * e, 1000 + i * 14);
  }
  assert.ok(tiles[1].classList.contains('lifted'));
  assert.ok(tiles[6].classList.contains('over'), 'the drop target is highlighted');
  pointer(stage, 'pointerup', 200, 150, 1440);
  assert.equal(tiles[1].style.backgroundPosition, before6, 'tiles swap on screen');
  assert.equal(tiles[6].style.backgroundPosition, before1);
  await solveAll();
  const { answer, signals } = solutions()[0].body;
  assert.deepEqual(answer.swap, [1, 6]);
  assert.ok(answer.trajectory.length >= 8);
  assert.deepEqual(answer.trajectory[0], [0, 120, 50]);
  assert.deepEqual(answer.trajectory.at(-1).slice(1), [200, 150]);
  assert.equal(signals.pointer_type, 'touch');
  assert.equal(state(el), 'verified');
});

test('click_icon shows the icon strip; other click kinds do not', async () => {
  gateway.kind = 'click_icon';
  const el = widget();
  el.verify().catch(() => {});
  await flush();
  const img = $(el, '.prompt-img');
  assert.equal(img.hidden, false);
  assert.equal(img.getAttribute('src'), 'data:image/png;base64,AA==');
  assert.equal($(el, '.click-ui').hidden, false);
  assert.equal($(el, '.jigsaw-ui').hidden, true);
  const stage = $(el, '.cstage');
  pointer(stage, 'pointerdown', 60, 50, 900);
  pointer(stage, 'pointerdown', 200, 120, 1800);
  tick(300); // the last mark shows briefly before submitting
  await solveAll();
  assert.equal(solutions()[0].body.answer.clicks.length, 2);

  gateway.kind = 'spatial';
  const original = gateway.challenge;
  gateway.challenge = () => ({ ...original(), click: { width: 320, height: 200, image: 'data:,', prompt: '依次点击：①…', targets: 2 } });
  el.reset();
  el.verify().catch(() => {});
  await flush();
  assert.equal(img.hidden, true);
  assert.match($(el, '.prompt').textContent, /依次点击/);

  gateway.kind = 'clock';
  gateway.challenge = () => ({ ...original(), click: { width: 320, height: 200, image: 'data:,', prompt: '请依次点击：显示 3:40 的时钟、显示 8:15 的时钟', targets: 2 } });
  el.reset();
  el.verify().catch(() => {});
  await flush();
  assert.equal($(el, '.click-ui').hidden, false);
  assert.match($(el, '.prompt').textContent, /3:40/);
  gateway.challenge = original;
});

test('grid kinds: clicks toggle cells, Confirm submits every toggle with its moves', async () => {
  gateway.kind = 'grid_count';
  const el = widget();
  el.verify().catch(() => {});
  await flush();
  assert.equal(state(el), 'puzzle');
  assert.equal($(el, '.click-ui').hidden, false);
  assert.equal($(el, '.cells').hidden, false);
  assert.equal($(el, '.prompt-img').hidden, true);
  assert.match($(el, '.prompt').textContent, /三角形/);
  const stage = $(el, '.cstage');
  const cells = $(el, '.cells').querySelectorAll('.cell');
  const confirm = $(el, '.confirm');
  assert.equal(cells.length, 9);
  assert.equal(confirm.disabled, true, 'nothing selected yet');
  pointer(stage, 'pointermove', 40, 30, 500);
  pointer(stage, 'pointerdown', 50, 30, 900); // cell 0
  pointer(stage, 'pointerdown', 160, 100, 1700); // cell 4
  pointer(stage, 'pointerdown', 165, 105, 2300); // cell 4 again: unselected
  pointer(stage, 'pointerdown', 270, 170, 3100); // cell 8
  assert.ok(cells[0].classList.contains('on') && cells[8].classList.contains('on'));
  assert.ok(!cells[4].classList.contains('on'));
  assert.equal(solutions().length, 0, 'nothing is sent before Confirm');
  confirm.click();
  await solveAll();
  const { answer } = solutions()[0].body;
  assert.equal(answer.clicks.length, 4);
  assert.deepEqual(answer.clicks.map((c) => c.slice(1)), [[50, 30], [160, 100], [165, 105], [270, 170]]);
  assert.deepEqual(answer.moves_between, [1, 0, 0, 0]);
  assert.equal(state(el), 'verified');

  // Mirror shows the reference picture; plain click kinds hide the grid again.
  gateway.kind = 'mirror';
  const original = gateway.challenge;
  gateway.challenge = () => ({ ...original(), grid: { width: 320, height: 200, image: 'data:,', prompt: '请选出所有与示例互为镜像的图形', prompt_image: 'data:image/png;base64,AA==', rows: 2, cols: 4 } });
  el.reset();
  el.verify().catch(() => {});
  await flush();
  assert.equal($(el, '.prompt-img').hidden, false);
  assert.ok($(el, '.prompt-img').classList.contains('ref'));
  assert.equal($(el, '.cells').querySelectorAll('.cell').length, 8);
  gateway.challenge = original;
  gateway.kind = 'click_text';
  el.reset();
  el.verify().catch(() => {});
  await flush();
  assert.equal($(el, '.cells').hidden, true);
  assert.equal($(el, '.confirm').hidden, true);
});

test('click and grid kinds record downsampled image-scaled pointer path, cap at 120, and clear on reset', async () => {
  gateway.kind = 'click_shape';
  layout.stageWidth = 160; // half of 320x200 image -> client (x, y) scales by 2x
  const el = widget();
  el.verify().catch(() => {});
  await flush();
  const stage = $(el, '.cstage');
  const clear = $(el, '.clear');

  // Initial moves + click, then clear: pre-clear path must be wiped.
  pointer(stage, 'pointermove', 10, 15, 100);
  pointer(stage, 'pointermove', 30, 40, 130);
  pointer(stage, 'pointerdown', 30, 40, 200);
  clear.click();

  // Sub-16ms moves (505, 515) must be skipped; >=16ms moves recorded and scaled 2x.
  pointer(stage, 'pointermove', 20, 25, 500);
  pointer(stage, 'pointermove', 22, 26, 505); // +5 ms (< 16 ms): skipped
  pointer(stage, 'pointermove', 24, 27, 515); // +15 ms (< 16 ms): skipped
  pointer(stage, 'pointermove', 25, 30, 516); // +16 ms: kept -> (50, 60)
  pointer(stage, 'pointerdown', 30, 35, 600);
  pointer(stage, 'pointermove', 80, 60, 900); // kept -> (160, 120)
  pointer(stage, 'pointerdown', 100, 75, 1200);
  tick(300);
  await solveAll();

  const clickAns = solutions()[0].body.answer;
  assert.equal(clickAns.path.length, 3);
  assert.deepEqual(clickAns.path.map((p) => p.slice(1)), [[40, 50], [50, 60], [160, 120]]);
  for (let i = 1; i < clickAns.path.length; i++) {
    assert.ok(clickAns.path[i][0] - clickAns.path[i - 1][0] >= 16);
  }
  assert.deepEqual(clickAns.moves_between, [4, 1]);

  // New grid puzzle after widget.reset(): old path is gone and 300 moves cap at <= 120 samples.
  gateway.kind = 'grid_count';
  layout.stageWidth = 320;
  el.reset();
  el.verify().catch(() => {});
  await flush();
  for (let i = 0; i < 300; i++) {
    pointer(stage, 'pointermove', 10 + (i % 250), 20 + (i % 150), 1000 + i * 20);
  }
  pointer(stage, 'pointerdown', 50, 30, 7200);
  $(el, '.confirm').click();
  await solveAll();

  const gridAns = solutions()[1].body.answer;
  assert.ok(gridAns.path.length > 0 && gridAns.path.length <= 120, `path length ${gridAns.path.length}`);
  assert.ok(gridAns.path[0][0] < gridAns.path.at(-1)[0]);
  for (let i = 1; i < gridAns.path.length; i++) {
    assert.ok(gridAns.path[i][0] - gridAns.path[i - 1][0] >= 16);
  }
});

test('non-uniform scaleX/scaleY and pre-index round1(clamp) prevent 320.0 OUTSIDE and seam-rounding splits across click, grid, and jigsaw', async () => {
  // 1. Grid (3x3 on 320x200) stretched non-uniformly to 160x100 vs 240x100 (scaleX = 0.75, scaleY = 0.5).
  gateway.kind = 'grid_count';
  const el = widget();
  // Verify CSS fallbacks (.jstage 100% and .cstage .cell.on color-mix).
  const cssText = el.shadowRoot.querySelector('style').textContent;
  assert.match(cssText, /\.jstage\s*\{\s*height:\s*calc\(min\(100%,/);
  assert.doesNotMatch(cssText, /min\(100vw,\s*var\(--bg-img-h\)/);
  assert.match(cssText, /\.cstage\s+\.cell\.on\s*\{\s*background:\s*color-mix\(in srgb,\s*var\(--bg-accent\)/);

  el.verify().catch(() => {});
  await flush();
  const cstage = $(el, '.cstage');
  const panel = $(el, '.panel');
  cstage.getBoundingClientRect = () => ({ left: 10, top: 20, width: 240, height: 100, right: 250, bottom: 120 });
  const cells = $(el, '.cells').querySelectorAll('.cell');

  // Panel pre-move outside .cstage before first grid click must increment moves_between[0].
  pointer(panel, 'pointermove', 5, 5, 400);
  pointer(panel, 'pointermove', 8, 12, 440);

  // Seam boundary test: rawX = 106.66 -> round1(106.66) = 106.7 >= 320/3 (106.6667), so BOTH client & server must toggle cell 1 (not cell 0!).
  // clientX = 10 + 106.66 * 0.75 = 89.995, clientY = 20 + 30 * 0.5 = 35 -> rawY = 30.
  pointer(cstage, 'pointerdown', 89.995, 35, 900);
  assert.equal(cells[0].classList.contains('on'), false, 'must not split cell 0 on client vs cell 1 on server');
  assert.equal(cells[1].classList.contains('on'), true, 'rounded 106.7 selects cell 1 on both client and server');

  // Exact right-bottom border click: clientX = 250 (rawX = 320.0), clientY = 120 (rawY = 200.0) -> clamped to (319.9, 199.9) in cell 8!
  pointer(cstage, 'pointerdown', 250, 120, 1750);
  assert.equal(cells[8].classList.contains('on'), true);
  $(el, '.confirm').click();
  await solveAll();

  const gridAns = solutions()[0].body.answer;
  assert.deepEqual(gridAns.moves_between, [2, 0]);
  assert.deepEqual(gridAns.clicks.map((c) => c.slice(1)), [[106.7, 30], [319.9, 199.9]]);

  // 2. Jigsaw (2x4 on 320x200 -> 80x100 tiles) with non-uniform 240x100 rect:
  // Grab at rawX = 79.96 (rounds to 80.0 -> tile 1, not tile 0) and drop at right-bottom border (320.0, 200.0 -> clamped 319.9, 199.9 -> tile 7).
  gateway.kind = 'jigsaw';
  el.reset();
  el.verify().catch(() => {});
  await flush();
  const jstage = $(el, '.jstage');
  jstage.getBoundingClientRect = () => ({ left: 0, top: 0, width: 240, height: 100, right: 240, bottom: 100 });
  pointer(jstage, 'pointerdown', 79.96 * 0.75, 40 * 0.5, 1000);
  for (let i = 1; i <= 12; i++) {
    const p = i / 12;
    pointer(jstage, 'pointermove', (80 + 240 * p) * 0.75, (40 + 160 * p) * 0.5, 1000 + i * 25);
  }
  pointer(jstage, 'pointerup', 240, 100, 1340);
  await solveAll();

  const jigAns = solutions()[1].body.answer;
  assert.deepEqual(jigAns.swap, [1, 7], '80.0 starts in tile 1 and 319.9x199.9 lands in tile 7');
  assert.deepEqual(jigAns.trajectory[0].slice(1), [80, 40]);
  assert.deepEqual(jigAns.trajectory.at(-1).slice(1), [319.9, 199.9]);
});
