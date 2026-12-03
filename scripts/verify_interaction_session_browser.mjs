// Session ownership regression against the disposable Go interaction fixture.
// Real business mutations are blocked; only explicit synthetic probe writes run.
import assert from 'node:assert/strict';
import { readFile, writeFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { createHash } from 'node:crypto';
import { chromium, firefox, webkit } from 'playwright';
import { compileFrontendEntry } from './frontend_entries.mjs';

const directory = resolve(process.argv[2]);
const fixture = JSON.parse(await readFile(resolve(directory, 'fixture.json'), 'utf8'));
assert.equal(fixture.interactions, true);
const variant = process.argv[4] === 'typescript' ? 'typescript' : 'generated';
const label = process.argv[5] || variant, engines = { chromium, firefox, webkit };
const selected = process.argv[3] && process.argv[3] !== 'all' ? [process.argv[3]] : Object.keys(engines);
const source = variant === 'typescript' ? (await compileFrontendEntry('interactions', { minify: false })).code : null;
const expected = source || await readFile('internal/coreui/assets/js/chunnel-interactions.js', 'utf8');
const digest = text => createHash('sha256').update(text).digest('hex');
const evidence = [];

for (const engine of selected) {
  const browser = await engines[engine].launch();
  try {
    for (const scenario of ['unchanged', 'rotated-success', 'rotated-401', 'rotated-draft', 'current-401']) {
      const context = await browser.newContext({ viewport: { width: 1280, height: 900 }, reducedMotion: 'reduce' });
      const page = await context.newPage(), errors = [], businessWrites = [], readReceipts = [], scripts = [], inspections = [];
      page.setDefaultTimeout(12000);
      let session, held, result, currentToken = false;
      const json = (route, body, status = 200) => route.fulfill({status, contentType:'application/json', body:JSON.stringify(body)});
      page.on('pageerror', error => errors.push(error.message));
      page.on('response', response => {
        if (new URL(response.url()).pathname.endsWith('/chunnel-interactions.js')) {
          const entry = {url:response.url(), status:response.status()}; scripts.push(entry);
          inspections.push(response.text().then(text => { entry.sha256 = digest(text); }).catch(error => { entry.error = String(error); }));
        }
      });
      try {
        await page.route('**/*', async route => {
          const request = route.request(), path = new URL(request.url()).pathname;
          if (path === '/api/v1/social/session-owner-probe') { held = route; return; }
          if (path === '/api/v1/social/session-owner-write') {
            currentToken = request.headers()['x-csrf-token'] === session?.csrf_token;
            return json(route, {ok:true});
          }
          if (request.method() === 'POST' && path === '/api/v1/social/messages/' + fixture.peer_id + '/read') {
            readReceipts.push({path, method:request.method()}); return json(route, {ok:true});
          }
          if (!['GET','HEAD'].includes(request.method())) {
            businessWrites.push({path, method:request.method()});
            return json(route, {error:{message:'Business writes are disabled in this fixture'}}, 409);
          }
          if (path === '/api/v1/social/session' && session) return json(route, session);
          if (source && path.endsWith('/chunnel-interactions.js')) return route.fulfill({contentType:'application/javascript', body:source});
          return route.continue();
        });
        // Rebuilds change the theme asset index while this disposable server runs.
        assert.equal((await context.request.post(fixture.url + '/fixture/reload')).status(), 204);
        assert.equal((await context.request.get(fixture.login)).status(), 200);
        assert.equal((await page.goto(fixture.url + '/explore/')).status(), 200);
        await page.waitForLoadState('networkidle');
        await Promise.all(inspections);
        assert.equal(scripts.length, 1); assert.equal(scripts[0].status, 200);
        assert.equal(scripts[0].sha256, digest(expected));
        await page.waitForFunction(() => !!window.ChunnelInteractions);
        session = await page.evaluate(() => window.ChunnelInteractions.getSession());
        assert.equal(session.authenticated, true);
        assert.equal(session.id, fixture.owner_id);
        assert.ok(session.csrf_token);
        const openThread = async () => {
          if (!await page.locator('#message-drawer').evaluate(node => node.open)) {
            await page.locator('[data-drawer-open="message-drawer"]').filter({visible:true}).first().click();
          }
          await page.locator('[data-conversation-list] [data-peer-id="' + fixture.peer_id + '"]').click();
          await page.locator('[data-message-input]').waitFor({state:'visible'});
        };
        if (scenario === 'rotated-draft') {
          await openThread(); await page.locator('[data-message-input]').fill('同一账号重新登录后仍需保留的草稿');
        }
        await page.evaluate(() => {
          window.__sessionProbe = {finished:false};
          window.ChunnelInteractions.api('/api/v1/social/session-owner-probe').then(
            value => Object.assign(window.__sessionProbe, {finished:true, success:value.ok === true}),
            error => Object.assign(window.__sessionProbe, {finished:true, error:error.name, status:error.status}),
          );
        });
        for (let i = 0; !held && i < 200; i++) await page.waitForTimeout(10);
        assert.ok(held, 'the original request must be in flight');
        if (scenario !== 'current-401') {
          session = {...session, name:'Same account refreshed', ...(scenario.startsWith('rotated') ? {csrf_token:'round9-replacement-session-token'} : {})};
          if (scenario === 'rotated-draft') {
            await page.evaluate(() => {
              window.__replacementSessionObserved = false;
              const observe = event => {
                if (event.detail?.csrf_token !== 'round9-replacement-session-token') return;
                window.__replacementSessionObserved = true; document.removeEventListener('chunnel:session', observe);
              };
              document.addEventListener('chunnel:session', observe);
              const channel = new BroadcastChannel('chunnel.social'); channel.postMessage({type:'session'}); channel.close();
            });
            await page.waitForFunction(() => window.__replacementSessionObserved);
          } else await page.evaluate(() => window.ChunnelInteractions.getSession(true));
        }
        const status = scenario.endsWith('401') ? 401 : 200;
        await json(held, status === 401 ? {error:{code:'auth.authentication_required', message:'Old session expired'}} : {ok:true}, status).catch(() => {});
        await page.waitForFunction(() => window.__sessionProbe.finished);
        result = await page.evaluate(async () => {
          const session = await window.ChunnelInteractions.getSession();
          return {probe:window.__sessionProbe, authenticated:session.authenticated, id:session.id};
        });
        if (scenario.startsWith('rotated')) {
          assert.equal(result.probe.error, 'AbortError', 'the old session response must be discarded');
          assert.equal(result.authenticated, true, 'an old response must not sign out the replacement session');
          assert.equal(result.id, fixture.owner_id);
          await page.evaluate(() => window.ChunnelInteractions.api('/api/v1/social/session-owner-write', {method:'POST', body:{}}));
          assert.equal(currentToken, true, 'new requests use the replacement CSRF token');
          if (scenario === 'rotated-draft') {
            await openThread();
            assert.equal(await page.locator('[data-message-input]').inputValue(), '同一账号重新登录后仍需保留的草稿');
          }
        } else if (scenario === 'unchanged') {
          assert.equal(result.probe.success, true, 'an ordinary same-token refresh must keep current requests');
          assert.equal(result.authenticated, true);
        } else {
          assert.equal(result.probe.error, 'APIError'); assert.equal(result.probe.status, 401);
          assert.equal(result.authenticated, false, 'a current-session 401 must still sign out');
          assert.equal(await page.locator('[data-account-menu]').isVisible(), false);
        }
        assert.deepEqual(errors, []); assert.deepEqual(businessWrites, []);
        evidence.push({engine, variant, scenario, passed:true, result, scripts, businessWrites, readReceipts, errors});
        console.log(engine + ' ' + variant + ': ' + scenario + ' passed');
      } catch (error) {
        result ||= await page.evaluate(() => window.__sessionProbe).catch(() => null);
        evidence.push({engine, variant, scenario, passed:false, error:String(error), result, scripts, businessWrites, readReceipts, errors});
        await page.screenshot({path:resolve(directory, 'session-' + engine + '-' + label + '-' + scenario + '-failure.png')}).catch(() => {});
        console.error(engine + ' ' + variant + ': ' + scenario + ' failed: ' + error.message);
      } finally {
        await context.close();
        await writeFile(resolve(directory, 'session-acceptance-' + label + '.json'), JSON.stringify({evidence}, null, 2) + '\n');
      }
    }
  } finally { await browser.close(); }
}
await writeFile(resolve(directory, 'session-acceptance-' + label + '.json'), JSON.stringify({evidence}, null, 2) + '\n');
if (evidence.some(item => !item.passed)) process.exitCode = 1;
