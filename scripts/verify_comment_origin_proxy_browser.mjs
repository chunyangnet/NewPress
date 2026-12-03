// Use the isolated TestPluginsBrowserFixture; all mutations are intercepted.
import assert from 'node:assert/strict';
import {readFile, writeFile} from 'node:fs/promises';
import {resolve} from 'node:path';
import {chromium} from 'playwright';

const directory = resolve(process.argv[2]);
const fixture = JSON.parse(await readFile(resolve(directory, 'fixture.json'), 'utf8'));
const browser = await chromium.launch();
const context = await browser.newContext({viewport: {width: 1440, height: 1050}, reducedMotion: 'reduce'});
const page = await context.newPage();
const errors = [], evidence = [];
let mode = '', held;
const source = {method: '可信代理转发', detail: '当前请求通过已配置的来源规则；这只核对当前访问路径。', address: '8.8.8.8', trust: '本地代理 2 段', reliable: true};
page.on('pageerror', error => errors.push(error.message));
page.on('dialog', dialog => dialog.accept());
page.setDefaultTimeout(12000);
await page.route('**/*', async route => {
  const request = route.request(), url = new URL(request.url());
  if (url.origin !== new URL(fixture.url).origin) return route.abort();
  if (request.method() === 'GET' || request.method() === 'HEAD') return route.continue();
  const body = request.postDataJSON();
  assert.equal(body.expected_user_id, fixture.owner_id);
  assert(request.headers()['x-csrf-token']);
  const json = data => route.fulfill({status: 200, contentType: 'application/json', body: JSON.stringify(data)});
  if (url.pathname.endsWith('/proxy-check')) {
    const result = {input_proxies: body.trusted_proxies, suggested_proxy: '172.30.30.128', diagnostic: source};
    if (mode === 'missing-chain') result.diagnostic = {...source, address: '', reliable: false, method: '代理来源未确认', detail: '转发链中没有访客地址，当前无法自动恢复。请更新并重新加载 NewPress 内置代理配置。'};
    if (mode === 'hold') { held = () => json(result); return; }
    return json(result);
  }
  if (url.pathname.endsWith('/comment-origin/settings')) {
    const settings = {...body.settings, version: body.settings.version + 1};
    delete settings.key;
    return json({settings, key_saved: false, client_source: source});
  }
  throw new Error('Unexpected mutation: ' + url.pathname);
});
const textIncludes = (selector, value) => page.waitForFunction(({selector, value}) => document.querySelector(selector)?.textContent?.includes(value), {selector, value});
const open = async () => {
  await page.goto(fixture.url + '/admin/plugins/comment-origin/');
  await page.locator('[data-settings-target="origin-proxy"]').click();
  await page.locator('[name=trusted_proxies]').waitFor({state: 'visible'});
};
const check = message => { evidence.push(message); console.log(message); };
try {
  await page.goto(fixture.login);
  await open();
  await page.locator('[data-origin-proxy-detect]').click();
  await textIncludes('[data-proxy-result]', '保存后生效');
  assert.equal(await page.locator('[name=trusted_proxies]').inputValue(), '172.30.30.128');
  await textIncludes('[data-save-state]', '未保存');
  await page.locator('#origin-proxy').screenshot({path: resolve(directory, 'proxy-detected.png')});
  check('The actual admin page detects and fills a proxy as an unsaved draft.');

  await page.locator('[data-origin-settings]').evaluate(form => form.requestSubmit());
  await textIncludes('[data-source-address]', '8.8.8.8');
  await textIncludes('[data-save-state]', '已保存');
  assert.equal(await page.locator('[data-source-check]').getAttribute('data-reliable'), 'true');
  assert(await page.locator('[data-proxy-result]').isHidden());
  await page.locator('#origin-proxy').screenshot({path: resolve(directory, 'proxy-saved.png')});
  check('Saving immediately refreshes the verified source and clears the old detection preview.');

  await page.locator('[name=trusted_proxies]').fill('');
  mode = 'hold';
  await page.locator('[data-origin-proxy-detect]').click();
  await page.waitForFunction(() => document.querySelector('[data-origin-proxy-detect]')?.getAttribute('aria-busy') === 'true');
  const deadline = Date.now() + 12000;
  while (!held) {
    if (Date.now() > deadline) throw new Error('Proxy detection request was not intercepted');
    await new Promise(resolve => setTimeout(resolve, 20));
  }
  await page.locator('[name=trusted_proxies]').fill('10.0.0.5');
  await held(); held = undefined; mode = '';
  await textIncludes('[data-proxy-result]', '已保留新输入');
  assert.equal(await page.locator('[name=trusted_proxies]').inputValue(), '10.0.0.5');
  check('A delayed detection cannot overwrite an address entered while the request was pending.');

  await page.locator('[name=trusted_proxies]').fill('');
  mode = 'missing-chain';
  await page.locator('[data-origin-proxy-detect]').click();
  await textIncludes('[data-proxy-result]', '无法自动恢复');
  assert.equal(await page.locator('[data-proxy-result]').getAttribute('data-tone'), 'pending');
  check('A lost upstream visitor address is reported without claiming automatic repair.');

  await page.setViewportSize({width: 390, height: 844});
  await page.locator('#origin-proxy').scrollIntoViewIfNeeded();
  assert(await page.locator('[data-origin-proxy-detect]').isVisible());
  assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1));
  await page.screenshot({path: resolve(directory, 'proxy-mobile.png')});
  check('The proxy settings remain usable at a 390px mobile width without horizontal overflow.');

  await page.evaluate(() => document.dispatchEvent(new CustomEvent('chunnel:session')));
  assert.equal(await page.locator('[data-source-address]').textContent(), '');
  assert(await page.locator('[data-proxy-result]').isHidden());
  check('A session change clears private detection and visitor address details.');
  assert.deepEqual(errors, []);
  await writeFile(resolve(directory, 'proxy-browser-results.json'), JSON.stringify({evidence, errors}, null, 2));
} finally {
  await browser.close();
}
