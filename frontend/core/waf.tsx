import {createRoot} from 'react-dom/client';
import {useEffect,useRef,useState} from 'react';
import type {FormEvent} from 'react';
import type {Access,Custom,Decision,GeoResult,Settings,Status,WAFEvent} from './waf/data';
import {actionName,aggregate,clone,number,parseStatus,severityName,time} from './waf/data';
import {Card,Distribution,Empty,Icon,Sparkline,Trend} from './waf/visuals';
import {Insights,MapOverview} from './waf/insights';
import {GeoEditor} from './waf/geo-editor';
import {GeoLookup,GeoEvidence,geoLabel} from './waf/geo-lookup';
import {matchesEvent} from './waf/insights-data';
import type {EventFilter} from './waf/insights-data';

const host=document.querySelector<HTMLElement>('[data-waf]');
const tabs=[{id:'overview',name:'安全概览',icon:'layout-dashboard'},{id:'rules',name:'防护策略',icon:'sliders-horizontal'},{id:'access',name:'访问控制',icon:'network'},{id:'events',name:'事件日志',icon:'scroll-text'}];

function App({initial,element,onRemove}:{initial:Status;element:HTMLElement;onRemove:()=>void}) {
 const [state,setState]=useState(initial),[draft,setDraft]=useState(()=>clone(initial.settings)),[tab,setTab]=useState('overview');
 const [period,setPeriod]=useState(24),[busy,setBusy]=useState(false),[reading,setReading]=useState(false),[lost,setLost]=useState(false);
 const [message,setMessage]=useState(''),[error,setError]=useState(false),[online,setOnline]=useState(true),[search,setSearch]=useState(''),[action,setAction]=useState(''),[page,setPage]=useState(1);
 const [detail,setDetail]=useState<WAFEvent|null>(null),[testURL,setTestURL]=useState('/search?q=hello'),[testIP,setTestIP]=useState('203.0.113.10'),[result,setResult]=useState<Decision|null>(null);
 const [drill,setDrill]=useState<{filter:EventFilter;label:string}|null>(null),[motion,setMotion]=useState(true);
 const readonly=element.dataset.readonly==='true';
 const dirty=JSON.stringify(draft)!==JSON.stringify(state.settings),locked=readonly||busy||lost;
 const refs=useRef({dirty,busy,state,draft,lost,active:true,epoch:0,read:false});
 refs.current={...refs.current,dirty,busy,state,draft,lost};
 const controllers=useRef(new Set<AbortController>()),dialog=useRef<HTMLDialogElement>(null);
 const notify=(text:string,bad=false)=>{setMessage(text);setError(bad);};
 const change=(update:(s:Settings)=>Settings)=>{if(!locked){setDraft(s=>update(s));setResult(null);}};
 const go=(id:string)=>{setTab(id);setMessage('');};
 const inspect=(filter:EventFilter,label:string)=>{const since=Math.floor(Date.parse(state.now)/3600000)*3600000-(period-1)*3600000;const {action:onlyAction,...criteria}=filter;setDrill({filter:{...(filter.hour?{}:{since}),...criteria},label});setSearch('');setAction(onlyAction||'');setPage(1);go('events');};
 const configureGeo=()=>{go('access');window.setTimeout(()=>element.querySelector('.waf-geo-lookup')?.scrollIntoView({behavior:'smooth',block:'center'}),60);};
 const lose=()=>{refs.current.lost=true;refs.current.epoch++;controllers.current.forEach(c=>c.abort());setLost(true);setDetail(null);setDrill(null);setState(s=>({...s,events:[],buckets:[],geography:{},geo_providers:[],settings:{...s.settings,access:[],custom:[],geo_networks:[]}}));setDraft(s=>({...s,access:[],custom:[],geo_networks:[]}));element.dataset.state='';};

 async function api(path:string,method='GET',body?:object,blob=false):Promise<unknown> {
  if(refs.current.lost||!refs.current.active||readonly)throw new Error('请登录后重新打开安全控制台。');
  const controller=new AbortController();controllers.current.add(controller);const timeout=window.setTimeout(()=>controller.abort(),12000),epoch=refs.current.epoch;
  try {
   const response=await fetch('/api/v1/admin/plugins/waf'+path,{method,credentials:'same-origin',cache:'no-store',redirect:'error',signal:controller.signal,headers:{Accept:blob?'text/csv':'application/json',...(body?{'Content-Type':'application/json','X-CSRF-Token':element.dataset.csrf||''}:{})},body:body?JSON.stringify({...body,expected_user_id:Number(element.dataset.userId)}):undefined});
   if(epoch!==refs.current.epoch||!refs.current.active)throw new Error('页面状态已变化，请重新加载。');
   if(!response.ok){let message='请求未完成，请稍后重试。';let code='';try{const data=await response.json();message=data.error?.message||message;code=data.error?.code||'';}catch{}
    if(response.status===401||response.status===403||code==='plugins.identity_changed')lose();
    throw new Error(message);
   }
   const data=blob?await response.blob():await response.json();
   if(epoch!==refs.current.epoch||!refs.current.active)throw new Error('页面状态已变化，请重新加载。');
   return data;
  }finally{clearTimeout(timeout);controllers.current.delete(controller);}
 }
 async function refresh(manual=false) {
  if(refs.current.read||refs.current.busy||refs.current.lost||!refs.current.active||readonly)return;
  refs.current.read=true;setReading(true);const epoch=refs.current.epoch;
  try{const data=parseStatus(await api('/status'));if(epoch!==refs.current.epoch)return;
   if(!refs.current.dirty)setDraft(clone(data.settings));setState(data);setOnline(true);if(manual)notify('防护数据已更新。');
  }catch(e){if(!refs.current.active||refs.current.lost)return;setOnline(false);if(manual)notify(e instanceof Error?e.message:'刷新失败',true);}
  finally{refs.current.read=false;setReading(false);}
 }
 useEffect(()=>{
  const tick=window.setInterval(()=>{if(!document.hidden)void refresh();},15000);
  const hide=()=>{refs.current.active=false;refs.current.epoch++;controllers.current.forEach(c=>c.abort());};
  const show=()=>{refs.current.active=true;void refresh();};
  const onVisibility=()=>{if(!document.hidden)void refresh();};
  const before=(event:BeforeUnloadEvent)=>{if(refs.current.dirty){event.preventDefault();event.returnValue='';}};
  const changed=()=>lose();
  const replacement=(event:CustomEvent<{regions:Element[]}>)=>{if(event.detail?.regions?.some(region=>region===element||region.contains(element))){onRemove();}};
  window.addEventListener('pagehide',hide);window.addEventListener('pageshow',show);window.addEventListener('beforeunload',before);
  document.addEventListener('visibilitychange',onVisibility);document.addEventListener('chunnel:session',changed);document.addEventListener('chunnel:admin-before-replace',replacement);
  let channel:BroadcastChannel|undefined;try{channel=new BroadcastChannel('chunnel.social');channel.onmessage=event=>{if(event.data?.type==='session')changed();};}catch{}
  return()=>{clearInterval(tick);hide();channel?.close();window.removeEventListener('pagehide',hide);window.removeEventListener('pageshow',show);window.removeEventListener('beforeunload',before);document.removeEventListener('visibilitychange',onVisibility);document.removeEventListener('chunnel:session',changed);document.removeEventListener('chunnel:admin-before-replace',replacement);};
 },[]);
 useEffect(()=>{if(detail&&!dialog.current?.open)dialog.current?.showModal();if(!detail&&dialog.current?.open)dialog.current.close();},[detail]);
 useEffect(()=>setPage(1),[search,action]);
 useEffect(()=>{element.dataset.wafMotion=String(motion);},[motion,element]);

 async function save(){
  if(locked)return;refs.current.busy=true;refs.current.epoch++;setBusy(true);notify('');
  try{const response=await api('/settings','PUT',{settings:draft}) as {ok:boolean;settings:Settings};if(!response.ok||!response.settings)throw new Error('保存结果无法确认，请刷新核对。');setDraft(clone(response.settings));setState(s=>({...s,settings:response.settings}));notify('防护策略已保存，后续请求将使用新配置。');}
  catch(e){if(!refs.current.lost)notify((e instanceof Error?e.message:'保存失败')+' 请核对配置后重试。',true);}
  finally{refs.current.busy=false;setBusy(false);}
 }
 async function simulate(){
  if(locked)return;let url:URL;try{url=new URL(testURL,'https://waf.example');}catch{notify('请输入有效的测试 URL。',true);return;}
  refs.current.busy=true;setBusy(true);setResult(null);
  try{setResult(await api('/simulate','POST',{settings:draft,input:{ip:testIP,method:'GET',path:url.pathname,query:url.search.slice(1),user_agent:'NewPress WAF Rule Lab',body:''}}) as Decision);}
  catch(e){notify(e instanceof Error?e.message:'模拟失败',true);}finally{refs.current.busy=false;setBusy(false);}
 }
 async function exportEvents(){
  if(locked)return;setBusy(true);refs.current.busy=true;
  try{const query=new URLSearchParams({action,q:search});for(const [key,value] of Object.entries(drill?.filter||{}))if(value!==undefined)query.set(key,String(value));const blob=await api('/export?'+query, 'GET',undefined,true) as Blob;const url=URL.createObjectURL(blob),a=document.createElement('a');a.href=url;a.download='newpress-waf-events.csv';a.click();setTimeout(()=>URL.revokeObjectURL(url),1000);notify('已导出符合筛选条件的保留事件。');}
  catch(e){notify(e instanceof Error?e.message:'导出失败',true);}finally{setBusy(false);refs.current.busy=false;}
 }
 function addAccess(event:FormEvent<HTMLFormElement>){event.preventDefault();if(locked)return;const form=event.currentTarget,values=new FormData(form),network=String(values.get('network')||'').trim();
  if(draft.access.length>=128){notify('最多添加 128 条访问规则。',true);return;}
  if(draft.access.some(e=>e.network===network)){notify('该地址已存在，请先移除原规则。',true);return;}
  const hours=Number(values.get('duration')||0),entry:Access={network,action:String(values.get('action')) as Access['action'],note:String(values.get('note')||''),expires:hours?new Date(Date.now()+hours*3600000).toISOString():'0001-01-01T00:00:00Z'};
  change(s=>({...s,access:[...s.access,entry]}));form.reset();notify('访问规则已加入草稿，保存后生效。');
 }
 function blockIP(ip:string){if(locked)return;if(draft.access.some(e=>e.network===ip)){notify('该 IP 已有访问规则，请在访问控制中查看。',true);setTab('access');return;}if(draft.access.length>=128){notify('访问规则已达上限。',true);return;}
  change(s=>({...s,access:[...s.access,{network:ip,action:'deny',note:'从安全事件添加',expires:new Date(Date.now()+86400000).toISOString()}]}));setDetail(null);setTab('access');notify('已添加 24 小时阻止规则，点击保存策略后生效。');
 }
 function addCustom(event:FormEvent<HTMLFormElement>){event.preventDefault();if(locked)return;const form=event.currentTarget,values=new FormData(form);if(draft.custom.length>=64){notify('最多添加 64 条自定义规则。',true);return;}
  const rule:Custom={id:crypto.randomUUID(),name:String(values.get('name')||''),target:String(values.get('target')),operator:String(values.get('operator')),value:String(values.get('value')||''),action:String(values.get('action')) as Custom['action'],enabled:true};
  change(s=>({...s,custom:[...s.custom,rule]}));form.reset();notify('自定义规则已加入草稿，保存后生效。');
 }

 if(lost)return <div className="waf-session-lost"><Icon name="lock-keyhole"/><h1>登录或权限已变化</h1><p>安全数据已清除，请重新登录后打开控制台。</p><a className="waf-button waf-button-primary" href="/admin/waf/">重新打开</a></div>;
 const start=Math.floor(new Date(state.now).getTime()/3600000)*3600000-(period-1)*3600000;
 const buckets=state.buckets.filter(b=>new Date(b.time).getTime()>=start);
 const byHour=new Map(buckets.map(b=>[Date.parse(b.time),b]));
 const samples=Array.from({length:period},(_,i)=>{const stamp=start+i*3600000;return byHour.get(stamp)||{time:new Date(stamp).toISOString(),requests:0,blocked:0,observed:0};});
 const events=state.events.filter(e=>new Date(e.time).getTime()>=start);
 const totals=buckets.reduce((s,b)=>({requests:s.requests+b.requests,blocked:s.blocked+b.blocked,observed:s.observed+b.observed}),{requests:0,blocked:0,observed:0});
 const sources=aggregate(events,'ip'),ruleCount=Object.values(state.settings.rules).filter(Boolean).length+state.settings.custom.filter(r=>r.enabled).length;
 const filtered=[...state.events].reverse().filter(e=>(!action||e.action===action)&&(!search||`${e.ip} ${e.path} ${e.rule_name} ${e.request_id}`.toLowerCase().includes(search.toLowerCase()))&&(!drill||matchesEvent(e,drill.filter)));
 const pages=Math.max(1,Math.ceil(filtered.length/15)),currentPage=Math.min(page,pages),slice=filtered.slice((currentPage-1)*15,currentPage*15);
 const activeMode=state.settings.mode==='block';
 return <>
  <header className="waf-heading"><div><h1>WAF 安全防护</h1></div><div className="waf-heading-actions"><span className={`waf-sync ${online?'':'is-offline'}`}><i/>{readonly?'只读预览':reading?'正在同步':online?'数据已同步':'同步中断'}</span><button className="waf-button waf-icon-button" title="刷新防护数据" aria-label="刷新防护数据" onClick={()=>void refresh(true)} disabled={readonly||reading||busy}><Icon name="refresh-cw"/></button><button className="waf-button waf-focus-button" onClick={()=>{if(document.fullscreenElement)void document.exitFullscreen();else void element.requestFullscreen().catch(()=>notify("浏览器暂不支持全屏，请使用窗口最大化。",true));}}><Icon name="maximize"/>大屏</button><a className="waf-button" href="/admin/plugins/">插件管理<Icon name="arrow-up-right"/></a></div></header>
  {(message||state.last_error||readonly||!state.enabled)&&<div className={`waf-notice ${error||state.last_error?'is-error':''}`} role="status" aria-live="polite"><Icon name="info"/><span>{message||state.last_error||(readonly?'当前为只读预览。登录并安装插件后即可启用防护。':'插件尚未启用。完成配置后，在插件管理中启用 WAF。')}</span>{message&&<button aria-label="关闭提示" onClick={()=>setMessage('')}><Icon name="x"/></button>}</div>}
  <div className="waf-protection-bar"><span className={`waf-status ${!state.enabled?'is-disabled':''}`}><i/>{state.enabled?(activeMode?'实时防护已开启':'观察模式运行中'):'防护尚未启用'}</span><span className="waf-protection-mode">{activeMode?'主动拦截':'安全观察'}</span><span className="waf-protection-detail"><b>{ruleCount}</b> 项规则生效 <em>·</em> 每 IP 限速 <b>{number(state.settings.rate_per_minute)}</b> 次 / 分钟</span><button onClick={()=>go('rules')}>配置防护策略<Icon name="arrow-up-right"/></button></div>
  <nav className="waf-tabs" aria-label="WAF 工作区" role="tablist" onKeyDown={event=>{if(event.key!=='ArrowRight'&&event.key!=='ArrowLeft')return;event.preventDefault();const index=tabs.findIndex(t=>t.id===tab),next=tabs[(index+(event.key==='ArrowRight'?1:3))%4]!;go(next.id);document.getElementById(`waf-tab-${next.id}`)?.focus();}}>{tabs.map(t=><button key={t.id} type="button" role="tab" id={`waf-tab-${t.id}`} aria-controls={`waf-${t.id}`} aria-selected={tab===t.id} tabIndex={tab===t.id?0:-1} onClick={()=>go(t.id)}><Icon name={t.icon}/>{t.name}{t.id==='events'&&<span>{number(state.events.length)}</span>}</button>)}<span className="waf-tabs-note"><i/>15 秒自动同步</span></nav>
  <div id={`waf-${tab}`} className="waf-panel" role="tabpanel" aria-labelledby={`waf-tab-${tab}`}>
  {tab==='overview'&&<>
   <div className="waf-section-heading waf-overview-heading"><div><h2>防护总览</h2></div><div className="waf-period" aria-label="统计范围">{[24,168].map(n=><button key={n} aria-pressed={period===n} onClick={()=>setPeriod(n)}>{n===24?'近 24 小时':'近 7 天'}</button>)}</div></div>
   <div className="waf-metrics">{[{title:'检测请求',value:totals.requests,color:'#5a91ae',detail:'所选时段内的请求总量',values:samples.map(b=>b.requests)},{title:'已拦截请求',value:totals.blocked,color:'#b9896b',detail:`占总请求 ${totals.requests?(totals.blocked/totals.requests*100).toFixed(1):0}%`,values:samples.map(b=>b.blocked)},{title:'观察事件',value:totals.observed,color:'#b4a16b',detail:'命中规则并放行的请求',values:samples.map(b=>b.observed)},{title:'风险来源',value:sources.length,color:'#7e96a5',detail:'保留事件中的独立 IP',values:samples.map(b=>new Set(events.filter(e=>Math.floor(Date.parse(e.time)/3600000)===Math.floor(Date.parse(b.time)/3600000)).map(e=>e.ip)).size)}].map(metric=><article key={metric.title}><div className="waf-metric-top"><span>{metric.title}</span></div><div className="waf-metric-value"><strong>{number(metric.value)}<small>{metric.title==='风险来源'?'个':'次'}</small></strong><Sparkline values={metric.values} color={metric.color}/></div><div className="waf-metric-bottom"><span><i style={{background:metric.color}}/>{metric.detail}</span></div></article>)}</div>
   <MapOverview state={state} events={events} buckets={buckets} onInspect={inspect} onConfigure={configureGeo}/>
   <div className="waf-grid waf-chart-grid"><Card title="请求与拦截趋势" subtitle="按小时聚合 · 站点时区" action={<div className="waf-legend"><span><i className="blue"/>检测请求</span><span><i className="teal"/>已拦截</span></div>}><Trend buckets={state.buckets} now={state.now} period={period}/></Card><Card title="威胁构成" subtitle="所选时段内保留的命中事件" action={<Icon name="chart-pie"/>}><Distribution events={events}/></Card></div>
   <Insights state={state} events={events} buckets={buckets} onInspect={inspect} onConfigure={configureGeo} motion={motion} onMotion={()=>setMotion(v=>!v)}/>
   <div className="waf-grid waf-bottom-grid"><Card title="最新安全事件" subtitle="最近 5 条命中事件" action={<button className="waf-link" onClick={()=>go('events')}>查看全部<Icon name="arrow-up-right"/></button>}>{events.length?<div className="waf-recent">{events.slice(-5).reverse().map(e=><button key={e.id} onClick={()=>setDetail(e)}><span className={`waf-recent-icon ${e.action==='block'?'red':'amber'}`}><Icon name={e.action==='block'?'shield-ban':'scan-eye'}/></span><span className="waf-recent-copy"><strong>{e.rule_name}</strong><span><code>{e.ip}</code><i/>{time(e.time)}</span></span><span className={`waf-badge ${e.action}`}>{actionName(e.action)}</span><Icon name="chevron-right"/></button>)}</div>:<Empty/>}</Card><Card title="来源 IP 排行" subtitle="按保留事件中的命中次数排序" action={<Icon name="network"/>}>{sources.length?<div className="waf-source-list">{sources.slice(0,5).map((source,i)=><div key={source.name}><span className="waf-source-rank">{String(i+1).padStart(2,'0')}</span><div><code>{source.name}</code><progress value={source.count} max={sources[0]!.count} aria-label={`${source.name} 命中 ${source.count} 次`}/></div><b>{number(source.count)}<small> 次</small></b><button className="waf-source-inspect" aria-label={`查看 ${source.name} 的事件`} onClick={()=>{setSearch(source.name);setAction('');setDrill(null);go('events');}}><Icon name="arrow-up-right"/></button></div>)}</div>:<Empty title="暂无风险来源" text="发现异常访问后，按命中次数自动排序。" icon="network"/>}<div className="waf-card-note"><Icon name="info"/>来源 IP 沿用站点可信代理设置。</div></Card></div>
  </>}
  {tab==='rules'&&<>
   <div className="waf-section-heading"><div><h2>防护策略</h2><p>调整检测规则，保存后对后续请求生效</p></div><span className="waf-tag">配置版本 v{state.settings.version}</span></div>
   <fieldset className="waf-fieldset" disabled={locked}><div className="waf-mode-options">{[{id:'block',name:'主动拦截',icon:'shield-check',description:'阻止命中拦截规则的请求'},{id:'observe',name:'安全观察',icon:'scan-eye',description:'记录命中事件并放行请求'}].map(mode=><label key={mode.id} className={draft.mode===mode.id?'is-selected':''}><input type="radio" name="waf-mode" value={mode.id} checked={draft.mode===mode.id} onChange={()=>change(s=>({...s,mode:mode.id as Settings['mode']}))}/><span className="waf-mode-symbol"><Icon name={mode.icon}/></span><span><strong>{mode.name}</strong><small>{mode.description}</small></span></label>)}</div>
   <div className="waf-grid waf-rules-grid"><Card title="核心防护规则" subtitle="独立开关 · 启发式特征检测" action={<span className="waf-tag">8 项防护</span>}><div className="waf-rule-list">{state.rules.map(rule=><label key={rule.id}><span className="waf-rule-icon"><Icon name={rule.icon}/></span><span className="waf-rule-copy"><strong>{rule.name}<em className={`waf-severity ${rule.severity}`}>{severityName(rule.severity)}</em></strong><small>{rule.description}</small></span><span className="waf-switch"><input type="checkbox" aria-label={rule.name} checked={!!draft.rules[rule.id]} onChange={e=>change(s=>({...s,rules:{...s.rules,[rule.id]:e.target.checked}}))}/><span/></span></label>)}</div></Card>
   <div className="waf-settings-stack"><Card title="防护参数" subtitle="请求频率、检查大小和日志保留时间" action={<Icon name="settings-2"/>}><div className="waf-fields"><label>单 IP 每分钟请求上限<div className="waf-input-unit"><input type="number" min="10" max="10000" value={draft.rate_per_minute} onChange={e=>change(s=>({...s,rate_per_minute:Number(e.target.value)}))}/><span>次 / 分钟</span></div><small>固定一分钟窗口，按当前服务进程独立计数。</small></label><label>文本请求体检查上限<div className="waf-input-unit"><input type="number" min="8" max="1024" value={draft.body_limit_kib} onChange={e=>change(s=>({...s,body_limit_kib:Number(e.target.value)}))}/><span>KiB</span></div><small>超限文本由请求边界规则处理。二进制上传检查 URL，不扫描文件正文。</small></label><label>事件保留时间<select value={draft.retention_days} onChange={e=>change(s=>({...s,retention_days:Number(e.target.value)}))}><option value="1">1 天</option><option value="3">3 天</option><option value="7">7 天</option></select><small>最多保留 2,000 条事件；趋势独立保存 7 天。</small></label></div></Card></div></div>
   <Card title="自定义匹配规则" subtitle="按顺序匹配；自定义记录规则不会跳过后续核心防护。" action={<span className="waf-tag">{draft.custom.length} / 64</span>} className="waf-custom-card">{draft.custom.length>0&&<div className="waf-custom-list">{draft.custom.map(rule=><div key={rule.id}><label className="waf-switch"><input type="checkbox" checked={rule.enabled} aria-label={`启用 ${rule.name}`} onChange={e=>change(s=>({...s,custom:s.custom.map(r=>r.id===rule.id?{...r,enabled:e.target.checked}:r)}))}/><span/></label><div><strong>{rule.name}</strong><code>{rule.target} {rule.operator} {rule.value}</code></div><span className={`waf-badge ${rule.action}`}>{rule.action==='block'?'拦截':'仅记录'}</span><button type="button" className="waf-link waf-danger" aria-label={`删除规则 ${rule.name}`} onClick={()=>change(s=>({...s,custom:s.custom.filter(r=>r.id!==rule.id)}))}><Icon name="trash-2"/></button></div>)}</div>}<form className="waf-custom-form" onSubmit={addCustom}><label>规则名称<input name="name" required maxLength={60} placeholder="阻止旧接口探测"/></label><label>匹配字段<select name="target"><option value="path">请求路径</option><option value="query">查询参数</option><option value="user_agent">User-Agent</option><option value="method">请求方法</option></select></label><label>匹配方式<select name="operator"><option value="prefix">开头为</option><option value="contains">包含</option><option value="equals">完全等于</option></select></label><label>匹配值<input name="value" required maxLength={512} placeholder="/legacy-api/" spellCheck={false}/></label><label>命中动作<select name="action"><option value="block">拦截请求</option><option value="log">仅记录</option></select></label><button type="submit" className="waf-button"><Icon name="plus"/>添加规则</button></form></Card>
   <Card title="规则测试" subtitle="使用当前未保存的策略验证请求；不发起目标请求，不写入流量统计。频率限制需使用实际请求验证。" className="waf-lab"><div className="waf-lab-form"><label>测试 URL<input value={testURL} onChange={e=>setTestURL(e.target.value)} maxLength={16000} spellCheck={false}/></label><label>模拟来源 IP<input value={testIP} onChange={e=>setTestIP(e.target.value)} maxLength={64} spellCheck={false}/></label><button className="waf-button waf-button-primary" onClick={()=>void simulate()} type="button"><Icon name="play"/>运行检测</button></div><div className="waf-test-samples"><span>快速填入</span>{[{label:'正常访问',url:'/search?q=hello'},{label:'SQL 注入',url:'/search?q=1%20UNION%20SELECT%20password%20FROM%20users'},{label:'XSS 脚本',url:'/search?q=%3Cscript%3Ealert(1)%3C/script%3E'}].map(sample=><button key={sample.label} onClick={()=>{setTestURL(sample.url);setResult(null);}} type="button">{sample.label}<Icon name="arrow-up-right"/></button>)}</div>{result&&<output className={`waf-test-result ${result.action}`}><Icon name={result.action==='allow'?'circle-check':'shield-alert'}/><div><strong>{actionName(result.action)}{result.rule_name?` · ${result.rule_name}`:''}</strong><p>{result.reason}</p></div></output>}</Card>
   </fieldset>
  </>}
  {tab==='access'&&<>
   <div className="waf-section-heading"><div><h2>访问控制</h2><p>按 IP 或网段设置允许、阻止规则</p></div><span className="waf-tag">{draft.access.length} / 128 条规则</span></div>
   <div className="waf-access-info"><Icon name="info"/><p>支持 IPv4、IPv6 和 CIDR 网段。阻止名单优先；放行来源跳过特征检测和限速。观察模式下只记录。已验证的后台管理请求保留访问，便于修正规则。</p></div>
   <fieldset className="waf-fieldset" disabled={locked}><Card title="IP 访问规则" subtitle="加入草稿后，点击「保存策略」统一生效。" action={<Icon name="list-filter"/>}><form className="waf-access-form" onSubmit={addAccess}><label>IP 地址 / CIDR<input name="network" required maxLength={64} placeholder="203.0.113.10 或 192.0.2.0/24" spellCheck={false}/></label><label>处理方式<select name="action"><option value="deny">阻止访问</option><option value="allow">可信放行</option></select></label><label>有效期<select name="duration"><option value="0">永久</option><option value="1">1 小时</option><option value="24">24 小时</option><option value="168">7 天</option></select></label><label>备注<input name="note" maxLength={120} placeholder="说明添加原因"/></label><button type="submit" className="waf-button waf-button-primary"><Icon name="plus"/>添加</button></form><div className="waf-table-wrap"><table className="waf-table"><thead><tr><th>地址 / 网段</th><th>处理方式</th><th>备注</th><th>到期时间</th><th>操作</th></tr></thead><tbody>{draft.access.map((entry,i)=><tr key={`${entry.network}-${i}`}><td><code>{entry.network}</code></td><td><span className={`waf-badge ${entry.action==='deny'?'block':'allow'}`}>{entry.action==='deny'?'阻止':'放行'}</span></td><td>{entry.note||'—'}</td><td>{time(entry.expires)}{entry.expires&&!entry.expires.startsWith('0001-')&&new Date(entry.expires).getTime()<Date.now()&&<small>（已过期）</small>}</td><td><button className="waf-link waf-danger" aria-label={`移除 ${entry.network}`} onClick={()=>change(s=>({...s,access:s.access.filter((_,index)=>index!==i)}))}>移除</button></td></tr>)}</tbody></table></div>{!draft.access.length&&<Empty title="尚未添加访问规则" text="可按 IP 或 CIDR 网段添加允许或阻止规则。" icon="network"/>}</Card><GeoLookup settings={draft} providerStatus={state.geo_providers} onChange={change} onLookup={async ip=>{const result=await api('/geo/lookup','POST',{ip}) as GeoResult;void refresh();return result;}} locked={locked} dirty={dirty}/><GeoEditor settings={draft} onChange={change} notify={notify} locked={locked}/></fieldset>
  </>}
  {tab==='events'&&<>
   <div className="waf-section-heading"><div><h2>安全事件日志</h2><p>仅记录命中事件，不保存请求正文、查询内容和身份凭据</p></div><button className="waf-button" disabled={locked} onClick={()=>void exportEvents()}><Icon name="download"/>导出 CSV</button></div>
   {drill&&<div className="waf-drill-filter"><Icon name="list-filter"/><span>图表筛选</span><strong>{drill.label}</strong><button onClick={()=>setDrill(null)}>清除筛选</button></div>}<article className="waf-card"><div className="waf-event-toolbar"><label className="waf-search"><Icon name="search"/><input type="search" value={search} onChange={e=>setSearch(e.target.value)} maxLength={200} placeholder="搜索 IP、路径、规则或请求编号" aria-label="搜索安全事件"/></label><select value={action} onChange={e=>setAction(e.target.value)} aria-label="处理动作筛选"><option value="">全部处理动作</option><option value="block">已拦截</option><option value="log">仅观察</option></select><span>{number(filtered.length)} 条记录</span></div><div className="waf-table-wrap"><table className="waf-table waf-events-table"><thead><tr><th>时间 / 请求编号</th><th>命中规则</th><th>来源 IP</th><th>请求路径</th><th>处理结果</th><th>操作</th></tr></thead><tbody>{slice.map(e=><tr key={e.id}><td><span>{time(e.time,true)}</span><code className="waf-request-id">{e.request_id||`#${e.id}`}</code></td><td><strong>{e.rule_name}</strong><small className={`waf-severity ${e.severity}`}>{severityName(e.severity)}</small></td><td><code>{e.ip}</code><small className="waf-event-location">{geoLabel(state.geography[e.ip])}{state.geography[e.ip]?.responded?` · ${state.geography[e.ip]!.score} 分`:""}</small></td><td><span className="waf-method">{e.method}</span><code title={e.path}>{e.path}</code></td><td><span className={`waf-badge ${e.action}`}>{actionName(e.action)}</span></td><td><button className="waf-link" onClick={()=>setDetail(e)}>详情<Icon name="chevron-right"/></button></td></tr>)}</tbody></table></div>{!filtered.length&&<Empty title={search||action?'没有匹配的事件':'暂无安全事件'} text={search||action?'尝试调整关键词或处理动作筛选。':'命中防护策略的请求会自动记录在这里。'}/>}<footer className="waf-pagination"><span>第 {currentPage} / {pages} 页 · 最多保留 {number(state.max_events)} 条事件</span><div><button className="waf-button" disabled={currentPage===1} onClick={()=>setPage(currentPage-1)} aria-label="上一页"><Icon name="chevron-left"/></button><button className="waf-button" disabled={currentPage===pages} onClick={()=>setPage(currentPage+1)} aria-label="下一页"><Icon name="chevron-right"/></button></div></footer></article>
  </>}
  </div>
  <footer className="waf-footnote"><span><Icon name="shield-check"/>NewPress WAF <b>1.2</b></span><p>应用层规则防护 · 可信代理沿用站点配置 · 大流量 DDoS 需配合上游网络防护</p></footer>
  {dirty&&<div className="waf-savebar"><div><span className="waf-dirty-dot"/><strong>策略有未保存的更改</strong><small>保存后应用于后续请求</small></div><div><button className="waf-button" disabled={busy} onClick={()=>{setDraft(clone(state.settings));setResult(null);notify('已撤销未保存的更改。');}}>撤销更改</button><button className="waf-button waf-button-primary" disabled={locked} onClick={()=>void save()}><Icon name="check"/>{busy?'正在处理…':'保存策略'}</button></div></div>}
  <dialog className="waf-detail" ref={dialog} onCancel={()=>setDetail(null)} onClick={e=>{if(e.target===e.currentTarget)setDetail(null);}}>{detail&&<div><header><div><h2>安全事件详情</h2></div><button className="waf-button waf-icon-button" aria-label="关闭详情" onClick={()=>setDetail(null)}><Icon name="x"/></button></header><div className="waf-detail-summary"><span className={`waf-badge ${detail.action}`}>{actionName(detail.action)}</span><h3>{detail.rule_name}</h3><p>{detail.reason}</p></div><dl>{[['事件编号',String(detail.id)],['发生时间',time(detail.time,true)],['来源 IP',detail.ip],['请求方法',detail.method],['请求路径',detail.path],['规则 ID',detail.rule_id],['请求编号',detail.request_id||'—']].map(([label,value])=><div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>{state.geography[detail.ip]&&<GeoEvidence result={state.geography[detail.ip]!}/>}<p className="waf-detail-note">日志不保存请求正文、查询内容和 Cookie。</p><button className="waf-button waf-button-primary" disabled={locked} onClick={()=>blockIP(detail.ip)}><Icon name="ban"/>将此 IP 加入 24 小时阻止草稿</button></div>}</dialog>
 </>;
}

if(host){const mount=host.querySelector<HTMLElement>('[data-waf-mount]');if(mount){try{const initial=parseStatus(JSON.parse(host.dataset.state||''));host.dataset.state='';const root=createRoot(mount);root.render(<App initial={initial} element={host} onRemove={()=>root.unmount()}/>);}catch(error){mount.textContent=error instanceof Error?error.message:'WAF 控制台加载失败';}}}
