// Use the existing isolated Go update fixture; no installation is submitted.
import assert from 'node:assert/strict';
import {readFile,writeFile} from 'node:fs/promises';
import {resolve} from 'node:path';
import {chromium,firefox,webkit} from 'playwright';

const directory=resolve(process.argv[2]);
const fixture=JSON.parse(await readFile(resolve(directory,'fixture.json'),'utf8'));
const engine=process.argv[3]||'chromium';
const browser=await ({chromium,firefox,webkit}[engine]).launch();
const context=await browser.newContext({viewport:{width:1440,height:1000},reducedMotion:'reduce'});
const page=await context.newPage();
const errors=[],writes=[],evidence=[];
page.on('pageerror',error=>errors.push(error.message));
page.setDefaultTimeout(10000);
let data=structuredClone(fixture.snapshot);
const base={configured:true,checking:false,busy:false,error:'',checked:'2026-11-29T01:00:00Z',installed:3,updates:1};
const plugin={...base,kind:'plugin',items:[{slug:'content-age',name:'内容时效',current:'1.0.0',target:'1.1.0',review_required:true}]};
const theme={...base,kind:'theme',items:[{slug:'chunnel',name:'Chunnel',current:'0.42.0',target:'0.43.0',review_required:false}]};
data.extensions=[plugin,theme];
await context.route('**/*',async route=>{
  const request=route.request(),url=new URL(request.url());
  if(url.origin!==fixture.url)return route.abort();
  if(!['GET','HEAD'].includes(request.method())){writes.push(url.pathname);return route.abort();}
  if(url.pathname==='/api/v1/admin/updates')return route.fulfill({contentType:'application/json',body:JSON.stringify(data)});
  return route.continue();
});
const note=text=>{evidence.push(text);console.log(engine+': '+text);};
const refresh=async()=>{await page.reload();await page.waitForFunction(()=>document.querySelector('[data-update-connection]')?.textContent.includes('实时同步'));};
const card=kind=>page.locator(`[data-update-extension-list] [data-kind="${kind}"]`);
try{
  await page.goto(fixture.login);
  await page.waitForFunction(()=>document.querySelector('[data-update-extension-list]')?.textContent.includes('内容时效'));
  assert.equal(await card('plugin').locator('li b').textContent(),'1.0.0 → 1.1.0');
  assert.equal(await card('plugin').locator('li small').textContent(),'需确认配置与权限');
  assert.equal(await card('theme').locator('li a').getAttribute('href'),'/admin/appearance/updates/#extension-chunnel');
  await card('plugin').locator('li a').focus();
  await page.waitForTimeout(5200);
  assert(await card('plugin').locator('li a').evaluate(element=>element===document.activeElement));
  note('Compatible versions and permission review are visible; polling preserves link focus.');
  await page.evaluate(()=>document.activeElement?.blur());

  for(const style of ['classic','liquid-glass']){
    for(const mode of ['light','dark']){
      for(const width of [1440,390]){
        await page.setViewportSize({width,height:width===390?844:1000});
        await page.evaluate(({style,mode})=>{document.documentElement.dataset.style=style;document.documentElement.dataset.theme=mode;},{style,mode});
        await page.evaluate(()=>scrollTo(0,0));
        await page.waitForTimeout(180);
        assert(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1),`${style}/${mode}/${width} overflow`);
        assert(await card('plugin').locator('a').last().isVisible());
        await page.screenshot({path:resolve(directory,`center-${engine}-${style}-${mode}-${width}.png`),fullPage:true});
      }
    }
  }
  note('Desktop and 390px layouts fit in classic/glass and light/dark appearances.');

  data.extensions=[{...plugin,error:'插件源连接超时，请稍后重试'},theme];
  await refresh();
  assert.equal(await card('plugin').locator('strong').textContent(),'需要核对');
  assert.equal(await card('theme').locator('strong').textContent(),'1 项可更新');
  note('A plugin catalog failure does not hide available theme updates.');

  data.extensions=[{...plugin,checking:true,busy:true},theme];
  data.revision='a'.repeat(64);data.available={version:'0.2.0',notes:'fixture'};data.managed=true;
  await refresh();
  await page.locator('[data-update-backup]').check();
  assert(await page.locator('[data-update-start]').isDisabled());
  assert.equal(await card('plugin').locator('strong').textContent(),'检查中');
  note('Core installation stays disabled while extension discovery owns the operation slot.');

  data.extensions=[{...plugin,checked:'0001-01-01T00:00:00Z',updates:0,items:[]},{...theme,configured:false,updates:0,items:[]}];
  await refresh();
  assert.equal(await card('plugin').locator('strong').textContent(),'待检查');
  assert.equal(await card('theme').locator('strong').textContent(),'待配置');
  note('Unconfigured and unchecked catalogs never claim to be current.');

  data.extensions=[{...plugin,items:[{...plugin.items[0],name:'<img src=x onerror="window.updateXSS=1">'}]},theme];
  await refresh();
  assert.equal(await card('plugin').locator('li a').textContent(),'<img src=x onerror="window.updateXSS=1">');
  assert.equal(await card('plugin').locator('img').count(),0);
  assert.equal(await page.evaluate(()=>window.updateXSS),undefined);
  await page.evaluate(()=>document.dispatchEvent(new CustomEvent('chunnel:session')));
  assert(await page.locator('[data-update-extensions]').isHidden());
  note('Catalog names render as text and session changes clear the extension overview.');

  assert.deepEqual(writes,[]);
  assert.deepEqual(errors,[]);
  await writeFile(resolve(directory,`center-${engine}-report.json`),JSON.stringify({engine,evidence,writes,errors},null,2));
} finally {
  await browser.close();
}
