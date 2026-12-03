const test=require('node:test'),assert=require('node:assert/strict');
const {loadNativeModule}=require('./helpers/typescript.cjs');
const {matchesEvent,heatmap,outcomes,rank}=loadNativeModule('frontend/core/waf/insights-data.ts');

test('WAF chart filters use exact values and exclusive end times',()=>{
 const event={id:1,time:'2026-12-03T12:30:00Z',country_code:'US',severity:'high',rule_id:'sqli',method:'POST',path:'/api',action:'block'};
 const filter={country:'US',severity:'high',rule:'sqli',method:'POST',path:'/api',hour:'2026-12-03T12:00:00.000Z',since:Date.parse(event.time),until:Date.parse(event.time)+1};
 assert.equal(matchesEvent(event,filter),true);
 assert.equal(matchesEvent({...event,path:'/api/v2'},filter),false);
 assert.equal(matchesEvent(event,{...filter,until:Date.parse(event.time)}),false);
 assert.equal(matchesEvent({...event,country_code:undefined},{country:'unknown'}),true);
});
test('WAF heatmap preserves all 168 hours through DST and partial days',()=>{
 for(const zone of ['Asia/Shanghai','America/New_York','Asia/Kolkata']){
  const now='2026-11-01T20:12:00Z',finish=Math.floor(Date.parse(now)/3600000)*3600000;
  const buckets=Array.from({length:168},(_,i)=>({time:new Date(finish-i*3600000).toISOString(),requests:10,blocked:3,observed:2}));
  const rows=heatmap(buckets,now,zone),cells=rows.flatMap(r=>r.cells);
  assert.equal(cells.reduce((n,c)=>n+c.times.length,0),168);
  assert.equal(cells.reduce((n,c)=>n+c.requests,0),1680);
  assert.equal(cells.reduce((n,c)=>n+c.blocked,0),504);
  assert.equal(new Set(cells.flatMap(c=>c.times)).size,168);
 }
});
test('WAF outcomes and ranking distinguish allowed requests and unknown geography',()=>{
 assert.deepEqual(outcomes([{requests:10,blocked:3,observed:2}]),{requests:10,blocked:3,observed:2,allowed:5});
 assert.deepEqual(rank([{country_code:'US'},{},{country_code:'US'}],'country_code'),[{name:'US',count:2},{name:'unknown',count:1}]);
});
test('WAF map merges territories sharing an ISO code with the primary country',()=>{
 const {world}=loadNativeModule('frontend/core/waf/world-data.ts'),codes=world.map(c=>c.code).filter(Boolean);
 assert.equal(new Set(codes).size,codes.length);
 const australia=world.find(c=>c.code==='AU');
 assert.equal(australia.name,'澳大利亚');
 assert(australia.x>700&&australia.y>200,'Australia marker must be on its main landmass');
});
