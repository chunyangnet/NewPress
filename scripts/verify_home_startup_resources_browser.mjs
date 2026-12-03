// Inventory every resource requested before interaction, including conditional owners.
import assert from 'node:assert/strict';
import { readFile, writeFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { chromium, firefox, webkit } from 'playwright';

const directory = resolve(process.argv[2]);
const fixture = JSON.parse(await readFile(resolve(directory, 'fixture.json'), 'utf8'));
const engines = { chromium, firefox, webkit };
const selected = process.argv[3] ? [process.argv[3]] : Object.keys(engines);
const baseline = process.env.NEWPRESS_HOME_STARTUP_BASELINE;
const scenarios = ['anonymous', 'local-preferences', 'member', 'member-preferences'].map(identity => ({ identity, feed: 'populated' }))
  .concat(['local-preferences', 'member-preferences'].map(identity => ({ identity, feed: 'empty' })));
const evidence = [];
async function collect(name) {
  const browser = await engines[name].launch();
  try {
    for (const style of ['classic', 'liquid-glass', 'renewed']) for (const consent of [true, false]) for (const width of [1280, 390]) for (const { identity, feed } of scenarios) {
      const context = await browser.newContext({ viewport: { width, height: 900 }, reducedMotion: 'reduce' });
      const errors = [], writes = [], requested = [];
      try {
        assert.equal((await context.request.post(`${fixture.url}/fixture/style/${style}?consent=${consent ? 'on' : 'off'}`)).status(), 204);
        if (identity.startsWith('member')) assert.equal((await context.request.get(fixture.login)).status(), 200);
        if (identity.endsWith('preferences')) await context.addInitScript(() => localStorage.setItem('chunnel.preferences', JSON.stringify({ saved: [{ title: '本机收藏', url: '/posts/home-browser-0' }] })));
        const page = await context.newPage();
        page.on('pageerror', error => errors.push(error.message));
        const accountReads = [];
        page.on('request', request => {
          const path = new URL(request.url()).pathname;
          if (request.resourceType() === 'script') requested.push(path.split('/').pop());
          if (path.startsWith('/api/v1/social/')) accountReads.push(path);
        });
        await page.route('**/*', async route => {
          const request = route.request(), url = new URL(request.url());
          if (!['GET', 'HEAD'].includes(request.method())) { writes.push(request.url()); return route.abort(); }
          if (url.origin !== fixture.url) return route.abort('blockedbyclient');
          if (baseline && /\/chunnel-home(?:-glass)?(?:-consent)?\.js$/.test(url.pathname)) {
            return route.fulfill({ contentType: 'text/javascript', body: await readFile(resolve(baseline, 'themes/chunnel/assets/js', url.pathname.split('/').pop())) });
          }
          return route.continue();
        });
        const firstRead = page.waitForResponse(response => new URL(response.url()).pathname === '/api/v1/social/session');
        const response = await page.goto(fixture.url + (feed === 'empty' ? '/?q=home-budget-no-matching-article' : '/')); assert.equal(response.status(), 200);
        assert.equal((await firstRead).status(), 200);
        await page.waitForLoadState('networkidle');
        if (identity.startsWith('member')) {
          await page.locator('[data-home-member]').first().waitFor({ state: 'visible' });
          await page.waitForFunction(() => document.querySelector('[data-home-xp]')?.textContent.includes('经验'));
          await page.waitForLoadState('networkidle');
        }
        const html = await response.text();
        const declared = [...html.matchAll(/<script\s+src="([^"]+)"/g)].map(match => new URL(match[1].replaceAll('&amp;', '&'), fixture.url).pathname.split('/').pop());
        const expectedEntry = `chunnel-home${style === 'liquid-glass' ? '-glass' : ''}${consent ? '-consent' : ''}.js`;
        assert.deepEqual(declared.filter(name => /^chunnel-home(?:-glass)?(?:-consent)?\.js$/.test(name)), [expectedEntry]);
        assert.equal(await page.locator('[data-cookie-consent]').count(), Number(consent));
        const expected = [...declared];
        if (style === 'liquid-glass' && width === 390) expected.push('chunnel-mobile-nav.js');
        // This fixture stores saved articles. A following button alone does
        // not require that painter; all three styles share the feed template.
        const preferenceTargets = await page.locator('[data-favorite]').count();
        assert.equal(preferenceTargets > 0, feed === 'populated');
        if (identity.endsWith('preferences') && (preferenceTargets || baseline)) expected.push('chunnel-home-preferences.js');
        if (identity.startsWith('member')) expected.push('chunnel-home-account.js');
        assert.deepEqual([...requested].sort(), expected.sort(), 'Every automatic script must be attributed to a rendered or conditional entry');
        const resources = await page.evaluate(() => performance.getEntriesByType('resource').filter(item => ['script', 'link'].includes(item.initiatorType)).map(item => ({
          path: new URL(item.name).pathname, initiator: item.initiatorType, encodedBodyBytes: item.encodedBodySize, decodedBodyBytes: item.decodedBodySize, durationMS: Math.round(item.duration * 100) / 100,
        })));
        assert.deepEqual(errors, []); assert.deepEqual(writes, []);
        assert.equal(accountReads.filter(path => path.endsWith('/session')).length, 1, 'Initial identity is read exactly once');
        assert.equal(accountReads.some(path => ['/api/v1/social/inbox', '/api/v1/social/notice-center'].includes(path)), false, 'Badges must not download conversation or notice bodies');
        if (identity.startsWith('member')) assert.ok(accountReads.includes('/api/v1/social/notice-center/unread'));
        evidence.push({ browser: name, style, consent, width, identity, feed, preferenceTargets, declared, automaticScripts: requested.filter(item => !declared.includes(item)), accountReads, resources, errors, writes });
        console.log(`${name}: ${style} consent=${consent} ${width} ${identity} ${feed}: ${requested.length} scripts, all dependencies accounted for.`);
      } finally { await context.close(); }
    }
  } finally { await browser.close(); }
}
// Keep the fixture's final business/theme snapshot check meaningful. Restore
// the actual initial consent setting even when a browser assertion fails.
try {
  assert.equal(typeof fixture.cookie_consent_enabled, 'boolean');
  for (const name of selected) await collect(name);
} finally {
  const response = await fetch(`${fixture.url}/fixture/style/classic?consent=${fixture.cookie_consent_enabled ? 'on' : 'off'}`, {method:'POST'});
  assert.equal(response.status, 204);
}
await writeFile(resolve(directory, 'startup-resources.json'), JSON.stringify({
  note: 'This configurable fixture includes carousel/custom-block assets. Encoded browser bytes describe its actual transport; strict default-page Go gzip-5 totals are reported separately.',
  baseline: baseline || null,
  evidence,
}, null, 2));
