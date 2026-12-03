const nodeTest = require('node:test');
const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const vm = require('node:vm');
const { compile } = require('./helpers/typescript.cjs');
for (const entry of ['TypeScript', 'generated']) {
const test = (name, fn) => nodeTest(entry + ': ' + name, fn);
const source = entry === 'TypeScript' ? compile('frontend/shared/cookie-consent.ts') : readFileSync(join(__dirname, '../../themes/chunnel/assets/js/cookie-consent.js'), 'utf8');
const homeSource = compile('frontend/themes/chunnel/home-consent.ts');
const settingsSource = entry === 'TypeScript' ? compile('frontend/themes/chunnel/home-cookie-settings-entry.ts') : readFileSync(join(__dirname, '../../themes/chunnel/assets/js/chunnel-cookie-settings.js'), 'utf8');
const loader = readFileSync(join(__dirname, '../../internal/httpserver/assets/site-integrations.js'), 'utf8');
const key = 'newpress_cookie_consent_v1';
const saved = (analytics, overrides = {}) => JSON.stringify({ version: 1, necessary: true, analytics, savedAt: new Date().toISOString(), ...overrides });

function fixture({ stored = null, cookies = {}, blockStorage = false, blockCookies = false, readyState = 'interactive', deferAnalytics = false, deferredSettings = false, observeLayout = false } = {}) {
  class Element {}
  let layoutReads = 0, resize;
  const observed = [], properties = new Map();
  const nodes = new Map();
  const node = name => {
    if (!nodes.has(name)) nodes.set(name, Object.assign(new Element(), {
      hidden: true, checked: false, open: false, listeners: {}, attributes: new Map(),
      setAttribute(name, value) { this.attributes.set(name, value); },
      removeAttribute(name) { this.attributes.delete(name); },
      hasAttribute(name) { return this.attributes.has(name); },
      addEventListener(type, callback) { (this.listeners[type] ??= []).push(callback); },
      emit(type, event = {}) { for (const callback of this.listeners[type] ?? []) callback({ currentTarget: this, ...event }); },
      querySelector: node, querySelectorAll: name => [node(name)],
      getBoundingClientRect: () => { layoutReads++; return { height: 80, top: 600 }; }, getClientRects: () => [{}],
      showModal() { this.open = true; }, close() { this.open = false; this.emit('close'); },
      focus() { this.focused = true; },
    }));
    return nodes.get(name);
  };
  const values = new Map(stored === null ? [] : [[key, stored]]);
  const jar = new Map(Object.entries(cookies));
  const deletions = [];
  const scripts = [];
  const classes = new Set();
  const document = Object.assign(node('document'), {
    hidden: false, readyState,
    querySelector: name => document.readyState === 'loading' ? null : node(name),
    querySelectorAll: name => document.readyState === 'loading' ? [] : [node(name)],
    currentScript: { dataset: { consentRequired: 'true', siteIntegrations: JSON.stringify({ enabled: true, clarity_id: 'test' }) } },
    documentElement: { classList: { add: value => classes.add(value), remove: value => classes.delete(value) }, style: { setProperty(name, value) { properties.set(name, value); } } },
    dispatchEvent(event) { this.emit(event.type, event); },
    createElement: () => ({ setAttribute() {} }),
    head: { appendChild: script => scripts.push(script) },
  });
  Object.defineProperty(document, 'cookie', {
    get() { return [...jar].map(([name, value]) => `${name}=${value}`).join('; '); },
    set(value) {
      if (blockCookies) return;
      const [pair] = value.split(';');
      const [name, ...data] = pair.split('=');
      if (value.includes('Max-Age=0')) { jar.delete(name); deletions.push(value); }
      else jar.set(name, data.join('='));
    },
  });
  let reloads = 0;
  const window = Object.assign(node('window'), { innerHeight: 800, location: {
    hostname: 'www.example.test', pathname: '/articles/demo/', protocol: 'https:', reload() { reloads++; },
  } });
  const localStorage = {
    getItem(name) { if (blockStorage) throw Error('blocked'); return values.get(name) ?? null; },
    setItem(name, value) { if (blockStorage) throw Error('blocked'); values.set(name, value); },
    removeItem(name) { if (blockStorage) throw Error('blocked'); values.delete(name); },
  };
  let now = Date.now();
  const context = vm.createContext({ document, window, localStorage, Date: class extends Date { static now() { return now; } }, HTMLElement: Element, CustomEvent: class { constructor(type, options) { this.type = type; Object.assign(this, options); } },
    ...(observeLayout ? { ResizeObserver: class { constructor(callback) { resize = callback; } observe(element) { observed.push(element); } } } : {}),
  });
  vm.runInContext(deferredSettings ? homeSource : source, context);
  const runAnalytics = () => vm.runInContext(loader, context);
  if (!deferAnalytics) runAnalytics();
  return { node, window, document, jar, values, scripts, deletions, classes, runAnalytics,
    properties, observed, layoutReads: () => layoutReads, renderLayout: () => resize(),
    advance: milliseconds => { now += milliseconds; },
    runConsent: () => vm.runInContext(deferredSettings ? homeSource : source, context),
    loadSettings: () => vm.runInContext(settingsSource, context),
    ready() { document.readyState = 'interactive'; document.emit('DOMContentLoaded'); },
    reloads: () => reloads, click: name => node(`[data-cookie-${name}]`).emit('click') };
}

test('observed consent layout avoids synchronous reads and paints the latest choice', () => {
  for (const action of ['accept', 'reject']) {
    const f = fixture({ observeLayout: true, deferAnalytics: true });
    assert.equal(f.node('[data-cookie-consent]').hidden, false);
    assert.equal(f.layoutReads(), 0, 'DOM readiness should not force an immediate layout');
    assert.equal(f.node('[data-cookie-consent]').hasAttribute('data-cookie-measuring'), true);
    assert.deepEqual(f.observed, [f.node('[data-cookie-consent]'), f.node('.mobile-bottom-nav')]);
    f.renderLayout();
    assert.equal(f.node('[data-cookie-consent]').hasAttribute('data-cookie-measuring'), false);
    assert.equal(f.properties.get('--cookie-consent-height'), '80px');
    assert.equal(f.properties.get('--cookie-nav-offset'), '210px');
    assert.equal(f.node('[data-cookie-space]').hidden, false);
    const reads = f.layoutReads();
    f.click(action);
    assert.equal(f.node('[data-cookie-consent]').hidden, true);
    assert.equal(JSON.parse(f.values.get(key)).analytics, action === 'accept');
    assert.equal(f.window.NewPressCookieConsent.allowsAnalytics(), action === 'accept');
    assert.equal(f.layoutReads(), reads, 'choice updates should wait for observed geometry');
    f.renderLayout();
    assert.equal(f.properties.get('--cookie-consent-height'), '0px');
    assert.equal(f.node('[data-cookie-space]').hidden, true);
  }
});

test('a choice before the first resize observation never reserves obsolete banner space', () => {
  const f = fixture({ observeLayout: true, deferAnalytics: true });
  f.click('reject');
  assert.equal(f.layoutReads(), 0);
  f.renderLayout();
  assert.equal(f.properties.get('--cookie-consent-height'), '0px');
  assert.equal(f.node('[data-cookie-space]').hidden, true);
});

test('consent layout without ResizeObserver keeps the synchronous fallback', () => {
  const f = fixture({ deferAnalytics: true });
  assert.ok(f.layoutReads() > 0);
  assert.equal(f.properties.get('--cookie-consent-height'), '80px');
  assert.equal(f.node('[data-cookie-space]').hidden, false);
  f.click('reject');
  assert.equal(f.properties.get('--cookie-consent-height'), '0px');
  assert.equal(f.node('[data-cookie-space]').hidden, true);
});

test('head execution exposes saved consent before DOM controls exist', () => {
  for (const allowed of [false, true]) {
    const f = fixture({ stored: saved(allowed), readyState: 'loading' });
    assert.equal(f.window.NewPressCookieConsent?.allowsAnalytics(), allowed);
    assert.equal(f.scripts.length, Number(allowed), 'deferred analytics can read the early API');
    assert.equal(f.node('[data-cookie-accept]').listeners.click, undefined);
    f.runConsent();
    f.ready();
    assert.equal(f.node('[data-cookie-consent]').hidden, true);
    assert.equal(f.node('[data-cookie-accept]').listeners.click.length, 1);
    assert.equal(f.scripts.length, Number(allowed), 'DOM initialization must not start analytics twice');
  }
});

test('consent changes during parsing are visible before deferred analytics starts', () => {
  const f = fixture({ stored: saved(true), readyState: 'loading', deferAnalytics: true });
  f.values.set(key, saved(false));
  f.runAnalytics();
  assert.equal(f.scripts.length, 0);
  f.ready();
  assert.equal(f.node('[data-cookie-analytics]').checked, false);
});

test('DOM initialization reconciles choices changed after deferred analytics reads them', () => {
  for (const initiallyAllowed of [false, true]) {
    const f = fixture({ stored: saved(initiallyAllowed), readyState: 'loading' });
    f.values.set(key, saved(!initiallyAllowed));
    f.ready();
    assert.equal(f.window.NewPressCookieConsent.allowsAnalytics(), !initiallyAllowed);
    assert.equal(f.reloads(), Number(initiallyAllowed), 'a newly revoked running tracker is removed by reload');
    assert.equal(f.scripts.length, 1, 'newly granted consent starts the waiting analytics loader');
  }
});

test('first-visit acceptance and rejection are bound at DOM ready and execute immediately', () => {
  for (const action of ['accept', 'reject']) {
    const f = fixture({ readyState: 'loading' });
    f.ready();
    assert.equal(f.node('[data-cookie-consent]').hidden, false);
    f.click(action);
    assert.equal(JSON.parse(f.values.get(key)).analytics, action === 'accept');
    assert.equal(f.node('[data-cookie-consent]').hidden, true);
    assert.equal(f.scripts.length, Number(action === 'accept'));
  }
});

test('first visit shows a compact opt-in prompt and loads no analytics', () => {
  const f = fixture();
  assert.equal(f.node('[data-cookie-consent]').hidden, false);
  assert.equal(f.node('[data-cookie-analytics]').checked, false);
  assert.equal(f.scripts.length, 0);
});

test('reject, accept and customize survive new page loads without asking again', () => {
  for (const [action, expected] of [['accept', true], ['reject', false], ['save', false]]) {
    const f = fixture();
    f.click(action);
    assert.equal(JSON.parse(f.values.get(key)).analytics, expected);
    assert.equal(f.node('[data-cookie-consent]').hidden, true);
    assert.equal(f.scripts.length, Number(expected));
    const next = fixture({ stored: f.values.get(key), cookies: Object.fromEntries(f.jar) });
    assert.equal(next.node('[data-cookie-consent]').hidden, true);
    assert.equal(next.scripts.length, Number(expected));
  }
});

test('missing fields, invalid JSON, future timestamps, and expired versions never grant consent', () => {
  for (const stored of ['oops', 'null', '[]', 'true', '123', '"consent"', '{"analytics":true}', saved(true, { version: 2 }), saved(true, { necessary: false }), saved('true'), saved(true, { savedAt: Date.now() }), saved(true, { savedAt: 'invalid' }), saved(true, { savedAt: '2099-01-01' }), saved(true, { savedAt: '2000-01-01' })]) {
    const f = fixture({ stored });
    assert.equal(f.scripts.length, 0, stored);
    assert.equal(f.node('[data-cookie-consent]').hidden, false, stored);
  }
});

test('a valid choice expires while the document remains open, including before DOM ready', () => {
  for (const readyState of ['loading', 'interactive']) {
    const f = fixture({ stored: saved(true), readyState });
    assert.equal(f.window.NewPressCookieConsent.allowsAnalytics(), true);
    f.advance(180 * 24 * 60 * 60 * 1000 + 1000);
    assert.equal(f.window.NewPressCookieConsent.allowsAnalytics(), false);
  }
});

test('dialog reflects saved choice, cancellation does not save, and closing restores focus', () => {
  const f = fixture({ stored: saved(true) });
  f.click('open');
  assert.equal(f.node('[data-cookie-dialog]').open, true);
  assert.equal(f.node('[data-cookie-analytics]').checked, true);
  assert.ok(f.classes.has('cookie-dialog-open'));
  f.node('[data-cookie-analytics]').checked = false;
  f.click('close');
  assert.equal(JSON.parse(f.values.get(key)).analytics, true);
  assert.equal(f.node('[data-cookie-open]').focused, true);
  assert.equal(f.classes.has('cookie-dialog-open'), false);
  f.click('open');
  f.node('[data-cookie-dialog]').emit('close');
  assert.equal(f.classes.has('cookie-dialog-open'), true, 'a queued close event must not unlock a reopened dialog');
});

test('revocation clears known analytics cookies across paths and domains, preserves session and reloads', () => {
  const f = fixture({ stored: saved(true), cookies: { _ga: 'id', _clck: 'id', Hm_lvt_abc: 'id', '_pk_id.1.abcd': 'id', session: 'keep', csrf: 'keep', appearance: 'dark' } });
  f.click('reject');
  assert.equal(f.reloads(), 1);
  assert.equal(f.jar.has('_ga'), false);
  assert.equal(f.jar.has('_clck'), false);
  assert.equal(f.jar.get('session'), 'keep');
  assert.equal(f.jar.get('csrf'), 'keep');
  assert.equal(f.jar.get('appearance'), 'dark');
  assert.ok(f.deletions.some(value => value.includes('Domain=example.test') && value.includes('Path=/articles/;')));
});

test('cookie fallback persists rejection when localStorage is blocked', () => {
  const f = fixture({ blockStorage: true, cookies: { [key]: encodeURIComponent(saved(true)) } });
  assert.equal(f.scripts.length, 1);
  f.click('reject');
  assert.equal(f.reloads(), 1);
  const next = fixture({ blockStorage: true, cookies: Object.fromEntries(f.jar) });
  assert.equal(next.scripts.length, 0);
  assert.equal(next.node('[data-cookie-consent]').hidden, true);
});

test('fully blocked storage keeps the choice in memory and defaults to no tracking on a fresh page', () => {
  const f = fixture({ blockStorage: true, blockCookies: true });
  f.click('accept');
  assert.equal(f.scripts.length, 1);
  f.document.emit('visibilitychange');
  assert.equal(f.node('[data-cookie-consent]').hidden, true);
  f.click('reject');
  assert.equal(f.reloads(), 1);
  assert.equal(fixture({ blockStorage: true, blockCookies: true }).scripts.length, 0);
});

test('the newer denial wins over stale consent and another tab revoking consent stops tracking', () => {
  const older = saved(true, { savedAt: new Date(Date.now() - 10000).toISOString() });
  const f = fixture({ stored: older, cookies: { [key]: encodeURIComponent(saved(false)) } });
  assert.equal(f.scripts.length, 0);
  const active = fixture({ stored: older });
  active.values.set(key, saved(false));
  active.window.emit('storage', { key });
  assert.equal(active.reloads(), 1);
  assert.equal(active.node('[data-cookie-analytics]').checked, false);
});

test('restoring a page from history rechecks consent before keeping analytics active', () => {
  const f = fixture({ stored: saved(true) });
  f.values.set(key, saved(false));
  f.window.emit('pageshow', { persisted: true });
  assert.equal(f.reloads(), 1);
});


test('homepage banner choices work while settings have never been loaded', () => {
  for (const action of ['accept', 'reject']) {
    const f = fixture({ deferredSettings: true });
    assert.equal(f.window.ChunnelCookieSettings.ready, undefined);
    assert.equal(f.node('[data-cookie-open]').hidden, false);
    assert.equal(f.node('[data-cookie-open]').listeners.click, undefined);
    f.click(action);
    assert.equal(JSON.parse(f.values.get(key)).analytics, action === 'accept');
    assert.equal(f.node('[data-cookie-consent]').hidden, true);
    assert.equal(f.window.ChunnelCookieSettings.ready, undefined);
  }
});

test('late settings use the current choice and mount once across repeated downloads', () => {
  const f = fixture({ stored: saved(true), deferredSettings: true });
  f.values.set(key, saved(false)); f.window.emit('storage', { key });
  f.loadSettings(); f.loadSettings();
  assert.equal(f.window.ChunnelCookieSettings.ready, true);
  assert.equal(f.node('[data-cookie-open]').listeners.click.length, 1);
  assert.equal(f.node('[data-cookie-save]').listeners.click.length, 1);
  assert.equal(f.node('[data-cookie-dialog]').open, false, 'downloading controls cannot open the dialog');
  f.click('open');
  assert.equal(f.node('[data-cookie-analytics]').checked, false);
  assert.equal(f.node('[data-cookie-state]').textContent, '已关闭');
  f.node('[data-cookie-analytics]').checked = true; f.click('save');
  assert.equal(JSON.parse(f.values.get(key)).analytics, true);
  assert.equal(f.node('[data-cookie-dialog]').open, false);
  assert.equal(f.node('[data-cookie-open]').focused, true);
});

test('open settings follow another tab and retain choice when cancelled', () => {
  const f = fixture({ stored: saved(false), deferredSettings: true });
  f.loadSettings(); f.click('open');
  f.values.set(key, saved(true)); f.window.emit('storage', { key });
  assert.equal(f.node('[data-cookie-analytics]').checked, true);
  assert.equal(f.node('[data-cookie-state]').textContent, '已开启');
  f.node('[data-cookie-analytics]').checked = false;
  f.node('[data-cookie-analytics]').emit('change');
  assert.equal(f.node('[data-cookie-state]').textContent, '已关闭');
  f.click('close');
  assert.equal(JSON.parse(f.values.get(key)).analytics, true);
  f.click('open');
  assert.equal(f.node('[data-cookie-analytics]').checked, true);
});

test('settings arriving before consent DOM setup can initialize on an explicit retry', () => {
  const f = fixture({ deferredSettings: true, readyState: 'loading' });
  f.loadSettings(); assert.equal(f.window.ChunnelCookieSettings, undefined);
  f.ready(); f.loadSettings();
  assert.equal(f.window.ChunnelCookieSettings.ready, true);
  assert.equal(f.node('[data-cookie-open]').listeners.click.length, 1);
});
}
