import assert from 'node:assert/strict';
import { readFile, writeFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { chromium, firefox, webkit } from 'playwright';
import { homeCSSCandidate } from './home_css_candidate.mjs';

const directory = resolve(process.argv[2]);
const candidates = await homeCSSCandidate(directory);
const fixture = JSON.parse(await readFile(resolve(directory, 'fixture.json'), 'utf8'));
if (!process.env.NEWPRESS_HOME_CSS_BASELINE) throw new Error('Set NEWPRESS_HOME_CSS_BASELINE to the saved CSS baseline.');
const engines = { chromium, firefox, webkit };
const selected = process.argv[3] ? [process.argv[3]] : Object.keys(engines);
const originals = new Map();
for (const file of ['chunnel-home.css', 'chunnel-home-glass.css']) {
  originals.set(file, await readFile(resolve(process.env.NEWPRESS_HOME_CSS_BASELINE, 'themes/chunnel/assets/css', file)));
}
const evidence = [];
for (const name of selected) {
  const browser = await engines[name].launch();
  const errors = [], writes = [], failedAssets = [];
  try {
    for (const style of ['classic', 'liquid-glass']) for (const width of [1280, 390]) {
      const pair = [];
      for (const baseline of [true, false]) {
        const context = await browser.newContext({ javaScriptEnabled: false, viewport: { width, height: 900 }, reducedMotion: 'reduce' });
        try {
          assert.equal((await context.request.post(fixture.url + '/fixture/style/' + style)).status(), 204);
          const page = await context.newPage();
          page.setDefaultTimeout(12000);
          page.on('pageerror', error => errors.push(error.message));
          page.on('response', response => { if (response.status() >= 400) failedAssets.push({ url: response.url(), status: response.status() }); });
          await page.route('**/*', async route => {
            const request = route.request(), url = new URL(request.url());
            if (!['GET', 'HEAD'].includes(request.method())) { writes.push(request.url()); return route.abort(); }
            if (url.origin !== fixture.url) return route.abort('blockedbyclient');
            const file = url.pathname.split('/').pop();
            if (baseline && request.isNavigationRequest() && url.pathname === '/') {
              const response = await route.fetch(), body = await response.text();
              const home = /href="([^"]+\/css\/chunnel-home(?:-glass)?(?:-reading)?(?:-consent)?\.css[^\"]*)"/.exec(body);
              assert.ok(home, 'Homepage baseline stylesheet must be present');
              const name = /chunnel-home(?:-glass)?(?:-reading)?(?:-consent)?\.css/;
              const appearance = home[1].replace(name, 'chunnel-color-mode.css');
              let restored = body.replace('</head>', '<link rel="stylesheet" href="' + appearance + '"></head>');
              if (home[1].includes('-consent.css')) restored = restored.replace(/<link rel="stylesheet" href="[^"]*\/theme-settings\.css[^"]*">/, '<link rel="stylesheet" href="' + home[1].replace(name, 'cookie-consent.css') + '">$&');
              return route.fulfill({ response, body: restored });
            }
            if (baseline && /^chunnel-home(?:-glass)?(?:-reading)?(?:-consent)?\.css$/.test(file)) return route.fulfill({ contentType: 'text/css', body: originals.get(file.includes('-glass') ? 'chunnel-home-glass.css' : 'chunnel-home.css') });
            if (baseline && originals.has(file)) return route.fulfill({ contentType: 'text/css', body: originals.get(file) });
            if (!baseline && candidates.has(file)) return route.fulfill({ contentType: 'text/css', body: candidates.get(file) });
            return route.continue();
          });
          assert.equal((await page.goto(fixture.url + '/', { waitUntil: 'networkidle' })).status(), 200);
          assert.equal(await page.locator('main').isVisible(), true);
          assert.equal(await page.locator('[data-home-feed-error]').count(), 1);
          assert.equal(await page.locator('[data-home-feed-error]').isVisible(), false, 'An optional-loader error must remain hidden without JavaScript.');
          // Inspect offscreen cards after they have actually painted. WebKit
          // can otherwise expose unstylized inherited values for lazy images.
          const height = await page.evaluate(() => document.documentElement.scrollHeight);
          for (let top = 0; top < height; top += 700) {
            await page.evaluate(top => scrollTo(0, top), top);
            await page.waitForTimeout(40);
          }
          await page.evaluate(() => scrollTo(0, 0));
          await page.waitForLoadState('networkidle');
          // Firefox suspends page-world promise callbacks when scripting is
          // disabled. Poll from the driver, then inspect synchronously.
          const fontDeadline = Date.now() + 12000;
          while (await page.evaluate(() => document.fonts.status) !== 'loaded') {
            if (Date.now() >= fontDeadline) throw new Error('No-JS fonts did not finish loading.');
            await new Promise(resolve => setTimeout(resolve, 50));
          }
          // Capture the painted document before querying computed values. In
          // WebKit with scripting disabled, offscreen inherited-style caches
          // can otherwise still describe a pre-stylesheet render.
          await page.screenshot({ path: resolve(directory, name + '-' + style + '-' + width + (baseline ? '-before-full.png' : '-after-full.png')), fullPage: true });
          const values = await page.evaluate(() => {
            // Invalidate only inherited style caches, without changing a used
            // property. WebKit may otherwise return initial values for some
            // descendants even after it painted the correct no-script page.
            document.documentElement.style.setProperty('--newpress-audit-style-flush', '1');
            const props = ['display', 'position', 'color', 'backgroundColor', 'fontFamily', 'fontSize', 'fontWeight', 'lineHeight', 'borderTopWidth', 'borderTopLeftRadius', 'boxShadow'];
            return [...document.querySelectorAll('.site-header, .site-header *, main, main *, .mobile-bottom-nav, .mobile-bottom-nav *')]
              .filter(node => node.getClientRects().length && getComputedStyle(node).visibility !== 'hidden')
              .map(node => {
                const rect = node.getBoundingClientRect(), css = getComputedStyle(node);
                return { tag: node.tagName, class: node.getAttribute('class'), rect: [rect.x, rect.y, rect.width, rect.height].map(n => Math.round(n * 10) / 10),
                  styles: Object.fromEntries(props.map(prop => [prop, css[prop]])) };
              });
          });
          assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth + 1), false);
          if (!baseline) await page.screenshot({ path: resolve(directory, name + '-' + style + '-' + width + '-nojs.png') });
          pair.push(values);
        } finally { await context.close(); }
      }
      try { assert.deepEqual(pair[1], pair[0]); }
      catch (error) {
        await writeFile(resolve(directory, name + '-' + style + '-' + width + '-difference.json'), JSON.stringify({ before: pair[0], after: pair[1] }, null, 2));
        throw error;
      }
      evidence.push({ browser: name, style, width, javascript: false, inspectedNodes: pair[1].length, exactStyleMatch: true });
      console.log(name + ': ' + style + ' ' + width + ': no-JS layout and controls match the saved baseline.');
    }
    assert.deepEqual(errors, []); assert.deepEqual(writes, []); assert.deepEqual(failedAssets, []);
  } finally {
    await writeFile(resolve(directory, name + '-nojs.json'), JSON.stringify({ evidence: evidence.filter(row => row.browser === name), errors, writes, failedAssets }, null, 2));
    await browser.close();
  }
}
await writeFile(resolve(directory, 'nojs-acceptance.json'), JSON.stringify({ evidence }, null, 2));
