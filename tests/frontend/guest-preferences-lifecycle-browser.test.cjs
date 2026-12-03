const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const playwright = require('playwright');

const engine = process.env.NEWPRESS_GUEST_BROWSER || 'chromium';
const directory = process.env.NEWPRESS_GUEST_EVIDENCE_DIR;

test(`guest bookmark refresh visits only the current article list (${engine})`, async t => {
  const { compileFrontendEntry } = await import('../../scripts/frontend_entries.mjs');
  const variants = [
    ['source', (await compileFrontendEntry('home-experience', { minify: false })).code],
    ['generated-public', fs.readFileSync('themes/chunnel/assets/js/chunnel-experience.js', 'utf8')],
    ['generated-explore', fs.readFileSync('themes/chunnel/assets/js/chunnel-explore.js', 'utf8')],
  ];
  const rows = [], browser = await playwright[engine].launch();
  t.after(async () => {
    await browser.close();
    if (directory) { fs.mkdirSync(directory, { recursive: true }); fs.writeFileSync(path.join(directory, `${engine}-guest-lifecycle.json`), JSON.stringify(rows, null, 2) + '\n'); }
  });
  for (const [variant, code] of variants) await t.test(variant, async s => {
    const page = await browser.newPage(), errors = [];
    s.after(() => page.close());
    page.on('pageerror', error => errors.push(error.message));
    await page.route('http://guest.test/', route => route.fulfill({ contentType: 'text/html', body: `<!doctype html><meta charset="utf-8">
      <main><article data-content-url="/posts/one"><h3>首篇文章</h3><button data-favorite><svg><use></use></svg><span>收藏</span></button></article></main>
      <button data-saved-open>收藏列表</button><dialog id="saved-drawer"><input data-saved-query><p data-saved-count></p><div data-saved-list></div>
        <button data-saved-filter="all">全部</button><div data-saved-undo hidden><span data-saved-undo-label></span><button data-saved-restore>撤销</button></div></dialog>` }));
    await page.goto('http://guest.test/');
    await page.evaluate(() => {
      window.Chunnel = { showToast() {}, createIcon: () => document.createElement('i'), setOverlay: (dialog, open) => open ? dialog.showModal() : dialog.close() };
      window.ChunnelInteractions = { getSession: async () => ({ authenticated: false }), run: task => task(), info() {}, announce() {} };
      window.ChunnelEmoji = {};
    });
    await page.addScriptTag({ content: code });
    const result = await page.evaluate(() => {
      const main = document.querySelector('main'), old = main.firstElementChild;
      const watch = new MutationObserver(() => {});
      watch.observe(old, { attributes: true, subtree: true, childList: true, characterData: true });
      const refresh = () => document.dispatchEvent(new Event('chunnel:guest-preferences'));
      const sample = title => `<article data-content-url="/posts/current"><h3>${title}</h3><button data-favorite><svg><use></use></svg><span>收藏</span></button></article>`;
      const replacementMutations = [];
      for (let index = 0; index < 30; index++) {
        main.innerHTML = sample(`新文章 ${index}`);
        refresh(); replacementMutations.push(watch.takeRecords().length);
      }
      localStorage.setItem('chunnel.preferences', JSON.stringify({ saved: [{ title: '新文章 29', url: '/posts/current' }] }));
      refresh();
      const currentActive = main.querySelector('button').getAttribute('aria-pressed');
      const detachedMutations = watch.takeRecords().length;
      // Reinserted nodes must still pick up the present store even after being absent.
      main.append(old); refresh();
      const reinserted = old.querySelector('button').getAttribute('aria-pressed');
      watch.disconnect();
      return { replacementMutations, detachedMutations, currentActive, reinserted };
    });
    await page.locator('main article').first().locator('button').click();
    await page.waitForFunction(() => JSON.parse(localStorage.getItem('chunnel.preferences')).saved.length === 0);
    await page.locator('main article').last().locator('button').click();
    await page.waitForFunction(() => JSON.parse(localStorage.getItem('chunnel.preferences')).saved[0]?.url === '/posts/one');
    await page.locator('[data-saved-open]').click();
    await page.locator('#saved-drawer').waitFor({ state: 'visible' });
    await page.locator('.saved-item > button').click();
    await page.locator('[data-saved-restore]').click();
    assert.equal(await page.locator('.saved-item').count(), 1);
    const row = { variant, ...result, errors, passed: result.replacementMutations.every(count => count === 0) && result.detachedMutations === 0 };
    rows.push(row);
    assert.deepEqual(errors, []);
    assert.equal(result.currentActive, 'true'); assert.equal(result.reinserted, 'false');
    assert.ok(row.passed, `detached bookmark nodes must not be painted: ${JSON.stringify(result)}`);
  });
});
