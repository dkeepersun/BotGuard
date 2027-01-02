// node --test packages/browser/test/*.test.mjs
import { test, beforeEach, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { $, challenges, flush, gateway, setup, solveAll, solutions, state, teardown, tick, until, widget } from './harness.mjs';
import { classifyChallenge, VERSION } from '../src/botguard.js';
import { sealSignals } from '../src/signals.js';
import { yieldToMain } from '../src/solver.js';

beforeEach(setup);
afterEach(teardown);

const pointer = (target, type, x, y, t, id = 1) => {
  const e = new PointerEvent(type, { pointerId: id, clientX: x, clientY: y, pointerType: 'touch', button: 0, isPrimary: true, bubbles: true, cancelable: true });
  Object.defineProperty(e, 'timeStamp', { value: t });
  target.dispatchEvent(e);
};

test('VERSION is 0.7.0 and classifyChallenge falls back to payload shape for unknown future kinds', () => {
  assert.equal(VERSION, '0.7.0');
  assert.equal(classifyChallenge({ kind: 'slider_orbit', orbit: {} }), 'orbit');
  assert.equal(classifyChallenge({ kind: 'motion', click: {} }), 'click');
  assert.equal(classifyChallenge({ kind: 'slit_scan', click: {} }), 'click');
  assert.equal(classifyChallenge({ kind: 'shadow_anomaly', click: {} }), 'click');
  assert.equal(classifyChallenge({ kind: 'hybrid_pop', click: {} }), 'click');
  assert.equal(classifyChallenge({ kind: 'gabor_pop', click: {} }), 'click');
  assert.equal(classifyChallenge({ kind: 'trace_end', click: {} }), 'click');
  assert.equal(classifyChallenge({ kind: 'spatial_3d', click: {} }), 'click');
  assert.equal(classifyChallenge({ kind: 'gestalt', grid: {} }), 'grid');
  assert.equal(classifyChallenge({ kind: 'future_v8_orbit', orbit: { track: 264 } }), 'orbit');
  assert.equal(classifyChallenge({ kind: 'future_v8_grid', grid: { rows: 2, cols: 4 } }), 'grid');
  assert.equal(classifyChallenge({ kind: 'future_v8_click', click: { targets: 2 } }), 'click');
  assert.equal(classifyChallenge({ kind: 'invisible', slider: {} }), 'none');
});

test('slider_orbit moves and rotates piece along quadratic Bezier orbit and submits drag answer', async () => {
  gateway.challenge = () => ({
    kind: 'slider_orbit',
    challenge_id: 'c_orbit',
    challenge: 'sig_orbit',
    algorithm: 'sha256-target-v1',
    params: { puzzles: 2, target: 'f'.repeat(64) },
    expires_at: Math.floor(Date.now() / 1000) + 120,
    orbit: {
      width: 320, height: 160, background: 'data:,', piece: 'data:,',
      piece_size: 56, track: 264,
      p0: [34, 120], p1: [160, 20], p2: [286, 120],
      theta0: -90, omega: 180,
    },
  });
  const el = widget();
  const pending = el.verify();
  await flush();
  assert.equal(state(el), 'puzzle');
  const piece = $(el, '.piece');
  const handle = $(el, '.handle');
  assert.equal(piece.hidden, false);
  assert.match(piece.style.transform, /translate\(6\.00px, 92\.00px\) rotate\(-90\.00deg\)/);

  const baseNow = performance.now();
  pointer(handle, 'pointerdown', 0, 10, baseNow + 320);
  pointer(handle, 'pointermove', 132, 12, baseNow + 520);
  // At u = 0.5 (x = 132 / 264): cx = 0.25*34 + 0.5*160 + 0.25*286 = 160, cy = 0.25*120 + 0.5*20 + 0.25*120 = 70, deg = 0
  assert.match(piece.style.transform, /translate\(132\.00px, 42\.00px\) rotate\(0\.00deg\)/);
  pointer(handle, 'pointerup', 132, 12, baseNow + 680);

  await solveAll();
  const tok = await pending;
  assert.ok(tok);
  const { answer, step_up } = solutions()[0].body;
  assert.equal(step_up, true);
  assert.equal(answer.x, 132);
  assert.ok(answer.first_move_ms > 0);
});

test('motion sprite sheet, dwell_ms press durations, and seamless L4 step_up Round 2 transition', async () => {
  gateway.challenge = () => ({
    kind: 'motion',
    challenge_id: 'c_r1',
    challenge: 'sig_r1',
    algorithm: 'sha256-target-v1',
    params: { puzzles: 2, target: 'f'.repeat(64) },
    expires_at: Math.floor(Date.now() / 1000) + 120,
    click: {
      width: 240, height: 150, frames: 8, fps: 15,
      image: 'data:,', prompt: '依次点击动态目标', targets: 2,
    },
  });
  let roundCount = 0;
  gateway.solution = () => {
    roundCount++;
    if (roundCount === 1) {
      return {
        step_up: true,
        challenge: {
          kind: 'gestalt',
          challenge_id: 'c_r2',
          challenge: 'sig_r2',
          algorithm: 'sha256-target-v1',
          params: { puzzles: 1, target: 'f'.repeat(64) },
          expires_at: Math.floor(Date.now() / 1000) + 120,
          grid: {
            width: 320, height: 200, rows: 2, cols: 4,
            image: 'data:,', prompt: '请选出所有由缺口围出隐形【三角形】的方格',
          },
        },
      };
    }
    return { token: 'tok_l4_fortress', expires_at: Math.floor(Date.now() / 1000) + 120, expires_in: 120 };
  };

  const el = widget();
  const events = [];
  el.addEventListener('botguard:challenge', (e) => events.push(e.detail));
  const pending = el.verify();
  await flush();

  // Round 1: motion click puzzle (JSDOM lacks 2D canvas context so CSS 800% sprite fallback activates).
  const cimg = $(el, '.cimg');
  assert.equal(cimg.style.height, '800%');
  const stage = $(el, '.cstage');
  const t0 = performance.now();
  pointer(stage, 'pointerdown', 60, 50, t0 + 900);
  pointer(stage, 'pointerup', 60, 50, t0 + 978);
  pointer(stage, 'pointerdown', 180, 100, t0 + 1750);
  pointer(stage, 'pointerup', 180, 100, t0 + 1842);
  tick(300);
  await solveAll();

  // Verify Round 1 submitted dwell_ms and transitioned seamlessly in-place to Round 2 (gestalt grid)!
  assert.equal(solutions().length, 1);
  assert.deepEqual(solutions()[0].body.answer.dwell_ms, [78, 92]);
  assert.equal(state(el), 'puzzle');
  assert.equal($(el, '.cells').hidden, false);
  assert.match($(el, '.msg').textContent, /第二轮/);
  assert.equal(cimg.style.height, '100%', 'sprite height reset cleanly for static Round 2 image');

  // Solve Round 2 (gestalt 2x4 grid) with pointerdown + pointerup.
  const t1 = performance.now();
  pointer(stage, 'pointerdown', 40, 50, t1 + 800);
  pointer(stage, 'pointerup', 40, 50, t1 + 865);
  pointer(stage, 'pointerdown', 200, 150, t1 + 1600);
  pointer(stage, 'pointerup', 200, 150, t1 + 1684);
  $(el, '.confirm').click();
  await solveAll();

  const finalToken = await pending;
  assert.equal(finalToken, 'tok_l4_fortress');
  assert.equal(solutions().length, 2);
  assert.deepEqual(solutions()[1].body.answer.dwell_ms, [65, 84]);
  assert.deepEqual(events, [{ kind: 'motion' }, { kind: 'gestalt', stepUp: true }]);
});

test('sealSignals v2 binds timestamp and challengeId, and yieldToMain resolves cleanly', async () => {
  const cfg = { bucket: '499635', key: '11'.repeat(32) };
  const v1 = await sealSignals({ webdriver: false }, 'app_x', 'login', cfg);
  assert.match(v1, /^v1\.499635\./);
  const v2 = await sealSignals({ webdriver: false }, 'app_x', 'login', cfg, { ts: 1798686000, challengeId: 'ch_123' });
  assert.match(v2, /^v2\.499635\.1798686000\./);
  assert.equal(v2.split('.').length, 6);

  await yieldToMain();
});

test('cancelled first tap never serializes sparse null hole into dwell_ms', async () => {
  gateway.challenge = () => ({
    kind: 'trace_end',
    challenge_id: 'c_te',
    challenge: 'sig_te',
    algorithm: 'sha256-target-v1',
    params: { puzzles: 1, target: 'f'.repeat(64) },
    expires_at: Math.floor(Date.now() / 1000) + 120,
    click: { width: 320, height: 200, image: 'data:,', prompt: '依次点击丝带终点', targets: 2 },
  });
  const el = widget();
  const pending = el.verify();
  await flush();

  const stage = $(el, '.cstage');
  const t0 = performance.now();
  pointer(stage, 'pointerdown', 298, 62, t0 + 900, 1);
  pointer(stage, 'pointercancel', 298, 62, t0 + 950, 1);
  pointer(stage, 'pointerdown', 298, 138, t0 + 1650, 2);
  pointer(stage, 'pointerup', 298, 138, t0 + 1735, 2);
  tick(300);
  await solveAll();
  await pending;

  assert.equal(solutions()[0].body.answer.dwell_ms, undefined, 'sparse dwell_ms must be omitted rather than sending [null, 85]');
});

test('1-Tap Moravec challenge hides Reset button, uses concise single-click header, enlarges single prompt_image, and renders 2x3 grid step-up cleanly', async () => {
  gateway.challenge = () => ({
    kind: 'slit_scan',
    challenge_id: 'c_slit',
    challenge: 'sig_slit',
    algorithm: 'sha256-target-v1',
    params: { puzzles: 1, target: 'f'.repeat(64) },
    expires_at: Math.floor(Date.now() / 1000) + 120,
    click: {
      width: 256, height: 160, frames: 12, fps: 20,
      image: 'data:,', prompt: '点击栅栏后的此图', prompt_image: 'data:image/png;base64,AA==', targets: 1,
    },
  });
  let roundCount = 0;
  gateway.solution = () => {
    roundCount++;
    if (roundCount === 1) {
      return {
        step_up: true,
        challenge: {
          kind: 'grid_count',
          challenge_id: 'c_gc',
          challenge: 'sig_gc',
          algorithm: 'sha256-target-v1',
          params: { puzzles: 1, target: 'f'.repeat(64) },
          expires_at: Math.floor(Date.now() / 1000) + 120,
          grid: {
            width: 320, height: 200, rows: 2, cols: 3,
            image: 'data:,', prompt: '选含2个星的格子',
          },
        },
      };
    }
    return { token: 'tok_moravec_1tap', expires_at: Math.floor(Date.now() / 1000) + 120, expires_in: 120 };
  };

  const el = widget();
  const pending = el.verify();
  await flush();

  // Verify 1-Tap UI polish: Reset hidden, concise title (not "共 1 处"), .prompt-img.single applied, 1200% sprite fallback.
  assert.equal($(el, '.clear').hidden, true, '1-Tap puzzle must hide redundant Reset button');
  assert.equal($(el, '.title').textContent, '请点击目标位置');
  assert.doesNotMatch($(el, '.sub').textContent, /共 1 处/);
  const promptImg = $(el, '.prompt-img');
  assert.equal(promptImg.hidden, false);
  assert.equal(promptImg.classList.contains('single'), true);
  assert.equal($(el, '.cimg').style.height, '1200%');

  const stage = $(el, '.cstage');
  const t0 = performance.now();
  pointer(stage, 'pointerdown', 120, 80, t0 + 850);
  pointer(stage, 'pointerup', 120, 80, t0 + 932);
  tick(300);
  await solveAll();

  assert.equal(solutions().length, 1);
  assert.deepEqual(solutions()[0].body.answer.dwell_ms, [82]);

  // Round 2: 2x3 (6-cell) grid layout restores Reset button and clears .single on prompt-img.
  assert.equal($(el, '.clear').hidden, false);
  assert.equal(promptImg.classList.contains('single'), false);
  const cellsEl = $(el, '.cells');
  assert.equal(cellsEl.children.length, 6);
  assert.equal(cellsEl.style.gridTemplateColumns, 'repeat(3, 1fr)');
  assert.equal(cellsEl.style.gridTemplateRows, 'repeat(2, 1fr)');

  const t1 = performance.now();
  pointer(stage, 'pointerdown', 50, 50, t1 + 780);
  pointer(stage, 'pointerup', 50, 50, t1 + 850);
  pointer(stage, 'pointerdown', 270, 150, t1 + 1450);
  pointer(stage, 'pointerup', 270, 150, t1 + 1530);
  $(el, '.confirm').click();
  await solveAll();

  assert.equal(await pending, 'tok_moravec_1tap');
});

test('1-Tap panel-margin approach counts pre-stage pointermove events without double-counting inside stage', async () => {
  gateway.challenge = () => ({
    kind: 'gabor_pop',
    challenge_id: 'c_gabor',
    challenge: 'sig_gabor',
    algorithm: 'sha256-target-v1',
    params: { puzzles: 1, target: 'f'.repeat(64) },
    expires_at: Math.floor(Date.now() / 1000) + 120,
    click: {
      width: 320, height: 200,
      image: 'data:,', prompt: '点击围成圆圈处', targets: 1,
    },
  });

  gateway.solution = () => ({ token: 'tok_gabor_edge', expires_at: Math.floor(Date.now() / 1000) + 120, expires_in: 120 });

  const el = widget();
  const pending = el.verify();
  await flush();

  const panel = $(el, '.panel');
  const stage = $(el, '.cstage');
  const t0 = performance.now();
  // User approaches across .panel above .cstage (2 moves outside stage) and 1 move inside .cstage near top edge.
  pointer(panel, 'pointermove', 90, -18, t0 + 420);
  pointer(panel, 'pointermove', 115, -6, t0 + 460);
  pointer(stage, 'pointermove', 136, 16, t0 + 505);
  pointer(stage, 'pointerdown', 142, 24, t0 + 560);
  pointer(stage, 'pointerup', 142, 24, t0 + 638);
  tick(300);
  await solveAll();

  assert.equal(await pending, 'tok_gabor_edge');
  const ans = solutions()[0].body.answer;
  assert.deepEqual(ans.moves_between, [3], 'panel + stage moves must count once each (2 + 1 = 3)');
  assert.equal(ans.path.length, 3, '1-Tap entry path must capture panel-margin approach points');
});

test('slider_orbit shows decoy-aware instructions, wrongOrbit rejection hint, ignores accidental handle taps, and maps compact handle travel accurately', async () => {
  gateway.challenge = () => ({
    kind: 'slider_orbit',
    challenge_id: 'c_orb_ux',
    challenge: 'sig_orb_ux',
    algorithm: 'sha256-target-v1',
    params: { puzzles: 1, target: 'f'.repeat(64) },
    expires_at: Math.floor(Date.now() / 1000) + 120,
    orbit: {
      width: 320, height: 160, background: 'data:,', piece: 'data:,',
      piece_size: 56, track: 264,
      p0: [34, 120], p1: [160, 20], p2: [286, 120],
      theta0: -60, omega: 120,
    },
  });
  let attempt = 0;
  gateway.solution = () => {
    attempt++;
    if (attempt === 1) return { error: 'ANSWER_INVALID' };
    return { token: 'tok_orbit_ok', expires_at: Math.floor(Date.now() / 1000) + 120, expires_in: 120 };
  };

  const el = widget();
  const pending = el.verify();
  await flush();

  // 1. Pre-drag subtitle warns about decoys and matching pattern/color (no false "并转正").
  assert.match($(el, '.sub').textContent, /图案与颜色一致|干扰缺口/);
  assert.doesNotMatch($(el, '.sub').textContent, /并转正/);

  // 2. Accidental light tap (< 5 px logical move and < 4 points) resets handle without wasting challenge.
  const handle = $(el, '.handle');
  const t0 = performance.now();
  pointer(handle, 'pointerdown', 0, 10, t0 + 200);
  pointer(handle, 'pointermove', 2, 10, t0 + 220);
  pointer(handle, 'pointerup', 2, 10, t0 + 250);
  await solveAll();
  assert.equal(solutions().length, 0, 'accidental tap on slider handle must not submit /v1/solutions');
  assert.equal(handle.getAttribute('aria-valuenow'), '0');

  // 3. First real drag fails with ANSWER_INVALID -> shows wrongOrbit (mentioning decoy / inner pattern).
  pointer(handle, 'pointerdown', 0, 10, t0 + 400);
  pointer(handle, 'pointermove', 80, 11, t0 + 620);
  pointer(handle, 'pointerup', 80, 11, t0 + 820);
  await solveAll();
  assert.equal(solutions().length, 1);
  assert.match($(el, '.msg').textContent, /干扰缺口/);

  // Advance past 900ms retry delay and simulate compact mode where CSS min-width: 36px clamps handle width.
  gateway.challenge = () => ({
    kind: 'rotate',
    challenge_id: 'c_rot_compact',
    challenge: 'sig_rot_compact',
    algorithm: 'sha256-target-v1',
    params: { puzzles: 1, target: 'f'.repeat(64) },
    expires_at: Math.floor(Date.now() / 1000) + 120,
    rotate: { width: 320, height: 200, background: 'data:,', disc: 'data:,', cx: 160, cy: 100, radius: 68, track: 280 },
  });
  tick(950);
  await flush();

  const stage = $(el, '.stage');
  const track = $(el, '.track');
  const disc = $(el, '.disc');
  Object.defineProperty(stage, 'clientWidth', { configurable: true, get: () => 192 });
  Object.defineProperty(track, 'clientWidth', { configurable: true, get: () => 192 });
  Object.defineProperty(handle, 'offsetWidth', { configurable: true, get: () => 36 });

  // Dragging across full visual travel availPx = 192 - 36 = 156 px reaches full logical maxX = 280 (360 deg),
  // even when shadow-child offsetWidth is 0 (falls back to Math.max(36, handleW * scale)).
  Object.defineProperty(handle, 'offsetWidth', { configurable: true, get: () => 0 });
  pointer(handle, 'pointerdown', 0, 8, performance.now() + 260);
  pointer(handle, 'pointermove', 156, 9, performance.now() + 275);
  assert.equal(handle.style.left, '156px', '0 offsetWidth fallback must still honour 36px min-width without overflowing track');
  pointer(handle, 'pointercancel', 156, 9, performance.now() + 280);

  Object.defineProperty(handle, 'offsetWidth', { configurable: true, get: () => 36 });
  const t1 = performance.now();
  pointer(handle, 'pointerdown', 0, 8, t1 + 300);
  pointer(handle, 'pointermove', 78, 9, t1 + 520);
  assert.equal(disc.style.transform, 'rotate(180.00deg)');
  pointer(handle, 'pointermove', 156, 10, t1 + 760);
  assert.equal(disc.style.transform, 'rotate(360.00deg)');
  assert.equal(handle.style.left, '156px', 'handle stops flush with 192px track right border (156 + 36 = 192)');
  pointer(handle, 'pointerup', 156, 10, t1 + 880);
  await solveAll();

  assert.equal(await pending, 'tok_orbit_ok');
  assert.equal(solutions()[1].body.answer.x, 280);
});

test('fallback_available: false hides the fallback button in fortress/high-risk mode and restores it when available', async () => {
  const original = gateway.challenge;
  gateway.challenge = () => ({ ...original(), kind: 'slider', fallback_available: false });
  const el = widget();
  el.verify().catch(() => {});
  await flush();
  assert.equal($(el, '.fallback').hidden, true, 'fortress challenge hides ineffective fallback button');

  gateway.challenge = () => ({ ...original(), kind: 'slider' });
  el.reset();
  el.verify().catch(() => {});
  await flush();
  assert.equal($(el, '.fallback').hidden, false, 'normal challenge shows fallback button');
});

test('sealed widget sends both signals_sealed (clock-offset corrected) and plaintext signals fallback on issue and solve', async () => {
  const { readFile } = await import('node:fs/promises');
  const legacyCode = await readFile(new URL('../dist/botguard.legacy.js', import.meta.url), 'utf8');
  const serverRenderTs = 1798800000;
  const cfg = { bucket: '499666', key: '33'.repeat(32), ts: serverRenderTs };
  const realNow = Date.now;
  let fakeNowMs = (serverRenderTs - 3600) * 1000; // client clock 1 hour behind server
  Date.now = () => fakeNowMs;
  try {
    const injected = legacyCode
      .replace('var SEAL_CONFIG = null;', `var SEAL_CONFIG = ${JSON.stringify(cfg)};`)
      .replaceAll("'botguard-widget'", "'botguard-widget-sealed'")
      .replaceAll('"botguard-widget"', '"botguard-widget-sealed"');
    await import(`data:text/javascript;base64,${Buffer.from(injected, 'utf8').toString('base64')}`);

    gateway.challenge = () => ({
      kind: 'gabor_pop',
      challenge_id: 'c_seal_both',
      challenge: 'sig_seal_both',
      algorithm: 'sha256-target-v1',
      params: { puzzles: 1, target: 'f'.repeat(64) },
      expires_at: serverRenderTs + 120,
      click: { width: 320, height: 200, image: 'data:,', prompt: '点波纹圆圈中心', targets: 1 },
    });
    gateway.solution = () => ({ token: 'tok_sealed_fallback', expires_at: serverRenderTs + 120, expires_in: 120 });

    const el = document.createElement('botguard-widget-sealed');
    el.setAttribute('endpoint', 'https://gw.example');
    el.setAttribute('app-key', 'app_test');
    el.setAttribute('action', 'login');
    document.body.appendChild(el);

    fakeNowMs += 120 * 1000; // 2 minutes after page load
    const pending = el.verify();
    await until(() => challenges().length > 0, 'the sealed issue request');
    await flush();

    const issueBody = gateway.calls.find((c) => c.url.endsWith('/v1/challenges')).body;
    assert.equal(typeof issueBody.signals, 'object', 'issue must keep plaintext signals fallback');
    assert.match(issueBody.signals_sealed, new RegExp(`^v2\\.499666\\.${serverRenderTs + 120}\\.`));

    const stage = $(el, '.cstage');
    const t0 = performance.now();
    pointer(stage, 'pointerdown', 140, 90, t0 + 600);
    pointer(stage, 'pointerup', 140, 90, t0 + 660);
    tick(300);
    await solveAll();

    assert.equal(await pending, 'tok_sealed_fallback');
    const solveBody = solutions().at(-1).body;
    assert.equal(solveBody.signals.pointer_type, 'touch', 'solve must keep plaintext signals fallback with touch pointer_type');
    assert.match(solveBody.signals_sealed, new RegExp(`^v2\\.499666\\.${serverRenderTs + 120}\\.`));
  } finally {
    Date.now = realNow;
  }
});
