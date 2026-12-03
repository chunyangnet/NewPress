const test = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const { compile } = require('./helpers/typescript.cjs');
const loader = compile('frontend/shared/feedback-loader.ts');
const homeLoader = compile('frontend/themes/chunnel/home-feedback.ts');
const runtime = compile('frontend/shared/feedback-global.ts');

function fixture({ src = 'https://newpress.test/core-assets/test/js/newpress-feedback-loader.js', core, readyState = 'complete' } = {}) {
  const created = [], timers = new Map(), calls = [], dismissed = [], listeners = new Map();
  let timerID = 0;
  class Element {
    constructor(tag) { this.tagName = tag; this.children = []; this.attributes = new Map(); this.dataset = {}; }
    get isConnected() { return !!this.parentElement; }
    append(node) { node.parentElement = this; this.children.push(node); }
    remove() { if (this.parentElement) this.parentElement.children = this.parentElement.children.filter(node => node !== this); this.parentElement = null; }
    setAttribute(name, value) { this.attributes.set(name, value); }
    hasAttribute(name) { return this.attributes.has(name); }
    querySelectorAll() { return []; }
    matches() { return false; }
    closest() { return null; }
    getClientRects() { return [{}]; }
  }
  const observer = { disconnected: false, observed: 0, observe() { this.observed++; }, disconnect() { this.disconnected = true; } };
  const document = { head: new Element('head'), body: new Element('body'), readyState, baseURI: 'https://newpress.test/',
    currentScript: { src, dataset: { newpressFeedback: core } },
    createElement(tag) { const node = new Element(tag); created.push(node); return node; },
    addEventListener(type, listener) { listeners.set(type, [...(listeners.get(type) || []), listener]); },
    removeEventListener(type, listener) { listeners.set(type, (listeners.get(type) || []).filter(fn => fn !== listener)); } };
  const window = { addEventListener() {} };
  const context = { document, window, URL, Element, HTMLElement: Element, Node: Element,
    HTMLScriptElement: Element, HTMLInputElement: Element, HTMLSelectElement: Element, HTMLTextAreaElement: Element,
    MutationObserver: class { constructor() { return observer; } },
    setTimeout(callback, delay) { const id = ++timerID; timers.set(id, { callback, delay }); return id; },
    clearTimeout(id) { timers.delete(id); } };
  vm.runInNewContext(core ? homeLoader : loader, context);
  return { window, document, created, timers, calls, dismissed, observer, listeners,
    get styles() { return created.filter(node => node.tagName === 'link'); },
    get scripts() { return created.filter(node => node.tagName === 'script'); },
    expire() {
      const entry = [...timers].find(([, timer]) => timer.delay > 0);
      assert.ok(entry, 'an asset attempt must have a finite deadline');
      timers.delete(entry[0]); entry[1].callback();
    },
    activate() { window.NewPressFeedback = { ready: true, show(message) { calls.push(message); return { dismiss() { dismissed.push(message); } }; } }; },
    runRuntime(node) { document.currentScript = node; vm.runInNewContext(runtime, context); },
  };
}

test('homepage feedback is available before DOMContentLoaded and uses the explicit core CDN', () => {
  const f = fixture({ src: 'https://theme.test/theme-assets/release/js/chunnel-home.js', core: 'https://core.test/core-assets/release/js/newpress-feedback-loader.js?v=1', readyState: 'loading' });
  assert.equal(typeof f.window.NewPressFeedback.show, 'function');
  assert.equal(f.created.length, 0);
  f.window.NewPressFeedback.show('early deferred script');
  assert.equal(f.styles[0].href, 'https://core.test/core-assets/release/css/newpress-feedback.css?v=1');
  assert.equal(f.scripts[0].src, 'https://core.test/core-assets/release/js/newpress-feedback.js?v=1');
  f.listeners.get('DOMContentLoaded')[0]();
  f.styles[0].onload(); f.activate(); f.scripts[0].onload();
  assert.deepEqual(f.calls, ['early deferred script']);
});

test('homepage feedback resolves a local core path against the document, not the theme CDN', () => {
  const f = fixture({ src: 'https://theme.test/theme-assets/release/js/chunnel-home.js', core: '/core-assets/release/js/newpress-feedback-loader.js' });
  f.window.NewPressFeedback.show('local core');
  assert.equal(f.styles[0].href, 'https://newpress.test/core-assets/release/css/newpress-feedback.css');
});

test('homepage feedback queues before the body exists and renders after the DOM is ready', () => {
  const f = fixture({ core: '/core-assets/test/js/newpress-feedback-loader.js', readyState: 'loading' });
  const body = f.document.body; f.document.body = null;
  const cancelled = f.window.NewPressFeedback.show('cancel before DOM'); cancelled.dismiss();
  f.window.NewPressFeedback.show('retain before DOM');
  assert.equal(f.created.length, 0);
  f.document.body = body; f.listeners.get('DOMContentLoaded')[0]();
  f.styles[0].onload(); f.activate(); f.scripts[0].onload();
  assert.deepEqual(f.calls, ['retain before DOM']);
});

test('a ready feedback runtime does not restart the bridge observer at DOMContentLoaded', () => {
  const f = fixture({ core: '/core-assets/test/js/newpress-feedback-loader.js', readyState: 'loading' });
  f.window.NewPressFeedback.show('early notice');
  f.styles[0].onload(); f.activate(); f.scripts[0].onload();
  f.listeners.get('DOMContentLoaded')[0]();
  assert.equal(f.observer.observed, 0);
  assert.equal(f.observer.disconnected, true);
});

test('feedback retries a successful script response that did not initialize the presenter', () => {
  const f = fixture();
  const first = f.window.NewPressFeedback.show('first', 'error');
  f.styles[0].onload(); f.scripts[0].onload();
  assert.equal(f.observer.disconnected, false, 'failed initialization must keep retry triggers');
  assert.equal(f.document.head.children.length, 0);
  f.window.NewPressFeedback.show('second', 'error');
  assert.equal(f.styles.length, 2);
  f.styles[1].onload(); f.activate(); f.scripts[1].onload();
  assert.deepEqual(f.calls, ['first', 'second']);
  assert.equal(f.timers.size, 0);
  assert.equal(f.observer.disconnected, true);
  first.dismiss(); assert.deepEqual(f.dismissed, ['first']);
});

test('feedback CSS timeout releases the attempt and ignores late stylesheet completion', () => {
  const f = fixture(); f.window.NewPressFeedback.show('retained');
  const late = f.styles[0].onload; f.expire();
  assert.equal(f.document.head.children.length, 0);
  f.window.NewPressFeedback.show('retry');
  late(); assert.equal(f.document.head.children.length, 1);
  f.styles[1].onload(); f.activate(); f.scripts[1].onload();
  assert.deepEqual(f.calls, ['retained', 'retry']);
});

test('a stale feedback script error cannot cancel a newer asset attempt', () => {
  const f = fixture(); f.window.NewPressFeedback.show('first'); f.styles[0].onload();
  const staleError = f.scripts[0].onerror; f.expire();
  f.window.NewPressFeedback.show('second'); staleError();
  f.window.NewPressFeedback.show('third');
  assert.equal(f.styles.length, 2, 'the current attempt remains shared');
  assert.equal(f.document.head.children.length, 1);
  f.styles[1].onload(); f.activate(); f.scripts[1].onload();
  assert.deepEqual(f.calls, ['first', 'second', 'third']);
});

test('cancelled queued feedback stays cancelled across failed attempts and retry', () => {
  const f = fixture(), first = f.window.NewPressFeedback.show('cancelled');
  first.dismiss(); f.styles[0].onerror();
  const retained = f.window.NewPressFeedback.show('retained');
  f.styles[1].onload(); f.activate(); f.scripts[1].onload();
  assert.deepEqual(f.calls, ['retained']); retained.dismiss();
  assert.deepEqual(f.dismissed, ['retained']);
});

test('previously captured feedback bridge forwards to the ready presenter', () => {
  const f = fixture(), bridge = f.window.NewPressFeedback;
  bridge.show('before'); f.styles[0].onload(); f.activate(); f.scripts[0].onload();
  bridge.show('after'); assert.deepEqual(f.calls, ['before', 'after']);
  assert.equal(f.styles.length, 1);
});

test('feedback deadline after runtime initialization keeps its stylesheet and drains queued notices once', () => {
  const f = fixture(), bridge = f.window.NewPressFeedback;
  const cancelled = bridge.show('cancelled'); cancelled.dismiss();
  const retained = bridge.show('retained');
  f.styles[0].onload();
  const lateLoad = f.scripts[0].onload, lateError = f.scripts[0].onerror;
  f.activate(); f.expire();
  assert.equal(f.styles[0].isConnected, true, 'an initialized runtime still owns its loaded stylesheet');
  assert.equal(f.scripts[0].isConnected, true);
  assert.equal(f.observer.disconnected, true);
  assert.deepEqual(f.calls, ['retained']);
  assert.equal(f.timers.size, 0);
  lateLoad(); lateError();
  retained.dismiss();
  assert.deepEqual(f.calls, ['retained']);
  assert.deepEqual(f.dismissed, ['retained']);
  bridge.show('after');
  assert.deepEqual(f.calls, ['retained', 'after']);
  assert.equal(f.styles.length, 1);
});

test('a removed loader-owned feedback runtime cannot initialize from a late download', () => {
  const f = fixture(); f.window.NewPressFeedback.show('first'); f.styles[0].onload();
  const stale = f.scripts[0]; stale.remove(); f.runRuntime(stale);
  assert.notEqual(f.window.NewPressFeedback.ready, true);
});

test('feedback retries use distinct same-origin assets and preserve version queries', () => {
  const f = fixture({ src: 'https://newpress.test/core-assets/test/js/newpress-feedback-loader.js?v=release%2B1#asset' });
  f.window.NewPressFeedback.show('first');
  assert.equal(new URL(f.styles[0].href).searchParams.has('_np_feedback_retry'), false);
  f.expire(); f.window.NewPressFeedback.show('second');
  const style = new URL(f.styles[1].href), script = new URL(f.scripts[1].src);
  for (const url of [style, script]) {
    assert.equal(url.origin, 'https://newpress.test');
    assert.equal(url.searchParams.get('v'), 'release+1');
    assert.equal(url.searchParams.get('_np_feedback_retry'), '1');
    assert.equal(url.hash, '#asset');
  }
  assert.equal(style.pathname, '/core-assets/test/css/newpress-feedback.css');
  assert.equal(script.pathname, '/core-assets/test/js/newpress-feedback.js');
  f.expire(); f.window.NewPressFeedback.show('third');
  assert.equal(new URL(f.styles[2].href).searchParams.get('_np_feedback_retry'), '2');
});
