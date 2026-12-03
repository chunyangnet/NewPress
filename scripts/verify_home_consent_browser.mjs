// Exercise real homepage templates with the production analytics bootstrap.
// External trackers are intercepted; no telemetry leaves this disposable fixture.
import assert from 'node:assert/strict';
import { readFile, writeFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { chromium, firefox, webkit } from 'playwright';
import { compileFrontendEntry, compileHomeEntry } from './frontend_entries.mjs';

const directory = resolve(process.argv[2]);
const fixture = JSON.parse(await readFile(resolve(directory, 'fixture.json'), 'utf8'));
const engines = { chromium, firefox, webkit };
const selected = process.argv[3] ? [process.argv[3]] : Object.keys(engines);
const evidence = [];
const analytics = await readFile(new URL('../internal/httpserver/assets/site-integrations.js', import.meta.url), 'utf8');
const key = 'newpress_cookie_consent_v1';
const sources = new Map();
for (const consent of [false, true]) for (const glass of [false, true]) {
  const home = await compileHomeEntry(glass, consent);
  sources.set(home.filename, home.code);
}
sources.set('chunnel-cookie-settings.js', (await compileFrontendEntry('home-cookie-settings', { minify: false })).code);

for (const name of selected) {
  const browser = await engines[name].launch();
  try {
    for (const style of ['classic', 'liquid-glass']) for (const variant of ['generated', 'typescript']) {
      for (const scenario of ['saved-accept', 'saved-reject', 'first-accept', 'first-reject', 'disabled', 'settings-retry', 'settings-cancel']) {
        const context = await browser.newContext({ viewport: { width: style === 'classic' ? 1280 : 390, height: 900 }, reducedMotion: 'reduce' });
        try {
          assert.equal((await context.request.post(fixture.url + '/fixture/style/' + style)).status(), 204);
          if (scenario.startsWith('saved-')) await context.addInitScript(({ key, allowed }) => localStorage.setItem(key, JSON.stringify({ version: 1, necessary: true, analytics: allowed, savedAt: new Date().toISOString() })), { key, allowed: scenario === 'saved-accept' });
          const page = await context.newPage(), scripts = [], trackers = [], errors = [];
          page.setDefaultTimeout(12000);
          page.on('pageerror', error => errors.push(error.message));
          page.on('request', request => { if (request.resourceType() === 'script') scripts.push(new URL(request.url()).pathname); });
          let settingsMode = scenario === 'settings-retry' ? 'fail' : scenario === 'settings-cancel' ? 'hold' : 'pass';
          let pendingSettings, settingsRequests = 0;
          await page.route('**/*', async route => {
            const request = route.request(), url = new URL(request.url());
            if (url.origin !== fixture.url) {
              if (url.href === 'https://www.clarity.ms/tag/consent-audit') {
                trackers.push(url.href);
                return route.fulfill({ contentType: 'application/javascript', body: '' });
              }
              return route.abort('blockedbyclient');
            }
            if (url.pathname === '/' && request.isNavigationRequest()) {
              const response = await route.fetch();
              let body = await response.text();
              // Only the disabled scenario substitutes the non-consent entry;
              // HTTP tests independently exercise the actual theme setting.
              if (scenario === 'disabled') body = body.replace(/(\/js\/chunnel-home(?:-glass)?)-consent\.js/, '$1.js');
              body = body.replace(/(<script\b[^>]+data-home-entry[^>]*><\/script>)/, '$1<script src="/fixture/consent-observe.js"></script>');
              const required = scenario === 'disabled' ? '' : ' data-consent-required="true"';
              body = body.replace('</head>', `<script src="/fixture/consent-analytics.js" data-site-integrations='{"enabled":true,"clarity_id":"consent-audit"}'${required} defer></script></head>`);
              // Mirror the CSP allowlist the server emits when this integration
              // is enabled. The tracker itself is still intercepted above.
              const headers = response.headers();
              headers['content-security-policy'] = headers['content-security-policy'].replace(/(script-src[^;]*)/, '$1 https://www.clarity.ms');
              return route.fulfill({ response, body, headers });
            }
            if (url.pathname === '/fixture/consent-observe.js') return route.fulfill({ contentType: 'application/javascript', body: `window.consentAtHead={state:document.readyState,banner:!!document.querySelector('[data-cookie-consent]'),api:!!window.NewPressCookieConsent,allowed:window.NewPressCookieConsent?.allowsAnalytics()};` });
            if (url.pathname === '/fixture/consent-analytics.js') return route.fulfill({ contentType: 'application/javascript', body: `window.consentAtAnalytics={state:document.readyState,allowed:window.NewPressCookieConsent?.allowsAnalytics()};\n${analytics}` });
            if (url.pathname.endsWith('/chunnel-cookie-settings.js')) {
              settingsRequests++;
              if (settingsMode === 'fail') return route.fulfill({ status: 503, body: '' });
              if (settingsMode === 'hold') { pendingSettings = route; return; }
            }
            const source = sources.get(url.pathname.split('/').pop());
            if (variant === 'typescript' && source) return route.fulfill({ contentType: 'application/javascript', body: source });
            return route.continue();
          });
          await page.goto(fixture.url + '/');
          await page.waitForLoadState('networkidle');
          const layout = async () => page.evaluate(async () => {
            await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
            const banner = document.querySelector('[data-cookie-consent]');
            if (!banner || !window.NewPressCookieConsent) return null;
            const nav = document.querySelector('.mobile-bottom-nav')?.getBoundingClientRect();
            const root = getComputedStyle(document.documentElement);
            return {
              expectedHeight: banner.hidden ? 0 : Math.ceil(banner.getBoundingClientRect().height),
              height: parseFloat(root.getPropertyValue('--cookie-consent-height')),
              expectedOffset: nav?.height ? Math.max(0, innerHeight - nav.top) + 10 : 0,
              offset: parseFloat(root.getPropertyValue('--cookie-nav-offset')),
              hidden: banner.hidden, spaceHidden: document.querySelector('[data-cookie-space]').hidden,
            };
          });
          const checkLayout = value => {
            if (!value) return;
            assert.equal(value.height, value.expectedHeight);
            assert.equal(value.offset, value.expectedOffset);
            assert.equal(value.spaceHidden, value.hidden);
          };
          const initialLayout = await layout(); checkLayout(initialLayout);
          assert.equal(!!initialLayout, scenario !== 'disabled');
          const head = await page.evaluate(() => window.consentAtHead);
          assert.equal(head.state, 'loading');
          assert.equal(head.banner, false, 'the synchronous API must not need body markup');
          assert.equal(head.api, scenario !== 'disabled');
          assert.equal(head.allowed, scenario === 'disabled' ? undefined : scenario === 'saved-accept');
          const deferred = await page.evaluate(() => window.consentAtAnalytics);
          assert.equal(deferred.state, 'interactive');
          assert.equal(deferred.allowed, head.allowed);
          assert.equal(trackers.length, Number(['saved-accept', 'disabled'].includes(scenario)));
          assert.equal(scripts.some(path => path.endsWith('/cookie-consent.js')), false);
          assert.equal(settingsRequests, 0, 'settings must not load before explicit use');
          if (scenario.startsWith('first-')) {
            assert.equal(await page.locator('[data-cookie-consent]').isVisible(), true);
            // After startup, block every new resource. Saving the first choice
            // must finish synchronously without another controller download.
            const before = scripts.length;
            await page.route('**/*', route => route.abort());
            const allowed = scenario === 'first-accept';
            const result = await page.evaluate(({ key, allowed }) => {
              document.querySelector(`[data-cookie-consent] [data-cookie-${allowed ? 'accept' : 'reject'}]`).click();
              return { hidden: document.querySelector('[data-cookie-consent]').hidden, choice: JSON.parse(localStorage.getItem(key)).analytics, allowed: window.NewPressCookieConsent.allowsAnalytics() };
            }, { key, allowed });
            assert.deepEqual(result, { hidden: true, choice: allowed, allowed });
            assert.equal(scripts.slice(before).some(path => /cookie|chunnel-home/.test(path)), false);
          } else if (scenario.startsWith('settings-')) {
            const opener = page.locator('[data-cookie-consent] [data-cookie-open]');
            await opener.click();
            if (scenario === 'settings-retry') {
              await page.locator('[data-home-feature-status]').getByText('加载失败，请重试。').waitFor();
              assert.equal(await page.locator('[data-cookie-dialog]').evaluate(node => node.open), false);
              settingsMode = 'pass';
              await page.locator('[data-home-feature-status] button').first().click();
              await page.locator('[data-cookie-dialog][open]').waitFor();
              assert.equal(settingsRequests, 2);
            } else {
              const deadline = Date.now() + 12000;
              while (!pendingSettings) { if (Date.now() > deadline) throw Error('Cookie settings request missing'); await page.waitForTimeout(25); }
              await page.keyboard.press('Escape');
              const source = sources.get('chunnel-cookie-settings.js');
              if (variant === 'typescript') await pendingSettings.fulfill({ contentType: 'application/javascript', body: source });
              else await pendingSettings.continue();
              await page.waitForFunction(() => window.ChunnelCookieSettings?.ready);
              assert.equal(await page.locator('[data-cookie-dialog]').evaluate(node => node.open), false);
              assert.equal(await page.locator('[data-home-feature-status]').isVisible(), false);
              await opener.click(); await page.locator('[data-cookie-dialog][open]').waitFor();
              assert.equal(settingsRequests, 1);
            }
            assert.equal(await page.evaluate(() => !!window.ChunnelHomeFeaturesReady), false);
            await page.evaluate(() => {
              window.__cookieCloseFinished = false;
              const dialog = document.querySelector('[data-cookie-dialog]');
              // The open attribute clears before the queued close event. Both
              // Cookie controls and the public frame restore focus in that event.
              dialog.addEventListener('close', () => queueMicrotask(() => { window.__cookieCloseFinished = true; }), { once: true });
            });
            await page.keyboard.press('Escape'); await page.locator('[data-cookie-dialog][open]').waitFor({ state: 'hidden' });
            await page.waitForFunction(() => window.__cookieCloseFinished);
            assert.equal(await opener.evaluate(node => node === document.activeElement), true);
            await opener.click(); await page.locator('[data-cookie-dialog][open]').waitFor();
            await page.locator('[data-cookie-analytics]').check();
            await page.locator('[data-cookie-save]').click();
            assert.equal(await page.locator('[data-cookie-dialog]').evaluate(node => node.open), false);
            assert.equal(await page.evaluate(key => JSON.parse(localStorage.getItem(key)).analytics, key), true);
          } else if (scenario !== 'disabled') assert.equal(await page.locator('[data-cookie-consent]').isVisible(), false);
          const finalLayout = await layout(); checkLayout(finalLayout);
          assert.deepEqual(errors, []);
          evidence.push({ browser: name, style, variant, scenario, head, deferred, initialLayout, finalLayout, trackerRequests: trackers.length, errors });
          console.log(`${name} ${style} ${variant}: ${scenario} passed`);
        } finally { await context.close(); }
      }
    }
  } finally { await browser.close(); }
}
await writeFile(resolve(directory, 'consent-evidence.json'), JSON.stringify(evidence, null, 2) + '\n');
