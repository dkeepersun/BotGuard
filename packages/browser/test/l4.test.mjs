// node --test packages/browser/test/*.test.mjs
import { test, beforeEach, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { $, flush, gateway, setup, solveAll, solutions, state, teardown, tick, widget } from './harness.mjs';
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
