// Real theme routes and assets. Stress content is added only in browser memory;
// business writes are intercepted and the Go fixture verifies its stores on stop.
import assert from 'node:assert/strict';
import { readFile, writeFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { chromium, firefox, webkit } from 'playwright';

const directory = resolve(process.argv[2]);
const fixture = JSON.parse(await readFile(resolve(directory, 'fixture.json'), 'utf8'));
const engines = { chromium, firefox, webkit };
const selected = process.argv[3] && process.argv[3] !== 'all' ? [process.argv[3]] : Object.keys(engines);
const evidence = [];
for (const engine of selected) {
  const browser = await engines[engine].launch();
  const scenarios = process.argv[4] === 'smoke' ? [{ width: 390, height: 640, color: 'light' }] : [
    { width: 390, height: 640, color: 'light' }, { width: 844, height: 390, color: 'dark' },
    ...(engine === 'chromium' ? [{ width: 320, height: 568, color: 'dark' }, { width: 1280, height: 900, color: 'light' }] : []),
  ];
  try {
    for (const { width, height, color } of scenarios) {
      const context = await browser.newContext({ viewport: { width, height }, colorScheme: color, reducedMotion: 'reduce' });
      await context.addInitScript(color => {
        localStorage.setItem('newpress.colorMode', color); localStorage.setItem('docshub:mode', color);
      }, color);
      const page = await context.newPage(), errors = [], failedAssets = [];
      page.setDefaultTimeout(10000);
      page.on('pageerror', error => errors.push(error.message));
      page.on('response', response => {
        if (response.status() >= 400 && ['script', 'stylesheet'].includes(response.request().resourceType())) failedAssets.push(response.url());
      });
      await context.route('**/*', route => {
        const request = route.request();
        if (!['GET', 'HEAD'].includes(request.method())) return route.fulfill({ status: 409, contentType: 'application/json', body: '{"error":"isolated acceptance"}' });
        if (new URL(request.url()).origin !== new URL(fixture.base).origin) return route.abort();
        return route.continue();
      });
      const check = name => { evidence.push({ theme: fixture.theme, engine, width, height, color, check: name }); };
      const visible = selector => page.locator(`${selector}:visible`).first();
      const activate = async (selector, trigger) => {
        if (await visible(trigger).count()) await visible(trigger).click();
        else await page.evaluate(selector => window.Chunnel.setOverlay(document.querySelector(selector), true), selector);
      };
      const open = async (selector, action) => {
        if (action) await action();
        else await page.locator(selector).evaluate(dialog => { dialog.hidden = false; dialog.showModal(); });
        await page.locator(`${selector}[open]`).waitFor();
        await page.waitForFunction(selector => document.querySelector(selector)?.hasAttribute('data-public-dialog'), selector);
      };
      const closed = selector => page.waitForFunction(selector => !document.querySelector(selector)?.open, selector);
      const dismiss = async selector => { await page.locator(selector).locator('.np-dialog-close').first().click(); await closed(selector); };
      const stress = async (selector, scrollSelector = '.np-dialog-body') => {
        const dialog = page.locator(selector), scroller = dialog.locator(scrollSelector).first();
        await scroller.evaluate(el => {
          const content = document.createElement('div'); content.dataset.dialogStress = '';
          for (let i = 0; i < 40; i++) { const p = document.createElement('p'); p.textContent = `第 ${i + 1} 条长内容：滚动查看详细说明，关闭按钮应始终可见。`; content.append(p); }
          el.append(content);
        });
        await page.evaluate(() => document.fonts.ready);
        await dialog.evaluate(async el => {
          await Promise.allSettled(el.getAnimations().map(animation => animation.finished));
          // Native dialog layout and viewport locks can settle on a later
          // rendering update, even when the runtime has already initialized.
          for (let i=0;i<2;i++) await new Promise(resolve => requestAnimationFrame(resolve));
        });
        const inspect = () => dialog.evaluate(el => {
          const s = getComputedStyle(el), h = el.querySelector('.np-dialog-header'), b = el.querySelector('.np-dialog-body');
          return {rect:el.getBoundingClientRect().toJSON(),padding:s.padding,display:s.display,transform:s.transform,
            header:h?.getBoundingClientRect().toJSON(),body:b?.getBoundingClientRect().toJSON(),
            animations:el.getAnimations().map(a => ({state:a.playState,time:a.currentTime,timing:a.effect?.getComputedTiming()}))};
        });
        const close = dialog.locator('.np-dialog-close').first(), before = await close.boundingBox(), beforeState = await inspect();
        assert.ok(before && before.width >= 44 && before.height >= 44, `${selector}: accessible close target`);
        assert.ok(before.x >= 0 && before.y >= 0 && before.x + before.width <= width + 1 && before.y + before.height <= height + 1, `${selector}: close fits viewport`);
        const y = await page.evaluate(() => scrollY);
        await scroller.evaluate(el => { el.scrollTop = el.scrollHeight; });
        assert.ok(await scroller.evaluate(el => el.scrollTop > 0), `${selector}: content really scrolls`);
        const after = await close.boundingBox();
        assert.ok(after && Math.abs(after.y - before.y) < 1 && Math.abs(after.x - before.x) < 1, `${selector}: close stays stationary ${JSON.stringify({before,after,beforeState,afterState:await inspect()})}`);
        assert.ok(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth + 1), `${selector}: no horizontal overflow`);
        await page.mouse.move(2, 2); await page.mouse.wheel(0, 500);
        await page.waitForTimeout(60);
        assert.equal(await page.evaluate(() => scrollY), y, `${selector}: page cannot scroll through modal`);
        await page.screenshot({ path: resolve(directory, `${engine}-${width}-${selector.replace(/[^a-z0-9-]/gi, '')}-scrolled.png`) });
        await close.focus(); await page.keyboard.press('Tab');
        assert.ok(await dialog.evaluate(el => el.contains(document.activeElement)), `${selector}: keyboard focus stays inside`);
        await dialog.locator('[data-dialog-stress]').evaluateAll(nodes => nodes.forEach(node => node.remove()));
        check(`${selector}: long content, stationary 44px close, viewport, scroll lock and keyboard focus`);
      };
      const backdrop = async selector => {
        const dialog = page.locator(selector), close = dialog.locator('.np-dialog-close').first();
        const rect = await close.boundingBox();
        await page.mouse.move(rect.x - 10, rect.y + rect.height / 2); await page.mouse.down();
        await page.mouse.move(2, 2); await page.mouse.up();
        assert.equal(await dialog.evaluate(el => el.open), true, `${selector}: dragging from content does not dismiss`);
        await page.mouse.click(2, 2); await closed(selector);
        check(`${selector}: deliberate backdrop click closes; dragging out does not`);
      };
      try {
        await page.goto(fixture.base + '/', { waitUntil: 'networkidle' });
        assert.equal(await page.locator('script[src*="newpress-dialogs-runtime.js"], link[href*="newpress-dialogs.css"]').count(), 0, 'quiet homepage defers dialog presentation');
        if (await visible('[data-cookie-reject]').count()) await visible('[data-cookie-reject]').click();
        if (fixture.theme === 'docshub' && width <= 760) {
          await visible('[data-menu-toggle]').click();
          const close = page.locator('[data-sidebar-close]'), before = await close.boundingBox();
          assert.ok(before && before.width >= 44 && before.height >= 44, 'navigation close target is ready on first open');
          assert.equal(await page.evaluate(() => getComputedStyle(document.documentElement).overflow), 'hidden', 'navigation locks the page without optional dialog CSS');
          await page.locator('.sidebar-content').evaluate(el => { el.scrollTop = el.scrollHeight; });
          assert.ok(await page.locator('.sidebar-content').evaluate(el => el.scrollTop > 0), 'navigation really scrolls');
          assert.equal((await close.boundingBox()).y, before.y, 'navigation close remains stationary');
          await close.click();
          assert.equal(await page.evaluate(() => document.activeElement?.hasAttribute('data-menu-toggle')), true, 'navigation restores launcher focus');
          assert.equal(await page.locator('script[src*="newpress-dialogs-runtime.js"], link[href*="newpress-dialogs.css"]').count(), 0, 'first navigation use must not depend on optional dialog presentation');
          check('mobile navigation scrolls independently, retains its close button and restores focus');
        }
        const login = '#account-login-modal';
        // The homepage lazily loads some themes' interaction assets.
        await open(login, () => activate(login, '[data-account-login]'));
        await stress(login);
        await dismiss(login);
        await page.waitForFunction(() => !document.documentElement.classList.contains('np-dialog-open'));
        if (await visible('[data-account-login]').count()) assert.ok(await page.evaluate(() => document.activeElement?.matches('[data-account-login]')), 'login restores the clicked launcher');
        await open(login, () => activate(login, '[data-account-login]'));
        assert.equal(await page.locator(`${login} .np-dialog-body`).evaluate(el => el.scrollTop), 0, 'reopen starts at top');
        await page.locator(`${login} [data-account-register]`).first().click();
        await page.locator('#account-register-modal [data-access-heading]').waitFor();
        await page.waitForFunction(() => !!document.querySelector('#account-register-modal > section > .np-dialog-header'));
        await stress('#account-register-modal');
        await backdrop('#account-register-modal');
        await page.waitForFunction(() => !document.documentElement.classList.contains('np-dialog-open'));
        check('loaded registration retains fixed controls and releases the page');

        for (const [selector, trigger, scroller] of [
          ['#notification-drawer', '[data-drawer-open="notification-drawer"]', '[data-notification-list]'],
          ['#message-drawer', '[data-drawer-open="message-drawer"]', '[data-conversation-list]'],
          ['#saved-drawer', '[data-saved-open]', '[data-saved-list]'],
        ]) {
          await open(selector, () => activate(selector, trigger));
          await stress(selector, scroller);
          await page.keyboard.press('Escape'); await closed(selector);
        }
        await open('#notification-drawer', () => activate('#notification-drawer', '[data-drawer-open="notification-drawer"]'));
        await open('#interaction-confirm', () => page.evaluate(() => window.Chunnel.setOverlay(document.getElementById('interaction-confirm'), true)));
        await stress('#interaction-confirm'); await dismiss('#interaction-confirm');
        assert.ok(await page.locator('#notification-drawer').evaluate(el => el.open), 'underlying drawer stays open');
        assert.ok(await page.evaluate(() => document.documentElement.classList.contains('np-dialog-open')), 'nested close preserves lock');
        await dismiss('#notification-drawer');
        check('nested confirmation preserves underlying drawer and page lock');

        if (await visible('[data-cookie-open]').count()) {
          await open('[data-cookie-dialog]', () => visible('[data-cookie-open]').click());
          await stress('[data-cookie-dialog]'); await backdrop('[data-cookie-dialog]');
        }
        if (await page.locator('#site-search').count()) {
          await open('#site-search', () => visible('[data-search-open]').click());
          await stress('#site-search'); await dismiss('#site-search');
        }
        if (await visible('[data-modal-open="quick-actions"]').count()) {
          await open('#quick-actions', () => visible('[data-modal-open="quick-actions"]').click());
          await stress('#quick-actions'); await dismiss('#quick-actions');
        }
        assert.equal((await context.request.get(fixture.base + '/__theme_site/login/reader')).status(), 204);
        await page.goto(fixture.base + '/account/', { waitUntil: 'networkidle' });
        // Layout checks use the rendered account forms without transferring funds.
        for (const selector of ['[data-collection-dialog]', '[data-wallet-confirm]', '[data-progression-dialog]']) {
          if (selector === '[data-wallet-confirm]') await page.goto(fixture.base + '/account/?view=wallet', { waitUntil: 'networkidle' });
          if (selector === '[data-progression-dialog]') await page.goto(fixture.base + '/account/?view=progression', { waitUntil: 'networkidle' });
          await open(selector); await stress(selector); await dismiss(selector);
        }
        await page.goto(fixture.base + '/billing/', { waitUntil: 'networkidle' });
        for (const selector of ['[data-billing-confirm]', '[data-billing-order-dialog]']) {
          await open(selector); await stress(selector); await backdrop(selector);
        }
        await page.goto(fixture.base + fixture.pages.find(item => item.key === 'article').path, { waitUntil: 'networkidle' });
        if (await page.locator('[data-tip-dialog]').count()) {
          await open('[data-tip-dialog]', () => visible('[data-tip-open]').click());
          await stress('[data-tip-dialog]'); await dismiss('[data-tip-dialog]');
        }
        assert.deepEqual(errors, [], 'no runtime errors'); assert.deepEqual(failedAssets, [], 'all styles and scripts load');
        console.log(`${fixture.theme} ${engine} ${width}x${height} ${color}: public dialogs passed`);
      } catch (error) {
        await page.screenshot({ path: resolve(directory, `${engine}-${width}-failure.png`) });
        await writeFile(resolve(directory, `${engine}-${width}-failure.json`), JSON.stringify({ message: error.message, errors, failedAssets }, null, 2));
        throw error;
      } finally { await context.close(); }
    }
  } finally { await browser.close(); }
}
await writeFile(resolve(directory, `dialogs-${process.argv[3] || 'all'}-summary.json`), JSON.stringify(evidence, null, 2));
console.log(`${evidence.length} public dialog checks passed`);
