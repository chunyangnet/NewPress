const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { chromium, firefox, webkit } = require('playwright');
const { compile } = require('./helpers/typescript.cjs');

const loaderBaseline = process.env.NEWPRESS_DIALOG_LOADER_BASELINE;
const baseline = !!loaderBaseline || process.env.NEWPRESS_DIALOG_BASELINE === '1';
const variants = loaderBaseline ? { before: {
  loader: fs.readFileSync(loaderBaseline, 'utf8'),
  runtime: fs.readFileSync('internal/coreui/assets/js/newpress-dialogs-runtime.js', 'utf8'),
} } : baseline ? { baseline: {
  loader: fs.readFileSync('output/audit-round10-before-dialogs.js', 'utf8'),
  runtime: fs.readFileSync('output/audit-round10-before-dialogs-runtime.js', 'utf8'),
} } : {
  TypeScript: { loader: compile('frontend/shared/public-dialogs-loader.ts'), runtime: compile('frontend/shared/public-dialogs.ts') },
  generated: {
    loader: fs.readFileSync('internal/coreui/assets/js/newpress-dialogs.js', 'utf8'),
    runtime: fs.readFileSync('internal/coreui/assets/js/newpress-dialogs-runtime.js', 'utf8'),
  },
};
const css = fs.readFileSync('internal/coreui/assets/css/newpress-dialogs.css', 'utf8');
const engine = process.env.NEWPRESS_DIALOG_BROWSER || 'chromium';
const evidence = [];

test(`public dialog loading and native interaction (${engine})`, async t => {
  const browser = await ({ chromium, firefox, webkit }[engine]).launch();
  t.after(() => browser.close());

  async function fixture(s, code, failure) {
    const context = await browser.newContext({ viewport: { width: 390, height: 640 }, reducedMotion: 'reduce' });
    s.after(() => context.close());
    const page = await context.newPage(), errors = [], requests = [], releases = [];
    let reachedGate;
    const gated = new Promise(resolve => reachedGate = resolve);
    const hold = () => new Promise(resolve => { releases.push(resolve); reachedGate(); });
    page.setDefaultTimeout(2500);
    page.on('pageerror', error => errors.push(error.message));
    s.after(() => assert.deepEqual(errors, [], 'no script exception'));
    await page.clock.install();
    await context.route('**/*', async route => {
      const url = new URL(route.request().url());
      if (url.origin !== 'http://newpress-dialog.test' || route.request().method() !== 'GET') return route.abort();
      if (url.pathname === '/') return route.fulfill({ contentType: 'text/html', body: `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><body>
        <button id="ordinary" type="button">普通按钮</button><input id="ordinary-input" aria-label="普通输入"><a id="ordinary-link" href="#ordinary">普通锚点</a>
        <button id="launcher">打开确认</button><dialog id="dialog" data-billing-confirm><h2>确认操作</h2><form>
        <label>备注<input name="draft" value="保留我的草稿"></label><div>${'<p>长内容，关闭按钮始终可见。</p>'.repeat(35)}</div><button type="submit">保存</button></form></dialog>
        <script>window.guardClose=false;window.submits=0;window.runtimeExecutions=0;window.runtimeListeners=0;
        const original=document.addEventListener.bind(document);document.addEventListener=function(type,...args){if(type==='focusin')window.runtimeListeners++;return original(type,...args)};
        launcher.onclick=()=>dialog.showModal();dialog.addEventListener('cancel',e=>{if(window.guardClose)e.preventDefault()});
        dialog.querySelector('form').onsubmit=e=>{e.preventDefault();window.submits++};</script>
        <script src="/core-assets/release/js/newpress-dialogs.js?v=release%2B1"></script></body></html>` });
      if (url.pathname.endsWith('/newpress-dialogs.js')) return route.fulfill({ contentType: 'text/javascript', body: code.loader });
      const style = url.pathname.endsWith('/newpress-dialogs.css'), runtime = url.pathname.endsWith('/newpress-dialogs-runtime.js');
      if (!style && !runtime) return route.abort();
      requests.push({ style, href: url.href });
      const first = !url.searchParams.has('_np_dialog_retry');
      if (first && failure === (style ? 'style-error' : 'script-error')) {
        // Release after the initiating click finishes, so pointerdown and click
        // cannot accidentally straddle a fast failure and start two attempts.
        await hold();
        return route.fulfill({ status: 503, body: 'temporarily unavailable' }).catch(() => {});
      }
      if (first && failure === (style ? 'style-hang' : 'script-hang')) await hold();
      if (first && runtime && failure === 'empty-runtime') await hold();
      return route.fulfill({ contentType: style ? 'text/css' : 'text/javascript',
        body: style ? css : first && failure === 'empty-runtime' ? '' : 'window.runtimeExecutions++;' + code.runtime }).catch(() => {});
    });
    await page.goto('http://newpress-dialog.test/', { waitUntil: 'load' });
    const resources = () => page.locator('link[href*="newpress-dialogs.css"], script[src*="newpress-dialogs-runtime.js"]').count();
    const ready = () => page.locator('#dialog[data-public-dialog] .np-dialog-close').waitFor({ timeout: 2500 });
    const reopen = async () => { await page.locator('#dialog').evaluate(dialog => dialog.close()); await page.locator('#launcher').click(); };
    const release = () => releases.splice(0).forEach(resolve => resolve());
    return { page, errors, requests, resources, ready, reopen, release, gated };
  }

  for (const [variant, code] of Object.entries(variants)) {
    await t.test(variant + ': ordinary button, input and anchor actions do not fetch dialog presentation', async s => {
      const f = await fixture(s, code);
      await f.page.locator('#ordinary').click();
      await f.page.locator('#ordinary-input').fill('普通中文输入');
      await f.page.keyboard.press('Enter');
      await f.page.locator('#ordinary-link').click();
      await f.page.waitForLoadState('networkidle');
      assert.equal(await f.page.locator('#ordinary-input').inputValue(), '普通中文输入');
      assert.equal(new URL(f.page.url()).hash, '#ordinary');
      const ordinary = { variant, scenario: 'ordinary-controls', dialogAssetsBeforeOpen: await f.resources(), requestsBeforeOpen: f.requests.slice() };
      evidence.push(ordinary);
      assert.equal(ordinary.dialogAssetsBeforeOpen, 0); assert.equal(f.requests.length, 0);
      // Unknown/custom launchers still load when their native dialog opens.
      await f.page.locator('#launcher').click(); await f.ready();
      await f.page.locator('.np-dialog-close').click();
      await f.page.waitForFunction(() => document.activeElement?.id === 'launcher');
      ordinary.requests = f.requests;
    });

    await t.test(variant + ': a declared dialog launcher warms presentation on press before opening', async s => {
      const f = await fixture(s, code);
      await f.page.locator('#launcher').evaluate(button => button.setAttribute('aria-haspopup', 'dialog'));
      const box = await f.page.locator('#launcher').boundingBox();
      await f.page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
      await f.page.mouse.down();
      await f.page.waitForFunction(() => window.NewPressDialogsReady === true);
      assert.equal(await f.page.locator('#dialog').evaluate(dialog => dialog.open), false);
      await f.page.mouse.up();
      await f.page.locator('#dialog').waitFor({ state: 'visible' });
      await f.page.locator('.np-dialog-close').click();
      await f.page.waitForFunction(() => document.activeElement?.id === 'launcher');
      evidence.push({ variant, scenario: 'declared-launcher', requests: f.requests });
    });

    await t.test(variant + ': an input inside an open dialog retries failed presentation', async s => {
      const f = await fixture(s, code, 'style-error');
      await f.page.locator('#launcher').click(); await f.gated; f.release();
      await f.page.waitForFunction(() => !document.querySelector('link[href*="newpress-dialogs.css"]'));
      await f.page.locator('[name=draft]').click(); await f.ready();
      assert.ok(f.requests.some(request => new URL(request.href).searchParams.get('_np_dialog_retry') === '1'));
      assert.equal(await f.page.locator('[name=draft]').inputValue(), '保留我的草稿');
      await f.page.locator('.np-dialog-close').click();
      await f.page.waitForFunction(() => document.activeElement?.id === 'launcher');
      evidence.push({ variant, scenario: 'open-dialog-retry', requests: f.requests });
    });

    await t.test(`${variant}: ordinary DOM updates avoid document scans and inserted open dialogs load`, async s => {
      const f = await fixture(s, code);
      const scans = await f.page.evaluate(async () => {
        const original = document.querySelector;
        let queries = 0;
        document.querySelector = function(selector) {
          if (selector === 'dialog[open]') queries++;
          return original.call(this, selector);
        };
        const panel = document.createElement('section'); document.body.append(panel);
        for (let i = 0; i < 100; i++) { const badge = document.createElement('span'); badge.textContent = String(i); panel.append(badge); }
        await Promise.resolve();
        for (const badge of panel.children) badge.textContent += ' unread';
        await Promise.resolve();
        document.querySelector = original;
        return queries;
      });
      assert.equal(scans, 0, 'unrelated changes must not query the whole document');
      assert.equal(await f.resources(), 0);
      await f.page.evaluate(() => {
        const section = document.createElement('section');
        section.innerHTML = '<dialog open id="inserted-dialog" data-billing-confirm><h2>异步提示</h2><p>保留可见内容</p></dialog>';
        document.body.append(section);
      });
      await f.page.locator('#inserted-dialog[data-public-dialog] .np-dialog-close').waitFor();
      assert.equal(f.requests.filter(request => !request.style).length, 1);
      evidence.push({ variant, scenario: 'subtree-mutations', documentScans: scans, requests: f.requests });
    });

    await t.test(`${variant}: successful lazy load retains native cancel guards, draft and focus`, async s => {
      const f = await fixture(s, code);
      assert.equal(await f.resources(), 0, 'quiet pages have no dialog presentation requests');
      await f.page.locator('#launcher').click(); await f.ready();
      await f.page.locator('[name=draft]').fill('尚未提交的中文备注');
      const close = f.page.locator('.np-dialog-close'), box = await close.boundingBox();
      assert.ok(box && box.width >= 44 && box.height >= 44 && box.y >= 0 && box.y + box.height <= 641);
      await f.page.locator('.np-dialog-body').evaluate(body => body.scrollTop = body.scrollHeight);
      assert.ok(Math.abs((await close.boundingBox()).y - box.y) < 1);
      await f.page.evaluate(() => window.guardClose = true);
      await close.click(); assert.equal(await f.page.locator('#dialog').evaluate(dialog => dialog.open), true);
      await f.page.evaluate(() => window.guardClose = false); await close.click();
      await f.page.waitForFunction(() => document.activeElement?.id === 'launcher');
      assert.equal(await f.page.locator('[name=draft]').inputValue(), '尚未提交的中文备注');
      assert.equal(await f.page.evaluate(() => window.submits), 0);
      await f.page.locator('#launcher').click(); await f.ready();
      await f.page.keyboard.press('Escape');
      await f.page.waitForFunction(() => !document.querySelector('#dialog').open);
      assert.equal(f.requests.filter(request => !request.style).length, 1);
      if (process.env.NEWPRESS_DIALOG_EVIDENCE_DIR) {
        await f.page.locator('#launcher').click(); await f.ready();
        const directory = path.resolve(process.env.NEWPRESS_DIALOG_EVIDENCE_DIR); fs.mkdirSync(directory, { recursive: true });
        await f.page.screenshot({ path: path.join(directory, `${engine}-${variant}-dialog-mobile.png`) });
      }
      evidence.push({ variant, scenario: 'native-interaction', requests: f.requests });
    });

    for (const failure of ['style-hang', 'script-hang', 'empty-runtime', 'style-error', 'script-error']) {
      await t.test(`${variant}: ${failure} permits an explicit retry`, async s => {
        const f = await fixture(s, code, failure);
        try {
          const asset = failure.startsWith('style') ? 'newpress-dialogs.css' : 'newpress-dialogs-runtime.js';
          const requested = f.page.waitForRequest(request => request.url().includes(asset));
          await f.page.locator('#launcher').click(); await requested; await f.gated;
          if (failure.endsWith('hang')) { await f.page.clock.fastForward(15001); assert.equal(await f.resources(), 0, 'expired attempt releases both assets'); }
          else { f.release(); await f.page.waitForFunction(() => !document.querySelector('link[href*="newpress-dialogs.css"],script[src*="newpress-dialogs-runtime.js"]')); }
          const before = f.requests.length;
          await f.page.clock.fastForward(15001);
          assert.equal(f.requests.length, before, 'no automatic retry loop');
          await f.reopen(); await f.ready();
          assert.ok(f.requests.some(request => new URL(request.href).searchParams.get('_np_dialog_retry') === '1'));
          f.release();
          if (failure === 'script-hang') await f.page.waitForFunction(() => window.runtimeExecutions === 2);
          assert.equal(await f.page.evaluate(() => window.runtimeListeners), 1);
          assert.equal(await f.page.locator('#dialog > .np-dialog-header').count(), 1);
          assert.equal(await f.page.locator('[name=draft]').inputValue(), '保留我的草稿');
          await f.page.locator('.np-dialog-close').click();
          await f.page.waitForFunction(() => document.activeElement?.id === 'launcher');
          evidence.push({ variant, scenario: failure, requests: f.requests, runtimeExecutions: await f.page.evaluate(() => window.runtimeExecutions) });
        } finally { f.release(); }
      });
    }

    await t.test(`${variant}: duplicate runtime execution leaves one dialog owner`, async s => {
      const f = await fixture(s, code);
      await f.page.locator('#launcher').click(); await f.ready();
      await f.page.addScriptTag({ content: code.runtime });
      assert.equal(await f.page.evaluate(() => window.runtimeListeners), 1);
      assert.equal(await f.page.locator('#dialog > .np-dialog-header').count(), 1);
      await f.page.locator('.np-dialog-close').click();
      await f.page.waitForFunction(() => document.activeElement?.id === 'launcher');
      assert.equal(await f.page.evaluate(() => document.documentElement.classList.contains('np-dialog-open')), false);
      evidence.push({ variant, scenario: 'duplicate-runtime' });
    });
  }
});

test.after(() => {
  if (!process.env.NEWPRESS_DIALOG_EVIDENCE_DIR) return;
  const directory = path.resolve(process.env.NEWPRESS_DIALOG_EVIDENCE_DIR); fs.mkdirSync(directory, { recursive: true });
  fs.writeFileSync(path.join(directory, `${engine}-${baseline ? 'before' : 'after'}-results.json`), JSON.stringify(evidence, null, 2));
});
