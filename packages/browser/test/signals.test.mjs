// node --test packages/browser/test/*.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createHmac } from 'node:crypto';
import { JSDOM, VirtualConsole } from 'jsdom';
import { collectEnvironment, sealSignals, trackInteraction } from '../src/signals.js';

const desktopChrome = {
  userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0 Safari/537.36',
  platform: 'MacIntel', languages: ['zh-CN', 'en'], plugins: { length: 5 }, maxTouchPoints: 0, webdriver: false,
};

test('a normal desktop browser raises no flags', async () => {
  const env = await collectEnvironment({ outerWidth: 1440, outerHeight: 900 }, desktopChrome, null);
  for (const [k, v] of Object.entries(env)) {
    if (k !== 'user_agent') assert.equal(v, false, k);
  }
});

test('automation traits are reported', async () => {
  const nav = { ...desktopChrome, webdriver: true, userAgent: desktopChrome.userAgent.replace('Chrome', 'HeadlessChrome'), languages: [], plugins: { length: 0 } };
  const env = await collectEnvironment({ outerWidth: 0, outerHeight: 0, __playwright__binding__: {} }, nav, null);
  assert.equal(env.webdriver, true);
  assert.equal(env.headless_ua, true);
  assert.equal(env.zero_outer, true);
  assert.equal(env.no_languages, true);
  assert.equal(env.desktop_no_plugins, true);
  assert.equal(env.automation_globals, true);
});

test('mobile browsers without plugins are not flagged', async () => {
  const nav = { ...desktopChrome, userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0) Mobile/15E148', platform: 'iPhone', plugins: { length: 0 }, maxTouchPoints: 5 };
  const env = await collectEnvironment({ outerWidth: 390, outerHeight: 844 }, nav, null);
  assert.equal(env.desktop_no_plugins, false);
  assert.equal(env.ua_platform_mismatch, false);
});

test('a UA that lies about its platform is flagged', async () => {
  const nav = { ...desktopChrome, userAgent: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/140', platform: 'Linux x86_64' };
  assert.equal((await collectEnvironment({ outerWidth: 1, outerHeight: 1 }, nav, null)).ua_platform_mismatch, true);
});

test('interaction tracker counts trusted moves and classifies the trigger', () => {
  const listeners = {};
  const doc = { addEventListener: (t, fn) => (listeners[t] = fn), removeEventListener: () => {} };
  const tracker = trackInteraction(doc, () => 1234.4);
  listeners.pointermove({ isTrusted: true });
  listeners.pointermove({ isTrusted: true });
  listeners.pointermove({ isTrusted: false });
  assert.deepEqual(tracker.snapshot({ type: 'click', isTrusted: true, pointerType: 'mouse' }),
    { ms_to_click: 1234, pointer_moves_before_click: 2, untrusted_event: false, pointer_type: 'mouse' });
  assert.equal(tracker.snapshot({ type: 'keydown', isTrusted: true }).pointer_type, 'keyboard');
  assert.equal(tracker.snapshot({ type: 'click', isTrusted: false }).untrusted_event, true);
});

test('interaction tracker takes a tap\'s pointer type from its pointerdown', () => {
  const listeners = {};
  const doc = { addEventListener: (t, fn) => (listeners[t] = fn), removeEventListener: () => {} };
  let clock = 1000;
  const tracker = trackInteraction(doc, () => clock);
  // iOS WebKit: the synthesised click says "mouse" (or nothing) after a tap.
  listeners.pointerdown({ isTrusted: true, pointerType: 'touch' });
  clock += 120;
  assert.equal(tracker.snapshot({ type: 'click', isTrusted: true, pointerType: 'mouse' }).pointer_type, 'touch');
  assert.equal(tracker.snapshot({ type: 'click', isTrusted: true }).pointer_type, 'touch');
  // A stale touch does not relabel a later mouse click.
  clock += 5000;
  assert.equal(tracker.snapshot({ type: 'click', isTrusted: true, pointerType: 'mouse' }).pointer_type, 'mouse');
  // With no trigger (the next puzzle after a wrong answer) the last press
  // still says what the person uses, however long the puzzle took.
  assert.equal(tracker.snapshot(null).pointer_type, 'touch');
  listeners.pointerdown({ isTrusted: true, pointerType: 'mouse' });
  assert.equal(tracker.snapshot(null).pointer_type, 'mouse');
  // Script-dispatched pointerdowns are ignored.
  listeners.pointerdown({ isTrusted: false, pointerType: 'touch' });
  assert.equal(tracker.snapshot({ type: 'click', isTrusted: true, pointerType: 'mouse' }).pointer_type, 'mouse');
});

test('a console read over the DevTools protocol is reported', async () => {
  // A protocol client formats logged errors' stacks; a plain console does not.
  const before = Error.prepareStackTrace;
  const cdpConsole = { debug: (e) => void e.stack };
  const env = await collectEnvironment({ outerWidth: 1440, outerHeight: 900, console: cdpConsole, Error }, desktopChrome, null);
  assert.equal(env.cdp, true);
  const quiet = await collectEnvironment({ outerWidth: 1440, outerHeight: 900, console: { debug() {} }, Error }, desktopChrome, null);
  assert.equal(quiet.cdp, false);
  assert.equal(Error.prepareStackTrace, before, 'the hook is put back');
});

test('replaced native functions and navigator spoofs are reported', async () => {
  function Navigator() {}
  const fakeToString = Function.prototype.toString;
  const win = { outerWidth: 1, outerHeight: 1, Navigator, Function: { prototype: { toString: fakeToString, call: Function.prototype.call } } };
  const real = Object.create(Navigator.prototype);
  Object.assign(Navigator.prototype, { userAgent: desktopChrome.userAgent, platform: 'MacIntel', languages: ['zh-CN'], plugins: { length: 3 }, maxTouchPoints: 0 });
  assert.equal((await collectEnvironment(win, real, null)).native_tampered, false);
  // A spoof defined on the instance.
  const spoofed = Object.create(Navigator.prototype);
  Object.defineProperty(spoofed, 'webdriver', { get: () => false });
  assert.equal((await collectEnvironment(win, spoofed, null)).native_tampered, true);
  // A patched permissions.query.
  const patched = Object.create(Navigator.prototype);
  Navigator.prototype.permissions = { query: () => Promise.resolve({ state: 'prompt' }) };
  assert.equal((await collectEnvironment(win, patched, null)).native_tampered, true);
  delete Navigator.prototype.permissions;
  // A patched CanvasRenderingContext2D.prototype.getImageData.
  function CanvasRenderingContext2D() {}
  CanvasRenderingContext2D.prototype.getImageData = Function.prototype.call;
  const winNativeCanvas = { ...win, CanvasRenderingContext2D };
  assert.equal((await collectEnvironment(winNativeCanvas, real, null)).native_tampered, false);
  CanvasRenderingContext2D.prototype.getImageData = function getImageData() { return { data: new Uint8ClampedArray(256) }; };
  assert.equal((await collectEnvironment(winNativeCanvas, real, null)).native_tampered, true);
});

test('media_mismatch catches impossible screen geometry and CSS pointer contradictions without firing in JSDOM', async () => {
  // JSDOM (0x0 screen, no matchMedia, no 2D canvas) must never raise media_mismatch or canvas_tampered.
  const dom = new JSDOM('<!doctype html><html><body></body></html>', { virtualConsole: new VirtualConsole() });
  const jsdomEnv = await collectEnvironment(dom.window, desktopChrome, dom.window.document);
  assert.equal(jsdomEnv.media_mismatch, false);
  assert.equal(jsdomEnv.canvas_tampered, false);

  const makeMatchMedia = (table) => (q) => ({ matches: Boolean(table[q]) });

  // Normal desktop screen + fine pointer.
  const cleanDesktopWin = {
    outerWidth: 1440,
    outerHeight: 900,
    devicePixelRatio: 2,
    screen: { width: 1920, height: 1080, availWidth: 1920, availHeight: 1040 },
    matchMedia: makeMatchMedia({ '(pointer: coarse)': false, '(any-pointer: fine)': true }),
  };
  assert.equal((await collectEnvironment(cleanDesktopWin, desktopChrome, null)).media_mismatch, false);

  // Impossible screen geometries and negative DPR.
  assert.equal((await collectEnvironment({
    ...cleanDesktopWin,
    screen: { width: 1920, height: 1080, availWidth: 2560, availHeight: 1040 },
  }, desktopChrome, null)).media_mismatch, true);
  assert.equal((await collectEnvironment({
    ...cleanDesktopWin,
    screen: { width: 1920, height: 1080, availWidth: 1920, availHeight: 1200 },
  }, desktopChrome, null)).media_mismatch, true);
  assert.equal((await collectEnvironment({
    ...cleanDesktopWin,
    devicePixelRatio: -1,
  }, desktopChrome, null)).media_mismatch, true);

  // Mobile UA (iPhone / Android) on a desktop engine reporting fine-only pointer and no coarse pointer.
  const iphoneNav = { ...desktopChrome, userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Mobile/15E148', platform: 'iPhone', maxTouchPoints: 5, plugins: { length: 0 } };
  const androidNav = { ...desktopChrome, userAgent: 'Mozilla/5.0 (Linux; Android 15; Pixel 9) Mobile Safari/537.36', platform: 'Linux armv8l', maxTouchPoints: 5, plugins: { length: 0 } };
  const realMobileMedia = makeMatchMedia({ '(any-pointer: coarse)': true, '(pointer: fine)': false });
  const tabletWithMouseMedia = makeMatchMedia({ '(any-pointer: coarse)': true, '(pointer: fine)': true });
  const spoofedMobileMedia = makeMatchMedia({ '(any-pointer: coarse)': false, '(pointer: fine)': true });

  assert.equal((await collectEnvironment({ outerWidth: 390, outerHeight: 844, matchMedia: realMobileMedia }, iphoneNav, null)).media_mismatch, false);
  assert.equal((await collectEnvironment({ outerWidth: 800, outerHeight: 1280, matchMedia: tabletWithMouseMedia }, androidNav, null)).media_mismatch, false);
  assert.equal((await collectEnvironment({ outerWidth: 390, outerHeight: 844, matchMedia: spoofedMobileMedia }, iphoneNav, null)).media_mismatch, true);
  assert.equal((await collectEnvironment({ outerWidth: 412, outerHeight: 915, matchMedia: spoofedMobileMedia }, androidNav, null)).media_mismatch, true);

  // Desktop non-touch UA with maxTouchPoints === 0 reporting coarse-only CSS media and no fine pointer.
  const coarseOnlyMedia = makeMatchMedia({ '(pointer: coarse)': true, '(any-pointer: fine)': false });
  assert.equal((await collectEnvironment({ outerWidth: 1440, outerHeight: 900, matchMedia: coarseOnlyMedia }, desktopChrome, null)).media_mismatch, true);
  // Touch-enabled 2-in-1 desktop (maxTouchPoints > 0) is not flagged.
  assert.equal((await collectEnvironment({ outerWidth: 1440, outerHeight: 900, matchMedia: coarseOnlyMedia }, { ...desktopChrome, maxTouchPoints: 10 }, null)).media_mismatch, false);
});

test('canvas_tampered detects per-read noise, deterministic shifts > ±3, and zero stubs while caching once per page', async () => {
  const win = { outerWidth: 1440, outerHeight: 900 };
  const solidPixels = (deltaR = 0) => {
    const data = new Uint8ClampedArray(8 * 8 * 4);
    for (let y = 0; y < 8; y++) {
      for (let x = 0; x < 8; x++) {
        const o = (y * 8 + x) * 4;
        data[o] = (x < 4 ? 0x24 : 0xca) + deltaR;
        data[o + 1] = x < 4 ? 0x68 : 0x86;
        data[o + 2] = x < 4 ? 0xac : 0x42;
        data[o + 3] = 0xff;
      }
    }
    return data;
  };

  // Clean deterministic canvas (allowing minor ±3 color-space rounding) is cached once per document.
  let created = 0;
  const cleanDoc = {
    createElement(tag) {
      if (tag !== 'canvas') return null;
      created++;
      return {
        width: 0,
        height: 0,
        getContext(kind) {
          if (kind !== '2d') return null;
          return {
            fillStyle: '',
            fillRect() {},
            getImageData: () => ({ data: solidPixels(2) }),
          };
        },
      };
    },
  };
  const first = await collectEnvironment(win, desktopChrome, cleanDoc);
  const second = await collectEnvironment(win, desktopChrome, cleanDoc);
  assert.equal(first.canvas_tampered, false);
  assert.equal(second.canvas_tampered, false);
  assert.equal(created, 2, 'two 8x8 probe canvases created once and cached per document');

  // Anti-detect extension injecting even ±1 per-read noise between two identical canvases.
  let reads = 0;
  const noisyDoc = {
    createElement: () => ({
      getContext: (kind) => (kind === '2d' ? {
        fillRect() {},
        getImageData() {
          const data = solidPixels(0);
          if (reads++ === 1) data[17] ^= 1;
          return { data };
        },
      } : null),
    }),
  };
  assert.equal((await collectEnvironment(win, desktopChrome, noisyDoc)).canvas_tampered, true);

  // Broken headless stub returning all-zero RGBA bytes.
  const zeroDoc = {
    createElement: () => ({
      getContext: (kind) => (kind === '2d' ? {
        fillRect() {},
        getImageData: () => ({ data: new Uint8ClampedArray(256) }),
      } : null),
    }),
  };
  assert.equal((await collectEnvironment(win, desktopChrome, zeroDoc)).canvas_tampered, true);

  // Deterministic origin-seeded shift > ±3 per channel on both canvases.
  const shiftedDoc = {
    createElement: () => ({
      getContext: (kind) => (kind === '2d' ? {
        fillRect() {},
        getImageData: () => ({ data: solidPixels(4) }),
      } : null),
    }),
  };
  assert.equal((await collectEnvironment(win, desktopChrome, shiftedDoc)).canvas_tampered, true);

  // Missing getImageData (minimal mock / non-canvas environment) returns false safely.
  const stubDoc = {
    createElement: () => ({
      getContext: (kind) => (kind === '2d' ? { fillRect() {} } : null),
    }),
  };
  assert.equal((await collectEnvironment(win, desktopChrome, stubDoc)).canvas_tampered, false);
});

test('worker cross-check detects stealth navigator spoofing and caches once per page', async () => {
  const savedWorker = globalThis.Worker;
  try {
    let spawns = 0;
    let terminated = 0;
    const baseNav = { ...desktopChrome, hardwareConcurrency: 8 };
    const installWorker = (reply) => {
      globalThis.Worker = class {
        constructor() { spawns++; }
        postMessage(msg) {
          if (msg && msg.type === 'env') reply(this);
        }
        terminate() { terminated++; }
      };
    };

    installWorker((w) => queueMicrotask(() => w.onmessage?.({
      data: { type: 'env', ua: baseNav.userAgent, platform: baseNav.platform, hc: 8, langs: ['zh-CN', 'en'], webdriver: false },
    })));
    const clean1 = await collectEnvironment({ outerWidth: 1440, outerHeight: 900 }, baseNav, null);
    const clean2 = await collectEnvironment({ outerWidth: 1440, outerHeight: 900 }, baseNav, null);
    assert.equal(clean1.worker_mismatch, false);
    assert.equal(clean2.worker_mismatch, false);
    assert.equal(spawns, 1, 'cached once per page');
    assert.equal(terminated, 1, 'worker terminated cleanly');

    // Stealth patches main-thread webdriver=false, forgets WorkerNavigator.webdriver.
    installWorker((w) => queueMicrotask(() => w.onmessage?.({
      data: { type: 'env', ua: baseNav.userAgent, platform: baseNav.platform, hc: 8, langs: ['zh-CN', 'en'], webdriver: true },
    })));
    assert.equal((await collectEnvironment({ outerWidth: 1440, outerHeight: 900 }, baseNav, null)).worker_mismatch, true);

    // Worker UA has HeadlessChrome or differs from main thread.
    installWorker((w) => queueMicrotask(() => w.onmessage?.({
      data: { type: 'env', ua: baseNav.userAgent.replace('Chrome/', 'HeadlessChrome/'), platform: baseNav.platform, hc: 8, langs: ['zh-CN', 'en'], webdriver: false },
    })));
    assert.equal((await collectEnvironment({ outerWidth: 1440, outerHeight: 900 }, baseNav, null)).worker_mismatch, true);

    // Platform, hardwareConcurrency, and languages disagreements.
    installWorker((w) => queueMicrotask(() => w.onmessage?.({
      data: { type: 'env', ua: baseNav.userAgent, platform: 'Linux x86_64', hc: 8, langs: ['zh-CN', 'en'], webdriver: false },
    })));
    assert.equal((await collectEnvironment({ outerWidth: 1440, outerHeight: 900 }, baseNav, null)).worker_mismatch, true);

    installWorker((w) => queueMicrotask(() => w.onmessage?.({
      data: { type: 'env', ua: baseNav.userAgent, platform: baseNav.platform, hc: 4, langs: ['zh-CN', 'en'], webdriver: false },
    })));
    assert.equal((await collectEnvironment({ outerWidth: 1440, outerHeight: 900 }, baseNav, null)).worker_mismatch, true);

    installWorker((w) => queueMicrotask(() => w.onmessage?.({
      data: { type: 'env', ua: baseNav.userAgent, platform: baseNav.platform, hc: 8, langs: ['en-US'], webdriver: false },
    })));
    assert.equal((await collectEnvironment({ outerWidth: 1440, outerHeight: 900 }, baseNav, null)).worker_mismatch, true);

    // Silent / CSP-blocked worker times out cleanly without throwing or flagging.
    let silentTerminated = 0;
    globalThis.Worker = class {
      postMessage() {}
      terminate() { silentTerminated++; }
    };
    assert.equal((await collectEnvironment({ outerWidth: 1440, outerHeight: 900 }, baseNav, null)).worker_mismatch, false);
    assert.equal(silentTerminated, 1);
  } finally {
    globalThis.Worker = savedWorker;
  }
});

test('sealSignals returns null when unconfigured and encrypts+authenticates when configured', async () => {
  const payload = { webdriver: false, ms_to_click: 1420, pointer_moves_before_click: 18, pointer_type: 'mouse' };
  assert.equal(await sealSignals(payload, 'app_pub', 'login'), null);

  const keyHex = '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef';
  const sealed = await sealSignals(payload, 'app_pub', 'login', { bucket: '497222', key: keyHex });
  assert.equal(typeof sealed, 'string');
  assert.ok(!sealed.includes('webdriver'), 'plaintext field names are hidden');

  const parts = sealed.split('.');
  assert.equal(parts.length, 5);
  const [ver, bucket, nonceB64, cipherB64, macB64] = parts;
  assert.equal(ver, 'v1');
  assert.equal(bucket, '497222');

  const key = Buffer.from(keyHex, 'hex');
  const nonce = Buffer.from(nonceB64, 'base64url');
  const cipher = Buffer.from(cipherB64, 'base64url');
  const mac = Buffer.from(macB64, 'base64url');
  assert.equal(nonce.length, 12);
  assert.equal(mac.length, 32);

  const header = `v1.${bucket}.${nonceB64}.${cipherB64}`;
  const wantMac = createHmac('sha256', key)
    .update(`bg-seal-mac\0${header}\0${Buffer.byteLength('app_pub')}:app_pub\0${Buffer.byteLength('login')}:login`)
    .digest();
  assert.deepEqual(mac, wantMac);

  // Decrypt HMAC-SHA256 CTR stream and verify JSON matches payload.
  const plain = Buffer.alloc(cipher.length);
  for (let off = 0, counter = 0; off < cipher.length; off += 32, counter++) {
    const block = Buffer.alloc(28);
    block.write('bg-seal-enc\0', 0, 'utf8');
    nonce.copy(block, 12);
    block.writeUInt32BE(counter, 24);
    const stream = createHmac('sha256', key).update(block).digest();
    for (let i = off; i < Math.min(cipher.length, off + 32); i++) {
      plain[i] = cipher[i] ^ stream[i - off];
    }
  }
  assert.deepEqual(JSON.parse(plain.toString('utf8')), payload);
});

test('sealSignals v2 applies SEAL_CONFIG.ts clock offset to immunize skewed client clocks across long-lived SPA sessions', async () => {
  const { readFile } = await import('node:fs/promises');
  const keyHex = '22'.repeat(32);
  const serverRenderTs = 1798800000;
  // Simulate a phone whose system clock is 2 hours (7200 s) behind server time at script load.
  const realNow = Date.now;
  let fakeNowMs = (serverRenderTs - 7200) * 1000;
  Date.now = () => fakeNowMs;
  try {
    // 1. Test custom config object passed directly to sealSignals without explicit opts.ts.
    const cfg = { bucket: '499666', key: keyHex, ts: serverRenderTs };
    const immediate = await sealSignals({ pointer_type: 'touch' }, 'app_pub', 'login', cfg, {});
    assert.match(immediate, /^v2\.499666\.1798800000\./);

    // Advance client clock by 95 minutes (cross-hour long-lived SPA page), still 2 hours behind wall clock.
    fakeNowMs += 95 * 60 * 1000;
    const after95m = await sealSignals({ pointer_type: 'touch' }, 'app_pub', 'login', cfg, { challengeId: 'ch_95m' });
    assert.equal(after95m.split('.')[2], String(serverRenderTs + 95 * 60));

    // 2. Test gateway-injected module-level SEAL_CONFIG (exact byte replacement performed by sdkassets.go).
    fakeNowMs = (serverRenderTs + 10800) * 1000; // client clock 3 hours AHEAD at module load
    const rawSrc = await readFile(new URL('../src/signals.js', import.meta.url), 'utf8');
    const injectedSrc = rawSrc
      .replace("import { spawnWorker } from './spawn.js';", 'const spawnWorker = () => null;')
      .replace('const SEAL_CONFIG = null;', `const SEAL_CONFIG = ${JSON.stringify(cfg)};`);
    const modUrl = `data:text/javascript;base64,${Buffer.from(injectedSrc, 'utf8').toString('base64')}`;
    const injectedMod = await import(modUrl);
    // 45 minutes after page load, v2 timestamp must equal serverRenderTs + 2700 despite +3h client skew.
    fakeNowMs += 45 * 60 * 1000;
    const fromInjected = await injectedMod.sealSignals({ pointer_type: 'touch' }, 'app_pub', 'login', undefined, { challengeId: 'ch_inj' });
    assert.equal(fromInjected.split('.')[2], String(serverRenderTs + 45 * 60));
  } finally {
    Date.now = realNow;
  }
});
