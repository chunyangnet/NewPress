// Real Go homepage and generated assets; only search transport is controlled.
// pagehide/pageshow and IME sequences are dispatched boundary tests, not a claim
// of real BFCache admission or operating-system IME automation.
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFile, writeFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { build, transform } from 'esbuild';
import { minify } from 'terser';
import { chromium, firefox, webkit } from 'playwright';
import { browserTargets, compileFrontendEntry, compileHomeEntry, frontendBanner, frontendEntries, frontendRoot } from './frontend_entries.mjs';

const directory = resolve(process.argv[2]);
const fixture = JSON.parse(await readFile(resolve(directory, 'fixture.json'), 'utf8'));
const engines = { chromium, firefox, webkit };
const selected = process.argv[3] ? [process.argv[3]] : Object.keys(engines);
const beforeLoader = process.env.NEWPRESS_SEARCH_BEFORE_LOADER;
const beforeRuntime = process.env.NEWPRESS_SEARCH_BEFORE_RUNTIME;
const beforeIndex = process.env.NEWPRESS_SEARCH_BEFORE_INDEX;
const variants = beforeLoader ? ['before', 'generated', 'typescript'] : ['generated', 'typescript'];
const assets = new Map(), evidence = [];
for (const variant of variants.filter(value => value !== 'generated')) {
  const codes = new Map();
  for (const consent of [false, true]) {
    const name = consent ? 'home-consent-controller' : 'home-controller';
    let code;
    if (variant === 'before') {
      const entry = frontendEntries.find(item => item.name === name);
      const result = await build({ absWorkingDir: frontendRoot, entryPoints: [entry.source],
        bundle: true, write: false, format: 'iife', platform: 'browser', target: browserTargets,
        minify: false, legalComments: 'none', charset: 'utf8', tsconfig: resolve(frontendRoot, 'tsconfig.frontend.json'),
        define: { 'process.env.NODE_ENV': '"production"' },
        plugins: [{ name: 'saved-search-loader', setup(builder) {
          builder.onLoad({ filter: /home-search-loader\.ts$/ }, async args => ({
            contents: await readFile(beforeLoader, 'utf8'), loader: 'ts', resolveDir: resolve(args.path, '..'),
          }));
        } }],
      });
      const transformed = await transform(result.outputFiles[0].text, { loader: 'js', target: browserTargets, legalComments: 'none', charset: 'utf8' });
      code = frontendBanner + (await minify(transformed.code, { ecma: 2022, compress: { passes: 1 }, mangle: true,
        format: { comments: false, ascii_only: false } })).code + '\n';
      if (beforeIndex) {
        const prior = JSON.parse(await readFile(beforeIndex, 'utf8'));
        const path = `themes/chunnel/assets/js/chunnel-home${consent ? '-consent' : ''}.js`;
        assert.equal(createHash('sha256').update(code).digest('hex'), prior.sourceFiles.find(file => file.path === path).sha256,
          'reconstructed pre-change entry must match the saved accepted hash');
      }
      for (const glass of [false, true]) codes.set(`chunnel-home${glass ? '-glass' : ''}${consent ? '-consent' : ''}.js`, code);
    } else for (const glass of [false, true]) {
      const home = await compileHomeEntry(glass, consent);
      codes.set(home.filename, home.code);
    }
  }
  codes.set('chunnel-home-search.js', variant === 'before'
    ? await readFile(beforeRuntime, 'utf8') : (await compileFrontendEntry('home-search', { minify: false })).code);
  assets.set(variant, codes);
}

const scenarios = [
  ...['outside', 'pagehide', 'overlay', 'submit', 'escape'].flatMap(reason => ['css', 'js'].map(stage => ({ reason, stage }))),
  { reason: 'focusout', stage: 'js' }, { reason: 'inside', stage: 'js' },
  ...['while-composing', 'after-end', 'after-input'].map(arrival => ({ reason: 'composition', stage: 'js', arrival })),
];
const waitHeld = async (page, current) => {
  const deadline = Date.now() + 12000;
  while (!current()) { if (Date.now() > deadline) throw Error('Search asset was not requested'); await page.waitForTimeout(20); }
};
for (const engine of selected) {
  const browser = await engines[engine].launch({ headless: true });
  try {
    for (const variant of variants) for (const [style, width] of [['classic', 1280], ['liquid-glass', 390]]) {
      const context = await browser.newContext({ viewport: { width, height: 900 }, reducedMotion: 'reduce' });
      assert.equal((await context.request.post(fixture.url + '/fixture/style/' + style)).status(), 204);
      try {
        for (const scenario of scenarios) {
          const page = await context.newPage();
          page.setDefaultTimeout(12000);
          const errors = [], writes = [], queries = [];
          let heldCSS, heldJS;
          page.on('pageerror', error => errors.push(error.message));
          const fulfillAsset = route => {
            const code = assets.get(variant)?.get(new URL(route.request().url()).pathname.split('/').pop());
            return code ? route.fulfill({ contentType: 'application/javascript', body: code }) : route.continue();
          };
          await page.route('**/*', async route => {
            const request = route.request(), url = new URL(request.url());
            if (!['GET', 'HEAD'].includes(request.method())) {
              writes.push(request.method() + ' ' + url.pathname); return route.fulfill({ status: 409, body: '' });
            }
            if (/chunnel-home-search(?:-glass)?\.css$/.test(url.pathname)) { heldCSS = route; return; }
            if (url.pathname.endsWith('/chunnel-home-search.js')) { heldJS = route; return; }
            if (url.pathname === '/api/v1/posts' && url.searchParams.has('q')) {
              queries.push(url.searchParams.get('q'));
              return route.fulfill({ contentType: 'application/json', body: JSON.stringify({
                items: [{ slug: 'search-loading-audit', title: queries.at(-1) + '文章' }], total: 1,
              }) });
            }
            return fulfillAsset(route);
          });
          const row = { engine, variant, style, width, ...scenario, errors, writes, queries };
          evidence.push(row);
          try {
            await page.goto(fixture.url + '/');
            await page.waitForLoadState('networkidle');
            const input = page.locator('[data-search-input]'), form = page.locator('[data-search-box]');
            if (!await input.isVisible()) await page.locator('.header-search-toggle').click();
            await input.fill('保留关键词'); await waitHeld(page, () => heldCSS);
            if (variant !== 'before') {
              // Hold the stylesheet response until the browser has requested both assets.
              await waitHeld(page, () => heldJS);
              if (scenario.stage === 'css') {
                await fulfillAsset(heldJS); heldJS = null;
                await page.waitForFunction(() => typeof window.ChunnelHomeSearch === 'function');
                assert.equal(await input.getAttribute('role'), null);
                assert.equal(await page.locator('#quick-search-results').count(), 0);
                assert.deepEqual(queries, []);
              }
            }
            if (scenario.stage === 'js') { await heldCSS.continue(); heldCSS = null; await waitHeld(page, () => heldJS); }
            await page.evaluate(() => {
              const outside = document.createElement('button'); outside.id = 'search-audit-outside'; outside.textContent = '外部区域';
              outside.style.cssText = 'position:fixed;bottom:120px;right:10px;z-index:99999';
              outside.addEventListener('pointerdown', event => event.preventDefault()); document.body.append(outside);
            });
            if (scenario.reason === 'composition') await input.evaluate(node => {
              node.dispatchEvent(new CompositionEvent('compositionstart', { bubbles: true })); node.value = 'zhong';
              node.dispatchEvent(new InputEvent('input', { bubbles: true, isComposing: true }));
            });
            if (['outside', 'composition'].includes(scenario.reason)) await page.locator('#search-audit-outside').click();
            if (scenario.reason === 'focusout') await page.locator('#search-audit-outside').focus();
            if (scenario.reason === 'pagehide') await page.evaluate(() => {
              window.dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true }));
              window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }));
            });
            if (scenario.reason === 'overlay') await page.evaluate(() => document.dispatchEvent(new CustomEvent('chunnel:overlay', { detail: { open: true } })));
            if (scenario.reason === 'submit') {
              row.nativeSubmissionAllowed = await form.evaluate(node => {
                let allowed;
                node.addEventListener('submit', event => {
                  allowed = !event.defaultPrevented;
                  // Observe the product's decision, then retain this document
                  // so late resource completion can be tested in every engine.
                  event.preventDefault();
                }, { once: true });
                node.requestSubmit(); return allowed;
              });
              assert.equal(row.nativeSubmissionAllowed, true);
            }
            if (scenario.reason === 'escape') await input.press('Escape');
            if (scenario.reason === 'inside') {
              await input.click();
              await page.evaluate(() => document.dispatchEvent(new CustomEvent('chunnel:overlay', { detail: { open: false } })));
            }
            row.focusAfterDismissal = await input.evaluate(node => node === document.activeElement);
            if (['outside', 'overlay', 'submit', 'composition', 'inside'].includes(scenario.reason)) assert.equal(row.focusAfterDismissal, true);
            if (scenario.reason === 'focusout') assert.equal(row.focusAfterDismissal, false);
            const release = async () => {
              if (heldCSS) {
                await heldCSS.continue(); heldCSS = null;
                if (variant === 'before') await waitHeld(page, () => heldJS);
              }
              if (heldJS) { await fulfillAsset(heldJS); heldJS = null; }
              await page.waitForFunction(() => window.ChunnelSearchReady === true);
              await page.waitForFunction(() => !document.querySelector('[data-search-box]').hasAttribute('aria-busy'));
            };
            const endComposition = () => input.evaluate(node => {
              node.value = '中文'; node.dispatchEvent(new CompositionEvent('compositionend', { bubbles: true, data: '中文' }));
            });
            const trailingInput = () => input.evaluate(node => node.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertText' })));
            if (scenario.reason === 'composition') {
              await input.evaluate(node => { node.value = 'zhongwen'; node.dispatchEvent(new InputEvent('input', { bubbles: true, isComposing: true })); });
              if (scenario.arrival === 'while-composing') await release();
              await endComposition();
              if (scenario.arrival === 'after-end') await release();
              await trailingInput();
              if (scenario.arrival === 'after-input') await release();
            } else await release();
            await page.waitForTimeout(350);
            row.afterArrival = { hidden: await page.locator('.search-preview').evaluate(node => node.hidden),
              queries: queries.length, value: await input.inputValue() };
            assert.equal(row.afterArrival.value, scenario.reason === 'composition' ? '中文' : '保留关键词');
            const canceled = scenario.reason !== 'inside';
            row.cancellationRespected = row.afterArrival.hidden === canceled && row.afterArrival.queries === (canceled ? 0 : 1);
            if (variant !== 'before') assert.equal(row.cancellationRespected, true, JSON.stringify(row));
            if (scenario.reason === 'composition') {
              await input.evaluate(node => {
                node.dispatchEvent(new CompositionEvent('compositionstart', { bubbles: true })); node.value = '新的中文';
                node.dispatchEvent(new InputEvent('input', { bubbles: true, isComposing: true }));
                node.dispatchEvent(new CompositionEvent('compositionend', { bubbles: true, data: '新的中文' }));
              });
            } else {
              if (!await input.isVisible()) await page.locator('.header-search-toggle').click();
              await input.fill('新的明确输入');
            }
            await page.waitForFunction(() => document.querySelector('.search-preview-result'));
            await page.waitForFunction(expected => document.querySelector('.search-preview-result').textContent.includes(expected),
              scenario.reason === 'composition' ? '新的中文' : '新的明确输入');
            row.freshQueryWorks = queries.at(-1) === (scenario.reason === 'composition' ? '新的中文' : '新的明确输入');
            assert.equal(row.freshQueryWorks, true); assert.deepEqual(errors, []); assert.deepEqual(writes, []);
            if (variant === 'generated' && scenario.reason === 'outside' && scenario.stage === 'js') {
              await page.screenshot({ path: resolve(directory, `${engine}-${style}-${width}-search-reopened.png`) });
            }
          } finally { await page.close(); }
        }
      } finally { await context.close(); }
      console.log(`${engine} ${variant} ${style}: ${scenarios.length} delayed search cases checked`);
    }
  } finally {
    await browser.close();
    await writeFile(resolve(directory, 'search-loading.json'), JSON.stringify({ evidence,
      boundaries: 'Synthetic IME and persisted page events; real DOM focus/pointer/keyboard and real homepage/assets.' }, null, 2) + '\n');
  }
}
if (beforeLoader) assert.ok(evidence.some(row => row.variant === 'before' && !row.cancellationRespected), 'saved old entry must reproduce the failure');
