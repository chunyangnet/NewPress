// Local lab observations, not field Core Web Vitals or a sustained frame-rate claim.
// Uses the same disposable Go homepage fixture as the functional acceptance.
import assert from 'node:assert/strict';
import { readFile, writeFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { chromium } from 'playwright';

const directory = resolve(process.argv[2]);
assert.ok(!process.argv[3] || process.argv[3] === 'chromium', 'CDP CPU observations require Chromium');
const fixture = JSON.parse(await readFile(resolve(directory, 'fixture.json'), 'utf8'));
const browser = await chromium.launch();
const evidence = [];
const repeats = Number(process.env.NEWPRESS_HOME_PERF_REPEATS || 2);
assert.ok(Number.isInteger(repeats) && repeats > 0 && repeats <= 5);
const report = () => writeFile(resolve(directory, 'home-performance.json'), JSON.stringify({
  scope: 'Local Chromium with fresh browser contexts, real memory-backed Go responses, no network throttling, normal motion, Cookie enabled. The fixture includes configured carousel and custom blocks. CPU slowdown is a diagnostic multiplier, not a target-device simulation. Paint, event and layout observations cover only the recorded window, not page-lifetime or field metrics.',
  browserVersion: browser.version(), repeats, evidence,
}, null, 2) + '\n');

try {
  for (const style of ['classic', 'liquid-glass', 'renewed']) for (const width of [1280, 390]) {
    for (const identity of ['anonymous', 'member-preferences']) for (const slowdown of [1, 4]) for (let repeat = 0; repeat < repeats; repeat++) {
      const context = await browser.newContext({ viewport: { width, height: 900 }, reducedMotion: 'no-preference' });
      const result = { style, width, identity, slowdown, repeat, errors: [], writes: [], external: [], requests: [] };
      evidence.push(result);
      try {
        assert.equal((await context.request.post(`${fixture.url}/fixture/style/${style}?consent=on`)).status(), 204);
        if (identity === 'member-preferences') {
          assert.equal((await context.request.get(fixture.login)).status(), 200);
          await context.addInitScript(() => localStorage.setItem('chunnel.preferences', JSON.stringify({ saved: [{ title: '本机收藏', url: '/posts/home-browser-0' }] })));
        }
        await context.addInitScript(() => {
          const label = node => node instanceof Element ? [node.localName, node.id && '#' + node.id, ...[...node.classList].slice(0, 3).map(x => '.' + x)].filter(Boolean).join('') : null;
          const entries = [], observers = [], supported = PerformanceObserver.supportedEntryTypes;
          const consume = list => {
            for (const entry of list) {
              const value = entry.toJSON();
              if (entry.entryType === 'layout-shift') value.sources = entry.sources.map(source => ({ node: label(source.node), previousRect: source.previousRect.toJSON(), currentRect: source.currentRect.toJSON() }));
              if (entry.entryType === 'largest-contentful-paint') value.element = label(entry.element);
              if (entry.entryType === 'event') value.target = label(entry.target);
              entries.push(value);
            }
          };
          for (const type of ['paint', 'largest-contentful-paint', 'longtask', 'long-animation-frame', 'layout-shift', 'event']) {
            if (!supported.includes(type)) continue;
            const observer = new PerformanceObserver(list => consume(list.getEntries()));
            observer.observe({ type, buffered: true, ...(type === 'event' ? { durationThreshold: 16 } : {}) });
            observers.push(observer);
          }
          window.__homePerformance = { supported, entries, flush: () => observers.forEach(observer => consume(observer.takeRecords())) };
        });
        const page = await context.newPage();
        page.setDefaultTimeout(12000);
        page.on('pageerror', error => result.errors.push(error.message));
        let phase = 'startup';
        page.on('request', request => result.requests.push({ phase, method: request.method(), type: request.resourceType(), path: new URL(request.url()).pathname }));
        await page.route('**/*', route => {
          const request = route.request(), url = new URL(request.url());
          if (!['GET', 'HEAD'].includes(request.method())) { result.writes.push(url.href); return route.abort(); }
          if (url.origin !== fixture.url) { result.external.push(url.href); return route.abort('blockedbyclient'); }
          return route.continue();
        });
        const cdp = await context.newCDPSession(page);
        await cdp.send('Emulation.setCPUThrottlingRate', { rate: slowdown });
        await cdp.send('Performance.enable');
        const identityRead = page.waitForResponse(response => new URL(response.url()).pathname === '/api/v1/social/session');
        const response = await page.goto(fixture.url + '/');
        assert.equal(response.status(), 200);
        assert.equal((await identityRead).status(), 200);
        if (identity === 'member-preferences') await page.waitForFunction(() => document.querySelector('[data-home-xp]')?.textContent.includes('经验'));
        await page.waitForLoadState('networkidle');
        const capture = () => page.evaluate(() => {
          const probe = window.__homePerformance;
          probe.flush();
          return {
            at: performance.now(), supported: probe.supported, entries: probe.entries,
            navigation: performance.getEntriesByType('navigation').map(entry => entry.toJSON()),
            resources: performance.getEntriesByType('resource').map(entry => entry.toJSON()),
          };
        });
        const metrics = async () => Object.fromEntries((await cdp.send('Performance.getMetrics')).metrics.filter(item => /^(TaskDuration|ScriptDuration|LayoutDuration|RecalcStyleDuration|LayoutCount|RecalcStyleCount|Nodes|JSHeapUsedSize)$/.test(item.name)).map(item => [item.name, item.value]));
        result.startup = await capture();
        result.startupMetrics = await metrics();
        if (width === 390) {
          phase = 'menu';
          const toggle = page.locator('[data-nav-toggle]');
          await toggle.click();
          assert.equal(await toggle.getAttribute('aria-expanded'), 'true');
          await page.keyboard.press('Escape');
          assert.equal(await toggle.getAttribute('aria-expanded'), 'false');
          assert.equal(await toggle.evaluate(node => node === document.activeElement), true);
        }
        phase = 'appearance';
        const control = page.locator('[data-color-mode-control]').filter({ visible: true }).first();
        const dark = control.locator('[data-color-mode="dark"]');
        await dark.click();
        await page.waitForFunction(() => document.documentElement.dataset.theme === 'dark');
        await page.waitForLoadState('networkidle');
        // Let pending observer delivery finish; no FPS assertion is inferred from rAF.
        await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
        result.final = await capture();
        result.finalMetrics = await metrics();
        if (repeat === 0 && slowdown === 1 && identity === 'member-preferences') {
          await page.waitForFunction(() => !document.getAnimations().some(animation => animation.effect?.pseudoElement?.startsWith('::view-transition')));
          await page.screenshot({ path: resolve(directory, `${style}-${width}.png`) });
        }
        assert.deepEqual(result.errors, []);
        assert.deepEqual(result.writes, []);
        assert.deepEqual(result.external, []);
        assert.equal(result.requests.filter(x => x.phase === 'startup' && x.path.endsWith('/social/session')).length, 1);
        result.passed = true;
        console.log(`${style} ${width} ${identity} CPU x${slowdown} run ${repeat + 1}: observed startup and first controls.`);
      } catch (error) {
        result.failure = String(error.stack || error);
        throw error;
      } finally {
        await context.close();
        await report();
      }
    }
  }
} finally {
  const response = await fetch(`${fixture.url}/fixture/style/classic?consent=${fixture.cookie_consent_enabled ? 'on' : 'off'}`, { method: 'POST' });
  assert.equal(response.status, 204);
  await report();
  await browser.close();
}
