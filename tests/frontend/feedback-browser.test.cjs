const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const { chromium, firefox, webkit } = require('playwright');
const { compile } = require('./helpers/typescript.cjs');

const code = process.env.NEWPRESS_FEEDBACK_GENERATED
  ? fs.readFileSync('internal/coreui/assets/js/newpress-feedback.js', 'utf8')
  : compile('frontend/shared/feedback-global.ts');
const css = fs.readFileSync(process.env.NEWPRESS_FEEDBACK_GENERATED
  ? 'internal/coreui/assets/css/newpress-feedback.css'
  : 'internal/coreui/assets/css/newpress-feedback.source.css', 'utf8');
const markup = `<form id="form"><p id="status" role="status"></p><label>名称<input name="title" value="未保存的内容"></label>
  <div style="height:2400px"></div><button id="save" type="submit">保存</button></form>
  <dialog id="dialog"><form method="dialog"><h2>表单设置</h2><p id="modal-error" role="alert" hidden></p>
  <label>备注<input id="modal-input"></label><div style="height:900px"></div><button id="modal-submit" type="button">保存设置</button></form></dialog>`;

test('unified feedback stays visible and preserves form interactions', async t => {
  const browser = await ({ chromium, firefox, webkit }[process.env.NEWPRESS_FEEDBACK_BROWSER || 'chromium']).launch();
  t.after(() => browser.close());
  async function fixture(s, html = markup, viewport = { width: 1280, height: 800 }) {
    const context = await browser.newContext({ viewport, reducedMotion: 'reduce' });
    s.after(() => context.close());
    const page = await context.newPage(), errors = [];
    page.on('pageerror', error => errors.push(error.message));
    s.after(() => assert.deepEqual(errors, []));
    await page.setContent(`<html lang="zh-CN"><head><style>${css} #status {overflow-wrap:anywhere} dialog {width:500px;max-width:80vw;max-height:70vh;overflow:auto} </style></head><body>${html}</body></html>`);
    await page.evaluate(() => document.querySelector('#form')?.addEventListener('submit', event => event.preventDefault()));
    await page.addScriptTag({ content: code });
    const report = (message, tone = 'error', selector = '#status') => page.locator(selector).evaluate((node, {message, tone}) => {
      node.textContent = message; node.dataset.tone = tone; node.hidden = false;
    }, { message, tone });
    const count = n => page.waitForFunction(n => document.querySelectorAll('.np-feedback').length === n, n);
    const inView = async () => {
      const box = await page.locator('.np-feedback').last().boundingBox();
      assert.ok(box && box.x >= 0 && box.y >= 0 && box.x + box.width <= viewport.width + 1 && box.y + box.height <= viewport.height + 1, JSON.stringify(box));
    };
    return { page, report, count, inView };
  }

  await t.test('an offscreen async error is persistent, safe, deduplicated and does not move the form', async s => {
    const f = await fixture(s);
    await f.page.locator('#save').focus();
    const position = await f.page.evaluate(() => window.scrollY);
    const buttonPosition = await f.page.locator('#save').boundingBox();
    assert.ok(position > 1000);
    const message = '保存失败：<img src=x onerror=alert(1)>，请检查配置后重试。';
    await f.report(message); await f.count(1); await f.inView();
    assert.equal((await f.page.locator('#save').boundingBox()).y, buttonPosition.y, 'adding the inline error keeps the visible form anchored');
    assert.equal(await f.page.evaluate(() => document.activeElement.id), 'save');
    assert.equal(await f.page.locator('[name=title]').inputValue(), '未保存的内容');
    assert.equal(await f.page.locator('.np-feedback p').textContent(), message);
    assert.equal(await f.page.locator('.np-feedback img').count(), 0);
    await f.report(message); await f.count(1);
    await new Promise(resolve => setTimeout(resolve, 6100));
    await f.count(1);
    await f.page.getByRole('button', { name: '关闭提示', exact: true }).click(); await f.count(0);
    await f.report(message); await f.count(1);
    await f.page.getByRole('button', { name: '查看详情', exact: true }).click();
    assert.equal(await f.page.evaluate(() => document.activeElement.id), 'status');
    assert.ok(await f.page.evaluate(() => window.scrollY < 100));
    await f.report('已保存', 'success'); await f.count(0);
  });

  await t.test('browsers without the popover API or selector keep body and modal feedback usable', async s => {
    const f = await fixture(s);
    await f.page.evaluate(() => {
      for (const name of ['showPopover', 'hidePopover']) Object.defineProperty(HTMLElement.prototype, name, { configurable: true, value: undefined });
      const matches = Element.prototype.matches;
      Element.prototype.matches = function (selector) {
        if (selector.includes(':popover-open')) throw new DOMException('Unsupported pseudo-class', 'SyntaxError');
        return matches.call(this, selector);
      };
    });
    await f.report('旧浏览器也需要保留错误与重试入口。');
    await f.count(1); await f.inView();
    assert.equal(await f.page.locator('[data-feedback-stack]').getAttribute('popover'), null);
    await f.page.locator('#dialog').evaluate(dialog => dialog.showModal());
    await f.page.waitForFunction(() => document.querySelector('#dialog [data-feedback-stack]'));
    await f.page.getByRole('button', { name: '关闭提示', exact: true }).click();
    await f.count(0);
    await f.page.locator('#dialog').evaluate(dialog => dialog.close());
    await f.report('弹窗关闭后仍可显示后续错误。');
    await f.count(1); await f.inView();
  });

  await t.test('admin feedback clears the actual toolbar after a responsive resize and leaves the save dock usable', async s => {
    const f = await fixture(s, `<style>.admin-topbar{position:fixed;inset:0 0 auto;height:64px}.admin-topbar button{position:absolute;right:16px;bottom:8px;width:90px;height:44px}@media(max-width:600px){.admin-topbar{height:112px}}</style><header class=admin-topbar><button id=appearance type=button>切换外观</button></header><form id=form><p id=status role=status style='margin-top:130px'></p><footer style='position:fixed;inset:auto 0 0;height:72px'><button id=save type=submit style='position:absolute;right:16px;bottom:16px;width:90px;height:44px'>保存设置</button></footer></form>`);
    await f.page.evaluate(() => {
      document.body.classList.add('admin-workbench');
      document.querySelector('#appearance').addEventListener('click', () => { window.appearanceClicks = (window.appearanceClicks || 0) + 1; });
      document.querySelector('#form').addEventListener('submit', () => { window.saveClicks = (window.saveClicks || 0) + 1; });
    });
    await f.report('预览失败，保留当前草稿，请重试。'); await f.count(1);
    for (const viewport of [{width:1280,height:800},{width:390,height:640}]) {
      await f.page.setViewportSize(viewport);
      await f.page.waitForFunction(() => document.querySelector('.np-feedback').getBoundingClientRect().top >= document.querySelector('.admin-topbar').getBoundingClientRect().bottom + 15);
      await f.page.locator('#appearance').click({timeout:1500});
      await f.page.locator('#save').click({timeout:1500});
    }
    assert.equal(await f.page.evaluate(() => window.appearanceClicks), 2);
    assert.equal(await f.page.evaluate(() => window.saveClicks), 2);
    assert.equal(await f.page.locator('.np-feedback').count(), 1);
  });

  await t.test('persistent editor errors leave the original save button available for retry', async s => {
    for (const viewport of [{width:1280,height:800},{width:390,height:640}]) {
      const f = await fixture(s, `<form id="form"><header style="position:fixed;inset:0 0 auto;height:80px"><button id="save" type="submit" style="position:absolute;top:16px;right:24px;width:90px;height:44px">保存</button></header><p id="status" role="status" style="margin-top:100px"></p></form>`, viewport);
      await f.page.evaluate(() => {
        document.body.classList.add('is-writing-workspace');
        document.querySelector('#form').addEventListener('submit', () => { window.retryClicks = (window.retryClicks || 0) + 1; });
      });
      await f.report('保存结果暂未确认，请点击保存重试原请求。');
      await f.count(1); await f.inView();
      await f.page.locator('#save').click({timeout:1500});
      assert.equal(await f.page.evaluate(() => window.retryClicks), 1);
      assert.equal(await f.page.locator('.np-feedback').count(), 1, 'the error remains available while retrying');
      await f.page.getByRole('button', {name:'关闭提示',exact:true}).click();
      await f.count(0);
    }
  });

  await t.test('server errors, inserted regions and late hidden errors use the same presenter', async s => {
    const f = await fixture(s, '<p class="admin-field-error">地址格式不正确</p><section id="region"></section><div id="hidden" hidden><p role="alert">稍后显示的错误</p></div>');
    await f.count(1);
    await f.page.locator('#region').evaluate(node => { node.innerHTML = '<p class="form-error">保存失败</p>'; });
    await f.count(2);
    await f.page.locator('#hidden').evaluate(node => node.hidden = false); await f.count(3);
    await f.page.locator('#region').evaluate(node => node.replaceChildren()); await f.count(2);
    await f.page.locator('#hidden').evaluate(node => node.hidden = true); await f.count(1);
    await f.page.addScriptTag({ content: code }); await f.count(1);
    assert.equal(await f.page.locator('[data-feedback-stack]').count(), 1);
  });

  await t.test('duplicate summaries survive until all sources resolve', async s => {
    const f = await fixture(s, '<p id="one" data-tone="error">字段有误</p><p id="two" data-tone="error">字段有误</p>');
    await f.count(1);
    await f.report('', '', '#one'); await f.count(1);
    await f.report('另一个错误', 'error', '#one'); await f.count(2);
    await f.report('', '', '#two'); await f.count(1);
    assert.equal(await f.page.locator('.np-feedback p').textContent(), '另一个错误');
    await f.report('', '', '#one'); await f.count(0);
  });

  await t.test('modal errors remain visible above scrolling and clipping, with operable dismissal', async s => {
    const f = await fixture(s);
    await f.page.locator('#dialog').evaluate(dialog => { dialog.style.transform = 'translateY(0)'; dialog.showModal(); });
    await f.page.locator('#modal-submit').focus();
    await f.report('弹窗内保存失败', 'error', '#modal-error'); await f.count(1); await f.inView();
    assert.equal(await f.page.evaluate(() => document.activeElement.id), 'modal-submit');
    assert.equal(await f.page.locator('#dialog [data-feedback-stack]').count(), 1);
    await f.page.getByRole('button', { name: '关闭提示', exact: true }).click(); await f.count(0);
    assert.equal(await f.page.evaluate(() => document.activeElement.id), 'modal-submit');
    await f.report('再次失败', 'error', '#modal-error'); await f.count(1);
    await f.page.locator('#dialog').evaluate(dialog => dialog.close()); await f.count(0);
  });

  await t.test('modal summaries leave close and retry actions clickable without dismissing the error', async s => {
    const f = await fixture(s, `<dialog id="dialog" style="position:fixed;inset:16px 16px auto auto;margin:0;padding:16px;width:480px"><header style="display:flex;justify-content:flex-end"><button id="dialog-close" type="button" style="width:100px;height:44px">关闭订单</button></header><div class="shop-dialog-body" style="overflow:auto;max-height:50vh"><form id="form"><p id="status" role="alert" hidden></p><button id="save" type="submit" style="height:44px">重试原请求</button></form></div></dialog>`);
    await f.page.evaluate(() => {
      const dialog = document.querySelector('#dialog'); dialog.showModal();
      document.querySelector('#dialog-close').addEventListener('click', () => dialog.close());
      document.querySelector('#form').addEventListener('submit', () => { window.retryClicks = (window.retryClicks || 0) + 1; });
    });
    await f.report('订单回执尚未确认，请保留原请求并重试。'); await f.count(1);
    await f.page.locator('#save').click({timeout:1500});
    assert.equal(await f.page.evaluate(() => window.retryClicks), 1);
    await f.page.locator('#dialog-close').click({timeout:1500});
    assert.equal(await f.page.locator('#dialog').evaluate(dialog => dialog.open), false);
  });

  await t.test('native required fields share one summary and preserve browser focus', async s => {
    const f = await fixture(s, '<form id="form"><label>名称<input id="title" name="title" required></label><label>邮箱<input name="email" type="email" required></label><button>提交</button></form>');
    await f.page.locator('#form').evaluate(form => form.checkValidity());
    await f.page.waitForTimeout(40); await f.count(0);
    await f.page.getByRole('button', {name:'提交',exact:true}).click(); await f.count(1);
    assert.equal(await f.page.locator('.np-feedback strong').textContent(), '请检查表单');
    assert.match(await f.page.locator('.np-feedback p').textContent(), /名称/);
    assert.equal(await f.page.evaluate(() => document.activeElement.id), 'title');
    await f.page.locator('#title').fill('有效名称'); await f.count(0);
    await f.page.getByRole('button', {name:'提交',exact:true}).click(); await f.count(1);
    assert.match(await f.page.locator('.np-feedback p').textContent(), /邮箱/);
    await f.page.locator('[name=email]').fill('reader@example.test'); await f.count(0);
  });

  await t.test('small screens wrap long errors and keep closing controls accessible in dark mode', async s => {
    const f = await fixture(s, markup, { width: 360, height: 640 });
    await f.page.evaluate(() => document.documentElement.dataset.mode = 'dark');
    await f.page.locator('#save').focus();
    await f.report('无法保存：' + '这是一条需要完整阅读的错误说明。'.repeat(60) + 'x'.repeat(200));
    await f.count(1); await f.inView();
    assert.equal(await f.page.locator('.np-feedback').evaluate(node => getComputedStyle(node).backgroundColor), 'rgb(37, 35, 33)');
    const button = await f.page.getByRole('button', { name: '关闭提示', exact: true }).boundingBox();
    assert.ok(button.width >= 44 && button.height >= 44);
    assert.equal(await f.page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), true);
    if (process.env.NEWPRESS_FEEDBACK_SCREENSHOTS) {
      fs.mkdirSync('output/playwright', {recursive:true});
      await f.page.screenshot({path:'output/playwright/feedback-mobile-dark.png'});
    }
    await f.page.getByRole('button', { name: '关闭提示', exact: true }).click(); await f.count(0);
  });

  await t.test('legacy toast entry points route through one stack and explicit success still expires', async s => {
    const f = await fixture(s);
    await f.page.addScriptTag({content:compile('frontend/core/admin-feedback.ts')});
    await f.page.evaluate(() => {
      window.ChunnelAdmin.showToast('统一显示', 'error');
      window.NewPressFeedback.show('统一显示', 'error');
    });
    await f.count(1);
    assert.equal(await f.page.locator('.np-feedback p').textContent(), '统一显示');
    await f.page.getByRole('button', { name: '关闭提示', exact: true }).click(); await f.count(0);
    await f.page.mouse.move(0, 700);
    await f.page.evaluate(() => window.NewPressFeedback.show('已保存', 'success', {duration:100}));
    await f.count(1);
    await f.count(0);
  });
});

test('feedback loader covers the first failure, delayed assets and retry', async t => {
  const browser = await ({ chromium, firefox, webkit }[process.env.NEWPRESS_FEEDBACK_BROWSER || 'chromium']).launch();
  t.after(() => browser.close());
  const loader = process.env.NEWPRESS_FEEDBACK_GENERATED
    ? fs.readFileSync('internal/coreui/assets/js/newpress-feedback-loader.js', 'utf8')
    : compile('frontend/shared/feedback-loader.ts');
  async function fixture(s, { initial = '', statusAttributes = 'data-tone="error"', hold = false, fail = false, emptyRuntime = false, holdRuntime = false, clock = false } = {}) {
    const context = await browser.newContext(); s.after(() => context.close());
    const page = await context.newPage(), requests = [], errors = [], waiting = new Set();
    let release, releaseRuntime, rejectStyle = fail, holdNextStyle = hold, holdNextRuntime = holdRuntime, empty = emptyRuntime;
    s.after(() => { for (const resume of waiting) resume(); });
    page.on('pageerror', error => errors.push(error.message)); s.after(() => assert.deepEqual(errors, []));
    if (clock) await page.clock.install();
    const pause = set => new Promise(resolve => {
      const resume = () => { waiting.delete(resume); resolve(); }; waiting.add(resume); set(resume);
    });
    await page.route('**/*', async route => {
      const path = new URL(route.request().url()).pathname; requests.push(path);
      if (path.endsWith('feedback-loader.js')) return route.fulfill({contentType:'text/javascript',body:loader});
      if (path.endsWith('feedback.js')) {
        if (empty) { empty = false; return route.fulfill({contentType:'text/javascript',body:''}); }
        if (holdNextRuntime) {
          holdNextRuntime = false; await pause(resume => releaseRuntime = resume);
          // Removing a timed-out script may cancel its request in some engines.
          return route.fulfill({contentType:'text/javascript',body:'window.__lateFeedbackRuntime = (window.__lateFeedbackRuntime || 0) + 1;\n'+code}).catch(() => {});
        }
        return route.fulfill({contentType:'text/javascript',body:code});
      }
      if (path.endsWith('feedback.css')) {
        if (rejectStyle) { rejectStyle = false; return route.abort(); }
        if (holdNextStyle) {
          holdNextStyle = false; await pause(resume => release = resume);
          return route.fulfill({contentType:'text/css',body:css}).catch(() => {});
        }
        return route.fulfill({contentType:'text/css',body:css});
      }
      return route.fulfill({contentType:'text/html; charset=utf-8',body:`<html><head><meta charset="utf-8"><script src="/core-assets/test/js/newpress-feedback-loader.js" defer></script></head><body><form><label>标题<input name="title" required></label><button>保存</button><p id="status" ${statusAttributes}>${initial}</p></form></body></html>`});
    });
    await page.goto('http://localhost:41632/', {waitUntil:'domcontentloaded'});
    await page.waitForFunction(() => !!window.NewPressFeedback);
    const held = async get => { for (let i=0;i<200 && !get();i++) await page.waitForTimeout(10); assert.ok(get(), 'the route must receive the held request'); };
    const resume = async get => { await held(get); get()(); };
    return {page, requests, holdStyle() { holdNextStyle = true; },
      waitForStyle: () => held(() => release), waitForRuntime: () => held(() => releaseRuntime),
      release: () => resume(() => release), releaseRuntime: () => resume(() => releaseRuntime) };
  }
  await t.test('ordinary clicks, typing and a successful form use no feedback assets', async s => {
    const f = await fixture(s);
    await f.page.evaluate(() => {
      document.querySelector('form').addEventListener('submit', event => event.preventDefault());
      const choice = document.createElement('button'); choice.textContent = '拒绝可选'; document.body.append(choice);
    });
    await f.page.getByRole('button', {name:'拒绝可选'}).click();
    const title = f.page.locator('[name=title]');
    await title.click(); await title.pressSequentially('abc'); await title.press('Enter');
    await f.page.waitForLoadState('networkidle');
    assert.deepEqual(f.requests.filter(path => /newpress-feedback\.(css|js)$/.test(path)), []);
    await title.fill(''); await title.press('Enter');
    await f.page.locator('.np-feedback strong').filter({hasText:'请检查表单'}).waitFor();
    assert.equal(f.requests.filter(path => path.endsWith('feedback.js')).length, 1);
  });
  await t.test('empty outlets stay quiet and an error appearing later starts presentation', async s => {
    const f = await fixture(s);
    assert.equal(f.requests.some(path => path.endsWith('feedback.css')), false);
    await f.page.locator('#status').evaluate(node => node.textContent='网络保存失败');
    await f.page.locator('.np-feedback p').filter({hasText:'网络保存失败'}).waitFor();
    assert.ok(f.requests.includes('/core-assets/test/css/newpress-feedback.css'));
    assert.equal(f.requests.filter(path => path.endsWith('feedback.js')).length, 1);
  });
  for (const change of ['text-node', 'nested-text', 'role', 'error-marker', 'display']) {
    await t.test(`a ${change} update announces the first error without another interaction`, async s => {
      const initial = change === 'text-node' ? ' ' : change === 'nested-text' ? '<span> </span>' : '后台同步失败';
      const statusAttributes = change === 'role' ? 'role="status"' : change === 'error-marker' ? '' :
        change === 'display' ? 'data-tone="error" style="display:none"' : 'data-tone="error"';
      const f = await fixture(s, { initial, statusAttributes });
      assert.equal(f.requests.some(path => path.endsWith('feedback.css')), false);
      await f.page.locator('#status').evaluate((node, change) => {
        if (change === 'text-node') node.firstChild.nodeValue = '后台同步失败';
        if (change === 'nested-text') node.querySelector('span').textContent = '后台同步失败';
        if (change === 'role') node.setAttribute('role', 'alert');
        if (change === 'error-marker') node.setAttribute('data-feedback-error', '');
        if (change === 'display') node.style.display = '';
      }, change);
      await f.page.locator('.np-feedback p').filter({ hasText: '后台同步失败' }).waitFor({ timeout: 2500 });
      assert.equal(f.requests.filter(path => path.endsWith('feedback.js')).length, 1);
    });
  }
  await t.test('repeated changes to one quiet subtree are inspected once per batch', async s => {
    const f = await fixture(s, { statusAttributes: '' });
    const scans = await f.page.locator('#status').evaluate(async node => {
      const original = node.querySelectorAll;
      let queries = 0;
      node.querySelectorAll = function(...args) { queries++; return original.apply(this, args); };
      for (let i = 0; i < 100; i++) node.className = 'sync-' + i;
      await Promise.resolve();
      node.querySelectorAll = original;
      return queries;
    });
    assert.equal(scans, 1);
    assert.equal(f.requests.some(path => path.endsWith('feedback.css')), false);
  });
  await t.test('server-rendered errors load automatically without user interaction', async s => {
    const f = await fixture(s, {initial:'服务器校验失败'});
    await f.page.locator('.np-feedback p').filter({hasText:'服务器校验失败'}).waitFor();
  });
  await t.test('a corrected field never announces an obsolete error when the slow presenter arrives', async s => {
    const f = await fixture(s, {hold:true});
    await f.page.evaluate(() => {
      window.validationNotices = [];
      new MutationObserver(records => {
        for (const record of records) for (const node of record.addedNodes) {
          if (node instanceof Element && node.matches('.np-feedback')) window.validationNotices.push(node.textContent);
        }
      }).observe(document.body, {subtree:true, childList:true});
    });
    await f.page.getByRole('button', {name:'保存'}).click(); await f.waitForStyle();
    await f.page.locator('[name=title]').fill('已在加载期间更正'); await f.release();
    await f.page.waitForFunction(() => window.NewPressFeedback?.ready);
    await f.page.waitForLoadState('networkidle');
    assert.deepEqual(await f.page.evaluate(() => window.validationNotices), []);
  });
  await t.test('first native validation survives a slow asset download and clears after editing', async s => {
    const f = await fixture(s, {hold:true});
    await f.page.getByRole('button', {name:'保存',exact:true}).click();
    await f.release();
    await f.page.locator('.np-feedback strong').filter({hasText:'请检查表单'}).waitFor();
    await f.page.locator('[name=title]').fill('已填写');
    await f.page.waitForFunction(() => !document.querySelector('.np-feedback'));
  });
  await t.test('explicit notices wait for CSS and their handles remain dismissible', async s => {
    const f = await fixture(s, {hold:true});
    await f.page.evaluate(() => { window.notice = window.NewPressFeedback.show('操作失败', 'error'); });
    assert.equal(await f.page.locator('.np-feedback').count(), 0);
    await f.release(); await f.page.locator('.np-feedback').waitFor();
    await f.page.evaluate(() => window.notice.dismiss());
    await f.page.waitForFunction(() => !document.querySelector('.np-feedback'));
  });
  await t.test('a 200 response without initialization preserves notices and retries', async s => {
    const f = await fixture(s, {emptyRuntime:true});
    await f.page.evaluate(() => { window.retained = window.NewPressFeedback.show('初始化前保留的提示', 'error'); });
    await f.page.waitForFunction(() => !document.querySelector('link[rel=stylesheet]'), { }, {timeout:2500});
    assert.equal(await f.page.evaluate(() => !!window.NewPressFeedback.ready), false);
    await f.page.evaluate(() => window.NewPressFeedback.show('重新加载成功', 'error'));
    await f.page.locator('.np-feedback p').filter({hasText:'初始化前保留的提示'}).waitFor();
    await f.page.locator('.np-feedback p').filter({hasText:'重新加载成功'}).waitFor();
    assert.equal(f.requests.filter(path => path.endsWith('feedback.js')).length, 2);
    await f.page.evaluate(() => window.retained.dismiss());
    assert.equal(await f.page.locator('.np-feedback p').filter({hasText:'初始化前保留的提示'}).count(), 0);
  });
  await t.test('a stylesheet deadline keeps inline errors and allows a new attempt', async s => {
    const f = await fixture(s, {initial:'仍可核对的原错误',hold:true,clock:true});
    await f.waitForStyle();
    await f.page.clock.fastForward(15001);
    assert.equal(await f.page.locator('link[rel=stylesheet]').count(), 0);
    assert.equal(await f.page.locator('#status').textContent(), '仍可核对的原错误');
    await f.page.evaluate(() => window.NewPressFeedback.show('截止后重试成功', 'error'));
    await f.page.locator('.np-feedback p').filter({hasText:'截止后重试成功'}).waitFor();
    await f.release(); await f.page.waitForTimeout(60);
    assert.equal(f.requests.filter(path => path.endsWith('feedback.css')).length, 2);
    assert.equal(f.requests.filter(path => path.endsWith('feedback.js')).length, 1);
    assert.equal(await f.page.locator('[data-feedback-stack]').count(), 1);
  });
  await t.test('a late runtime cannot initialize before the retry stylesheet is ready', async s => {
    const f = await fixture(s, {holdRuntime:true,clock:true});
    await f.page.evaluate(() => window.NewPressFeedback.show('保留到恢复', 'error'));
    await f.waitForRuntime();
    await f.page.clock.fastForward(15001);
    assert.equal(await f.page.locator('script[data-feedback-runtime]').count(), 0);
    f.holdStyle(); await f.page.evaluate(() => window.NewPressFeedback.show('恢复后再显示', 'error'));
    await f.releaseRuntime(); await f.page.waitForTimeout(60);
    assert.equal(await f.page.evaluate(() => !!window.NewPressFeedback.ready), false);
    assert.equal(await f.page.locator('[data-feedback-stack]').count(), 0);
    await f.release();
    await f.page.locator('.np-feedback p').filter({hasText:'保留到恢复'}).waitFor();
    await f.page.locator('.np-feedback p').filter({hasText:'恢复后再显示'}).waitFor();
    assert.equal(await f.page.locator('[data-feedback-stack]').count(), 1);
  });
  await t.test('failed download preserves inline errors and a subsequent action retries', async s => {
    const f = await fixture(s, {initial:'字段有误',fail:true});
    await f.page.waitForFunction(() => !document.querySelector('link'));
    assert.equal(await f.page.locator('#status').textContent(), '字段有误');
    await f.page.evaluate(() => window.NewPressFeedback.show('请重试', 'error'));
    await f.page.locator('.np-feedback p').filter({hasText:'请重试'}).waitFor();
    assert.equal(f.requests.filter(path => path.endsWith('feedback.css')).length, 2);
  });
});
