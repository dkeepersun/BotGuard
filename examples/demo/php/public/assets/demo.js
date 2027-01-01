// Demo page glue: shows widget events and server results on a timeline.
import { collectEnvironment } from '/botguard/signals.js';
import { solvePuzzle } from '/botguard/solver.js';

const widget = document.getElementById('widget');
const timeline = document.getElementById('timeline');
const business = document.getElementById('business');

const CATEGORY_CLASS = { Passed: 'ok', Rejected: 'reject', CallerError: 'caller', Unknown: 'unknown' };

function el(tag, attrs = {}, ...children) {
  const node = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (k === 'class') node.className = v;
    else node.setAttribute(k, v);
  }
  for (const c of children) node.append(c instanceof Node ? c : document.createTextNode(String(c)));
  return node;
}

function push(item) {
  timeline.prepend(item);
}

function json(value) {
  return el('pre', {}, JSON.stringify(value, null, 2));
}

function short(token) {
  return token ? `${token.slice(0, 28)}…` : '（空）';
}

const KIND = {
  invisible: '无感',
  slider: '滑块',
  rotate: '旋转对齐',
  jigsaw: '推理拼图',
  slider_orbit: '曲线轨道滑块',
  click_text: '文字点选',
  click_order: '语序点选',
  click_icon: '图标点选',
  trace_end: '穿插丝带追踪',
  mirror: '镜像辨别',
  click_shape: '图形点选',
  clock: '时钟读数',
  grid_count: '九宫格计数',
  spatial: '空间推理',
  gestalt: '格式塔与拓扑选格',
  motion: '动态随机点选',
  spatial_3d: '三维空间推理',
  fallback: '无障碍备用',
};

const TRACE = {
  challenge: (d) => {
    const alg = d.algorithm === 'argon2id-target-v1' ? 'Argon2id 内存困难 PoW' : 'SHA-256 PoW';
    return `获取 challenge（${d.ms} ms）：服务端决定出「${KIND[d.kind] || d.kind}」题，${alg} ${d.puzzles} 道子题，预计约 ${Math.round(d.expected_attempts).toLocaleString()} 次哈希`;
  },
  drag: (d) => d.swap
    ? `用户拖动拼图：把 ${d.swap[0] + 1} 号图块拖到 ${d.swap[1] + 1} 号上交换，${d.points} 个采样点，用时 ${d.ms} ms（${d.pointer_type}）`
    : `用户拖动滑块/转盘：${d.points} 个采样点，用时 ${d.ms} ms，停在 x=${d.x}（${d.pointer_type}）`,
  clicks: (d) => `用户点选 ${d.count} 处，用时 ${d.ms} ms，点击间的指针移动次数 ${d.moves_between.join(' / ')}（${d.pointer_type}）`,
  cells: (d) => `用户勾选网格 ${d.clicks} 次，用时 ${d.ms} ms，点击间的指针移动次数 ${d.moves_between.join(' / ')}（${d.pointer_type}）`,
  solve: (d) => `浏览器完成 PoW${d.round > 1 ? `（第 ${d.round} 轮）` : ''}：${d.workers} 个 Worker 并行，实际 ${d.attempts.toLocaleString()} 次哈希，用时 ${d.ms} ms`,
  step_up: (d) => `第 1 轮通过（${d.ms} ms）：命中 L4 异构追问策略，原地进入第 2 轮「${KIND[d.next_kind] || d.next_kind}」验证`,
  solution: (d) => `提交答案换取 token（${d.ms} ms）：${short(d.token)}，${Math.max(0, (d.expires_in ?? (d.expires_at - Math.floor(Date.now() / 1000))))} 秒内有效、只能用一次`,
  error: (d) => d.code === 'ANSWER_INVALID'
    ? `服务端拒绝了这次答案（ANSWER_INVALID，第 ${d.failures} 次）：位置、顺序或操作轨迹不对，具体原因不告诉浏览器`
    : `组件出错：${d.code} ${d.message}`,
};

widget.addEventListener('botguard:trace', (e) => {
  const d = e.detail;
  const item = el('li', { class: `browser ${d.step === 'error' ? 'caller' : ''}` }, el('span', { class: 'tag' }, '浏览器'), TRACE[d.step]?.(d) ?? d.step);
  if (d.step !== 'error') item.append(el('details', {}, el('summary', {}, '详情'), json(d)));
  push(item);
});
widget.addEventListener('botguard:expired', () => {
  push(el('li', { class: 'browser' }, el('span', { class: 'tag' }, '浏览器'), 'token 已过期，组件已清空，需要重新验证'));
});

function renderServer(title, result) {
  const o = result.outcome;
  const cls = o ? CATEGORY_CLASS[o.category] || 'unknown' : 'unknown';
  const item = el('li', { class: `server ${cls}` }, el('span', { class: 'tag' }, '服务端'), el('b', {}, title));
  if (result.error) {
    item.className = 'server unknown';
    item.append(el('div', {}, result.error));
    return push(item);
  }
  if (result.expect) item.append(el('div', { class: 'expect' }, `预期：${result.expect}`));
  if (o) {
    const parts = [o.label];
    if (o.http) parts.push(`HTTP ${o.http}`);
    if (o.reason) parts.push(o.reason);
    item.append(el('div', { class: 'result' }, `实际：${parts.join(' · ')}`));
    if (o.message) item.append(el('div', { class: 'msg' }, o.message));
  }
  if (result.business) item.append(el('div', { class: 'msg' }, `业务处理：${result.business}`));
  if (result.explain) item.append(el('div', { class: 'explain' }, result.explain));
  for (const call of result.calls || []) {
    item.append(el('details', {}, el('summary', {}, `${call.method} ${call.url} → ${call.status || '无响应'}（${call.ms} ms）`),
      el('div', { class: 'label' }, '请求头'), json(call.request_headers),
      el('div', { class: 'label' }, '请求体'), json(call.request_body),
      el('div', { class: 'label' }, '响应'), json(call.response_body)));
  }
  push(item);
}

async function post(url, data) {
  const resp = await fetch(url, { method: 'POST', body: new URLSearchParams(data) });
  return resp.json();
}

// Display presets: the widget's modes, and what an H5 page or app WebView
// would set on it.
const SIZES = {
  default: {},
  float: { mode: 'float' },
  inline: { mode: 'inline' },
  compact: { size: 'compact', width: '100%', 'image-height': '120' },
  popup: { mode: 'popup' },
};
document.getElementById('size').addEventListener('change', (e) => {
  for (const name of ['size', 'width', 'image-height', 'mode']) widget.removeAttribute(name);
  for (const [name, value] of Object.entries(SIZES[e.target.value])) widget.setAttribute(name, value);
  widget.reset();
});

document.getElementById('login').addEventListener('submit', async (e) => {
  e.preventDefault();
  // Popup mode: verify when the button is pressed, then continue submitting.
  if (widget.getAttribute('mode') === 'popup' && !widget.token) {
    try {
      await widget.verify();
    } catch {
      return;
    }
  }
  const form = new FormData(e.target);
  const result = await post(e.target.dataset.endpoint, Object.fromEntries(form));
  business.hidden = false;
  business.className = `business ${result.outcome ? CATEGORY_CLASS[result.outcome.category] : 'reject'}`;
  business.textContent = result.business;
  renderServer(`${document.getElementById('submit').textContent}提交（token：${short(form.get('botguard_token'))}）`, result);
  // A token is single-use: whatever the outcome, the widget starts over.
  if (result.outcome) widget.reset();
});

for (const btn of document.querySelectorAll('[data-scenario]')) {
  btn.addEventListener('click', async () => {
    btn.disabled = true;
    try {
      const result = await post('/attack.php', {
        scenario: btn.dataset.scenario,
        token: widget.token,
        action: widget.getAttribute('action') || 'login',
      });
      renderServer(result.title || btn.textContent, result);
      if (result.consumed_widget_token) widget.reset();
    } finally {
      btn.disabled = false;
    }
  });
}

document.getElementById('clear').addEventListener('click', () => timeline.replaceChildren());

// Login (adaptive across all 11 kinds) and the 11 pinned interactive puzzle
// actions are separate server handlers with fixed actions; the widget follows
// the selected tab.
const HINTS = {
  login: '登录用 adaptive 模式（已启用全部 16 种交互题型）：正常浏览器通常无感通过；风险中等时从题池随机抽题，风险高时出最难的三维空间推理并切换为内存困难的 Argon2id PoW。演示站不校验密码。',
  register: '注册固定出滑块拼图，也可以 Tab 到滑块用方向键操作。面板下方的「无法完成验证？」是无障碍备用路径。',
  post: '发帖固定出文字点选：按提示的顺序点击图中的汉字，点错了可以「重置」。',
  pay: '支付固定出图形点选：要数清骰子的点数、多边形的边数，再按顺序点击。这类题对通用多模态大模型很难。',
  comment: '评论固定出旋转对齐（无接缝三维重力地标）：拖动滑块将圆盘内的三维拱门/灯塔/松树转正，内外圈不再有连续切缝。',
  share: '分享固定出推理拼图（物理切缝 + 独立曝光）：图中有两块位置被交换了，把其中一块拖到另一块上换回来。',
  orbit: '解锁固定出曲线轨道滑块（slider_orbit）：拖动滑块时拼块沿二次贝塞尔曲线轨迹移动并同步等角速度旋转，对齐正确姿态后松手。',
  checkin: '签到固定出语序点选：图中有一个四字成语被打乱了，按成语的正确顺序依次点击。',
  coupon: '领券固定出图标点选：按提示条里图标的顺序，点击大图中对应的图标（大图里的图标会旋转、变色）。',
  ribbon: '领奖固定出穿插丝带追踪（trace_end）：顺着左侧指定字母的立体穿插丝带，穿过中央磨砂遮挡条找到右侧终点圆盘并依次点击。',
  vote: '投票固定出空间推理：读懂提示，点击被描述图形旁边紧挨着的那个图形，而不是被描述的图形本身。',
  booking: '预约固定出时钟读数：按提示的两个时刻，依次点击对应指针读数的表盘（干扰项含时针分针互换或镜像表盘）。',
  redeem: '兑换固定出九宫格计数，并开启了 bgi1 业务意图绑定（-require-intent）与 SQL 防双花持久化账本（-durable-consume）：服务端预签发券码 DEMO-2027-GIFT 的 bgi1 票据写入组件 intent 属性；若解题后篡改下方兑换券码再提交，核验将返回 INTENT_MISMATCH（且不消耗原 token）。',
  invite: '邀请固定出镜像辨别：对照提示里的原图形，在 2×4 网格中选出所有被镜像翻转（而非仅旋转）的格子，再点击确认。',
  topology: '提现固定出格式塔与拓扑选格（gestalt）：在 2×4 网格中辨认 Kanizsa 错觉轮廓或三维互相套连（Hopf 链环）的绳圈并点击确认。',
  radar: '秒杀固定出动态随机点选（motion）：单帧画面全为同分布随机斑点噪声，只有通过 15fps 连续帧的相干运动（顺/逆时针旋转、扩张脉冲等）才能看出目标并点击。',
  scene3d: '鉴定固定出三维空间推理（spatial_3d）：纯服务端光线投射渲染立体几何桌面，按重力支撑关系、圆锥尖端指向或景深前后顺序依次点击。',
  transfer: '转账开启 L4 堡垒模式（-security fortress -reject-exact-ip-change -durable-consume）：第 1 轮先考核运动学轨迹（如曲线轨道滑块），通过后服务端返回 step_up: true 原地无缝追问第 2 轮异构高认知视觉/动态题，两轮均通过才签发一次性 token。',
};
const voucherField = document.getElementById('voucher-field');
const voucherInput = document.getElementById('voucher-input');
for (const tab of document.querySelectorAll('.tab')) {
  tab.addEventListener('click', () => {
    document.querySelectorAll('.tab').forEach((t) => t.classList.toggle('active', t === tab));
    const isRedeem = tab.dataset.action === 'redeem';
    voucherField.hidden = !isRedeem;
    voucherInput.disabled = !isRedeem;
    if (isRedeem && !voucherInput.value) voucherInput.value = voucherInput.defaultValue;
    widget.setIntent(tab.dataset.intent || '');
    widget.setAttribute('action', tab.dataset.action);
    document.getElementById('login').dataset.endpoint = tab.dataset.endpoint;
    document.getElementById('submit').textContent = tab.dataset.submit;
    document.getElementById('mode-hint').textContent = HINTS[tab.dataset.action];
    widget.reset();
  });
}

// ---- In-page script scenarios: what automation inside a real browser does.

async function findGap(slider) {
  const img = new Image();
  img.src = slider.background;
  await img.decode();
  const canvas = document.createElement('canvas');
  canvas.width = slider.width;
  canvas.height = slider.height;
  const ctx = canvas.getContext('2d');
  ctx.drawImage(img, 0, 0);
  const { data } = ctx.getImageData(0, 0, slider.width, slider.height);
  // The slot is darkened; scan the piece's row band for the darkest window.
  const cols = new Array(slider.width).fill(0);
  for (let y = slider.piece_y + 12; y < slider.piece_y + slider.piece_size - 12; y++) {
    for (let x = 0; x < slider.width; x++) {
      const i = (y * slider.width + x) * 4;
      cols[x] += 0.299 * data[i] + 0.587 * data[i + 1] + 0.114 * data[i + 2];
    }
  }
  let best = 0;
  let bestSum = Infinity;
  for (let x = 0; x + slider.piece_size <= slider.width; x++) {
    let sum = 0;
    for (let c = x + 12; c < x + slider.piece_size - 12; c++) sum += cols[c];
    if (sum < bestSum) {
      bestSum = sum;
      best = x;
    }
  }
  return best;
}

function straightDrag(x) {
  const pts = [];
  for (let i = 0; i <= 30; i++) pts.push([i * 16, Math.round((x * i / 30) * 10) / 10, 0]);
  return pts;
}

// Ease-in-out with jittered timing, wobble and an overshoot correction: the
// kind of generator a slightly more careful script would use.
function humanLikeDrag(x) {
  const pts = [];
  let t = 0;
  for (let i = 0; i <= 45; i++) {
    const p = i / 45;
    const ease = p * p * (3 - 2 * p);
    pts.push([Math.round(t * 10) / 10, Math.round(ease * (x + 5) * 10) / 10, Math.round((Math.sin(p * 4) * 2 + Math.random()) * 10) / 10]);
    t += 11 + Math.random() * 9;
  }
  pts.push([Math.round((t + 90) * 10) / 10, x + 1.5, 1.8], [Math.round((t + 170) * 10) / 10, x, 1.2]);
  return pts;
}

function strip(value) {
  return JSON.parse(JSON.stringify(value, (k, v) => (typeof v === 'string' && v.startsWith('data:image') ? `${v.slice(0, 40)}…（图片已省略）` : v)));
}

async function call(calls, url, body) {
  const t0 = performance.now();
  const resp = await fetch(url, { method: 'POST', headers: { 'Content-Type': 'text/plain' }, body: JSON.stringify(body) });
  const json = await resp.json().catch(() => null);
  calls.push({ method: 'POST', url, request_headers: { Origin: location.origin + '（浏览器自动带上）' }, request_body: strip(body),
    status: resp.status, response_body: strip(json), ms: Math.round(performance.now() - t0) });
  return { status: resp.status, json };
}

async function botSlider(human) {
  const endpoint = widget.getAttribute('endpoint');
  const appKey = widget.getAttribute('app-key');
  const calls = [];
  // Real environment signals, plus an invented "the user moved the mouse" story.
  const signals = { ...(await collectEnvironment()), ms_to_click: 2500, pointer_moves_before_click: 37, pointer_type: 'mouse' };
  const ch = await call(calls, `${endpoint}/v1/challenges`, { app_key: appKey, action: 'register', signals });
  if (ch.status !== 200) {
    return renderServer('页面脚本：签发失败', { error: `HTTP ${ch.status} ${ch.json?.code || ''}`, calls });
  }
  const c = ch.json.data;
  const t0 = performance.now();
  const x = await findGap(c.slider);
  const findMs = Math.round(performance.now() - t0);
  const nonces = [];
  for (let i = 0; i < c.params.puzzles; i++) {
    nonces.push((await solvePuzzle(c.algorithm, c.challenge_id, i, c.params.target, { params: c.params })).nonce);
  }
  const trajectory = human ? humanLikeDrag(x) : straightDrag(x);
  const sol = await call(calls, `${endpoint}/v1/solutions`, { app_key: appKey, challenge: c.challenge, nonces, answer: { x, trajectory }, signals });
  const title = human ? '页面脚本：canvas 找缺口 + 生成仿人轨迹' : '页面脚本：canvas 找缺口 + 匀速直线拖动';
  const found = `脚本 ${findMs} ms 就从图片里算出缺口在 x=${x}。`;
  if (sol.status !== 200) {
    return renderServer(title, {
      expect: human ? '可能通过（如实展示）' : 'ANSWER_INVALID', calls,
      outcome: { category: 'Rejected', label: '拒绝（solve 阶段）', http: sol.status, reason: sol.json?.code },
      explain: `${found}位置是对的，但轨迹是等间隔、匀速、纯直线，被轨迹规则拦下（或因干扰假缺口找错位置）。注意：这次失败也计入了你这个 IP 的失败次数，接下来登录可能会出现交互题。`,
    });
  }
  const verified = await post('/attack.php', { scenario: 'verify_token', token: sol.json.data.token, action: 'register' });
  renderServer(title, {
    expect: human ? '可能通过（如实展示）' : 'ANSWER_INVALID', calls: [...calls, ...(verified.calls || [])], outcome: verified.outcome,
    explain: `${found}再配上加速、减速、抖动和回拉的仿人轨迹，通过了轨迹规则并拿到真 token。这是滑块的真实上限：它挡住粗糙的脚本、让攻击者多花功夫，挡不住认真投入的对手。业务方可以从风险等级和原因（如 TRAJECTORY_SMOOTH）里看到异常，再决定是否加验。`,
  });
}

for (const btn of document.querySelectorAll('[data-bot]')) {
  btn.addEventListener('click', async () => {
    btn.disabled = true;
    try {
      await botSlider(btn.dataset.bot === 'human');
    } catch (err) {
      renderServer('页面脚本出错', { error: String(err) });
    } finally {
      btn.disabled = false;
    }
  });
}
