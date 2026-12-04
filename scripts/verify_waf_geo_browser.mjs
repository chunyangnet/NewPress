// Real Go fixture with synthetic cached answers, never external API mocks in the UI.
import assert from 'node:assert/strict';
import {readFile,writeFile} from 'node:fs/promises';
import {resolve} from 'node:path';
import {chromium} from 'playwright';

const directory=resolve(process.argv[2]);
const fixture=JSON.parse(await readFile(resolve(directory,'fixture.json'),'utf8'));
const browser=await chromium.launch();
const context=await browser.newContext({viewport:{width:1512,height:1120}});
const page=await context.newPage();
const errors=[],external=[],checks=[];
page.on('pageerror',e=>errors.push(e.message));
page.on('request',r=>{if(!r.url().startsWith(fixture.base)&&!r.url().startsWith('blob:')&&!r.url().startsWith('data:'))external.push(r.url());});
const query=async ip=>{
 await page.getByRole('textbox',{name:'查询公网 IP',exact:true}).fill(ip);
 await page.getByRole('button',{name:'查询归属地',exact:true}).click();
 await page.locator('.waf-geo-lookup .waf-geo-evidence').waitFor();
 return page.locator('.waf-geo-lookup .waf-geo-evidence');
};
const capture=async name=>{
 await page.locator('.admin-topbar').evaluate(el=>el.style.visibility='hidden');
 try{await page.locator('.waf-geo-lookup').screenshot({path:resolve(directory,name),animations:'disabled'});}
 finally{await page.locator('.admin-topbar').evaluate(el=>el.style.removeProperty('visibility'));}
};
let passed=false;
try {
 await page.goto(fixture.base+fixture.login);
 await page.getByRole('tab',{name:'访问控制',exact:true}).click();
 await page.locator('.waf-geo-lookup').waitFor();
 assert.equal(await page.locator('.admin-brand-mark img').count(),1);
 assert.equal(await page.locator('#newpress-waf svg').count(),0);
 const shell=()=>page.evaluate(()=>['.admin-sidebar','.admin-topbar','.admin-brand-mark','.admin-main','.admin-shell'].map(selector=>{const el=document.querySelector(selector);if(!el)return [selector,null];const s=getComputedStyle(el);return [selector,...['width','height','padding','margin','backgroundColor','color','fontSize','display','gridTemplateColumns'].map(k=>s[k])];}));
 const before=await shell();
 await page.evaluate(()=>[...document.querySelectorAll('link[rel=stylesheet]')].filter(el=>el.href.includes('newpress-waf')).forEach(el=>el.disabled=true));
 const without=await shell();
 await page.evaluate(()=>[...document.querySelectorAll('link[rel=stylesheet]')].filter(el=>el.href.includes('newpress-waf')).forEach(el=>el.disabled=false));
 // Main height depends on its contents; retain chrome and geometry checks.
 assert.deepEqual(without.filter(v=>v[0]!=='.admin-main'&&v[0]!=='.admin-shell'),before.filter(v=>v[0]!=='.admin-main'&&v[0]!=='.admin-shell'));
 let result=await query('9.9.9.9');
 assert.match(await result.innerText(),/95/);
 assert.match(await result.innerText(),/3 \/ 3 个有效结果一致/);
 assert.equal(await result.locator('.waf-geo-sources>div').count(),3);
 assert.match(await result.innerText(),/缓存结果/);
 await capture('waf-geo-light.png');
 checks.push('Three cached provider results, country confidence and provenance render through the real API.');
 result=await query('9.9.9.10');
 assert.match(await result.innerText(),/来源存在分歧/);
 assert.match(await result.locator('.waf-geo-result-head strong').innerText(),/未定位/);
 assert.match(await result.innerText(),/德国/);
 await capture('waf-geo-conflict.png');
 result=await query('9.9.9.11');assert.match(await result.innerText(),/暂未查到/);assert.match(await result.innerText(),/接口冷却中/);
 result=await query('127.0.0.1');assert.match(await result.innerText(),/非公网地址/);assert.equal(await result.locator('.waf-geo-sources>div').count(),0);
 result=await query('8.8.8.8');assert.match(await result.innerText(),/手动映射/);assert.match(await result.innerText(),/不计分/);
 checks.push('Ties stay unlocated; unavailable, private and manual override states are explicit.');
 await page.getByRole('tab',{name:/^事件日志/}).click();
 await page.getByRole('searchbox',{name:'搜索安全事件'}).fill('9.9.9.9');
 await page.locator('.waf-events-table').getByRole('button',{name:'详情'}).first().click();
 await page.locator('.waf-detail[open] .waf-geo-evidence').waitFor();
 assert.match(await page.locator('.waf-detail .waf-geo-evidence').innerText(),/95/);
 await page.locator('.waf-detail').screenshot({path:resolve(directory,'waf-geo-event.png'),animations:'disabled'});
 await page.getByRole('button',{name:'关闭详情'}).click();
 const exported=await context.request.get(fixture.base+'/api/v1/admin/plugins/waf/export?q=9.9.9.9');
 assert.equal(exported.status(),200);const csv=await exported.text();assert.match(csv,/国家置信度评分/);assert.match(csv,/,US,resolved,95,3,3/);
 checks.push('Event drawer and CSV include the actual attribution and confidence.');
 await page.getByRole('tab',{name:'访问控制',exact:true}).click();await query('9.9.9.9');
 await page.getByRole('button',{name:'深色模式',exact:true}).click();
 await page.waitForFunction(()=>document.documentElement.dataset.theme==='dark');
 await capture('waf-geo-dark.png');
 await page.getByRole('button',{name:'浅色模式',exact:true}).click();
 for(const width of [390,768,1024]){
  await page.setViewportSize({width,height:1000});
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth),false,`overflow at ${width}`);
 }
 await page.setViewportSize({width:390,height:844});await capture('waf-geo-mobile.png');
 await page.setViewportSize({width:1512,height:1120});
 await page.getByRole('checkbox',{name:'启用 IP 自动定位'}).uncheck();
 await page.getByRole('checkbox',{name:'使用 country.is'}).uncheck();
 assert.equal(await page.getByRole('button',{name:'查询归属地',exact:true}).isDisabled(),true);
 await page.getByRole('button',{name:'保存策略',exact:true}).click();
 await page.getByText('防护策略已保存，后续请求将使用新配置。',{exact:true}).waitFor();
 const status=await (await context.request.get(fixture.base+'/api/v1/admin/plugins/waf/status')).json();
 assert.equal(status.settings.geo_lookup.enabled,false);assert.deepEqual(status.settings.geo_lookup.providers,['freeipapi','ipwhois']);
 result=await query('9.9.9.9');assert.match(await result.innerText(),/自动查询已关闭/);
 await page.evaluate(()=>document.dispatchEvent(new Event('chunnel:session')));
 await page.getByText('登录或权限已变化',{exact:true}).waitFor();
 assert.equal(await page.locator('.waf-geo-evidence').count(),0);
 checks.push('Original shell, light/dark themes, 390/768/1024px layouts, provider settings and session clearing pass.');
 assert.deepEqual(errors,[]);assert.deepEqual(external,[]);passed=true;
} finally {
 await writeFile(resolve(directory,'geo-result.json'),JSON.stringify({passed,errors,external,checks},null,2));
 await browser.close();
}
