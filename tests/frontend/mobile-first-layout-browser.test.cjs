const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { chromium, firefox, webkit } = require('playwright');
const { compile } = require('./helpers/typescript.cjs');

const engine = process.env.NEWPRESS_NAV_LAYOUT_BROWSER || 'chromium';
const variants = [
  ['source', compile('frontend/shared/mobile-nav.ts')],
  ['mobile', fs.readFileSync('themes/chunnel/assets/js/chunnel-mobile-nav.js', 'utf8')],
  ['shell', fs.readFileSync('themes/chunnel/assets/js/chunnel-shell-glass.js', 'utf8')],
];

test('navigation initializes during layout and accepts an earlier first press', async t => {
  const browser = await ({ chromium, firefox, webkit }[engine]).launch();
  t.after(() => browser.close());
  const evidence = [];
  t.after(() => {
    if (!process.env.NEWPRESS_NAV_LAYOUT_REPORT) return;
    fs.mkdirSync(path.dirname(process.env.NEWPRESS_NAV_LAYOUT_REPORT), { recursive: true });
    fs.writeFileSync(process.env.NEWPRESS_NAV_LAYOUT_REPORT, JSON.stringify({ engine, evidence }, null, 2) + '\n');
  });
  for (const [variant, code] of variants) for (const earlyPress of [false, true]) {
    await t.test(`${variant}, early press=${earlyPress}`, async s => {
      const context = await browser.newContext({ viewport: { width: 390, height: 844 } });
      s.after(() => context.close());
      const page = await context.newPage(), errors = [];
      page.on('pageerror', error => errors.push(error.message));
      const row = { variant, earlyPress, errors };
      evidence.push(row);
      await page.setContent(`<html data-style="liquid-glass"><head><style>
        body{margin:0} .mobile-bottom-nav{position:fixed;bottom:12px;left:12px;right:12px;height:64px;display:flex;border:1px solid #ccc}
        .mobile-bottom-nav a{flex:1;min-width:0;display:grid;place-items:center;position:relative;z-index:1;touch-action:pan-y}
        .nav-lens{position:absolute;inset:0 auto 0 0;pointer-events:none;background:#def;opacity:0;transform-origin:center}
      </style></head><body><nav class="mobile-bottom-nav">${Array.from({ length: 5 }, (_, i) => `<a href="#item-${i}" ${i === 0 ? 'aria-current="page"' : ''}>${i}</a>`).join('')}</nav></body></html>`);
      await page.evaluate(hold => {
        const bar = document.querySelector('.mobile-bottom-nav');
        const rect = Element.prototype.getBoundingClientRect;
        const clientLeft = Object.getOwnPropertyDescriptor(Element.prototype, 'clientLeft');
        const probe = window.__navLayout = { reads: [], phase: 'evaluation', held: [], clicks: [], hold,
          box: node => rect.call(node) };
        const tracked = node => node === bar || node.parentElement === bar && node.matches('a,button');
        Element.prototype.getBoundingClientRect = function () {
          if (tracked(this)) probe.reads.push({ phase: probe.phase, property: 'rect' });
          return rect.call(this);
        };
        Object.defineProperty(Element.prototype, 'clientLeft', { ...clientLeft, get() {
          if (this === bar) probe.reads.push({ phase: probe.phase, property: 'clientLeft' });
          return clientLeft.get.call(this);
        } });
        const Observer = ResizeObserver;
        window.ResizeObserver = class extends Observer {
          constructor(callback) {
            super((...args) => {
              const deliver = () => { const previous = probe.phase; probe.phase = 'observer'; try { callback(...args); } finally { probe.phase = previous; } };
              if (probe.hold) probe.held.push(deliver); else deliver();
            });
          }
        };
        bar.addEventListener('click', event => {
          const link = event.target.closest('a');
          if (link) { event.preventDefault(); probe.clicks.push(link.textContent); }
        });
      }, earlyPress);
      await page.addScriptTag({ content: code + '\nwindow.__navLayout.initialReads = window.__navLayout.reads.slice(); window.__navLayout.phase = "idle";' });
      row.initialReads = await page.evaluate(() => window.__navLayout.initialReads);
      // Keep collecting behavior evidence even against the deliberately failing baseline.
      if (earlyPress) {
        await page.evaluate(() => {
          const p = window.__navLayout, link = document.querySelector('.mobile-bottom-nav a'), box = p.box(link);
          p.phase = 'early-input';
          link.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, pointerId: 9, isPrimary: true, button: 0, buttons: 1, clientX: box.x + box.width / 2, clientY: box.y + box.height / 2 }));
          p.phase = 'idle';
        });
        assert.equal(await page.locator('.mobile-bottom-nav').evaluate(node => node.classList.contains('is-pressing')), true);
        await page.waitForFunction(() => window.__navLayout.held.length);
        await page.evaluate(() => { const p = window.__navLayout; p.hold = false; p.held.splice(0).forEach(deliver => deliver()); });
        row.firstPressPreserved = await page.locator('.mobile-bottom-nav').evaluate(node => node.classList.contains('is-pressing'));
        assert.equal(row.firstPressPreserved, true);
        await page.locator('.mobile-bottom-nav a').first().dispatchEvent('pointercancel', { pointerId: 9, isPrimary: true });
      }
      await page.waitForFunction(() => document.querySelector('.mobile-bottom-nav').classList.contains('has-lens'));
      row.initialAlignment = await page.evaluate(() => {
        const p = window.__navLayout, active = p.box(document.querySelector('[aria-current]')), lens = p.box(document.querySelector('.nav-lens'));
        return { leftDelta: Math.abs(active.left - lens.left), widthDelta: Math.abs(active.width - lens.width) };
      });
      assert.ok(row.initialAlignment.leftDelta < 1 && row.initialAlignment.widthDelta < 1);
      const links = page.locator('.mobile-bottom-nav a');
      const from = await links.nth(0).boundingBox(), to = await links.nth(3).boundingBox();
      await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2);
      await page.mouse.down();
      await page.mouse.move(to.x + to.width / 2, to.y + to.height / 2, { steps: 8 });
      await page.mouse.up();
      row.clicks = await page.evaluate(() => window.__navLayout.clicks);
      row.reads = await page.evaluate(() => window.__navLayout.reads);
      assert.deepEqual(row.clicks, ['3'], 'one real drag activates only its destination');
      assert.deepEqual(errors, []);
      row.passed = row.initialReads.length === 0;
      assert.equal(row.initialReads.length, 0, 'no synchronous geometry reads during script evaluation');
    });
  }
});
