// Runs against the existing isolated Go fixture; mutations are intercepted.
import assert from 'node:assert/strict';
import {readFile,writeFile} from 'node:fs/promises';
import {resolve} from 'node:path';
import {chromium,firefox,webkit} from 'playwright';

const directory=resolve(process.argv[2]);
const fixture=JSON.parse(await readFile(resolve(directory,'fixture.json'),'utf8'));
const engine=process.argv[3]||'chromium';
const browser=await ({chromium,firefox,webkit}[engine]).launch();
const context=await browser.newContext({viewport:{width:1440,height:1000},reducedMotion:'reduce'});
const page=await context.newPage(),errors=[],writes=[];
page.on('pageerror',error=>errors.push(error.message));
page.setDefaultTimeout(10000);
let history={policy:{backups:3,releases:3},revision:'a'.repeat(64),bytes:3000,reclaimable:1000,items:[
  {id:'backup:'+'a'.repeat(32),kind:'backup',version:'1.0.0 → 1.1.0',bytes:2000,created_at:new Date().toISOString(),protected:'最近一次可恢复备份'},
  {id:'backup:'+'b'.repeat(32),kind:'backup',version:'<img src=x onerror=alert(1)>',bytes:1000,created_at:new Date(Date.now()-86400000).toISOString(),protected:''},
]};
let expired=false;
await context.route('**/*',async route=>{
  const req=route.request(),url=new URL(req.url());
  if(url.origin!==fixture.url)return route.abort();
  if(url.pathname.startsWith('/api/v1/admin/updates/history')){
    if(expired)return route.fulfill({status:401,json:{error:{code:'auth.required',message:'请重新登录'}}});
    if(req.method()!=='GET'){
      const body=req.postDataJSON();writes.push({path:url.pathname,body});
      assert(req.headers()['x-csrf-token']);
      if(url.pathname.endsWith('/policy')){assert.equal(body.revision,history.revision);history.policy={backups:body.backups,releases:body.releases};history.revision='b'.repeat(64);}
      else if(url.pathname.endsWith('/cleanup')){
        assert.equal(body.id,'backup:'+'b'.repeat(32));history.items=history.items.filter(item=>item.id!==body.id);history.bytes=2000;history.reclaimable=0;
      }
    }
    return route.fulfill({json:history});
  }
  if(!['GET','HEAD'].includes(req.method()))throw new Error('unexpected mutation '+url.pathname);
  return route.continue();
});
try{
  await page.goto(fixture.login);
  await page.locator('[data-update-history] summary').click();
  await page.waitForFunction(()=>document.querySelectorAll('[data-history-list] li').length===2);
  assert.equal(await page.locator('[data-history-list] button').count(),1);
  assert.equal(await page.locator('[data-history-list] img').count(),0);
  assert.match(await page.locator('[data-history-summary]').textContent(),/可手动释放/);
  await page.locator('[data-history-backups]').fill('2');
  await page.locator('[data-history-releases]').fill('4');
  await page.locator('[data-history-save]').click();
  await page.waitForFunction(()=>document.querySelector('[data-history-message]').textContent.includes('已保存'));
  assert.deepEqual(history.policy,{backups:2,releases:4});
  assert.equal(writes.length,1);
  for(const width of [1440,390]){
    await page.setViewportSize({width,height:1000});
    await page.locator('[data-update-history]').scrollIntoViewIfNeeded();
    assert(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1),'history overflows viewport');
    await page.screenshot({path:resolve(directory,`history-${engine}-${width}.png`),fullPage:true});
  }
  page.once('dialog',dialog=>dialog.dismiss());
  await page.locator('[data-history-list] button').click();
  assert.equal(writes.length,1,'cancelled deletion wrote to server');
  page.once('dialog',dialog=>dialog.accept());
  await page.locator('[data-history-list] button').click();
  await page.waitForFunction(()=>document.querySelectorAll('[data-history-list] li').length===1);
  assert.equal(writes.length,2);
  assert.equal(await page.locator('[data-history-list] button').count(),0);
  expired=true;
  await page.locator('[data-history-refresh]').click();
  await page.waitForFunction(()=>document.querySelector('[data-history-fields]').disabled&&document.querySelectorAll('[data-history-list] li').length===0);
  assert.equal(await page.locator('[data-history-list] li').count(),0,'private rows survived session expiry');
  assert.deepEqual(errors,[]);
  await writeFile(resolve(directory,`history-${engine}.json`),JSON.stringify({passed:true,scenarios:7,writes:writes.length,errors},null,2));
  console.log(`${engine}: history occupancy, protection, escaped text, retention, deletion confirmation, responsive layout and expired session passed`);
}finally{await browser.close();}
