// Compare rendered shell and dialog styles against an explicit saved CSS baseline.
// The fixture serves real Go templates; every browser mutation is intercepted.
import assert from 'node:assert/strict';
import { readFile, writeFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { chromium, firefox, webkit } from 'playwright';
import { homeCSSCandidate } from './home_css_candidate.mjs';

const directory = resolve(process.argv[2]);
const candidates = await homeCSSCandidate(directory);
const fixture = JSON.parse(await readFile(resolve(directory, 'fixture.json'), 'utf8'));
const before = resolve(process.argv[3]);
const engines = { chromium, firefox, webkit }, selected = process.argv[4] ? [process.argv[4]] : Object.keys(engines);
const originals = new Map();
for (const file of ['chunnel-home.css', 'chunnel-home-glass.css', 'chunnel-home-overlays.css', 'chunnel-home-overlays-glass.css']) {
  originals.set(file, await readFile(resolve(before, 'themes/chunnel/assets/css', file)));
}
const evidence = [];
const expectZeroTransitions = process.env.NEWPRESS_EXPECT_ZERO_TRANSITIONS === '1';
// Permit only the deliberate 0.01 ms -> zero duration change. All other
// computed properties, node state and rectangles retain exact comparison.
const expectedMotionChange = (before, after, changes, path = '') => {
  if (!before || typeof before !== 'object') return;
  for (const key of Object.keys(before)) {
    if (key === 'transitionDuration' && ['1e-05s', '0.00001s'].includes(before[key]) && after?.[key] === '0s') {
      changes.push({ path: path + '.' + key, before: before[key], after: '0s' });
      before[key] = '0s';
    } else expectedMotionChange(before[key], after?.[key], changes, path + '.' + key);
  }
};
for (const name of selected) {
  const browser = await engines[name].launch({ headless: true });
  const snapshots = [], errors = [], writes = [], readReceipts = [], differences = [];
  const context = await browser.newContext({ reducedMotion: 'reduce' });
  await context.addInitScript(() => { localStorage.removeItem('newpress_cookie_consent_v1'); });
  const page = await context.newPage(); page.setDefaultTimeout(12000);
  page.on('pageerror', error => errors.push(error.message));
  let baseline = true, overlayRequests = 0;
  await context.route('**/*', async route => {
    const request = route.request(), url = new URL(request.url()), file = url.pathname.split('/').pop();
    if (url.origin !== fixture.url) return route.abort('blockedbyclient');
    if (request.method() === 'POST' && /^\/api\/v1\/social\/messages\/\d+\/read$/.test(url.pathname)) {
      readReceipts.push(url.pathname);
      return route.fulfill({ contentType: 'application/json', body: '{"ok":true}' });
    }
    if (!['GET', 'HEAD'].includes(request.method())) {
      writes.push({ method: request.method(), path: url.pathname });
      return route.fulfill({ status: 409, contentType: 'application/json', body: '{"error":"intercepted"}' });
    }
    if (baseline && request.isNavigationRequest() && url.pathname === '/') {
      const response = await route.fetch();
      const body = await response.text();
      const home = /href="([^"]+\/css\/chunnel-home(?:-glass)?(?:-reading)?(?:-consent)?\.css[^\"]*)"/.exec(body);
      assert.ok(home, 'Homepage baseline stylesheet must be present');
      // The saved main sheet predates appearance bundling. Restore the actual
      // old link position after the administrator palette for a fair baseline.
      const name = /chunnel-home(?:-glass)?(?:-reading)?(?:-consent)?\.css/;
      const appearance = home[1].replace(name, 'chunnel-color-mode.css');
      let restored = body.replace('</head>', '<link rel="stylesheet" href="' + appearance + '"></head>');
      if (home[1].includes('-consent.css')) restored = restored.replace(/<link rel="stylesheet" href="[^"]*\/theme-settings\.css[^"]*">/, '<link rel="stylesheet" href="' + home[1].replace(name, 'cookie-consent.css') + '">$&');
      return route.fulfill({ response, body: restored });
    }
    if (/^chunnel-home-overlays/.test(file)) overlayRequests++;
    if (url.pathname === '/api/v1/posts' && url.searchParams.get('q') === '样式对照') return route.fulfill({
      contentType: 'application/json', body: JSON.stringify({ items: [{ slug: 'style-comparison', title: '样式对照：长标题与搜索结果排版', author_name: '测试作者', category: '界面' }], total: 1 }),
    });
    if (baseline && (/^chunnel-home-search.*\.css$/.test(file) || file === 'cookie-dialog.css')) return route.fulfill({ contentType: 'text/css', body: '' });
    if (baseline && /^chunnel-home(?:-glass)?(?:-reading)?(?:-consent)?\.css$/.test(file)) return route.fulfill({ contentType: 'text/css', body: originals.get(file.includes('-glass') ? 'chunnel-home-glass.css' : 'chunnel-home.css') });
    if (baseline && originals.has(file)) return route.fulfill({ contentType: 'text/css', body: originals.get(file) });
    if (!baseline && candidates.has(file)) return route.fulfill({ contentType: 'text/css', body: candidates.get(file) });
    return route.fallback();
  });
  const collect = selector => page.locator(selector).evaluate(root => {
    // A disabled control's almost-zero reduced-motion transition can remain
    // suspended outside its scroller. Compare its settled state consistently.
    for (const animation of root.getAnimations({ subtree: true })) {
      if (Number.isFinite(animation.effect?.getComputedTiming().endTime)) animation.finish();
    }
    document.documentElement.style.setProperty('--newpress-audit-style-flush', String(performance.now()));
    const properties = ['display', 'position', 'color', 'backgroundColor', 'backgroundImage', 'fontFamily', 'fontSize', 'fontWeight', 'lineHeight', 'letterSpacing',
      'borderTopColor', 'borderTopWidth', 'borderTopStyle', 'borderTopLeftRadius', 'borderBottomRightRadius', 'boxShadow', 'backdropFilter',
      // Spacing is compared through rendered rectangles below. Chromium can
      // serialize the same centered auto margin as either 0px or its used value.
      'paddingTop', 'paddingRight', 'paddingBottom', 'paddingLeft',
      'gap', 'gridTemplateColumns', 'gridTemplateRows', 'flexDirection', 'flexWrap', 'alignItems', 'justifyContent', 'overflowX', 'overflowY', 'opacity', 'zIndex',
      'transform', 'transformOrigin', 'transitionProperty', 'transitionTimingFunction', 'transitionDuration',
      'animationName', 'animationTimingFunction', 'animationIterationCount', 'animationDuration'];
    return [root, ...root.querySelectorAll('*')].filter(node => node.getClientRects().length && getComputedStyle(node).visibility !== 'hidden').map(node => {
      // Force layout before requesting used values such as auto margins.
      const rect = node.getBoundingClientRect(), css = getComputedStyle(node);
      return { tag: node.tagName, class: node.getAttribute('class') || '', role: node.getAttribute('role') || '',
        disabled: node.matches(':disabled'),
        rect: { x: Math.round(rect.x * 10) / 10, y: Math.round(rect.y * 10) / 10, width: Math.round(rect.width * 10) / 10, height: Math.round(rect.height * 10) / 10 },
        properties: Object.fromEntries(properties.map(key => [key, css[key]])) };
    });
  });
  const launchHeader = async selector => {
    const control = page.locator(`header ${selector}`).filter({ visible: true }).first();
    if (!await control.count()) await page.locator('header [data-nav-toggle]').click();
    await control.click();
  };
  try {
    assert.equal((await context.request.post(fixture.url + '/fixture/reload')).status(), 204);
    await page.goto(fixture.url + '/', { waitUntil: 'networkidle' });
    for (const style of ['classic', 'liquid-glass']) {
      assert.equal((await context.request.post(fixture.url + '/fixture/style/' + style)).status(), 204);
      for (const width of [1280, 390]) for (const color of ['light', 'dark']) {
        const pair = [];
        for (baseline of [true, false]) {
          await context.clearCookies();
          await page.setViewportSize({ width, height: 900 });
          // A dialog's close button can leave the pointer above a hero image
          // in the next document. Compare the same neutral hover state.
          await page.mouse.move(0, 0);
          // Compare each palette from its first paint. Interactive switching is
          // covered separately; inherited-color transitions are not a CSS diff.
          await page.evaluate(color => localStorage.setItem('newpress.colorMode', color), color);
          const beforeRequests = overlayRequests;
          assert.equal((await page.goto(fixture.url + '/')).status(), 200);
          await page.waitForLoadState('networkidle');
          assert.equal(await page.evaluate(() => window.ChunnelColorMode.theme), color);
          await page.waitForFunction(() => {
            const brand = document.querySelector('.brand-type b'), icon = document.querySelector('[data-search-box] button svg');
            return brand && icon && getComputedStyle(brand).color === getComputedStyle(document.body).color && getComputedStyle(icon).color === getComputedStyle(icon.parentElement).color;
          });
          const cookieBanner = await collect('[data-cookie-consent]');
          const consent = page.locator('[data-cookie-reject]').first();
          if (await consent.isVisible()) await consent.click();
          // Removing the banner can expose a carousel beneath the pointer or
          // leave focus on its next control in WebKit. Compare a neutral page.
          await page.mouse.move(0, 0);
          await page.evaluate(() => { if (document.activeElement instanceof HTMLElement) document.activeElement.blur(); });
          await page.evaluate(() => document.fonts.ready);
          await page.evaluate(() => scrollTo(0, 0));
          // Initial rendering and a screenshot may straddle the carousel's
          // 2.6-second auto-hide timer. Compare the same idle controls state.
          await page.waitForFunction(() => [...document.querySelectorAll('[data-home-carousel]')].every(root =>
            root.dataset.autohideControls === 'false' || root.querySelectorAll('[data-carousel-slide]').length < 2 || root.dataset.controlsHidden === 'true'));
          await page.waitForTimeout(180);
          assert.equal(overlayRequests, beforeRequests, 'No dialog stylesheet before explicit activation');
          await page.screenshot({ fullPage: true });
          const record = { shell: await collect('.site-header'), content: await collect('main'), navigation: await collect('.mobile-bottom-nav'), cookieBanner, dialogs: {} };
          await page.locator('footer [data-cookie-open]').click();
          await page.locator('[data-cookie-dialog][open]').waitFor();
          await page.waitForLoadState('networkidle'); await page.waitForTimeout(180);
          record.dialogs.cookie = await collect('[data-cookie-dialog]');
          assert.equal(await page.evaluate(() => !!window.ChunnelHomeFeaturesReady), false, 'Cookie settings do not load community interactions');
          await page.keyboard.press('Escape'); await page.locator('[data-cookie-dialog][open]').waitFor({ state: 'hidden' });
          await page.evaluate(() => scrollTo(0, 0)); await page.waitForTimeout(180);
          await page.keyboard.press('/');
          await page.locator('[data-search-input]').fill('样式对照');
          await page.locator('.search-preview-result').waitFor();
          record.search = await collect('.search-preview:not([data-home-search-status])');
          await page.keyboard.press('Escape');
          await page.locator('[data-search-input]').blur();
          await launchHeader('[data-account-login]');
          await page.locator('#account-login-modal[open]').waitFor();
          await page.waitForLoadState('networkidle'); await page.evaluate(() => document.fonts.ready);
          await page.waitForTimeout(180);
          record.dialogs.login = await collect('#account-login-modal');
          await page.locator('#account-login-modal [data-modal-close]').filter({ visible: true }).last().click();
          await page.locator('#account-login-modal[open]').waitFor({ state: 'hidden' });
          await launchHeader('[data-saved-open]');
          await page.locator('#saved-drawer[open]').waitFor();
          await page.waitForTimeout(180);
          record.dialogs.saved = await collect('#saved-drawer');
          if (!baseline && color === 'dark') await page.screenshot({ path: resolve(directory, `overlay-${name}-${style}-${width}.png`) });
          await page.keyboard.press('Escape'); await page.locator('#saved-drawer[open]').waitFor({ state: 'hidden' });
          // Use the same delegated launch contract as the mobile shortcut.
          await page.evaluate(() => {
            const button = document.createElement('button'); button.type = 'button'; button.dataset.modalOpen = 'quick-actions';
            button.id = 'overlay-quick-probe'; button.textContent = '快捷操作'; document.body.append(button);
          });
          await page.locator('#overlay-quick-probe').click(); await page.locator('#quick-actions[open]').waitFor();
          await page.waitForTimeout(180); record.dialogs.quick = await collect('#quick-actions');
          await page.keyboard.press('Escape'); await page.locator('#quick-actions[open]').waitFor({ state: 'hidden' });
          await page.waitForLoadState('networkidle');
          await context.request.get(fixture.login);
          await page.evaluate(() => { const channel = new BroadcastChannel('chunnel.social'); channel.postMessage({ type: 'session' }); channel.close(); });
          await page.waitForFunction(() => document.querySelector('[data-account-menu]')?.hidden === false);
          await page.waitForLoadState('networkidle');
          await launchHeader('[data-drawer-open="notification-drawer"]');
          await page.locator('[data-notification-list] .notification-item').first().waitFor();
          await page.waitForLoadState('networkidle'); await page.waitForTimeout(180);
          record.dialogs.notifications = await collect('#notification-drawer');
          await page.keyboard.press('Escape'); await page.locator('#notification-drawer[open]').waitFor({ state: 'hidden' });
          await launchHeader('[data-drawer-open="message-drawer"]');
          await page.locator(`[data-conversation-list] [data-peer-id="${fixture.peer_id}"]`).click();
          await page.locator('[data-message-log] [data-message-id]').first().waitFor();
          await page.waitForLoadState('networkidle'); await page.waitForTimeout(180);
          await page.waitForFunction(() => document.querySelector('[data-message-history]')?.disabled === false);
          record.dialogs.messages = await collect('#message-drawer');
          await page.locator('#message-drawer .emoji-trigger').click();
          await page.locator('[data-emoji-popover]:not([hidden])').waitFor();
          await page.waitForLoadState('networkidle'); await page.waitForTimeout(180);
          record.dialogs.emoji = await collect('[data-emoji-popover]');
          await page.locator('[data-emoji-popover] .emoji-popover-head > button').click();
          await page.keyboard.press('Escape'); await page.locator('#message-drawer[open]').waitFor({ state: 'hidden' });
          // Closing a feature may refresh account state. Let that read settle
          // before the next document navigation, including WebKit's cancellation.
          await page.waitForLoadState('networkidle');
          assert.equal(overlayRequests, beforeRequests + 1, 'Dialog flows reuse one stylesheet request');
          pair.push(record);
        }
        const scenario = { browser: name, style, width, color };
        const motionChanges = [], expected = structuredClone(pair[0]);
        if (expectZeroTransitions) expectedMotionChange(expected, pair[1], motionChanges);
        if (style === 'liquid-glass' && process.env.NEWPRESS_EXPECT_OPAQUE_SEARCH === '1') {
          // The footer already used opaque theme paper. Only the root gains that
          // same material; preserve the comparison of every descendant and box.
          const properties = expected.search[0].properties;
          const footer = expected.search.find(node => node.class === 'search-preview-footer');
          assert.ok(footer);
          properties.backgroundColor = footer.properties.backgroundColor;
          if (properties.backdropFilter) properties.backdropFilter = properties.backdropFilter.replace('blur(24px)', 'blur(0px)');
        }
        try { assert.deepEqual(pair[1], expected); }
        catch (error) { differences.push({ ...scenario, before: pair[0], after: pair[1] }); throw error; }
        snapshots.push({ ...scenario, result: pair[1], motionChanges }); evidence.push({ ...scenario, expectedTransitionChanges: motionChanges.length });
        console.log(`${name}: ${style} ${width} ${color}: shell, search and dialogs match saved CSS; ${motionChanges.length} expected transition durations changed to zero.`);
      }
    }
    assert.deepEqual(errors, []); assert.deepEqual(writes, []);
  } catch (error) {
    await page.screenshot({ path: resolve(directory, `overlay-${name}-failure.png`) }).catch(() => {});
    throw error;
  } finally {
    await writeFile(resolve(directory, `overlay-${name}-styles.json`), JSON.stringify({ evidence: evidence.filter(item => item.browser === name), snapshots, differences, errors, writes, interceptedReadReceipts: readReceipts }, null, 2) + '\n');
    await context.close(); await browser.close();
  }
}
await writeFile(resolve(directory, 'overlay-styles-acceptance.json'), JSON.stringify({ evidence }, null, 2) + '\n');
