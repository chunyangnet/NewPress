const test=require('node:test'),assert=require('node:assert/strict'),{readFileSync}=require('node:fs');
const browsers=require('playwright'),{compile,loadNativeModule}=require('./helpers/typescript.cjs');
const sample=require('./fixtures/storage-import-projections.json');
const storage=loadNativeModule('frontend/shared/object-storage-data.ts');
const code=process.env.NEWPRESS_FRONTEND_VARIANT==='generated'?readFileSync('internal/coreui/assets/js/chunnel-object-storage.js','utf8'):compile('frontend/core/object-storage.ts');

async function fixture(t,conditions){
 const browser=await browsers[process.env.NEWPRESS_PUBLIC_BROWSER_ENGINE||'chromium'].launch();t.after(()=>browser.close());
 const context=await browser.newContext(),page=await context.newPage();page.setDefaultTimeout(4000);
 const state=structuredClone(sample.snapshot);state.enabled=false;
 if(conditions!==undefined)for(const profiles of [state.settings.profiles,state.settings.profile_views])profiles[0].file_conditions=conditions;
 const errors=[],requests=[],fileRequests=[],fileActions=[],fileState={files:[],next:''};page.on('pageerror',error=>errors.push(error.message));t.after(()=>assert.deepEqual(errors,[]));
 // Keep the production editor markup. Only Go-rendered values and unrelated
 // template calls are supplied by this synthetic, fully intercepted page.
 const escape=value=>JSON.stringify(value).replaceAll('&','&amp;').replaceAll('"','&quot;');
 const markup=readFileSync('internal/coreui/templates/admin-object-storage.html','utf8')
  .replace('{{.ObjectStorage.StateJSON}}',escape(state)).replace('{{.Admin.ReadOnly}}','false')
  .replace('{{.Admin.Principal.UserID}}','0').replace('{{.Admin.CSRFToken}}','fixture-csrf')
  .replaceAll('{{if .Admin.ReadOnly}}disabled{{end}}','')
  .replace(/{{template "admin-savebar"[^}]*}}/g,'<div data-admin-savebar><button type="submit" form="object-storage-form" data-admin-save>保存</button><button type="button" data-admin-discard>放弃</button><span data-save-state></span></div>')
  .replace(/{{[\s\S]*?}}/g,'');
 await context.route('**/*',route=>{
  const request=route.request(),url=new URL(request.url());
  if(request.resourceType()==='document')return route.fulfill({contentType:'text/html',body:markup});
  if(url.pathname.endsWith('/records'))return route.fulfill({json:{records:[],total:0,page:1,pages:1}});
  if(url.pathname.endsWith('/settings')&&request.method()==='PUT'){requests.push({route,body:request.postDataJSON(),headers:request.headers()});return;}
  if(url.pathname.endsWith('/files/action')&&request.method()==='POST'){fileActions.push({route,body:request.postDataJSON(),headers:request.headers()});return;}
  if(url.pathname.endsWith('/files')&&request.method()==='GET'){fileRequests.push(Object.fromEntries(url.searchParams));return route.fulfill({json:structuredClone(fileState)});}
  return route.abort();
 });
 await page.goto('https://example.test/admin/plugins/object-storage/');await page.addScriptTag({content:code});
 assert.equal(await page.locator('[data-profile-field="file_conditions"]').count(),1,'the advanced editor exposes the explicit service contract');
 await page.locator('[data-storage-editor] details summary').click();
 const field=page.locator('[data-profile-field="file_conditions"]');
 const respond=async index=>{
  const request=requests[index],settings=storage.normalizedStorage(request.body.settings);
  settings.profile_views=settings.profiles.map(p=>({...p,secret_saved:!['webdav','cloudreve'].includes(p.provider),password_saved:['webdav','cloudreve'].includes(p.provider),token_saved:false}));
  await request.route.fulfill({json:{ok:true,settings}});
  await page.waitForFunction(()=>document.querySelector('[data-storage-form]').getAttribute('aria-busy')==='false');
 };
 const save=async count=>{
  await page.locator('[data-admin-save]').click();
  for(let i=0;requests.length<count&&i<200;i++)await new Promise(resolve=>setTimeout(resolve,10));
  assert.equal(requests.length,count);
 };
 return{page,field,requests,save,respond,fileState,fileRequests,fileActions};
}

test('storage editor saves declarations and preserves an edit made while saving',async t=>{
 const f=await fixture(t);assert.equal(await f.field.inputValue(),'');assert.equal(await f.page.locator('[data-admin-save]').isDisabled(),true);
 await f.field.selectOption('create-delete');await f.save(1);
 assert.equal(f.requests[0].body.settings.profiles[0].file_conditions,'create-delete');assert.equal(f.requests[0].body.expected_user_id,0);assert.equal(f.requests[0].headers['x-csrf-token'],'fixture-csrf');
 await f.field.selectOption('create');await f.respond(0);
 assert.equal(await f.field.inputValue(),'create');assert.equal(await f.page.locator('[data-admin-save]').isDisabled(),false);
 await f.save(2);assert.equal(f.requests[1].body.settings.profiles[0].file_conditions,'create');await f.respond(1);
 assert.equal(await f.field.inputValue(),'create');assert.equal(await f.page.locator('[data-admin-save]').isDisabled(),true);
});

test('provider changes reset declarations and expose only applicable choices',async t=>{
 const f=await fixture(t,'create-delete');
 for(const [provider,allowed] of [
  ['oss',['','create']],['cos',['','create']],['r2',['','create']],
  ['qiniu',['']],['cloudreve',['']],['s3',['','create','create-delete']],
  ['webdav',['','create','create-delete']],['s3-compatible',['','create','create-delete']],
 ]){
  await f.page.locator('[data-profile-field="provider"]').selectOption(provider);
  assert.equal(await f.field.inputValue(),'');
  assert.deepEqual(await f.field.locator('option').evaluateAll(options=>options.filter(option=>!option.disabled&&!option.hidden).map(option=>option.value)),allowed);
  if(provider==='oss'||provider==='cos'){
   assert.match(await f.field.locator('option[value="create"]').textContent(),/传输期间保持桶版本控制关闭/);
   const help=await f.page.locator('[data-storage-file-conditions-help]').textContent();
   assert.match(help,/自动模式不允许创建目标文件/);assert.match(help,/已启用、已暂停或无法确认时拒绝创建/);
  }else assert.equal(await f.field.locator('option[value="create"]').textContent(),'服务已确认支持禁止覆盖');
  if(provider==='webdav'){
   const help=await f.page.locator('[data-storage-file-conditions-help]').textContent();
   assert.match(help,/自动模式不允许创建目标文件/);assert.match(help,/实际执行禁止覆盖条件/);
   assert.match(help,/DELETE 会执行 If-Match 条件/);assert.match(help,/仅有 MOVE \/ DELETE 方法不足以证明/);
  }
  await f.field.selectOption(allowed.at(-1));
 }
});

test('cloning retains the service declaration while a new connection starts in automatic mode',async t=>{
 const f=await fixture(t,'create-delete');
 await f.page.locator('[data-storage-copy]').click();assert.equal(await f.field.inputValue(),'create-delete');
 assert.equal(await f.page.locator('[data-profile-field="secret_key"]').inputValue(),'');
 await f.page.locator('[data-storage-add]').click();assert.equal(await f.field.inputValue(),'');
 await f.page.locator('[data-profile-select="archive"]').click();assert.equal(await f.field.inputValue(),'create-delete');
});

const cloudFile=(key,size=7)=>({key,size,directory:false,managed:false});
async function startFileAction(f,action){
 f.fileState.files=[cloudFile('media/source.txt')];
 await f.page.locator('[data-cloud-profile]').selectOption('archive');
 await f.page.locator('[data-cloud-files]').getByRole('button',{name:action==='move'?'移动 / 重命名':'复制',exact:true}).click();
 await f.page.locator('[data-cloud-target]').fill('media/target.txt');
 await f.page.locator('[data-cloud-dialog] button[value="confirm"]').click();
 for(let i=0;f.fileActions.length<1&&i<200;i++)await new Promise(resolve=>setTimeout(resolve,10));
 assert.equal(f.fileActions.length,1);
 const request=f.fileActions[0];
 assert.deepEqual(request.body,{action,profile:'archive',key:'media/source.txt',target:'media/target.txt',target_profile:'archive',expected_version:sample.snapshot.settings.version,expected_user_id:0});
 assert.equal(request.headers['x-csrf-token'],'fixture-csrf');
 return request;
}

for(const [action,code,message] of [
 ['move','storage.move_incomplete','目标已复制；来源已变化，已停止删除，移动未完成，请刷新后核对'],
 ['copy','storage.target_exists','目标文件已存在，未覆盖，请刷新后核对'],
])test(`confirmed ${code} refreshes the file list and retains the error`,async t=>{
 const f=await fixture(t,'create-delete'),request=await startFileAction(f,action);
 f.fileState.files=[cloudFile('media/source.txt',13),cloudFile('media/target.txt')];
 await request.route.fulfill({status:409,json:{error:{code,message}}});
 await f.page.waitForFunction(message=>document.querySelector('[data-cloud-status]').textContent===message,message);
 assert.equal(f.fileRequests.length,2);
 assert.deepEqual(f.fileRequests[1],{profile:'archive',key:'media/',version:String(sample.snapshot.settings.version),token:''});
 assert.deepEqual(await f.page.locator('[data-cloud-files] tr td:first-child').allTextContents(),['source.txt','target.txt']);
 assert.equal(await f.page.locator('[data-cloud-files] tr').first().locator('td').nth(1).textContent(),'13 B');
 assert.equal(await f.page.locator('[data-cloud-status]').textContent(),message);
 assert.doesNotMatch(await f.page.locator('[data-cloud-status]').textContent(),/文件操作完成/);
 assert.equal(await f.page.locator('[data-cloud-upload]').isDisabled(),false);
 assert.doesNotMatch(await f.page.locator('[data-save-state]').textContent(),/操作结果待核对/);
 assert.equal(f.fileActions.length,1);
});

test('uncertain move keeps writes locked while manual file reads do not retry the mutation',async t=>{
 const f=await fixture(t,'create-delete'),request=await startFileAction(f,'move');
 const message='目标已复制；来源删除结果未确认，移动未完成，请刷新后核对';
 await request.route.fulfill({status:502,json:{error:{code:'storage.move_incomplete',message}}});
 await f.page.waitForFunction(()=>document.querySelector('[data-cloud-status]').textContent.includes('未能确认操作结果'));
 assert.equal(f.fileRequests.length,1);assert.equal(f.fileActions.length,1);
 assert.match(await f.page.locator('[data-cloud-status]').textContent(),/不会自动重复操作/);
 assert.ok((await f.page.locator('[data-cloud-status]').textContent()).includes(message));
 for(const selector of ['[data-cloud-upload]','[data-admin-save]','[data-storage-add]'])assert.equal(await f.page.locator(selector).isDisabled(),true);
 assert.equal(await f.page.locator('[data-cloud-files] [data-cloud-operation]').evaluateAll(buttons=>buttons.every(button=>button.disabled)),true);
 assert.match(await f.page.locator('[data-save-state]').textContent(),/操作结果待核对/);
 assert.equal(await f.page.locator('[data-cloud-open]').isDisabled(),false);
 f.fileState.files=[cloudFile('media/source.txt',13),cloudFile('media/target.txt')];
 await f.page.locator('[data-cloud-open]').click();
 await f.page.waitForFunction(()=>document.querySelector('[data-cloud-files]').textContent.includes('target.txt')&&document.querySelector('[data-cloud-status]').textContent.includes('当前页 2 项'));
 assert.equal(f.fileRequests.length,2);assert.equal(f.fileActions.length,1);
 assert.match(await f.page.locator('[data-save-state]').textContent(),/操作结果待核对/);
 assert.equal(await f.page.locator('[data-cloud-upload]').isDisabled(),true);
 assert.equal(await f.page.locator('[data-cloud-files] [data-cloud-operation]').evaluateAll(buttons=>buttons.every(button=>button.disabled)),true);
 assert.doesNotMatch(await f.page.locator('[data-cloud-status]').textContent(),/文件操作完成/);
});
