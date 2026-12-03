const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const playwright = require('playwright');
const { compile } = require('./helpers/typescript.cjs');

const engine = process.env.NEWPRESS_PREFERENCE_PRESENCE_BROWSER || 'chromium';
const before = process.env.NEWPRESS_PREFERENCE_PRESENCE_BEFORE;
const generated = name => fs.readFileSync(path.join(before || '.', `themes/chunnel/assets/js/${name}.js`), 'utf8');
const variants = [
  ...before ? [] : [['source', compile('frontend/themes/chunnel/home-entry.ts')]],
  ['generated', generated('chunnel-home')], ['generated-glass-consent', generated('chunnel-home-glass-consent')],
];
const runtime = fs.readFileSync('themes/chunnel/assets/js/chunnel-home-preferences.js', 'utf8');
const favorite = '<article data-content-url="/posts/a"><h3>文章 A</h3><button data-favorite aria-pressed="false"><svg><use></use></svg></button></article>';
const follow = '<button data-follow="reader" aria-pressed="false"><svg><use></use></svg><span>关注</span></button>';
const saved = { saved: [{ url: '/posts/a', title: '文章 A' }] }, following = { following: ['reader'] };
const cases = [
  { name: 'no-controls', data: saved, initial: '', addition: favorite, selector: '[data-favorite]' },
  { name: 'saved-with-follow-only', data: saved, initial: follow, addition: favorite, selector: '[data-favorite]' },
  { name: 'following-with-favorite-only', data: following, initial: favorite, addition: follow, selector: '[data-follow]' },
  { name: 'saved-with-favorite', data: saved, initial: favorite, selector: '[data-favorite]', starts: true },
  { name: 'following-with-follow', data: following, initial: follow, selector: '[data-follow]', starts: true },
  { name: 'late-storage', data: {}, initial: '', addition: favorite, selector: '[data-favorite]' },
  { name: 'retry-with-removed-controls', data: saved, initial: favorite, addition: favorite, selector: '[data-favorite]', starts: true },
  { name: 'page-restoration', data: saved, initial: '', addition: favorite, selector: '[data-favorite]' },
  { name: 'enhanced-owner', data: saved, initial: '', addition: favorite, selector: '[data-favorite]' },
];
const evidence = [];

test(`home preference downloads require matching current controls (${engine})`, async t => {
  const browser = await playwright[engine].launch();
  t.after(() => browser.close());
  t.after(() => {
    const report = process.env.NEWPRESS_PREFERENCE_PRESENCE_REPORT;
    if (report) { fs.mkdirSync(path.dirname(report), { recursive: true }); fs.writeFileSync(report, JSON.stringify({ engine, evidence }, null, 2) + '\n'); }
  });
  for (const [variant, entry] of variants) for (const scenario of cases) await t.test(`${variant}: ${scenario.name}`, async s => {
    const context = await browser.newContext({ viewport: { width: 390, height: 640 } });
    s.after(() => context.close());
    const page = await context.newPage(), errors = [], requests = [];
    page.setDefaultTimeout(4000); page.on('pageerror', error => errors.push(error.message));
    const row = { variant, scenario: scenario.name, errors, requests }; evidence.push(row);
    await context.addInitScript(data => {
      localStorage.setItem('chunnel.preferences', JSON.stringify(data));
      const schedule = window.setTimeout;
      window.preferenceRetries = [];
      window.setTimeout = (callback, delay, ...args) => delay === 30000 ? (window.preferenceRetries.push(callback), -1) : schedule(callback, delay, ...args);
    }, scenario.data);
    await context.route('**/*', route => {
      const url = new URL(route.request().url());
      if (url.origin !== 'http://preference-presence.test' || route.request().method() !== 'GET') return route.abort();
      if (url.pathname === '/storage') return route.fulfill({ contentType: 'text/html', body: '<!doctype html><title>Storage peer</title>' });
      if (url.pathname === '/') return route.fulfill({ contentType: 'text/html', body: `<!doctype html><html><head><meta charset="utf-8"></head><body>
        <label>草稿<input id="draft" value="保留中文草稿"></label><main>${scenario.initial}</main>
        <script src="/theme/js/chunnel-home.js" data-home-entry></script></body></html>` });
      if (url.pathname === '/api/v1/social/session') return route.fulfill({ json: { authenticated: false } });
      if (url.pathname === '/theme/js/chunnel-home.js') return route.fulfill({ contentType: 'text/javascript', body: entry });
      requests.push(url.pathname + url.search);
      if (url.pathname === '/theme/js/chunnel-home-preferences.js') {
        if (scenario.name === 'retry-with-removed-controls' && requests.length === 1) return route.fulfill({ status: 503, body: '' });
        return route.fulfill({ contentType: 'text/javascript', body: runtime });
      }
      return route.abort();
    });
    await page.goto('http://preference-presence.test/');
    await page.waitForLoadState('networkidle');
    row.initialRequests = requests.length;
    assert.equal(row.initialRequests, Number(!!scenario.starts), 'initial downloads must have a corresponding control and local list');
    await page.locator('#draft').focus();
    if (scenario.name === 'late-storage') {
      const peer = await context.newPage(); await peer.goto('http://preference-presence.test/storage');
      await page.evaluate(() => { window.seenPreferenceStorage = false; addEventListener('storage', () => { window.seenPreferenceStorage = true; }, { once: true }); });
      await peer.evaluate(data => localStorage.setItem('chunnel.preferences', JSON.stringify(data)), saved);
      await page.waitForFunction(() => window.seenPreferenceStorage);
      await page.waitForLoadState('networkidle');
      assert.equal(requests.length, 0, 'a real cross-tab storage event alone cannot create missing controls');
      await peer.close(); await page.bringToFront(); await page.locator('#draft').focus();
    }
    if (scenario.name === 'retry-with-removed-controls') {
      await page.waitForFunction(() => window.preferenceRetries.length === 1);
      await page.waitForFunction(() => !document.querySelector('script[src*="chunnel-home-preferences.js"]'));
      await page.locator('main').evaluate(node => node.replaceChildren());
      row.staleRetryScripts = await page.evaluate(() => {
        for (const callback of window.preferenceRetries.splice(0)) callback();
        return document.querySelectorAll('script[src*="chunnel-home-preferences.js"]').length;
      });
      assert.equal(row.staleRetryScripts, 0, 'removed controls cannot synchronously schedule another script');
      await page.waitForLoadState('networkidle');
      assert.equal(requests.length, 1, 'failure retry must recheck current targets');
    }
    if (scenario.name === 'page-restoration') await page.evaluate(() => dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true })));
    if (scenario.name === 'enhanced-owner') await page.evaluate(() => {
      window.preferenceEvents = 0; document.addEventListener('chunnel:guest-preferences', () => window.preferenceEvents++);
      window.ChunnelHomeFeaturesReady = true; window.ChunnelHome.stop();
    });
    if (scenario.addition) await page.evaluate(html => {
      document.querySelector('main').insertAdjacentHTML('beforeend', html);
      window.ChunnelHome.refreshFeed(); window.ChunnelHome.refreshFeed();
    }, scenario.addition);
    if (scenario.name === 'enhanced-owner') {
      assert.equal(await page.evaluate(() => window.preferenceEvents), 2);
      assert.equal(requests.length, 0);
      row.finalRequests = requests.length;
      row.focus = await page.evaluate(() => document.activeElement.id);
      row.draft = await page.locator('#draft').inputValue();
      assert.equal(row.focus, 'draft'); assert.equal(row.draft, '保留中文草稿'); assert.deepEqual(errors, []);
      row.passed = true; return;
    }
    if (scenario.name === 'page-restoration') {
      await page.waitForLoadState('networkidle'); assert.equal(requests.length, 0);
      await page.evaluate(() => dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true })));
    }
    await page.waitForFunction(selector => document.querySelector(selector)?.getAttribute('aria-pressed') === 'true', scenario.selector);
    assert.equal(requests.length, scenario.name === 'retry-with-removed-controls' ? 2 : 1);
    await page.evaluate(() => { localStorage.removeItem('chunnel.preferences'); window.ChunnelHome.refreshFeed(); });
    assert.equal(await page.locator(scenario.selector).getAttribute('aria-pressed'), 'false');
    row.finalRequests = requests.length;
    row.focus = await page.evaluate(() => document.activeElement.id);
    row.draft = await page.locator('#draft').inputValue();
    assert.equal(row.focus, 'draft'); assert.equal(row.draft, '保留中文草稿'); assert.deepEqual(errors, []);
    row.passed = true;
  });
});
