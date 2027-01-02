// Risk signals for BotGuard (docs/challenge-types.md §5). Only derived
// booleans and counters leave the browser — no raw fingerprints. Every one of
// these can be forged by a determined attacker; they exist to make cheap
// automation visible, and the server weighs them alongside facts it observes
// itself.

import { spawnWorker } from './spawn.js';

// Injected in memory when the gateway serves /sdk/v1/signals.js; stays null in
// the npm package and on disk so embedded copies match src/ byte for byte.
const SEAL_CONFIG = null;
const SEAL_LOADED_SEC = Math.floor(Date.now() / 1000);
const CLOCK_OFFSET_SEC = SEAL_CONFIG && Number.isFinite(Number(SEAL_CONFIG.ts)) && Number(SEAL_CONFIG.ts) > 0
  ? Math.floor(Number(SEAL_CONFIG.ts)) - SEAL_LOADED_SEC
  : 0;
const configLoadSec = new WeakMap();

function clockOffsetFor(config) {
  if (!config || typeof config !== 'object') return 0;
  if (config === SEAL_CONFIG) return CLOCK_OFFSET_SEC;
  const cfgTs = Number(config.ts);
  if (!Number.isFinite(cfgTs) || cfgTs <= 0) return 0;
  let base = configLoadSec.get(config);
  if (base === undefined) {
    base = Math.floor(Date.now() / 1000);
    configLoadSec.set(config, base);
  }
  return Math.floor(cfgTs) - base;
}

const AUTOMATION_GLOBALS = [
  '__playwright__binding__', '__pwInitScripts', '_phantom', 'callPhantom', '__nightmare',
  'domAutomation', 'domAutomationController', '__selenium_unwrapped', '__webdriver_evaluate',
  '__driver_evaluate', '__webdriver_script_fn', '__fxdriver_unwrapped',
];

const MOBILE = /Mobi|Android|iPhone|iPad|iPod/i;

let rendererCache = null;

// Creating a WebGL context is the only costly probe, so it runs once per page.
function softwareRenderer(doc) {
  if (rendererCache === null) rendererCache = probeRenderer(doc);
  return rendererCache;
}

const canvasCache = new WeakMap();

// Anti-detect browsers and fingerprint randomizers inject per-read or per-site
// noise into 2D canvas readbacks while hiding navigator.webdriver. Only a
// derived boolean leaves the page — never pixels or a hash.
function canvasTampered(doc) {
  if (!doc || typeof doc !== 'object') return false;
  if (canvasCache.has(doc)) return canvasCache.get(doc);
  const tampered = probeCanvas(doc);
  canvasCache.set(doc, tampered);
  return tampered;
}

function probeCanvas(doc) {
  try {
    if (typeof doc.createElement !== 'function') return false;
    const read = () => {
      const c = doc.createElement('canvas');
      if (!c || typeof c.getContext !== 'function') return null;
      c.width = 8;
      c.height = 8;
      const ctx = c.getContext('2d');
      if (!ctx || typeof ctx.fillRect !== 'function' || typeof ctx.getImageData !== 'function') return null;
      ctx.fillStyle = '#2468ac';
      ctx.fillRect(0, 0, 4, 8);
      ctx.fillStyle = '#ca8642';
      ctx.fillRect(4, 0, 4, 8);
      const img = ctx.getImageData(0, 0, 8, 8);
      return img && img.data ? img.data : null;
    };
    const a = read();
    const b = read();
    if (!a || !b) return false;
    if (a.length !== 256 || b.length !== 256) return true;
    let nonZero = false;
    for (let i = 0; i < 256; i++) {
      if (a[i] !== b[i]) return true;
      if (a[i] !== 0) nonZero = true;
    }
    if (!nonZero) return true;
    for (let y = 0; y < 8; y++) {
      for (let x = 0; x < 8; x++) {
        const o = (y * 8 + x) * 4;
        const wantR = x < 4 ? 0x24 : 0xca;
        const wantG = x < 4 ? 0x68 : 0x86;
        const wantB = x < 4 ? 0xac : 0x42;
        if (
          Math.abs(a[o] - wantR) > 3 ||
          Math.abs(a[o + 1] - wantG) > 3 ||
          Math.abs(a[o + 2] - wantB) > 3 ||
          Math.abs(a[o + 3] - 0xff) > 3
        ) {
          return true;
        }
      }
    }
    return false;
  } catch {
    return false;
  }
}

function mediaMismatch(win, nav) {
  try {
    if (!win) return false;
    const scr = win.screen;
    if (scr && (scr.width > 0 || scr.height > 0)) {
      if (scr.availWidth > scr.width || scr.availHeight > scr.height) return true;
    }
    if (typeof win.devicePixelRatio === 'number' && win.devicePixelRatio < 0) return true;
    if (typeof win.matchMedia === 'function') {
      const ua = (nav && nav.userAgent) || '';
      const isMatch = (q) => {
        const mql = win.matchMedia(q);
        return !!(mql && mql.matches === true);
      };
      const isNoMatch = (q) => {
        const mql = win.matchMedia(q);
        return !!(mql && mql.matches === false);
      };
      if (/iPhone|Android/i.test(ua)) {
        if (isNoMatch('(any-pointer: coarse)') && isMatch('(pointer: fine)')) return true;
      } else if (!MOBILE.test(ua) && nav && nav.maxTouchPoints === 0) {
        if (isMatch('(pointer: coarse)') && isNoMatch('(any-pointer: fine)')) return true;
      }
    }
    return false;
  } catch {
    return false;
  }
}

function probeRenderer(doc) {
  try {
    const gl = doc.createElement('canvas').getContext('webgl');
    if (!gl) return false;
    const ext = gl.getExtension('WEBGL_debug_renderer_info');
    const renderer = ext ? gl.getParameter(ext.UNMASKED_RENDERER_WEBGL) : gl.getParameter(gl.RENDERER);
    return /SwiftShader|llvmpipe|softpipe|Software Rasterizer/i.test(String(renderer));
  } catch {
    return false;
  }
}

function platformMismatch(nav) {
  const ua = nav.userAgent || '';
  const platform = nav.platform || '';
  if (/Windows/.test(ua) && platform && !/Win/i.test(platform)) return true;
  if (/Macintosh/.test(ua) && platform && !/Mac/i.test(platform)) return true;
  if (/iPhone|Android/.test(ua) && nav.maxTouchPoints === 0) return true;
  return false;
}

// Headless Chrome reports notification permission "denied" while the
// Permissions API says "prompt"; real browsers agree with themselves.
async function permissionMismatch(win, nav) {
  try {
    if (!win.Notification || !nav.permissions?.query) return false;
    const status = await nav.permissions.query({ name: 'notifications' });
    return win.Notification.permission === 'denied' && status.state === 'prompt';
  } catch {
    return false;
  }
}

// The DevTools protocol (Puppeteer, Playwright, Selenium 4, and an open
// DevTools window) serialises what the page logs, and formats a logged
// error's stack to do it; a plain console leaves the stack unformatted. The
// probe logs an error while V8's Error.prepareStackTrace hook notes whether
// the stack was formatted. The older probe, a getter on the error's stack,
// stopped firing in Chrome; this one was checked on Chrome 156 (fires with
// Runtime.enable, not without). Other engines ignore the hook and report
// false. console.debug is hidden unless the console shows verbose messages.
function devtoolsProtocol(win) {
  const E = win.Error;
  const con = win.console;
  if (typeof E !== 'function' || typeof E.captureStackTrace !== 'function' || !con || typeof con.debug !== 'function') return false;
  let read = false;
  const saved = Object.getOwnPropertyDescriptor(E, 'prepareStackTrace');
  try {
    E.prepareStackTrace = (err, frames) => {
      read = true;
      return typeof saved?.value === 'function' ? saved.value(err, frames) : String(err);
    };
    con.debug(new E(''));
  } catch {
    // A frozen Error or console: no answer.
  } finally {
    try {
      if (saved) Object.defineProperty(E, 'prepareStackTrace', saved);
      else delete E.prepareStackTrace;
    } catch { /* keep going */ }
  }
  return read;
}

const NATIVE = /\{\s*\[native code\]\s*\}\s*$/;

// Stealth plugins and hand-written spoofs replace native functions and
// define navigator properties on the instance; real browsers have neither.
function nativeTampered(win, nav) {
  try {
    const toString = win.Function?.prototype?.toString;
    if (!toString) return false; // not a browser window: nothing to check
    if (!NATIVE.test(toString.call(toString))) return true;
    const native = (fn) => typeof fn !== 'function' || NATIVE.test(toString.call(fn));
    const proto = win.Navigator?.prototype;
    const webdriver = proto && Object.getOwnPropertyDescriptor(proto, 'webdriver');
    const checks = [
      nav.permissions?.query,
      webdriver?.get,
      win.HTMLCanvasElement?.prototype?.toDataURL,
      win.CanvasRenderingContext2D?.prototype?.getImageData,
      win.WebGLRenderingContext?.prototype?.getParameter,
      win.Function?.prototype?.call,
    ];
    if (!checks.every(native)) return true;
    // Spoofs often redefine these on navigator itself.
    if (!(win.Navigator && nav instanceof win.Navigator)) return false;
    for (const k of ['webdriver', 'languages', 'plugins', 'platform', 'userAgent', 'hardwareConcurrency']) {
      if (Object.prototype.hasOwnProperty.call(nav, k)) return true;
    }
    return false;
  } catch {
    return false;
  }
}

const WORKER_PROBE_MS = 150;
let workerEnvCtor = null;
let workerEnvCache = null;

function probeWorkerEnv() {
  const spawned = spawnWorker();
  if (!spawned) return Promise.resolve(null);
  const { worker, revoke } = spawned;
  return new Promise((resolve) => {
    let settled = false;
    const finish = (val) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      try { worker.terminate(); } catch { /* ignore */ }
      try { revoke(); } catch { /* ignore */ }
      resolve(val);
    };
    const timer = setTimeout(() => finish(null), WORKER_PROBE_MS);
    worker.onmessage = (e) => {
      const d = e && e.data;
      if (d && d.type === 'env') finish(d);
    };
    worker.onerror = (e) => {
      e?.preventDefault?.();
      finish(null);
    };
    try {
      worker.postMessage({ type: 'env' });
    } catch {
      finish(null);
    }
  });
}

// Stealth patches often spoof window.navigator while leaving DedicatedWorker
// WorkerNavigator untouched. Cached once per page; returns false when workers
// are unavailable or silent (SSR, JSDOM, strict CSP).
async function workerMismatch(win, nav) {
  try {
    const ctor = (win && win.Worker) || globalThis.Worker;
    if (!ctor) return false;
    if (workerEnvCache === null || workerEnvCtor !== ctor) {
      workerEnvCtor = ctor;
      workerEnvCache = probeWorkerEnv();
    }
    const env = await workerEnvCache;
    if (!env) return false;
    if (env.webdriver === true || /HeadlessChrome|PhantomJS/i.test(env.ua || '')) return true;
    if ((env.ua || '') !== (nav.userAgent || '')) return true;
    if ((env.platform || '') !== (nav.platform || '')) return true;
    if ((env.hc ?? null) !== (nav.hardwareConcurrency ?? null)) return true;
    const mainLangs = nav.languages ? Array.from(nav.languages) : [];
    const workerLangs = Array.isArray(env.langs) ? env.langs : [];
    if (mainLangs.length !== workerLangs.length || mainLangs.some((l, i) => l !== workerLangs[i])) return true;
    return false;
  } catch {
    return false;
  }
}

/**
 * Environment signals. Call at activation, not at page load: a page loaded in
 * a background tab or a not-yet-shown WebView reports a 0×0 outer window.
 */
export async function collectEnvironment(win = globalThis.window, nav = globalThis.navigator, doc = globalThis.document) {
  const ua = nav.userAgent || '';
  const docKeys = doc ? Object.keys(doc) : [];
  const [permMismatch, workMismatch] = await Promise.all([permissionMismatch(win, nav), workerMismatch(win, nav)]);
  return {
    webdriver: nav.webdriver === true,
    headless_ua: /HeadlessChrome|PhantomJS/i.test(ua),
    software_gl: doc ? softwareRenderer(doc) : false,
    zero_outer: win.outerWidth === 0 || win.outerHeight === 0,
    desktop_no_plugins: !MOBILE.test(ua) && !!nav.plugins && nav.plugins.length === 0,
    no_languages: !nav.languages || nav.languages.length === 0,
    ua_platform_mismatch: platformMismatch(nav),
    permission_mismatch: permMismatch,
    worker_mismatch: workMismatch,
    media_mismatch: mediaMismatch(win, nav),
    canvas_tampered: doc ? canvasTampered(doc) : false,
    automation_globals: AUTOMATION_GLOBALS.some((k) => k in win) || docKeys.some((k) => /^\$(cdc|wdc)_/.test(k)),
    cdp: devtoolsProtocol(win),
    native_tampered: nativeTampered(win, nav),
    user_agent: ua.slice(0, 512),
  };
}

function fromHex(hex) {
  if (typeof hex !== 'string' || hex.length < 64 || hex.length % 2 !== 0 || !/^[0-9a-f]+$/i.test(hex)) return null;
  const out = new Uint8Array(hex.length / 2);
  for (let i = 0; i < out.length; i++) out[i] = parseInt(hex.slice(i * 2, i * 2 + 2), 16);
  return out;
}

function toBase64Url(bytes) {
  let bin = '';
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

let sealKeyCache = null;

function importSealKey(subtle, hex) {
  if (sealKeyCache && sealKeyCache.hex === hex) return sealKeyCache.promise;
  const raw = fromHex(hex);
  if (!raw) return Promise.resolve(null);
  const promise = subtle.importKey('raw', raw, { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']).catch(() => null);
  sealKeyCache = { hex, promise };
  return promise;
}

/**
 * Seals signals into v1.<bucket>.<nonce>.<cipher>.<mac> (default) or, when
 * opts ({ ts, challengeId }) is supplied, v2.<bucket>.<ts>.<nonce>.<cipher>.<mac>
 * bound to (bucket, ts, appKey, action, challengeId) with a 60 s server replay
 * window. Returns null when SEAL_CONFIG is null or WebCrypto is unavailable.
 */
export async function sealSignals(signals, appKey = '', action = '', config = SEAL_CONFIG, opts = null) {
  try {
    if (!config || !config.bucket || !config.key || !signals || typeof signals !== 'object') return null;
    const cryptoObj = globalThis.crypto;
    const subtle = cryptoObj && cryptoObj.subtle;
    if (!subtle || typeof cryptoObj.getRandomValues !== 'function') return null;
    const bucket = String(config.bucket);
    if (!/^\d+$/.test(bucket)) return null;
    const hmacKey = await importSealKey(subtle, config.key);
    if (!hmacKey) return null;

    const enc = new TextEncoder();
    const plain = enc.encode(JSON.stringify(signals));
    const nonce = cryptoObj.getRandomValues(new Uint8Array(12));
    const cipher = new Uint8Array(plain.length);
    const encPrefix = enc.encode('bg-seal-enc\0');
    const blockIn = new Uint8Array(12 + 12 + 4);
    blockIn.set(encPrefix, 0);
    blockIn.set(nonce, 12);
    const view = new DataView(blockIn.buffer);

    for (let off = 0, counter = 0; off < plain.length; off += 32, counter++) {
      view.setUint32(24, counter, false);
      const stream = new Uint8Array(await subtle.sign('HMAC', hmacKey, blockIn));
      const end = Math.min(plain.length, off + 32);
      for (let i = off; i < end; i++) cipher[i] = plain[i] ^ stream[i - off];
    }

    const appBytes = enc.encode(String(appKey || ''));
    const actBytes = enc.encode(String(action || ''));
    if (opts && typeof opts === 'object') {
      const ts = opts.ts != null
        ? Math.floor(Number(opts.ts))
        : Math.floor(Date.now() / 1000) + clockOffsetFor(config);
      if (!Number.isFinite(ts) || ts <= 0) return null;
      const cidBytes = enc.encode(String(opts.challengeId || ''));
      const header = `v2.${bucket}.${ts}.${toBase64Url(nonce)}.${toBase64Url(cipher)}`;
      const headPart = enc.encode(`bg-seal-mac-v2\0${header}\0${appBytes.length}:`);
      const midPart = enc.encode(`\0${actBytes.length}:`);
      const cidPart = enc.encode(`\0${cidBytes.length}:`);
      const macIn = new Uint8Array(headPart.length + appBytes.length + midPart.length + actBytes.length + cidPart.length + cidBytes.length);
      let p = 0;
      macIn.set(headPart, p); p += headPart.length;
      macIn.set(appBytes, p); p += appBytes.length;
      macIn.set(midPart, p); p += midPart.length;
      macIn.set(actBytes, p); p += actBytes.length;
      macIn.set(cidPart, p); p += cidPart.length;
      macIn.set(cidBytes, p);
      const mac = new Uint8Array(await subtle.sign('HMAC', hmacKey, macIn));
      return `${header}.${toBase64Url(mac)}`;
    }

    const header = `v1.${bucket}.${toBase64Url(nonce)}.${toBase64Url(cipher)}`;
    const headPart = enc.encode(`bg-seal-mac\0${header}\0${appBytes.length}:`);
    const midPart = enc.encode(`\0${actBytes.length}:`);
    const macIn = new Uint8Array(headPart.length + appBytes.length + midPart.length + actBytes.length);
    let p = 0;
    macIn.set(headPart, p); p += headPart.length;
    macIn.set(appBytes, p); p += appBytes.length;
    macIn.set(midPart, p); p += midPart.length;
    macIn.set(actBytes, p);
    const mac = new Uint8Array(await subtle.sign('HMAC', hmacKey, macIn));
    return `${header}.${toBase64Url(mac)}`;
  } catch {
    return null;
  }
}

/**
 * Counts pointer movement on the page until the widget is activated, so the
 * server can tell a click that arrived from nowhere from one a hand made.
 */
export function trackInteraction(doc = globalThis.document, now = () => performance.now()) {
  let moves = 0;
  // iOS WebKit synthesises the click after a tap with an empty or "mouse"
  // pointerType; the pointerdown that started it carries the real one.
  let lastDown = { type: '', at: -Infinity };
  const onMove = (e) => {
    if (e.isTrusted) moves++;
  };
  const onDown = (e) => {
    if (e.isTrusted) lastDown = { type: e.pointerType || '', at: now() };
  };
  doc.addEventListener('pointermove', onMove, { passive: true, capture: true });
  doc.addEventListener('pointerdown', onDown, { passive: true, capture: true });
  return {
    /** Snapshot at activation. trigger is the click/keydown event. */
    snapshot(trigger) {
      const keyboard = trigger && trigger.type === 'keydown';
      // Without a trigger (the next puzzle after a wrong answer, verify()
      // from the page's own code) the last press is the best evidence at any
      // age: calling a finger a mouse would hold its answer to mouse rules.
      const recentTouch = (lastDown.type === 'touch' || lastDown.type === 'pen') && (!trigger || now() - lastDown.at < 1000);
      return {
        ms_to_click: Math.round(now()),
        pointer_moves_before_click: moves,
        untrusted_event: !!trigger && trigger.isTrusted === false,
        pointer_type: keyboard ? 'keyboard' : recentTouch ? lastDown.type : (trigger && trigger.pointerType) || 'mouse',
      };
    },
    stop() {
      doc.removeEventListener('pointermove', onMove, { capture: true });
      doc.removeEventListener('pointerdown', onDown, { capture: true });
    },
  };
}
