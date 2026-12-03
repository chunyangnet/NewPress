const test=require('node:test'),assert=require('node:assert/strict');
const {readFileSync}=require('node:fs'),browsers=require('playwright');
const {compile,loadNativeModule}=require('./helpers/typescript.cjs');
const contracts=require('./fixtures/ai-admin-contracts.json');
const {usageReport}=loadNativeModule('frontend/shared/ai-usage-data.ts');
const code=process.env.NEWPRESS_FRONTEND_VARIANT==='generated'?readFileSync('internal/coreui/assets/js/chunnel-ai-usage.js','utf8'):compile('frontend/core/ai-usage.ts');
const rows=[
 ...Array.from({length:30},(_,i)=>({sequence:300-i,provider_id:'alpha',provider:'接口 A',model:'alpha-model',kind:'text',status:'success',day:'2026-11-27'})),
 ...Array.from({length:40},(_,i)=>({sequence:400-i,provider_id:'beta',provider:'接口 B',model:'beta-model',kind:'image',status:'error',day:'2026-11-26'})),
 ...Array.from({length:10},(_,i)=>({sequence:100-i,provider_id:'beta',provider:'接口 B',model:'beta-model',kind:'image',status:'error',day:'2026-11-26'})),
].map(row=>({...structuredClone(contracts.usage_second.records[0]),...row,id:`fixture-${row.sequence}`,at:row.day+'T12:00:00+08:00'})).sort((a,b)=>b.sequence-a.sequence);
function reportFor(params){
 const report=structuredClone(contracts.usage_empty);
 report.start=params.get('start')||'2026-10-29';report.end=params.get('end')||report.today;report.config.charts=false;
 report.providers=['alpha','beta'].map(id=>({id,name:'接口 '+id,models:[id+'-model'],balance:false}));
 const matching=rows.filter(row=>row.day>=report.start&&row.day<=report.end&&['provider','model','kind','status'].every(key=>!params.get(key)||row[key==='provider'?'provider_id':key]===params.get(key)));
 const candidates=matching.filter(row=>!params.get('before')||row.sequence<Number(params.get('before')));
 report.records=candidates.slice(0,25);report.next=candidates.length>25?report.records.at(-1).sequence:0;report.retained=matching.length;
 report.totals.requests=matching.length;report.totals.success=matching.filter(row=>row.status==='success').length;report.totals.errors=matching.length-report.totals.success;
 usageReport(report,params);return report;
}
const markup=readFileSync('internal/coreui/templates/admin-ai-usage.html','utf8')
 .replace('{{.Admin.CSRFToken}}','fixture-csrf').replace('{{.Admin.Current}}','ai-requests').replace('{{.Admin.Principal.UserID}}','1')
 .replace('{{if and (.Admin.Can "settings:manage") (not .Admin.ReadOnly)}}true{{else}}false{{end}}','true').replace(/{{[\s\S]*?}}/g,'');
const until=async condition=>{for(let i=0;!condition()&&i<250;i++)await new Promise(resolve=>setTimeout(resolve,10));assert.ok(condition(),'expected intercepted request');};
async function fixture(t,{ignoreAbort=false}={}){
 const browser=await browsers[process.env.NEWPRESS_PUBLIC_BROWSER_ENGINE||'chromium'].launch();t.after(()=>browser.close());
 const context=await browser.newContext(),page=await context.newPage(),calls=[],queue=[],errors=[];
 page.setDefaultTimeout(4000);page.on('pageerror',error=>errors.push(error.message));t.after(()=>assert.deepEqual(errors,[]));
 if(ignoreAbort)await page.addInitScript(()=>{const native=window.fetch;window.fetch=(input,options)=>native(input,{...options,signal:undefined});});
 await context.route('**/*',route=>{
  const request=route.request(),url=new URL(request.url());
  if(request.resourceType()==='document')return route.fulfill({contentType:'text/html; charset=utf-8',body:'<!doctype html><meta charset="utf-8">'+markup});
  if(url.pathname==='/api/v1/admin/ai/usage'&&request.method()==='GET'){
   const params=url.searchParams,entry={params:Object.fromEntries(params),release:(status=200)=>route.fulfill(status===200?{json:reportFor(params)}:{status,json:{error:{message:'统计暂不可用'}}})};calls.push(entry);
   const mode=queue.shift();if(mode==='hold')return;if(mode==='fail')return entry.release(503);return entry.release();
  }
  return route.abort();
 });
 await page.goto('https://example.test/admin/analytics/ai/requests/');await page.addScriptTag({content:code});
 const settled=()=>page.waitForFunction(()=>!document.querySelector('[data-ai-usage]').classList.contains('is-loading'));
 await until(()=>calls.length===1);await settled();
 const field=name=>page.locator(`[data-aiu-${name}]`),visibleRows=()=>field('rows').locator('tr td:first-child').evaluateAll(cells=>cells.map(cell=>cell.title));
 const request=async(action,mode)=>{const index=calls.length;if(mode)queue.push(mode);await action();await until(()=>calls.length===index+1);if(mode!=='hold')await settled();return calls[index];};
 const click=(name,mode)=>request(()=>field(name).click(),mode);
 const submit=mode=>request(()=>field('filters').getByRole('button',{name:'筛选',exact:true}).click(),mode);
 return{page,calls,field,visibleRows,settled,request,click,submit};
}
const edits={
 provider:async f=>f.field('provider').selectOption('beta'),
 model:async f=>f.field('model').fill('beta-model'),
 kind:async f=>f.field('kind').selectOption('image'),
 status:async f=>f.field('status').selectOption('error'),
 start:async f=>{await f.field('range').selectOption('custom');await f.field('start').fill('2026-11-26');},
 end:async f=>{await f.field('range').selectOption('custom');await f.field('end').fill('2026-11-26');},
};
for(const direction of ['next','prev'])test(`AI ${direction} starts changed filters at their first cursor`,async t=>{
 for(const [key,edit]of Object.entries(edits))await t.test(key,async t=>{
  const f=await fixture(t);if(direction==='prev'){await f.click('next');await f.click('next');}await edit(f);
  const call=await f.click(direction);
  assert.equal(call.params.before,undefined,'a different filter has no inherited cursor');
  assert.match(await f.field('page-info').textContent(),/^第 1 页/);
  const expected=reportFor(new URLSearchParams(call.params));assert.deepEqual(await f.visibleRows(),expected.records.map(row=>row.id));
  assert.equal(await f.field('prev').isDisabled(),true);
 });
});
test('AI unchanged pagination and automatic/custom ranges retain their own history',async t=>{
 const f=await fixture(t),first=await f.visibleRows();
 const second=await f.click('next');assert.equal(second.params.before,'376');assert.match(await f.field('page-info').textContent(),/^第 2 页/);
 const third=await f.click('next');assert.equal(third.params.before,'291');assert.match(await f.field('page-info').textContent(),/^第 3 页/);
 const previous=await f.click('prev');assert.equal(previous.params.before,'376');
 const restored=await f.click('prev');assert.equal(restored.params.before,undefined);assert.deepEqual(await f.visibleRows(),first);
 const weekly=await f.request(()=>f.field('range').selectOption('7'));assert.deepEqual(weekly.params,{start:'2026-11-21',end:'2026-11-27'});assert.match(await f.field('page-info').textContent(),/^第 1 页/);
 await f.click('next');await f.field('range').selectOption('custom');await f.field('start').fill('2026-11-26');await f.field('end').fill('2026-11-26');
 const custom=await f.click('prev');assert.deepEqual(custom.params,{start:'2026-11-26',end:'2026-11-26'});assert.match(await f.field('page-info').textContent(),/^第 1 页/);
 const customNext=await f.click('next');assert.equal(customNext.params.before,'376');assert.match(await f.field('page-info').textContent(),/^第 2 页/);
});
test('AI failed pagination retains the displayed cursor and can retry without losing history',async t=>{
 const f=await fixture(t);await f.click('next');const prior=await f.visibleRows(),pageInfo=await f.field('page-info').textContent();
 const failed=await f.click('next','fail');assert.deepEqual(await f.visibleRows(),prior);assert.equal(await f.field('page-info').textContent(),pageInfo);assert.match(await f.field('notice').textContent(),/上次成功结果/);
 assert.equal(await f.field('next').isDisabled(),false);assert.equal(await f.field('prev').isDisabled(),false);
 const retry=await f.click('next');assert.equal(retry.params.before,failed.params.before);assert.match(await f.field('page-info').textContent(),/^第 3 页/);
 await f.click('prev');assert.deepEqual(await f.visibleRows(),prior);
 await f.field('provider').selectOption('beta');const rejectedFilter=await f.click('prev','fail');assert.equal(rejectedFilter.params.before,undefined);assert.deepEqual(await f.visibleRows(),prior);
 const recovered=await f.click('prev');assert.equal(recovered.params.before,undefined);assert.equal(recovered.params.provider,'beta');assert.match(await f.field('page-info').textContent(),/^第 1 页/);
});
test('AI failed previous page retains its history until the retry succeeds',async t=>{
 const f=await fixture(t);await f.click('next');await f.click('next');const prior=await f.visibleRows();
 const failed=await f.click('prev','fail');assert.equal(failed.params.before,'376');assert.deepEqual(await f.visibleRows(),prior);assert.match(await f.field('page-info').textContent(),/^第 3 页/);
 assert.equal(await f.field('prev').isDisabled(),false);
 const retry=await f.click('prev');assert.equal(retry.params.before,failed.params.before);assert.match(await f.field('page-info').textContent(),/^第 2 页/);
 const first=await f.click('prev');assert.equal(first.params.before,undefined);assert.match(await f.field('page-info').textContent(),/^第 1 页/);
});
test('AI edits during a held page request keep the prior report until current filters are submitted',async t=>{
 const f=await fixture(t),prior=await f.visibleRows(),pending=await f.click('next','hold');
 await f.field('model').fill('beta-model');await pending.release();await f.settled();
 assert.deepEqual(await f.visibleRows(),prior);assert.match(await f.field('page-info').textContent(),/^第 1 页/);assert.equal(await f.field('model').inputValue(),'beta-model');assert.match(await f.field('notice').textContent(),/筛选.*更改/);
 const latest=await f.click('next');assert.equal(latest.params.before,undefined);assert.equal(latest.params.model,'beta-model');assert.match(await f.field('page-info').textContent(),/^第 1 页/);
});
for(const oldStatus of [200,401,403])test(`AI late ${oldStatus} cannot replace or retire a newer filtered report`,async t=>{
 const f=await fixture(t,{ignoreAbort:true}),old=await f.click('next','hold');
 await f.field('status').selectOption('error');await f.submit();const latest=await f.visibleRows();
 await old.release(oldStatus);await f.page.evaluate(()=>new Promise(resolve=>setTimeout(resolve,30)));
 assert.deepEqual(await f.visibleRows(),latest);assert.match(await f.field('page-info').textContent(),/^第 1 页/);assert.equal(await f.field('status').inputValue(),'error');assert.equal(await f.field('refresh').isDisabled(),false);
 const next=await f.click('next');assert.equal(next.params.status,'error');assert.equal(next.params.before,'376');
});
test('AI automatic range changes supersede a held page and keep their own first cursor',async t=>{
 const f=await fixture(t,{ignoreAbort:true});await f.click('next');const old=await f.click('next','hold');
 const weekly=await f.request(()=>f.field('range').selectOption('7')),latest=await f.visibleRows();
 assert.deepEqual(weekly.params,{start:'2026-11-21',end:'2026-11-27'});assert.match(await f.field('page-info').textContent(),/^第 1 页/);
 await old.release();await f.page.evaluate(()=>new Promise(resolve=>setTimeout(resolve,30)));
 assert.deepEqual(await f.visibleRows(),latest);assert.match(await f.field('period').textContent(),/^2026-11-21 — 2026-11-27/);
 const next=await f.click('next');assert.deepEqual(next.params,{start:'2026-11-21',end:'2026-11-27',before:'376'});
});
test('AI synthetic pagehide retires pending pagination without restoring private rows',async t=>{
 const f=await fixture(t,{ignoreAbort:true}),old=await f.click('next','hold');
 await f.page.evaluate(()=>window.dispatchEvent(new PageTransitionEvent('pagehide',{persisted:true})));
 await old.release();await f.page.evaluate(()=>new Promise(resolve=>setTimeout(resolve,30)));
 assert.deepEqual(await f.visibleRows(),[]);assert.equal(await f.field('refresh').isDisabled(),true);assert.equal(await f.field('next').isDisabled(),true);assert.match(await f.field('notice').textContent(),/重新载入/);
 const count=f.calls.length;await f.field('filters').evaluate(form=>form.dispatchEvent(new Event('submit',{bubbles:true,cancelable:true})));
 await f.page.evaluate(()=>new Promise(resolve=>setTimeout(resolve,30)));assert.equal(f.calls.length,count);
});
