const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const { chromium, firefox, webkit } = require('playwright');
const { compile } = require('./helpers/typescript.cjs');

const engine = process.env.NEWPRESS_APPEARANCE_BROWSER || 'chromium';
const variants = {
  TypeScript: compile('frontend/core/appearance-preview.ts'),
  generated: fs.readFileSync('internal/coreui/assets/js/chunnel-appearance-preview.js', 'utf8'),
};

test(`appearance preview theme conflict (${engine})`, async t => {
  const browser = await ({ chromium, firefox, webkit }[engine]).launch();
  t.after(() => browser.close());
  for (const [variant, script] of Object.entries(variants)) {
    for (const initiallyReady of [false, true]) {
      await t.test(`${variant}: ${initiallyReady ? 'keep previous frame' : 'explain empty preview'}`, async s => {
        const context = await browser.newContext({ viewport: { width: 1200, height: 800 } });
        s.after(() => context.close());
        const page = await context.newPage(), errors = [], posts = [];
        let conflicts = !initiallyReady, navigations = 0;
        page.on('pageerror', err => errors.push(err.message));
        page.setDefaultTimeout(5000);
        await page.clock.install();
        await context.route('**/*', route => {
          const request = route.request(), url = new URL(request.url());
          if (url.origin !== 'http://appearance.test') return route.abort();
          if (url.pathname === '/') {
            navigations++;
            return route.fulfill({ contentType: 'text/html', body: `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><link rel="stylesheet" href="/chunnel-appearance-preview.css"></head><body>
              <form id="theme-settings-form"><input name="csrf_token" value="fixture"><input name="revision" value="first-revision"><label>颜色<input name="accent" value="#19ab57"></label></form>
              <aside data-appearance-preview data-preview-url="/preview" data-preview-readonly="false">
              <div data-preview-context></div><div data-preview-viewport></div><output data-preview-status></output>
              <div data-preview-stage style="height:500px"><div data-preview-canvas style="width:1000px"><div data-preview-empty><strong>预览</strong><p>正在准备</p></div></div></div>
              <button type="button" data-preview-refresh>刷新预览</button></aside><script src="/preview.js"></script></body></html>` });
          }
          if (url.pathname === '/preview.js') return route.fulfill({ contentType: 'text/javascript', body: script });
          if (url.pathname.endsWith('.css')) return route.fulfill({ contentType: 'text/css', body: '.appearance-preview-frame{border:0;transform-origin:top left;} body{color:#123456}' });
          if (url.pathname === '/preview') {
            posts.push(request.postData());
            const payload = conflicts ? { error: 'preview_theme_changed' } : {
              html: '<html><head><link rel="stylesheet" href="/theme.css"></head><body><p id="preview-marker">原来的预览</p></body></html>', css: ':root{--accent:#19ab57;}',
            };
            return route.fulfill({ status: conflicts ? 409 : 200, contentType: 'application/json', body: JSON.stringify(payload) });
          }
          return route.abort();
        });
        await page.goto('http://appearance.test/');
        await page.clock.fastForward(350);
        const frames = page.locator('iframe.appearance-preview-frame.is-ready');
        if (initiallyReady) {
          await frames.waitFor();
          await frames.evaluate(frame => frame.dataset.original = 'true');
          conflicts = true;
          await page.locator('[name="accent"]').fill('#abcdef');
          await page.locator('[data-preview-refresh]').click();
        }
        await page.waitForFunction(() => document.querySelector('[data-preview-status]').textContent.includes('重新加载设置页'));
        assert.equal(await page.locator('[data-preview-status]').getAttribute('data-tone'), 'error');
        assert.equal(await page.locator('[data-preview-stage]').getAttribute('aria-busy'), 'false');
        assert.equal(await page.locator('[name="accent"]').inputValue(), initiallyReady ? '#abcdef' : '#19ab57');
        assert.equal(await page.locator('[name="revision"]').inputValue(), 'first-revision');
        if (initiallyReady) {
          assert.equal(await frames.count(), 1);
          assert.equal(await frames.getAttribute('data-original'), 'true');
          assert.equal(await page.frameLocator('iframe').locator('#preview-marker').innerText(), '原来的预览');
        } else {
          assert.equal(await frames.count(), 0);
          assert.equal(await page.locator('[data-preview-empty]').isVisible(), true);
          assert.match(await page.locator('[data-preview-empty] p').innerText(), /保留未保存的修改/);
        }
        const count = posts.length;
        await page.clock.fastForward(2000);
        assert.equal(posts.length, count, 'conflict must not trigger automatic stale retries');
        assert.equal(navigations, 1, 'do not reload away unsaved changes');
        assert.equal(await page.locator('iframe:not(.is-ready)').count(), 0);
        assert.match(posts.at(-1), /revision=first-revision/);
        assert.deepEqual(errors, []);
      });
    }
  }
});
