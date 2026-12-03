// Continue the route audit with normal motion and interrupted user interactions.
// Use only TestThemeSiteBrowserFixture's disposable server; block business writes.
import assert from 'node:assert/strict';
import {readFile, writeFile, mkdir} from 'node:fs/promises';
import {resolve} from 'node:path';
import {chromium, firefox, webkit} from 'playwright';

const directory = resolve(process.argv[2]);
const fixture = JSON.parse(await readFile(resolve(directory, 'fixture.json'), 'utf8'));
const engines = {chromium, firefox, webkit};
const selected = process.argv[3] ? [process.argv[3]] : Object.keys(engines);
const origin = new URL(fixture.base).origin;
const evidence = [], failures = [], timingSamples = [];
const styles = fixture.theme === 'chunnel' ? ['classic', 'liquid-glass'] : ['default'];
const scenarios = [
  {width:1280,height:900,color:'light',motion:'no-preference'},
  {width:390,height:844,color:'dark',motion:'no-preference'},
  {width:844,height:390,color:'dark',motion:'no-preference'},
  {width:320,height:568,color:'light',motion:'reduce'},
];
await mkdir(directory, {recursive:true});
for (const engine of selected) {
  const browser = await engines[engine].launch();
  try {
    for (const style of styles) for (const scenario of scenarios) {
      if (style !== 'default') assert.equal((await fetch(origin + '/__theme_site/style/' + style, {method:'POST'})).status, 204);
      const {width,height,color,motion} = scenario;
      const context = await browser.newContext({viewport:{width,height},colorScheme:color,reducedMotion:motion});
      const page = await context.newPage(), errors = [], writes = [], assets = [];
      let stage = '';
      page.setDefaultTimeout(12000);
      page.on('pageerror', error => errors.push({stage,message:error.message}));
      page.on('response', response => {if (response.status() >= 400 && ['script','stylesheet','font','image'].includes(response.request().resourceType())) assets.push({stage,url:response.url(),status:response.status()});});
      await context.addInitScript(color => {localStorage.setItem('newpress.colorMode', color);localStorage.setItem('docshub:mode', color);}, color);
      await context.route('**/*', route => {
        const request = route.request();
        if (new URL(request.url()).origin !== origin) return route.abort();
        if (!['GET','HEAD'].includes(request.method())) {writes.push({stage,path:new URL(request.url()).pathname});return route.fulfill({status:409,json:{error:'Isolated interaction acceptance'}});}
        return route.continue();
      });
      const check = label => {evidence.push({theme:fixture.theme,engine,style,...scenario,check:label});console.log(`${fixture.theme} ${engine} ${style} ${width} ${motion}: ${label}`);};
      const visible = selector => page.locator(selector).filter({visible:true}).first();
      const settled = async selector => page.locator(selector).evaluate(async element => {
        await Promise.allSettled(element.getAnimations().filter(animation => animation.effect?.getTiming().iterations !== Infinity).map(animation => animation.finished));
        const sample = () => {const r = element.getBoundingClientRect(),s = getComputedStyle(element);return JSON.stringify([r.x,r.y,r.width,r.height,s.transform,s.opacity]);};
        let previous = sample(), stable = 0;
        const end = performance.now() + 2500;
        while (stable < 4) {
          if (performance.now() > end) throw Error('Interactive surface did not settle');
          await new Promise(resolve => requestAnimationFrame(resolve));
          const next = sample(); stable = previous === next ? stable + 1 : 0; previous = next;
        }
      });
      const unlocked = () => page.waitForFunction(() => !document.querySelector('dialog[open]') && !document.body.classList.contains('modal-open') && !document.documentElement.classList.contains('np-dialog-open'));
      try {
        stage = 'home';
        await page.goto(origin + '/', {waitUntil:'networkidle'});
        if (await visible('[data-cookie-reject]').count()) await visible('[data-cookie-reject]').click();
        if (!await visible('[data-account-login]').count()) {
          await visible('a[href="/account/"]').click();
          await page.waitForLoadState('networkidle');
        }
        await visible('[data-account-login]').click();
        await page.locator('#account-login-modal[open]').waitFor();
        await page.waitForFunction(() => !!document.querySelector('#account-login-modal[data-public-dialog] .np-dialog-close'));
        await settled('#account-login-modal > section');
        const login = page.locator('#account-login-modal');
        assert.ok(await login.evaluate(el => el.contains(document.activeElement)), 'login owns keyboard focus');
        if (fixture.theme !== 'chunnel') {
          const style = await page.locator('#account-login-modal [name=username]').evaluate(input => {const style=getComputedStyle(input);return [style.borderTopStyle,style.borderTopWidth];});
          assert.deepEqual(style,['solid','1px'],'login uses the actual theme field skin');
          const toggle=await page.locator('#account-login-modal [data-password-toggle]').boundingBox();
          assert.ok(toggle && toggle.width >= 43.9 && toggle.height >= 43.9,'password toggle has a 44px target: ' + JSON.stringify(toggle));
        }
        await page.locator('#account-login-modal [name=username]').fill('保留的登录输入');
        await page.keyboard.press('Escape'); await unlocked();
        // Native close events (and their focus restoration) can follow the
        // open-attribute mutation in a separate WebKit task.
        await page.waitForFunction(() => document.activeElement?.matches('[data-account-login]'));
        assert.ok(await page.evaluate(() => document.activeElement?.matches('[data-account-login]')), 'Escape returns to the launcher');
        await visible('[data-account-login]').click();
        assert.equal(await page.locator('#account-login-modal [name=username]').inputValue(), '保留的登录输入');
        check('login reopens with its draft and Escape restores focus');

        stage = 'interrupted login animation';
        const frameTimes = await page.evaluate(async () => {
          const dialog = document.querySelector('#account-login-modal');
          const times = [];
          const frame = () => new Promise(resolve => requestAnimationFrame(time => {times.push(time);resolve();}));
          for (let index = 0; index < 8; index++) {
            window.Chunnel.setOverlay(dialog, false);
            await frame();
            window.Chunnel.setOverlay(dialog, true);
            await frame();
          }
          return times;
        });
        const intervals = frameTimes.slice(1).map((time,index) => time-frameTimes[index]);
        const sorted = [...intervals].sort((a,b) => a-b);
        timingSamples.push({theme:fixture.theme,engine,style,...scenario,frame_intervals_ms:intervals,
          median_ms:sorted[Math.floor(sorted.length/2)],p95_ms:sorted[Math.ceil(sorted.length*.95)-1],max_ms:Math.max(...intervals)});
        await settled('#account-login-modal > section');
        assert.equal(await login.evaluate(el => el.open && !el.hidden), true);
        assert.equal(await page.locator('#account-login-modal .np-dialog-header').count(), 1, 'reopening cannot duplicate the header');
        const close = page.locator('#account-login-modal .np-dialog-close');
        const box = await close.boundingBox();
        assert.ok(box && box.width >= 43.9 && box.height >= 43.9 && box.x >= 0 && box.y >= 0 && box.x+box.width <= width+1 && box.y+box.height <= height+1, 'close fits the viewport: ' + JSON.stringify(box));
        await page.screenshot({path:resolve(directory, `interaction-${engine}-${style}-${width}-${motion}.png`)});
        await close.click(); await unlocked();
        check('eight interrupted animated close/reopen cycles settle, keep one header and release scroll lock');

        stage = 'registration switch';
        await visible('[data-account-login]').click();
        await page.locator('#account-login-modal [data-account-register]').first().click();
        const registration = page.locator('#account-register-modal');
        // Registration can be administratively disabled; the loaded account
        // card still needs correct modal focus and an accessible explanation.
        await registration.locator('[data-access-register]').waitFor({state:'attached'});
        await settled('#account-register-modal > section');
        assert.equal(await page.locator('dialog[open]').count(), 1, 'switching login to registration leaves one modal');
        assert.ok(await registration.evaluate(el => el.contains(document.activeElement)), 'registration owns focus after asynchronous loading');
        await page.keyboard.press('Escape'); await unlocked();
        await page.waitForFunction(() => document.activeElement?.matches('[data-account-login]'));
        assert.ok(await page.evaluate(() => document.activeElement?.matches('[data-account-login]')), 'switched dialogs restore the original launcher');
        check('asynchronous login to registration switches preserve modal focus and the original launcher');

        if (width <= 760) {
          stage = 'mobile navigation';
          const toggle = await visible('[data-menu-toggle], [data-nav-toggle]').elementHandle();
          await toggle.click();
          assert.equal(await toggle.getAttribute('aria-expanded'), 'true');
          await page.keyboard.press('Escape');
          assert.equal(await toggle.getAttribute('aria-expanded'), 'false');
          assert.equal(await toggle.evaluate(el => document.activeElement === el), true);
          await toggle.click();
          await page.setViewportSize({width:1280,height:900});
          await page.waitForFunction(() => document.querySelector('[data-menu-toggle], [data-nav-toggle]')?.getAttribute('aria-expanded') === 'false');
          assert.equal(await toggle.getAttribute('aria-expanded'), 'false');
          await page.setViewportSize({width,height});
          assert.equal(await page.evaluate(() => !!document.activeElement?.closest('[inert]')), false, 'breakpoint change cannot strand focus in inert navigation');
          check('mobile navigation closes with Escape and across breakpoints without trapping focus');
        }
        stage = 'article keyboard';
        const article = fixture.pages.find(entry => entry.key === 'article');
        await page.goto(origin + article.path, {waitUntil:'networkidle'});
        const tabs = page.locator('[data-np-widget=component] [role=tab], .npw-tablist [role=tab]');
        await tabs.first().focus(); await tabs.first().press('End');
        assert.equal(await tabs.last().getAttribute('aria-selected'), 'true');
        await tabs.last().press('Home'); assert.equal(await tabs.first().getAttribute('aria-selected'), 'true');
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth+2), false, 'page fits after keyboard transitions');
        check('article tabs support Home/End with a single selected tab and no page overflow');
        assert.deepEqual(errors, [], 'browser exceptions'); assert.deepEqual(assets, [], 'local assets load'); assert.deepEqual(writes, [], 'interaction inspection never writes business data');
      } catch (error) {
        failures.push({theme:fixture.theme,engine,style,...scenario,stage,message:error.message,errors,writes,assets});
        await page.screenshot({path:resolve(directory, `interaction-${engine}-${style}-${width}-failure.png`)}).catch(() => {});
        console.error(stage, error.message);
      } finally {await context.close();}
    }
  } finally {await browser.close();}
}
await writeFile(resolve(directory, `interaction-${selected.join('-')}.json`), JSON.stringify({evidence,failures,timingSamples}, null, 2)+'\n');
assert.deepEqual(failures, [], 'theme interaction acceptance');
