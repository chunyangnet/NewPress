const test = require('node:test');
const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const http = require('node:http');
const { chromium } = require('playwright');
const { compile } = require('./helpers/typescript.cjs');

const generated = process.env.NEWPRESS_FRONTEND_VARIANT === 'generated';
const script = (source, output) => generated ? readFileSync(output, 'utf8') : compile(source);
const navigation = script('frontend/shared/list-navigation.ts', 'internal/coreui/assets/js/chunnel-list-navigation.js');
const scroll = script('frontend/shared/scroll.ts', 'internal/coreui/assets/js/chunnel-scroll.js');
const sorts = { alpha: 'published', beta: 'updated', gamma: 'title' };
const paths = {
  categories: name => '/categories/' + name + '/?sort=' + sorts[name],
  tags: name => '/tags/' + name + '/?sort=' + sorts[name],
  author: name => '/authors/writer/?sort=' + sorts[name],
  series: name => '/series/?q=' + name,
};

async function fixture(t, browser, kind) {
  const context = await browser.newContext();
  t.after(() => context.close());
  const path = paths[kind];
  const regionKind = ['categories', 'tags'].includes(kind) ? 'archive' : kind;
  const requests = [], held = [];
  const hold = new Set();
  const markup = name => '<!doctype html><title>' + name + '</title><link rel="canonical" href="' + path(name) + '">' +
    '<header id="shell">Shell</header><main data-list-page="' + regionKind + '"><h1>' + name + '</h1>' +
    '<input type="search" name="draft" value="' + name + '"><select name="sort"><option value="' + sorts[name] + '">' + name + '</option></select>' +
    '<a id="beta" href="' + path('beta') + '">Beta</a><a id="gamma" href="' + path('gamma') + '">Gamma</a>' +
    '<span id="anchor">Anchor</span></main><a id="away" href="/outside/">Outside</a>' +
    '<script>window.instance=Math.random();window.lifecycle=[];for(const type of ["pagehide","pageshow"])' +
    'addEventListener(type,e=>lifecycle.push({type,persisted:e.persisted}));</script>' +
    '<script src="/scroll.js"></script><script src="/navigation.js"></script>';
  const server = http.createServer((req, res) => {
    const read = req.headers['sec-fetch-dest'] === 'empty';
    requests.push({ path: req.url, read });
    if (req.url === '/navigation.js' || req.url === '/scroll.js') {
      res.writeHead(200, { 'Content-Type': 'text/javascript' });
      return res.end(req.url === '/scroll.js' ? scroll : navigation);
    }
    const url = new URL(req.url, 'http://localhost');
    const name = ['alpha', 'beta', 'gamma'].find(name => path(name) === req.url) || 'alpha';
    if (read && hold.has(name)) { held.push({ name, res }); return; }
    res.writeHead(200, { 'Content-Type': 'text/html', 'Cache-Control': 'no-cache' });
    res.end(url.pathname === '/outside/' ? '<!doctype html><title>Outside</title><h1>Outside</h1>' : markup(name));
  });
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(async () => { server.closeAllConnections(); await new Promise(resolve => server.close(resolve)); });
  const origin = 'http://127.0.0.1:' + server.address().port;
  const page = await context.newPage(); page.setDefaultTimeout(8000);
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  await page.goto(origin + path('alpha'));
  await page.evaluate(() => history.replaceState({ unrelated: 'keep' }, ''));
  const instance = await page.evaluate(() => window.instance);
  const shown = name => page.waitForFunction(name => document.title === name && !document.querySelector('main').hasAttribute('aria-busy'), name);
  const busy = () => page.waitForFunction(() => document.querySelector('main').hasAttribute('aria-busy'));
  async function snapshot() {
    return page.evaluate(() => ({ path: location.pathname + location.search + location.hash, title: document.title,
      heading: document.querySelector('h1').textContent, draft: document.querySelector('input').value,
      sort: document.querySelector('select').value, canonical: (() => { const url = new URL(document.querySelector('link[rel=canonical]').href); return url.pathname + url.search; })(),
      busy: document.querySelector('main').hasAttribute('aria-busy'), error: !!document.querySelector('[data-navigation-error]'),
      state: history.state.unrelated, restoration: history.scrollRestoration, instance: window.instance, lifecycle: window.lifecycle }));
  }
  function consistent(value, name, hash = '') {
    assert.equal(value.path, path(name) + hash, JSON.stringify(value));
    for (const key of ['title', 'heading', 'draft']) assert.equal(value[key], name, key);
    assert.equal(value.sort, sorts[name]);
    assert.equal(value.canonical, path(name));
    assert.equal(value.busy, false); assert.equal(value.error, false);
    assert.equal(value.state, 'keep'); assert.equal(value.restoration, 'auto');
    assert.equal(value.instance, instance, 'the same document must be restored');
    assert.deepEqual(errors, []);
  }
  const release = () => { for (const { name, res } of held.splice(0)) { res.writeHead(200, {'Content-Type':'text/html'}); res.end(markup(name)); } };
  return { page, context, path, hold, held, requests, shown, busy, snapshot, consistent, release, markup };
}

test('public lists keep rendered state coherent through real Chromium BFCache restores', async t => {
  // Playwright disables BFCache by default. Use full Chromium (new headless),
  // native HTTP, and real navigation; synthetic PageTransitionEvents do not prove caching.
  const browser = await chromium.launch({ channel: 'chromium', ignoreDefaultArgs: ['--disable-back-forward-cache'] });
  t.after(() => browser.close());
  const cases = [
    ...['categories', 'tags', 'series', 'author'].map(kind => ({ kind, pending: 'back' })),
    { kind: 'series', pending: 'forward' }, { kind: 'author', pending: 'forward' },
    { kind: 'categories', pending: 'replacement' }, { kind: 'categories', pending: 'push' },
    { kind: 'categories', pending: 'idle' }, { kind: 'categories', pending: 'idle-hash' },
    { kind: 'categories', pending: 'push-hash' },
  ];
  for (const scenario of cases) await t.test(scenario.kind + ' ' + scenario.pending, async t => {
    const f = await fixture(t, browser, scenario.kind);
    await f.page.locator('#beta').click(); await f.shown('beta');
    let retained = 'beta', hash = '';
    if (scenario.pending === 'forward') {
      await f.page.goBack(); await f.shown('alpha');
      retained = 'alpha'; f.hold.add('beta'); await f.page.goForward(); await f.busy();
    } else if (['back', 'replacement'].includes(scenario.pending)) {
      f.hold.add('alpha'); await f.page.goBack(); await f.busy();
      if (scenario.pending === 'replacement') {
        f.hold.add('gamma');
        const requested = f.page.waitForRequest(request => request.url().endsWith(f.path('gamma')));
        await f.page.locator('#gamma').click(); await requested;
      }
    } else if (['push', 'push-hash'].includes(scenario.pending)) {
      if (scenario.pending === 'push-hash') {
        hash = '#anchor'; await f.page.evaluate(() => history.pushState({ ...history.state }, '', '#anchor'));
      }
      f.hold.add('gamma'); await f.page.locator('#gamma').click(); await f.busy();
    } else if (scenario.pending === 'idle-hash') {
      hash = '#anchor'; await f.page.evaluate(() => { history.pushState({ ...history.state }, '', '#anchor'); });
    }
    await f.page.locator('#away').click(); await f.page.waitForURL('**/outside/');
    await f.page.goBack({ waitUntil: 'commit' });
    await f.page.waitForFunction(() => window.lifecycle?.some(event => event.type === 'pageshow' && event.persisted));
    const restored = await f.snapshot();
    assert.ok(restored.lifecycle.some(event => event.type === 'pagehide' && event.persisted));
    f.consistent(restored, retained, hash);
    // A second cache round trip must retain the recovered location as well.
    await f.page.locator('#away').click(); await f.page.waitForURL('**/outside/');
    await f.page.goBack({ waitUntil: 'commit' });
    await f.page.waitForFunction(() => window.lifecycle.filter(event => event.type === 'pageshow' && event.persisted).length === 2);
    f.consistent(await f.snapshot(), retained, hash);
    f.hold.clear(); f.release();
    await f.page.locator('#gamma').click(); await f.shown('gamma');
    f.consistent(await f.snapshot(), 'gamma');
  });
});

test('public-list lifecycle fallback retires late responses even if outgoing history is inactive', async t => {
  const browser = await chromium.launch(); t.after(() => browser.close());
  for (const rejectOutgoingHistory of [false, true]) await t.test('history unavailable: ' + rejectOutgoingHistory, async t => {
    const f = await fixture(t, browser, 'categories');
    await f.page.locator('#beta').click(); await f.shown('beta');
    await f.page.evaluate(() => {
      window.pendingReads = [];
      // Deliberately ignore AbortSignal to exercise the late-result guard.
      window.fetch = (url, options) => new Promise(resolve => window.pendingReads.push({ url, options, resolve }));
    });
    await f.page.goBack(); await f.busy();
    await f.page.evaluate(reject => {
      const replace = history.replaceState.bind(history);
      history.replaceState = function(state, unused, url) {
        if (reject && url) throw new DOMException('Document is not fully active', 'SecurityError');
        return replace(state, unused, url);
      };
      // Only handler/fallback coverage; the preceding test proves real BFCache.
      dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true }));
      history.replaceState = replace;
      dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }));
    }, rejectOutgoingHistory);
    f.consistent(await f.snapshot(), 'beta');
    await f.page.locator('#gamma').click(); await f.busy();
    await f.page.evaluate(async () => {
      const stale = window.pendingReads[0];
      if (!stale.options.signal.aborted) throw new Error('old read was not aborted');
      stale.resolve(new Response('<!doctype html><title>alpha</title><main data-list-page="archive"><h1>alpha</h1></main>', {headers:{'Content-Type':'text/html'}}));
      await new Promise(resolve => setTimeout(resolve, 0));
    });
    assert.equal(await f.page.title(), 'beta');
    assert.equal((await f.snapshot()).busy, true);
    await f.page.evaluate(markup => window.pendingReads[1].resolve(new Response(markup, {headers:{'Content-Type':'text/html'}})), f.markup('gamma'));
    await f.shown('gamma'); f.consistent(await f.snapshot(), 'gamma');
  });
});
