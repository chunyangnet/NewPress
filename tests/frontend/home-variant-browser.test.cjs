const assert = require('node:assert/strict');
const { readFile } = require('node:fs/promises');
const { join } = require('node:path');
const test = require('node:test');
const engines = require('playwright');

// The configured theme CDN may already have "-glass" in a directory name.
// Even when consent is off, plugins may supply their own settings launcher.
const origin = 'http://home-variant.test';
const cdn = 'https://cdn.home-variant.test/release-glass/';
const baseline = process.env.NEWPRESS_HOME_VARIANT_BEFORE;
const engine = process.env.NEWPRESS_HOME_VARIANT_BROWSER || 'chromium';

test(`homepage variant selects controls and sibling CSS on a versioned CDN (${engine})`, async t => {
  const browser = await engines[engine].launch();
  t.after(() => browser.close());
  const { compileHomeEntry } = await import('../../scripts/frontend_entries.mjs');
  for (const glass of [false, true]) for (const consent of [false, true]) {
    const { filename, code } = await compileHomeEntry(glass, consent);
    const product = join('themes/chunnel/assets/js', filename);
    const entries = baseline ? [['before', await readFile(join(baseline, product), 'utf8')]]
      : [['source', code], ['generated', await readFile(product, 'utf8')]];
    for (const [variant, script] of entries) await t.test(`${variant} ${filename}`, async s => {
      const context = await browser.newContext({ viewport: { width: 390, height: 640 } });
      s.after(() => context.close());
      const page = await context.newPage(), urls = [], errors = [];
      page.on('pageerror', err => errors.push(err.message));
      await context.route('**/*', async route => {
        const url = new URL(route.request().url());
        if (url.href === origin + '/') return route.fulfill({ contentType:'text/html', body: `<!doctype html><html lang="zh" data-style="${glass ? 'liquid-glass' : 'classic'}"><meta charset="utf-8">
          <script data-home-entry src="${cdn}js/${filename}?v=release"></script><body>
          <form data-search-box><input data-search-input aria-label="搜索"><div data-home-search-status hidden><span></span><button>重试</button></div></form>
          <button data-account-login>登录</button><button data-cookie-open>设置</button>
          <div data-home-feature-status hidden><span></span><button>重试</button><button>取消</button></div>
          <nav class="mobile-bottom-nav"><a href="/">首页</a></nav></body></html>` });
        if (url.href === cdn + 'js/' + filename + '?v=release') return route.fulfill({ contentType:'text/javascript', body:script });
        if (url.pathname === '/api/v1/social/session') return route.fulfill({ json:{ authenticated:false } });
        assert.ok(url.href.startsWith(cdn), url.href); urls.push(url.href);
        if (url.pathname.endsWith('.css')) return route.fulfill({ contentType:'text/css', body:'/* fixture */' });
        const runtime = {
          'chunnel-mobile-nav.js': "document.querySelector('.mobile-bottom-nav').chunnelSelect=()=>{}",
          'chunnel-home-search.js': 'window.ChunnelHomeSearch=()=>{window.ChunnelSearchReady=true}',
          'chunnel-home-features.js': 'window.ChunnelHomeFeaturesReady=true',
          'chunnel-cookie-settings.js': 'window.ChunnelCookieSettings={ready:true}',
        }[url.pathname.split('/').pop()];
        assert.ok(runtime, url.href);
        return route.fulfill({ contentType:'text/javascript', body:runtime });
      });
      await page.goto(origin); await page.waitForLoadState('networkidle');
      const sibling = (dir, name) => cdn + dir + '/' + name + '?v=release';
      assert.deepEqual(urls, glass ? [sibling('js','chunnel-mobile-nav.js')] : []);
      await page.evaluate(() => {
        window.activated = [];
        for(const key of ['data-account-login','data-cookie-open']) {
          document.querySelector('[' + key + ']').addEventListener('click', () => window.activated.push(key));
        }
      });
      const start = urls.length, suffix = glass ? '-glass' : '';
      await page.getByRole('textbox').focus(); await page.waitForFunction(() => window.ChunnelSearchReady);
      assert.deepEqual(urls.slice(start).sort(), [sibling('css',`chunnel-home-search${suffix}.css`), sibling('js','chunnel-home-search.js')].sort());
      await page.getByRole('button',{ name:'登录' }).click();
      await page.waitForFunction(() => window.activated.includes('data-account-login'));
      assert.deepEqual(urls.slice(start + 2).sort(), [sibling('css',`chunnel-home-overlays${suffix}.css`), sibling('js','chunnel-home-features.js')].sort());
      const beforeSettings = urls.length;
      await page.getByRole('button',{ name:'设置' }).click();
      await page.waitForFunction(() => window.activated.includes('data-cookie-open'));
      assert.deepEqual(urls.slice(beforeSettings).sort(), consent ? [sibling('css','cookie-dialog.css'), sibling('js','chunnel-cookie-settings.js')].sort() : []);
      assert.deepEqual(await page.evaluate(() => window.activated), ['data-account-login','data-cookie-open']);
      assert.deepEqual(errors, []);
    });
  }
});
