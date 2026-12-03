import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { chromium, firefox, webkit } from 'playwright';

const fixture = JSON.parse(await readFile(process.argv[2], 'utf8'));
const engines = { chromium, firefox, webkit };
for (const name of (process.env.NEWPRESS_LOGIN_ORIGIN_BROWSER_ENGINES || 'chromium').split(',')) {
  assert.ok(engines[name], 'unknown browser engine');
  const browser = await engines[name].launch();
  try {
    const context = await browser.newContext({ ignoreHTTPSErrors: true });
    try {
      await context.route('**/*', route => {
        const origin = new URL(route.request().url()).origin;
        return [fixture.app, fixture.attacker].includes(origin) ? route.continue() : route.abort();
      });
      const page = await context.newPage();
      const errors = [];
      page.on('pageerror', error => errors.push(error.stack || error.message));
      await page.goto(fixture.app + '/account/');
      await page.locator('.account-welcome [data-account-login]').click();
      const form = page.locator('[data-social-login]');
      await form.locator('[name=username]').fill('owner');
      await form.locator('[name=password]').fill('Persistent owner password 2026');
      const loggedIn = page.waitForResponse(response => response.url() === fixture.app + '/api/v1/social/login' && response.request().method() === 'POST');
      await form.locator('button[type=submit]').click();
      const login = await loggedIn;
      assert.equal(login.status(), 200, await login.text());
      const setCookies = (await login.headersArray()).filter(header => header.name.toLowerCase() === 'set-cookie');
      assert.ok(setCookies.some(header => header.value.startsWith(fixture.cookie + '=') && /;\s*SameSite=Lax/i.test(header.value)), 'login must explicitly send SameSite=Lax');
      await page.waitForFunction(() => !document.querySelector('#account-login-modal')?.open);
      await page.waitForFunction(() => Number(document.querySelector('[data-account-room]')?.dataset.accountUser) > 0);
      const cookie = (await context.cookies(fixture.app)).find(c => c.name === fixture.cookie);
      assert.ok(cookie?.httpOnly && cookie.secure);
      const session = await page.evaluate(async () => (await fetch('/api/v1/social/session')).json());
      assert.equal(session.authenticated, true);
      assert.ok(session.csrf_token);

      // Account recovery suppresses Referer. Real browser Origin and Fetch
      // Metadata must still reach strict validation rather than fail with 403.
      await page.goto(fixture.app + '/account/access/');
      const access = await page.evaluate(async () => {
        const response = await fetch('/api/v1/verification/challenge', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ unexpected: true }) });
        return { status: response.status, body: await response.text() };
      });
      assert.equal(access.status, 400, access.body);
      const logout = await page.evaluate(async csrf => {
        const send = token => fetch('/api/v1/social/logout', { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': token }, body: '{}' });
        const rejected = await send('invalid');
        const accepted = await send(csrf);
        return [rejected.status, accepted.status];
      }, session.csrf_token);
      assert.deepEqual(logout, [403, 200]);

      await context.clearCookies();
      await page.goto(fixture.app + '/admin/login/');
      await page.locator('.admin-login-form [name=username]').fill('owner');
      await page.locator('.admin-login-form [name=password]').fill('Persistent owner password 2026');
      const adminLogin = page.waitForResponse(response => response.url() === fixture.app + '/admin/login/' && response.request().method() === 'POST');
      await page.locator('.admin-login-submit').click();
      assert.equal((await adminLogin).status(), 303);
      await page.waitForURL(fixture.app + '/admin/');
      const adminSession = await page.evaluate(async () => (await fetch('/api/v1/social/session')).json());
      assert.equal(adminSession.authenticated, true);
      assert.deepEqual(errors, []);

      await context.clearCookies();
      await page.goto(fixture.attacker);
      const crossSite = page.waitForResponse(response => response.url() === fixture.app + '/admin/login/' && response.request().method() === 'POST');
      await page.getByRole('button', { name: 'Cross-site login' }).click();
      assert.equal((await crossSite).status(), 403);
      assert.equal((await context.cookies(fixture.app)).some(c => c.name === fixture.cookie), false);
      console.log(name + ': social UI login, session cookie, no-referrer verification, CSRF, admin form and cross-site rejection passed with proxy TLS termination');
    } finally {
      await context.close();
    }
  } finally {
    await browser.close();
  }
}
