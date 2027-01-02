// <botguard-widget> — browser side of BotGuard, playing the role of Yidun's
// initNECaptcha. It reports risk signals, gets a challenge whose kind the
// server decides (invisible proof of work, a slider puzzle, or the
// accessible fallback), completes it, exchanges the result for a one-time
// token and puts that token into a hidden form field. The browser never
// holds a secret and never learns its risk score.
//
//   <form method="post" action="/login">
//     <botguard-widget endpoint="https://botguard.example.com" app-key="app_xxx" action="login"></botguard-widget>
//   </form>
//
// Attributes: endpoint, app-key, action, field-name (default botguard_token),
// mode ("embed", "float", "inline" or "popup", see below), auto (start
// without a click), width,
// image-height, size ("compact"), accent, radius, theme ("light", "dark",
// "auto"), lang ("zh-CN", "zh-TW", "en", "auto"), nonce (for a CSP without
// constructable stylesheets), kinds / levels (the kinds the page asks for,
// see selection() below). Events (bubbling): botguard:challenge,
// botguard:verified, botguard:expired, botguard:error, botguard:cancel,
// botguard:trace.
//
// Modes, like Yidun's three forms:
//   embed  (default) a box; clicking it starts, and the puzzle opens below it
//          in the page flow;
//   float  trigger: the puzzle floats over the page while the pointer or
//          focus is on the box (a tap on touch screens), without moving the
//          layout;
//   inline embedded: starts on its own once the widget is visible, so the
//          puzzle is on the page from the start, and again after reset();
//   popup  a dialog, opened by verify() or a bound submit button.
//
// Yidun-style function API (see init() below):
//
//   const bg = BotGuard.init({ element: '#captcha', endpoint, appKey, action: 'login',
//     onVerify(err, ret) { if (!err) form.botguard_token.value = ret.token } });
//   // or popup mode bound to the submit button, like Yidun's "bind" mode:
//   BotGuard.init({ mode: 'popup', bindTo: '#submit', endpoint, appKey, action: 'login' });
//
// Importing this module during server-side rendering is harmless: nothing
// at the top level touches the DOM.

import { collectEnvironment, sealSignals, trackInteraction } from './signals.js';
import { solvePuzzle } from './solver.js';
import { spawnWorker } from './spawn.js';

const SOLVE_TIMEOUT_MS = 60_000;
const WORKER_SILENCE_MS = 5_000; // a worker that says nothing this long is not coming
const EXPIRY_MARGIN_MS = 3_000;
const DEFAULT_TTL_S = 60;
const MAX_TTL_S = 600;
const MAX_FAILURES = 3;
// VERSION travels with every challenge request so the console can count
// widgets too old for the newest kinds; keep it equal to package.json.
export const VERSION = '0.7.0';
const COOLDOWN_MS = 10_000;
const MAX_POINTS = 400; // the gateway's slider.MaxPoints
const MAX_GRID_CLICKS = 24; // the gateway's grid.MaxClicks
const MAX_CLICK_PATH = 120; // downsampled pointer path cap for click and grid puzzles
// Kinds answered with ordered clicks (or 1-Tap single click) on the picture.
const CLICK_KINDS = [
  'click_text', 'click_order', 'click_icon', 'click_shape', 'clock', 'spatial',
  'trace_end', 'spatial_3d', 'motion', 'slit_scan', 'shadow_anomaly', 'hybrid_pop', 'gabor_pop',
];
// Kinds answered by selecting cells of a grid, then confirming.
const GRID_KINDS = ['grid_count', 'mirror', 'gestalt'];

// Classifies a gateway challenge into its interaction UI family, falling back
// to response payload shape when a future gateway introduces new kind names.
export function classifyChallenge(ch) {
  if (!ch || typeof ch !== 'object') return 'none';
  if (ch.kind === 'invisible' || ch.kind === 'fallback') return 'none';
  if (ch.kind === 'slider') return 'slider';
  if (ch.kind === 'rotate') return 'rotate';
  if (ch.kind === 'slider_orbit') return 'orbit';
  if (ch.kind === 'jigsaw') return 'jigsaw';
  if (CLICK_KINDS.includes(ch.kind)) return 'click';
  if (GRID_KINDS.includes(ch.kind)) return 'grid';
  if (ch.orbit) return 'orbit';
  if (ch.rotate) return 'rotate';
  if (ch.slider) return 'slider';
  if (ch.jigsaw) return 'jigsaw';
  if (ch.grid) return 'grid';
  if (ch.click) return 'click';
  return 'none';
}
const SAMPLE_MS = 8; // minimum spacing of trajectory samples
const CLICK_PATH_MS = 16; // minimum spacing of click/grid pointer path samples
const PROGRESS_MS = 100; // minimum spacing of progress repaints

// Built-in texts by language; {name} takes an argument. Pages override any
// key with the texts option (see init()). Server messages for errors are in
// Simplified Chinese, so other languages translate the codes they know.
export const MESSAGES = {
  'zh-CN': {
    dialog: '人机验证', close: '关闭', retry: '重试', confirm: '确认', clear: '重置', refresh: '换一张', fallback: '无法完成验证？',
    bgAlt: '拼图背景', pieceAlt: '拼图块', discAlt: '需要转正的圆盘', iconsAlt: '按顺序要点击的图标', singleIconAlt: '要寻找的目标图形', clickAlt: '点选图片', refAlt: '示例图形',
    jigsawAria: '拖动一块拼图到另一块上交换位置',
    idle: '点击进行人机验证', idleSub: '大多数情况下无需操作，必要时会出现拼图或点选题', expired: '验证已过期，点击重新验证',
    loading: '正在获取验证…', loadingFallback: '正在准备无障碍验证…', checking: '正在校验…', fallbackSolving: '正在进行无障碍验证，需要几秒…',
    progress: '正在验证 {done}/{total}', verified: '验证通过', verifiedSub: '{how}，用时 {s} 秒',
    doneRotate: '旋转对齐完成', doneOrbit: '轨道对齐完成', doneJigsaw: '拼图复原完成', doneSlider: '拼图完成', doneClick: '点选完成', doneGrid: '选择完成',
    doneFallback: '无障碍验证完成', doneWork: '本机计算 {n} 次',
    sliderTitle: '请完成下方拼图', sliderSub: '拖动滑块，使拼图块与缺口对齐', sliderHint: '向右拖动，补全拼图',
    sliderAria: '拖动滑块完成拼图，也可以用左右方向键移动、回车确认',
    orbitTitle: '请沿轨道旋转对齐拼图', orbitSub: '拖动滑块，将拼块对准图案与颜色一致的真缺口（含干扰缺口）', orbitHint: '向右拖动，沿轨道对齐',
    orbitAria: '拖动滑块沿曲线旋转对齐拼图，也可以用左右方向键移动、回车确认',
    rotateTitle: '请转正中间的立像圆盘', rotateSub: '拖动滑块，按重力与光影将立像旋转至竖直向上', rotateHint: '向右拖动，转正圆盘',
    rotateAria: '拖动滑块转动圆盘，也可以用左右方向键转动、回车确认', degrees: '{n} 度',
    stepUpNotice: '请继续完成第二轮安全验证',
    clickTitle: '请按提示依次点击', clickSub: '共 {n} 处', clickOneTitle: '请点击目标位置', clickOneSub: '按提示点一下即可',
    gridTitle: '请按提示选出所有符合的格子', gridSub: '选好后点“确认”',
    jigsawTitle: '请把错位的两块交换回来', jigsawSub: '拖动其中一块，放到另一块上', jigsawDrop: '请把这一块拖到另一块上',
    dragBroken: '拖动被打断，请重新拖动滑块', jigsawBroken: '拖动被打断，请重新拖动',
    wrongSlider: '没有对准，请再试一次', wrongOrbit: '落入了干扰缺口或未对准，请比对拼块内的图案颜色再试',
    wrongJigsaw: '交换的两块不对，请再试一次', wrongGrid: '选择不正确，请再试一次',
    wrongClick: '点击位置或顺序不正确，请再试一次', tooMany: '失败次数过多，请 {s} 秒后重试',
    errorRetry: '{msg}，点击重试', cancelled: '已取消验证', notConnected: '组件尚未插入页面', insecure: '需要在 HTTPS 或 localhost 页面中使用',
    network: '无法连接验证服务（网络错误，或当前来源未被允许）', http: '验证服务返回 HTTP {status}', timeout: '验证计算超时', worker: 'Worker 出错',
  },
  'zh-TW': {
    dialog: '人機驗證', close: '關閉', retry: '重試', confirm: '確認', clear: '重置', refresh: '換一張', fallback: '無法完成驗證？',
    bgAlt: '拼圖背景', pieceAlt: '拼圖塊', discAlt: '需要轉正的圓盤', iconsAlt: '按順序要點擊的圖示', singleIconAlt: '要尋找的目標圖形', clickAlt: '點選圖片', refAlt: '示例圖形',
    jigsawAria: '拖動一塊拼圖到另一塊上交換位置',
    idle: '點擊進行人機驗證', idleSub: '大多數情況下無需操作，必要時會出現拼圖或點選題', expired: '驗證已過期，點擊重新驗證',
    loading: '正在取得驗證…', loadingFallback: '正在準備無障礙驗證…', checking: '正在校驗…', fallbackSolving: '正在進行無障礙驗證，需要幾秒…',
    progress: '正在驗證 {done}/{total}', verified: '驗證通過', verifiedSub: '{how}，用時 {s} 秒',
    doneRotate: '旋轉對齊完成', doneOrbit: '軌道對齊完成', doneJigsaw: '拼圖復原完成', doneSlider: '拼圖完成', doneClick: '點選完成', doneGrid: '選擇完成',
    doneFallback: '無障礙驗證完成', doneWork: '本機計算 {n} 次',
    sliderTitle: '請完成下方拼圖', sliderSub: '拖動滑塊，使拼圖塊與缺口對齊', sliderHint: '向右拖動，補全拼圖',
    sliderAria: '拖動滑塊完成拼圖，也可以用左右方向鍵移動、Enter 確認',
    orbitTitle: '請沿軌道旋轉對齊拼圖', orbitSub: '拖動滑塊，將拼塊對準圖案與顏色一致的真缺口（含干擾缺口）', orbitHint: '向右拖動，沿軌道對齊',
    orbitAria: '拖動滑塊沿曲線旋轉對齊拼圖，也可以用左右方向鍵移動、Enter 確認',
    rotateTitle: '請轉正中間的立像圓盤', rotateSub: '拖動滑塊，按重力與光影將立像旋轉至豎直向上', rotateHint: '向右拖動，轉正圓盤',
    rotateAria: '拖動滑塊轉動圓盤，也可以用左右方向鍵轉動、Enter 確認', degrees: '{n} 度',
    stepUpNotice: '請繼續完成第二輪安全驗證',
    clickTitle: '請按提示依次點擊', clickSub: '共 {n} 處', clickOneTitle: '請點擊目標位置', clickOneSub: '按提示點一下即可',
    gridTitle: '請按提示選出所有符合的格子', gridSub: '選好後點「確認」',
    jigsawTitle: '請把錯位的兩塊交換回來', jigsawSub: '拖動其中一塊，放到另一塊上', jigsawDrop: '請把這一塊拖到另一塊上',
    dragBroken: '拖動被打斷，請重新拖動滑塊', jigsawBroken: '拖動被打斷，請重新拖動',
    wrongSlider: '沒有對準，請再試一次', wrongOrbit: '落入了干擾缺口或未對準，請比對拼塊內的圖案顏色再試',
    wrongJigsaw: '交換的兩塊不對，請再試一次', wrongGrid: '選擇不正確，請再試一次',
    wrongClick: '點擊位置或順序不正確，請再試一次', tooMany: '失敗次數過多，請 {s} 秒後重試',
    errorRetry: '{msg}，點擊重試', cancelled: '已取消驗證', notConnected: '元件尚未插入頁面', insecure: '需要在 HTTPS 或 localhost 頁面中使用',
    network: '無法連線驗證服務（網路錯誤，或目前來源未被允許）', http: '驗證服務回傳 HTTP {status}', timeout: '驗證計算逾時', worker: 'Worker 出錯',
    RATE_LIMITED: '請求過於頻繁，請稍後再試', CHALLENGE_EXPIRED: '驗證已過期，請重試', CHALLENGE_INVALID: '驗證資料無效，請重試',
    CHALLENGE_USED: '驗證已提交，請重試', PROOF_INVALID: '驗證計算結果無效，請重試', ORIGIN_NOT_ALLOWED: '目前來源未被允許',
    APP_FORBIDDEN: '應用程式不可用', ACTION_FORBIDDEN: '此操作未啟用驗證', IP_FORBIDDEN: '目前網路已被限制存取',
    INVALID_REQUEST: '請求參數無效，請重試', INTENT_REQUIRED: '此操作需要伺服器預先簽發業務意圖',
    INTENT_INVALID: '業務意圖憑證無效或已過期', UNAVAILABLE: '驗證服務暫時無法使用，請稍後再試',
  },
  en: {
    dialog: 'Human verification', close: 'Close', retry: 'Retry', confirm: 'Confirm', clear: 'Reset', refresh: 'New puzzle', fallback: 'Can’t complete it?',
    bgAlt: 'Puzzle background', pieceAlt: 'Puzzle piece', discAlt: 'Disc to turn upright', iconsAlt: 'Icons to click in order', singleIconAlt: 'Target shape to find', clickAlt: 'Picture to click on', refAlt: 'Example shape',
    jigsawAria: 'Drag one tile onto another to swap them',
    idle: 'Click to verify you are human', idleSub: 'Usually nothing to do; a puzzle appears only when needed', expired: 'Verification expired, click to verify again',
    loading: 'Loading…', loadingFallback: 'Preparing the accessible check…', checking: 'Checking…', fallbackSolving: 'Running the accessible check, a few seconds…',
    progress: 'Verifying {done}/{total}', verified: 'Verified', verifiedSub: '{how} in {s} s',
    doneRotate: 'Disc turned', doneOrbit: 'Orbit aligned', doneJigsaw: 'Picture restored', doneSlider: 'Puzzle solved', doneClick: 'Clicks done', doneGrid: 'Selection done',
    doneFallback: 'Accessible check done', doneWork: '{n} hashes computed',
    sliderTitle: 'Complete the puzzle', sliderSub: 'Drag the slider so the piece fills the gap', sliderHint: 'Drag right to fill the gap',
    sliderAria: 'Drag to complete the puzzle; or use the arrow keys and press Enter',
    orbitTitle: 'Align the orbiting piece', orbitSub: 'Drag along the curve to match the slot with matching pattern (watch for decoys)', orbitHint: 'Drag right along the orbit',
    orbitAria: 'Drag to move and rotate the piece along the curve; or use the arrow keys and press Enter',
    rotateTitle: 'Turn the 3D figure upright', rotateSub: 'Drag the slider until the object stands upright under gravity', rotateHint: 'Drag right to turn',
    rotateAria: 'Drag to turn the disc; or use the arrow keys and press Enter', degrees: '{n} degrees',
    stepUpNotice: 'Please complete step 2 of 2',
    clickTitle: 'Click as the prompt says', clickSub: '{n} to click', clickOneTitle: 'Click the target', clickOneSub: 'Tap once as prompted',
    gridTitle: 'Select every matching cell', gridSub: 'Then press Confirm',
    jigsawTitle: 'Swap the two misplaced tiles back', jigsawSub: 'Drag one onto the other', jigsawDrop: 'Drop this tile onto another one',
    dragBroken: 'The drag was interrupted, please drag again', jigsawBroken: 'The drag was interrupted, please drag again',
    wrongSlider: 'Not lined up, please try again', wrongOrbit: 'Landed on a decoy or misaligned — match the inner pattern and color',
    wrongJigsaw: 'Those are not the two tiles, please try again', wrongGrid: 'Not the right cells, please try again',
    wrongClick: 'Wrong place or order, please try again', tooMany: 'Too many attempts, try again in {s} s',
    errorRetry: '{msg}. Click to retry', cancelled: 'Verification cancelled', notConnected: 'The widget is not on the page', insecure: 'Needs an HTTPS or localhost page',
    network: 'Cannot reach the verification service (network error, or this site is not allowed)', http: 'The verification service returned HTTP {status}',
    timeout: 'Verification timed out', worker: 'Worker failed',
    RATE_LIMITED: 'Too many requests, please try again later', CHALLENGE_EXPIRED: 'The puzzle expired, please try again', CHALLENGE_INVALID: 'Invalid puzzle data, please try again',
    CHALLENGE_USED: 'Already submitted, please try again', PROOF_INVALID: 'Invalid computation result, please try again', ORIGIN_NOT_ALLOWED: 'This site is not allowed',
    APP_FORBIDDEN: 'This application is unavailable', ACTION_FORBIDDEN: 'Verification is not enabled for this action',
    IP_FORBIDDEN: 'Access from this network is restricted', INVALID_REQUEST: 'Invalid request, please try again',
    INTENT_REQUIRED: 'This action requires a server-signed intent ticket', INTENT_INVALID: 'Invalid or expired intent ticket',
    UNAVAILABLE: 'The verification service is unavailable, please try again later',
  },
};

/** The supported language nearest to a BCP 47 tag; empty means Simplified Chinese, "auto" the browser's language. */
export function language(tag) {
  let t = String(tag || '').trim().toLowerCase();
  if (t === 'auto') t = String(globalThis.navigator?.language || '').toLowerCase();
  if (!t || t === 'zh' || /^zh-(cn|sg|hans)/.test(t)) return 'zh-CN';
  if (/^zh-(tw|hk|mo|hant)/.test(t)) return 'zh-TW';
  if (t.startsWith('zh')) return 'zh-CN';
  return 'en';
}

const format = (text, vars) => String(text).replace(/\{(\w+)\}/g, (m, k) => (vars && k in vars ? String(vars[k]) : m));

// Pointer activity is tracked from page load; environment signals are read at
// activation, when the page is certainly visible.
const interaction = globalThis.document ? trackInteraction() : null;

// Sizing and colour are CSS custom properties, so a host page or app can set
// them on the element (they inherit into the shadow root):
//   --botguard-width         max width of the widget and its panel (360px)
//   --botguard-image-height  max height of puzzle images (unlimited, floor
//                            100px so puzzles stay readable); images keep
//                            their aspect ratio and narrow to fit
//   --botguard-accent        accent colour (#0969da)
//   --botguard-radius        corner radius of the box and panel (8px);
//                            pictures get half of it
// The width / image-height / accent attributes set the same properties, and
// size="compact" tightens spacing for H5 pages and app WebViews.
const STYLE = `
:host { --bg-accent: var(--botguard-accent, #0969da); --bg-img-h: max(100px, var(--botguard-image-height, 9999px));
  --bg-radius: var(--botguard-radius, 8px);
  --bg-surface: #f6f8fa; --bg-panel: #fff; --bg-line: #d0d7de; --bg-text: #1f2328; --bg-muted: #656d76; --bg-faint: #8c959f;
  --bg-track: #eaeef2; --bg-ok: #1a7f37; --bg-ok-soft: #f0fff4; --bg-bad: #cf222e; --bg-bad-soft: #fff5f5;
  color: var(--bg-text);
  display: block; width: 100%; max-width: var(--botguard-width, 360px); box-sizing: border-box;
  font: 14px/1.5 -apple-system, "PingFang SC", "Microsoft YaHei", sans-serif; }
*, *::before, *::after { box-sizing: border-box; }
.box { display: flex; align-items: center; gap: 12px; padding: 9px 14px; border: 1px solid var(--bg-line);
  border-radius: var(--bg-radius); background: var(--bg-surface); cursor: pointer; -webkit-user-select: none; user-select: none; min-height: 44px; }
.box[data-state="solving"], .box[data-state="loading"] { cursor: progress; }
.box[data-state="puzzle"], .box[data-state="cooldown"] { cursor: default; }
.box[data-state="verified"] { cursor: default; border-color: var(--bg-ok); background: var(--bg-ok-soft); }
.box[data-state="error"], .box[data-state="cooldown"] { border-color: var(--bg-bad); background: var(--bg-bad-soft); }
.mark { width: 22px; height: 22px; flex: none; border: 2px solid var(--bg-faint); border-radius: 50%; display: grid; place-items: center; }
[data-state="loading"] .mark, [data-state="solving"] .mark { border-color: var(--bg-accent); border-top-color: transparent; animation: spin .8s linear infinite; }
[data-state="puzzle"] .mark { border-color: var(--bg-accent); }
[data-state="verified"] .mark { border-color: var(--bg-ok); background: var(--bg-ok); color: #fff; }
[data-state="verified"] .mark::after { content: "✓"; font-size: 14px; font-weight: 700; }
[data-state="error"] .mark, [data-state="cooldown"] .mark { border-color: var(--bg-bad); color: var(--bg-bad); }
[data-state="error"] .mark::after, [data-state="cooldown"] .mark::after { content: "!"; font-weight: 700; }
.text { flex: 1; min-width: 0; }
.title { color: var(--bg-text); }
.sub { color: var(--bg-muted); font-size: 12px; line-height: 1.4; }
.bar { height: 4px; margin-top: 6px; border-radius: 2px; background: var(--bg-line); overflow: hidden; display: none; }
[data-state="solving"] .bar { display: block; }
.bar > i { display: block; height: 100%; width: 0; background: var(--bg-accent); transition: width .15s; }
.brand { font-size: 11px; color: var(--bg-faint); flex: none; }
.panel { position: relative; margin-top: 6px; padding: 8px; border: 1px solid var(--bg-line); border-radius: var(--bg-radius); background: var(--bg-panel); }
.panel:focus { outline: none; }
.panel.shake { animation: shake .4s; }
/* The panel header repeats the status line; only popup mode, which hides the box, shows it. */
.head { display: none; align-items: center; gap: 10px; }
.panel[data-view="puzzle"] .head { margin-bottom: 8px; }
.panel[data-view="status"] .body { display: none; }
.retry { display: none; flex: none; border: 1px solid var(--bg-accent); border-radius: 6px; background: none; color: var(--bg-accent);
  cursor: pointer; padding: 4px 12px; font: inherit; }
.panel[data-state="error"] .retry { display: block; }
/* Images keep their aspect ratio: capping the height narrows them instead. */
.stage, .track { width: min(100%, calc(var(--bg-img-h) * 2)); margin-left: auto; margin-right: auto; }
.stage { position: relative; aspect-ratio: 2 / 1; overflow: hidden; border-radius: calc(var(--bg-radius) / 2); background: var(--bg-track); touch-action: none; }
.stage img { position: absolute; display: block; user-select: none; -webkit-user-drag: none; pointer-events: none; }
.stage .bg { top: 0; left: 0; width: 100%; height: 100%; }
.stage .piece { left: 0; filter: drop-shadow(0 0 2px rgba(0,0,0,.6)); }
/* Rotate: the same drag turns a disc instead of moving a piece. */
.stage[data-kind="rotate"], .track[data-kind="rotate"] { width: min(100%, calc(var(--bg-img-h) * 1.6)); }
.stage[data-kind="rotate"] { aspect-ratio: 8 / 5; }
.stage .disc { border-radius: 50%; box-shadow: 0 0 0 2px rgba(255,255,255,.85), 0 3px 10px rgba(0,0,0,.35); will-change: transform; }
.track { position: relative; height: 34px; margin-top: 8px; border-radius: 17px; background: var(--bg-track); touch-action: none; }
.track .fill { position: absolute; left: 0; top: 0; bottom: 0; border-radius: 17px; background: var(--bg-accent); opacity: .15; }
.track .hint { position: absolute; top: 0; right: 0; bottom: 0; left: 0; display: grid; place-items: center; color: var(--bg-muted); font-size: 13px;
  pointer-events: none; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; padding-left: 36px; }
.track .handle { position: absolute; top: 0; left: 0; height: 100%; min-width: 36px; border-radius: 17px; background: var(--bg-accent); color: #fff;
  display: grid; place-items: center; cursor: grab; touch-action: none; -webkit-user-select: none; user-select: none; box-shadow: 0 1px 3px rgba(0,0,0,.3); }
.track .handle:focus-visible { outline: 3px solid var(--bg-accent); outline-offset: 2px; }
.track .handle.dragging { cursor: grabbing; }
.foot { display: flex; justify-content: space-between; align-items: center; margin-top: 4px; font-size: 12px; }
.foot button { border: 0; background: none; color: var(--bg-accent); cursor: pointer; padding: 3px 0; font: inherit; }
/* No reserved line: an error appears with a shake, so the shift is expected. */
.msg { font-size: 12px; line-height: 1.4; color: var(--bg-bad); margin-top: 4px; }
.msg[data-tone="info"] { color: var(--bg-accent); }
.msg:empty { display: none; }
.prompt { font-size: 14px; color: var(--bg-text); margin-bottom: 8px; font-weight: 600; }
.cstage { position: relative; width: min(100%, calc(var(--bg-img-h) * 1.6)); margin: 0 auto; aspect-ratio: 8 / 5; overflow: hidden;
  border-radius: calc(var(--bg-radius) / 2); background: var(--bg-track); cursor: crosshair; touch-action: manipulation; }
.cstage img, .cstage canvas { position: absolute; top: 0; left: 0; width: 100%; height: 100%; user-select: none; -webkit-user-select: none; -webkit-user-drag: none; pointer-events: none; }
.cstage .mark-dot { position: absolute; width: 24px; height: 24px; margin: -12px 0 0 -12px; border-radius: 50%; background: var(--bg-accent);
  color: #fff; font: 600 13px/24px sans-serif; text-align: center; box-shadow: 0 0 0 2px #fff; pointer-events: none; }
.foot .left button { margin-right: 12px; }
.prompt-img { display: block; height: 30px; margin: -2px 0 8px; border-radius: 6px; }
.prompt-img.single { height: 46px; width: auto; border: 1px solid var(--bg-line); box-shadow: 0 1px 2px rgba(0,0,0,.06); }
.prompt-img.ref { height: 56px; }
/* Grid kinds: cells over the picture toggle on click; Confirm submits. */
.cstage .cells { position: absolute; top: 0; right: 0; bottom: 0; left: 0; display: grid; }
.cstage .cell { position: relative; border-radius: 3px; cursor: pointer; transition: background-color .12s, box-shadow .12s; }
@media (hover: hover) { .cstage .cell:hover:not(.on) { background: rgba(9, 105, 218, .07); } }
.cstage .cell.on { box-shadow: inset 0 0 0 3px var(--bg-accent); background: rgba(9, 105, 218, .16); }
.cstage .cell.on::after { content: "✓"; position: absolute; top: 3px; right: 3px; width: 18px; height: 18px; border-radius: 50%;
  background: var(--bg-accent); color: #fff; font: 700 12px/18px sans-serif; text-align: center; box-shadow: 0 0 0 2px #fff; }
.confirm { display: block; width: min(100%, calc(var(--bg-img-h) * 1.6)); margin: 8px auto 0; padding: 7px 0; border: 0; border-radius: 6px;
  background: var(--bg-accent); color: #fff; font: inherit; cursor: pointer; }
.confirm:disabled { opacity: .45; cursor: default; }
/* Jigsaw: tiles cut from one image; the dragged one follows the pointer. */
.jstage { position: relative; width: min(100%, calc(var(--bg-img-h) * 1.6)); margin: 0 auto; aspect-ratio: 8 / 5; overflow: hidden;
  border-radius: calc(var(--bg-radius) / 2); background: var(--bg-track); touch-action: none; -webkit-user-select: none; user-select: none; display: grid; }
.jstage .tile { background-repeat: no-repeat; cursor: grab; box-shadow: inset 0 0 0 .5px rgba(255,255,255,.55); touch-action: none; }
.jstage .tile.lifted { position: relative; z-index: 2; cursor: grabbing; box-shadow: 0 6px 18px rgba(0,0,0,.35), 0 0 0 2px #fff; transition: none; }
.jstage .tile.over { box-shadow: inset 0 0 0 3px var(--bg-accent); }
[hidden] { display: none !important; }

/* Older Safari: no aspect-ratio before 15, no color-mix() before 16.2. */
@supports not (aspect-ratio: 1 / 1) {
  .stage::before, .cstage::before { content: ""; display: block; }
  .stage::before { padding-top: 50%; }
  .stage[data-kind="rotate"]::before { padding-top: 62.5%; }
  .cstage::before { padding-top: 62.5%; }
  .jstage { height: calc(min(100%, var(--bg-img-h) * 1.6) * .625); }
}
@supports (background: color-mix(in srgb, red 50%, white)) {
  .track .fill { background: color-mix(in srgb, var(--bg-accent) 15%, var(--bg-panel)); opacity: 1; }
  .track .handle:focus-visible { outline-color: color-mix(in srgb, var(--bg-accent) 50%, var(--bg-panel)); outline-offset: 0; }
  @media (hover: hover) { .cstage .cell:hover:not(.on) { background: color-mix(in srgb, var(--bg-accent) 8%, transparent); } }
  .cstage .cell.on { background: color-mix(in srgb, var(--bg-accent) 18%, transparent); }
}

/* Compact: for H5 pages and app WebViews where vertical space is tight. */
:host([size="compact"]) { font-size: 13px; }
:host([size="compact"]) .box { padding: 6px 10px; gap: 8px; min-height: 36px; }
:host([size="compact"]) .mark { width: 18px; height: 18px; }
:host([size="compact"]) .sub, :host([size="compact"]) .brand { display: none; }
:host([size="compact"]) .panel { padding: 8px; margin-top: 6px; }
:host([size="compact"]) .track { height: 30px; margin-top: 6px; }
:host([size="compact"]) .prompt { font-size: 13px; margin-bottom: 6px; }
:host([size="compact"]) .foot { margin-top: 2px; }
:host([size="compact"]) .msg { margin-top: 2px; }

/* Popup: centred without transforms (the shake animation owns transform),
   inside the safe area, never taller than the viewport; images shrink on
   short screens such as landscape phones or small app WebViews. */
:host([mode="popup"]) { --bg-img-h: max(100px, min(var(--botguard-image-height, 9999px), 38vh)); }
:host([mode="popup"]) .box { display: none; }
:host([mode="popup"]) .head { display: flex; }
:host([mode="popup"]) .panel { position: fixed; z-index: 2147483001; margin: auto; height: fit-content; top: 12px; right: 12px; bottom: 12px; left: 12px;
  inset: max(12px, env(safe-area-inset-top)) max(12px, env(safe-area-inset-right)) max(12px, env(safe-area-inset-bottom)) max(12px, env(safe-area-inset-left));
  width: min(var(--botguard-width, 360px), calc(100vw - 24px)); max-height: calc(100vh - 24px); max-height: calc(100dvh - 24px);
  overflow: auto; padding-top: 28px; box-shadow: 0 12px 40px rgba(0,0,0,.3); }
.backdrop { display: none; }
/* Float (trigger): the panel floats above the box, or below when there is no
   room above, without moving the page; it shows while the pointer or focus
   is on the widget. */
:host([mode="float"]) { position: relative; }
:host([mode="float"]) .panel { position: absolute; left: 0; right: 0; bottom: calc(100% + 6px); margin-top: 0; z-index: 2147483000;
  box-shadow: 0 8px 28px rgba(0,0,0,.18); }
:host([mode="float"]) .panel[data-place="below"] { bottom: auto; top: calc(100% + 6px); }
:host([mode="popup"]) .panel:not([hidden]) + .backdrop { display: block; position: fixed; top: 0; right: 0; bottom: 0; left: 0; z-index: 2147483000;
  background: rgba(0,0,0,.35); }
.close { display: none; position: absolute; right: 6px; top: 2px; border: 0; background: none; font-size: 20px; line-height: 24px;
  padding: 2px 6px; color: var(--bg-muted); cursor: pointer; }
:host([mode="popup"]) .close { display: block; }
/* Dark theme: theme="dark", or theme="auto" when the system is dark. */
:host([theme="dark"]) { --bg-surface: #161b22; --bg-panel: #0d1117; --bg-line: #30363d; --bg-text: #e6edf3; --bg-muted: #9198a1;
  --bg-faint: #6e7681; --bg-track: #21262d; --bg-ok: #3fb950; --bg-ok-soft: #12261e; --bg-bad: #f85149; --bg-bad-soft: #2d1517; }
@media (prefers-color-scheme: dark) {
  :host([theme="auto"]) { --bg-surface: #161b22; --bg-panel: #0d1117; --bg-line: #30363d; --bg-text: #e6edf3; --bg-muted: #9198a1;
    --bg-faint: #6e7681; --bg-track: #21262d; --bg-ok: #3fb950; --bg-ok-soft: #12261e; --bg-bad: #f85149; --bg-bad-soft: #2d1517; }
}
@keyframes spin { to { transform: rotate(360deg); } }
@keyframes shake { 0%, 100% { transform: none; } 25% { transform: translateX(-6px); } 75% { transform: translateX(6px); } }
`;

const TEMPLATE = `
  <div class="box" part="box" role="button" tabindex="0" data-state="idle">
    <span class="mark"></span>
    <span class="text"><div class="title"></div><div class="sub"></div><div class="bar"><i></i></div></span>
    <span class="brand">BotGuard</span>
  </div>
  <div class="panel" part="panel" hidden role="dialog" data-t-aria="dialog" tabindex="-1" data-view="status">
    <button type="button" class="close" data-t-aria="close">×</button>
    <div class="head"><span class="mark"></span>
      <span class="text"><div class="title" aria-live="polite"></div><div class="sub"></div><div class="bar"><i></i></div></span>
      <button type="button" class="retry" data-t="retry"></button></div>
    <div class="body">
      <div class="slider-ui">
        <div class="stage"><img class="bg" data-t-alt="bgAlt"><img class="piece" data-t-alt="pieceAlt"><img class="disc" data-t-alt="discAlt" hidden></div>
        <div class="track"><div class="fill"></div><div class="hint" data-t="sliderHint"></div>
          <div class="handle" role="slider" tabindex="0" data-t-aria="sliderAria" aria-valuemin="0">➜</div></div>
      </div>
      <div class="click-ui" hidden>
        <div class="prompt" aria-live="polite"></div>
        <img class="prompt-img" data-t-alt="iconsAlt" hidden>
        <div class="cstage"><img class="cimg" data-t-alt="clickAlt"><canvas class="ccanvas" hidden></canvas><div class="marks"></div><div class="cells" hidden></div></div>
        <button type="button" class="confirm" data-t="confirm" hidden disabled></button>
      </div>
      <div class="jigsaw-ui" hidden>
        <div class="jstage" role="application" data-t-aria="jigsawAria"></div>
      </div>
      <div class="msg" aria-live="polite"></div>
      <div class="foot"><span class="left"><button type="button" class="clear" data-t="clear" hidden></button><button type="button" class="refresh" data-t="refresh"></button></span>
        <button type="button" class="fallback" data-t="fallback"></button></div>
    </div>
  </div>
  <div class="backdrop"></div>`;

function expectedAttempts(targetHex) {
  // 2^256 / target, estimated from the leading 48 bits; good enough for a progress bar.
  const lead = parseInt(targetHex.slice(0, 12), 16);
  return lead === 0 ? Infinity : Math.max(1, Math.round(2 ** 48 / lead));
}

// transport, when set, sends the request instead of fetch: ({ url, body })
// => Promise<{ status, data }>, data being the response body, parsed or not.
// A uni-app App uses it to send from its logic layer, because its WebView
// has no usable origin (see README, "uni-app App 端").
async function postJSON(url, body, transport) {
  let status = 0;
  let json = null;
  try {
    if (transport) {
      const res = await transport({ url, body: JSON.stringify(body) });
      status = Number(res && res.status) || 0;
      json = res && res.data;
      if (typeof json === 'string') {
        try { json = JSON.parse(json); } catch { json = null; }
      }
    } else {
      // text/plain keeps this a CORS "simple request": no preflight round trip.
      const resp = await fetch(url, { method: 'POST', headers: { 'Content-Type': 'text/plain' }, body: JSON.stringify(body), credentials: 'omit' });
      status = resp.status;
      try { json = await resp.json(); } catch { /* handled below */ }
    }
  } catch {
    throw Object.assign(new Error('无法连接验证服务（网络错误，或当前来源未被允许）'), { code: 'NETWORK' });
  }
  if (!(status >= 200 && status < 300) || !json || json.code !== 'OK') {
    throw Object.assign(new Error((json && json.message) || `验证服务返回 HTTP ${status}`), { code: (json && json.code) || `HTTP_${status}`, status });
  }
  return json.data;
}

// The app's appearance set in the console (GET /v1/ui), fetched once per
// gateway and app however many widgets the page has. A failure means none.
const remoteUI = new Map();

function fetchUI(endpoint, appKey) {
  const key = `${endpoint}\n${appKey}`;
  if (!remoteUI.has(key)) {
    remoteUI.set(key, fetch(`${endpoint}/v1/ui?app_key=${encodeURIComponent(appKey)}`, { credentials: 'omit' })
      .then((r) => r.json()).then((j) => (j && j.code === 'OK' && j.data && typeof j.data === 'object' ? j.data : null))
      .catch(() => null));
  }
  return remoteUI.get(key);
}

// Milliseconds the token stays usable. The relative expires_in does not
// depend on the client clock; expires_at is the fallback for gateways that
// do not send it, and an implausible result (a clock far off) means the
// default lifetime.
function tokenTTL(sol) {
  let s = Number(sol.expires_in);
  if (!(s > 0 && s <= MAX_TTL_S)) s = sol.expires_at - Date.now() / 1000;
  if (!(s > 0 && s <= MAX_TTL_S)) s = DEFAULT_TTL_S;
  return Math.max(0, s * 1000 - EXPIRY_MARGIN_MS);
}

const round1 = (v) => Math.round(v * 10) / 10;
const clampNum = (v, lo, hi) => Math.max(lo, Math.min(hi, v));

// Downsampled pointer movements over a click or grid stage in image pixels
// ([ms since panel shown, x, y], >= 16 ms spacing, capped at 120 samples).
function clickPathTracker(stage, width, height, shownAt, margin = 0) {
  let pts = [];
  let gap = CLICK_PATH_MS;
  const push = (sample) => {
    const rect = stage.getBoundingClientRect();
    const scaleX = rect.width / width;
    const scaleY = rect.height / height;
    if (!(scaleX > 0 && scaleY > 0)) return;
    const rawX = (sample.clientX - rect.left) / scaleX;
    const rawY = (sample.clientY - rect.top) / scaleY;
    if (!(rawX >= -margin && rawY >= -margin && rawX <= width + margin && rawY <= height + margin)) return;
    const rx = margin > 0 ? round1(rawX) : round1(clampNum(rawX, 0, width - 0.1));
    const ry = margin > 0 ? round1(rawY) : round1(clampNum(rawY, 0, height - 0.1));
    const pt = [round1(sample.timeStamp - shownAt), rx, ry];
    const last = pts.at(-1);
    if (last && pt[0] - last[0] < gap) return;
    if (pts.length >= MAX_CLICK_PATH) {
      pts = pts.filter((_, i) => i % 2 === 0);
      gap *= 2;
    }
    pts.push(pt);
  };
  return {
    record(e) {
      if (e.isPrimary === false) return;
      const samples = e.getCoalescedEvents ? e.getCoalescedEvents() : [e];
      for (const s of samples.length ? samples : [e]) push(s);
    },
    clear() {
      pts = [];
      gap = CLICK_PATH_MS;
    },
    points() {
      return pts;
    },
  };
}

// Accepts "320", "320px", "100%", "20rem": bare numbers mean pixels.
function cssLength(v) {
  return /^\d+(\.\d+)?$/.test(v) ? `${v}px` : v;
}

function completeDwells(dwells, count) {
  if (!Array.isArray(dwells) || dwells.length !== count || count === 0) return false;
  for (let i = 0; i < count; i++) {
    if (typeof dwells[i] !== 'number' || !Number.isFinite(dwells[i])) return false;
  }
  return true;
}

function firstMoveDelta(e, shownAt) {
  if (!e || typeof e.timeStamp !== 'number') return null;
  const dt = e.timeStamp - shownAt;
  return dt > 0 && dt < 300_000 ? round1(dt) : null;
}

// Kind lists: "slider, rotate" (or "*"); a ladder is tiers separated by ";",
// "invisible; slider, rotate; spatial". Empty entries drop out.
const kindList = (s) => String(s || '').split(/[\s,]+/).filter(Boolean);
const kindLevels = (s) => String(s || '').split(';').map(kindList).filter((t) => t.length);

/**
 * The challenge request's kind selection from the kinds / levels attributes:
 * one kind or several to pick from at random ("*" for every kind the action
 * offers), or a ladder the gateway walks with the user's behaviour. The
 * gateway only honours kinds the action offers, and a suspicious client
 * still gets the hardest one.
 */
function selection(el) {
  const levels = kindLevels(el.getAttribute('levels'));
  if (levels.length) return { levels };
  const kinds = kindList(el.getAttribute('kinds'));
  return kinds.length ? { kinds } : {};
}

// init() options accept arrays as well as the attribute strings.
const kindsAttr = (v) => (Array.isArray(v) ? v.join(',') : String(v));
const levelsAttr = (v) => (Array.isArray(v) ? v.map((t) => (Array.isArray(t) ? t.join(',') : String(t))).join(';') : String(v));

const errorWith = (message, code, extra) => Object.assign(new Error(message), { code, ...extra });
const cancelled = () => errorWith('已取消验证', 'CANCELLED');

// One verification attempt. Whatever it starts (workers, timers, puzzle
// listeners) registers its cleanup here, so ending the attempt stops exactly
// its own work: a late timer of an abandoned attempt cannot touch a newer one.
function newRound() {
  const cleanups = new Set();
  const round = {
    live: true,
    /** Runs fn when the round ends (now, if it already has); returns an undo. */
    defer(fn) {
      if (!round.live) {
        fn();
        return () => {};
      }
      cleanups.add(fn);
      return () => cleanups.delete(fn);
    },
    /** setTimeout that is cleared when the round ends; returns a cancel. */
    after(ms, fn) {
      const id = setTimeout(() => {
        undo();
        if (round.live) fn();
      }, ms);
      const undo = round.defer(() => clearTimeout(id));
      return () => {
        clearTimeout(id);
        undo();
      };
    },
    end() {
      if (!round.live) return;
      round.live = false;
      for (const fn of cleanups) fn();
      cleanups.clear();
    },
  };
  return round;
}

// Constructed stylesheets are not subject to the page's CSP style-src, so a
// strict CSP needs nothing extra. Browsers without them get a <style>
// element carrying the page's nonce.
let sharedSheet = null;

function adoptStyle(root, nonce) {
  try {
    if ('adoptedStyleSheets' in root && typeof CSSStyleSheet === 'function' && 'replaceSync' in CSSStyleSheet.prototype) {
      if (!sharedSheet) {
        const sheet = new CSSStyleSheet();
        sheet.replaceSync(STYLE);
        sharedSheet = sheet;
      }
      root.adoptedStyleSheets = [sharedSheet];
      return;
    }
  } catch { /* e.g. a sheet from another document: use a <style> element */ }
  const style = document.createElement('style');
  if (nonce) style.setAttribute('nonce', nonce);
  style.textContent = STYLE;
  root.prepend(style);
}

// Outside a browser (server-side rendering) there is no HTMLElement; the
// class is still defined so importing never throws, but it is not registered.
const ElementBase = globalThis.HTMLElement ?? class {};

export class BotGuardWidget extends ElementBase {
  static observedAttributes = ['width', 'image-height', 'accent', 'radius', 'endpoint', 'app-key', 'action', 'intent', 'field-name', 'lang', 'mode'];

  /** Optional replacement for fetch, see postJSON. */
  transport = null;

  /** Server-signed bgi1 intent ticket sent with POST /v1/challenges when non-empty. */
  get intent() {
    return this.getAttribute('intent') || '';
  }

  set intent(v) {
    this.setIntent(v);
  }

  setIntent(v) {
    if (v == null || v === '') this.removeAttribute('intent');
    else this.setAttribute('intent', String(v));
  }

  #texts = null;
  #remote = null; // the console's appearance for this app, once fetched

  /**
   * Texts replacing the built-in ones, by key (see MESSAGES), either for
   * every language ({ idle: '…' }) or per language ({ en: { idle: '…' } }).
   */
  get texts() {
    return this.#texts;
  }

  set texts(v) {
    this.#texts = v && typeof v === 'object' ? v : null;
    if (this.#root) this.#retext();
  }

  attributeChangedCallback(name, old, value) {
    const prop = { width: '--botguard-width', 'image-height': '--botguard-image-height', accent: '--botguard-accent', radius: '--botguard-radius' }[name];
    if (prop) {
      if (value) this.style.setProperty(prop, name === 'accent' ? value : cssLength(value));
      else this.style.removeProperty(prop);
      return;
    }
    if (name === 'lang') {
      if (this.#root && old !== value) this.#retext();
      return;
    }
    if (name === 'mode') {
      if (this.#root && old !== value) this.#modeChanged();
      return;
    }
    if ((name === 'endpoint' || name === 'app-key') && this.#root && old !== value) this.#loadRemote();
    if (!this.#root || old === value) return;
    if (name === 'field-name') this.#input.name = value || 'botguard_token';
    // A token, or an attempt under way, belongs to the old endpoint, app or
    // action and would be rejected: start over.
    if (this.#token || ['loading', 'solving', 'puzzle'].includes(this.#box.dataset.state)) this.reset();
  }

  #root;
  #box;
  #panel;
  #input;
  #round = newRound();
  #pending = null; // the verify() promise every caller shares, with its settle functions
  #view = null; // 'puzzle' while a puzzle is on screen
  #dialogOpen = false; // popup mode: the dialog is up for the current attempt
  #floatShown = false; // float mode: the pointer or focus is on the widget
  #floatTimer = 0;
  #outsideDown = null; // float mode: closes the panel on a tap elsewhere
  #outsideKey = null; // float mode: closes the panel on Esc
  #visibleWait = null; // inline mode: stops waiting for the widget to be seen
  #returnFocus = null; // popup mode: where focus goes back to when the dialog closes
  #token = '';
  #tokenDeadline = 0; // performance.now() when the token stops being usable
  #expiryTimer = 0;
  #failures = 0;
  #cooldownUntil = 0; // performance.now() when the cooldown ends; 0 = none
  #cooldownTimer = 0;

  // The language for this widget: its lang attribute ("auto" for the
  // browser's language), else the console's, else Simplified Chinese.
  #lang() {
    return language(this.getAttribute('lang') ?? this.#remote?.lang);
  }

  // The page's text for key, else the console's, else the built-in one.
  #text(key) {
    const lang = this.#lang();
    const own = this.#texts;
    // The console's texts are written in its language (Simplified Chinese
    // when it has none or follows the browser), so other languages skip them.
    const rl = this.#remote?.lang;
    const remote = language(rl && rl !== 'auto' ? rl : '') === lang ? this.#remote?.texts : null;
    const v = (own && ((own[lang] && typeof own[lang] === 'object' ? own[lang][key] : undefined) ?? (typeof own[key] === 'string' ? own[key] : undefined)))
      ?? (remote && typeof remote[key] === 'string' ? remote[key] : undefined);
    return v ?? MESSAGES[lang]?.[key] ?? MESSAGES['zh-CN'][key] ?? '';
  }

  // Fetches the console's appearance (unless remote-ui="off", or a custom
  // transport, which only sends challenge requests) and applies what the
  // page has not set itself.
  async #loadRemote() {
    const endpoint = (this.getAttribute('endpoint') || '').replace(/\/+$/, '');
    const appKey = this.getAttribute('app-key') || '';
    if (!endpoint || !appKey || this.getAttribute('remote-ui') === 'off' || this.transport || !globalThis.fetch) return;
    const ui = await fetchUI(endpoint, appKey);
    if (!ui || !this.#root || (this.getAttribute('endpoint') || '').replace(/\/+$/, '') !== endpoint || this.getAttribute('app-key') !== appKey) return;
    this.#remote = ui;
    if (ui.theme && !this.hasAttribute('theme')) this.setAttribute('theme', ui.theme);
    if (ui.accent && !this.hasAttribute('accent') && !this.style.getPropertyValue('--botguard-accent')) this.style.setProperty('--botguard-accent', ui.accent);
    if (ui.radius != null && !this.hasAttribute('radius') && !this.style.getPropertyValue('--botguard-radius')) {
      this.style.setProperty('--botguard-radius', `${Number(ui.radius)}px`);
    }
    this.#retext();
  }

  #t(key, vars) {
    return format(this.#text(key), vars);
  }

  // Applies the language to the fixed parts of the panel, and to the status
  // line when it is one that does not depend on an attempt.
  #retext() {
    for (const el of this.#root.querySelectorAll('[data-t]')) el.textContent = this.#t(el.dataset.t);
    for (const el of this.#root.querySelectorAll('[data-t-aria]')) el.setAttribute('aria-label', this.#t(el.dataset.tAria));
    for (const el of this.#root.querySelectorAll('[data-t-alt]')) el.alt = this.#t(el.dataset.tAlt);
    if (this.#box.dataset.state === 'idle' && !this.#token) this.#idle();
  }

  connectedCallback() {
    if (this.#root) return this.#reconnected();
    this.#root = this.attachShadow({ mode: 'open' });
    this.#root.innerHTML = TEMPLATE;
    adoptStyle(this.#root, this.nonce || this.getAttribute('nonce') || '');
    this.#box = this.#root.querySelector('.box');
    this.#panel = this.#root.querySelector('.panel');
    this.#box.addEventListener('click', (e) => this.start({ trigger: e }));
    this.#box.addEventListener('keydown', (e) => (e.key === 'Enter' || e.key === ' ') && (e.preventDefault(), this.start({ trigger: e })));
    this.#root.querySelector('.refresh').addEventListener('click', (e) => this.#begin({ trigger: e }));
    this.#root.querySelector('.fallback').addEventListener('click', (e) => this.#begin({ trigger: e, fallback: true }));
    this.#root.querySelector('.retry').addEventListener('click', (e) => {
      this.#panel.focus({ preventScroll: true }); // the button hides itself; keep focus in the dialog
      this.start({ trigger: e });
    });
    this.#root.querySelector('.close').addEventListener('click', () => this.#close());
    this.#panel.addEventListener('keydown', (e) => this.#dialogKey(e));
    this.#listenFloat();
    document.addEventListener('pointerdown', this.#outsideDown, true);
    document.addEventListener('keydown', this.#outsideKey);
    // The hidden field lives in light DOM so the surrounding form submits it.
    this.#input = document.createElement('input');
    this.#input.type = 'hidden';
    this.#input.name = this.getAttribute('field-name') || 'botguard_token';
    this.appendChild(this.#input);
    this.#retext();
    this.#idle();
    this.#loadRemote();
    this.#autoStart();
  }

  #mode() {
    const m = this.getAttribute('mode');
    return m === 'popup' || m === 'float' || m === 'inline' ? m : 'embed';
  }

  // Starts without a click: the auto attribute, or inline mode once the
  // widget is on screen in a visible tab (environment signals read in a
  // background tab are wrong, and an unseen widget should not cost a
  // challenge).
  #autoStart() {
    this.#visibleWait?.();
    this.#visibleWait = null;
    if (this.#mode() !== 'inline') {
      // The auto attribute is judged as before, like a click at load time.
      if (this.hasAttribute('auto')) this.start();
      return;
    }
    let seen = !globalThis.IntersectionObserver;
    const go = () => {
      if (!seen || document.visibilityState === 'hidden' || this.#mode() !== 'inline') return;
      this.#visibleWait?.();
      this.#visibleWait = null;
      this.start({ auto: true });
    };
    const io = globalThis.IntersectionObserver && new IntersectionObserver((entries) => {
      if (entries.some((e) => e.isIntersecting)) {
        seen = true;
        go();
      }
    });
    io?.observe(this);
    document.addEventListener('visibilitychange', go);
    this.#visibleWait = () => {
      io?.disconnect();
      document.removeEventListener('visibilitychange', go);
    };
    go();
  }

  // Float mode: show the panel while the pointer or focus is on the widget,
  // start verifying when it arrives, hide it shortly after it leaves unless
  // a drag is under way. A tap elsewhere hides it on touch screens.
  #listenFloat() {
    const float = () => this.#mode() === 'float';
    const show = (e) => {
      clearTimeout(this.#floatTimer);
      if (!this.#floatShown) {
        this.#floatShown = true;
        this.#render();
      }
      // Only from idle: passing over the box after an error (rate limited,
      // origin not allowed) should not send the request again.
      if (e && this.#box.dataset.state === 'idle') this.start({ trigger: e });
    };
    const hide = (delay) => {
      clearTimeout(this.#floatTimer);
      this.#floatTimer = setTimeout(() => {
        if (this.#root.querySelector('.dragging, .lifted')) return hide(Math.max(delay, 100));
        this.#floatShown = false;
        this.#render();
      }, delay);
    };
    this.addEventListener('pointerenter', (e) => float() && e.pointerType === 'mouse' && show(e));
    this.addEventListener('pointerleave', (e) => float() && e.pointerType === 'mouse' && hide(300));
    this.addEventListener('focusin', () => float() && show(null));
    this.addEventListener('focusout', (e) => float() && !this.contains(e.relatedTarget) && hide(0));
    this.#box.addEventListener('click', () => float() && show(null));
    // Enter or Space on the box brings back a panel hidden with Esc.
    this.#box.addEventListener('keydown', (e) => float() && (e.key === 'Enter' || e.key === ' ') && show(null));
    this.#outsideDown = (e) => {
      if (float() && this.#floatShown && !e.composedPath().includes(this)) hide(0);
    };
    // Esc with focus elsewhere on the page, e.g. after showing it by hovering.
    this.#outsideKey = (e) => {
      if (float() && this.#floatShown && e.key === 'Escape' && !e.composedPath().includes(this)) hide(0);
    };
    this.#floatHide = () => hide(0);
  }

  #floatHide = () => {};

  // The mode attribute changed at run time: the panel follows it, an attempt
  // under way carries on, and an idle inline widget loads its puzzle.
  #modeChanged() {
    this.#visibleWait?.();
    this.#visibleWait = null;
    this.#floatShown = false;
    // Popup mode shows the dialog for the whole attempt.
    this.#dialogOpen = this.#mode() === 'popup' && ['loading', 'solving', 'puzzle'].includes(this.#box.dataset.state);
    this.#render();
    if (this.#mode() === 'inline' && this.isConnected && this.#box.dataset.state === 'idle' && !this.#token) this.#autoStart();
  }

  // Inserted again after a removal, which abandoned any attempt in progress.
  #reconnected() {
    document.addEventListener('pointerdown', this.#outsideDown, true);
    document.addEventListener('keydown', this.#outsideKey);
    if (this.#token) return this.#armExpiry();
    const left = this.#cooldownUntil - performance.now();
    if (left > 0) return this.#startCooldown(left);
    if (this.#box.dataset.state === 'cooldown') {
      this.#failures = 0;
      this.#cooldownUntil = 0;
      this.#idle();
    }
    this.#autoStart();
  }

  disconnectedCallback() {
    // Whatever was in progress is abandoned: callers waiting in verify() hear
    // about it, and the widget is usable again if it is inserted again.
    this.#cancel();
    clearTimeout(this.#expiryTimer);
    clearTimeout(this.#cooldownTimer);
    clearTimeout(this.#floatTimer);
    this.#visibleWait?.();
    this.#visibleWait = null;
    document.removeEventListener('pointerdown', this.#outsideDown, true);
    document.removeEventListener('keydown', this.#outsideKey);
    this.#floatShown = false;
    const state = this.#box.dataset.state;
    if (state === 'verified' || state === 'cooldown') this.#render();
    else this.#idle();
    this.#settle(cancelled());
  }

  get token() {
    return this.#token;
  }

  /** Clears the token, e.g. after the server rejected it or the form was submitted. */
  reset() {
    if (!this.#root) return this.#setToken('');
    this.#cancel();
    this.#failures = 0;
    this.#cooldownUntil = 0;
    clearTimeout(this.#cooldownTimer);
    this.#setToken('');
    this.#idle();
    this.#settle(cancelled());
    // Inline mode keeps a puzzle on the page: the next one loads by itself.
    if (this.#mode() === 'inline' && this.isConnected) this.#autoStart();
  }

  async start(opts = {}) {
    if (!this.#root) return;
    const state = this.#box.dataset.state;
    if (!['idle', 'error'].includes(state)) return;
    this.#begin(opts);
  }

  /**
   * Resolves with a token, starting verification if needed; rejects on
   * errors, cancellation (popup closed, reset(), element removed: code
   * CANCELLED) or too many failed answers (TOO_MANY_FAILURES, also at once
   * during the cooldown). Calls while one is pending share its promise. This
   * is what popup mode and bound submit buttons use.
   */
  verify() {
    if (this.#token) return Promise.resolve(this.#token);
    if (this.#cooldownUntil > performance.now()) return Promise.reject(this.#tooMany());
    if (!this.#root) return Promise.reject(errorWith(this.#t('notConnected'), 'NOT_CONNECTED'));
    // Float mode: a bound button or the page's own code asked, so show the
    // panel even if the pointer is elsewhere.
    if (this.#mode() === 'float') {
      clearTimeout(this.#floatTimer);
      if (!this.#floatShown) {
        this.#floatShown = true;
        this.#render();
      }
    }
    if (!this.#pending) {
      const pending = {};
      pending.promise = new Promise((resolve, reject) => Object.assign(pending, { resolve, reject }));
      this.#pending = pending;
      this.start(); // no-op if an attempt is already under way: it settles this promise
    }
    return this.#pending.promise;
  }

  #settle(err, token) {
    const pending = this.#pending;
    if (!pending) return;
    this.#pending = null;
    if (err) pending.reject(err);
    else pending.resolve(token);
  }

  // Ends the current attempt and takes its UI down; callers then set the state.
  #cancel() {
    this.#round.end();
    this.#view = null;
    this.#dialogOpen = false;
  }

  // The popup's × button and Esc.
  #close() {
    if (this.#cooldownUntil > performance.now()) {
      // Closing puts the dialog away but does not end the cooldown.
      this.#dialogOpen = false;
      this.#render();
    } else {
      this.reset();
    }
    this.#emit('botguard:cancel', {});
  }

  async #begin({ trigger = null, fallback = false, auto = false } = {}) {
    this.#round.end();
    const round = (this.#round = newRound());
    const endpoint = (this.getAttribute('endpoint') || '').replace(/\/+$/, '');
    const appKey = this.getAttribute('app-key') || '';
    const action = this.getAttribute('action') || '';
    if (this.getAttribute('mode') === 'popup') this.#dialogOpen = true;
    if (!globalThis.isSecureContext || !globalThis.crypto?.subtle) {
      return this.#fail(round, errorWith(this.#t('insecure'), 'INSECURE_CONTEXT'));
    }
    let finalUIKind = 'none';
    try {
      this.#show('loading', this.#t(fallback ? 'loadingFallback' : 'loading'), '');
      const env = await collectEnvironment().catch(() => null);
      if (!round.live) return;
      // An automatic start has no click to judge; the gateway skips its click
      // rules but never lets such a start pass invisibly.
      const signals = { ...(env || {}), ...(interaction ? interaction.snapshot(trigger) : {}), ...(auto ? { activation: 'auto' } : {}) };
      const sealedIssue = await sealSignals(signals, appKey, action, undefined, {});
      if (!round.live) return;
      const issueSignals = sealedIssue ? { signals, signals_sealed: sealedIssue } : { signals };
      const intent = this.getAttribute('intent') || '';
      const intentField = intent ? { intent } : {};
      const t0 = performance.now();
      let currentCh = await postJSON(`${endpoint}/v1/challenges`, { app_key: appKey, action, ...intentField, ...issueSignals, fallback, widget: VERSION, lang: this.#lang(), ...selection(this) }, this.transport);
      if (!round.live) return;

      const t1 = performance.now();
      let totalAttempts = 0;
      let totalSolveMs = 0;
      let hadInteractive = false;
      let sol = null;

      for (let stepIdx = 0; stepIdx < 2; stepIdx++) {
        const ch = currentCh;
        this.#root.querySelector('.fallback').hidden = ch.fallback_available === false;
        const perPuzzle = expectedAttempts(ch.params.target);
        this.#emit('botguard:challenge', { kind: ch.kind, ...(stepIdx > 0 ? { stepUp: true } : {}) });
        this.#trace('challenge', { ms: stepIdx === 0 ? Math.round(performance.now() - t0) : 0, kind: ch.kind, challenge_id: ch.challenge_id, algorithm: ch.algorithm,
          puzzles: ch.params.puzzles, target: ch.params.target, expected_attempts: ch.params.puzzles * perPuzzle, expires_at: ch.expires_at, round: stepIdx + 1 });

        const uiKind = classifyChallenge(ch);
        finalUIKind = uiKind;
        const slider = uiKind === 'slider' || uiKind === 'rotate' || uiKind === 'orbit';
        const clicking = uiKind === 'click';
        const swapping = uiKind === 'jigsaw';
        const selecting = uiKind === 'grid';
        const interactive = slider || clicking || swapping || selecting;
        if (!interactive) this.#view = null;
        const work = this.#solve(round, ch, perPuzzle, interactive);
        work.catch(() => {});
        // Inline and float modes load a puzzle the user may not get to for a
        // while: swap in a fresh one shortly before this one expires.
        if (interactive && stepIdx === 0 && (this.#mode() === 'inline' || this.#mode() === 'float')) {
          const left = Math.min(ch.expires_at * 1000 - Date.now(), MAX_TTL_S * 1000) - 10_000;
          round.after(Math.max(left, 10_000), () => this.#box.dataset.state === 'puzzle' && this.#begin({ auto: true }));
        }
        let answer;
        let drag = {};
        const stepNote = stepIdx > 0 && hadInteractive ? this.#t('stepUpNotice') : '';
        if (interactive) hadInteractive = true;
        if (slider) {
          const renderData = uiKind === 'rotate' ? ch.rotate : uiKind === 'orbit' ? ch.orbit : ch.slider;
          const result = await this.#puzzle(round, uiKind, renderData, stepNote);
          if (!result || !round.live) return;
          ({ answer, drag } = result);
          this.#trace('drag', { points: answer.trajectory.length, ms: Math.round(answer.trajectory.at(-1)[0]), x: answer.x, pointer_type: drag.pointer_type });
          this.#show('loading', this.#t('checking'), '');
        } else if (swapping) {
          const result = await this.#jigsaw(round, ch.jigsaw, stepNote);
          if (!result || !round.live) return;
          ({ answer, drag } = result);
          this.#trace('drag', { points: answer.trajectory.length, ms: Math.round(answer.trajectory.at(-1)[0]), swap: answer.swap, pointer_type: drag.pointer_type });
          this.#show('loading', this.#t('checking'), '');
        } else if (clicking) {
          const result = await this.#clicks(round, ch.click, stepNote);
          if (!result || !round.live) return;
          ({ answer, drag } = result);
          this.#trace('clicks', { count: answer.clicks.length, ms: Math.round(answer.clicks.at(-1)[0]), moves_between: answer.moves_between, pointer_type: drag.pointer_type });
          this.#show('loading', this.#t('checking'), '');
        } else if (selecting) {
          const result = await this.#grid(round, ch.grid, stepNote);
          if (!result || !round.live) return;
          ({ answer, drag } = result);
          this.#trace('cells', { clicks: answer.clicks.length, ms: Math.round(answer.clicks.at(-1)[0]), moves_between: answer.moves_between, pointer_type: drag.pointer_type });
          this.#show('loading', this.#t('checking'), '');
        } else if (ch.kind === 'fallback') {
          this.#show('solving', this.#t('fallbackSolving'), '');
        }
        const { nonces, attempts, workers, ms: solveMs } = await work;
        if (!round.live) return;
        totalAttempts += attempts;
        totalSolveMs += solveMs;
        this.#trace('solve', { ms: solveMs, attempts, workers, nonces, round: stepIdx + 1 });

        const solveRaw = { ...signals, ...drag };
        const sealedSolve = await sealSignals(solveRaw, appKey, action, undefined, {
          challengeId: ch.challenge_id,
        });
        if (!round.live) return;
        const solveSignals = sealedSolve ? { signals: solveRaw, signals_sealed: sealedSolve } : { signals: solveRaw };
        const t2 = performance.now();
        sol = await postJSON(`${endpoint}/v1/solutions`, {
          app_key: appKey, challenge: ch.challenge, nonces, answer, ...solveSignals, step_up: true,
        }, this.transport);
        if (!round.live) return;
        if (sol && sol.step_up && sol.challenge && stepIdx === 0) {
          this.#trace('step_up', { ms: Math.round(performance.now() - t2), next_kind: sol.challenge.kind, challenge_id: sol.challenge.challenge_id });
          currentCh = sol.challenge;
          continue;
        }
        this.#trace('solution', { ms: Math.round(performance.now() - t2), token: sol.token, expires_at: sol.expires_at, expires_in: sol.expires_in });
        break;
      }

      round.end();
      this.#failures = 0;
      this.#view = null;
      this.#dialogOpen = false;
      this.#setToken(sol.token, tokenTTL(sol));
      const interactiveDone = finalUIKind !== 'none';
      const how = finalUIKind === 'rotate' ? this.#t('doneRotate') : finalUIKind === 'orbit' ? this.#t('doneOrbit')
        : finalUIKind === 'jigsaw' ? this.#t('doneJigsaw') : finalUIKind === 'slider' ? this.#t('doneSlider')
          : finalUIKind === 'click' ? this.#t('doneClick') : finalUIKind === 'grid' ? this.#t('doneGrid')
            : currentCh.kind === 'fallback' ? this.#t('doneFallback') : this.#t('doneWork', { n: totalAttempts.toLocaleString() });
      const took = interactiveDone ? performance.now() - t1 : totalSolveMs;
      this.#show('verified', this.#t('verified'), this.#t('verifiedSub', { how, s: (took / 1000).toFixed(2) }));
      this.#emit('botguard:verified', { token: sol.token, expiresAt: sol.expires_at, expiresIn: sol.expires_in, kind: currentCh.kind, attempts: totalAttempts, solveMs: totalSolveMs });
      this.#settle(null, sol.token);
    } catch (err) {
      if (!round.live) return;
      if (err.code === 'ANSWER_INVALID') return this.#answerRejected(round, err, finalUIKind);
      this.#fail(round, err);
    }
  }

  #answerRejected(round, err, uiKind = 'none') {
    this.#failures++;
    this.#trace('error', { code: err.code, message: err.message, status: err.status, failures: this.#failures });
    this.#emit('botguard:error', { code: err.code, message: err.message, status: err.status });
    this.#panel.classList.remove('shake');
    void this.#panel.offsetWidth;
    this.#panel.classList.add('shake');
    const msgEl = this.#root.querySelector('.msg');
    delete msgEl.dataset.tone;
    if (this.#failures >= MAX_FAILURES) {
      round.end();
      this.#view = null;
      msgEl.textContent = '';
      this.#startCooldown(COOLDOWN_MS);
      const tooMany = this.#tooMany();
      this.#emit('botguard:error', { code: tooMany.code, message: tooMany.message });
      this.#settle(tooMany);
      return;
    }
    msgEl.textContent = this.#t(uiKind === 'orbit' ? 'wrongOrbit'
      : !this.#root.querySelector('.jigsaw-ui').hidden ? 'wrongJigsaw'
        : this.#root.querySelector('.click-ui').hidden ? 'wrongSlider'
          : !this.#root.querySelector('.cells').hidden ? 'wrongGrid' : 'wrongClick');
    // The next puzzle replaces this one in place; the panel stays up meanwhile.
    round.after(900, () => this.#begin({}));
  }

  #startCooldown(ms) {
    this.#cooldownUntil = performance.now() + ms;
    this.#show('cooldown', this.#t('tooMany', { s: Math.ceil(ms / 1000) }), '');
    clearTimeout(this.#cooldownTimer);
    this.#cooldownTimer = setTimeout(() => {
      this.#cooldownUntil = 0;
      this.#failures = 0;
      this.#dialogOpen = false;
      this.#idle();
      if (this.#mode() === 'inline') this.#autoStart();
    }, ms);
  }

  #tooMany() {
    const s = Math.max(1, Math.ceil((this.#cooldownUntil - performance.now()) / 1000));
    return errorWith(this.#t('tooMany', { s }), 'TOO_MANY_FAILURES');
  }

  // Shows a drag puzzle (the jigsaw slider, curved orbit slider, or rotate disc)
  // and resolves with the answer when the user lets go (or presses Enter);
  // resolves null if the round ends first. All three answer with drag distance x.
  #puzzle(round, uiKind, s, stepNote = '') {
    const stage = this.#root.querySelector('.stage');
    const track = this.#root.querySelector('.track');
    const bg = this.#root.querySelector('.bg');
    const piece = this.#root.querySelector('.piece');
    const disc = this.#root.querySelector('.disc');
    const handle = this.#root.querySelector('.handle');
    const fill = this.#root.querySelector('.fill');
    const msg = this.#root.querySelector('.msg');
    const turning = uiKind === 'rotate';
    const orbiting = uiKind === 'orbit';
    stage.dataset.kind = track.dataset.kind = turning ? 'rotate' : 'slider';
    bg.src = s.background;
    piece.hidden = turning;
    disc.hidden = !turning;
    if (turning) disc.src = s.disc;
    else piece.src = s.piece;
    piece.style.transform = '';
    piece.style.transformOrigin = '50% 50%';
    if (stepNote) {
      msg.dataset.tone = 'info';
      msg.textContent = stepNote;
    } else {
      delete msg.dataset.tone;
      msg.textContent = '';
    }
    // Short enough for a 190 px track in compact mode on a phone.
    const hint = this.#root.querySelector('.hint');
    hint.dataset.t = turning ? 'rotateHint' : orbiting ? 'orbitHint' : 'sliderHint';
    hint.textContent = this.#t(hint.dataset.t);
    handle.dataset.tAria = turning ? 'rotateAria' : orbiting ? 'orbitAria' : 'sliderAria';
    handle.setAttribute('aria-label', this.#t(handle.dataset.tAria));
    this.#root.querySelector('.slider-ui').hidden = false;
    this.#root.querySelector('.click-ui').hidden = true;
    this.#root.querySelector('.jigsaw-ui').hidden = true;
    this.#root.querySelector('.clear').hidden = true;
    this.#view = 'puzzle';
    if (turning) this.#show('puzzle', this.#t('rotateTitle'), this.#t('rotateSub'));
    else if (orbiting) this.#show('puzzle', this.#t('orbitTitle'), this.#t('orbitSub'));
    else this.#show('puzzle', this.#t('sliderTitle'), this.#t('sliderSub'));

    // The handle is as wide as the piece (slider) or the rest of the image
    // beyond the track (rotate / orbit), so it reaches the end exactly at maxX.
    // In compact mode CSS min-width: 36px can exceed handleW * scale; map handle
    // movement across the actual available pixel travel (track.clientWidth - handle.offsetWidth).
    const maxX = turning || orbiting ? s.track : s.width - s.piece_size;
    const handleW = s.width - maxX;
    let scale = 0;
    let dragScale = 0;
    let pointerScale = 0;
    let pointerZoom = 1;
    let renderedHandleW = 0;
    const shownAt = Math.round(performance.now());
    let firstMoveAt = null;
    // Measured again at every grab and key press: the panel may have been
    // hidden (width 0) or resized (rotation, a popup on a small screen, or a
    // host dialog with CSS transform: scale(...)) since.
    const measure = () => {
      const stageRectW = stage.getBoundingClientRect().width;
      const layoutStageW = stage.clientWidth || stageRectW;
      scale = layoutStageW / s.width;
      handle.style.width = `${handleW * scale}px`;
      renderedHandleW = handle.offsetWidth > 0 ? handle.offsetWidth : Math.max(36, handleW * scale);
      const availPx = track.clientWidth - renderedHandleW;
      dragScale = availPx > 20 && maxX > 0 ? availPx / maxX : scale;
      const trackRectW = track.getBoundingClientRect().width;
      const handleRectW = handle.getBoundingClientRect().width;
      pointerZoom = layoutStageW > 0 && stageRectW > 0 ? stageRectW / layoutStageW
        : track.clientWidth > 0 && trackRectW > 0 ? trackRectW / track.clientWidth : 1;
      if (trackRectW > 0) {
        const effHandleRectW = handleRectW > 0 ? handleRectW : renderedHandleW * pointerZoom;
        const rectAvailPx = trackRectW - effHandleRectW;
        pointerScale = rectAvailPx > 20 * pointerZoom && maxX > 0 ? rectAvailPx / maxX
          : stageRectW > 0 ? stageRectW / s.width : dragScale * pointerZoom;
      } else {
        pointerScale = dragScale * pointerZoom;
      }
      if (turning) {
        disc.style.width = disc.style.height = `${2 * s.radius * scale}px`;
        disc.style.left = `${(s.cx - s.radius) * scale}px`;
        disc.style.top = `${(s.cy - s.radius) * scale}px`;
      } else if (orbiting) {
        piece.style.width = piece.style.height = `${s.piece_size * scale}px`;
        piece.style.left = '0px';
        piece.style.top = '0px';
      } else {
        piece.style.width = piece.style.height = `${s.piece_size * scale}px`;
        piece.style.top = `${s.piece_y * scale}px`;
      }
    };
    handle.setAttribute('aria-valuemax', String(maxX));
    if (!turning && !orbiting) handle.removeAttribute('aria-valuetext');

    return new Promise((resolve) => {
      let points = [];
      let gap = SAMPLE_MS;
      let x = 0;
      let maxMoved = 0;
      let drag = null;
      let keys = null;
      let untrusted = false;
      const clamp = (v) => Math.max(0, Math.min(maxX, v));
      const noteFirst = (e) => {
        if (firstMoveAt === null) firstMoveAt = firstMoveDelta(e, shownAt);
      };
      const place = () => {
        handle.style.left = `${x * dragScale}px`;
        if (turning) {
          const deg = (x / maxX) * 360;
          disc.style.transform = `rotate(${deg.toFixed(2)}deg)`;
          handle.setAttribute('aria-valuetext', this.#t('degrees', { n: Math.round(deg) }));
        } else if (orbiting) {
          const u = maxX > 0 ? x / maxX : 0;
          const om = 1 - u;
          const cx = om * om * s.p0[0] + 2 * om * u * s.p1[0] + u * u * s.p2[0];
          const cy = om * om * s.p0[1] + 2 * om * u * s.p1[1] + u * u * s.p2[1];
          const deg = s.theta0 + s.omega * u;
          const half = (s.piece_size * scale) / 2;
          piece.style.left = '0px';
          piece.style.top = '0px';
          piece.style.transform = `translate(${(cx * scale - half).toFixed(2)}px, ${(cy * scale - half).toFixed(2)}px) rotate(${deg.toFixed(2)}deg)`;
          handle.setAttribute('aria-valuetext', this.#t('degrees', { n: Math.round(deg) }));
        } else {
          piece.style.left = `${x * scale}px`;
        }
        fill.style.width = `${x * dragScale + renderedHandleW / 2}px`;
        handle.setAttribute('aria-valuenow', String(Math.round(x)));
      };
      const startOver = () => {
        x = 0;
        maxMoved = 0;
        points = [];
        gap = SAMPLE_MS;
        place();
      };
      // Samples closer than `gap` are skipped, except the release point,
      // which must be last: the gateway checks it against the submitted x.
      // A long drag that fills the buffer keeps every other sample and
      // halves the rate, so the path stays whole instead of losing its end.
      const record = (t, y, final = false) => {
        const p = [round1(t), round1(x), round1(y)];
        const last = points.at(-1);
        if (last && p[0] - last[0] < gap) {
          if (!final) return;
          if (points.length > 1) {
            points[points.length - 1] = p;
            return;
          }
        }
        if (points.length >= MAX_POINTS) {
          points = points.filter((_, i) => i % 2 === 0);
          gap *= 2;
        }
        points.push(p);
      };
      const finish = (pointerType) => {
        cleanup();
        if (!Number.isFinite(x)) x = 0;
        const firstField = firstMoveAt !== null && firstMoveAt > 0 ? { first_move_ms: firstMoveAt } : {};
        resolve({ answer: { x: round1(x), trajectory: points, ...firstField }, drag: { pointer_type: pointerType, untrusted_event: untrusted } });
      };
      const preMove = (e) => noteFirst(e);
      const down = (e) => {
        if (drag || e.button > 0 || e.isPrimary === false) return;
        noteFirst(e);
        measure();
        if (!(scale > 0 && pointerScale > 0)) return; // not laid out: nothing sensible to drag
        e.preventDefault();
        try { handle.setPointerCapture(e.pointerId); } catch { /* pointer already gone */ }
        handle.classList.add('dragging');
        untrusted ||= !e.isTrusted;
        // A drag after arrow keys starts from the beginning: the gateway
        // wants every trajectory to start at x = 0.
        keys = null;
        startOver();
        delete msg.dataset.tone;
        msg.textContent = '';
        drag = { id: e.pointerId, x0: e.clientX, y0: e.clientY, t0: e.timeStamp, type: e.pointerType || 'mouse' };
        record(0, 0);
      };
      const move = (e) => {
        noteFirst(e);
        if (!drag || e.pointerId !== drag.id) return;
        untrusted ||= !e.isTrusted;
        const samples = e.getCoalescedEvents ? e.getCoalescedEvents() : [e];
        for (const p of samples.length ? samples : [e]) {
          x = clamp((p.clientX - drag.x0) / pointerScale);
          maxMoved = Math.max(maxMoved, x);
          record(p.timeStamp - drag.t0, (p.clientY - drag.y0) / (pointerZoom || 1));
        }
        place();
      };
      const up = (e) => {
        if (!drag || e.pointerId !== drag.id) return;
        untrusted ||= !e.isTrusted;
        x = clamp((e.clientX - drag.x0) / pointerScale);
        maxMoved = Math.max(maxMoved, x);
        record(e.timeStamp - drag.t0, (e.clientY - drag.y0) / (pointerZoom || 1), true);
        if (maxMoved < 5 && points.length < 4) {
          try { handle.releasePointerCapture(e.pointerId); } catch { /* pointer already gone */ }
          drag = null;
          handle.classList.remove('dragging');
          startOver();
          return;
        }
        const type = drag.type;
        drag = null;
        place();
        handle.classList.remove('dragging');
        finish(type);
      };
      // The browser took the pointer (a scroll, a system gesture): that is
      // not the user letting go, so put the piece back for another try.
      const cancel = (e) => {
        if (!drag || e.pointerId !== drag.id) return;
        drag = null;
        handle.classList.remove('dragging');
        startOver();
        delete msg.dataset.tone;
        msg.textContent = this.#t('dragBroken');
      };
      const key = (e) => {
        if (drag) return;
        untrusted ||= !e.isTrusted;
        if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
          e.preventDefault();
          measure();
          if (!keys) {
            keys = { t0: e.timeStamp };
            startOver();
            record(0, 0);
          }
          x = clamp(x + (e.key === 'ArrowRight' ? 1 : -1) * (e.shiftKey ? 10 : 2));
          place();
          record(e.timeStamp - keys.t0, 0);
        } else if (e.key === 'Enter' && keys) {
          e.preventDefault();
          record(e.timeStamp - keys.t0, 0, true);
          finish('keyboard');
        }
      };
      const cleanup = () => {
        this.#panel.removeEventListener('pointermove', preMove);
        handle.removeEventListener('pointerdown', down);
        handle.removeEventListener('pointermove', move);
        handle.removeEventListener('pointerup', up);
        handle.removeEventListener('pointercancel', cancel);
        handle.removeEventListener('keydown', key);
        handle.classList.remove('dragging');
      };
      measure();
      place();
      this.#panel.addEventListener('pointermove', preMove);
      handle.addEventListener('pointerdown', down);
      handle.addEventListener('pointermove', move);
      handle.addEventListener('pointerup', up);
      handle.addEventListener('pointercancel', cancel);
      handle.addEventListener('keydown', key);
      round.defer(() => {
        cleanup();
        resolve(null);
      });
    });
  }

  // Shows the click puzzle (static picture or multi-frame motion sprite sheet)
  // and resolves once the user has clicked as many points as there are targets;
  // resolves null if the round ends first.
  #clicks(round, c, stepNote = '') {
    const stage = this.#root.querySelector('.cstage');
    const img = this.#root.querySelector('.cimg');
    const canvas = this.#root.querySelector('.ccanvas');
    const marks = this.#root.querySelector('.marks');
    const clear = this.#root.querySelector('.clear');
    const msg = this.#root.querySelector('.msg');
    this.#root.querySelector('.slider-ui').hidden = true;
    this.#root.querySelector('.jigsaw-ui').hidden = true;
    this.#root.querySelector('.click-ui').hidden = false;
    this.#root.querySelector('.cells').hidden = true;
    this.#root.querySelector('.confirm').hidden = true;
    this.#root.querySelector('.prompt').textContent = c.prompt;
    stage.style.aspectRatio = `${c.width} / ${c.height}`;
    const single = Number(c.targets) === 1;
    const promptImg = this.#root.querySelector('.prompt-img');
    promptImg.classList.remove('ref');
    promptImg.classList.toggle('single', single && Boolean(c.prompt_image));
    promptImg.alt = this.#t(single ? 'singleIconAlt' : 'iconsAlt');
    promptImg.hidden = !c.prompt_image;
    if (c.prompt_image) promptImg.src = c.prompt_image;
    if (stepNote) {
      msg.dataset.tone = 'info';
      msg.textContent = stepNote;
    } else {
      delete msg.dataset.tone;
      msg.textContent = '';
    }
    clear.hidden = single;
    img.style.height = '100%';
    img.style.top = '0';
    img.hidden = false;
    canvas.hidden = true;
    img.src = c.image;
    const stopAnim = this.#startSpriteAnimation(round, img, canvas, c);
    marks.replaceChildren();
    this.#view = 'puzzle';
    if (single) this.#show('puzzle', this.#t('clickOneTitle'), this.#t('clickOneSub'));
    else this.#show('puzzle', this.#t('clickTitle'), this.#t('clickSub', { n: c.targets }));
    const shownAt = Math.round(performance.now());

    return new Promise((resolve) => {
      let clicks = [];
      let movesBetween = [];
      let dwells = [];
      let activePress = null;
      let firstMoveAt = null;
      let moves = 0;
      let pointerType = '';
      let untrusted = false;
      let done = false;
      const path = clickPathTracker(stage, c.width, c.height, shownAt, single ? 72 : 0);
      const noteFirst = (e) => {
        if (firstMoveAt === null) firstMoveAt = firstMoveDelta(e, shownAt);
      };
      const preMove = (e) => {
        if (done) return;
        noteFirst(e);
        if (clicks.length > 0 || (e.target && stage.contains(e.target))) return;
        untrusted ||= !e.isTrusted;
        moves++;
        if (single) path.record(e);
      };
      const reset = () => {
        clicks = [];
        movesBetween = [];
        dwells = [];
        activePress = null;
        moves = 0;
        path.clear();
        marks.replaceChildren();
      };
      const move = (e) => {
        if (done) return;
        noteFirst(e);
        untrusted ||= !e.isTrusted;
        moves++;
        path.record(e);
      };
      const down = (e) => {
        if (done || clicks.length >= c.targets) return;
        noteFirst(e);
        const rect = stage.getBoundingClientRect();
        const scaleX = rect.width / c.width;
        const scaleY = rect.height / c.height;
        if (!(scaleX > 0 && scaleY > 0)) return;
        e.preventDefault();
        try { stage.setPointerCapture(e.pointerId); } catch { /* pointer already gone */ }
        untrusted ||= !e.isTrusted;
        pointerType ||= e.pointerType || 'mouse';
        const rawX = (e.clientX - rect.left) / scaleX;
        const rawY = (e.clientY - rect.top) / scaleY;
        const rx = round1(clampNum(rawX, 0, c.width - 0.1));
        const ry = round1(clampNum(rawY, 0, c.height - 0.1));
        clicks.push([round1(e.timeStamp - shownAt), rx, ry]);
        movesBetween.push(moves);
        activePress = { id: e.pointerId, t0: e.timeStamp, idx: clicks.length - 1 };
        moves = 0;
        const dot = document.createElement('div');
        dot.className = 'mark-dot';
        dot.textContent = String(clicks.length);
        dot.style.left = `${(rx / c.width) * 100}%`;
        dot.style.top = `${(ry / c.height) * 100}%`;
        marks.appendChild(dot);
        if (clicks.length === c.targets) {
          done = true;
          // Let the last mark show before the panel turns into "checking".
          round.after(250, () => {
            cleanup();
            const dwellField = completeDwells(dwells, clicks.length) ? { dwell_ms: dwells } : {};
            const firstField = firstMoveAt !== null && firstMoveAt > 0 ? { first_move_ms: firstMoveAt } : {};
            resolve({
              answer: { clicks, moves_between: movesBetween, path: path.points(), ...dwellField, ...firstField },
              drag: { pointer_type: pointerType || 'mouse', untrusted_event: untrusted },
            });
          });
        }
      };
      const up = (e) => {
        if (!activePress || (e.pointerId !== undefined && activePress.id !== undefined && e.pointerId !== activePress.id)) return;
        untrusted ||= !e.isTrusted;
        dwells[activePress.idx] = round1(Math.max(0, e.timeStamp - activePress.t0));
        activePress = null;
      };
      const cancelPress = (e) => {
        if (activePress && (e.pointerId === undefined || activePress.id === undefined || e.pointerId === activePress.id)) {
          activePress = null;
        }
      };
      const cleanup = () => {
        stopAnim();
        this.#panel.removeEventListener('pointermove', preMove);
        stage.removeEventListener('pointermove', move);
        stage.removeEventListener('pointerdown', down);
        stage.removeEventListener('pointerup', up);
        stage.removeEventListener('pointercancel', cancelPress);
        clear.removeEventListener('click', reset);
      };
      this.#panel.addEventListener('pointermove', preMove);
      stage.addEventListener('pointermove', move);
      stage.addEventListener('pointerdown', down);
      stage.addEventListener('pointerup', up);
      stage.addEventListener('pointercancel', cancelPress);
      clear.addEventListener('click', reset);
      round.defer(() => {
        cleanup();
        resolve(null);
      });
    });
  }

  #startSpriteAnimation(round, img, canvas, c) {
    const frames = Number(c && c.frames) || 1;
    if (frames <= 1) return () => {};
    const fps = Math.max(1, Math.min(30, Number(c.fps) || 15));
    const frameInterval = 1000 / fps;
    let ctx = null;
    try {
      ctx = typeof canvas.getContext === 'function' ? canvas.getContext('2d') : null;
    } catch {
      ctx = null;
    }
    if (ctx) {
      canvas.width = c.width;
      canvas.height = c.height;
      canvas.hidden = false;
      img.hidden = true;
    } else {
      img.style.height = `${frames * 100}%`;
      img.hidden = false;
      canvas.hidden = true;
    }

    let frame = 0;
    let rafId = 0;
    let lastStep = performance.now();
    let stopped = false;

    const drawFrame = (f) => {
      if (ctx) {
        if (img.complete && img.naturalWidth > 0) {
          try {
            ctx.clearRect(0, 0, c.width, c.height);
            ctx.drawImage(img, 0, f * c.height, c.width, c.height, 0, 0, c.width, c.height);
          } catch { /* image still decoding */ }
        }
      } else {
        img.style.top = `${-f * 100}%`;
      }
    };

    const raf = globalThis.requestAnimationFrame;
    const caf = globalThis.cancelAnimationFrame;
    const loop = (now) => {
      if (stopped || !round.live || document.visibilityState === 'hidden') {
        rafId = 0;
        return;
      }
      if (now - lastStep >= frameInterval) {
        frame = (frame + 1) % frames;
        lastStep = now;
        drawFrame(frame);
      }
      if (typeof raf === 'function') rafId = raf(loop);
    };
    const onLoad = () => drawFrame(frame);
    const onVis = () => {
      if (stopped || !round.live) return;
      if (document.visibilityState !== 'hidden' && !rafId && typeof raf === 'function') {
        lastStep = performance.now();
        rafId = raf(loop);
      }
    };
    img.addEventListener('load', onLoad);
    document.addEventListener('visibilitychange', onVis);
    drawFrame(0);
    if (typeof raf === 'function' && document.visibilityState !== 'hidden') {
      rafId = raf(loop);
    }
    const stop = () => {
      if (stopped) return;
      stopped = true;
      if (rafId && typeof caf === 'function') caf(rafId);
      rafId = 0;
      img.removeEventListener('load', onLoad);
      document.removeEventListener('visibilitychange', onVis);
      img.style.height = '100%';
      img.style.top = '0';
      img.hidden = false;
      canvas.hidden = true;
    };
    round.defer(stop);
    return stop;
  }

  // Shows a select-the-cells puzzle and resolves when the user confirms a
  // selection; resolves null if the round ends first. The answer is every
  // toggle as a click ([ms since shown, x, y] in image coordinates) plus the
  // pointer moves before each: the gateway replays the toggles.
  #grid(round, g, stepNote = '') {
    const stage = this.#root.querySelector('.cstage');
    const img = this.#root.querySelector('.cimg');
    const canvas = this.#root.querySelector('.ccanvas');
    const cellsEl = this.#root.querySelector('.cells');
    const confirm = this.#root.querySelector('.confirm');
    const clear = this.#root.querySelector('.clear');
    const msg = this.#root.querySelector('.msg');
    this.#root.querySelector('.slider-ui').hidden = true;
    this.#root.querySelector('.jigsaw-ui').hidden = true;
    this.#root.querySelector('.click-ui').hidden = false;
    this.#root.querySelector('.marks').replaceChildren();
    this.#root.querySelector('.prompt').textContent = g.prompt;
    stage.style.aspectRatio = `${g.width} / ${g.height}`;
    const promptImg = this.#root.querySelector('.prompt-img');
    promptImg.classList.remove('single');
    promptImg.classList.add('ref');
    promptImg.alt = this.#t('refAlt');
    promptImg.hidden = !g.prompt_image;
    if (g.prompt_image) promptImg.src = g.prompt_image;
    canvas.hidden = true;
    img.hidden = false;
    img.style.height = '100%';
    img.style.top = '0';
    img.src = g.image;
    if (stepNote) {
      msg.dataset.tone = 'info';
      msg.textContent = stepNote;
    } else {
      delete msg.dataset.tone;
      msg.textContent = '';
    }
    clear.hidden = false;
    cellsEl.hidden = false;
    confirm.hidden = false;
    confirm.disabled = true;
    cellsEl.style.gridTemplateColumns = `repeat(${g.cols}, 1fr)`;
    cellsEl.style.gridTemplateRows = `repeat(${g.rows}, 1fr)`;
    const cells = [];
    cellsEl.replaceChildren();
    for (let i = 0; i < g.rows * g.cols; i++) {
      const el = document.createElement('div');
      el.className = 'cell';
      cells.push(el);
      cellsEl.appendChild(el);
    }
    this.#view = 'puzzle';
    this.#show('puzzle', this.#t('gridTitle'), this.#t('gridSub'));
    const shownAt = Math.round(performance.now());

    return new Promise((resolve) => {
      let clicks = [];
      let movesBetween = [];
      let dwells = [];
      let activePress = null;
      let firstMoveAt = null;
      let moves = 0;
      let pointerType = '';
      let untrusted = false;
      const path = clickPathTracker(stage, g.width, g.height, shownAt);
      const selected = () => cells.filter((el) => el.classList.contains('on')).length;
      const noteFirst = (e) => {
        if (firstMoveAt === null) firstMoveAt = firstMoveDelta(e, shownAt);
      };
      const preMove = (e) => {
        noteFirst(e);
        if (clicks.length > 0 || (e.target && stage.contains(e.target))) return;
        untrusted ||= !e.isTrusted;
        moves++;
      };
      const reset = () => {
        clicks = [];
        movesBetween = [];
        dwells = [];
        activePress = null;
        moves = 0;
        path.clear();
        cells.forEach((el) => el.classList.remove('on'));
        confirm.disabled = true;
      };
      const move = (e) => {
        noteFirst(e);
        untrusted ||= !e.isTrusted;
        moves++;
        path.record(e);
      };
      const down = (e) => {
        if (e.button > 0 || e.isPrimary === false || clicks.length >= MAX_GRID_CLICKS) return;
        noteFirst(e);
        const rect = stage.getBoundingClientRect();
        const scaleX = rect.width / g.width;
        const scaleY = rect.height / g.height;
        if (!(scaleX > 0 && scaleY > 0)) return;
        const rawX = (e.clientX - rect.left) / scaleX;
        const rawY = (e.clientY - rect.top) / scaleY;
        if (!(rawX >= 0 && rawY >= 0 && rawX <= g.width && rawY <= g.height)) return;
        e.preventDefault();
        try { stage.setPointerCapture(e.pointerId); } catch { /* pointer already gone */ }
        untrusted ||= !e.isTrusted;
        pointerType ||= e.pointerType || 'mouse';
        const rx = round1(clampNum(rawX, 0, g.width - 0.1));
        const ry = round1(clampNum(rawY, 0, g.height - 0.1));
        clicks.push([round1(e.timeStamp - shownAt), rx, ry]);
        movesBetween.push(moves);
        activePress = { id: e.pointerId, t0: e.timeStamp, idx: clicks.length - 1 };
        moves = 0;
        const i = Math.floor((ry * g.rows) / g.height) * g.cols + Math.floor((rx * g.cols) / g.width);
        cells[i].classList.toggle('on');
        confirm.disabled = selected() === 0;
      };
      const up = (e) => {
        if (!activePress || (e.pointerId !== undefined && activePress.id !== undefined && e.pointerId !== activePress.id)) return;
        untrusted ||= !e.isTrusted;
        dwells[activePress.idx] = round1(Math.max(0, e.timeStamp - activePress.t0));
        activePress = null;
      };
      const cancelPress = (e) => {
        if (activePress && (e.pointerId === undefined || activePress.id === undefined || e.pointerId === activePress.id)) {
          activePress = null;
        }
      };
      const submit = () => {
        if (!selected()) return;
        cleanup();
        const dwellField = completeDwells(dwells, clicks.length) ? { dwell_ms: dwells } : {};
        const firstField = firstMoveAt !== null && firstMoveAt > 0 ? { first_move_ms: firstMoveAt } : {};
        resolve({
          answer: { clicks, moves_between: movesBetween, path: path.points(), ...dwellField, ...firstField },
          drag: { pointer_type: pointerType || 'mouse', untrusted_event: untrusted },
        });
      };
      const cleanup = () => {
        this.#panel.removeEventListener('pointermove', preMove);
        stage.removeEventListener('pointermove', move);
        stage.removeEventListener('pointerdown', down);
        stage.removeEventListener('pointerup', up);
        stage.removeEventListener('pointercancel', cancelPress);
        clear.removeEventListener('click', reset);
        confirm.removeEventListener('click', submit);
        confirm.disabled = true;
      };
      this.#panel.addEventListener('pointermove', preMove);
      stage.addEventListener('pointermove', move);
      stage.addEventListener('pointerdown', down);
      stage.addEventListener('pointerup', up);
      stage.addEventListener('pointercancel', cancelPress);
      clear.addEventListener('click', reset);
      confirm.addEventListener('click', submit);
      round.defer(() => {
        cleanup();
        resolve(null);
      });
    });
  }

  // Shows the jigsaw and resolves when one tile is dropped on another: the
  // two tiles swap on screen and the answer is the pair plus the drag path
  // in image coordinates. Resolves null if the round ends first.
  #jigsaw(round, s, stepNote = '') {
    const stage = this.#root.querySelector('.jstage');
    const msg = this.#root.querySelector('.msg');
    this.#root.querySelector('.slider-ui').hidden = true;
    this.#root.querySelector('.click-ui').hidden = true;
    this.#root.querySelector('.jigsaw-ui').hidden = false;
    this.#root.querySelector('.clear').hidden = true;
    if (stepNote) {
      msg.dataset.tone = 'info';
      msg.textContent = stepNote;
    } else {
      delete msg.dataset.tone;
      msg.textContent = '';
    }
    this.#view = 'puzzle';
    this.#show('puzzle', this.#t('jigsawTitle'), this.#t('jigsawSub'));
    const shownAt = Math.round(performance.now());
    let firstMoveAt = null;
    stage.style.gridTemplateColumns = `repeat(${s.cols}, 1fr)`;
    stage.style.gridTemplateRows = `repeat(${s.rows}, 1fr)`;
    const tiles = [];
    const paint = (el, index) => {
      const c = index % s.cols, r = Math.floor(index / s.cols);
      el.style.backgroundImage = `url("${s.image}")`;
      el.style.backgroundSize = `${s.cols * 100}% ${s.rows * 100}%`;
      el.style.backgroundPosition = `${s.cols > 1 ? (c / (s.cols - 1)) * 100 : 0}% ${s.rows > 1 ? (r / (s.rows - 1)) * 100 : 0}%`;
    };
    stage.replaceChildren();
    for (let i = 0; i < s.rows * s.cols; i++) {
      const el = document.createElement('div');
      el.className = 'tile';
      paint(el, i);
      tiles.push(el);
      stage.appendChild(el);
    }

    return new Promise((resolve) => {
      let drag = null;
      let points = [];
      let gap = SAMPLE_MS;
      let untrusted = false;
      // Image coordinates of a client point, and the tile under it.
      const locate = (e) => {
        const rect = stage.getBoundingClientRect();
        const scaleX = rect.width / s.width;
        const scaleY = rect.height / s.height;
        if (!(scaleX > 0 && scaleY > 0)) return null;
        const rawX = (e.clientX - rect.left) / scaleX;
        const rawY = (e.clientY - rect.top) / scaleY;
        const inside = rawX >= 0 && rawY >= 0 && rawX <= s.width && rawY <= s.height;
        const rx = round1(clampNum(rawX, 0, s.width - 0.1));
        const ry = round1(clampNum(rawY, 0, s.height - 0.1));
        const tile = inside ? Math.floor((ry * s.rows) / s.height) * s.cols + Math.floor((rx * s.cols) / s.width) : -1;
        return { x: rx, y: ry, tile };
      };
      const record = (t, p, final = false) => {
        const pt = [round1(t), p.x, p.y];
        const last = points.at(-1);
        if (last && pt[0] - last[0] < gap) {
          if (!final) return;
          if (points.length > 1) {
            points[points.length - 1] = pt;
            return;
          }
        }
        if (points.length >= MAX_POINTS) {
          points = points.filter((_, i) => i % 2 === 0);
          gap *= 2;
        }
        points.push(pt);
      };
      let over = -1;
      const hover = (tile) => {
        if (over === tile) return;
        if (over >= 0) tiles[over].classList.remove('over');
        over = tile !== drag?.from ? tile : -1;
        if (over >= 0) tiles[over].classList.add('over');
      };
      const settle = () => {
        if (drag) {
          const el = tiles[drag.from];
          el.classList.remove('lifted');
          el.style.transform = '';
        }
        hover(-1);
        drag = null;
      };
      const noteFirst = (e) => {
        if (firstMoveAt === null) firstMoveAt = firstMoveDelta(e, shownAt);
      };
      const down = (e) => {
        if (drag || e.button > 0 || e.isPrimary === false) return;
        noteFirst(e);
        const p = locate(e);
        if (!p || p.tile < 0) return;
        e.preventDefault();
        try { stage.setPointerCapture(e.pointerId); } catch { /* pointer already gone */ }
        untrusted ||= !e.isTrusted;
        delete msg.dataset.tone;
        msg.textContent = '';
        points = [];
        gap = SAMPLE_MS;
        drag = { id: e.pointerId, from: p.tile, x0: e.clientX, y0: e.clientY, t0: e.timeStamp, type: e.pointerType || 'mouse' };
        tiles[p.tile].classList.add('lifted');
        record(0, p);
      };
      const move = (e) => {
        noteFirst(e);
        if (!drag || e.pointerId !== drag.id) return;
        untrusted ||= !e.isTrusted;
        const samples = e.getCoalescedEvents ? e.getCoalescedEvents() : [e];
        let p = null;
        for (const sample of samples.length ? samples : [e]) {
          p = locate(sample);
          if (p) record(sample.timeStamp - drag.t0, p);
        }
        const rect = stage.getBoundingClientRect();
        const zoomX = stage.clientWidth > 0 && rect.width > 0 ? rect.width / stage.clientWidth : 1;
        const zoomY = stage.clientHeight > 0 && rect.height > 0 ? rect.height / stage.clientHeight : zoomX;
        tiles[drag.from].style.transform = `translate(${(e.clientX - drag.x0) / zoomX}px, ${(e.clientY - drag.y0) / zoomY}px)`;
        if (p) hover(p.tile);
      };
      const up = (e) => {
        if (!drag || e.pointerId !== drag.id) return;
        untrusted ||= !e.isTrusted;
        const p = locate(e);
        const from = drag.from, type = drag.type;
        if (p) record(e.timeStamp - drag.t0, p, true);
        settle();
        if (!p || p.tile < 0 || p.tile === from) {
          msg.textContent = this.#t('jigsawDrop');
          return;
        }
        // Show the swap before checking, like the real puzzle would.
        paint(tiles[from], p.tile);
        paint(tiles[p.tile], from);
        cleanup();
        const firstField = firstMoveAt !== null && firstMoveAt > 0 ? { first_move_ms: firstMoveAt } : {};
        resolve({ answer: { swap: [from, p.tile], trajectory: points, ...firstField }, drag: { pointer_type: type, untrusted_event: untrusted } });
      };
      const cancel = (e) => {
        if (!drag || e.pointerId !== drag.id) return;
        settle();
        msg.textContent = this.#t('jigsawBroken');
      };
      const preMove = (e) => noteFirst(e);
      const cleanup = () => {
        this.#panel.removeEventListener('pointermove', preMove);
        stage.removeEventListener('pointerdown', down);
        stage.removeEventListener('pointermove', move);
        stage.removeEventListener('pointerup', up);
        stage.removeEventListener('pointercancel', cancel);
      };
      this.#panel.addEventListener('pointermove', preMove);
      stage.addEventListener('pointerdown', down);
      stage.addEventListener('pointermove', move);
      stage.addEventListener('pointerup', up);
      stage.addEventListener('pointercancel', cancel);
      round.defer(() => {
        cleanup();
        settle();
        resolve(null);
      });
    });
  }

  // Proof of work in Web Workers, or on the main thread when workers are
  // unavailable or silent. It belongs to the round: ending the round stops
  // its workers and the main-thread loop and rejects with CANCELLED; the
  // timeout stops them too.
  #solve(round, ch, perPuzzle, quiet) {
    const k = ch.params.puzzles;
    const maxPool = ch.algorithm === 'argon2id-target-v1' && ch.params.memory_kib > 0
      ? Math.max(1, Math.min(8, Math.floor(65536 / ch.params.memory_kib)))
      : 8;
    const count = Math.max(1, Math.min(k, navigator.hardwareConcurrency || 2, maxPool));
    const nonces = new Array(k);
    const expected = k * perPuzzle;
    let solved = 0;
    let attempts = 0;
    let paintedAt = -Infinity;
    const t0 = performance.now();
    const progress = (force = false) => {
      if (quiet || this.#box.dataset.state !== 'solving') return;
      const now = performance.now();
      if (!force && now - paintedAt < PROGRESS_MS) return;
      paintedAt = now;
      this.#progress(solved, k, Math.min(1, (solved / k + attempts / expected) / 2));
    };
    if (!quiet) this.#show('solving', this.#t('progress', { done: 0, total: k }), '');
    progress(true);

    return new Promise((resolve, reject) => {
      if (!round.live) return reject(cancelled());
      let over = false;
      let pool = []; // { worker, revoke }
      let mainThread = false;
      let heard = false;
      const stops = [];
      const stopWorkers = () => {
        for (const { worker, revoke } of pool) {
          worker.postMessage({ type: 'stop' });
          worker.terminate();
          revoke();
        }
        pool = [];
      };
      const finish = (fn) => {
        if (over) return;
        over = true;
        stopWorkers();
        for (const stop of stops) stop();
        fn();
      };
      const fail = (message, code) => finish(() => reject(errorWith(message, code)));
      const done = (workers) => finish(() => resolve({ nonces, attempts, workers, ms: Math.round(performance.now() - t0) }));
      stops.push(round.defer(() => fail(this.#t('cancelled'), 'CANCELLED')));
      stops.push(round.after(SOLVE_TIMEOUT_MS, () => fail(this.#t('timeout'), 'TIMEOUT')));

      const inline = () => {
        // Workers unavailable (e.g. a CSP without blob: for a cross-origin
        // script) or silent: solve on the main thread. Slower, but never
        // stuck, and it stops with the round or the timeout like workers do.
        if (mainThread || over) return;
        mainThread = true;
        stopWorkers();
        attempts = 0;
        (async () => {
          for (let i = 0; i < k; i++) {
            const r = await solvePuzzle(ch.algorithm, ch.challenge_id, i, ch.params.target, {
              params: ch.params,
              shouldStop: () => over,
              onAttempts: (n) => {
                attempts += n;
                progress();
              },
            });
            if (!r) return; // stopped: whoever stopped it has settled
            nonces[i] = r.nonce;
            solved++;
            progress(true);
          }
          done(0);
        })().catch((err) => fail(String(err && err.message || err), 'SOLVER'));
      };

      for (let w = 0; w < count; w++) {
        const spawned = spawnWorker();
        if (!spawned) return inline();
        pool.push(spawned);
        const { worker } = spawned;
        worker.onmessage = ({ data }) => {
          if (over || mainThread) return;
          heard = true;
          spawned.revoke(); // it has loaded: the blob URL is no longer needed
          if (data.type === 'progress') {
            attempts += data.attempts;
          } else if (data.type === 'solved') {
            nonces[data.index] = data.nonce;
            solved++;
          } else if (data.type === 'error') {
            return fail(data.message, 'SOLVER');
          }
          progress(solved === k);
          if (solved === k) done(count);
        };
        worker.onerror = (e) => {
          if (over || mainThread) return;
          e?.preventDefault?.();
          if (solved === 0 && attempts === 0) inline();
          else fail(this.#t('worker'), 'SOLVER');
        };
        const indices = [];
        for (let i = w; i < k; i += count) indices.push(i);
        worker.postMessage({ type: 'solve', algorithm: ch.algorithm, challengeId: ch.challenge_id, target: ch.params.target, params: ch.params, indices });
      }
      // A worker that never loads (blocked module import, a CSP that
      // silently drops it) may raise no error at all.
      stops.push(round.after(WORKER_SILENCE_MS, () => heard || inline()));
    });
  }

  #fail(round, err) {
    if (!round.live) return;
    round.end();
    this.#view = null;
    this.#setToken('');
    const code = err.code || 'ERROR';
    // Server messages are Simplified Chinese; other languages use their own
    // text for the codes they know.
    const known = code === 'NETWORK' ? this.#t('network') : /^HTTP_\d+$/.test(code) ? this.#t('http', { status: code.slice(5) })
      : this.#lang() !== 'zh-CN' && this.#text(code);
    const message = known || err.message;
    err = Object.assign(err, { message });
    this.#show('error', this.#t('errorRetry', { msg: message }), code);
    this.#trace('error', { code, message: err.message, status: err.status });
    this.#emit('botguard:error', { code, message: err.message, status: err.status });
    this.#settle(errorWith(err.message, code, { status: err.status }));
  }

  #idle() {
    this.#show('idle', this.#t('idle'), this.#t('idleSub'));
  }

  #setToken(token, ttl = 0) {
    this.#token = token;
    if (this.#input) this.#input.value = token;
    clearTimeout(this.#expiryTimer);
    this.#tokenDeadline = token ? performance.now() + ttl : 0;
    if (token && this.isConnected) this.#armExpiry();
  }

  #armExpiry() {
    clearTimeout(this.#expiryTimer);
    this.#expiryTimer = setTimeout(() => {
      this.#setToken('');
      this.#show('idle', this.#t('expired'), '');
      this.#emit('botguard:expired', {});
      // Inline mode keeps a puzzle on the page (unless the page's handler
      // already started one).
      if (this.#mode() === 'inline' && this.#box.dataset.state === 'idle' && !this.#token) this.#autoStart();
    }, Math.max(0, this.#tokenDeadline - performance.now()));
  }

  #show(state, title, sub) {
    this.#box.dataset.state = this.#panel.dataset.state = state;
    for (const el of this.#root.querySelectorAll('.title')) el.textContent = title;
    for (const el of this.#root.querySelectorAll('.sub')) el.textContent = sub;
    this.#box.setAttribute('aria-label', title);
    this.#render();
  }

  // Shows or hides the panel. Embed and inline modes show it while a puzzle
  // is up, float mode only while the pointer or focus is on the widget too;
  // popup mode shows it for the whole attempt, so loading, progress and
  // errors are visible too, and manages focus like a modal dialog.
  #render() {
    const mode = this.#mode();
    const popup = mode === 'popup';
    const open = this.isConnected && (popup ? this.#dialogOpen : this.#view === 'puzzle' && (mode !== 'float' || this.#floatShown));
    this.#panel.dataset.view = this.#view || 'status';
    if (popup) this.#panel.setAttribute('aria-modal', 'true');
    else this.#panel.removeAttribute('aria-modal');
    if (open === !this.#panel.hidden) {
      // A retry can swap in a taller puzzle.
      if (open && mode === 'float') this.#place();
      return;
    }
    const focusInside = this.#panel.contains(this.#root.activeElement);
    this.#panel.hidden = !open;
    if (open && mode === 'float') this.#place();
    if (open) {
      if (!popup) return;
      const active = document.activeElement;
      this.#returnFocus = active && active !== this && active !== document.body ? active : null;
      this.#panel.focus({ preventScroll: true });
      return;
    }
    const back = popup ? this.#returnFocus : this.#box;
    this.#returnFocus = null;
    // Popup: also when focus fell to <body> because what held it went away.
    const lost = popup && (!document.activeElement || document.activeElement === document.body);
    if ((focusInside || lost) && back?.isConnected) back.focus({ preventScroll: true });
  }

  // Float mode: above the box when it fits in the viewport, else below.
  #place() {
    const box = this.#box.getBoundingClientRect();
    const need = this.#panel.offsetHeight + 12;
    const above = box.top >= need || box.top >= (globalThis.innerHeight || 0) - box.bottom;
    this.#panel.dataset.place = above ? 'above' : 'below';
  }

  // Popup dialog keys: Esc closes, Tab stays inside. In float mode Esc hides
  // the floating panel; the puzzle stays for when the user comes back.
  #dialogKey(e) {
    if (this.#mode() === 'float' && e.key === 'Escape') {
      e.preventDefault();
      // Focus first: arriving on the box would show the panel again.
      this.#box.focus({ preventScroll: true });
      this.#floatHide();
      return;
    }
    if (this.getAttribute('mode') !== 'popup') return;
    if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      this.#close();
    } else if (e.key === 'Tab') {
      const items = [...this.#panel.querySelectorAll('button, [tabindex="0"]')].filter((el) => el.getClientRects().length);
      if (!items.length) return;
      const current = this.#root.activeElement;
      if (e.shiftKey && (current === items[0] || current === this.#panel)) {
        e.preventDefault();
        items.at(-1).focus();
      } else if (!e.shiftKey && current === items.at(-1)) {
        e.preventDefault();
        items[0].focus();
      }
    }
  }

  #progress(solved, k, fraction) {
    const title = this.#t('progress', { done: solved, total: k });
    for (const el of this.#root.querySelectorAll('.title')) if (el.textContent !== title) el.textContent = title;
    for (const el of this.#root.querySelectorAll('.bar > i')) el.style.width = `${Math.round(fraction * 100)}%`;
  }

  #emit(name, detail) {
    this.dispatchEvent(new CustomEvent(name, { detail, bubbles: true, composed: true }));
  }

  #trace(step, detail) {
    this.#emit('botguard:trace', { step, ...detail });
  }
}

if (globalThis.customElements && !customElements.get('botguard-widget')) customElements.define('botguard-widget', BotGuardWidget);

// Resolves a selector or element option; a selector that matches nothing is
// a mistake worth reporting, not a reason to fall back silently.
function resolveElement(target, option) {
  if (!target) return null;
  if (typeof target !== 'string') return target;
  let el = null;
  try {
    el = document.querySelector(target);
  } catch {
    throw new Error(`BotGuard.init: ${option} 不是有效的选择器：${target}`);
  }
  if (!el) throw new Error(`BotGuard.init: 找不到 ${option} 指定的元素：${target}`);
  return el;
}

/**
 * Function-style setup, modelled on Yidun's initNECaptcha. Options:
 *   element   container (selector or node) for embed mode
 *   endpoint, appKey, action, fieldName
 *   mode      "embed" (default), "float" (trigger), "inline" (embedded,
 *             starts by itself) or "popup"
 *   bindTo    popup mode: a submit button; submitting its form (any submit
 *             button, or Enter in a field) verifies first, then submits with
 *             the token and clears it. A button outside a form is guarded at
 *             its click instead, and the click is replayed after verifying.
 *   width       max width, e.g. 320 or "100%" (default 360px)
 *   imageHeight max puzzle image height in px; images narrow to keep ratio
 *   size        "compact" for H5 pages and app WebViews
 *   accent      accent colour
 *   radius      corner radius, e.g. 4 or "12px" (default 8px)
 *   theme       "light" (default), "dark", or "auto" to follow the system
 *   lang        "zh-CN" (default), "zh-TW", "en", or "auto" for the
 *               browser's language; prompts from the gateway follow it
 *   texts       replacements for built-in texts by key (see MESSAGES), for
 *               every language ({ idle: '…' }) or per language
 *               ({ en: { idle: '…' } })
 *   remoteUI    false to ignore the appearance set in the console (the
 *               widget otherwise fetches it from GET /v1/ui on load; what
 *               the page sets itself always wins)
 *   nonce       CSP nonce for the widget's <style>, needed only by browsers
 *               without constructable stylesheets
 *   kinds       kinds to ask for: ['slider'] fixed, ['slider', 'rotate'] at
 *               random, ['*'] every kind the action offers
 *   levels      a kind ladder, easiest first, e.g. [['invisible'],
 *               ['slider', 'rotate'], ['spatial']]: failures move the user
 *               up a tier, passes in a row move them down
 *   onVerify(err, ret)  ret = { token, kind }
 * Returns { verify(), reset(), destroy(), token, element }.
 */
export function init(config) {
  if (!globalThis.document) throw new Error('BotGuard.init 只能在浏览器中调用');
  const button = resolveElement(config.bindTo, 'bindTo');
  // The hidden token field must sit inside the form that gets submitted.
  const host = resolveElement(config.element, 'element') || button?.form || document.body;
  if (!host) throw new Error('BotGuard.init: 页面还没有 <body>，请在 DOM 就绪后调用');

  const w = document.createElement('botguard-widget');
  w.setAttribute('endpoint', config.endpoint || '');
  w.setAttribute('app-key', config.appKey || '');
  w.setAttribute('action', config.action || '');
  if (config.intent != null && config.intent !== '') w.setAttribute('intent', String(config.intent));
  if (config.fieldName) w.setAttribute('field-name', config.fieldName);
  const mode = ['popup', 'float', 'inline'].includes(config.mode) ? config.mode : 'embed';
  w.setAttribute('mode', mode);
  if (config.auto) w.setAttribute('auto', '');
  // Sizing for H5 pages and app WebViews: see the CSS custom properties above.
  if (config.width != null) w.setAttribute('width', String(config.width));
  if (config.imageHeight != null) w.setAttribute('image-height', String(config.imageHeight));
  if (config.size) w.setAttribute('size', config.size);
  if (config.accent) w.setAttribute('accent', config.accent);
  if (config.radius != null) w.setAttribute('radius', String(config.radius));
  if (config.theme) w.setAttribute('theme', config.theme);
  if (config.lang) w.setAttribute('lang', config.lang);
  if (config.texts) w.texts = config.texts;
  if (config.remoteUI === false) w.setAttribute('remote-ui', 'off');
  if (config.nonce) w.setAttribute('nonce', config.nonce);
  if (config.kinds != null) w.setAttribute('kinds', kindsAttr(config.kinds));
  if (config.levels != null) w.setAttribute('levels', levelsAttr(config.levels));
  if (typeof config.transport === 'function') w.transport = config.transport;
  host.appendChild(w);

  w.addEventListener('botguard:verified', (e) => config.onVerify?.(null, { token: e.detail.token, kind: e.detail.kind }));
  w.addEventListener('botguard:error', (e) => e.detail.code !== 'ANSWER_INVALID' && config.onVerify?.(e.detail, null));

  const unbind = button ? bindSubmit(w, button) : () => {};
  return {
    element: w,
    get token() { return w.token; },
    get intent() { return w.intent; },
    set intent(v) { w.setIntent(v); },
    setIntent: (v) => w.setIntent(v),
    verify: () => w.verify(),
    reset: () => w.reset(),
    destroy() {
      unbind();
      w.remove();
    },
  };
}

// Yidun's "bind" mode. A button in a form is guarded at the form's submit
// event, so Enter in a field and other submit buttons are covered and the
// page's own click handlers still run; a button outside any form is guarded
// at its click. However often the user clicks, one verification runs and the
// intercepted submission is replayed once, with the token.
function bindSubmit(w, button) {
  const form = button.form;
  let waiting = false; // a verify() is under way for an intercepted submission
  let retryable = false; // popup: it failed, but the user may retry from the dialog
  let replay = null;

  const intercept = (then) => {
    retryable = false;
    replay = then;
    if (waiting) return;
    waiting = true;
    w.verify().then(() => {
      waiting = false;
      replay();
    }, (err) => {
      waiting = false;
      retryable = w.getAttribute('mode') === 'popup' && err.code !== 'CANCELLED' && err.code !== 'TOO_MANY_FAILURES';
    });
  };
  // Tokens are single-use: clear it once the submission (and the page's own
  // handlers) have read it, not before.
  const passed = () => setTimeout(() => w.reset(), 0);

  const onVerified = () => {
    if (!retryable || waiting) return;
    retryable = false;
    replay();
  };
  const onCancel = () => { retryable = false; };
  w.addEventListener('botguard:verified', onVerified);
  w.addEventListener('botguard:cancel', onCancel);

  let target;
  let type;
  let listener;
  if (form) {
    [target, type] = [form, 'submit'];
    listener = (e) => {
      if (w.token) return passed();
      // Not verified yet: nothing else may act on this submission.
      e.preventDefault();
      e.stopImmediatePropagation();
      const submitter = 'submitter' in e ? e.submitter : button;
      intercept(() => submitForm(form, submitter));
    };
  } else {
    [target, type] = [button, 'click'];
    listener = (e) => {
      if (w.token) return passed();
      e.preventDefault();
      e.stopImmediatePropagation();
      intercept(() => button.click());
    };
  }
  target.addEventListener(type, listener, true);
  return () => {
    target.removeEventListener(type, listener, true);
    w.removeEventListener('botguard:verified', onVerified);
    w.removeEventListener('botguard:cancel', onCancel);
  };
}

// Replays a submission with constraint validation and the submit event, as a
// click would. Safari before 16 has no requestSubmit(), so a submit button
// (the original one, or a temporary hidden one) is clicked instead.
function submitForm(form, submitter) {
  if (submitter && (submitter.form !== form || !submitter.isConnected)) submitter = null;
  if (typeof form.requestSubmit === 'function') return submitter ? form.requestSubmit(submitter) : form.requestSubmit();
  if (submitter) return submitter.click();
  const temp = document.createElement('input');
  temp.type = 'submit';
  temp.hidden = true;
  form.appendChild(temp);
  temp.click();
  temp.remove();
}

/** Same signature as Yidun's initNECaptcha(config, onload, onerror). */
export function initBotGuard(config, onload, onerror) {
  try {
    const instance = init(config);
    onload?.(instance);
    return instance;
  } catch (err) {
    onerror?.(err);
    return null;
  }
}

if (globalThis.window) {
  // Calls queued by the async-loading stub (see load.js) before this ran.
  const queued = globalThis.initBotGuard?.q;
  globalThis.BotGuard = { init, initBotGuard };
  globalThis.initBotGuard = initBotGuard;
  if (Array.isArray(queued)) for (const args of queued) initBotGuard(...args);
}
