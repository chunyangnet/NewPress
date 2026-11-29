const test=require('node:test');
const assert=require('node:assert/strict');
const browsers=require('playwright');
const {readFileSync}=require('node:fs');
const {compile}=require('./helpers/typescript.cjs');
const code=process.env.NEWPRESS_FRONTEND_VARIANT==='generated'?readFileSync('internal/coreui/assets/js/chunnel-list-navigation.js','utf8'):compile('frontend/shared/list-navigation.ts');
const markup=title=>`<!doctype html><title>${title}</title><input id="outside" aria-label="站内搜索"><main data-list-page="archive"><h1>${title}</h1><a id="filter" href="/categories/next/">下个分类</a><input type="search" name="q" aria-label="分类内搜索"></main>`;
test('public list navigation respects focus changes while a response is pending',async t=>{
  const browser=await browsers[process.env.NEWPRESS_PUBLIC_BROWSER_ENGINE||'chromium'].launch();t.after(()=>browser.close());
  for(const intent of ['outside','filter','q'])await t.test(intent,async t=>{
    const context=await browser.newContext();t.after(()=>context.close());const page=await context.newPage();page.setDefaultTimeout(4000);
    let held;
    await context.route('**/*',route=>{
      if(route.request().resourceType()==='fetch'){held=route;return;}
      return route.fulfill({contentType:'text/html',body:markup('原分类')});
    });
    await page.goto('https://example.test/categories/start/');
    await page.evaluate(()=>{window.ChunnelScroll={keep:fn=>fn(),remember(){},restore(){},error(){}};});
    await page.addScriptTag({content:code});
    await page.locator('#filter').focus();await page.locator('#filter').press('Enter');
    for(let i=0;!held&&i<200;i++)await new Promise(resolve=>setTimeout(resolve,10));assert.ok(held);
    const target=intent==='q'?'input[name=q]':'#'+intent;
    if(intent!=='filter'){await page.locator(target).focus();await page.locator(target).fill('继续输入');}
    await held.fulfill({contentType:'text/html',body:markup('新分类')});
    await page.locator('h1').filter({hasText:'新分类'}).waitFor();
    assert.equal(await page.locator(target).evaluate(node=>node===document.activeElement),true);
    if(intent!=='filter')assert.equal(await page.locator(target).inputValue(),'继续输入');
  });
});
