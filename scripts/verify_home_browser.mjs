// Opt-in QA against TestFeatureControlsBrowserFixture with NEWPRESS_HOME_BROWSER=1.
// Real templates, session and progression responses; mutations are intercepted.
import assert from 'node:assert/strict';
import { mkdir, readFile, writeFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { chromium, firefox, webkit } from 'playwright';
import { compileFrontendEntry, compileHomeEntry } from './frontend_entries.mjs';

const directory = resolve(process.argv[2]);
const fixture = JSON.parse(await readFile(resolve(directory, 'fixture.json'), 'utf8'));
assert.equal(fixture.home, true, 'enable the homepage fixture');
const engines = { chromium, firefox, webkit };
const selected = process.argv[3] && process.argv[3] !== 'all' ? [process.argv[3]] : Object.keys(engines);
const variant = process.argv[4] === 'typescript' ? 'typescript' : 'generated';
const tsAssets = new Map(), evidence = [];
if (variant === 'typescript') {
  const code = async name => (await compileFrontendEntry(name, { minify: false })).code;
  for (const consent of [false, true]) for (const glass of [false, true]) {
    const home = await compileHomeEntry(glass, consent);
    tsAssets.set(home.filename, home.code);
  }
  tsAssets.set('chunnel-mobile-nav.js', await code('mobile-nav'));
  tsAssets.set('chunnel-cookie-settings.js', await code('home-cookie-settings'));
  for (const name of ['home-session', 'home-account', 'home-preferences', 'home-feed', 'home-blocks', 'home-carousel', 'home-background', 'home-search', 'home-features']) tsAssets.set(`chunnel-${name}.js`, await code(name));
}

for (const name of selected) {
  const browser = await engines[name].launch();
  const context = await browser.newContext({ viewport: { width: 1280, height: 900 }, reducedMotion: 'reduce' });
  const page = await context.newPage(), errors = [], errorContext = [], writes = [], scripts = [], reads = [], layouts = [];
  const pendingReads = new Set(), feedReads = [];
  page.setDefaultTimeout(12000);
  let featureMode = 'normal', overlayMode = 'normal', feedScriptMode = 'normal', feedMode = 'normal', badgeMode = 'normal';
  let mobileNavMode = 'normal', mobileNavAttempts = 0;
  let slowResource = false, deferSession = true, sessionMode = 'normal', unreadMode = 'normal';
  let releaseUnread, releaseFeedScript;
  let releaseFeature, releaseOverlay, releaseFeed, releaseResource, releaseSession, heldFeedURL, feedMarker = '', memberOverride, identityOverride;
  const fulfillAsset = route => {
    const source = tsAssets.get(new URL(route.request().url()).pathname.split('/').pop());
    return source ? route.fulfill({ contentType: 'application/javascript', body: source }) : route.continue();
  };
  page.on('pageerror', error => {
    errors.push(error.message);
    errorContext.push({ message: error.message, url: page.url(), after: evidence.at(-1)?.check, stack: error.stack });
  });
  page.on('request', request => {
    const url = new URL(request.url());
    if (request.resourceType() === 'script') scripts.push(url.pathname);
    if (url.pathname.startsWith('/api/v1/social/')) { reads.push(url.pathname); pendingReads.add(request); }
  });
  page.on('requestfinished', request => pendingReads.delete(request));
  page.on('requestfailed', request => pendingReads.delete(request));
  await page.route('**/*', async route => {
    const request = route.request(), url = new URL(request.url());
    if (url.pathname.endsWith('/chunnel-mobile-nav.js')) {
      mobileNavAttempts++;
      if (mobileNavMode === 'fail') return route.fulfill({ status: 503, body: '' });
    }
    if (!['GET', 'HEAD'].includes(request.method())) {
      writes.push({ method: request.method(), path: url.pathname });
      return route.fulfill({ status: 409, contentType: 'application/json', body: '{"error":"browser QA does not persist actions"}' });
    }
    if (url.pathname === '/fixture/home-loading.svg') {
      releaseResource = () => route.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="1" height="1"/>' });
      return;
    }
    if (url.pathname === '/' && request.isNavigationRequest() && slowResource) {
      const response = await route.fetch();
      let body = (await response.text()).replace('</body>', '<img src="/fixture/home-loading.svg" alt="" width="1" height="1" hidden></body>');
      if (!deferSession) body = body.replace('data-home-defer-session="true"', 'data-home-defer-session="false"');
      return route.fulfill({ response, body });
    }
    if (/chunnel-home-(session|account)\.js$/.test(url.pathname) && sessionMode === 'hold') {
      releaseSession = () => fulfillAsset(route); return;
    }
    if (url.pathname.endsWith('/chunnel-home-features.js')) {
      if (featureMode === 'fail') return route.abort('failed');
      if (featureMode === 'hold') { releaseFeature = () => fulfillAsset(route); return; }
    }
    if (/chunnel-home-overlays(?:-glass)?\.css$/.test(url.pathname) && overlayMode === 'hold') {
      releaseOverlay = () => route.continue(); return;
    }
    if (url.pathname.endsWith('/chunnel-home-feed.js')) {
      if (feedScriptMode === 'fail') return route.abort('failed');
      if (feedScriptMode === 'hold') { releaseFeedScript = () => fulfillAsset(route); return; }
      if (feedScriptMode === 'defer-load') {
        const source = tsAssets.get('chunnel-home-feed.js') || await (await route.fetch()).text();
        return route.fulfill({ contentType: 'application/javascript', body: 'window.__finishFeedDownload=document.currentScript.onload;document.currentScript.onload=null;' + source });
      }
    }
    if (url.pathname.endsWith('/chunnel-article-badges.css') && badgeMode === 'fail') return route.abort('failed');
    if (url.pathname === '/api/v1/social/progression/home' && memberOverride !== undefined) return route.fulfill({ contentType: 'application/json', body: JSON.stringify(memberOverride) });
    if (url.pathname === '/api/v1/social/notice-center/unread') {
      if (unreadMode === 'hold') { releaseUnread = () => route.fulfill({ contentType: 'application/json', body: JSON.stringify({ user_id: String(fixture.owner_id), messages: 3, notices: 4 }) }); return; }
      if (unreadMode === 'fail') return route.fulfill({ status: 503, contentType: 'application/json', body: '{}' });
    }
    if (url.pathname === '/api/v1/social/session' && identityOverride !== undefined) return route.fulfill({ contentType: 'application/json', body: JSON.stringify(identityOverride) });
    if (url.pathname === '/' && !request.isNavigationRequest() && request.headers().accept === 'text/html') {
      feedReads.push(url.href);
      if (feedMode === 'fail') return route.fulfill({ status: 503, contentType: 'text/html', body: 'unavailable' });
      const response = await route.fetch();
      let body = await response.text();
      const marker = feedMarker;
      if (marker) body = body.replace(/(id="latest"[^>]*>)/, match => match + `<span data-feed-result>${marker}</span>`);
      if (feedMode === 'badge') {
        const entry = await page.locator('[data-home-entry]').getAttribute('src');
        const href = new URL('../css/chunnel-article-badges.css', new URL(entry, fixture.url));
        body = body.replace('</head>', `<link rel="stylesheet" data-article-badge-styles href="${href.href}"></head>`)
          .replace(/(id="latest"[^>]*>)/, match => match + '<span class="np-article-badge">验收角标</span>');
      }
      const deliver = () => route.fulfill({ response, body });
      if (feedMode === 'hold') { heldFeedURL = url.href; releaseFeed = deliver; return; }
      return deliver();
    }
    return fulfillAsset(route);
  });
  const check = label => { evidence.push({ browser: name, variant, check: label }); console.log(`${name} ${variant}: ${label}`); };
  const visit = async () => {
    // A restored account can finish a dependent read after its label paints.
    // Complete that read before deliberately replacing this test document.
    await page.waitForLoadState('networkidle');
    const response = await page.goto(fixture.url + '/'); assert.equal(response.status(), 200);
    await page.waitForLoadState('networkidle');
  };
  const until = async predicate => {
    const deadline = Date.now() + 12000;
    while (!predicate()) { if (Date.now() > deadline) throw new Error('Expected route was not requested'); await new Promise(resolve => setTimeout(resolve, 30)); }
  };
  const login = () => page.locator('header [data-account-login]').filter({ visible: true }).first();
  const sortLink = value => page.locator(`#latest .home-sort-links a[href*="sort=${value}"]`).first();
  const singleStartup = async member => {
    for (const startup of ['load', 'immediate', 'fallback']) {
      await page.waitForLoadState('networkidle');
      // networkidle may already describe the original anonymous navigation.
      // Finish cross-tab account work before attributing a new document's reads.
      if (member) await page.waitForFunction(() => document.querySelector('[data-home-xp]')?.textContent.includes('经验'));
      await until(() => pendingReads.size === 0);
      slowResource = true; deferSession = startup !== 'immediate'; releaseResource = undefined;
      const readsBefore = reads.length, scriptsBefore = scripts.length;
      // Retain a rejected pending wait without masking the primary assertion
      // if this scenario closes before the session request is admitted.
      const identityResponse = page.waitForResponse(response => new URL(response.url()).pathname === '/api/v1/social/session').catch(error => error);
      const identityFinished = async () => {
        const response = await identityResponse;
        if (response instanceof Error) throw response;
        await response.finished();
      };
      await page.goto(fixture.url + '/', { waitUntil: 'domcontentloaded' });
      await until(() => releaseResource);
      try {
        if (startup === 'load') {
          assert.equal(scripts.slice(scriptsBefore).some(path => /chunnel-home-(session|account|preferences)\.js$/.test(path)), false);
          assert.equal(reads.length, readsBefore);
        } else {
          await identityFinished();
          if (member) await page.waitForFunction(() => document.querySelector('[data-home-xp]')?.textContent.includes('经验'));
          await until(() => pendingReads.size === 0);
          // Finish response parsing and painting while the unrelated image still
          // holds window.load. A late load must not initiate another read.
          await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
          assert.notEqual(await page.evaluate(() => document.readyState), 'complete');
        }
      } finally { await releaseResource(); slowResource = false; }
      await identityFinished();
      await page.waitForLoadState('networkidle');
      await until(() => pendingReads.size === 0);
      const startupReads = reads.slice(readsBefore);
      assert.equal(startupReads.filter(path => path.endsWith('/session')).length, 1, `${startup}: only one initial identity read`);
      if (member) {
        assert.equal(startupReads.filter(path => path.endsWith('/notice-center/unread')).length, 1);
        assert.equal(startupReads.filter(path => path.endsWith('/progression/home')).length, 1);
      }
    }
    check(`${member ? 'Member' : 'Guest'} startup reads once whether load, immediate mode or the three-second fallback starts it; late load preserves the current state.`);
  };
  try {
    assert.equal((await context.request.post(fixture.url + '/fixture/reload')).status(), 204);
    assert.equal((await context.request.post(fixture.url + '/fixture/style/classic')).status(), 204);
    await visit();
    assert.equal(scripts.some(path => /chunnel-home-(?:features|session|account|preferences|member|search|feed)\.js$/.test(path)), false);
    assert.equal(await page.evaluate(() => typeof window.ChunnelScroll), 'undefined', 'Reading uses native restoration before a transactional interaction.');
    const sessionReads = reads.filter(path => path.endsWith('/session')).length;
    assert.equal(sessionReads, 1, 'initial identity is read once');
    assert.equal(await page.locator('[data-home-guest]').first().isVisible(), true);
    await page.locator('[data-cookie-reject]').first().click();
    await page.locator('#latest').scrollIntoViewIfNeeded();
    await page.waitForLoadState('networkidle');
    assert.equal(scripts.some(path => path.endsWith('/newpress-dialogs-runtime.js')), false, 'Rejecting Cookie choices does not use a dialog and must not fetch its runtime');
    assert.deepEqual(await page.evaluate(() => performance.getEntriesByType('resource').map(entry => new URL(entry.name).pathname).filter(path => /\/newpress-feedback\.(css|js)$/.test(path))), [], 'The first Cookie choice completes without downloading feedback presentation');
    const article = page.locator('#latest .home-feed article a[href^="/posts/"]').first();
    await article.scrollIntoViewIfNeeded();
    const nativeTop = await page.evaluate(() => scrollY);
    await Promise.all([page.waitForURL(url => url.pathname.startsWith('/posts/')), article.click()]);
    await page.waitForLoadState('networkidle');
    await page.goBack({ waitUntil: 'networkidle' });
    await page.waitForFunction(top => Math.abs(scrollY - top) < 2, nativeTop);
    assert.equal(await page.evaluate(() => history.scrollRestoration), 'auto');
    assert.equal(await page.evaluate(() => typeof window.ChunnelScroll), 'undefined');
    check('Native article navigation and browser Back restore the reading position before any transactional runtime loads.');
    await login().hover(); await page.mouse.wheel(0, 450); await page.mouse.wheel(0, -450);
    assert.equal(scripts.some(path => /chunnel-home-(?:features|session|account|preferences|search|feed)\.js$/.test(path)), false);
    assert.equal(await page.locator('[data-background-video]').getAttribute('src'), null);
    check('Anonymous reading and hover/scroll keep interactive bundles unloaded; reduced motion leaves the background video unloaded.');

    await singleStartup(false);

    featureMode = 'fail'; await login().click();
    await page.locator('.home-feature-status button').getByText('重试', { exact: true }).waitFor({ state: 'visible' });
    assert.equal(await page.locator('#account-login-modal').isVisible(), false);
    featureMode = 'normal'; await page.locator('.home-feature-status button').getByText('重试', { exact: true }).click();
    await page.locator('#account-login-modal').waitFor({ state: 'visible' });
    assert.equal(await page.locator('.home-feature-status').isVisible(), false);
    await page.locator('#account-login-modal button.modal-close').click();
    check('A failed enhancement offers an explicit retry and opens the intended login dialog once ready.');

    overlayMode = 'hold'; releaseOverlay = undefined; await visit();
    await login().click(); await until(() => releaseOverlay);
    await page.waitForFunction(() => window.ChunnelHomeFeaturesReady === true);
    assert.equal(await page.locator('#account-login-modal').isVisible(), false);
    await page.keyboard.press('Escape'); await releaseOverlay(); overlayMode = 'normal';
    await page.waitForLoadState('networkidle');
    assert.equal(await page.locator('#account-login-modal').isVisible(), false);
    assert.equal(await login().evaluate(node => node === document.activeElement), true);
    await login().click(); await page.locator('#account-login-modal').waitFor({ state: 'visible' });
    const singleton = await page.evaluate(async () => {
      const entry = document.querySelector('script[src*="/chunnel-home-features.js"]');
      const owners = [window.Chunnel, window.ChunnelInteractions, window.NewPressClient, window.ChunnelEmoji];
      const stop = window.ChunnelHome.stop;
      let stops = 0;
      window.ChunnelHome.stop = () => { stops++; stop(); };
      try {
        await new Promise((resolve, reject) => {
          const duplicate = document.createElement('script'); duplicate.src = entry.src;
          duplicate.onload = resolve; duplicate.onerror = reject; document.head.append(duplicate);
        });
        return {stops, same: owners.every((owner, index) => owner && owner === [window.Chunnel, window.ChunnelInteractions, window.NewPressClient, window.ChunnelEmoji][index]),
          open: document.querySelector('#account-login-modal').open};
      } finally { window.ChunnelHome.stop = stop; }
    });
    assert.deepEqual(singleton, {stops:0, same:true, open:true});
    await page.locator('#account-login-modal button.modal-close').click();
    check('JavaScript completion waits for overlay CSS; Escape cancels late replay and restores the launcher.');

    featureMode = 'hold'; releaseFeature = undefined; await visit();
    await login().click(); await until(() => releaseFeature);
    await page.locator('header [data-saved-open]').filter({ visible: true }).first().click();
    featureMode = 'normal'; await releaseFeature();
    await page.locator('#saved-drawer').waitFor({ state: 'visible' });
    assert.equal(await page.locator('#account-login-modal').isVisible(), false);
    await page.keyboard.press('Escape');
    check('Multiple controls share one pending bundle and replay only the latest explicit action.');

    const favorite = page.locator('#latest [data-favorite]').filter({ visible: true }).first();
    await favorite.click();
    await page.waitForFunction(() => JSON.parse(localStorage.getItem('chunnel.preferences'))?.saved.length === 1);
    const saved = await page.evaluate(() => JSON.parse(localStorage.getItem('chunnel.preferences')).saved[0]);
    assert.equal(await favorite.getAttribute('aria-pressed'), 'true');
    await page.locator('header [data-saved-open]').filter({ visible: true }).first().click();
    await page.locator('#saved-drawer').waitFor({ state: 'visible' });
    const savedRows = page.locator('#saved-drawer .saved-item');
    assert.equal(await savedRows.count(), 1);
    assert.equal(await savedRows.locator('a').getAttribute('href'), saved.url);
    await page.locator('[data-saved-query]').fill('没有匹配的验收关键词');
    await page.waitForFunction(() => document.querySelectorAll('#saved-drawer .saved-item').length === 0);
    await page.locator('[data-saved-query]').fill(saved.title);
    await savedRows.first().waitFor();
    await savedRows.locator('button').click();
    assert.equal(await savedRows.count(), 0);
    assert.equal(await favorite.getAttribute('aria-pressed'), 'false');
    await page.locator('[data-saved-restore]').click();
    assert.equal(await savedRows.count(), 1);
    assert.equal(await favorite.getAttribute('aria-pressed'), 'true');
    assert.equal(await page.locator('[data-saved-query]').evaluate(node => node === document.activeElement), true);
    await page.locator('#saved-drawer header [data-drawer-close]').click();
    await page.locator('#saved-drawer').waitFor({ state: 'hidden' });
    await favorite.click();
    await page.waitForFunction(() => JSON.parse(localStorage.getItem('chunnel.preferences'))?.saved.length === 0);
    check('Homepage guest bookmarks support filtering, removal and undo, keeping the card state and keyboard focus in sync.');

    await page.evaluate(() => {
      const retired = document.querySelector('#latest .home-feed article');
      if (!retired) throw new Error('Fixture needs a bookmark card');
      const counter = { mutations: 0 };
      const observer = new MutationObserver(records => { counter.mutations += records.length; });
      observer.observe(retired, { subtree: true, attributes: true, childList: true, characterData: true });
      window.__retiredBookmark = { retired, observer, counter };
    });
    const stalePaints = [];
    for (let attempt = 0; attempt < 4; attempt++) {
      const sort = page.locator('#latest .home-sort-links a:not([aria-current])').first();
      const destination = await sort.evaluate(node => node.href);
      await sort.click();
      await page.waitForFunction(href => location.href === href && !document.querySelector('#latest').hasAttribute('aria-busy'), destination);
      stalePaints.push(await page.evaluate(() => {
        const { retired, observer, counter } = window.__retiredBookmark;
        const mutations = counter.mutations + observer.takeRecords().length;
        counter.mutations = 0;
        return { detached: !retired.isConnected, mutations };
      }));
    }
    const afterRefresh = page.locator('#latest [data-favorite]').filter({ visible: true }).first();
    await afterRefresh.click();
    await page.waitForFunction(() => JSON.parse(localStorage.getItem('chunnel.preferences'))?.saved.length === 1);
    assert.equal(await afterRefresh.getAttribute('aria-pressed'), 'true');
    const finalStalePaints = await page.evaluate(() => {
      const { observer, counter } = window.__retiredBookmark;
      const mutations = counter.mutations + observer.takeRecords().length;
      observer.disconnect(); delete window.__retiredBookmark;
      return mutations;
    });
    await writeFile(resolve(directory, `bookmark-lifecycle-${name}-${variant}.json`), JSON.stringify({ stalePaints, finalStalePaints }, null, 2) + '\n');
    assert.ok(stalePaints.every(row => row.detached && row.mutations === 0), JSON.stringify(stalePaints));
    assert.equal(finalStalePaints, 0);
    await afterRefresh.click();
    await page.waitForFunction(() => JSON.parse(localStorage.getItem('chunnel.preferences'))?.saved.length === 0);
    check('Four real feed replacements stop painting retired bookmark cards; current cards still toggle correctly.');

    await visit(); feedScriptMode = 'defer-load';
    const originalView = page.locator('#latest .home-view-switch a[aria-current]').first();
    const expectedViewURL = new URL(await originalView.getAttribute('href'), fixture.url).href;
    await page.locator('#latest .home-view-switch a:not([aria-current])').first().click();
    await page.waitForFunction(() => window.ChunnelHomeFeedReady && window.__finishFeedDownload);
    await originalView.click();
    await page.waitForFunction(url => location.href === url && !document.querySelector('#latest').hasAttribute('aria-busy'), expectedViewURL);
    await page.evaluate(async () => { window.__finishFeedDownload(); await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))); });
    assert.equal(page.url(), expectedViewURL);
    assert.equal(await originalView.getAttribute('aria-current'), 'true');
    check('A new view choice after feed initialization supersedes the older click even when the script load callback is delayed.');
    await visit(); feedScriptMode = 'hold'; releaseFeedScript = undefined;
    const pendingView = page.locator('#latest .home-view-switch a:not([aria-current])').first();
    const beforePendingView = page.url();
    await pendingView.click(); await until(() => releaseFeedScript);
    assert.equal(await page.locator('#latest').getAttribute('aria-busy'), 'true');
    await page.evaluate(() => {
      dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true }));
      dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }));
    });
    assert.equal(await page.locator('#latest').getAttribute('aria-busy'), null);
    feedScriptMode = 'normal'; await releaseFeedScript();
    await page.waitForLoadState('networkidle');
    assert.equal(page.url(), beforePendingView);
    assert.equal(await page.locator('#latest').getAttribute('aria-busy'), null);
    check('Synthetic pagehide/pageshow during the first feed download clears busy state and a late runtime never replays the retired view switch.');

    await visit(); feedScriptMode = 'fail';
    assert.equal(await page.evaluate(() => typeof window.ChunnelScroll), 'undefined');
    const view = page.locator('#latest .home-view-switch a:not([aria-current])').first();
    const targetView = new URL(await view.getAttribute('href'), fixture.url).searchParams.get('view');
    const feedError = page.locator('[data-home-feed-error]');
    assert.equal(await feedError.count(), 1);
    assert.equal(await feedError.isVisible(), false);
    await view.click(); await page.getByText('列表切换暂时不可用，请再次点击重试。', { exact: true }).waitFor({ state: 'visible' });
    assert.equal(await feedError.isVisible(), true);
    assert.equal(await page.locator('#latest [data-navigation-error]').count(), 0, 'Script failure reuses server-rendered status markup.');
    feedScriptMode = 'hold'; releaseFeedScript = undefined;
    await view.scrollIntoViewIfNeeded();
    const beforeView = await page.evaluate(() => { window.__feedNode = document.querySelector('.home-feed article'); if (!window.__feedNode) throw new Error('Fixture needs published feed articles'); return scrollY; });
    await view.click(); await until(() => releaseFeedScript);
    assert.equal(await feedError.isVisible(), false, 'Retry clears the previous error while the script is pending.');
    feedScriptMode = 'normal'; await releaseFeedScript();
    await page.waitForFunction(value => new URL(location.href).searchParams.get('view') === value, targetView);
    assert.equal(await page.evaluate(() => window.__feedNode === document.querySelector('.home-feed article')), true);
    assert.ok(Math.abs((await page.evaluate(() => scrollY)) - beforeView) < 2);
    assert.equal(await page.locator('#latest').getAttribute('aria-busy'), null);
    assert.equal(await page.locator('#latest [data-navigation-error]').count(), 0, 'Successful retry clears the obsolete load error.');
    assert.equal(await feedError.isVisible(), false);
    check('Failed feed-module loading can retry; list/grid switches preserve article nodes, focus and viewport.');

    const sortURLs = await page.locator('#latest .home-sort-links a').evaluateAll(links => links.map(link => ({ href: link.href, sort: new URL(link.href).searchParams.get('sort') })));
    assert.ok(sortURLs.length >= 2);
    const firstSort = sortURLs.find(item => item.sort && !new URL(page.url()).searchParams.has('sort')) || sortURLs[0];
    const secondSort = sortURLs.find(item => item.sort !== firstSort.sort);
    feedMode = 'hold'; feedMarker = 'late'; releaseFeed = undefined;
    await sortLink(firstSort.sort).click(); await until(() => releaseFeed);
    feedMode = 'normal'; feedMarker = 'current'; await sortLink(secondSort.sort).click();
    await page.locator('[data-feed-result]').getByText('current', { exact: true }).waitFor({ state: 'visible' });
    await releaseFeed().catch(() => {}); await page.waitForLoadState('networkidle');
    assert.equal(await page.locator('[data-feed-result]').textContent(), 'current');
    assert.notEqual(page.url().replace(/#.*$/, ''), heldFeedURL.replace(/#.*$/, ''));
    check('A superseded HTML response cannot overwrite the current feed or its history URL.');

    const stableURL = page.url();
    feedMode = 'fail'; await sortLink(firstSort.sort).click();
    await page.getByText('内容加载失败，已保留当前列表，请再次点击重试。', { exact: true }).waitFor({ state: 'visible' });
    assert.equal(page.url(), stableURL); assert.equal(await page.locator('[data-feed-result]').textContent(), 'current');
    feedMode = 'badge'; feedMarker = 'badge'; badgeMode = 'fail'; await sortLink(firstSort.sort).click();
    await page.waitForFunction(() => !document.querySelector('#latest').hasAttribute('aria-busy'));
    assert.equal(await page.locator('[data-feed-result]').textContent(), 'current');
    assert.equal(page.url(), stableURL);
    badgeMode = 'normal'; await sortLink(firstSort.sort).click();
    await page.locator('[data-feed-result]').getByText('badge', { exact: true }).waitFor({ state: 'visible' });
    assert.equal(await page.locator('link[data-article-badge-styles]').count(), 1);
    assert.equal(await page.locator('.np-article-badge').first().isVisible(), true);
    feedMode = 'normal'; feedMarker = '';
    check('Failed HTML or badge CSS preserves the old list; retry installs badge styling before committing new content.');

    await page.addScriptTag({ url: await page.evaluate(() => new URL('chunnel-home-feed.js', document.querySelector('[data-home-entry]').src).href) });
    const beforeBackReads = feedReads.length;
    await page.goBack();
    await page.waitForFunction(value => new URL(location.href).searchParams.get('sort') === value && !document.querySelector('#latest').hasAttribute('aria-busy'), secondSort.sort);
    assert.equal(await page.locator('[data-feed-result]').count(), 0);
    assert.equal(feedReads.length - beforeBackReads, 1, 'A repeated feed script must not install another history listener');
    await page.goForward();
    await page.waitForFunction(value => new URL(location.href).searchParams.get('sort') === value && !document.querySelector('#latest').hasAttribute('aria-busy'), firstSort.sort);
    assert.equal(await page.evaluate(() => history.scrollRestoration), 'auto');
    check('Browser back/forward restores the matching feed once after a duplicate runtime and releases manual scroll restoration.');

    const displayedURL = page.url(), displayedTitle = await page.title();
    const displayedFeed = await page.locator('#latest .home-feed').textContent();
    feedMode = 'hold'; releaseFeed = undefined;
    await page.goBack(); await until(() => releaseFeed);
    feedMode = 'fail'; await sortLink(firstSort.sort).click();
    await page.getByText('内容加载失败，已保留当前列表，请再次点击重试。', { exact: true }).waitFor({ state: 'visible' });
    assert.equal(page.url(), displayedURL); assert.equal(await page.title(), displayedTitle);
    assert.equal(await page.locator('#latest .home-feed').textContent(), displayedFeed);
    await releaseFeed().catch(() => {}); await page.waitForLoadState('networkidle');
    assert.equal(page.url(), displayedURL);
    assert.equal(await page.locator('#latest .home-feed').textContent(), displayedFeed);
    assert.equal(await page.evaluate(() => history.scrollRestoration), 'auto');
    feedMode = 'normal'; await sortLink(secondSort.sort).click();
    await page.waitForFunction(value => new URL(location.href).searchParams.get('sort') === value && !document.querySelector('#latest').hasAttribute('aria-busy'), secondSort.sort);
    check('A failed click replacing a pending Back visit restores the displayed feed URL, ignores the late response and permits retry.');

    await page.locator('#latest .pagination a[href*="page=2"]').first().click();
    await page.waitForFunction(() => new URL(location.href).searchParams.get('page') === '2' && !document.querySelector('#latest').hasAttribute('aria-busy'));
    assert.ok(Math.abs(await page.locator('#latest').evaluate(node => node.getBoundingClientRect().top) - 96) < 3);
    assert.equal(await page.locator('#latest .home-feed article').count(), fixture.home_second_page_count ?? 3);
    check('Real paginated articles preserve filter/view parameters and place the new page below the fixed header.');

    await visit();
    const track = page.locator('[data-carousel-track]'); await track.scrollIntoViewIfNeeded(); await track.focus(); await track.press('ArrowRight');
    await page.waitForFunction(() => document.querySelectorAll('[data-carousel-dot]')[1]?.getAttribute('aria-current') === 'true');
    assert.equal(await track.evaluate(node => node === document.activeElement), true);
    assert.equal(await page.locator('[data-carousel-controls]').isVisible(), true);
    await track.press('ArrowLeft');
    await page.waitForFunction(() => document.querySelector('[data-carousel-dot]')?.getAttribute('aria-current') === 'true');
    check('The real carousel supports keyboard navigation, current-slide announcements and reduced-motion controls.');

    await visit();
    assert.equal(await page.evaluate(() => typeof window.ChunnelHomeSession), 'undefined');
    // A saved-item update from another tab must be paintable even if identity is slow.
    // The blank fixture response shares the origin without starting its own application.
    const peer = await context.newPage();
    await peer.route('**/fixture/preference-peer', route => route.fulfill({contentType:'text/html',body:'<!doctype html><title>Preferences</title>'}));
    let heldIdentity, sessionCount = 0, preferenceRequests = 0;
    const sessionPath = '**/api/v1/social/session';
    const hold = route => { sessionCount++; if (sessionCount === 1) heldIdentity = route; else return route.fallback(); };
    const observePreference = request => { if (new URL(request.url()).pathname.endsWith('/chunnel-home-preferences.js')) preferenceRequests++; };
    try {
      await peer.goto(fixture.url + '/fixture/preference-peer');
      const save = value => peer.evaluate(value => localStorage.setItem('chunnel.preferences', JSON.stringify(value)), value);
      await save({saved:[], following:[], likes:['post:1']});
      await page.route(sessionPath, hold); page.on('request', observePreference);
      await page.goto(fixture.url + '/', {waitUntil:'domcontentloaded'});
      await until(() => heldIdentity); assert.equal(preferenceRequests, 0);
      const favorite = page.locator('#latest [data-favorite]').first();
      const item = await favorite.evaluate(button => { const card=button.closest('article'); return {title:card.querySelector('h3').textContent, url:card.dataset.contentUrl}; });
      await save({saved:[item]});
      await page.waitForFunction(() => document.querySelector('#latest [data-favorite]').getAttribute('aria-pressed') === 'true');
      assert.equal(sessionCount,1); assert.equal(preferenceRequests,1);
      await save({saved:[]});
      await page.waitForFunction(() => document.querySelector('#latest [data-favorite]').getAttribute('aria-pressed') === 'false');
      await heldIdentity.fallback(); heldIdentity = undefined;
      await page.waitForLoadState('networkidle');
      assert.equal(sessionCount,1); assert.equal(preferenceRequests,1);
      await writeFile(resolve(directory, `local-storage-${name}-${variant}.json`), JSON.stringify({sessionCount,preferenceRequests,emptyStoreRequests:0,added:true,cleared:true},null,2)+'\n');
    } finally {
      if (heldIdentity) await heldIdentity.fallback().catch(() => {});
      page.off('request',observePreference); await page.unroute(sessionPath,hold);
      await peer.evaluate(() => localStorage.removeItem('chunnel.preferences')); await peer.close();
    }
    check('A likes-only store starts without preference code. Changes in a second tab paint and clear saved items without restarting a held identity read.');
    await context.request.get(fixture.login);
    // Another same-origin channel models login in a different tab. The current
    // page must update without navigation or loading features for anonymous reads.
    await page.evaluate(() => { const channel = new BroadcastChannel('chunnel.social'); channel.postMessage({ type: 'session' }); channel.close(); });
    await page.waitForFunction(() => document.querySelector('[data-home-member]')?.hidden === false);
    await page.waitForLoadState('networkidle');
    check('Cross-tab login activates the deferred account owner on the existing anonymous document.');
    await singleStartup(true);
    // This authenticated menu item goes to an existing account page. Inspect the
    // outgoing requests until that document starts, apart from the destination's JS.
    const bookmarkTrips = [];
    for (const style of ['classic', 'liquid-glass']) {
      assert.equal((await context.request.post(fixture.url + '/fixture/style/' + style)).status(), 204);
      await visit();
      await page.locator('[data-account-menu]:visible summary').click();
      const requested = [];
      const capture = request => {
        const url = new URL(request.url());
        if (request.isNavigationRequest() && url.pathname === '/account/') page.off('request', capture);
        else if (/\/chunnel-home-(?:features\.js|overlays(?:-glass)?\.css)$/.test(url.pathname)) requested.push(url.pathname);
      };
      page.on('request', capture);
      const entry = page.locator('[data-account-menu]').getByText('我的收藏', { exact:true });
      const link = await entry.getAttribute('href');
      const destination = page.waitForResponse(r => r.request().isNavigationRequest() && new URL(r.url()).pathname === '/account/');
      await entry.focus(); await entry.press('Enter');
      const response = await destination; assert.equal(response.status(), 200);
      await page.waitForURL(url => url.pathname === '/account/' && url.searchParams.get('view') === 'bookmark');
      assert.equal(await page.locator('[data-library-tab="bookmark"]').getAttribute('aria-pressed'), 'true');
      bookmarkTrips.push({style, entry: link, destination: new URL(response.url()).pathname + new URL(response.url()).search, requested});
      await writeFile(resolve(directory, `bookmark-${name}-${variant}.json`), JSON.stringify(bookmarkTrips, null, 2) + '\n');
      assert.deepEqual(requested, [], 'An authenticated bookmark link must not download homepage drawers before navigation');
      assert.equal(link, '/account/?view=bookmark');
    }
    assert.equal((await context.request.post(fixture.url + '/fixture/style/classic')).status(), 204);
    check('The authenticated bookmark menu opens the correct account tab by keyboard without fetching home dialogs in either theme.');
    await visit();
    await page.waitForFunction(() => document.querySelector('[data-home-xp]')?.textContent.includes('经验'));
    assert.equal(await page.locator('[data-home-member]').first().isVisible(), true);
    assert.equal(await page.locator('[data-home-checkin-label]').textContent(), '领取签到奖励');
    assert.equal(scripts.some(path => path.endsWith('/chunnel-home-account.js')), true);
    assert.equal(scripts.some(path => path.endsWith('/chunnel-home-member.js')), false);
    const memberBody = await (await context.request.get(fixture.url + '/api/v1/social/progression/home')).json();
    assert.equal(typeof memberBody.user_id, 'string');
    const oldXP = await page.locator('[data-home-xp]').textContent();
    const accountPaint = await page.evaluate(async () => {
      const read = async path => (await fetch('/api/v1/social/' + path)).json();
      const identity = await read('session'), member = await read('progression/home'), unread = await read('notice-center/unread');
      const view = window.ChunnelHomeSession(() => false);
      const refresh = () => view.paint(identity, () => true, Promise.resolve(unread), Promise.resolve(member));
      await refresh();
      const name = document.querySelector('[data-home-name]'), originalText = name.firstChild;
      const selected = document.createRange(); selected.selectNodeContents(originalText);
      getSelection().removeAllRanges(); getSelection().addRange(selected);
      const watched = document.querySelectorAll('[data-home-member-card], [data-home-checkin-card], [data-account-menu], [data-home-name], [data-home-member-avatar], [data-unread-count], [data-message-unread-count], [data-unread-dot], [data-menu-unread]');
      const records = [], observer = new MutationObserver(items => records.push(...items));
      watched.forEach(node => observer.observe(node, {subtree: true, attributes: true, childList: true, characterData: true}));
      for (let i = 0; i < 5; i++) await refresh();
      records.push(...observer.takeRecords()); observer.disconnect();
      const result = {mutations: records.length, sameTextNode: name.firstChild === originalText, selected: getSelection().toString(), name: name.textContent};
      getSelection().removeAllRanges();
      const replacement = name.cloneNode(false); name.replaceWith(replacement);
      await refresh();
      result.replacement = replacement.textContent;
      return result;
    });
    assert.equal(accountPaint.mutations, 0);
    assert.equal(accountPaint.sameTextNode, true);
    assert.equal(accountPaint.selected, accountPaint.name);
    assert.equal(accountPaint.replacement, accountPaint.name);
    check('Unchanged account/member refreshes preserve text selection without DOM writes; replacement nodes still receive the current value.');
    for (const failure of [false, true]) {
      const independent = await context.newPage();
      let pending;
      try {
        independent.on('pageerror', error => errors.push(error.message));
        await independent.addInitScript(() => localStorage.setItem('chunnel.preferences', JSON.stringify({ saved: [{ title: 'local', url: '/posts/home-browser-0' }] })));
        await independent.route('**/chunnel-home-preferences.js*', route => {
          if (failure) return route.fulfill({ status: 503, body: '' });
          pending = route;
        });
        if (variant === 'typescript') await independent.route('**/chunnel-home*.js*', route => {
          if (new URL(route.request().url()).pathname.endsWith('/chunnel-home-preferences.js')) return route.fallback();
          return fulfillAsset(route);
        });
        await independent.goto(fixture.url + '/', { waitUntil: 'domcontentloaded' });
        await independent.waitForFunction(() => document.querySelector('[data-home-xp]')?.textContent.includes('经验'));
        assert.equal(await independent.locator('[data-home-member]').first().isVisible(), true);
        if (!failure) {
          assert.ok(pending, 'local preference script is still pending when membership paints');
          await fulfillAsset(pending);
          await independent.waitForFunction(() => typeof window.ChunnelHomePreferences === 'function');
        }
      } finally {
        await independent.evaluate(() => localStorage.removeItem('chunnel.preferences'));
        await independent.close();
      }
    }
    check('Pending or failed local-preference code does not delay authenticated member display.');
    const delayedAccount = await context.newPage();
    let accountAsset, delayedUnread;
    try {
      delayedAccount.on('pageerror', error => errors.push(error.message));
      await delayedAccount.clock.install();
      await delayedAccount.addInitScript(() => {
        const json = Response.prototype.json;
        Response.prototype.json = async function() {
          const value = await json.call(this);
          if (this.url.endsWith('/progression/home')) window.__membershipBodyRead = true;
          return value;
        };
      });
      await delayedAccount.route('**/chunnel-home-account.js*', route => { accountAsset = route; });
      await delayedAccount.route('**/api/v1/social/notice-center/unread', route => { delayedUnread = route; });
      if (variant === 'typescript') await delayedAccount.route('**/chunnel-home*.js*', route => {
        if (new URL(route.request().url()).pathname.endsWith('/chunnel-home-account.js')) return route.fallback();
        return fulfillAsset(route);
      });
      await delayedAccount.goto(fixture.url + '/', { waitUntil: 'domcontentloaded' });
      await until(() => accountAsset && delayedUnread);
      const expiredUnread = delayedUnread;
      // Let the independent membership response finish before advancing the clock.
      await delayedAccount.waitForFunction(() => window.__membershipBodyRead === true);
      await delayedAccount.clock.fastForward(9000);
      await fulfillAsset(accountAsset); accountAsset = undefined;
      await delayedAccount.waitForFunction(() => document.querySelector('[data-home-xp]')?.textContent.includes('经验'));
      assert.equal(await delayedAccount.locator('[data-home-member]').first().isVisible(), true);
      await expiredUnread.fulfill({json:{user_id: String(fixture.owner_id), messages: 5, notices: 11}});
      assert.equal(await delayedAccount.locator('[data-unread-count]').first().isHidden(), true);
      delayedUnread = undefined;
      await delayedAccount.evaluate(() => dispatchEvent(new Event('online')));
      await until(() => delayedUnread);
      await delayedAccount.clock.fastForward(6000);
      await delayedUnread.fulfill({json:{user_id: String(fixture.owner_id), messages: 8, notices: 9}});
      await delayedAccount.waitForFunction(() => document.querySelector('[data-unread-count]')?.textContent === '9');
    } finally { await delayedAccount.close(); }
    check('A nine-second display download retains confirmed identity and completed membership. An expired count is ignored; a fresh read still succeeds six seconds later.');
    memberOverride = { ...memberBody, user_id: String(fixture.owner_id + 1), text: { ...memberBody.text, xp: '999 经验' } };
    await page.evaluate(() => document.dispatchEvent(new Event('chunnel:checkin')));
    await page.getByText('会员状态暂不可用', { exact: true }).waitFor({ state: 'visible' });
    assert.equal(await page.locator('[data-home-xp]').textContent(), oldXP);
    memberOverride = undefined;
    await page.evaluate(() => document.dispatchEvent(new Event('chunnel:checkin')));
    await page.waitForFunction(() => document.querySelector('[data-home-member-state]').textContent !== '会员状态暂不可用');
    check('Actual authenticated Go session/progression data paints the homepage; a mismatched owner is rejected and a later refresh recovers.');

    unreadMode = 'hold'; releaseUnread = undefined;
    const readsBeforeSummary = reads.length;
    await page.goto(fixture.url + '/', { waitUntil: 'domcontentloaded' });
    await until(() => releaseUnread);
    await page.waitForFunction(() => document.querySelector('[data-home-xp]')?.textContent.includes('经验'));
    assert.equal(reads.slice(readsBeforeSummary).some(path => ['/api/v1/social/inbox', '/api/v1/social/notice-center'].includes(path)), false);
    await releaseUnread(); unreadMode = 'normal';
    await page.waitForFunction(() => document.querySelector('[data-unread-count]')?.textContent === '4');
    const summaryRefreshXP = '摘要失败仍同步会员';
    memberOverride = { ...memberBody, text: { ...memberBody.text, xp: summaryRefreshXP } };
    unreadMode = 'fail';
    await page.evaluate(() => document.dispatchEvent(new Event('chunnel:checkin')));
    await page.waitForFunction(value => document.querySelector('[data-home-xp]')?.textContent === value, summaryRefreshXP);
    assert.equal(await page.locator('[data-message-unread-count]').first().textContent(), '3');
    assert.equal(await page.locator('[data-unread-count]').first().textContent(), '4');
    unreadMode = 'normal'; memberOverride = undefined;
    check('Membership paints while unread counts are delayed; a failed count refresh retains the current badges and never downloads inbox or notice bodies.');

    assert.equal((await context.request.post(fixture.url + '/fixture/home-welcome/hidden')).status(), 204);
    memberOverride = { ...memberBody, check_in_disabled: true, text: { ...memberBody.text, 'checkin-label': '本轮已领取' } };
    await visit();
    assert.equal(await page.locator('[data-home-member-card]').count(), 0);
    await page.waitForFunction(() => document.querySelector('[data-home-checkin]')?.disabled === true);
    assert.equal(await page.locator('[data-home-checkin-label]').textContent(), '本轮已领取');
    assert.equal(await page.evaluate(() => !!window.ChunnelHomeFeaturesReady), false);
    identityOverride = { authenticated: false };
    await page.evaluate(() => { const channel = new BroadcastChannel('chunnel.social'); channel.postMessage({ type: 'session' }); channel.close(); });
    await page.waitForFunction(() => document.querySelector('[data-home-checkin-label]')?.textContent === '登录后签到');
    assert.equal(await page.locator('[data-home-checkin]').isEnabled(), true);
    assert.equal(await page.locator('[data-home-checkin-meta]').textContent(), '');
    identityOverride = undefined;
    memberOverride = undefined;
    assert.equal((await context.request.post(fixture.url + '/fixture/home-welcome/both')).status(), 204);
    check('Standalone progression check-in synchronizes while the member module is hidden; cross-tab logout clears its old schedule and restores the login action.');

    sessionMode = 'hold'; releaseSession = undefined;
    await page.waitForLoadState('networkidle');
    const beforeCold = reads.length;
    await page.goto(fixture.url + '/'); await until(() => releaseSession);
    await until(() => ['/api/v1/social/notice-center/unread', '/api/v1/social/progression/home'].every(path => reads.slice(beforeCold).includes(path)) && pendingReads.size === 0);
    assert.equal(await page.locator('[data-home-guest]').first().isVisible(), true);
    const coldReads = reads.slice(beforeCold);
    for (const endpoint of ['session', 'notice-center/unread', 'progression/home']) assert.equal(coldReads.filter(path => path === '/api/v1/social/' + endpoint).length, 1);
    check('A confirmed member starts both private summaries while the account display script is held.');
    await page.locator('header [data-drawer-open="notification-drawer"]').filter({ visible: true }).first().click();
    await page.waitForFunction(() => window.ChunnelHomeFeaturesReady === true);
    await page.locator('#notification-drawer').waitFor({ state: 'visible' });
    sessionMode = 'normal'; await releaseSession();
    await page.waitForFunction(() => document.querySelector('[data-home-xp]')?.textContent.includes('经验'));
    assert.equal(await page.locator('#notification-drawer').isVisible(), true);
    await page.keyboard.press('Escape');
    check('Interaction before the delayed account script keeps membership synchronization and the active drawer intact.');

    await page.locator('header [data-drawer-open="message-drawer"]').filter({ visible: true }).first().click();
    await page.locator('#message-drawer').waitFor({ state: 'visible' });
    await page.locator(`[data-conversation-list] [data-peer-id="${fixture.peer_id}"]`).waitFor({ state: 'visible' });
    await page.keyboard.press('Escape');
    check('The homepage interaction entry opens the message drawer and reads the real conversation list.');

    await page.setViewportSize({ width: 1280, height: 900 });
    assert.equal((await context.request.post(fixture.url + '/fixture/style/liquid-glass')).status(), 204);
    await visit();
    assert.equal(await page.locator('script[src*="/chunnel-mobile-nav.js"]').count(), 0);
    assert.equal(await page.locator('.nav-lens').count(), 0);
    const beforeNav = mobileNavAttempts;
    mobileNavMode = 'fail';
    await page.setViewportSize({ width: 390, height: 900 });
    await until(() => mobileNavAttempts > beforeNav);
    await page.waitForFunction(() => !document.querySelector('script[src*="/chunnel-mobile-nav.js"]'));
    assert.equal(await page.locator('.mobile-bottom-nav a[href]').first().isVisible(), true);
    mobileNavMode = 'normal';
    await page.evaluate(() => dispatchEvent(new Event('online')));
    await page.waitForFunction(() => typeof document.querySelector('.mobile-bottom-nav')?.chunnelSelect === 'function');
    assert.equal(await page.locator('.nav-lens').count(), 1);
    // Keep a real image request pending until a drag is underway. Releasing it
    // delivers the browser's first pageshow between pointerdown and pointerup.
    slowResource = true; releaseResource = undefined;
    try {
      await page.goto(fixture.url + '/', {waitUntil: 'domcontentloaded'});
      await until(() => releaseResource);
      const dock = page.locator('.mobile-bottom-nav');
      await dock.locator('.nav-lens').waitFor();
      const links = dock.locator('a[href]:not(.mobile-create)');
      const first = await links.nth(0).boundingBox(), second = await links.nth(1).boundingBox();
      const destination = await links.nth(1).getAttribute('href');
      assert.ok(first && second && destination);
      await page.evaluate(() => { window.__firstPageShow = new Promise(resolve => addEventListener('pageshow', e => resolve(e.persisted), {once: true})); });
      await page.mouse.move(first.x + first.width / 2, first.y + first.height / 2);
      await page.mouse.down();
      await page.mouse.move(second.x + second.width / 2, second.y + second.height / 2, {steps: 6});
      assert.ok(await dock.evaluate(el => el.classList.contains('is-dragging')));
      slowResource = false; await releaseResource(); releaseResource = undefined;
      assert.equal(await page.evaluate(() => window.__firstPageShow), false);
      assert.ok(await dock.evaluate(el => el.classList.contains('is-dragging')), 'the initial pageshow must preserve the active pointer');
      // Releasing the image also starts the deferred member read. Keep holding
      // the pointer until that read settles so the navigation assertion does
      // not race unrelated WebKit fetch diagnostics during document replacement.
      await page.waitForFunction(() => document.querySelector('[data-home-xp]')?.textContent.includes('经验'));
      await until(() => pendingReads.size === 0);
      assert.ok(await dock.evaluate(el => el.classList.contains('is-dragging')));
      await Promise.all([page.waitForURL(new URL(destination, fixture.url).href), page.mouse.up()]);
      check('The first drag survives a real slow page load and follows its destination on release.');
    } finally { slowResource = false; if (releaseResource) await releaseResource(); }
    await visit();
    await page.waitForFunction(() => typeof document.querySelector('.mobile-bottom-nav')?.chunnelSelect === 'function');
    const navReadyAttempts = mobileNavAttempts;
    await page.setViewportSize({ width: 1280, height: 900 });
    await page.setViewportSize({ width: 390, height: 900 });
    assert.equal(mobileNavAttempts, navReadyAttempts);
    check('Desktop glass downloads no hidden mobile controller; entering mobile loads once and an offline failure can retry while native links remain visible.');

    for (const style of ['classic', 'liquid-glass']) {
      assert.equal((await context.request.post(fixture.url + '/fixture/style/' + style)).status(), 204);
      for (const width of [1280, 375]) {
        await page.setViewportSize({ width, height: 900 }); await visit();
        if (style === 'liquid-glass' && width < 701) {
          await page.waitForFunction(() => typeof document.querySelector('.mobile-bottom-nav')?.chunnelSelect === 'function');
          assert.equal(await page.locator('.nav-lens').count(), 1);
        } else assert.equal(await page.locator('script[src*="/chunnel-mobile-nav.js"]').count(), 0);
        await page.waitForFunction(() => document.querySelector('[data-home-xp]')?.textContent.includes('经验'));
        await page.evaluate(() => window.ChunnelColorMode.set('dark'));
        // Even reduced-motion CSS has a finite 0.01 ms transition. Wait for
        // the fixture's dark text color before comparing painted screenshots.
        await page.waitForFunction(() => getComputedStyle(document.querySelector('.brand-type b')).color === 'rgb(231, 237, 245)');
        await page.evaluate(() => scrollTo(0, 0));
        const geometry = await page.evaluate(() => ({ width: innerWidth, scrollWidth: document.documentElement.scrollWidth, overflow: document.documentElement.scrollWidth > innerWidth + 1 }));
        layouts.push({ style, ...geometry }); assert.equal(geometry.overflow, false);
        await page.screenshot({ path: resolve(directory, `${name}-${variant}-${style}-${width}.png`), fullPage: false });
      }
    }
    check('Classic/glass and desktop/narrow homepages retain member display and avoid horizontal overflow.');
    assert.deepEqual(errors, []); assert.deepEqual(writes, []);
    assert.equal(scripts.some(path => /(?:react|echarts|newpress-analytics)/.test(path)), false);
    check('No browser exceptions, mutation requests or React/ECharts dependencies in homepage flows.');
  } finally {
    await mkdir(directory, { recursive: true });
    await writeFile(resolve(directory, `home-${name}-${variant}.json`), JSON.stringify({ evidence: evidence.filter(item => item.browser === name), errors, errorContext, writes, scripts, reads, layouts }, null, 2) + '\n');
    await context.close(); await browser.close();
  }
}
await writeFile(resolve(directory, `home-acceptance-${variant}.json`), JSON.stringify({ evidence }, null, 2) + '\n');
