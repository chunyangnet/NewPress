const test = require('node:test');
const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const browsers = require('playwright');
const { compile } = require('./helpers/typescript.cjs');
const generated = process.env.NEWPRESS_FRONTEND_VARIANT === 'generated';
const entries = [
  ['frontend/shared/scroll.ts', 'internal/coreui/assets/js/chunnel-scroll.js'],
  ['frontend/shared/chunnel.ts', 'internal/coreui/assets/js/chunnel.js'],
  ['frontend/shared/explore.ts', 'internal/coreui/assets/js/chunnel-explore.js'],
].map(([source, asset]) => generated ? readFileSync(asset, 'utf8') : compile(source));

function markup(query) {
  return `<!doctype html><title>Results ${query}</title>
<main data-discovery data-discovery-mode="results">
  <form action="/explore/" method="get" data-discovery-search>
    <input id="explore-query" type="search" name="q" value="${query}">
    <input type="hidden" name="view" value="grid" data-discovery-view>
    <button type="submit">Search</button>
  </form>
  <section data-discovery-results>
    <h2>Results ${query}</h2>
    <nav aria-label="View"><button type="button" data-view-toggle="list">List</button><button type="button" data-view-toggle="grid">Grid</button></nav>
    <div data-results-view="grid" data-result-query="${query}">Article ${query}</div>
    <a id="next-query" href="/explore/?q=beta">Show beta</a>
    <a id="other-query" href="/explore/?q=gamma">Show gamma</a>
    <span data-content-summary>Results ${query}</span>
  </section>
  <p data-discovery-status role="status"></p>
</main><input data-saved-query hidden><button data-saved-restore hidden>Restore</button>`;
}

async function fixture(t) {
  const browser = await browsers[process.env.NEWPRESS_PUBLIC_BROWSER_ENGINE || 'chromium'].launch();
  t.after(() => browser.close());
  const context = await browser.newContext();
  const page = await context.newPage();
  page.setDefaultTimeout(4000);
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  t.after(() => assert.deepEqual(errors, []));
  await context.route('**/*', route => route.fulfill({ contentType: 'text/html', body: markup('alpha') }));
  await page.goto('https://example.test/explore/?q=alpha');
  await page.evaluate(() => {
    // Only guest dependencies and transport are controlled. Actual scroll,
    // shell, discovery, DOM events and browser history run in the browser.
    window.ChunnelInteractions = { getSession: async () => ({ authenticated: false }), run: fn => Promise.resolve().then(fn), info() {}, announce() {} };
    window.ChunnelEmoji = {};
    window.requests = [];
    // Deliberately permit an already-aborted request to resolve: this exercises
    // stale async completion independently of the browser transport's abort.
    window.fetch = (url, options) => new Promise((resolve, reject) => {
      window.requests.push({ url: String(url), signal: options.signal, resolve, reject });
    });
  });
  for (const content of entries) await page.addScriptTag({ content });
  const wait = count => page.waitForFunction(count => window.requests.length === count, count);
  const respond = async (index, query) => {
    await page.evaluate(({ index, body }) => {
      const request = window.requests[index];
      request.resolve({ ok: true, url: request.url, headers: new Headers({ 'content-type': 'text/html' }), text: async () => body });
    }, { index, body: markup(query) });
    await page.evaluate(() => new Promise(resolve => setTimeout(resolve, 0)));
  };
  const fail = async index => {
    await page.evaluate(index => window.requests[index].reject(new Error('network failure')), index);
    await page.evaluate(() => new Promise(resolve => setTimeout(resolve, 0)));
  };
  const submit = async query => {
    await page.locator('#explore-query').fill(query);
    await page.locator('#explore-query').press('Enter');
  };
  const snapshot = () => page.evaluate(() => ({
    query: new URL(location.href).searchParams.get('q'),
    view: new URL(location.href).searchParams.get('view') || 'grid',
    shown: document.querySelector('[data-result-query]').dataset.resultQuery,
    layout: document.querySelector('[data-results-view]').dataset.resultsView,
    field: document.querySelector('#explore-query').value,
    title: document.title,
    busy: document.querySelector('[data-discovery-results]').getAttribute('aria-busy'),
    requests: window.requests.map(request => ({ url: request.url, aborted: request.signal.aborted })),
  }));
  return { page, wait, respond, fail, submit, snapshot };
}

function consistent(state, query, view) {
  assert.equal(state.query, query); assert.equal(state.shown, query); assert.equal(state.field, query);
  assert.equal(state.title, `Results ${query}`); assert.equal(state.view, view); assert.equal(state.layout, view);
  assert.equal(state.busy, null);
}

test('Back and Forward preserve the target request and latest layout intent', async t => {
  const f = await fixture(t);
  await f.page.locator('#next-query').click(); await f.wait(1); await f.respond(0, 'beta');
  await f.page.goBack(); await f.wait(2);
  await f.page.locator('[data-view-toggle="list"]').click();
  await f.page.locator('[data-view-toggle="grid"]').click();
  await f.page.locator('[data-view-toggle="list"]').focus();
  await f.page.locator('[data-view-toggle="list"]').press('Enter');
  let pending = await f.snapshot();
  assert.equal(pending.requests.length, 2); assert.equal(pending.requests[1].aborted, false); assert.equal(pending.busy, 'true');
  await f.respond(1, 'alpha'); consistent(await f.snapshot(), 'alpha', 'list');
  assert.equal(await f.page.locator('[data-view-toggle="list"]').evaluate(node => node === document.activeElement), true);
  await f.page.goForward(); await f.wait(3);
  await f.page.locator('[data-view-toggle="list"]').click();
  await f.respond(2, 'beta'); consistent(await f.snapshot(), 'beta', 'list');
});

test('a layout change during a new navigation keeps its target and uses no extra request', async t => {
  const f = await fixture(t);
  await f.page.locator('#next-query').click(); await f.wait(1);
  await f.page.locator('[data-view-toggle="list"]').click();
  const pending = await f.snapshot();
  assert.equal(pending.requests.length, 1); assert.equal(pending.requests[0].aborted, false);
  assert.equal(pending.query, 'alpha'); assert.equal(pending.busy, 'true');
  await f.respond(0, 'beta'); consistent(await f.snapshot(), 'beta', 'list');
});

test('layout-only clicks and history traversal reuse current results without a request', async t => {
  const f = await fixture(t);
  await f.page.locator('[data-view-toggle="list"]').click(); consistent(await f.snapshot(), 'alpha', 'list');
  await f.page.locator('[data-view-toggle="grid"]').click(); consistent(await f.snapshot(), 'alpha', 'grid');
  await f.page.goBack(); consistent(await f.snapshot(), 'alpha', 'list');
  await f.page.goForward(); consistent(await f.snapshot(), 'alpha', 'grid');
  assert.equal((await f.snapshot()).requests.length, 0);
});

test('Ctrl-click on a layout button stays with discovery and updates subsequent form intent', async t => {
  const f = await fixture(t);
  await f.page.locator('[data-view-toggle="list"]').click({ modifiers: ['Control'] });
  consistent(await f.snapshot(), 'alpha', 'list');
  assert.equal(await f.page.locator('[data-discovery-view]').inputValue(), 'list');
  await f.page.locator('#next-query').click(); await f.wait(1);
  await f.page.locator('[data-view-toggle="grid"]').click({ modifiers: ['Control'] });
  assert.equal((await f.snapshot()).requests[0].aborted, false);
  await f.respond(0, 'beta'); consistent(await f.snapshot(), 'beta', 'grid');
});

test('a superseded response cannot overwrite a newer query and layout', async t => {
  const f = await fixture(t);
  await f.page.locator('#next-query').click(); await f.wait(1);
  await f.page.locator('[data-view-toggle="list"]').click();
  await f.submit('gamma'); await f.wait(2);
  await f.page.locator('[data-view-toggle="grid"]').click();
  await f.respond(1, 'gamma'); consistent(await f.snapshot(), 'gamma', 'grid');
  await f.respond(0, 'beta'); consistent(await f.snapshot(), 'gamma', 'grid');
  assert.equal((await f.snapshot()).requests[0].aborted, true);
});

test('a failed replacement navigation keeps the layout chosen before it superseded a request', async t => {
  const f = await fixture(t);
  await f.page.locator('#next-query').click(); await f.wait(1);
  await f.page.locator('[data-view-toggle="list"]').click();
  await f.page.locator('#other-query').click(); await f.wait(2);
  await f.fail(1); consistent(await f.snapshot(), 'alpha', 'list');
  await f.respond(0, 'beta'); consistent(await f.snapshot(), 'alpha', 'list');
});

test('a failed new navigation during Back restores the URL of the retained results', async t => {
  const f = await fixture(t);
  await f.page.locator('#next-query').click(); await f.wait(1); await f.respond(0, 'beta');
  await f.page.goBack(); await f.wait(2);
  await f.page.locator('#other-query').click(); await f.wait(3);
  await f.fail(2); consistent(await f.snapshot(), 'beta', 'grid');
  await f.respond(1, 'alpha'); consistent(await f.snapshot(), 'beta', 'grid');
});

for (const mode of ['push', 'back']) test(`${mode} failure retains matching results and the latest layout`, async t => {
  const f = await fixture(t);
  await f.page.locator('#next-query').click(); await f.wait(1);
  let pending = 0, retained = 'alpha';
  if (mode === 'back') {
    await f.respond(0, 'beta'); await f.page.goBack(); await f.wait(2);
    pending = 1; retained = 'beta';
  }
  await f.page.locator('[data-view-toggle="list"]').click();
  await f.fail(pending); consistent(await f.snapshot(), retained, 'list');
  await f.submit('gamma'); await f.wait(pending + 2); await f.respond(pending + 1, 'gamma');
  consistent(await f.snapshot(), 'gamma', 'list');
});

test('pagehide cancels a pending traversal without applying late results or unlocking a retry', async t => {
  const f = await fixture(t);
  await f.page.locator('#next-query').click(); await f.wait(1); await f.respond(0, 'beta');
  await f.page.goBack(); await f.wait(2); await f.page.locator('[data-view-toggle="list"]').click();
  // This is lifecycle-handler coverage, not a real BFCache assertion.
  await f.page.evaluate(() => {
    window.dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true }));
    window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }));
  });
  consistent(await f.snapshot(), 'beta', 'list');
  await f.submit('gamma'); await f.wait(3);
  await f.respond(1, 'alpha');
  const pending = await f.snapshot();
  assert.equal(pending.shown, 'beta'); assert.equal(pending.busy, 'true'); assert.equal(pending.requests[1].aborted, true);
  await f.respond(2, 'gamma'); consistent(await f.snapshot(), 'gamma', 'list');
});
