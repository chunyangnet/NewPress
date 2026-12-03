const test = require('node:test');
const assert = require('node:assert/strict');
const { loadModule } = require('./helpers/typescript.cjs');
const flush = () => new Promise(resolve => setImmediate(resolve));

function fixture({ mobile = false, glass = true, disabled = false, hidden = false } = {}) {
  const window = new EventTarget(), document = new EventTarget(), media = new EventTarget();
  window.PointerEvent = function PointerEvent() {};
  document.hidden = hidden;
  document.body = { matches: () => disabled };
  const bar = {};
  document.querySelector = () => glass ? bar : null;
  media.matches = mobile;
  const requests = [];
  const { initHomeMobileNavigation } = loadModule('frontend/themes/chunnel/home-mobile-nav-loader.ts', {
    window, document, AbortController, matchMedia(query) {
      assert.equal(query, '(max-width: 700px)');
      return media;
    },
  });
  initHomeMobileNavigation((name, ready) => {
    assert.equal(name, 'chunnel-mobile-nav.js');
    return new Promise((resolve, reject) => requests.push({ resolve, reject, ready }));
  });
  return { window, document, bar, requests,
    resize(value) { media.matches = value; media.dispatchEvent(new Event('change')); },
  };
}

test('desktop and disabled navigation need no optional script', () => {
  assert.equal(fixture().requests.length, 0);
  assert.equal(fixture({ mobile: true, glass: false }).requests.length, 0);
  assert.equal(fixture({ mobile: true, disabled: true }).requests.length, 0);
  assert.equal(fixture({ mobile: true, hidden: true }).requests.length, 0);
});

test('entering the mobile viewport loads once and checks initialized navigation', async () => {
  const f = fixture();
  f.resize(true); f.resize(false); f.resize(true);
  f.window.dispatchEvent(new Event('online'));
  assert.equal(f.requests.length, 1);
  assert.equal(f.requests[0].ready(), false);
  f.bar.chunnelSelect = () => {};
  assert.equal(f.requests[0].ready(), true);
  f.requests[0].resolve(); await flush();
  f.resize(false); f.resize(true); f.window.dispatchEvent(new Event('online'));
  assert.equal(f.requests.length, 1);
});

test('a failed download retries on the next online event without a polling loop', async () => {
  const f = fixture({ mobile: true });
  f.requests[0].reject(new Error('offline')); await flush();
  assert.equal(f.requests.length, 1);
  f.window.dispatchEvent(new Event('online'));
  assert.equal(f.requests.length, 2);
});

test('pagehide pauses new loads and restored mobile pages can retry', async () => {
  const f = fixture({ mobile: true });
  f.window.dispatchEvent(new Event('pagehide'));
  f.requests[0].reject(new Error('cancelled')); await flush();
  f.resize(false); f.resize(true); f.window.dispatchEvent(new Event('online'));
  assert.equal(f.requests.length, 1);
  f.window.dispatchEvent(new Event('pageshow'));
  assert.equal(f.requests.length, 2);
});
