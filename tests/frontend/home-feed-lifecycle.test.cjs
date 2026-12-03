const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const http = require('node:http');
const { chromium } = require('playwright');
const { compile } = require('./helpers/typescript.cjs');

const baseline = process.env.NEWPRESS_HOME_FEED_BASELINE;
const variants = baseline ? { before: fs.readFileSync(baseline, 'utf8') } : {
  TypeScript: compile('frontend/themes/chunnel/home-feed.ts'),
  generated: fs.readFileSync('themes/chunnel/assets/js/chunnel-home-feed.js', 'utf8'),
};
const evidence = [];
const sorts = { alpha: 'published', beta: 'updated', gamma: 'title' };
const address = name => '/?sort=' + sorts[name];

async function fixture(t, browser, source) {
  const context = await browser.newContext();
  t.after(() => context.close());
  const hold = new Set(), held = [], errors = [], requests = [];
  const markup = name => `<!doctype html><title>${name}</title><header>Shared header</header>
    <main id="latest"><h2>${name}</h2><nav class="home-sort-links" aria-label="Sort">
    <a id="beta" href="${address('beta')}">Updated</a><a id="gamma" href="${address('gamma')}">Title</a></nav>
    <div class="home-feed"><article>${name} articles</article></div><span id="anchor">Anchor</span></main>
    <a id="away" href="/outside/">Outside</a><script>window.instance=Math.random();window.lifecycle=[];
    for(const type of ['pagehide','pageshow'])addEventListener(type,event=>lifecycle.push({type,persisted:event.persisted}));</script>
    <script src="/feed.js"></script>`;
  const server = http.createServer((req, res) => {
    if (req.headers['sec-fetch-dest'] === 'empty') requests.push(req.url);
    if (req.url === '/feed.js') { res.writeHead(200, { 'Content-Type': 'text/javascript' }); res.end(source); return; }
    const name = Object.keys(sorts).find(name => req.url === address(name)) || 'alpha';
    if (req.headers['sec-fetch-dest'] === 'empty' && hold.has(name)) { held.push({ name, res }); return; }
    res.writeHead(200, { 'Content-Type': 'text/html', 'Cache-Control': 'no-cache' });
    res.end(req.url === '/outside/' ? '<!doctype html><title>Outside</title><h1>Outside</h1>' : markup(name));
  });
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(async () => { server.closeAllConnections(); await new Promise(resolve => server.close(resolve)); });
  const origin = 'http://127.0.0.1:' + server.address().port;
  const page = await context.newPage(); page.setDefaultTimeout(8000);
  page.on('pageerror', error => errors.push(error.message));
  await page.goto(origin + address('alpha'));
  await page.evaluate(() => history.replaceState({ unrelated: 'keep' }, ''));
  const instance = await page.evaluate(() => window.instance);
  const busy = () => page.waitForFunction(() => document.querySelector('#latest').hasAttribute('aria-busy'));
  const shown = name => page.waitForFunction(name => document.title === name && !document.querySelector('#latest').hasAttribute('aria-busy'), name);
  const snapshot = () => page.evaluate(() => ({
    path: location.pathname + location.search + location.hash, title: document.title,
    heading: document.querySelector('h2').textContent, articles: document.querySelector('.home-feed').textContent,
    busy: document.querySelector('#latest').hasAttribute('aria-busy'), state: history.state.unrelated,
    restoration: history.scrollRestoration, instance: window.instance, lifecycle: window.lifecycle,
  }));
  const consistent = (result, name, hash = '') => {
    assert.equal(result.path, address(name) + hash);
    assert.equal(result.title, name); assert.equal(result.heading, name); assert.equal(result.articles, name + ' articles');
    assert.equal(result.busy, false); assert.equal(result.state, 'keep'); assert.equal(result.restoration, 'auto');
    assert.equal(result.instance, instance, 'restore the same document, not a replacement navigation');
    assert.deepEqual(errors, []);
  };
  const release = () => { for (const { name, res } of held.splice(0)) if (!res.destroyed) { res.writeHead(200, {'Content-Type':'text/html'}); res.end(markup(name)); } };
  return { page, hold, busy, shown, snapshot, consistent, release, markup, requests };
}

for (const [variant, source] of Object.entries(variants)) {
  test(`${variant}: a duplicate feed script preserves the active request and installs no extra history owner`, async t => {
    const browser = await chromium.launch(); t.after(() => browser.close());
    const f = await fixture(t, browser, source);
    f.hold.add('beta');
    await f.page.locator('#beta').click(); await f.busy();
    await f.page.addScriptTag({ content: source });
    assert.equal((await f.snapshot()).busy, true, 'an old late script cannot retire the active read');
    f.hold.clear(); f.release(); await f.shown('beta');
    await f.page.addScriptTag({ content: source });
    await f.page.goBack(); await f.shown('alpha');
    const settled = await f.snapshot();
    f.consistent(settled, 'alpha');
    await f.page.waitForLoadState('networkidle');
    assert.deepEqual(f.requests, [address('beta'), address('alpha')], 'one click and one Back need exactly two reads');
    await f.page.locator('#gamma').click(); await f.shown('gamma'); f.consistent(await f.snapshot(), 'gamma');
    evidence.push({ variant, duplicateRuntime: true, requests: f.requests, settled });
  });

  test(`${variant}: home feed restores coherent history through real Chromium BFCache`, async t => {
    // Native HTTP and a browser configured for BFCache; no synthetic lifecycle
    // event or request interception substitutes for a persisted restoration.
    const browser = await chromium.launch({ channel: 'chromium', ignoreDefaultArgs: ['--disable-back-forward-cache'] });
    t.after(() => browser.close());
    for (const pending of ['back', 'back-fragment', 'forward', 'replacement', 'push', 'idle', 'idle-hash', 'push-hash']) await t.test(pending, async t => {
      const f = await fixture(t, browser, source);
      if (pending === 'back-fragment') await f.page.locator('#beta').evaluate(link => { link.hash = 'anchor'; });
      await f.page.locator('#beta').click(); await f.shown('beta');
      let retained = 'beta', hash = pending === 'back-fragment' ? '#anchor' : '';
      if (pending === 'forward') {
        await f.page.goBack(); await f.shown('alpha'); retained = 'alpha';
        f.hold.add('beta'); await f.page.goForward(); await f.busy();
      } else if (['back', 'back-fragment', 'replacement'].includes(pending)) {
        f.hold.add('alpha'); await f.page.goBack(); await f.busy();
        if (pending === 'replacement') {
          f.hold.add('gamma');
          const requested = f.page.waitForRequest(request => request.url().endsWith(address('gamma')));
          await f.page.locator('#gamma').click(); await requested;
        }
      } else {
        if (pending.endsWith('-hash')) {
          hash = '#anchor'; await f.page.evaluate(() => history.pushState({ ...history.state }, '', '#anchor'));
        }
        if (pending.startsWith('push')) { f.hold.add('gamma'); await f.page.locator('#gamma').click(); await f.busy(); }
      }
      for (let visit = 1; visit <= 2; visit++) {
        await f.page.locator('#away').click(); await f.page.waitForURL('**/outside/');
        await f.page.goBack({ waitUntil: 'commit' });
        await f.page.waitForFunction(count => window.lifecycle?.filter(event => event.type === 'pageshow' && event.persisted).length === count, visit);
        const restored = await f.snapshot();
        evidence.push({ variant, pending, visit, restored });
        assert.ok(restored.lifecycle.some(event => event.type === 'pagehide' && event.persisted));
        f.consistent(restored, retained, hash);
      }
      f.hold.clear(); f.release();
      await f.page.locator('#gamma').click(); await f.shown('gamma'); f.consistent(await f.snapshot(), 'gamma');
    });
  });

  test(`${variant}: inactive outgoing history retries on restoration and rejects late feed responses`, async t => {
    const browser = await chromium.launch(); t.after(() => browser.close());
    const f = await fixture(t, browser, source);
    await f.page.locator('#beta').click(); await f.shown('beta');
    await f.page.evaluate(() => {
      window.pendingReads = [];
      window.fetch = (url, options) => new Promise(resolve => window.pendingReads.push({ url, options, resolve }));
    });
    await f.page.goBack(); await f.busy();
    await f.page.evaluate(() => {
      const replace = history.replaceState.bind(history);
      history.replaceState = (state, title, url) => { if (url) throw new DOMException('Inactive', 'SecurityError'); return replace(state, title, url); };
      dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true }));
      history.replaceState = replace;
      dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }));
    });
    const restored = await f.snapshot(); evidence.push({ variant, syntheticInactiveFallback: true, restored }); f.consistent(restored, 'beta');
    await f.page.locator('#gamma').click(); await f.busy();
    await f.page.evaluate(async markup => {
      const stale = window.pendingReads[0]; if (!stale.options.signal.aborted) throw Error('Not cancelled');
      stale.resolve(new Response(markup, { headers: { 'Content-Type': 'text/html' } }));
      await new Promise(resolve => setTimeout(resolve, 0));
    }, f.markup('alpha'));
    assert.equal(await f.page.title(), 'beta'); assert.equal((await f.snapshot()).busy, true);
    await f.page.evaluate(markup => window.pendingReads[1].resolve(new Response(markup, { headers: { 'Content-Type': 'text/html' } })), f.markup('gamma'));
    await f.shown('gamma'); f.consistent(await f.snapshot(), 'gamma');
  });
}

test.after(() => {
  const directory = process.env.NEWPRESS_HOME_FEED_LIFECYCLE_EVIDENCE_DIR;
  if (!directory) return;
  fs.mkdirSync(directory, { recursive: true });
  fs.writeFileSync(path.join(directory, 'home-feed-lifecycle.json'), JSON.stringify({ evidence }, null, 2) + '\n');
});
