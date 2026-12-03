const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { chromium, firefox, webkit } = require('playwright');
const { compile } = require('./helpers/typescript.cjs');

const baseline = process.env.NEWPRESS_HOME_LOADER_BASELINE_DIR;
const engine = process.env.NEWPRESS_HOME_LOADER_BROWSER || 'chromium';
const directory = process.env.NEWPRESS_HOME_LOADER_EVIDENCE_DIR;
const read = file => fs.readFileSync(file, 'utf8');
const variants = baseline ? { before: {
  home: read(path.join(baseline, '2-chunnel-home.js')),
  consent: read(path.join(baseline, '4-chunnel-home-consent.js')),
} } : {
  TypeScript: { home: compile('frontend/themes/chunnel/home-entry.ts'), consent: compile('frontend/themes/chunnel/home-consent-entry.ts') },
  generated: { home: read('themes/chunnel/assets/js/chunnel-home.js'), consent: read('themes/chunnel/assets/js/chunnel-home-consent.js') },
};
const runtimes = {
  'chunnel-home-account.js': read('themes/chunnel/assets/js/chunnel-home-account.js'),
  'chunnel-home-preferences.js': read('themes/chunnel/assets/js/chunnel-home-preferences.js'),
  'chunnel-cookie-settings.js': read('themes/chunnel/assets/js/chunnel-cookie-settings.js'),
};
const cookieCSS = read('themes/chunnel/assets/css/cookie-dialog.css');
const memberText = Object.fromEntries(['member-state', 'member-plan', 'member-description', 'membership-until', 'level', 'xp', 'level-next', 'checkin-amount', 'checkin-unit', 'checkin-label', 'checkin-meta', 'checkin-note'].map(key => [key, key === 'xp' ? '80 经验' : '测试会员']));
const evidence = [];

test(`homepage initialized resources before deferred load callbacks (${engine})`, async t => {
  const browser = await ({ chromium, firefox, webkit }[engine]).launch();
  t.after(() => browser.close());
  for (const [variant, entries] of Object.entries(variants)) {
    for (const scenario of ['account', 'preferences', 'cookie', 'cancelled-cookie']) {
      await t.test(`${variant}: ${scenario} settles once at its original deadline`, async s => {
        const cookie = scenario.includes('cookie');
        const context = await browser.newContext({ viewport: { width: 1280, height: 900 }, reducedMotion: 'reduce' });
        s.after(() => context.close());
        if (scenario === 'preferences') await context.addInitScript(() => localStorage.setItem('chunnel.preferences', JSON.stringify({ saved: [{ title: '测试文章', url: '/posts/demo' }] })));
        const page = await context.newPage(), errors = [], requests = [], unexpected = [];
        page.setDefaultTimeout(3000);
        page.on('pageerror', error => errors.push(error.message));
        await page.clock.install();
        await context.route('**/*', async route => {
          const url = new URL(route.request().url());
          requests.push(url.pathname);
          if (url.origin !== 'http://home-settlement.test' || route.request().method() !== 'GET') { unexpected.push(url.href); return route.abort(); }
          if (url.pathname === '/') return route.fulfill({ contentType: 'text/html', body: `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><body>
            <div data-home-guest>访客</div><div data-home-member hidden><span data-home-name></span></div>
            <section data-home-progression data-home-member-card>${Object.keys(memberText).map(key => `<span data-home-${key}></span>`).join('')}</section>
            <span data-unread-count hidden></span><article data-content-url="/posts/demo"><h3>测试文章</h3><button data-favorite aria-pressed="false"><svg><use href="#icon-heart"></use></svg>收藏</button></article>
            <div data-cookie-consent>Cookie 选择</div><button id="settings" data-cookie-open>Cookie 设置</button>
            <dialog data-cookie-dialog><h2>Cookie 偏好</h2><input data-cookie-analytics type="checkbox"><span data-cookie-state></span><input name="draft" value="保留中文草稿"><button id="close" data-cookie-close>关闭</button></dialog>
            <div data-home-feature-status hidden><span></span><button>重试</button><button>取消</button></div>
            <script>window.held=[];window.executions=0;</script><script data-home-entry data-home-defer-session="false" src="/js/chunnel-home${cookie ? '-consent' : ''}.js"></script></body></html>` });
          if (url.pathname === '/js/chunnel-home.js' || url.pathname === '/js/chunnel-home-consent.js') return route.fulfill({ contentType: 'text/javascript', body: cookie ? entries.consent : entries.home });
          if (url.pathname === '/api/v1/social/session') return route.fulfill({ json: scenario === 'account' ? { authenticated: true, id: 7, name: '测试账号' } : { authenticated: false } });
          if (url.pathname === '/api/v1/social/notice-center/unread') return route.fulfill({ json: { user_id: '7', messages: 3, notices: 4 } });
          if (url.pathname === '/api/v1/social/progression/home') return route.fulfill({ json: { user_id: '7', text: memberText, percent: 40, check_in_disabled: false } });
          if (url.pathname === '/css/cookie-dialog.css') return route.fulfill({ contentType: 'text/css', body: cookieCSS });
          const runtime = runtimes[url.pathname.split('/').at(-1)];
          if (runtime) return route.fulfill({ contentType: 'text/javascript', body: 'window.held.push({load:document.currentScript.onload,error:document.currentScript.onerror});document.currentScript.onload=null;window.executions++;' + runtime });
          unexpected.push(url.href); return route.abort();
        });
        await page.goto('http://home-settlement.test/');
        if (cookie) await page.locator('#settings').click();
        await page.waitForFunction(scenario => scenario === 'account' ? !!window.ChunnelHomeSession && !!window.ChunnelHomeMember : scenario === 'preferences' ? !!window.ChunnelHomePreferences : window.ChunnelCookieSettings?.ready === true, scenario);
        assert.equal(await page.evaluate(() => window.held.length), 1);
        if (scenario === 'account') assert.equal(await page.locator('[data-home-guest]').isVisible(), true);
        if (scenario === 'preferences') assert.equal(await page.locator('[data-favorite]').getAttribute('aria-pressed'), 'false');
        if (scenario === 'cancelled-cookie') await page.keyboard.press('Escape');
        await page.clock.fastForward(15001);
        if (scenario === 'account') {
          await page.waitForFunction(() => document.querySelector('[data-home-name]').textContent === '测试账号' && document.querySelector('[data-unread-count]').textContent === '4' && document.querySelector('[data-home-xp]').textContent === '80 经验');
          assert.equal(await page.locator('[data-home-member]').isVisible(), true);
        } else if (scenario === 'preferences') {
          await page.waitForFunction(() => document.querySelector('[data-favorite]').getAttribute('aria-pressed') === 'true');
          assert.match(await page.locator('[data-favorite]').getAttribute('aria-label'), /取消本机收藏/);
        } else if (scenario === 'cookie') {
          await page.locator('[data-cookie-dialog]').waitFor({ state: 'visible' });
          assert.equal(await page.locator('[data-home-feature-status]').isVisible(), false);
          await page.locator('#close').click();
          await page.waitForFunction(() => document.activeElement?.id === 'settings');
        } else {
          assert.equal(await page.locator('[data-cookie-dialog]').isVisible(), false);
          assert.equal(await page.locator('[data-home-feature-status]').isVisible(), false);
        }
        await page.evaluate(() => { for (const callback of window.held) { callback.load(); callback.error(); callback.load(); } });
        assert.equal(await page.evaluate(() => window.executions), 1);
        if (cookie) {
          assert.equal(await page.locator('[data-cookie-dialog]').isVisible(), false);
          await page.locator('#settings').click();
          await page.locator('[data-cookie-dialog]').waitFor({ state: 'visible' });
          assert.equal(await page.locator('[name=draft]').inputValue(), '保留中文草稿');
          assert.equal(await page.locator('link[rel=stylesheet]').evaluateAll(links => links.every(link => !!link.sheet)), true);
          await page.locator('#close').click();
          assert.equal(await page.evaluate(() => window.executions), 1);
        }
        assert.deepEqual(errors, []); assert.deepEqual(unexpected, []);
        evidence.push({ variant, scenario, deferredCallback: 'script.onload', advancedMS: 15001, requests, executions: 1, errors, unexpected });
      });
    }
  }
});

test.after(() => {
  if (!directory) return;
  fs.mkdirSync(directory, { recursive: true });
  fs.writeFileSync(path.join(directory, `${engine}-${baseline ? 'before' : 'after'}.json`), JSON.stringify({
    limitation: 'Minimal local HTTP fixture with real homepage and optional runtimes. The loader callback is deliberately delayed and the original deadline is advanced with a virtual clock; this does not establish natural occurrence frequency.', evidence,
  }, null, 2) + '\n');
});
