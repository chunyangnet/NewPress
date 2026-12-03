// Compare real pages with saved CSS; count CSS transitions, not inferred FPS.
import assert from 'node:assert/strict';
import {readFile,writeFile} from 'node:fs/promises';
import {resolve} from 'node:path';
import {chromium,firefox,webkit} from 'playwright';

const directory=resolve(process.argv[2]);
const fixture=JSON.parse(await readFile(resolve(directory,'fixture.json'),'utf8'));
const baseline=process.env.NEWPRESS_MOTION_CSS_BASELINE;
if(!baseline)throw Error('Set NEWPRESS_MOTION_CSS_BASELINE to a saved CSS tree.');
const parity=process.env.NEWPRESS_EXPECT_MOTION_PARITY==='1';
const engines={chromium,firefox,webkit}, selected=process.argv[3]?[process.argv[3]]:Object.keys(engines);
const evidence=[], core=[];
const cases=[
  {path:'/',width:1280,motion:'system'}, {path:'/',width:390,motion:'system'},
  {path:'/',width:1280,motion:'minimal'}, {path:'/',width:390,motion:'forced'},
  {path:'/',width:1280,motion:'normal'}, {path:'/',width:390,motion:'normal'},
  {path:'/explore/',width:1280,motion:'system'}, {path:'/explore/',width:390,motion:'system'},
];
for(const name of selected){
  const browser=await engines[name].launch();
  try{
    for(const style of ['classic','liquid-glass'])for(const scenario of cases){
      const pair=[];
      for(const version of ['before','current']){
        const errors=[],writes=[];
        const context=await browser.newContext({viewport:{width:scenario.width,height:900},reducedMotion:scenario.motion==='system'?'reduce':'no-preference'});
        try{
          assert.equal((await context.request.post(fixture.url+'/fixture/style/'+style)).status(),204);
          await context.addInitScript(()=>localStorage.setItem('newpress.colorMode','light'));
          const page=await context.newPage();page.setDefaultTimeout(12000);
          page.on('pageerror',error=>errors.push(error.message));
          await page.route('**/*',async route=>{
            const request=route.request(),url=new URL(request.url());
            if(url.origin!==fixture.url)return route.abort();
            if(!['GET','HEAD'].includes(request.method())){writes.push(request.url());return route.abort();}
            if(version==='before'&&url.pathname.endsWith('.css')){
              const file=url.pathname.split('/').pop();
              try{return await route.fulfill({contentType:'text/css',body:await readFile(resolve(baseline,'themes/chunnel/assets/css',file))});}
              catch(error){if(error.code!=='ENOENT')throw error;}
            }
            return route.continue();
          });
          await page.goto(fixture.url+scenario.path);await page.waitForLoadState('networkidle');
          await page.evaluate(motion=>{
            if(motion==='minimal')document.body.classList.add('theme-motion-minimal');
            if(motion==='forced')document.body.classList.add('theme-force-reduced-motion');
          },scenario.motion);
          await page.waitForFunction(()=>getComputedStyle(document.querySelector('.brand-type b')).color==='rgb(23, 37, 61)');
          const immediate=await page.evaluate(()=>{
            // Force the previous state before applying the change, then inspect
            // synchronously. A later task can miss a 0.01 ms transition.
            const brand=document.querySelector('.brand-type b');getComputedStyle(brand).color;
            window.ChunnelColorMode.set('dark');
            const color=getComputedStyle(brand).color;
            const transitions=document.getAnimations().filter(animation=>animation instanceof CSSTransition);
            const result={color,count:transitions.length,properties:[...new Set(transitions.map(animation=>animation.transitionProperty))].sort()};
            return result;
          });
          await page.waitForFunction(()=>getComputedStyle(document.querySelector('.brand-type b')).color==='rgb(231, 237, 245)');
          await page.evaluate(()=>document.fonts.ready);
          await page.screenshot();
          const final=await page.evaluate(()=>{
            for(const animation of document.getAnimations())if(Number.isFinite(animation.effect?.getComputedTiming().endTime))animation.finish();
            document.documentElement.style.setProperty('--motion-audit-flush','1');
            const properties=['color','backgroundColor','fontFamily','fontSize','fontWeight','lineHeight','display','position','width','height','transform','opacity','borderTopWidth','borderTopColor','boxShadow'];
            return [...document.querySelectorAll('.brand-type b,.site-header,[data-search-box],.color-mode-control,.color-mode-control button,.mobile-bottom-nav,main')].map(node=>{
              const style=getComputedStyle(node),box=node.getBoundingClientRect();
              return {tag:node.tagName,class:node.className,rect:[box.x,box.y,box.width,box.height].map(value=>Math.round(value*10)/10),properties:Object.fromEntries(properties.map(key=>[key,style[key]]))};
            });
          });
          assert.deepEqual(errors,[]);assert.deepEqual(writes,[]);
          pair.push({version,immediate,final,errors,writes});
          if(version==='current'&&scenario.motion==='system'&&scenario.path==='/')await page.screenshot({path:resolve(directory,`${name}-${style}-${scenario.width}.png`)});
        }finally{await context.close();}
      }
      const record={browser:name,style,...scenario,before:pair[0],current:pair[1]};evidence.push(record);
      assert.deepEqual(pair[1].final,pair[0].final,'The settled appearance and layout must match saved CSS');
      if(scenario.motion==='normal')assert.equal(pair[1].immediate.count,pair[0].immediate.count,'Ordinary transitions must remain available');
      else{
        if(parity)assert.equal(pair[0].immediate.count,0,'The saved accepted CSS must retain zero reduced transitions');
        else assert.ok(pair[0].immediate.count>0,'The saved CSS must reproduce redundant transitions');
        assert.equal(pair[1].immediate.count,0,'Reduced motion must not create CSS transitions');
        assert.equal(pair[1].immediate.color,'rgb(231, 237, 245)','Reduced motion must apply the final color immediately');
      }
      console.log(JSON.stringify({browser:name,style,...scenario,before:pair[0].immediate.count,current:pair[1].immediate.count,appearanceMatches:true}));
    }
    // The same rules ship in the core admin foundation. Keep animationend for
    // CSS animation consumers while eliminating transition work in all modes.
    for(const motion of ['system','minimal','forced']){
      const context=await browser.newContext({reducedMotion:motion==='system'?'reduce':'no-preference'});
      try{
        const page=await context.newPage(),css=await readFile('internal/coreui/assets/css/chunnel-foundation.css','utf8');
        await page.setContent('<style>'+css+'\n@keyframes audit-pulse{to{opacity:.6}}#probe{color:red;transition:color 1s}#probe.go{color:blue;animation:audit-pulse 1s 3}</style><body class="'+(motion==='minimal'?'theme-motion-minimal':motion==='forced'?'theme-force-reduced-motion':'')+'"><button id="probe">Control</button>');
        const result=await page.evaluate(()=>new Promise((resolve,reject)=>{
          const node=document.querySelector('#probe');getComputedStyle(node).color;
          const timer=setTimeout(()=>reject(Error('Reduced CSS animation did not complete')),2000);
          let transitions;
          node.addEventListener('animationend',event=>{clearTimeout(timer);resolve({transitions,color:getComputedStyle(node).color,animation:event.animationName});},{once:true});
          node.classList.add('go');getComputedStyle(node).color;
          transitions=document.getAnimations().filter(animation=>animation instanceof CSSTransition).length;
        }));
        core.push({browser:name,motion,...result});
        assert.equal(result.transitions,0);assert.equal(result.color,'rgb(0, 0, 255)');assert.equal(result.animation,'audit-pulse');
      }finally{await context.close();}
    }
  }finally{
    await browser.close();
    await writeFile(resolve(directory,'reduced-motion.json'),JSON.stringify({scope:'CSS transition counts and settled state; not timing or FPS. Normal motion and CSS animation completion are retained.',parity,evidence,core},null,2)+'\n');
  }
}
