const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const {buildSync} = require('esbuild');
const playwright = require('playwright');

const root = path.resolve(__dirname, '../..');
const engine = process.env.NEWPRESS_THEME_BROWSER || 'chromium';
test(`bundled theme login fields retain their visual and touch states in ${engine}`, async t => {
  const browser = await playwright[engine].launch();
  t.after(() => browser.close());
  const shared = ['chunnel-ui','chunnel-dialogs','chunnel-interactions'].map(name => fs.readFileSync(path.join(root, `internal/coreui/assets/css/${name}.css`), 'utf8')).join('\n');
  for (const theme of ['docshub','nexora']) for (const variant of ['source','generated']) {
    const css = variant === 'generated' ? fs.readFileSync(path.join(root, `themes/${theme}/assets/css/${theme}.css`), 'utf8')
      : buildSync({entryPoints:[path.join(root, `themes/${theme}/assets/css/${theme}.source.css`)],bundle:true,write:false,external:['*.woff2','*.woff','*.webp','*.png','*.svg']}).outputFiles[0].text;
    for (const width of [320,1280]) await t.test(`${theme} ${variant} at ${width}px`, async s => {
      const page = await browser.newPage({viewport:{width,height:800},reducedMotion:'reduce'});
      s.after(() => page.close());
      await page.route('**/*', route => route.abort());
      await page.setContent(`<!doctype html><html lang=zh-CN data-mode=dark><head><meta charset=utf-8><style>${shared}\n${css}</style></head>
        <body class=${theme}><dialog class="ui-modal interaction-login" data-modal><div class=modal-backdrop></div><section>
        <h2>登录</h2><form><label>账号<input name=username autocomplete=username required></label>
        <label>密码<span class=password-input><input name=password type=password autocomplete=current-password required><button type=button data-password-toggle aria-label=显示密码>◉</button></span></label>
        <button class="ui-button ui-button-primary" type=submit>登录</button></form></section></dialog></body></html>`);
      await page.locator('dialog').evaluate(dialog => dialog.showModal());
      for (const name of ['username','password']) {
        const input = page.locator(`[name=${name}]`);
        const before = await input.boundingBox();
        await input.focus();
        const style = await input.evaluate(input => {const s = getComputedStyle(input);return {border:s.borderTopStyle,top:s.borderTopWidth,bottom:s.borderBottomWidth,outline:s.outlineStyle};});
        assert.equal(style.border, 'solid', 'shared login must not fall back to native inset borders');
        assert.equal(style.top, '1px'); assert.equal(style.bottom, '1px');
        assert.notEqual(style.outline, 'none', 'keyboard focus remains visible');
        const after = await input.boundingBox();
        assert.ok(after.height >= 43.9 && Math.abs(before.width-after.width) < .1 && Math.abs(before.height-after.height) < .1, 'focus preserves field size');
      }
      const toggle = await page.locator('[data-password-toggle]').boundingBox();
      assert.ok(toggle.width >= 43.9 && toggle.height >= 43.9, 'password visibility has a 44px touch target');
      const password = await page.locator('[name=password]').boundingBox();
      assert.ok(toggle.x >= password.x && toggle.x+toggle.width <= password.x+password.width+1, 'visibility control stays inside the password field');
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth+1), false);
    });
  }
});
