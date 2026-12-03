const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');

const {loadModules} = require('./helpers/typescript.cjs');
const flush = () => new Promise(resolve => setImmediate(resolve));

function fixture({ statusMarkup = true } = {}) {
  let document;
  class Element {
    constructor(tag = 'button', control = false) {
      this.tag = tag; this.control = control; this.listeners = new Map();
      this.attributes = new Map(); this.children = []; this.hidden = false; this.isConnected = true;
      this.acceptedClicks = 0;
    }
    addEventListener(type, fn) { this.listeners.set(type, [...(this.listeners.get(type) || []), fn]); }
    emit(type, extra = {}) {
      const event = { target: this, preventDefault() { this.defaultPrevented = true; }, stopImmediatePropagation() { this.stopped = true; }, ...extra };
      for (const handler of document.listeners.get(type) || []) { handler(event); if (event.stopped) return event; }
      for (const handler of this.listeners.get(type) || []) handler(event);
      return event;
    }
    click(extra) { if (!this.emit('click', extra).stopped) this.acceptedClicks++; }
    closest() { return this.control ? this : null; }
    matches(tag) { return this.tag === tag; }
    append(...children) { this.children.push(...children); }
    insertBefore(child) { this.children.push(child); }
    contains(target) { return target === this || this.children.some(child => child.contains(target)); }
    setAttribute(name, value) { this.attributes.set(name, value); }
    removeAttribute(name) { this.attributes.delete(name); }
    hasAttribute(name) { return this.attributes.has(name); }
    focus() { document.activeElement = this; this.emit('focusin'); }
    remove() { this.isConnected = false; }
  }
  document = new Element('document');
  document.body = new Element('body'); document.head = new Element('head');
  document.currentScript = { src: 'https://example.test/theme-assets/js/chunnel-home.js?v=0.22.5' };
  document.createElement = tag => new Element(tag);
  const status = new Element('div'); status.hidden = true;
  const message = new Element('span'), retry = new Element('button'), dismiss = new Element('button');
  message.setAttribute('role', 'status'); retry.type = dismiss.type = 'button';
  status.append(message, retry, dismiss);
  document.querySelector = selector => selector === '[data-home-feature-status]' && statusMarkup ? status : null;
  const window = new Element('window');
  const timers = new Map(); let clock = 0;
  const [loader, features] = loadModules(['frontend/themes/chunnel/home-loader.ts','frontend/themes/chunnel/home-features-loader.ts'], { document, window, Element, Node: Element, URL, console,
    setTimeout: (fn, delay) => { timers.set(++clock, { fn, delay }); return clock; },
    clearTimeout: id => timers.delete(id),
  });
  const entry = new URL(document.currentScript.src), load = loader.createHomeLoader(entry);
  features.initHomeFeatures(entry.pathname.includes('-glass'), load);
  return { document, window, timers, status, load, retry: status.children[1], dismiss: status.children[2],
    button: (tag) => new Element(tag || 'button', true),
    get scripts() { return document.head.children.filter(node => node.tag === 'script'); },
    get styles() { return document.head.children.filter(node => node.tag === 'link'); },
    finish: () => { for (const node of document.head.children) {
      if (node.src?.includes('chunnel-cookie-settings.js')) window.ChunnelCookieSettings = { ready: true };
      if (node.src?.includes('chunnel-home-features.js')) window.ChunnelHomeFeaturesReady = true;
      if (node.isConnected) node.onload?.();
    } },
  };
}

test('missing custom homepage status markup leaves native controls untouched', () => {
  const f = fixture({statusMarkup: false}), button = f.button('a');
  button.click();
  assert.equal(button.acceptedClicks, 1);
  assert.equal(f.scripts.length, 0);
  assert.equal(f.timers.size, 0);
});

test('homepage does not fetch enhancement scripts before explicit use', () => {
  const f = fixture();
  assert.equal(f.scripts.length, 0);
  assert.equal(f.status.hidden, true);
  assert.equal(f.timers.size, 0);
});

test('a connected account runtime ready before its load callback settles at the existing deadline', async () => {
  const f = fixture(); let completed = 0, failed = 0;
  const ready = () => f.window.ChunnelHomeSession;
  const task = f.load('chunnel-home-account.js', ready).then(() => completed++, () => failed++);
  const script = f.scripts[0], lateLoad = script.onload, lateError = script.onerror;
  f.window.ChunnelHomeSession = () => {};
  const timer = [...f.timers.values()][0];
  assert.equal(timer.delay, 15000); timer.fn();
  await task;
  assert.equal(completed, 1); assert.equal(failed, 0);
  assert.equal(script.isConnected, true); assert.equal(f.timers.size, 0);
  lateLoad(); lateError(); timer.fn();
  await f.load('chunnel-home-account.js', ready);
  assert.equal(completed, 1); assert.equal(failed, 0); assert.equal(f.scripts.length, 1);
  assert.equal(script.isConnected, true);
});

test('a completed stylesheet ignores retained load, error and deadline callbacks', async () => {
  const f = fixture();
  const task = f.load('cookie-dialog.css');
  const style = f.styles[0], lateLoad = style.onload, lateError = style.onerror;
  const timer = [...f.timers.values()][0];
  lateLoad(); await task;
  lateError(); timer.fn(); lateLoad();
  assert.equal(style.isConnected, true);
  await f.load('cookie-dialog.css');
  assert.equal(f.styles.length, 1); assert.equal(f.timers.size, 0);
});

test('an unconfirmed stylesheet still fails at the deadline and retries independently', async () => {
  const f = fixture(); let failed = 0;
  const task = f.load('cookie-dialog.css').catch(() => failed++);
  const style = f.styles[0], lateLoad = style.onload;
  [...f.timers.values()][0].fn(); await task;
  assert.equal(failed, 1); assert.equal(style.isConnected, false);
  const retry = f.load('cookie-dialog.css');
  lateLoad();
  assert.equal(f.styles[1].isConnected, true);
  assert.equal(new URL(f.styles[1].href).searchParams.get('_chunnel_retry'), '1');
  f.styles[1].onload(); await retry;
});

test('a detached runtime cannot turn a deadline into success through a global ready flag', async () => {
  const f = fixture(); let failed = 0;
  const task = f.load('chunnel-home-account.js', () => f.window.ChunnelHomeSession).catch(() => failed++);
  f.scripts[0].remove(); f.window.ChunnelHomeSession = () => {};
  [...f.timers.values()][0].fn(); await task;
  assert.equal(failed, 1); assert.equal(f.timers.size, 0);
});

for (const cookie of [false, true]) {
  test(`${cookie ? 'Cookie' : 'feature'} activation waits for CSS but consumes an initialized runtime at its deadline once`, async () => {
    const f = fixture(), button = f.button();
    if (cookie) button.setAttribute('data-cookie-open', '');
    button.click();
    const script = f.scripts[0], lateLoad = script.onload, lateError = script.onerror;
    f.styles[0].onload();
    if (cookie) f.window.ChunnelCookieSettings = { ready: true };
    else f.window.ChunnelHomeFeaturesReady = true;
    [...f.timers.values()][0].fn(); await flush();
    assert.equal(button.acceptedClicks, 1); assert.equal(f.status.hidden, true);
    assert.equal(script.isConnected, true); assert.equal(button.hasAttribute('aria-busy'), false);
    lateLoad(); lateError(); await flush();
    assert.equal(button.acceptedClicks, 1); assert.equal(f.styles[0].isConnected, true);
  });
}

test('an initialized runtime deadline cannot bypass a pending stylesheet', async () => {
  const f = fixture(), button = f.button(); button.click();
  f.window.ChunnelHomeFeaturesReady = true;
  [...f.timers.values()].at(-1).fn(); await flush();
  assert.equal(button.acceptedClicks, 0); assert.equal(button.hasAttribute('aria-busy'), true);
  f.styles[0].onload(); await flush();
  assert.equal(button.acceptedClicks, 1); assert.equal(f.status.hidden, true);
});

for (const cancel of ['Escape', 'pagehide']) {
  test(`${cancel} still retires a click when runtime readiness is consumed at the deadline`, async () => {
    const f = fixture(), button = f.button(); button.click();
    f.styles[0].onload(); f.window.ChunnelHomeFeaturesReady = true;
    if (cancel === 'Escape') button.emit('keydown', { key: 'Escape' });
    else f.window.emit('pagehide');
    [...f.timers.values()][0].fn(); await flush();
    assert.equal(button.acceptedClicks, 0); assert.equal(f.status.hidden, true);
    assert.equal(button.hasAttribute('aria-busy'), false);
    button.click(); assert.equal(button.acceptedClicks, 1);
    assert.equal(f.scripts.length, 1);
  });
}

test('Cookie settings wait for CSS and their controller without initializing community features', async () => {
  const f = fixture(), button = f.button(); button.setAttribute('data-cookie-open', '');
  button.click(); button.click();
  assert.equal(f.styles.length, 1);
  assert.match(f.styles[0].href, /\/cookie-dialog\.css\?v=0\.22\.5$/);
  assert.equal(f.scripts.length, 1); assert.equal(button.acceptedClicks, 0);
  assert.match(f.scripts[0].src, /chunnel-cookie-settings\.js/);
  f.styles[0].onload(); await flush();
  assert.equal(button.acceptedClicks, 0, 'settings wait for their controller');
  f.finish(); await flush();
  assert.equal(button.acceptedClicks, 1); assert.equal(f.status.hidden, true);
  assert.equal(f.window.ChunnelHomeFeaturesReady, undefined);
  button.click(); assert.equal(button.acceptedClicks, 2);
  const login = f.button(); login.click(); assert.equal(f.scripts.length, 2);
  f.finish(); await flush(); assert.equal(login.acceptedClicks, 1);
});

for (const cookie of [false, true]) for (const outcome of ['success', 'failure']) {
  test(`${cookie ? 'Cookie' : 'feature'} control removed during ${outcome} clears pending feedback`, async () => {
    const f = fixture(), button = f.button();
    if (cookie) button.setAttribute('data-cookie-open', '');
    button.click(); button.remove();
    if (outcome === 'success') f.finish();
    else f.styles[0].onerror();
    await flush();
    assert.equal(button.acceptedClicks, 0);
    assert.equal(button.hasAttribute('aria-busy'), false);
    assert.equal(f.status.hidden, true);
  });
}

test('Cookie CSS timeout retries with a distinct URL and cannot reopen after Escape', async () => {
  const f = fixture(), button = f.button(); button.setAttribute('data-cookie-open', ''); button.focus(); button.click();
  const first = f.styles[0]; [...f.timers.values()][0].fn(); await flush();
  assert.equal(first.isConnected, false); assert.equal(f.retry.hidden, false);
  f.retry.click(); assert.notEqual(f.styles[1].href, first.href);
  assert.equal(new URL(f.styles[1].href).searchParams.get('_chunnel_retry'), '1');
  button.emit('keydown', { key: 'Escape' });
  f.finish(); await flush();
  assert.equal(button.acceptedClicks, 0); assert.equal(f.status.hidden, true);
  button.click(); await flush(); assert.equal(button.acceptedClicks, 1);
  assert.equal(f.styles.length, 2); assert.equal(f.scripts.length, 1);
});

test('saving or synchronizing consent cancels a pending Cookie settings activation', async () => {
  const f = fixture(), button = f.button(); button.setAttribute('data-cookie-open', ''); button.click();
  f.document.emit('newpress:cookie-consent'); f.finish(); await flush();
  assert.equal(button.acceptedClicks, 0); assert.equal(f.status.hidden, true);
  assert.equal(button.hasAttribute('aria-busy'), false);
});

for (const failure of ['network', 'timeout', 'initialization']) {
  test(`Cookie controller ${failure} releases the script and retries without reloading CSS`, async () => {
    const f = fixture(), button = f.button(); button.setAttribute('data-cookie-open', ''); button.click();
    f.styles[0].onload();
    if (failure === 'network') f.scripts[0].onerror();
    if (failure === 'timeout') [...f.timers.values()][0].fn();
    if (failure === 'initialization') f.scripts[0].onload();
    await flush();
    assert.equal(f.retry.hidden, false); assert.equal(button.acceptedClicks, 0);
    assert.equal(f.scripts[0].isConnected, false);
    f.retry.click();
    assert.equal(f.styles.length, 1); assert.equal(f.scripts.length, 2);
    assert.equal(new URL(f.scripts[1].src).searchParams.get('_chunnel_retry'), '1');
    f.finish(); await flush();
    assert.equal(button.acceptedClicks, 1); assert.equal(f.status.hidden, true);
    assert.equal(f.window.ChunnelHomeFeaturesReady, undefined);
  });
}

test('late Cookie CSS does not replace the most recent community dialog intent', async () => {
  const f = fixture(), cookie = f.button(), login = f.button(); cookie.setAttribute('data-cookie-open', '');
  cookie.click(); login.click();
  f.styles[0].onload(); await flush();
  assert.equal(cookie.acceptedClicks, 0); assert.equal(f.status.hidden, false);
  f.finish(); await flush(); assert.equal(login.acceptedClicks, 1);
});

test('rapid first clicks deduplicate the download and apply the action once', async () => {
  const f = fixture(), button = f.button();
  button.click(); button.click(); button.click();
  assert.equal(f.scripts.length, 1);
  assert.equal(f.scripts[0].src, 'https://example.test/theme-assets/js/chunnel-home-features.js?v=0.22.5');
  assert.equal(f.status.hidden, false);
  assert.equal(button.hasAttribute('aria-busy'), true);
  f.finish(); await flush();
  assert.equal(button.acceptedClicks, 1);
  assert.equal(button.hasAttribute('aria-busy'), false);
  assert.equal(f.status.hidden, true);
  assert.equal(f.timers.size, 0);
  button.click(); assert.equal(button.acceptedClicks, 2);
});

test('latest explicit action wins while a shared script is loading', async () => {
  const f = fixture(), first = f.button(), last = f.button();
  first.click(); last.click();
  assert.equal(f.scripts.length, 1);
  f.finish(); await flush();
  assert.equal(first.acceptedClicks, 0); assert.equal(last.acceptedClicks, 1);
});

test('cancelling and retrying the same control cannot replay an earlier intent', async () => {
  const f = fixture(), button = f.button();
  button.click(); f.dismiss.click(); button.click();
  f.finish(); await flush();
  assert.equal(button.acceptedClicks, 1);
});

test('Escape cancels the pending action and restores launcher focus', async () => {
  const f = fixture(), button = f.button();
  button.click(); button.emit('keydown', { key: 'Escape' });
  assert.equal(f.document.activeElement, button);
  f.finish(); await flush();
  assert.equal(button.acceptedClicks, 0);
  assert.equal(f.status.hidden, true);
});

test('leaving the page suppresses a late activation', async () => {
  const f = fixture(), button = f.button();
  button.click(); for (const fn of f.window.listeners.get('pagehide')) fn();
  f.finish(); await flush(); assert.equal(button.acceptedClicks, 0);
});

test('moving keyboard focus to another control cancels a pending activation', async () => {
  const f = fixture(), first = f.button(), next = f.button();
  first.focus(); first.click(); next.focus();
  f.finish(); await flush();
  assert.equal(first.acceptedClicks, 0);
  assert.equal(f.document.activeElement, next);
});

for (const failure of ['network', 'timeout', 'initialization']) {
  test(`${failure} failure exposes retry and releases the failed script`, async () => {
    const f = fixture(), button = f.button(); button.click();
    if (failure === 'network') f.scripts[0].onerror();
    if (failure === 'timeout') [...f.timers.values()].filter(timer => timer.delay === 15000).at(-1).fn();
    if (failure === 'initialization') f.scripts[0].onload();
    await flush();
    assert.equal(f.scripts[0].isConnected, false);
    assert.equal(f.retry.hidden, false);
    assert.equal(button.hasAttribute('aria-busy'), false);
    f.retry.click(); assert.equal(f.scripts.length, 2);
    f.finish(); await flush(); assert.equal(button.acceptedClicks, 1);
  });
}

test('modified native links keep browser navigation and do not load scripts', () => {
  const f = fixture(), link = f.button('a');
  link.click({ ctrlKey: true });
  assert.equal(link.acceptedClicks, 1); assert.equal(f.scripts.length, 0);
});

test('an enhancement waits for its stylesheet before replaying the first click', async () => {
  const f = fixture(), button = f.button(); button.click();
  assert.equal(f.styles.length, 1);
  assert.equal(f.styles[0].href, 'https://example.test/theme-assets/css/chunnel-home-overlays.css?v=0.22.5');
  f.window.ChunnelHomeFeaturesReady = true; f.scripts[0].onload(); await flush();
  assert.equal(button.acceptedClicks, 0);
  assert.equal(button.hasAttribute('aria-busy'), true);
  f.styles[0].onload(); await flush();
  assert.equal(button.acceptedClicks, 1);
  assert.equal(f.styles[0].isConnected, true);
});

test('failed overlay CSS retries without downloading initialized feature scripts again', async () => {
  const f = fixture(), button = f.button(); button.click();
  f.window.ChunnelHomeFeaturesReady = true; f.scripts[0].onload();
  f.styles[0].onerror(); await flush();
  assert.equal(button.acceptedClicks, 0);
  assert.equal(f.retry.hidden, false);
  f.retry.click();
  assert.equal(f.styles.length, 2);
  assert.equal(f.scripts.length, 1);
  f.styles[1].onload(); await flush();
  assert.equal(button.acceptedClicks, 1);
});
