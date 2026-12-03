const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { chromium, firefox, webkit } = require('playwright');
const { compile } = require('./helpers/typescript.cjs');

const baseline = process.env.NEWPRESS_PRESENTATION_BASELINE_DIR;
const variants = baseline ? { before: {
  feedback: fs.readFileSync(path.join(baseline, 'feedback-before.js'), 'utf8'),
  dialog: fs.readFileSync(path.join(baseline, 'dialogs-before.js'), 'utf8'),
  home: fs.readFileSync(path.join(baseline, 'home-before.js'), 'utf8'),
} } : {
  TypeScript: { feedback: compile('frontend/shared/feedback-loader.ts'), dialog: compile('frontend/shared/public-dialogs-loader.ts'), home: compile('frontend/themes/chunnel/home-entry.ts') },
  generated: {
    feedback: fs.readFileSync('internal/coreui/assets/js/newpress-feedback-loader.js', 'utf8'),
    dialog: fs.readFileSync('internal/coreui/assets/js/newpress-dialogs.js', 'utf8'),
    home: fs.readFileSync('themes/chunnel/assets/js/chunnel-home.js', 'utf8'),
  },
};
const runtimes = Object.fromEntries(['feedback', 'dialog'].map(kind => [kind, fs.readFileSync(`internal/coreui/assets/js/newpress-${kind === 'dialog' ? 'dialogs-runtime' : 'feedback'}.js`, 'utf8')]));
const styles = Object.fromEntries(['feedback', 'dialog'].map(kind => [kind, fs.readFileSync(`internal/coreui/assets/css/newpress-${kind === 'dialog' ? 'dialogs' : 'feedback'}.css`, 'utf8')]));
const engine = process.env.NEWPRESS_PRESENTATION_BROWSER || 'chromium';
const directory = process.env.NEWPRESS_PRESENTATION_EVIDENCE_DIR;
const evidence = [];

test(`presentation initialization before a deferred script load event (${engine})`, async t => {
  const browser = await ({ chromium, firefox, webkit }[engine]).launch();
  t.after(() => browser.close());
  for (const [variant, entries] of Object.entries(variants)) for (const entry of ['feedback', 'dialog', 'home']) {
    await t.test(`${variant}: ${entry} keeps ready CSS and completes its handoff exactly once`, async s => {
      const context = await browser.newContext({ viewport: { width: 390, height: 640 }, reducedMotion: 'reduce' });
      s.after(() => context.close());
      const page = await context.newPage(), errors = [], requests = [];
      page.on('pageerror', error => errors.push(error.message));
      page.setDefaultTimeout(4000);
      await page.clock.install();
      await context.route('**/*', async route => {
        const url = new URL(route.request().url());
        if (url.origin !== 'http://presentation.test' || route.request().method() !== 'GET') return route.abort();
        if (url.pathname === '/') return route.fulfill({ contentType: 'text/html', body: `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><body>
          <button id="launcher">打开确认</button><dialog id="confirm" data-billing-confirm><h2>确认操作</h2><form>
          <label>备注<input name="draft" value="保留中文草稿"></label><button type="submit">保存</button></form></dialog>
          <script>window.delayedLoads=[];window.executions={};window.guardClose=false;window.submits=0;
          const confirmDialog=document.getElementById('confirm');
          launcher.onclick=()=>confirmDialog.showModal();confirmDialog.addEventListener('cancel',event=>{if(window.guardClose)event.preventDefault()});
          confirmDialog.querySelector('form').onsubmit=event=>{event.preventDefault();window.submits++};</script>
          <script src="/${entry === 'home' ? 'theme/js/chunnel-home.js' : `core/js/newpress-${entry === 'dialog' ? 'dialogs' : 'feedback-loader'}.js`}" ${entry === 'home' ? 'data-home-entry data-newpress-feedback="/core/js/newpress-feedback-loader.js"' : ''}></script>
          </body></html>` });
        if (url.pathname === '/api/v1/social/session') return route.fulfill({ json: { authenticated: false } });
        const loaders = { '/core/js/newpress-feedback-loader.js': entries.feedback, '/core/js/newpress-dialogs.js': entries.dialog, '/theme/js/chunnel-home.js': entries.home };
        if (loaders[url.pathname]) return route.fulfill({ contentType: 'text/javascript', body: loaders[url.pathname] });
        const kind = url.pathname.includes('dialogs') ? 'dialog' : 'feedback';
        const css = url.pathname.endsWith('.css');
        requests.push({ kind, css, path: url.pathname });
        if (css) return route.fulfill({ contentType: 'text/css', body: styles[kind] });
        if (!url.pathname.endsWith(kind === 'dialog' ? '/newpress-dialogs-runtime.js' : '/newpress-feedback.js')) return route.abort();
        // Hold only the loader's event callback. The real runtime and CSS run
        // in the browser; its real 15-second deadline is advanced after ready.
        return route.fulfill({ contentType: 'text/javascript', body: `window.delayedLoads.push(document.currentScript.onload);document.currentScript.onload=null;window.executions[${JSON.stringify(kind)}]=(window.executions[${JSON.stringify(kind)}]||0)+1;` + runtimes[kind] });
      });
      await page.goto('http://presentation.test/');
      const hasFeedback = entry !== 'dialog', hasDialog = entry !== 'feedback';
      if (hasFeedback) await page.evaluate(() => {
        const cancelled = window.NewPressFeedback.show('已取消的提示'); cancelled.dismiss();
        window.retainedNotice = window.NewPressFeedback.show('需要保留的提示', 'error');
      });
      if (hasDialog) await page.locator('#launcher').click();
      await page.waitForFunction(({ hasFeedback, hasDialog }) => (!hasFeedback || window.NewPressFeedback?.ready) && (!hasDialog || window.NewPressDialogsReady), { hasFeedback, hasDialog });
      const before = await page.locator('link[rel=stylesheet]').count();
      await page.clock.fastForward(15001);
      assert.equal(await page.locator('link[rel=stylesheet]').count(), before, 'the deadline must retain initialized presentation styles');
      assert.equal(await page.locator('link[rel=stylesheet]').evaluateAll(links => links.every(link => !!link.sheet)), true);
      if (hasFeedback) {
        assert.equal(await page.locator('.np-feedback').count(), 1, 'queued notice handoff completes even without the script load callback');
        assert.match(await page.locator('.np-feedback').innerText(), /需要保留的提示/);
        assert.doesNotMatch(await page.locator('.np-feedback').innerText(), /已取消的提示/);
      }
      await page.evaluate(() => { for (const load of window.delayedLoads) { load(); load(); } });
      if (hasFeedback) assert.equal(await page.locator('.np-feedback').count(), 1, 'late callbacks cannot drain the notice queue twice');
      if (hasDialog) {
        if (directory && variant === 'generated') {
          fs.mkdirSync(directory, { recursive: true });
          await page.screenshot({ path: path.join(directory, `${engine}-${entry}-ready-deadline.png`) });
        }
        const close = page.locator('#confirm .np-dialog-close');
        const box = await close.boundingBox();
        assert.ok(box && box.width >= 44 && box.height >= 44 && box.y >= 0 && box.y + box.height <= 641);
        await page.evaluate(() => window.guardClose = true);
        await close.click();
        assert.equal(await page.locator('#confirm').evaluate(dialog => dialog.open), true);
        await page.evaluate(() => window.guardClose = false);
        await close.click();
        await page.waitForFunction(() => document.activeElement?.id === 'launcher');
        assert.equal(await page.locator('[name=draft]').inputValue(), '保留中文草稿');
        assert.equal(await page.evaluate(() => window.submits), 0);
        // The intentionally persistent error is now a viewport notice after
        // closing the modal. Dismiss it before clicking this minimal fixture's
        // launcher underneath; do not force a click through the notice.
        if (hasFeedback) {
          await page.evaluate(() => window.retainedNotice.dismiss());
          assert.equal(await page.locator('.np-feedback').count(), 0);
        }
        await page.locator('#launcher').click();
        await page.locator('#confirm').waitFor({ state: 'visible' });
        await page.keyboard.press('Escape');
        await page.waitForFunction(() => !document.querySelector('#confirm').open && document.activeElement?.id === 'launcher');
        assert.equal(await page.locator('#confirm > .np-dialog-header').count(), 1);
      }
      if (hasFeedback) {
        await page.evaluate(() => window.retainedNotice.dismiss());
        assert.equal(await page.locator('.np-feedback').count(), 0);
      }
      const executions = await page.evaluate(() => window.executions);
      for (const count of Object.values(executions)) assert.equal(count, 1);
      assert.equal(requests.length, Number(hasFeedback) * 2 + Number(hasDialog) * 2);
      assert.deepEqual(errors, []);
      evidence.push({ variant, entry, requests, executions, errors, deferredEvent: 'script.onload callback', deadlineAdvancedMS: 15001 });
    });
  }
});

test.after(() => {
  if (!directory) return;
  fs.mkdirSync(directory, { recursive: true });
  fs.writeFileSync(path.join(directory, `${engine}-${baseline ? 'before' : 'after'}.json`), JSON.stringify({
    limitation: 'The onload handler is deliberately delayed to isolate execution-to-load ordering; this does not claim natural reproduction frequency.', evidence,
  }, null, 2));
});
