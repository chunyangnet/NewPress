const test = require('node:test');
const assert = require('node:assert/strict');
const { loadModule } = require('./helpers/typescript.cjs');
const flush = () => new Promise(resolve => setImmediate(resolve));

function fixture({ statusMarkup = true } = {}) {
  class Element extends EventTarget {
    constructor() { super(); this.attributes = new Map(); this.isConnected = true; this.clicks = 0; this.hidden = true; this.dataset = {}; this.children = []; }
    setAttribute(name, value) { this.attributes.set(name, value); }
    removeAttribute(name) { this.attributes.delete(name); }
    hasAttribute(name) { return this.attributes.has(name); }
    closest() { return this; }
    click() { this.clicks++; }
    append(node) { this.children.push(node); }
    querySelector() { return this.children.find(node => 'navigationError' in node.dataset) || null; }
  }
  const panel = new Element(), status = new Element(), document = new EventTarget(), window = new EventTarget(), loads = [];
  status.textContent = '列表切换暂时不可用，请再次点击重试。';
  document.querySelector = selector => selector === '#latest' ? panel : statusMarkup ? status : null;
  document.createElement = () => new Element();
  const { initHomeFeedLoader } = loadModule('frontend/themes/chunnel/home-feed-loader.ts', {
    document, window, Element, URL, location: { href: 'https://example.test/', origin: 'https://example.test' },
  });
  initHomeFeedLoader(() => new Promise((resolve, reject) => loads.push({ resolve, reject })));
  const link = () => Object.assign(new Element(), { href: 'https://example.test/?sort=updated', target: '' });
  const click = target => {
    const event = new Event('click', { cancelable: true });
    Object.defineProperties(event, { target: { value: target }, button: { value: 0 } });
    document.dispatchEvent(event);
    return event;
  };
  return { panel, status, window, loads, link, click };
}

test('missing feed error markup preserves native links without starting enhancement', () => {
  const f = fixture({ statusMarkup: false });
  assert.equal(f.click(f.link()).defaultPrevented, false);
  assert.equal(f.loads.length, 0);
});

test('failed feed loading reveals the existing live status without inserting a new node', async () => {
  const f = fixture(), link = f.link();
  assert.equal(f.status.hidden, true);
  f.click(link); f.loads[0].reject(new Error('offline')); await flush();
  assert.equal(f.panel.hasAttribute('aria-busy'), false);
  assert.equal(f.status.hidden, false);
  assert.equal(f.panel.children.length, 0);
  assert.equal(link.clicks, 0);
  f.click(link);
  assert.equal(f.status.hidden, true, 'a new explicit retry retires the old error');
  f.loads[1].resolve(); await flush();
  assert.equal(link.clicks, 1); assert.equal(f.status.hidden, true);
});

test('a failed feed download uses the existing enhanced feedback when available', async () => {
  const f = fixture(), notices = [];
  f.window.Chunnel = { showToast: (...args) => notices.push(args) };
  f.click(f.link()); f.loads[0].reject(new Error('offline')); await flush();
  assert.deepEqual(notices, [[f.status.textContent, 'error']]);
  assert.equal(f.status.hidden, true); assert.equal(f.panel.children.length, 0);
});

test('a late feed failure cannot reveal an error after page retirement', async () => {
  const f = fixture();
  f.click(f.link()); f.window.dispatchEvent(new Event('pagehide'));
  f.loads[0].reject(new Error('late')); await flush();
  assert.equal(f.status.hidden, true); assert.equal(f.panel.children.length, 0);
  assert.equal(f.panel.hasAttribute('aria-busy'), false);
});

test('leaving during the first feed download clears busy state and discards late activation', async () => {
  const f = fixture(), first = f.link();
  assert.equal(f.click(first).defaultPrevented, true);
  assert.equal(f.panel.hasAttribute('aria-busy'), true);
  f.window.dispatchEvent(new Event('pagehide'));
  assert.equal(f.panel.hasAttribute('aria-busy'), false);
  f.window.dispatchEvent(new Event('pageshow'));
  f.loads[0].resolve(); await flush();
  assert.equal(first.clicks, 0);
});

test('a restored page can retry before the retired download settles', async () => {
  const f = fixture(), first = f.link(), next = first;
  f.click(first); f.window.dispatchEvent(new Event('pagehide'));
  f.window.dispatchEvent(new Event('pageshow')); f.click(next);
  f.loads[0].resolve(); await flush();
  assert.equal(first.clicks, 0, 'a new click on the same link cannot revive the retired intent');
  assert.equal(f.panel.hasAttribute('aria-busy'), true, 'retired work cannot clear the new intent');
  f.loads[1].resolve(); await flush();
  assert.equal(next.clicks, 1);
  assert.equal(f.panel.hasAttribute('aria-busy'), false);
});

test('a control removed during its download releases busy state without a stale click', async () => {
  const f = fixture(), first = f.link();
  f.click(first); first.isConnected = false;
  f.loads[0].resolve(); await flush();
  assert.equal(first.clicks, 0);
  assert.equal(f.panel.hasAttribute('aria-busy'), false);
});

test('rapid first clicks replay only the latest connected feed control', async () => {
  const f = fixture(), first = f.link(), next = f.link();
  f.click(first); f.click(next);
  f.loads[0].resolve(); await flush();
  assert.equal(first.clicks, 0); assert.equal(f.panel.hasAttribute('aria-busy'), true);
  f.loads[1].resolve(); await flush();
  assert.equal(next.clicks, 1); assert.equal(f.panel.hasAttribute('aria-busy'), false);
});

test('a new feed click after runtime initialization retires the older script-load replay', async () => {
  const f = fixture(), first = f.link(), next = f.link();
  f.click(first);
  f.window.ChunnelHomeFeedReady = true;
  assert.equal(f.click(next).defaultPrevented, false, 'the initialized controller owns the new click');
  f.loads[0].resolve(); await flush();
  assert.equal(first.clicks, 0, 'a delayed load callback cannot replay the older choice');
  assert.equal(f.loads.length, 1);
});

test('rapid clicks on the same first control commit once after the shared load', async () => {
  const f = fixture(), link = f.link();
  f.click(link); f.click(link); f.click(link);
  for (const load of f.loads) load.resolve();
  await flush();
  assert.equal(link.clicks, 1);
  assert.equal(f.panel.hasAttribute('aria-busy'), false);
});
