const test = require('node:test');
const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const browsers = require('playwright');
const { compile } = require('./helpers/typescript.cjs');

const code = process.env.NEWPRESS_FRONTEND_VARIANT === 'generated'
  ? readFileSync('internal/coreui/assets/js/chunnel-list-navigation.js', 'utf8')
  : compile('frontend/shared/list-navigation.ts');

test('public lists restore the displayed URL when a replacement of a pending history visit fails', async t => {
  const browser = await browsers[process.env.NEWPRESS_PUBLIC_BROWSER_ENGINE || 'chromium'].launch();
  t.after(() => browser.close());
  const scenarios = [
    { name: 'ordinary failed click', kind: 'archive', outcome: 'http', back: false },
    { name: 'failed new category after Back', kind: 'archive', outcome: 'http', back: true },
    { name: 'failed current category after Back', kind: 'archive', outcome: 'network', back: true, current: true },
    { name: 'failed series search after Back', kind: 'series', outcome: 'http', back: true, form: true },
    { name: 'author sort after Back times out', kind: 'author', outcome: 'timeout', back: true },
    { name: 'successful replacement after Back', kind: 'archive', outcome: 'success', back: true },
  ];
  for (const scenario of scenarios) await t.test(scenario.name, async t => {
    const context = await browser.newContext();
    t.after(() => context.close());
    const page = await context.newPage();
    page.setDefaultTimeout(4000);
    const urls = scenario.kind === 'archive'
      ? { alpha: '/categories/alpha/?sort=published', beta: '/categories/beta/?sort=updated', gamma: '/categories/gamma/?sort=title' }
      : scenario.kind === 'author'
        ? { alpha: '/authors/writer/?sort=published', beta: '/authors/writer/?sort=updated', gamma: '/authors/writer/?sort=title' }
        : { alpha: '/series/?q=alpha', beta: '/series/?q=beta', gamma: '/series/?q=gamma' };
    const markup = name => `<!doctype html><title>${name}</title><main data-list-page="${scenario.kind}">
      <h1>${name}</h1><a id="next" href="${urls.beta.replaceAll('&', '&amp;')}">下个列表</a>
      <a id="third" href="${urls.gamma.replaceAll('&', '&amp;')}">其他列表</a>
      <form action="/series/" method="get"><input type="search" name="q" value="${name.toLowerCase()}"><button type="submit">搜索</button></form>
      </main><p id="error" role="status"></p>`;
    const requests = [];
    let betaReads = 0;
    await context.route('**/*', route => {
      const request = route.request();
      const url = new URL(request.url());
      const path = url.pathname + url.search;
      const read = request.resourceType() === 'fetch';
      requests.push({ path, read });
      if (read && path === urls.alpha) return;
      const retry = path === urls.beta && read && ++betaReads > 1;
      if (read && (path === urls.gamma || scenario.current && retry)) {
        if (scenario.outcome === 'timeout') return;
        if (scenario.outcome === 'network') return route.abort('failed');
        return route.fulfill({ status: scenario.outcome === 'success' ? 200 : 503, contentType: 'text/html', body: markup('Gamma') });
      }
      return route.fulfill({ contentType: 'text/html', body: markup(path === urls.alpha ? 'Alpha' : 'Beta') });
    });
    await page.goto('https://example.test' + urls.alpha);
    await page.evaluate(() => {
      history.replaceState({ retained: 'keep', chunnelScroll: 123 }, '');
      window.ChunnelScroll = {
        keep: fn => fn(), remember() {}, restore() {},
        error(region, message) { document.querySelector('#error').textContent = message; },
      };
      const set = window.setTimeout.bind(window), clear = window.clearTimeout.bind(window);
      window.navigationDeadlines = new Map();
      let next = -1;
      window.setTimeout = (callback, milliseconds, ...args) => {
        if (milliseconds !== 15000) return set(callback, milliseconds, ...args);
        const id = next--;
        window.navigationDeadlines.set(id, callback);
        return id;
      };
      window.clearTimeout = id => {
        if (!window.navigationDeadlines.delete(id)) clear(id);
      };
    });
    await page.addScriptTag({ content: code });
    await page.locator('#next').click();
    await page.locator('h1').filter({ hasText: 'Beta' }).waitFor();
    assert.equal(new URL(page.url()).pathname + new URL(page.url()).search, urls.beta);
    if (scenario.back) {
      await page.goBack();
      await page.waitForFunction(() => document.querySelector('main').getAttribute('aria-busy') === 'true');
      assert.equal(new URL(page.url()).pathname + new URL(page.url()).search, urls.alpha);
    }
    if (scenario.form) {
      await page.locator('input[name=q]').fill('gamma');
      await page.locator('button[type=submit]').click();
    } else await page.locator(scenario.current ? '#next' : '#third').click();
    if (scenario.outcome === 'timeout') {
      await page.waitForFunction(() => window.navigationDeadlines.size > 0);
      await page.evaluate(() => [...window.navigationDeadlines.values()].at(-1)());
    }
    if (scenario.outcome === 'success') await page.locator('h1').filter({ hasText: 'Gamma' }).waitFor();
    else await page.locator('#error').filter({ hasText: scenario.outcome === 'timeout' ? '加载超时' : '内容加载失败' }).waitFor();
    const result = await page.evaluate(() => ({ path: location.pathname + location.search, title: document.title,
      heading: document.querySelector('h1').textContent, busy: document.querySelector('main').getAttribute('aria-busy'),
      retained: history.state.retained, draft: document.querySelector('input[name=q]').value }));
    const expected = scenario.outcome === 'success' ? 'Gamma' : 'Beta';
    assert.equal(result.path, scenario.outcome === 'success' ? urls.gamma : urls.beta);
    assert.equal(result.title, expected);
    assert.equal(result.heading, expected);
    assert.equal(result.busy, null);
    assert.equal(result.retained, 'keep');
    if (scenario.form) assert.equal(result.draft, 'gamma');
    assert.equal(requests.filter(request => request.read).length, scenario.back ? 3 : 2, 'failure must not silently retry a navigation');
  });
});
