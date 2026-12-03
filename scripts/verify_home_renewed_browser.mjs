// Keyboard trips, natural headline wrapping, and progressive enhancement on the renewed homepage.
import assert from 'node:assert/strict';
import { readFile, writeFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { chromium, firefox, webkit } from 'playwright';

const dir = resolve(process.argv[2]), fixture = JSON.parse(await readFile(resolve(dir,'fixture.json')));
const engines = { chromium, firefox, webkit };
const baseline = process.env.NEWPRESS_OBSERVE_RENEWED === '1';
const results = [], failures = [];
assert.equal((await fetch(fixture.url+'/fixture/style/renewed',{method:'POST'})).status,204);
try {
  for (const name of process.argv[3] ? [process.argv[3]] : Object.keys(engines)) {
    const browser = await engines[name].launch();
    try {
      for (const [width,height,scheme] of [[320,640,'light'],[390,640,'dark'],[1280,900,'light']]) for (const js of [true,false]) {
        const context = await browser.newContext({viewport:{width,height},javaScriptEnabled:js,colorScheme:scheme});
        const page = await context.newPage(), errors = [], writes = [];
        page.setDefaultTimeout(9000);
        page.on('pageerror', e=>errors.push(e.message));
        await page.route('**/*',route=>{
          const request=route.request();
          if(!['GET','HEAD'].includes(request.method())) { writes.push(request.method()); return route.abort(); }
          return new URL(request.url()).origin===fixture.url ? route.continue() : route.abort();
        });
        try {
          const home = async()=>{const response=await page.goto(fixture.url+'/',{waitUntil:'networkidle'}); assert.equal(response.status(),200);};
          await home();
          // This fixture uses a multi-slide carousel. Its renewed search form has no animated background.
          const blockEntry = await page.locator('script[src*="/chunnel-home-carousel.js"]').count();
          if (!baseline) {
            assert.equal(blockEntry,1);
            assert.equal(await page.locator('script[src*="/chunnel-home-blocks.js"],script[src*="/chunnel-home-background.js"]').count(),0);
            if (js) {
              const track = page.locator('[data-carousel-track]');
              await track.focus(); await track.press('ArrowRight');
              await page.waitForFunction(() => document.querySelectorAll('[data-carousel-dot]')[1]?.getAttribute('aria-current') === 'true');
            }
          }
          const cards=page.locator('[data-home-renewed] .renewed-picks:visible').first().locator('article');
          assert.equal(await cards.count(),3);
          if (js && await page.locator('[data-cookie-reject]:visible').count()) await page.locator('[data-cookie-reject]:visible').first().click();
          const lead=cards.first();
          const caption=lead.locator('h3 a');
          assert.ok((await caption.textContent()).length >= 100);
          await lead.evaluate(node=>node.scrollIntoView({block:'center',behavior:'instant'}));
          const measurement = await lead.evaluate(card=>{
            const bounds=card.getBoundingClientRect(), title=card.querySelector('h3').getBoundingClientRect();
            return {height:bounds.height,titleHeight:title.height,clipped:Math.max(0,bounds.top-title.top,title.bottom-bounds.bottom),overflow:document.documentElement.scrollWidth-document.documentElement.clientWidth};
          });
          const links=await cards.evaluateAll(rows=>rows.map(card=>card.querySelectorAll('a[href]').length));
          if(name==='chromium' && js) await lead.screenshot({path:resolve(dir,`featured-${width}-${scheme}.png`), style:'[data-header],.mobile-bottom-nav { visibility:hidden !important }'});
          const row={name,width,js,scheme,...measurement,links,blockEntry,errors,writes}; results.push(row);
          if(measurement.clipped>1 || measurement.overflow>1 || links.some(count=>count!==1)) failures.push({name,width,js,measurement,links});
          const href=await caption.getAttribute('href');
          await caption.focus(); await caption.press('Enter');
          await page.waitForURL(url=>url.pathname===href); row.article=new URL(page.url()).pathname;
          await home();
          const search=page.locator('.renewed-search:visible').first().getByRole('searchbox');
          await search.fill('编辑 阅读'); await search.press('Enter');
          await page.waitForURL(url=>url.pathname==='/explore/'&&url.searchParams.get('q')==='编辑 阅读');
          row.search=new URL(page.url()).searchParams.get('q');
          assert.deepEqual(writes,[]); assert.deepEqual(errors,[]);
        } finally {await context.close();}
      }
    } finally { await browser.close(); }
  }
} finally {
  assert.equal((await fetch(fixture.url+'/fixture/style/classic',{method:'POST'})).status,204);
  await writeFile(resolve(dir,'renewed.json'),JSON.stringify({baseline,results,failures},null,2)+'\n');
}
if(!baseline) assert.deepEqual(failures,[]);
console.log(`${results.length} article and search trips, ${failures.length} layouts with clipping or duplicate links.`);
