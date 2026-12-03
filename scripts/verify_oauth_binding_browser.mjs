import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { chromium, firefox, webkit } from 'playwright';

const fixture = JSON.parse(await readFile(process.argv[2], 'utf8'));
const engines = { chromium, firefox, webkit };
for (const name of (process.env.NEWPRESS_OAUTH_BROWSER_ENGINES || 'chromium').split(',')) {
  const browser = await engines[name].launch();
  try {
    for (const legacy of [false, true]) {
      const context = await browser.newContext();
      const page = await context.newPage();
      const errors = [];
      page.on('pageerror', error => errors.push(error.message));
      await context.route('**/*', route => {
        const origin = new URL(route.request().url()).origin;
        return [fixture.app, fixture.provider].includes(origin) ? route.continue() : route.abort();
      });
      await page.goto(`${fixture.app}/_fixture/login?legacy=${legacy ? 1 : 0}`);
      let session = (await context.cookies(fixture.app)).find(cookie => cookie.name === fixture.cookie);
      assert.equal(session?.sameSite, legacy ? 'Strict' : 'Lax');
      assert.equal(session.httpOnly, true);
      await page.getByRole('button', { name: 'Bind test provider' }).click();
      await page.waitForURL(`${fixture.provider}/approve?**`);
      session = (await context.cookies(fixture.app)).find(cookie => cookie.name === fixture.cookie);
      assert.equal(session?.sameSite, 'Lax', 'binding start migrates an existing Strict cookie');
      await page.getByRole('link', { name: 'Approve', exact: true }).click();
      await page.waitForURL(`${fixture.app}/account/?view=security#binding_success`);
      assert.equal(await page.title(), 'Binding complete');
      assert.deepEqual(errors, []);
      console.log(`${name}: ${legacy ? 'legacy Strict' : 'new Lax'} session survives actual cross-site OAuth return`);
      await context.close();
    }
  } finally {
    await browser.close();
  }
}
