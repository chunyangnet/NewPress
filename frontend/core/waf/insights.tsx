import {useMemo,useState} from 'react';
import type {CSSProperties} from 'react';
import type {Bucket,Rule,Settings,Status,WAFEvent} from './data';
import {colors,hour,number,severityName,time,timezone} from './data';
import type {EventFilter} from './insights-data';
import {heatmap,outcomes,rank} from './insights-data';
import {Card,Empty,Icon} from './visuals';
import {Canvas,Donut,arc,dot,label,line,palette} from './canvas';
import {ThreatMap,countryName} from './map';

type Inspect=(filter:EventFilter,label:string)=>void;
type InsightProps={state:Status;events:WAFEvent[];buckets:Bucket[];onInspect:Inspect;onConfigure:()=>void;motion?:boolean;onMotion?:()=>void};
const widgets=[['heat','时段热力图'],['flow','处理流向'],['radar','规则雷达'],['severity','风险等级'],['methods','请求方法'],['targets','热点路径'],['coverage','策略覆盖'],['pulse','分钟事件']] as const;

export function MapOverview({state,events,onInspect,onConfigure}:InsightProps){return <ThreatMap events={events} configured={state.settings.geo_networks.length} automatic={state.enabled&&state.settings.geo_lookup.enabled} geography={state.geography} onConfigure={onConfigure} onCountry={country=>onInspect({country},`${country==='unknown'?'未定位来源':countryName(country)}事件`)}/>;}

export function Insights({state,events,buckets,onInspect,motion=true,onMotion}:InsightProps){
 const [shown,setShown]=useState<string[]>(widgets.map(w=>w[0]));
 const stats=outcomes(buckets);
 const toggle=(id:string)=>setShown(items=>items.includes(id)?items.filter(v=>v!==id):[...items,id]);
 return <section className={`waf-intelligence ${motion?'':'waf-motion-paused'}`} aria-label="安全分析组件">
  <div className="waf-section-heading waf-intelligence-heading"><div><h2>事件分析</h2></div><div className="waf-analysis-tools"><button className="waf-button" onClick={onMotion} aria-pressed={!motion}><Icon name={motion?'pause':'play'}/>{motion?'暂停动效':'开启动效'}</button><details className="waf-widget-menu"><summary className="waf-button"><Icon name="sliders-horizontal"/>组件显示 <b>{shown.length}/8</b></summary><div>{widgets.map(([id,title])=><label key={id}><input type="checkbox" checked={shown.includes(id)} onChange={()=>toggle(id)}/>{title}</label>)}<button onClick={()=>setShown(widgets.map(w=>w[0]))}>显示全部组件</button></div></details></div></div>
  <div className="waf-intelligence-grid">
   {shown.includes('heat')&&<ActivityHeatmap buckets={state.buckets} now={state.now} onInspect={onInspect}/>}
   {shown.includes('flow')&&<AttackFlow events={events} onInspect={onInspect}/>}
   {shown.includes('radar')&&<RuleRadar events={events} rules={state.rules} onInspect={onInspect}/>}
   {shown.includes('severity')&&<Severity events={events} onInspect={onInspect}/>}
   {shown.includes('methods')&&<Methods events={events} onInspect={onInspect}/>}
   {shown.includes('targets')&&<TargetPaths events={events} onInspect={onInspect}/>}
   {shown.includes('coverage')&&<Coverage settings={state.settings} enabled={state.enabled} rules={state.rules} stats={stats}/>}
   {shown.includes('pulse')&&<EventPulse events={events} now={state.now} onInspect={onInspect}/>}
  </div>
 </section>;
}

function ActivityHeatmap({buckets,now,onInspect}:{buckets:Bucket[];now:string;onInspect:Inspect}){
 const [metric,setMetric]=useState<'requests'|'blocked'>('blocked'),[active,setActive]=useState('');
 const rows=useMemo(()=>heatmap(buckets,now,timezone),[buckets,now]),max=Math.max(1,...rows.flatMap(r=>r.cells.map(c=>c[metric])));
 return <Card title="7×24 小时流量热力图" subtitle="滚动 168 小时 · 站点时区 · 灰格不在统计范围" className="waf-widget waf-widget-half" action={<div className="waf-mini-segment"><button aria-pressed={metric==='blocked'} onClick={()=>setMetric('blocked')}>拦截</button><button aria-pressed={metric==='requests'} onClick={()=>setMetric('requests')}>请求</button></div>}>
  <div className="waf-heat-scroll"><div className="waf-heatmap"><div className="waf-heat-axis"><span/>{Array.from({length:24},(_,i)=><span key={i}>{i%4===0?String(i).padStart(2,'0'):''}</span>)}</div>{rows.map(row=><div className="waf-heat-row" key={row.day}><span>{row.day.slice(5).replace('-','/')}</span>{row.cells.map(cell=>{const count=cell[metric],level=count?Math.min(4,1+Math.floor(count/max*3)):0,label=`${row.day} ${String(cell.hour).padStart(2,'0')}:00 · ${cell.requests} 次请求 / ${cell.blocked} 次拦截`;return <button key={cell.hour} disabled={!cell.available} className={`waf-heat-cell level-${level}`} aria-label={label} title={label} onMouseEnter={()=>setActive(label)} onFocus={()=>setActive(label)} onClick={()=>onInspect(cell.times.length===1?{hour:cell.times[0]}:{since:Date.parse(cell.times[0]!),until:Date.parse(cell.times.at(-1)!)+3600000},`${row.day} ${cell.hour} 时段`)}><span className="waf-visually-hidden">{count}</span></button>;})}</div>)}</div></div>
  <div className="waf-widget-footer"><span>{active||'悬停查看数值，点击查看该小时事件'}</span><span className="waf-heat-legend">低{[0,1,2,3,4].map(n=><i className={`level-${n}`} key={n}/>)}高</span></div>
 </Card>;
}

function AttackFlow({events,onInspect}:{events:WAFEvent[];onInspect:Inspect}){
 const groups=rank(events,'rule_id'),top=groups.slice(0,5),rest=groups.slice(5).reduce((n,g)=>n+g.count,0);if(rest)top.push({name:'other',count:rest});
 const total=events.length,blocked=events.filter(e=>e.action==='block').length,observed=total-blocked;
 const nodes=top.map((g,i)=>({...g,y:35+i*180/Math.max(1,top.length-1),title:events.find(e=>e.rule_id===g.name)?.rule_name||'其他规则'}));
 return <Card title="规则处理流向" subtitle="命中规则及处理结果" className="waf-widget waf-widget-half" action={<span className="waf-tag">{number(total)} 条事件</span>}>
 {total?<div className="waf-flow"><Canvas width={600} height={250} label={`${total} 条命中事件，拦截 ${blocked}，观察 ${observed}`} draw={(ctx,_,dark)=>{const p=palette(dark);nodes.forEach(n=>{ctx.beginPath();ctx.moveTo(158,n.y);ctx.bezierCurveTo(221,n.y,234,125,294,125);const gradient=ctx.createLinearGradient(158,0,300,0);gradient.addColorStop(0,dark?'#9bc4df66':'#739ab866');gradient.addColorStop(1,dark?'#9bc4df15':'#739ab815');ctx.strokeStyle=gradient;ctx.lineWidth=Math.max(2,n.count/total*80);ctx.stroke();});[[blocked,73],[observed,183]].forEach(([n,y],i)=>{if(!n)return;ctx.beginPath();ctx.moveTo(321,125);ctx.bezierCurveTo(384,125,392,y!,453,y!);ctx.strokeStyle=i?'#9dbda455':'#c8977755';ctx.lineWidth=Math.max(2,n/total*80);ctx.stroke();});dot(ctx,307,125,27,p.track);arc(ctx,307,125,27,0,Math.PI*2,p.accent,1);label(ctx,'WAF',307,129,p.accent,12,'center');}}/>
 <div className="waf-flow-buttons">{nodes.map(n=><button key={n.name} disabled={n.name==='other'} style={{top:`${n.y/250*100}%`}} aria-label={`查看 ${n.title} 的事件`} onClick={()=>onInspect({rule:n.name},n.title)}><span>{n.title.replace('防护','')}</span><b>{number(n.count)}</b></button>)}{[{value:blocked,y:73,action:'block',title:'阻止请求'},{value:observed,y:183,action:'log',title:'观察放行'}].map(n=><button key={n.action} className={`waf-flow-outcome ${n.action}`} style={{top:`${n.y/250*100}%`}} aria-label={n.action==='block'?'查看已拦截事件':'查看观察事件'} onClick={()=>onInspect({action:n.action},n.title)}><span>{n.title}</span><b>{number(n.value)}</b></button>)}</div></div>:<Empty title="暂无命中事件" text="记录到事件后显示命中规则和处理结果。"/>}
 <div className="waf-widget-footer"><span>线宽对应命中数量</span><span>点击规则查看事件 ↗</span></div></Card>;
}

function RuleRadar({events,rules,onInspect}:{events:WAFEvent[];rules:Rule[];onInspect:Inspect}){
 const counts=new Map(rank(events,'rule_id').map(g=>[g.name,g.count])),max=Math.max(1,...rules.map(r=>counts.get(r.id)||0));
 const point=(i:number,r:number)=>[160+Math.sin(i/rules.length*Math.PI*2)*r,130-Math.cos(i/rules.length*Math.PI*2)*r];
 const names:Record<string,string>={sqli:'SQL 注入',xss:'XSS',traversal:'路径穿越',command:'命令注入',sensitive:'敏感文件',scanner:'扫描器',protocol:'请求边界',rate:'CC 限速'};
 return <Card title="规则命中雷达" subtitle="各规则的命中次数" className="waf-widget waf-widget-third"><div className="waf-radar"><Canvas width={320} height={270} label="八类规则命中雷达" draw={(ctx,_,dark)=>{const p=palette(dark);[.25,.5,.75,1].forEach(r=>{const pts=rules.map((_,i)=>point(i,r*79));if(pts[0])line(ctx,[...pts,pts[0]],p.line);});rules.forEach((_,i)=>line(ctx,[[160,130],point(i,79)],p.line));const actual=rules.map((r,i)=>point(i,(counts.get(r.id)||0)/max*79));ctx.beginPath();actual.forEach((pt,i)=>i?ctx.lineTo(pt[0]!,pt[1]!):ctx.moveTo(pt[0]!,pt[1]!));ctx.closePath();ctx.fillStyle=dark?'#9bc4df35':'#5c8bac24';ctx.fill();ctx.strokeStyle=p.accent;ctx.lineWidth=1.8;ctx.stroke();actual.forEach(pt=>{dot(ctx,pt[0]!,pt[1]!,3,p.accent);dot(ctx,pt[0]!,pt[1]!,1.5,dark?'#172820':'#fff');});}}/><div className="waf-radar-labels">{rules.map((r,i)=>{const pt=point(i,108);return <button key={r.id} style={{left:`${pt[0]!/320*100}%`,top:`${pt[1]!/270*100}%`}} aria-label={`查看 ${r.name} 命中 ${counts.get(r.id)||0} 次`} onClick={()=>onInspect({rule:r.id},r.name)}><span>{names[r.id]||'CC 限速'}</span><b>{counts.get(r.id)||0}</b></button>;})}</div></div><div className="waf-widget-footer"><span>峰值 {number(max===1&&!events.length?0:max)} 次</span><span>点击规则查看事件 ↗</span></div></Card>;
}

function Severity({events,onInspect}:{events:WAFEvent[];onInspect:Inspect}){
 const counts=new Map(rank(events,'severity').map(g=>[g.name,g.count])),levels=['critical','high','medium','low'];
 return <Card title="风险等级分布" subtitle="按照命中规则的严重程度分类" className="waf-widget waf-widget-third"><div className="waf-severity-summary"><span>高危及严重事件</span><strong>{number((counts.get('critical')||0)+(counts.get('high')||0))}<small> / {number(events.length)}</small></strong><div className="waf-severity-stack">{levels.map(level=><i key={level} className={level} style={{flex:counts.get(level)||0} as CSSProperties}/>)}</div></div><div className="waf-risk-levels">{levels.map(level=>{const count=counts.get(level)||0;return <button key={level} onClick={()=>onInspect({severity:level},`${severityName(level)}事件`)}><span><i className={level}/>{severityName(level)}</span><progress value={count} max={events.length||1} className={level}/><b>{number(count)}</b><small>{events.length?(count/events.length*100).toFixed(0):0}%</small></button>;})}</div><div className="waf-widget-footer"><span>等级由命中规则定义</span><span>不等同于漏洞确认</span></div></Card>;
}

function Methods({events,onInspect}:{events:WAFEvent[];onInspect:Inspect}){
 const groups=rank(events,'method'),total=events.length;
 return <Card title="异常请求方法" subtitle="保留事件中的 HTTP 方法分布" className="waf-widget waf-widget-third"><div className="waf-method-orbit"><Donut groups={groups.map((g,i)=>({...g,color:colors[i%colors.length]!}))} total={total} label={`${groups.length} 种请求方法`}/><div className="waf-donut-value"><strong>{number(total)}</strong><span>命中请求</span></div></div><div className="waf-method-tags">{groups.length?groups.map((g,i)=><button key={g.name} onClick={()=>onInspect({method:g.name},`${g.name} 请求`)}><i style={{background:colors[i%colors.length]}}/><code>{g.name}</code><b>{number(g.count)}</b></button>):<span>等待请求数据</span>}</div></Card>;
}

function TargetPaths({events,onInspect}:{events:WAFEvent[];onInspect:Inspect}){
 const groups=rank(events,'path').slice(0,6),max=Math.max(1,...groups.map(g=>g.count));
 return <Card title="请求路径排行" subtitle="按命中次数排序" className="waf-widget waf-widget-half" action={<Icon name="crosshair"/>}>{groups.length?<div className="waf-target-paths">{groups.map((g,i)=><button key={g.name} onClick={()=>onInspect({path:g.name},`路径 ${g.name}`)}><span className="waf-target-rank">{String(i+1).padStart(2,'0')}</span><span className="waf-target-content"><code title={g.name}>{g.name}</code><span className="waf-target-bar"><i style={{width:`${g.count/max*100}%`}}/></span></span><strong>{number(g.count)}<small>次</small></strong><Icon name="arrow-up-right"/></button>)}</div>:<Empty title="暂无异常目标路径" text="发现异常请求后，按请求路径统计命中次数。"/>}<div className="waf-widget-footer"><span>不包含查询参数</span><span>点击路径查看事件</span></div></Card>;
}

function Coverage({settings,enabled,rules,stats}:{settings:Settings;enabled:boolean;rules:Rule[];stats:ReturnType<typeof outcomes>}){
 const count=rules.filter(r=>settings.rules[r.id]).length,ratio=count/Math.max(1,rules.length);
 const configs=[['核心规则',`${count} / ${rules.length}`,ratio],['自定义规则',`${settings.custom.filter(r=>r.enabled).length} 条`,settings.custom.some(r=>r.enabled)?1:0],['访问控制',`${settings.access.length} 条`,settings.access.length?1:0]] as const;
 return <Card title="防护策略覆盖" subtitle="已启用规则比例，不作为安全评分" className="waf-widget waf-widget-half" action={<span className={`waf-engine-status ${enabled?'':'is-disabled'}`}><i/>{enabled?'引擎在线':'尚未启用'}</span>}><div className="waf-coverage"><div className="waf-coverage-gauge"><Canvas width={200} height={170} label={`${count} 项核心规则已启用`} draw={(ctx,_,dark)=>{const p=palette(dark),start=Math.PI*.75;ctx.lineCap='round';arc(ctx,100,90,69,start,start+Math.PI*1.5,p.track,9);if(ratio)arc(ctx,100,90,69,start,start+Math.PI*1.5*ratio,enabled?p.accent:p.muted,9);}}/><div className="waf-gauge-value"><strong>{Math.round(ratio*100)}<small>%</small></strong><span>核心规则启用率</span></div><span>{settings.mode==='block'?'主动拦截模式':'仅记录 · 观察模式'}</span></div><div className="waf-coverage-stats">{configs.map(([title,text,value])=><div key={title}><span>{title}<b>{text}</b></span><progress value={value} max="1"/></div>)}<p>保存后应用于后续请求</p></div></div><div className="waf-request-outcomes">{[{label:'正常放行',value:stats.allowed,color:'teal'},{label:'威胁拦截',value:stats.blocked,color:'red'},{label:'观察放行',value:stats.observed,color:'amber'}].map(item=><div key={item.label}><span className={item.color}/><b>{number(item.value)}</b><small>{item.label}</small></div>)}</div></Card>;
}

function EventPulse({events,now,onInspect}:{events:WAFEvent[];now:string;onInspect:Inspect}){
 const [hover,setHover]=useState<number|null>(null),finish=Math.floor(Date.parse(now)/60000)*60000,counts=new Map<number,{block:number;log:number}>();
 for(const e of events){const slot=Math.floor(Date.parse(e.time)/60000)*60000,entry=counts.get(slot)||{block:0,log:0};if(e.action==='block')entry.block++;else entry.log++;counts.set(slot,entry);}
 const samples=Array.from({length:60},(_,i)=>{const stamp=finish-(59-i)*60000;return {stamp,...(counts.get(stamp)||{block:0,log:0})};}),max=Math.max(1,...samples.map(s=>s.block+s.log)),recent=samples.reduce((n,s)=>n+s.block+s.log,0),last=events.at(-1),active=hover===null?undefined:samples[hover];
 return <Card title="近 60 分钟事件" subtitle="每分钟的异常流量变化" className="waf-widget waf-widget-full" action={<span className="waf-engine-status"><i/>{number(recent)} 条事件</span>}><div className="waf-pulse-chart"><Canvas width={1080} height={120} label={`最近 60 分钟 ${recent} 条事件`} onPoint={x=>setHover(Math.max(0,Math.min(59,Math.floor((x-12)/17.8))))} onLeave={()=>setHover(null)} draw={(ctx,_,dark)=>{const p=palette(dark);line(ctx,[[8,86],[1072,86]],p.line);samples.forEach((s,i)=>{const h=(s.block+s.log)/max*66,b=s.block/max*66;ctx.fillStyle=h?'#cbb782':p.track;ctx.fillRect(12+i*17.8,86-h,7,Math.max(2,h));if(b){ctx.fillStyle='#b9876b';ctx.fillRect(12+i*17.8,86-b,7,b);}if(i===hover){ctx.fillStyle=p.accent+'18';ctx.fillRect(8+i*17.8,8,15,80);}});[0,15,30,45,59].forEach(i=>label(ctx,i===59?'当前':hour(new Date(samples[i]!.stamp).toISOString()),12+i*17.8,111,p.muted,10,i===59?'right':'left'));}}/>{active&&<div className="waf-pulse-tooltip">{hour(new Date(active.stamp).toISOString())} · 拦截 {active.block} / 观察 {active.log}</div>}</div><div className="waf-pulse-bottom"><span className="waf-live-dot"/><p>{last?<>最近事件 <b>{last.rule_name}</b><code>{last.ip}</code><time>{time(last.time,true)}</time></>:'近 60 分钟暂无命中事件'}</p><button className="waf-link" onClick={()=>onInspect({since:finish-59*60000},'近 60 分钟事件')}>查看事件<Icon name="arrow-right"/></button></div></Card>;
}
