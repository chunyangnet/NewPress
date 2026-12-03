const assert = require('node:assert/strict');
const { readFile } = require('node:fs/promises');
const { join } = require('node:path');
const test = require('node:test');
const playwright = require('playwright');
const { compile } = require('./helpers/typescript.cjs');

const engine = process.env.NEWPRESS_PREFERENCE_BROWSER || 'chromium';
const before = process.env.NEWPRESS_PREFERENCE_BEFORE;
const entry = 'themes/chunnel/assets/js/chunnel-home-preferences.js';

test(`local preference refresh preserves unchanged controls (${engine})`, async t => {
  const browser = await playwright[engine].launch();
  t.after(() => browser.close());
  const variants = before ? [['before', await readFile(join(before, entry), 'utf8')]] : [
    ['source', compile('frontend/themes/chunnel/home-preferences-entry.ts')], ['generated', await readFile(entry, 'utf8')],
  ];
  for (const [variant, code] of variants) await t.test(variant, async s => {
    const page = await browser.newPage();
    s.after(() => page.close());
    await page.route('http://home.test/', route => route.fulfill({ contentType: 'text/html', body: `<!doctype html><meta charset="utf-8"><main>
      <article data-content-url="/posts/one/"><h3>文章</h3><button data-favorite><svg><use></use></svg></button></article>
      <button data-follow="甲"><svg><use></use></svg><span>关注</span></button></main>` }));
    await page.goto('http://home.test/');
    await page.addScriptTag({ content: code });
    const result = await page.evaluate(() => {
      const main = document.querySelector('main'), favorite = main.querySelector('[data-favorite]'), follow = main.querySelector('[data-follow]');
      const data = { saved: [{ title: '文章', url: '/posts/one/' }], following: ['甲'] };
      const store = value => localStorage.setItem('chunnel.preferences', JSON.stringify(value));
      const paint = window.ChunnelHomePreferences;
      const state = node => [node.getAttribute('aria-pressed'), node.className, node.querySelector('use').getAttribute('href')];
      store(data); paint();
      const first = [state(favorite), favorite.getAttribute('aria-label'), state(follow), follow.textContent];
      follow.focus(); const label = follow.querySelector('span').firstChild;
      const range = document.createRange(); range.selectNodeContents(label);
      const selection = getSelection(); selection.removeAllRanges(); selection.addRange(range);
      const watch = new MutationObserver(() => {});
      watch.observe(main, { subtree: true, attributes: true, childList: true, characterData: true });
      paint();
      const repeat = { mutations: watch.takeRecords().length, sameLabel: label === follow.querySelector('span').firstChild, focused: document.activeElement === follow, selection: selection.toString() };
      // A cached boolean on the button would miss repaired/replaced subcontrols.
      follow.querySelector('use').setAttribute('href', '#old');
      main.querySelector('h3').textContent = '新标题';
      const replacement = document.createElement('span'); follow.lastElementChild.replaceWith(replacement);
      paint(); const repaired = [favorite.getAttribute('aria-label'), follow.querySelector('use').getAttribute('href'), replacement.textContent];
      localStorage.removeItem('chunnel.preferences'); paint();
      const cleared = [state(favorite), favorite.getAttribute('aria-label'), state(follow), follow.textContent];
      watch.disconnect(); return { first, repeat, repaired, cleared };
    });
    console.log(JSON.stringify({ engine, variant, ...result }));
    assert.deepEqual(result.first, [['true', 'is-favorite', '#icon-heart-fill'], '取消本机收藏：文章', ['true', 'is-following', '#icon-check'], '已关注']);
    assert.deepEqual(result.repeat, { mutations: 0, sameLabel: true, focused: true, selection: '已关注' });
    assert.deepEqual(result.repaired, ['取消本机收藏：新标题', '#icon-check', '已关注']);
    assert.deepEqual(result.cleared, [['false', '', '#icon-heart'], '收藏到本机：新标题', ['false', '', '#icon-plus'], '关注']);
  });
});
