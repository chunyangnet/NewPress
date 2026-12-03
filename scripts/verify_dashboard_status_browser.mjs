// Check that the optional update read releases its response on a real Go page.
import assert from 'node:assert/strict';
import {readFile, writeFile} from 'node:fs/promises';
import {resolve} from 'node:path';
import {chromium, firefox, webkit} from 'playwright';
const directory = resolve(process.argv[2]);
const fixture = JSON.parse(await readFile(resolve(directory, 'fixture.json'), 'utf8'));
const engines = {chromium, firefox, webkit};
for (const name of process.argv[3] ? [process.argv[3]] : Object.keys(engines)) {
  const browser = await engines[name].launch();
  const context = await browser.newContext();
  const page = await context.newPage(), pending = new Set(), responses = [], errors = [];
  const routed = process.env.NEWPRESS_AUDIT_ROUTE === '1';
  if (routed) await context.route('**/*', route => route.continue());
  page.on('request', request => pending.add(request));
  page.on('requestfinished', request => pending.delete(request));
  page.on('requestfailed', request => pending.delete(request));
  page.on('response', response => {if (response.url().endsWith('/api/v1/admin/updates')) responses.push({status:response.status(),headers:response.headers()});});
  page.on('pageerror', error => errors.push(error.message));
  let passed = false, failure, direct;
  try {
    await page.goto(fixture.base + fixture.login);
    const response = await context.request.get(fixture.base + '/api/v1/admin/updates');
    direct = {status:response.status(),headers:response.headers(),body:await response.text()};
    await page.waitForLoadState('networkidle', {timeout:12000});
    assert.equal(responses.length, 1);
    assert.equal(responses[0].status, 503);
    assert.deepEqual(errors, []);
    assert.equal(await page.locator('[data-admin-update-status]').count(), 1);
    passed = true;
  } catch (error) { failure = error.stack; throw error; }
  finally {
    await writeFile(resolve(directory, `dashboard-${name}.json`), JSON.stringify({passed,routed,failure,errors,responses,direct,pending:[...pending].map(request=>request.url())}, null, 2));
    await context.close(); await browser.close();
  }
}
