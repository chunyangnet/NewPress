const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { chromium, firefox, webkit } = require('playwright');
const { compile } = require('./helpers/typescript.cjs');

const engine = process.env.NEWPRESS_FEEDBACK_RETRY_BROWSER || 'chromium';
const baseline = process.env.NEWPRESS_FEEDBACK_RETRY_BASELINE;
const variants = baseline ? {
  generated: fs.readFileSync(path.join(baseline, 'internal/coreui/assets/js/newpress-feedback-loader.js'), 'utf8'),
  home: fs.readFileSync(path.join(baseline, 'themes/chunnel/assets/js/chunnel-home.js'), 'utf8'),
} : {
  source: compile('frontend/shared/feedback-loader.ts'),
  generated: fs.readFileSync('internal/coreui/assets/js/newpress-feedback-loader.js', 'utf8'),
  home: fs.readFileSync('themes/chunnel/assets/js/chunnel-home.js', 'utf8'),
};
const runtime = fs.readFileSync('internal/coreui/assets/js/newpress-feedback.js', 'utf8');
const css = fs.readFileSync('internal/coreui/assets/css/newpress-feedback.css', 'utf8');
const cases = ['cleared', 'hidden', 'removed', 'corrected-tone', 'display-none', 'silent', 'remaining-error', 'explicit-notice'];
const evidence = [];
const settled = page => page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));

test(`feedback retries only current errors or retained notices (${engine})`, async t => {
  const browser = await ({ chromium, firefox, webkit }[engine]).launch();
  t.after(() => browser.close());
  t.after(() => {
    const report = process.env.NEWPRESS_FEEDBACK_RETRY_REPORT;
    if (report) { fs.mkdirSync(path.dirname(report), { recursive: true }); fs.writeFileSync(report, JSON.stringify({ engine, evidence }, null, 2) + '\n'); }
  });
  for (const [variant, entry] of Object.entries(variants)) for (const scenario of cases) {
    await t.test(`${variant}: ${scenario}`, async s => {
      const context = await browser.newContext({ viewport: { width: 390, height: 640 }, reducedMotion: 'reduce' });
      s.after(() => context.close());
      const page = await context.newPage(), errors = [], requests = [];
      const row = { variant, scenario, errors, requests };
      evidence.push(row);
      page.setDefaultTimeout(4000);
      page.on('pageerror', error => errors.push(error.message));
      let available = false;
      await context.route('**/*', route => {
        const url = new URL(route.request().url());
        if (url.origin !== 'http://feedback-retry.test' || route.request().method() !== 'GET') return route.abort();
        if (url.pathname === '/') return route.fulfill({ contentType: 'text/html', body: `<!doctype html><html><head><meta charset="utf-8"></head><body>
          <section id="region"><p id="problem" data-tone="error"></p></section>
          <p id="other" data-tone="error"></p><button id="ordinary" type="button">普通操作</button><label>草稿<input value="保留中文草稿"></label>
          <script src="/${variant === 'home' ? 'theme/js/chunnel-home.js' : 'core/js/newpress-feedback-loader.js'}" ${variant === 'home' ? 'data-home-entry data-newpress-feedback="/core/js/newpress-feedback-loader.js"' : ''}></script>
        </body></html>` });
        if (url.pathname === '/api/v1/social/session') return route.fulfill({ json: { authenticated: false } });
        if (/\/(?:chunnel-home|newpress-feedback-loader)\.js$/.test(url.pathname)) return route.fulfill({ contentType: 'text/javascript', body: entry });
        requests.push({ pathname: url.pathname, query: url.search, available });
        if (url.pathname === '/core/css/newpress-feedback.css') return route.fulfill(available ? { contentType: 'text/css', body: css } : { status: 503, body: '' });
        if (url.pathname === '/core/js/newpress-feedback.js') return route.fulfill({ contentType: 'text/javascript', body: runtime });
        return route.abort();
      });
      await page.goto('http://feedback-retry.test/');
      const firstAttempt = page.waitForResponse(response => new URL(response.url()).pathname.endsWith('/newpress-feedback.css'));
      await page.locator('#problem').evaluate(node => { node.textContent = '上一次错误'; });
      await firstAttempt;
      await page.waitForFunction(() => !document.querySelector('link[href*="newpress-feedback.css"]'));
      assert.equal(requests.length, 1);
      await page.evaluate(scenario => {
        const problem = document.querySelector('#problem');
        if (scenario === 'hidden') problem.hidden = true;
        else if (scenario === 'removed') problem.remove();
        else if (scenario === 'corrected-tone') problem.dataset.tone = 'success';
        else if (scenario === 'display-none') document.querySelector('#region').style.display = 'none';
        else if (scenario === 'silent') problem.setAttribute('data-feedback-silent', '');
        else problem.textContent = '';
      }, scenario);
      await settled(page);
      if (scenario === 'remaining-error') {
        const next = page.waitForResponse(response => new URL(response.url()).pathname.endsWith('/newpress-feedback.css'));
        await page.locator('#other').evaluate(node => { node.textContent = '另一项仍有效的错误'; });
        await next;
        await page.waitForFunction(() => !document.querySelector('link[href*="newpress-feedback.css"]'));
      }
      if (scenario === 'explicit-notice') {
        const next = page.waitForResponse(response => new URL(response.url()).pathname.endsWith('/newpress-feedback.css'));
        await page.evaluate(() => {
          const dismissed = window.NewPressFeedback.show('已取消的提示'); dismissed.dismiss();
          window.NewPressFeedback.show('仍需送达的提示');
        });
        await next;
        await page.waitForFunction(() => !document.querySelector('link[href*="newpress-feedback.css"]'));
      }
      const before = requests.length;
      available = true;
      // WebKit may blur even an explicitly focused button during a mouse
      // click. Compare the native activation focus with the settled result.
      await page.locator('#ordinary').evaluate(node => node.addEventListener('click', () => { window.nativeActionFocus = document.activeElement.id; }));
      await page.locator('#ordinary').click();
      await page.waitForLoadState('networkidle');
      await settled(page);
      row.extraRequests = requests.length - before;
      row.draft = await page.locator('input').inputValue();
      row.focus = await page.evaluate(() => document.activeElement.id);
      row.nativeActionFocus = await page.evaluate(() => window.nativeActionFocus);
      assert.deepEqual(errors, []);
      assert.equal(row.draft, '保留中文草稿');
      assert.equal(row.focus, row.nativeActionFocus);
      const needed = ['remaining-error', 'explicit-notice'].includes(scenario);
      if (needed) {
        assert.equal(row.extraRequests, 2, 'an actual pending error/notice still retries CSS and runtime');
        assert.equal(await page.locator('.np-feedback').count(), 1);
        const copy = await page.locator('.np-feedback').innerText();
        assert.match(copy, scenario === 'remaining-error' ? /另一项仍有效的错误/ : /仍需送达的提示/);
        assert.doesNotMatch(copy, /上一次错误|已取消的提示/);
      }
      assert.equal(row.extraRequests, needed ? 2 : 0, 'a resolved error must not retry on an unrelated action');
      if (!needed) {
        await page.locator('#ordinary').focus();
        await page.keyboard.press('Enter');
        await page.waitForLoadState('networkidle');
        assert.equal(await page.evaluate(() => document.activeElement.id), 'ordinary');
        assert.equal(requests.length, before, 'keyboard activation also leaves resolved errors retired');
        // A later new error still starts presentation after the stale state was retired.
        await page.locator('#other').evaluate(node => { node.textContent = '稍后出现的新错误'; });
        await page.waitForFunction(() => document.querySelector('.np-feedback p')?.textContent === '稍后出现的新错误');
        assert.equal(requests.length, before + 2);
      }
      row.passed = true;
    });
  }
});
