// Module worker: solves the puzzle indices it is given and posts each result.
import { solvePuzzle } from './solver.js';

let stopped = false;

self.onmessage = async (event) => {
  const msg = event.data;
  if (!msg) return;
  if (msg.type === 'env') {
    try {
      const nav = self.navigator || {};
      self.postMessage({
        type: 'env',
        ua: nav.userAgent || '',
        platform: nav.platform || '',
        hc: nav.hardwareConcurrency,
        langs: nav.languages ? Array.from(nav.languages) : [],
        webdriver: nav.webdriver === true,
      });
    } catch {
      self.postMessage({ type: 'env', ua: '', platform: '', hc: undefined, langs: [], webdriver: false });
    }
    return;
  }
  if (msg.type === 'stop') {
    stopped = true;
    return;
  }
  if (msg.type !== 'solve') return;
  try {
    for (const index of msg.indices) {
      const result = await solvePuzzle(msg.algorithm, msg.challengeId, index, msg.target, {
        params: msg.params,
        shouldStop: () => stopped,
        onAttempts: (n) => n > 0 && self.postMessage({ type: 'progress', attempts: n }),
      });
      if (result === null) return;
      self.postMessage({ type: 'solved', index, nonce: result.nonce });
    }
  } catch (err) {
    self.postMessage({ type: 'error', message: String(err && err.message || err) });
  }
};
