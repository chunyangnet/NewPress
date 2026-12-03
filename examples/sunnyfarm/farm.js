(() => {
  'use strict';
  const farm=window.SunnyFarm,scene=window.MeadowView,$=id=>document.getElementById(id);
  const crops=farm.crops, modal=$('modal'), controls=[...document.querySelectorAll('[data-tool]')];
  const reduced=matchMedia('(prefers-reduced-motion: reduce)');
  const art=(col,row)=>`<i class="art" aria-hidden="true" style="--col:${col};--row:${row}"></i>`;
  const icon=name=>`<i class="ico i-${name}" aria-hidden="true"></i>`;
  const number=new Intl.NumberFormat('zh-CN');
  let tool='harvest',seed=0,slot=0,dialogPage='',toastTimer,applying=false,cachedTicket='',audioContext;
  const soundKey='sunnyfield.sound', names={harvest:'收获',water:'浇水',sow:'播种'};
  let sound=true;try{sound=localStorage.getItem(soundKey)!=='off';}catch{/* optional preference */}
  function unlockAudio(){
    if(!sound)return;const Context=window.AudioContext||window.webkitAudioContext;if(!Context)return;
    try{audioContext ||= new Context();if(audioContext.state==='suspended')audioContext.resume().catch(()=>{});}catch{/* allow silent play */}
  }
  function note(hz,offset,seconds,gain,wave='sine',end=hz){
    if(!sound||!audioContext||audioContext.state!=='running')return;
    const t=audioContext.currentTime+offset,osc=audioContext.createOscillator(),amp=audioContext.createGain();osc.type=wave;osc.frequency.setValueAtTime(hz,t);osc.frequency.exponentialRampToValueAtTime(end,t+seconds);amp.gain.setValueAtTime(.00001,t);amp.gain.exponentialRampToValueAtTime(gain,t+.011);amp.gain.exponentialRampToValueAtTime(.00001,t+seconds);osc.connect(amp).connect(audioContext.destination);osc.start(t);osc.stop(t+seconds+.01);osc.onended=()=>{osc.disconnect();amp.disconnect();};
  }
  function play(kind){
    if(kind==='water'){[0,.08,.17].forEach((t,i)=>note(920+i*160,t,.12,.032,'sine',430+i*70));}
    else if(kind==='sow')note(270,0,.12,.055,'sine',147);
    else if(kind==='deliver'||kind==='sell'){[523,659,784,1047].forEach((hz,i)=>note(hz,i*.065,.25,.034));}
    else if(kind==='harvest'){note(490,0,.15,.047,'triangle');note(740,.07,.21,.031);}
    else note(612,0,.13,.036);
  }
  function paintAudio(){$('audio').setAttribute('aria-pressed',String(sound));$('audio').title=sound?'关闭音效':'开启音效';}
  $('audio').onclick=()=>{sound=!sound;paintAudio();try{localStorage.setItem(soundKey,sound?'on':'off');}catch{}if(sound){unlockAudio();play('buy');}else audioContext?.suspend().catch(()=>{});};
  document.addEventListener('pointerdown',unlockAudio,{once:true});
  function toast(text){
    if(modal.open){$('dialog-note').textContent=text;return;}
    $('toast').textContent=text;$('toast').classList.add('show');clearTimeout(toastTimer);toastTimer=setTimeout(()=>$('toast').classList.remove('show'),2300);
  }
  function seedCards(){
    $('seeds').innerHTML=crops.map((c,i)=>`<button class="seed" data-seed="${i}" style="--tint:${c.tint}" aria-pressed="false">${art(i,4)}<span><strong class="seed-name">${c.name}</strong><span class="seed-time">${icon('clock-3')}${c.seconds} 秒</span></span><span class="seed-count"></span></button>`).join('');
  }
  function setTool(next,crop=seed){tool=next;seed=crop;scene.setTool(tool,seed);controls.forEach(b=>b.setAttribute('aria-pressed',String(b.dataset.tool===next)));refresh();}
  $('tools').onclick=e=>{const b=e.target.closest('[data-tool]');if(b)setTool(b.dataset.tool);};
  $('seeds').onclick=e=>{const b=e.target.closest('[data-seed]');if(!b)return;const id=Number(b.dataset.seed);if(farm.state.seeds[id]===0){open('market');return;}setTool('sow',id);toast(`已选${crops[id].name}，轻点空地播种`);};
  function fieldCounts(){const s=farm.state;return {ripe:s.plots.filter(p=>p&&farm.remaining(p)===0).length,empty:s.plots.filter(p=>!p).length,water:s.plots.filter(p=>p&&!p.watered&&farm.remaining(p)>0).length};}
  function fieldStatus(){
    const counts=fieldCounts();let n=counts.ripe,prompt=n?`${n} 块作物已成熟，轻点收获`:'作物正在生长';
    if(tool==='sow'){n=Math.min(counts.empty,farm.state.seeds[seed]);prompt=counts.empty?`已选${crops[seed].name} · ${counts.empty} 块空地`:'田地已种满，成熟后可收获';}
    else if(tool==='water'){n=counts.water;prompt=n?`${n} 块田可浇水，浇水能加快生长`:'当前没有需要浇水的作物';}
    else if(!n&&counts.empty)prompt=`有 ${counts.empty} 块空地，可以播种`;
    $('prompt-text').textContent=prompt;$('batch').querySelector('span').textContent=`一键${names[tool]}`;$('batch-count').textContent=n;$('batch').disabled=!n;
    $('batch').setAttribute('aria-label',`一键${names[tool]}，${n} 块田`);
  }
  function order(){
    const state=farm.state,o=farm.orderFor(state,slot),signature=[state.tickets[slot],...o.need.map(([id])=>state.stock[id])].join(':');
    $('order-counter').textContent=`${slot+1} / 3`;
    if(signature===cachedTicket)return;cachedTicket=signature;
    $('order-serial').textContent=`订单 #${String(state.tickets[slot]+1).padStart(3,'0')}`;$('order-progress').textContent=`已备 ${o.need.filter(([id,n])=>state.stock[id]>=n).length}/${o.need.length}`;
    $('order-title').textContent=o.name;$('order-client').textContent=o.client;
    $('ingredients').innerHTML=o.need.map(([id,n])=>`<div class="ingredient ${state.stock[id]>=n?'enough':''}">${art(id,4)}<span>${crops[id].name}</span><strong aria-label="已有 ${state.stock[id]}，需要 ${n}">${state.stock[id]} / ${n}</strong></div>`).join('');
    const available=o.need.every(([id,n])=>state.stock[id]>=n);$('deliver').disabled=!available;$('deliver').dataset.ticket=state.tickets[slot];$('deliver').innerHTML=icon(available?'send':'inbox')+(available?'交付订单':'等待收成');$('order-gold').textContent='+'+o.gold;$('order-xp').textContent='+'+o.xp+' XP';
  }
  function refresh(){
    const state=farm.state,lvl=farm.level(state.xp);$('coins').textContent=number.format(state.coins);$('game-day').textContent=`第 ${Math.max(1,Math.floor((Date.now()-state.start)/86400000)+1)} 天`;
    $('level').textContent=`Lv. ${lvl.n}`;$('exp-label').textContent=`${lvl.value} / ${lvl.goal} XP`;$('exp-bar').style.width=`${lvl.value/lvl.goal*100}%`;$('harvested').textContent=number.format(state.harvested);$('delivered').textContent=number.format(state.deliveries);
    $('save-text').textContent=farm.saved?'进度已保存在本机':'本次进度保存在当前页面';
    [...$('seeds').children].forEach((b,i)=>{b.querySelector('.seed-count').textContent='×'+state.seeds[i];b.setAttribute('aria-pressed',String(tool==='sow'&&i===seed));b.setAttribute('aria-label',`${crops[i].name}种子，剩余 ${state.seeds[i]} 份，${crops[i].seconds} 秒成熟`);});
    fieldStatus();order();scene.refresh();if(modal.open&&dialogPage!=='help')refreshShop();
  }
  function fly(ev){
    if(reduced.matches||document.hidden)return;
    const basket = $('farm-card').classList.contains('full') ? controls[0] : $('barn-link');
    const start=scene.screen(ev.i),end=basket.getBoundingClientRect();const dx=end.left+end.width*.5-start.x,dy=end.top+end.height*.5-start.y;
    const p=document.createElement('span');p.className='fly art';p.style.cssText=`left:${start.x-18}px;top:${start.y-20}px;--col:${ev.id};--row:4`;$('fx').append(p);
    const a=p.animate([{transform:'translate(0,0) scale(.6)',opacity:0},{transform:'translate(0,-29px) scale(1.18)',opacity:1,offset:.23},{transform:`translate(${dx*.40}px,${dy*.78-32}px) rotate(-12deg) scale(.94)`,opacity:1,offset:.67},{transform:`translate(${dx}px,${dy}px) scale(.34)`,opacity:.3}],{duration:720+ev.i*11,easing:'cubic-bezier(.22,.61,.4,1)'});a.finished.catch(()=>{}).finally(()=>p.remove());
  }
  async function act(action){
    if(applying)return;applying=true;unlockAudio();
    try{
      const {events,newLevel}=await farm.apply(action);refresh();if(!events.length){toast('田园状态已更新');return;}
      const ev=events[0];play(ev.type);let message='';
      if(action.kind==='field'){
        events.forEach(e=>{scene.effect(e);if(e.type==='harvest')fly(e);});
        if(ev.type==='harvest'){const n=events.reduce((sum,e)=>sum+e.n,0);message=events.length===1?`${crops[ev.id].name} ×${n} 已入库`:`收获 ${events.length} 块田，${n} 份作物已入库`;}
        if(ev.type==='sow')message=`已播下 ${events.length} 份${crops[ev.id].name}种子`;
        if(ev.type==='water')message=`已为 ${events.length} 块田浇水，生长期缩短 35%`;
      }else if(ev.type==='deliver')message=`订单已交付，获得 ${ev.gold} 金币和 ${ev.xp} 经验`;
      else if(ev.type==='buy')message=`已购入 1 份${crops[ev.id].name}种子`;
      else if(ev.type==='sell')message=`售出 ${ev.n} 份${crops[ev.id].name}，获得 ${ev.n*crops[ev.id].price} 金币`;
      toast(message+(newLevel?` · 升至 Lv. ${newLevel}`:''));
    }finally{applying=false;}
  }
  function plot(i){
    const p=farm.state.plots[i];
    if(farm.compatible(farm.state,i,tool)){
      if(tool==='sow'&&farm.state.seeds[seed]===0){open('market');toast('这种种子已用完，可在集市补充');return;}
      void act({kind:'field',tool,seed,plot:i});return;
    }
    if(!p){setTool('sow');toast('已切换播种，选择种子后点空地');return;}
    if(!farm.remaining(p)){setTool('harvest');void act({kind:'field',tool:'harvest',plot:i});return;}
    if(tool==='water'&&p.watered)toast(`这块田已浇水，还需 ${Math.ceil(farm.remaining(p)/1000)} 秒`);
    else toast(`${crops[p.id].name}生长中 · ${Math.ceil(farm.remaining(p)/1000)} 秒后成熟`);
  }
  $('batch').onclick=()=>void act({kind:'field',tool,seed,all:true});
  $('deliver').onclick=()=>void act({kind:'deliver',slot,ticket:Number($('deliver').dataset.ticket)});
  $('prev-order').onclick=()=>{slot=(slot+2)%3;order();};$('next-order').onclick=()=>{slot=(slot+1)%3;order();};
  function shop(){
    const market=dialogPage==='market';
    const cards=crops.map((c,i)=>{
      const buy=`<button data-buy="${i}">购买 · ${c.seeds} 金币</button>`;
      const sell=`<div class="sell-actions"><button data-sell="${i}">售一份 · ${c.price}</button><button data-sell-all="${i}">全售</button></div>`;
      return `<article class="shop-item" data-product="${i}" style="--tint:${c.tint}">${art(i,4)}<div><strong>${c.name}${market?'种子':''}</strong><small class="holding"></small></div>${market?buy:sell}</article>`;
    }).join('');
    return `<p class="dialog-meta"><span>${market?'购买种子后，到空地播种。':'按份出售收成，也可以留给乡间订单。'}</span><strong><i class="coin small"></i><b id="dialog-coins"></b></strong></p><div class="store-grid">${cards}</div>`;
  }
  function refreshShop(){
    const state=farm.state,market=dialogPage==='market';if(!$('dialog-coins'))return;$('dialog-coins').textContent=number.format(state.coins);
    document.querySelectorAll('[data-product]').forEach((el,i)=>{const n=market?state.seeds[i]:state.stock[i];el.querySelector('.holding').textContent=market?`种子袋 ×${n}`:`库存 ×${n}`;el.querySelectorAll('button').forEach(b=>b.disabled=market?state.coins<crops[i].seeds:n===0);});
  }
  function open(page){
    if(page==='farm'){if(modal.open)modal.close();return;}
    dialogPage=page;$('modal-title').textContent={barn:'我的仓库',market:'种子集市',help:'农场玩法'}[page];$('dialog-note').textContent='';
    if(page==='help')$('modal-content').innerHTML=`<div class="handbook"><article>${art(0,5)}<div><h3>收获与交付</h3><p>点带有绿勾的田地收菜，也可一键收获。凑齐订单所需的作物即可领取金币和经验。</p></div></article><article>${art(2,5)}<div><h3>选种与播种</h3><p>在种子口袋选一种作物，再点空地播种。种子用完后，可以到集市购买。</p></div></article><article>${art(1,5)}<div><h3>浇水与生长</h3><p>每株作物可浇水一次，生长期缩短 35%。离开页面时作物会继续生长。</p></div></article></div>`;
    else $('modal-content').innerHTML=shop();
    document.querySelectorAll('[data-page]').forEach(b=>b.setAttribute('aria-current',b.dataset.page===page?'page':'false'));
    if(!modal.open)modal.showModal();scene.pause(true);refreshShop();
  }
  $('modal-content').onclick=e=>{
    const b=e.target.closest('button');if(!b)return;
    if(b.hasAttribute('data-buy'))void act({kind:'buy',id:Number(b.dataset.buy)});
    else if(b.hasAttribute('data-sell'))void act({kind:'sell',id:Number(b.dataset.sell)});
    else if(b.hasAttribute('data-sell-all'))void act({kind:'sell',all:true,id:Number(b.dataset.sellAll)});
  };
  $('close').onclick=()=>modal.close();modal.addEventListener('click',e=>{if(e.target===modal)modal.close();});
  modal.addEventListener('close',()=>{dialogPage='';scene.pause(false);document.querySelectorAll('[data-page]').forEach(b=>b.setAttribute('aria-current',b.dataset.page==='farm'?'page':'false'));});
  document.querySelectorAll('[data-page]').forEach(b=>b.onclick=()=>open(b.dataset.page));$('help').onclick=()=>open('help');$('go-market').onclick=()=>open('market');
  const card = $('farm-card'), shelf = $('seed-shelf');
  const shelfHome = shelf.parentNode;
  const behindFarm = document.querySelectorAll('.mast, .topline, .sidebar');
  function full(expanded) {
    card.classList.toggle('full', expanded);
    document.body.classList.toggle('no-scroll', expanded);
    for (const element of behindFarm) element.inert = expanded;
    (expanded ? card : shelfHome).append(shelf);
    if (expanded) {
      card.setAttribute('role', 'dialog');
      card.setAttribute('aria-modal', 'true');
    } else {
      card.removeAttribute('role');
      card.removeAttribute('aria-modal');
    }
    const toggle = $('full');
    toggle.setAttribute('aria-pressed', String(expanded));
    toggle.title = expanded ? '收起农场' : '展开农场';
    toggle.setAttribute('aria-label', toggle.title);
    toggle.focus({preventScroll:true});
    scene.resize();
  }
  $('full').onclick=()=>full(!$('farm-card').classList.contains('full'));
  document.addEventListener('keydown',e=>{if(e.key==='Escape'&&!modal.open&&$('farm-card').classList.contains('full'))full(false);});
  window.addEventListener('storage',e=>{if(e.key===farm.key){farm.sync();refresh();}});
  document.addEventListener('visibilitychange',()=>{if(!document.hidden){farm.sync();refresh();}});
  function pet(){unlockAudio();note(415,0,.11,.036,'triangle',370);note(510,.15,.12,.031,'triangle',430);toast('小麦摇了摇尾巴');}
  window.farmUI={open,plot,pet};paintAudio();seedCards();refresh();
  setInterval(()=>{if(document.hidden)return;fieldStatus();scene.refresh();},1000);
})();
