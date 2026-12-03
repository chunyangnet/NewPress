/* The farm journal contains absolute growing times, so plants grow offline. */
(() => {
  'use strict';
  const crops = [
    {id:'carrot', name:'胡萝卜', seconds:45, seeds:8, price:5, yield:3, xp:8, color:'#e5984a', tint:'#faecd6'},
    {id:'tomato', name:'番茄', seconds:75, seeds:12, price:8, yield:3, xp:12, color:'#df7b58', tint:'#f9e5da'},
    {id:'corn', name:'玉米', seconds:100, seeds:16, price:12, yield:2, xp:15, color:'#d4a23b', tint:'#f7edc6'},
    {id:'pumpkin', name:'南瓜', seconds:150, seeds:20, price:17, yield:2, xp:19, color:'#dd9746', tint:'#fae6ca'},
    {id:'berry', name:'草莓', seconds:120, seeds:18, price:7, yield:4, xp:17, color:'#d77476', tint:'#f6e2df'},
    {id:'wheat', name:'小麦', seconds:35, seeds:6, price:4, yield:3, xp:6, color:'#c8a35a', tint:'#f3ecd3'}
  ];
  const orders = [
    { name:'早市蔬菜篮', client:'镇上的早餐铺', need:[[0,3],[1,3]], gold:54, xp:18 },
    { name:'面包房的预约', client:'河边面包房', need:[[5,3],[3,2]], gold:56, xp:22 },
    { name:'野餐水果盒', client:'林间野餐社', need:[[4,4],[2,2]], gold:65, xp:20 },
    { name:'秋色浓汤', client:'山麓小餐馆', need:[[3,2],[0,3],[2,2]], gold:86, xp:32 },
    { name:'草莓小方包', client:'河边面包房', need:[[4,4],[5,6]], gold:70, xp:25 },
    { name:'田园沙拉', client:'镇上的早餐铺', need:[[1,6],[2,2]], gold:89, xp:27 }
  ];
  const key = 'sunnyfield.farm.v1';
  const range = (value,max=Number.MAX_SAFE_INTEGER) => Number.isSafeInteger(value)&&value>=0&&value<=max;
  function fresh(now){
    const ids=[4,0,3,null,2,1,5,0,1,3,2,null];
    const grown=[1,1,.58,0,1,1,1,.17,.49,1,.75,0];
    return {version:1, start:now, coins:180, xp:0, harvested:0, deliveries:0,
      seeds:[6,5,4,3,3,7], stock:[0,0,0,0,0,0], tickets:[0,1,2], nextTicket:3,
      plots:ids.map((id,i)=> id===null?null:{id, planted:now-Math.round(grown[i]*crops[id].seconds*1000), watered:false})};
  }
  function valid(s){
    const quantities = a => Array.isArray(a)&&a.length===6&&a.every(n=>range(n));
    return s?.version===1 && [s.start,s.coins,s.xp,s.harvested,s.deliveries,s.nextTicket].every(n=>range(n))
      && quantities(s.seeds)&&quantities(s.stock)&&Array.isArray(s.tickets)&&s.tickets.length===3&&s.tickets.every(n=>range(n))
      && Array.isArray(s.plots)&&s.plots.length===12&&s.plots.every(p=>p===null||(range(p.id,5)&&range(p.planted)&&typeof p.watered==='boolean'));
  }
  let persistent=true, journal=fresh(Date.now());
  function latest(){
    if(!persistent)return journal;
    let raw;
    try { raw = localStorage.getItem(key); }
    catch { persistent = false; return journal; }
    if (raw) {
      try {
        const value = JSON.parse(raw);
        if (valid(value)) return value;
      } catch { /* A damaged journal can be replaced on the next save. */ }
    }
    return journal;
  }
  function save(value){
    journal=value;
    if(persistent)try{localStorage.setItem(key,JSON.stringify(value));}catch{persistent=false;}
  }
  save(latest());
  function remaining(plot, now=Date.now()){
    if(!plot)return 0;
    return Math.max(0,plot.planted + crops[plot.id].seconds*1000*(plot.watered?.65:1)-now);
  }
  function growth(plot,now=Date.now()){
    if(!plot)return -1;
    if(!remaining(plot,now))return 1;
    return Math.min(1,Math.max(0,(now-plot.planted)/(1000*crops[plot.id].seconds)+(plot.watered?.35:0)));
  }
  function level(xp){let n=1,base=0;while(xp-base>=n*55){base+=n*55;n++;}return {n,value:xp-base,goal:n*55};}
  function compatible(state,i,tool,now=Date.now()){
    const p=state.plots[i];
    if(tool==='sow')return p===null;
    if(tool==='water')return !!p&&!p.watered&&remaining(p,now)>0;
    return !!p&&remaining(p,now)===0;
  }
  function orderFor(state,slot){return orders[state.tickets[slot]%orders.length];}
  function change(state,action){
    const now=Date.now(),events=[];
    if(action.kind==='field'){
      const indices=action.all?state.plots.map((_,i)=>i):[action.plot];
      for(const i of indices){
        if(!range(i,11)||!compatible(state,i,action.tool,now))continue;
        const p=state.plots[i];
        if(action.tool==='sow'){
          if(!range(action.seed,5)||state.seeds[action.seed]<1)break;
          state.seeds[action.seed]--;state.plots[i]={id:action.seed,planted:now,watered:false};events.push({type:'sow',i,id:action.seed});
        }else if(action.tool==='water'){
          p.watered=true;events.push({type:'water',i,id:p.id});
        }else{
          const c=crops[p.id];state.stock[p.id]+=c.yield;state.xp+=c.xp;state.harvested+=c.yield;state.plots[i]=null;events.push({type:'harvest',i,id:p.id,n:c.yield});
        }
      }
    }else if(action.kind==='buy'&&range(action.id,5)&&state.coins>=crops[action.id].seeds){
      state.coins-=crops[action.id].seeds;state.seeds[action.id]++;events.push({type:'buy',id:action.id});
    }else if(action.kind==='sell'&&range(action.id,5)&&state.stock[action.id]>0){
      const n=action.all?state.stock[action.id]:1;state.coins+=crops[action.id].price*n;state.stock[action.id]-=n;events.push({type:'sell',id:action.id,n});
    }else if(action.kind==='deliver'&&range(action.slot,2)&&state.tickets[action.slot]===action.ticket){
      const order=orderFor(state,action.slot);
      if(order.need.every(([id,n])=>state.stock[id]>=n)){
        order.need.forEach(([id,n])=>state.stock[id]-=n);state.coins+=order.gold;state.xp+=order.xp;state.deliveries++;state.tickets[action.slot]=state.nextTicket++;events.push({type:'deliver',gold:order.gold,xp:order.xp});
      }
    }
    return events;
  }
  async function apply(action){
    const run=()=>{const state=latest();const oldLevel=level(state.xp).n;const events=change(state,action);save(state);return {events,newLevel:level(state.xp).n>oldLevel?level(state.xp).n:0};};
    return navigator.locks?.request?navigator.locks.request(key,run):run();
  }
  window.SunnyFarm={crops,orders,key,remaining,growth,level,compatible,orderFor,apply,get state(){return journal;},get saved(){return persistent;},sync(){journal=latest();}};
})();
