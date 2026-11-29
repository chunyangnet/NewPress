const test=require('node:test');
const assert=require('node:assert/strict');
const browsers=require('playwright');
const {compile}=require('./helpers/typescript.cjs');
const code='var module={exports:{}};'+compile('frontend/shared/referrals.ts','cjs')+';module.exports.mountReferrals();';
const state=()=>({ok:true,enabled:true,invited:2,max_codes:10,daily_codes:3,min_age_days:0,verified_email:false,verified_phone:false,items:[{id:'code-1',code:'invite-1',url:'https://example.test/account/access/?invite=invite-1',used:2,max_uses:10,enabled:true,status:'active',expires_at:null}]});
const until=async fn=>{for(let i=0;i<200;i++){if(fn())return;await new Promise(resolve=>setTimeout(resolve,10));}throw Error('Expected a request');};

test('referral panel retains confirmed state and owns its pending requests',async t=>{
  const browser=await browsers[process.env.NEWPRESS_PUBLIC_BROWSER_ENGINE||'chromium'].launch();t.after(()=>browser.close());
  async function fixture(t,{hold=false,wrongOwner=false,malformed=false}={}){
    const context=await browser.newContext();t.after(()=>context.close());
    const page=await context.newPage();page.setDefaultTimeout(2500);
    const errors=[],writes=[];let pending,reads=0;
    page.on('pageerror',error=>errors.push(error.message));t.after(()=>assert.deepEqual(errors,[]));
    await context.route('**/*',async route=>{
      const request=route.request(),url=new URL(request.url());
      const json=value=>route.fulfill({json:value});
      if(url.pathname==='/api/v1/social/session')return json({authenticated:true,configured:true,id:wrongOwner?2:1,csrf_token:'token'});
      if(url.pathname==='/api/v1/social/referrals'){
        if(request.method()==='POST'){writes.push(request.postDataJSON());return json(malformed?{...state(),items:null}:state());}
        reads++;
        if(hold){pending=()=>json(state()).catch(()=>{});return;}
        return json(state());
      }
      if(url.pathname==='/referrals.js')return route.fulfill({contentType:'text/javascript',body:code});
      return route.fulfill({contentType:'text/html',body:'<!doctype html><main data-account-room data-account-user="1"><aside class="account-side"></aside></main><script src="/referrals.js"></script>'});
    });
    await page.goto('https://example.test/account/',{waitUntil:'load'});
    await until(()=>reads>0);
    return {page,writes,release:async()=>{await until(()=>pending);await pending();},input:page.locator('[data-referrals] input'),generate:page.getByRole('button',{name:'生成邀请码'}),status:page.locator('[data-referrals] [role=status]')};
  }
  await t.test('initial policy must finish loading before actions become available',async t=>{
    const f=await fixture(t,{hold:true});
    assert.equal(await f.generate.isDisabled(),true);
    await f.release();await f.input.waitFor();assert.equal(await f.generate.isEnabled(),true);
  });
  await t.test('malformed mutation receipts preserve the previous invitation list',async t=>{
    const f=await fixture(t,{malformed:true});await f.input.waitFor();const before=await f.input.inputValue();
    await f.generate.click();await until(()=>f.writes.length===1);
    await f.status.filter({hasText:/格式|确认/}).waitFor();
    assert.equal(await f.input.inputValue(),before);
    assert.equal(await f.generate.isDisabled(),true,'an uncertain mutation must be read back before another generate');
    await f.page.getByRole('button',{name:'刷新邀请'}).click();
    await f.status.filter({hasText:'已刷新'}).waitFor();assert.equal(await f.generate.isEnabled(),true);
    assert.equal(f.writes.length,1,'refresh does not replay generation');
  });
  await t.test('a different account session cannot generate on this page',async t=>{
    const f=await fixture(t,{wrongOwner:true});await f.input.waitFor();
    await f.generate.click();await f.status.filter({hasText:'登录状态已变化'}).waitFor();
    assert.equal(f.writes.length,0);assert.equal(await f.input.count(),0);assert.equal(await f.generate.isDisabled(),true);
  });
  await t.test('logout retires a delayed account read',async t=>{
    const f=await fixture(t,{hold:true});
    await f.page.evaluate(()=>document.dispatchEvent(new CustomEvent('chunnel:session',{detail:{authenticated:false}})));
    await f.release();await f.status.filter({hasText:'登录状态已变化'}).waitFor();
    assert.equal(await f.input.count(),0);assert.equal(await f.generate.isDisabled(),true);
  });
  await t.test('page restoration cannot reenable stale account actions',async t=>{
    const f=await fixture(t);await f.input.waitFor();
    await f.page.evaluate(()=>{window.dispatchEvent(new PageTransitionEvent('pagehide'));window.dispatchEvent(new PageTransitionEvent('pageshow',{persisted:true}));});
    assert.equal(await f.generate.isDisabled(),true);assert.equal(await f.input.count(),0);
  });
});
