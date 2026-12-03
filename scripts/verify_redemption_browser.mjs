// The Go fixture supplies a disposable server and test-only sessions on stdin.
import assert from 'node:assert/strict';
import { mkdir } from 'node:fs/promises';
import { resolve } from 'node:path';
import { chromium } from 'playwright';

let input = '';
for await (const chunk of process.stdin) input += chunk;
const config = JSON.parse(input);
const images = process.env.NEWPRESS_REDEMPTION_SCREENSHOTS;
if (images) await mkdir(images, {recursive: true});
const browser = await chromium.launch({headless: true});
const motion = config.skin === 'chunnel-classic' ? 'no-preference' : 'reduce';

async function actor(value, viewport) {
  const context = await browser.newContext({viewport, locale: 'zh-CN', reducedMotion: motion});
  if (value) {
    await context.addCookies([{name: config.cookie, value, url: config.url, httpOnly: true, sameSite: 'Lax'}]);
  }
  const page = await context.newPage();
  page.setDefaultTimeout(10000);
  return page;
}

async function shot(locator, name) {
  if (!images) return;
  const prefix = config.skin === 'chunnel-classic' ? '' : `${config.skin}-`;
  await locator.screenshot({path: resolve(images, `${prefix}${name}.png`), animations: 'disabled'});
}

// Hold the real request until the pending UI has been inspected, without
// delaying production interactions or depending on an arbitrary network sleep.
async function whilePending(page, path, action, inspect) {
  const url = `${config.url}${path}`;
  let release, finished, routed = false;
  const paused = new Promise(resolve => { release = resolve; });
  const forwarded = new Promise(resolve => { finished = resolve; });
  const handler = async route => {
    routed = true;
    try { await paused; await route.continue(); }
    finally { finished(); }
  };
  await page.route(url, handler, {times: 1});
  try {
    const request = page.waitForRequest(url);
    await action();
    await request;
    await inspect();
  } finally {
    release();
    if (routed) await forwarded;
    await page.unroute(url, handler);
  }
}

async function checkSpinner(page, icon, animation) {
  assert.equal(await icon.getAttribute('aria-hidden'), 'true');
  assert.equal(await icon.evaluate(el => getComputedStyle(el).animationName), motion === 'reduce' ? 'none' : animation);
  if (motion === 'no-preference') {
    await page.emulateMedia({reducedMotion: 'reduce'});
    assert.equal(await icon.evaluate(el => getComputedStyle(el).animationName), 'none');
    assert.equal(await icon.evaluate(el => getComputedStyle(el).opacity), '1');
    await page.emulateMedia({reducedMotion: motion});
    for (const [attribute, value] of [['data-reduce-motion', 'true'], ['data-motion', 'off']]) {
      const previous = await page.evaluate(([key, value]) => {
        const html = document.documentElement, previous = html.getAttribute(key);
        html.setAttribute(key, value);
        return previous;
      }, [attribute, value]);
      assert.equal(await icon.evaluate(el => getComputedStyle(el).animationName), 'none');
      await page.evaluate(([key, value]) => {
        if (value === null) document.documentElement.removeAttribute(key);
        else document.documentElement.setAttribute(key, value);
      }, [attribute, previous]);
    }
  }
}

try {
  const admin = await actor(config.owner, {width: 1440, height: 920});
  await admin.goto(`${config.url}/admin/redemptions/`);
  const form = admin.locator('[data-issue]');
  await form.locator('[name=title]').fill('冬日读者礼');
  await form.locator('[name=asset]').selectOption('currency:main');
  await form.locator('[name=amount]').fill('1.25');
  await form.locator('[name=count]').fill('2');
  await whilePending(admin, '/api/v1/admin/redemptions', () => form.getByRole('button', {name: '生成兑换码'}).click(), async () => {
    assert.equal(await form.getAttribute('aria-busy'), 'true');
    assert.equal(await form.getByRole('button', {name: '生成中…'}).isDisabled(), true);
    await checkSpinner(admin, admin.locator('[data-issue-status] .redeem-message-icon'), 'rdm-turn');
  });
  await admin.locator('[data-issued]:visible').waitFor();
  assert.equal(await admin.locator('[data-issue-status]').getAttribute('data-tone'), 'success');
  await shot(admin.locator('[data-issued]'), 'admin-issued');
  const codes = (await admin.locator('[data-raw-codes]').inputValue()).split('\n');
  assert.equal(codes.length, 2);
  const downloading = admin.waitForEvent('download');
  await admin.locator('[data-download]').click();
  const download = await downloading;
  assert.equal(download.suggestedFilename(), '兑换码.txt');
  const stream = await download.createReadStream();
  let exported = '';
  for await (const chunk of stream) exported += chunk;
  assert.equal(exported, codes.join('\n') + '\n');
  await admin.locator('[data-dismiss]').click();
  await admin.locator('[data-code-list] article').first().waitFor();
  const status = admin.locator('[data-filter] [name=status]');
  await status.selectOption('exhausted');
  await admin.waitForFunction(() => document.querySelectorAll('[data-code-list] article').length === 1 && document.querySelector('[data-code-list] [data-state=exhausted]'));
  assert.equal(await admin.locator('[data-code-list] article').count(), 1);
  await status.selectOption('disabled');
  await admin.locator('[data-code-list]').getByText('没有匹配的兑换码。').waitFor();
  const search = admin.locator('[data-filter] [name=q]');
  await search.fill('不存在的读者礼');
  const filtered = admin.waitForResponse(response => {
    const url = new URL(response.url());
    return url.pathname === '/api/v1/admin/redemptions' && url.searchParams.get('status') === 'available';
  });
  await status.selectOption('available');
  const filteredResponse = await filtered;
  assert.equal(new URL(filteredResponse.url()).searchParams.get('q'), '不存在的读者礼');
  await admin.locator('[data-list-status]').getByText('共 0 张兑换码。', {exact: true}).waitFor();
  await admin.locator('[data-code-list]').getByText('没有匹配的兑换码。').waitFor();
  await search.fill('冬日读者礼');
  await search.press('Enter');
  await admin.waitForFunction(() => document.querySelectorAll('[data-code-list] [data-state=available]').length === 2);
  await shot(admin.locator('[data-redemption-admin]'), 'admin');
  await admin.setViewportSize({width: 375, height: 812});
  const adminPanel = admin.locator('[data-redemption-admin]');
  assert.ok(await adminPanel.evaluate(el => el.scrollWidth <= el.clientWidth + 1));
  await shot(adminPanel, 'admin-mobile');
  await admin.setViewportSize({width: 1440, height: 920});
  await search.fill('');
  await status.selectOption('');

  const reader = await actor(config.reader, {width: 1280, height: 820});
  await reader.goto(`${config.url}/account/`);
  const entry = reader.locator('a[href="/redeem/"]').first();
  await entry.waitFor({state: 'attached'});
  await reader.goto(new URL(await entry.getAttribute('href'), config.url).href);
  if (['nexora', 'docshub'].includes(config.theme)) {
    assert.equal(await reader.locator(`body.${config.theme}[data-page-kind="redeem"]`).count(), 1);
  } else if (config.style) {
    assert.equal(await reader.locator('html').getAttribute('data-style'), config.style);
  } else {
    assert.equal(await reader.locator('body.is-redeem').count(), 1);
  }
  const panel = reader.locator('[data-redemption]');
  const submit = panel.locator('[data-redeem-submit]');
  const field = panel.getByLabel('兑换码', {exact: true});
  const result = panel.locator('[data-redeem-result]');
  await reader.waitForFunction(() => document.querySelector('[data-redeem-submit]')?.disabled === false);
  const consent = reader.locator('[data-cookie-consent]:visible [data-cookie-reject]');
  if (await consent.count()) await consent.click();
  await shot(panel, 'desktop');

  await whilePending(reader, '/api/v1/social/redemptions', () => panel.locator('summary').click(), async () => {
    assert.equal(await panel.locator('[data-redeem-records]').getAttribute('aria-busy'), 'true');
    await checkSpinner(reader, panel.locator('.redeem-history-status .redeem-message-icon'), 'redeem-turn');
  });
  await panel.getByRole('button', {name: /^确认到账：/}).waitFor();
  await shot(panel, 'pending');
  const settle = panel.getByRole('button', {name: /^确认到账：/});
  await whilePending(reader, `/api/v1/social/redemptions/${await settle.getAttribute('data-redeem-settle')}/retry`, () => settle.click(), async () => {
    assert.equal(await settle.textContent(), '确认中…');
    assert.equal(await settle.isDisabled(), true);
    assert.equal(await submit.isDisabled(), true);
    await checkSpinner(reader, result.locator('.redeem-message-icon'), 'redeem-turn');
  });
  await panel.locator('[data-tone=success]').waitFor();
  assert.match(await result.textContent(), /已到账.*0\.25/);
  await reader.waitForFunction(() => document.querySelectorAll('[data-redeem-settle]').length === 0);
  assert.equal(await field.inputValue(), '');
  await panel.locator('summary').click();

  await field.fill('SHORT');
  await submit.click();
  await reader.getByText('请输入完整的 24 位兑换码，可保留连字符。').waitFor();
  assert.equal(await field.inputValue(), 'SHORT');
  assert.equal(await field.getAttribute('aria-invalid'), 'true');
  assert.equal(await result.getAttribute('aria-atomic'), 'true');
  await shot(panel, 'error');
  await field.fill(codes[1]);
  await whilePending(reader, '/api/v1/social/redemptions/preview', () => submit.click(), async () => {
    assert.equal(await submit.textContent(), '核对中…');
    assert.equal(await submit.isDisabled(), true);
    assert.equal(await field.evaluate(el => el.readOnly), true);
    await checkSpinner(reader, result.locator('.redeem-message-icon'), 'redeem-turn');
    await shot(panel, 'loading');
  });
  await panel.locator('[data-tone=preview]').waitFor();
  assert.equal(await submit.textContent(), '确认领取');
  assert.equal(await submit.getAttribute('data-busy'), null);
  await shot(panel, 'preview');
  await field.fill(codes[0].toLowerCase());
  assert.equal(await result.isVisible(), false);
  await panel.getByRole('button', {name: '核对兑换码'}).click();
  await panel.locator('[data-tone=preview]').waitFor();
  assert.match(await result.textContent(), /可领取.*1\.25/);
  await whilePending(reader, '/api/v1/social/redemptions', () => panel.getByRole('button', {name: '确认领取'}).click(), async () => {
    assert.equal(await submit.textContent(), '确认中…');
    assert.equal(await submit.isDisabled(), true);
    assert.equal(await result.getAttribute('data-tone'), 'loading');
  });
  await panel.locator('[data-tone=success]').waitFor();
  assert.match(await result.textContent(), /已到账.*1\.25/);
  assert.equal(await submit.textContent(), '核对兑换码');
  assert.equal(await submit.getAttribute('data-busy'), null);
  if (motion === 'reduce') assert.equal(await result.locator('.redeem-message-copy').evaluate(el => getComputedStyle(el).animationName), 'none');

  await reader.setViewportSize({width: 375, height: 812});
  await panel.locator('summary').click();
  const entries = panel.locator('.redeem-entries li');
  await reader.waitForFunction(() => document.querySelectorAll('.redeem-entries li').length === 2);
  assert.equal(await entries.count(), 2);
  assert.equal(await field.evaluate(el => el.matches(':user-invalid')), false);
  assert.ok(await panel.evaluate(el => el.scrollWidth <= el.clientWidth + 1));
  await shot(panel, 'mobile');

  await reader.goto(`${config.url}/billing/#redeem`);
  await field.fill(codes[0]);
  await submit.click();
  await panel.locator('[data-tone=success]').waitFor();
  assert.match(await result.textContent(), /此前已领取/);
  const guest = await actor(null, {width: 360, height: 780});
  await guest.goto(`${config.url}/redeem/`);
  await guest.locator('[data-redeem-guest]:visible').waitFor();
  assert.equal(await guest.locator('[data-redeem-form]').isVisible(), false);

  await admin.locator('[data-reload]').click();
  await admin.getByText('已到账', {exact: true}).first().waitFor();
  admin.once('dialog', dialog => dialog.accept());
  await admin.locator('[data-code-list]').getByRole('button', {name: '停用'}).click();
  await admin.locator('[data-code-list] [data-state=disabled]').waitFor();
  await field.fill(codes[1]);
  await submit.click();
  await panel.locator('[data-tone=error]').waitFor();
  assert.equal(await field.inputValue(), codes[1]);
  assert.equal(await submit.isDisabled(), false);
  assert.equal(await submit.getAttribute('data-busy'), null);
  assert.equal(await field.evaluate(el => el.readOnly), false);
} finally {
  await browser.close();
}
