const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const playwright = require('playwright');
const { compile } = require('./helpers/typescript.cjs');

const engine = process.env.NEWPRESS_SELECT_BROWSER || 'chromium';
const root = path.join(__dirname, '../..');
for (const variant of ['TypeScript', 'generated']) {
  test(`${variant}: stalled choice resources recover native controls in ${engine}`, async t => {
    const browser = await playwright[engine].launch();
    t.after(() => browser.close());
    const source = name => variant === 'TypeScript'
      ? compile(`frontend/shared/${name === 'chunnel-selects' ? 'selects' : 'choice-menu'}.ts`)
      : fs.readFileSync(path.join(root, `internal/coreui/assets/js/${name}.js`), 'utf8');
    for (const blocked of ['css', 'js']) {
      await t.test(`${blocked} timeout releases fields and ignores a late download`, async s => {
        const context = await browser.newContext();
        s.after(() => context.close());
        const page = await context.newPage(), errors = [];
        page.setDefaultTimeout(2500);
        page.on('pageerror', error => errors.push(error.message));
        let release, complete;
        const gate = new Promise(resolve => { release = resolve; });
        const downloaded = new Promise(resolve => { complete = resolve; });
        s.after(release);
        const origin = 'http://select-loader.test';
        await context.route(origin + '/**', async route => {
          const url = new URL(route.request().url());
          if (url.pathname === '/') return route.fulfill({contentType:'text/html; charset=utf-8', body:`<!doctype html><html><body>
            <form><label>分类<select name=category data-select-ui=searchable><option value=a>设计</option><option value=b>开发</option></select></label>
            <label>标签<select name=tags multiple><option value=c>阅读</option><option value=d>写作</option></select></label><button type=submit>保存</button></form>
            </body></html>`});
          const name = path.basename(url.pathname, path.extname(url.pathname));
          const held = name === 'chunnel-choice-menu' && url.pathname.endsWith('.' + blocked);
          if (held) await gate;
          return route.fulfill({contentType:url.pathname.endsWith('.css') ? 'text/css' : 'text/javascript',
            body:url.pathname.endsWith('.css') ? '.np-choice-panel{background:white}' : source(name)}).catch(() => {}).finally(() => {if (held) complete();});
        });
        await page.goto(origin);
        await page.evaluate(() => document.querySelector('form').addEventListener('submit', event => {
          event.preventDefault(); window.saved = [...new FormData(event.target)];
        }));
        await page.clock.install();
        const requested = page.waitForRequest(request => request.url().endsWith('chunnel-choice-menu.' + blocked));
        await page.addScriptTag({url:origin + '/assets/js/chunnel-selects.js'});
        await requested;
        await page.locator('[name=category]').click();
        await page.clock.fastForward(15001);
        await page.waitForFunction(() => !document.querySelector('[name=category]').hasAttribute('data-choice-menu'));
        assert.equal(await page.locator('[name=category]').getAttribute('aria-hidden'), null);
        assert.equal(await page.locator('[name=tags]').getAttribute('aria-hidden'), null);
        assert.equal(await page.locator('[data-choice-chips], .np-choice-panel').count(), 0);
        await page.locator('[name=category]').selectOption('b');
        await page.locator('[name=tags]').selectOption(['c','d']);
        await page.getByRole('button', {name:'保存'}).click();
        assert.deepEqual(await page.evaluate(() => window.saved), [['category','b'],['tags','c'],['tags','d']]);
        release(); await downloaded;
        await page.clock.runFor(100);
        assert.equal(await page.evaluate(() => !!window.NewPressChoiceMenu), false, 'late optional scripts cannot initialize without their stylesheet');
        assert.equal(await page.locator('[data-choice-chips], .np-choice-panel, [data-choice-runtime]').count(), 0);
        assert.deepEqual(errors, []);
      });
    }
  });
}
