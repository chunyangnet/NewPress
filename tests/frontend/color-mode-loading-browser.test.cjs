const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { chromium, firefox, webkit } = require('playwright');
const { compile } = require('./helpers/typescript.cjs');

const engine = process.env.NEWPRESS_COLOR_LOADING_BROWSER || 'chromium';
const directory = process.env.NEWPRESS_COLOR_LOADING_EVIDENCE_DIR;
const baseline = process.env.NEWPRESS_COLOR_LOADING_BASELINE_DIR;
const products = [
  ['mode', 'frontend/shared/color-mode.ts', 'internal/coreui/assets/js/chunnel-color-mode.js'],
  ['home', 'frontend/themes/chunnel/home-entry.ts', 'themes/chunnel/assets/js/chunnel-home.js'],
  ['consent-home', 'frontend/themes/chunnel/home-consent-entry.ts', 'themes/chunnel/assets/js/chunnel-home-consent.js'],
];
const variants = baseline ? products.map(([name, , product]) => ({ name: 'before-' + name, code: fs.readFileSync(path.join(baseline, product), 'utf8') }))
  : products.flatMap(([name, source, product]) => [
    { name: 'TypeScript-' + name, code: compile(source) }, { name: 'generated-' + name, code: fs.readFileSync(product, 'utf8') },
  ]);
// This fixture exercises the request owner. A tiny ready API records handoff;
// the existing color-mode-browser suite tests the real visual runtime separately.
const runtime = 'window.ChunnelColorReveal=(origin,apply)=>{window.revealCalls++;apply()};';
const held = 'window.heldLoads.push(document.currentScript.onload);window.heldErrors.push(document.currentScript.onerror);document.currentScript.onload=document.currentScript.onerror=null;';
const evidence = [];

test('bounded color reveal loading (' + engine + ')', async t => {
  const browser = await ({ chromium, firefox, webkit }[engine]).launch();
  t.after(async () => {
    await browser.close();
    if (directory) { fs.mkdirSync(directory, { recursive: true }); fs.writeFileSync(path.join(directory, engine + '-results.json'), JSON.stringify(evidence, null, 2) + '\n'); }
  });
  for (const variant of variants) {
    async function fixture(s, { response = [runtime], motion = '', unsupported = false } = {}) {
      const context = await browser.newContext({ viewport: { width: 390, height: 640 }, colorScheme: 'light' });
      s.after(() => context.close());
      const page = await context.newPage(), requests = [], errors = [];
      page.setDefaultTimeout(4000); page.on('pageerror', error => errors.push(error.message));
      s.after(() => assert.deepEqual(errors, []));
      await page.clock.install();
      await context.route('**/*', route => {
        const url = new URL(route.request().url());
        if (url.origin === 'http://appearance-loading.test' && url.pathname === '/') return route.fulfill({ contentType: 'text/html; charset=utf-8', body: '<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"><meta name="theme-color" content="#f7f9fc"><script>window.revealCalls=0;window.heldLoads=[];window.heldErrors=[];document.startViewTransition=()=>{};window.KeyframeEffect=function(){};' + (unsupported ? '' : 'KeyframeEffect.prototype.pseudoElement=null;') + '</script><script src="https://theme.appearance.test/js/entry.js?v=9" data-home-entry></script></head><body class="' + motion + '"><div data-color-mode-control="https://cdn.appearance.test/ui/reveal.js?v=7"><button data-color-mode="light">浅色模式</button><button data-color-mode="dark">深色模式</button></div><input aria-label="中文草稿" value="保留草稿"></body></html>' });
        if (url.origin === 'https://theme.appearance.test' && url.pathname === '/js/entry.js') return route.fulfill({ contentType: 'text/javascript', body: variant.code });
        if (url.origin === 'https://cdn.appearance.test' && url.pathname === '/ui/reveal.js') {
          const index = requests.push(url.href) - 1;
          return route.fulfill({ contentType: 'text/javascript', body: 'window.assetExecutions=(window.assetExecutions||0)+1;' + (response[index] ?? runtime) });
        }
        if (url.origin === 'http://appearance-loading.test' && url.pathname === '/api/v1/social/session') return route.fulfill({ json: { authenticated: false } });
        return route.abort();
      });
      await page.goto('http://appearance-loading.test/');
      const click = mode => page.evaluate(mode => document.querySelector('[data-color-mode="' + mode + '"]').click(), mode);
      const theme = mode => page.waitForFunction(mode => document.documentElement.dataset.theme === mode, mode);
      const scripts = () => page.locator('script[src*="/ui/reveal.js"]').count();
      const note = async scenario => evidence.push({ engine, variant: variant.name, scenario, requests: [...requests], theme: await page.evaluate(() => document.documentElement.dataset.theme), calls: await page.evaluate(() => window.revealCalls), scripts: await scripts(), draft: await page.getByRole('textbox').inputValue(), passed: true });
      return { page, requests, click, theme, scripts, note };
    }

    await t.test(variant.name + ': uninitialized load retries with versioned CDN location', async s => {
      const f = await fixture(s, { response: ['', runtime] });
      await f.click('dark'); await f.theme('dark');
      assert.equal(await f.scripts(), 0, 'a loaded resource without its API must be retired: ' + JSON.stringify({ requests:f.requests, state:await f.page.evaluate(()=>({theme:document.documentElement.dataset.theme,focus:document.activeElement?.outerHTML,ready:!!window.ChunnelColorReveal})) }));
      await f.click('light'); await f.theme('light');
      assert.equal(f.requests.length, 2); const retry = new URL(f.requests[1]);
      assert.equal(retry.origin, 'https://cdn.appearance.test'); assert.equal(retry.searchParams.get('v'), '7');
      assert.equal(retry.searchParams.get('_np_color_retry'), '1');
      assert.equal(await f.page.evaluate(() => window.revealCalls), 1);
      await f.note('uninitialized');
    });

    await t.test(variant.name + ': fallback and resource deadlines remain separate; stale callbacks cannot settle retry', async s => {
      const f = await fixture(s, { response: [held, held] });
      await f.click('dark'); await f.page.waitForFunction(() => window.heldLoads.length === 1);
      await f.page.clock.fastForward(200); await f.theme('dark');
      assert.equal(await f.scripts(), 1, 'the animation may arrive after the choice fallback');
      await f.page.evaluate(() => document.querySelector('[data-color-mode-control]').dispatchEvent(new FocusEvent('focusin')));
      assert.equal(await f.scripts(), 1);
      await f.page.clock.fastForward(15000);
      assert.equal(await f.scripts(), 0, 'the stalled request has a bounded lifetime');
      await f.click('light'); await f.page.waitForFunction(() => window.heldLoads.length === 2);
      await f.page.evaluate(() => { heldLoads[0](); heldErrors[0](); heldLoads[0](); });
      assert.equal(await f.scripts(), 1); assert.equal(await f.page.evaluate(() => document.documentElement.dataset.theme), 'dark');
      await f.page.evaluate(runtime + 'window.heldLoads[1]()'); await f.theme('light');
      assert.equal(f.requests.length, 2); assert.equal(new URL(f.requests[1]).searchParams.get('_np_color_retry'), '1');
      assert.equal(await f.page.evaluate(() => window.revealCalls), 1);
      await f.note('deadline-stale-callbacks');
    });

    await t.test(variant.name + ': late initialization is kept without replaying the fallback choice', async s => {
      const f = await fixture(s, { response: [held] });
      await f.click('dark'); await f.page.waitForFunction(() => window.heldLoads.length === 1);
      await f.page.clock.fastForward(200); await f.theme('dark');
      await f.page.evaluate(runtime); await f.page.clock.fastForward(15000);
      assert.equal(await f.scripts(), 1); assert.equal(await f.page.evaluate(() => window.revealCalls), 0);
      await f.page.evaluate(() => { heldLoads[0](); heldErrors[0](); });
      await f.click('light'); await f.theme('light');
      assert.equal(f.requests.length, 1); assert.equal(await f.page.evaluate(() => window.revealCalls), 1);
      await f.note('late-ready');
    });

    for (const method of ['storage', 'pageshow']) await t.test(variant.name + ': ' + method + ' invalidates a pending choice', async s => {
      const f = await fixture(s, { response: [held] });
      await f.click('dark'); await f.page.waitForFunction(() => window.heldLoads.length === 1);
      await f.page.evaluate(method => {
        localStorage.setItem('newpress.colorMode', 'light');
        window.dispatchEvent(method === 'storage' ? new StorageEvent('storage', { key: 'newpress.colorMode', newValue: 'light' }) : new PageTransitionEvent('pageshow', { persisted: true }));
      }, method);
      await f.page.evaluate(runtime + 'window.heldLoads[0]()'); await f.page.clock.fastForward(200);
      assert.equal(await f.page.evaluate(() => document.documentElement.dataset.theme), 'light');
      assert.equal(await f.page.evaluate(() => window.revealCalls), 0);
      assert.equal(await f.page.getByRole('textbox').inputValue(), '保留草稿');
      await f.note(method + '-revision');
    });

    for (const motion of ['theme-force-reduced-motion', 'theme-motion-minimal', 'unsupported-snapshots']) await t.test(variant.name + ': ' + motion + ' applies immediately with zero reveal resources', async s => {
      const f = await fixture(s, { motion, unsupported: motion === 'unsupported-snapshots' });
      await f.page.evaluate(() => {
        const control = document.querySelector('[data-color-mode-control]');
        control.dispatchEvent(new FocusEvent('focusin')); control.dispatchEvent(new PointerEvent('pointerdown'));
      });
      await f.click('dark');
      assert.equal(await f.page.evaluate(() => document.documentElement.dataset.theme), 'dark');
      assert.equal(await f.scripts(), 0); assert.equal(f.requests.length, 0);
      await f.note(motion);
    });
  }
});
