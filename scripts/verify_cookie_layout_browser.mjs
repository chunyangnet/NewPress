// Shared consent-controller acceptance on a real non-home article page.
import assert from 'node:assert/strict';
import { readFile, writeFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { chromium, firefox, webkit } from 'playwright';
import { compileFrontendEntry } from './frontend_entries.mjs';

const directory = resolve(process.argv[2]);
const fixture = JSON.parse(await readFile(resolve(directory, 'fixture.json'), 'utf8'));
const engines = { chromium, firefox, webkit }, evidence = [];
const source = (await compileFrontendEntry('cookie-consent', { minify: false })).code;
try {
  for (const name of process.argv[3] ? [process.argv[3]] : Object.keys(engines)) {
    const browser = await engines[name].launch();
    try {
      for (const style of ['classic', 'liquid-glass', 'renewed']) for (const width of [1280, 390]) for (const variant of ['generated', 'typescript']) {
        const context = await browser.newContext({ viewport: { width, height: 900 }, reducedMotion: 'reduce' });
        const row = { browser: name, style, width, variant, errors: [], writes: [] }; evidence.push(row);
        try {
          assert.equal((await context.request.post(`${fixture.url}/fixture/style/${style}?consent=on`)).status(), 204);
          const page = await context.newPage(); page.setDefaultTimeout(12000);
          page.on('pageerror', error => row.errors.push(error.message));
          await page.route('**/*', route => {
            const request = route.request(), url = new URL(request.url());
            if (!['GET', 'HEAD'].includes(request.method())) { row.writes.push(url.href); return route.abort(); }
            assert.equal(url.origin, fixture.url);
            if (variant === 'typescript' && url.pathname.endsWith('/cookie-consent.js')) return route.fulfill({ contentType: 'application/javascript', body: source });
            return route.continue();
          });
          assert.equal((await page.goto(fixture.url + '/posts/browser-story')).status(), 200);
          await page.waitForLoadState('networkidle');
          await page.locator('[data-cookie-consent]').waitFor({ state: 'visible' });
          const geometry = () => page.evaluate(async () => {
            await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
            const banner = document.querySelector('[data-cookie-consent]'), box = banner.getBoundingClientRect();
            const nav = document.querySelector('.mobile-bottom-nav')?.getBoundingClientRect();
            const tools = document.querySelector('.floating-tools')?.getBoundingClientRect();
            const root = getComputedStyle(document.documentElement);
            return { measured: banner.hasAttribute('data-cookie-measuring'), hidden: banner.hidden,
              expectedHeight: banner.hidden ? 0 : Math.ceil(box.height), height: parseFloat(root.getPropertyValue('--cookie-consent-height')),
              expectedOffset: nav?.height ? Math.max(0, innerHeight - nav.top) + 10 : 0, offset: parseFloat(root.getPropertyValue('--cookie-nav-offset')),
              spaceHidden: document.querySelector('[data-cookie-space]').hidden,
              banner: box.toJSON(), nav: nav?.toJSON(), tools: tools?.toJSON(),
            };
          });
          const check = data => {
            assert.equal(data.measured, false);
            assert.equal(data.height, data.expectedHeight);
            assert.equal(data.offset, data.expectedOffset);
            assert.equal(data.hidden, data.spaceHidden);
            if (!data.hidden && width === 390 && data.nav?.height) assert.ok(data.banner.bottom <= data.nav.top - 9);
          };
          row.initial = await geometry(); check(row.initial);
          await page.locator('[data-cookie-consent] [data-cookie-reject]').click();
          row.rejected = await geometry(); check(row.rejected);
          assert.equal(row.rejected.hidden, true);
          assert.equal(await page.evaluate(() => window.NewPressCookieConsent.allowsAnalytics()), false);
          await page.locator('footer [data-cookie-open]').click();
          await page.locator('[data-cookie-dialog][open]').waitFor();
          await page.locator('[data-cookie-analytics]').check();
          await page.locator('[data-cookie-save]').click();
          assert.equal(await page.evaluate(() => window.NewPressCookieConsent.allowsAnalytics()), true);
          row.accepted = await geometry(); check(row.accepted);
          assert.deepEqual(row.errors, []); assert.deepEqual(row.writes, []);
          row.passed = true;
          console.log(`${name} ${style} ${width} ${variant}: article consent positioning, reject and settings save passed.`);
        } catch (error) { row.failure = String(error.stack || error); throw error; }
        finally { await context.close(); await writeFile(resolve(directory, 'cookie-layout.json'), JSON.stringify(evidence, null, 2) + '\n'); }
      }
    } finally { await browser.close(); }
  }
} finally {
  assert.equal((await fetch(`${fixture.url}/fixture/style/classic?consent=${fixture.cookie_consent_enabled ? 'on' : 'off'}`, { method: 'POST' })).status, 204);
}
