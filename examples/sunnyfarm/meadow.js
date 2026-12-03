/* The camera projection is exported by Blender together with the terrain. */
(() => {
  'use strict';
  let map = window.MeadowMap;
  const model=window.SunnyFarm, TAU=Math.PI*2;
  const viewport=document.getElementById('viewport'), world=document.getElementById('world');
  const canvas=document.getElementById('living'),ctx=canvas.getContext('2d');
  const atlas=new Image();atlas.src='assets/atlas.webp';
  const dog=new Image();dog.src='assets/corgi.webp';let petted=-10000;
  const layer=document.getElementById('field-hits'),tooltip=document.getElementById('plot-tip');
  const zooms=[1,1.23,1.5,1.8];let zoom=0,panX=0,panY=0,scale=1;
  let hoverIndex=-1,drag=null,blockClickUntil=0,frame=0,visible=true,paused=false,lastDraw=-1000,seenAt=performance.now();
  let tool='harvest',seed=0,events=[],tagBoxes=[];
  const reduced=matchMedia('(prefers-reduced-motion: reduce)');
  const $=id=>document.getElementById(id);
  const dogButton = $('farm-dog');
  const buttons = map.plots.map((_, index) => {
    const button = document.createElement('button');
    button.type = 'button';
    button.className = 'plot-hit';
    button.dataset.plot = index;
    button.addEventListener('focus', () => showHover(index));
    button.addEventListener('blur', () => showHover(-1));
    // Pointer taps use the projected plants. Keyboard activation uses this button.
    button.addEventListener('click', event => {
      if (event.detail === 0) window.farmUI?.plot(index);
    });
    layer.append(button);
    return button;
  });

  function placeTargets() {
    const [width, height] = map.size;
    for (const [i, { corners }] of map.plots.entries()) {
      const xs = corners.map(([x]) => x), ys = corners.map(([, y]) => y);
      const left = Math.min(...xs), top = Math.min(...ys);
      const w = Math.max(...xs) - left, h = Math.max(...ys) - top;
      const polygon = corners.map(([x,y]) => `${(x-left)*100/w}% ${(y-top)*100/h}%`);
      Object.assign(buttons[i].style, {
        left: `${left*100/width}%`, top: `${top*100/height}%`,
        width: `${w*100/width}%`, height: `${h*100/height}%`, clipPath: `polygon(${polygon.join(',')})`
      });
    }
    const [x,y] = map.markers.dog;
    Object.assign(dogButton.style, {
      left: `${(x-38)*100/width}%`, top: `${(y-91)*100/height}%`,
      width: `${76*100/width}%`, height: `${96*100/height}%`
    });
  }
  placeTargets();
  function cropStatus(p){
    if(!p)return '空地';const remaining=model.remaining(p);return !remaining?'可收获':`${p.watered?'已浇水 · ':''}${Math.ceil(remaining/1000)} 秒后成熟`;
  }
  function refreshLabels(){
    buttons.forEach((b,i)=>{const p=model.state.plots[i];b.setAttribute('aria-label',`第 ${i+1} 块田，${p?model.crops[p.id].name+'，':''}${cropStatus(p)}`);});
    if(hoverIndex>=0)showHover(hoverIndex);
  }
  function resize(){
    const w=viewport.clientWidth,h=viewport.clientHeight;
    if(w<=0||h<=0)return;
    const camera = w / h < 1.13 ? window.MeadowPortrait : window.MeadowMap;
    if (camera !== map) {
      map = camera;
      world.classList.toggle('portrait', map === window.MeadowPortrait);
      hoverIndex = -1;
      tooltip.hidden = true;
      tagBoxes = [];
      panX = panY = 0;
      placeTargets();
    }
    viewport.classList.toggle('can-pan', zoom > 0 || $('farm-card').classList.contains('full'));
    const [width, height] = map.size;
    scale = Math.max(w / width, h / height) * zooms[zoom];
    const sw = scale * width, sh = scale * height;
    panX=Math.max(-(sw-w)/2,Math.min((sw-w)/2,panX));panY=Math.max(-(sh-h)/2,Math.min((sh-h)/2,panY));
    world.style.cssText=`width:${sw}px;height:${sh}px;left:${(w-sw)/2+panX}px;top:${(h-sh)/2+panY}px`;
    // Keep the transparent overlay within the pixel budget when zoomed on a HiDPI display.
    const ratio = Math.min(2, devicePixelRatio || 1, 4096/sw, 4096/sh, Math.sqrt(6000000/(sw*sh)));
    const cw = Math.round(sw*ratio), ch = Math.round(sh*ratio);
    if(canvas.width!==cw||canvas.height!==ch){canvas.width=cw;canvas.height=ch;}
    $('zoom-out').disabled=zoom===0;$('zoom-in').disabled=zoom===zooms.length-1;$('zoom-label').textContent=Math.round(zooms[zoom]*100)+'%';
    if(hoverIndex>=0)showHover(hoverIndex);invalidate(true);
  }
  function setZoom(delta){zoom=Math.min(zooms.length-1,Math.max(0,zoom+delta));panX=panY=0;resize();}
  $('zoom-in').onclick=()=>setZoom(1);$('zoom-out').onclick=()=>setZoom(-1);
  function position(x,y){const b=world.getBoundingClientRect();return {x:b.left+x*scale,y:b.top+y*scale};}
  function showHover(i){
    hoverIndex=i;
    if(i<0 || drag?.moving){tooltip.hidden=true;invalidate(true);return;}
    const p=model.state.plots[i],center=map.plots[i].center;
    const point=position(center[0],center[1]-95),b=viewport.getBoundingClientRect();
    tooltip.textContent=p?`${model.crops[p.id].name} · ${cropStatus(p)}`:(tool==='sow'?`播种${model.crops[seed].name}`:'空地 · 可播种');
    tooltip.hidden=false;tooltip.style.left=`${Math.max(65,Math.min(b.width-65,point.x-b.left))}px`;tooltip.style.top=`${Math.max(38,point.y-b.top)}px`;invalidate(true);
  }
  function coords(e){const r=world.getBoundingClientRect();return [(e.clientX-r.left)/scale,(e.clientY-r.top)/scale];}
  function which(x,y){
    for(const badge of tagBoxes){if(Math.hypot(badge.x-x,badge.y-y)<Math.max(20, Math.min(38, 11/scale)))return badge.i;}
    for(const [i,p] of map.plots.entries()){
      let inside=false;
      for(let k=0,j=3;k<4;j=k++){
        const [ax,ay]=p.corners[k],[bx,by]=p.corners[j];if((ay>y)!==(by>y)&&x<(bx-ax)*(y-ay)/(by-ay)+ax)inside=!inside;
      }if(inside)return i;
    }
    for(const [i,p] of map.plots.entries()){
      if(!model.state.plots[i])continue;
      for(const [px,py] of p.plants)if(Math.abs(x-px)<26&&y>py-63&&y<py)return i;
    }return -1;
  }
  function worldPart(x,y){const m=map.markers;if(Math.abs(x-m.dog[0])<37 && y>m.dog[1]-91 && y<m.dog[1]+6)return 'pet';if(Math.abs(x-m.stall[0])<72&&Math.abs(y-m.stall[1])<85)return 'market';if(Math.abs(x-m.cottage[0])<114&&Math.abs(y-m.cottage[1])<110)return 'barn';return '';}
  viewport.addEventListener('pointerdown',e=>{
    if(!e.isPrimary||e.button!==0||e.target.closest('.map-controls,.map-weather,.map-prompt,.map-full'))return;
    drag={x:e.clientX,y:e.clientY,px:panX,py:panY,pointer:e.pointerId,moving:false};viewport.setPointerCapture(e.pointerId);
  });
  viewport.addEventListener('pointermove',e=>{
    if(drag&&drag.pointer===e.pointerId){
      const dx=e.clientX-drag.x,dy=e.clientY-drag.y;
      if(Math.hypot(dx,dy)>7){drag.moving=true;showHover(-1);panX=drag.px+dx;panY=drag.py+dy;resize();}return;
    }
    if(e.pointerType==='touch'||e.target.closest('[data-hud]')){showHover(-1);return;}
    const [x,y]=coords(e);const i=which(x,y);viewport.style.cursor=i>=0||worldPart(x,y)?'pointer':zoom?'grab':'default';if(i!==hoverIndex)showHover(i);
  });
  viewport.addEventListener('pointerup',e=>{
    if(!drag||drag.pointer!==e.pointerId)return;
    const moved=drag.moving;drag=null;if(viewport.hasPointerCapture(e.pointerId))viewport.releasePointerCapture(e.pointerId);
    if(moved){blockClickUntil=performance.now()+200;return;}
    const [x,y]=coords(e),i=which(x,y);
    if(i>=0){showHover(-1);window.farmUI?.plot(i);}
    else {const part=worldPart(x,y);if(part==='pet')pet();else if(part)window.farmUI?.open(part);}
  });
  viewport.addEventListener('pointercancel',()=>{drag=null;showHover(-1);});
  viewport.addEventListener('lostpointercapture',()=>{drag=null;});
  viewport.addEventListener('pointerleave',()=>{if(!drag)showHover(-1);});
  viewport.addEventListener('click',e=>{if(performance.now()<blockClickUntil)e.preventDefault();});
  function sprite(col,row,x,y,size,anchor=.5){if(atlas.complete&&atlas.naturalWidth)ctx.drawImage(atlas,col*256,row*256,256,256,x-size*.5,y-size*anchor,size,size);}
  function ellipse(x,y,rx,ry,col){ctx.beginPath();ctx.ellipse(x,y,rx,ry,0,0,TAU);ctx.fillStyle=col;ctx.fill();}
  function polygon(points,fill,stroke,width=1){ctx.beginPath();points.forEach(([x,y],i)=>i?ctx.lineTo(x,y):ctx.moveTo(x,y));ctx.closePath();if(fill){ctx.fillStyle=fill;ctx.fill();}if(stroke){ctx.strokeStyle=stroke;ctx.lineWidth=width;ctx.lineJoin='round';ctx.stroke();}}
  function windmill(time){
    const [x,y]=map.markers.windmill;ctx.save();ctx.translate(x,y);ctx.scale(1,.775);ctx.rotate(.40+(reduced.matches?0:time*.19));
    for(let i=0;i<4;i++){
      ctx.rotate(Math.PI/2);polygon([[23,-3],[95,-3],[100,15],[42,15]],'#e9d4a2','#b09160',1.1);
      ctx.fillStyle='#956b42';ctx.fillRect(4,-3,98,5.8);ctx.fillStyle='#c49a6c';ctx.fillRect(36,14,63,2.5);
      for(let k=0;k<6;k++)ctx.fillRect(38+k*11,-1,2.2,17);
    }ellipse(0,0,10,10,'#896342');ellipse(-1,-2,6.8,6.8,'#d7a767');ctx.restore();
  }
  function atmosphere(time){
    windmill(time);const [smx,smy]=map.markers.smoke;
    for(let i=0;i<4;i++){const t=(time*.22+i/4)%1;ellipse(smx+24*t+5*Math.sin(t*6),smy-48*t,4+9*t,4+7*t,`rgba(249,246,223,${.28*(1-t)})`);}
    const [px,py]=map.markers.pond;for(let i=0;i<3;i++){const t=(time*.32+i*.33)%1;ctx.beginPath();ctx.ellipse(px-43+i*43,py+7+12*Math.sin(i*11),7+t*16,2+t*5,0,.0,Math.PI*1.65);ctx.strokeStyle=`rgba(241,255,221,${.46*(1-t)})`;ctx.lineWidth=1.9;ctx.stroke();}
    const left = map.plots[0].center, right = map.markers.dog;
    const butterflies = [[left[0]-136,left[1]-160],[right[0]+61,right[1]+36],[left[0]+78,left[1]+167]];
    for(let i=0;i<3;i++){const cx=butterflies[i][0]+Math.sin(time*.41+i)*20+Math.cos(time*.76)*7,cy=butterflies[i][1]+Math.cos(time*.61+i)*11;ctx.save();ctx.translate(cx,cy);ctx.rotate(Math.sin(time*.7+i)*.38);const span=3.2+Math.abs(Math.cos(time*8+i))*5.2;ellipse(-span*.4,-2,span*.75,3.0,i%2?'#fff5cd':'#ffc453');ellipse(span*.5,-1,span*.7,3.7,i%2?'#ffe6a9':'#edaa45');ctx.restore();}
  }
  function pet(){petted=performance.now();window.farmUI?.pet();invalidate(true);}
  dogButton.addEventListener('click',e=>{if(e.detail===0)pet();});
  function paintDog(time,ms){
    if(!dog.complete||!dog.naturalWidth)return;
    const [dogX,dogY] = map.markers.dog;
    const age=(ms-petted)/1000,excited=age>=0&&age<1.35;
    const n=reduced.matches?1:Math.floor(time*(excited?14:3.3))%4;
    const z=excited&&!reduced.matches?Math.abs(Math.sin(age*8))*6*(1-age/1.35):0;
    ellipse(dogX+4,dogY,16,5.6,'rgba(49,67,31,.24)');
    ctx.drawImage(dog,n*256,0,256,256,dogX-52,dogY-88-z,104,104);
    if(excited){ctx.save();ctx.translate(dogX+14+age*4,dogY-79-Math.min(1,age)*14);ctx.scale(.52,.52);ctx.globalAlpha=Math.min(1,(1.35-age)*3);ctx.fillStyle='#e98d76';ctx.beginPath();ctx.moveTo(0,6);ctx.bezierCurveTo(-15,-3,-9,-14,0,-7);ctx.bezierCurveTo(10,-15,16,-4,0,6);ctx.fill();ctx.restore();}
  }
  function paintPlants(time,now){
    const plants=[],badges=[];model.state.plots.forEach((p,i)=>{
      const g=map.plots[i];if(p?.watered)polygon(g.corners,'rgba(63,48,35,.22)');
      if(hoverIndex===i)polygon(g.corners,'rgba(255,243,177,.23)','#fff1a6',4.5);
      if(!p)return;const progress=model.growth(p,now);const stage=progress>=1?3:progress>.50?2:progress>.16?1:0;
      g.plants.forEach(([x,y],j)=>plants.push({x,y,id:p.id,stage,variant:(i*7+j*11)%9}));
      if(stage===3)badges.push({i,x:g.center[0]+4,y:g.center[1]-(p.id===2?99:76)+Math.sin(time*2.2+i)*2.8});
    });
    plants.sort((a,b)=>a.y-b.y);
    for(const p of plants){
      const size=(p.id===2?159:152)*(1+(p.variant-4)*.025);ctx.save();ctx.translate(p.x,p.y);
      ellipse(2,0,(p.stage+1)*4.7,3+p.stage*1.4,'rgba(56,54,26,.19)');ctx.rotate(Math.sin(time*1.65+p.x*.009+p.variant)*.026);
      if(p.variant%2===0)ctx.scale(-1,1);sprite(p.id,p.stage,0,0,size,.765);ctx.restore();
    }
    tagBoxes=badges;
    for(const {x,y,i} of badges){
      ctx.save();ctx.translate(x,y);const badgeScale=Math.min(1.65,Math.max(1,.48/scale));ctx.scale(badgeScale,badgeScale);ctx.shadowColor='rgba(84,73,26,.22)';ctx.shadowBlur=3;ctx.shadowOffsetY=2;
      polygon([[-5,8],[0,17],[5,8]],'#fff2bc');ellipse(0,0,14.4,14.4,'#fff2bc');ctx.shadowBlur=ctx.shadowOffsetY=0;ellipse(0,0,11,11,i===hoverIndex?'#588641':'#7a9842');ctx.beginPath();ctx.moveTo(-5,.2);ctx.lineTo(-1.5,4);ctx.lineTo(5.4,-4.6);ctx.strokeStyle='#fffbd7';ctx.lineWidth=2.8;ctx.lineCap='round';ctx.lineJoin='round';ctx.stroke();ctx.restore();
    }
  }
  function paintEvents(ms){
    events=events.filter(ev=>ms-ev.start<1100);
    for(const ev of events){const age=Math.max(0,(ms-ev.start)/1000),[x,y]=map.plots[ev.i].center;ctx.save();
      if(ev.type==='water'){
        if(age<.72){ctx.globalAlpha=Math.min(1,age*9,(.72-age)*7);ctx.save();ctx.translate(x+36,y-66);ctx.rotate(-.58);ctx.scale(-1,1);sprite(1,5,0,0,74);ctx.restore();}
        for(let j=0;j<12;j++){const t=age-j*.029;if(t>0&&t<.52){ctx.globalAlpha=1-t*1.45;ellipse(x+19-t*60+(j%4)*3,y-58+210*t*t+(j%3)*5,2.2,4.1,'#b3e1e1');}}
      }else{
        const t=age/.82;ctx.globalAlpha=Math.max(0,1-t);for(let j=0;j<9;j++){const a=j*2.39;ellipse(x+Math.cos(a)*t*(30+j*4),y+Math.sin(a)*t*22-54*t+45*t*t,3.3*(1-t*.64),2.7*(1-t*.65),ev.type==='sow'?'#ae7746':j%2?'#f7cf6e':'#99b952');}
        if(ev.type==='harvest'){ctx.fillStyle='#fffbdc';ctx.strokeStyle='#58733c';ctx.lineWidth=4;ctx.font='900 24px Nunito,sans-serif';ctx.textAlign='center';ctx.strokeText('+'+ev.n,x,y-29-41*t);ctx.fillText('+'+ev.n,x,y-29-41*t);}
      }ctx.restore();
    }
  }
  function draw(t){frame=0;if(!visible||paused||document.hidden)return;
    if(t-lastDraw>=(reduced.matches?1000:1000/48)-.6||lastDraw<0){lastDraw=t;ctx.setTransform(canvas.width/map.size[0],0,0,canvas.height/map.size[1],0,0);ctx.clearRect(0,0,...map.size);const time=reduced.matches?0:(t-seenAt)/1000;atmosphere(time);paintPlants(time,Date.now());paintDog(time,t);if(!reduced.matches)paintEvents(t);}
    if(!reduced.matches)invalidate();
  }
  function invalidate(force=false){if(force)lastDraw=-10000;if(!frame&&visible&&!paused&&!document.hidden)frame=requestAnimationFrame(draw);}
  atlas.onload=dog.onload=()=>invalidate(true);new ResizeObserver(resize).observe(viewport);new IntersectionObserver(es=>{visible=es[0].isIntersecting;invalidate(true);}).observe(viewport);document.addEventListener('visibilitychange',()=>invalidate(true));reduced.addEventListener('change',()=>invalidate(true));
  window.MeadowView={setTool(t,s){tool=t;seed=s;},refresh(){refreshLabels();invalidate(true);},effect(ev){if(!reduced.matches)events.push({...ev,start:performance.now()});invalidate(true);},screen(i){return position(...map.plots[i].center);},pause(v){paused=v;invalidate(true);},resize};resize();refreshLabels();
})();
