import {useEffect,useRef,useState} from 'react';
import type {FormEvent} from 'react';
import type {GeoProviderStatus,GeoResult,Settings} from './data';
import {time} from './data';
import {countryName} from './map';
import {Card,Icon} from './visuals';

const providers=[{id:'freeipapi',name:'FreeIPAPI',domain:'free.freeipapi.com',limit:'免费 60 次/分钟'},{id:'countryis',name:'country.is',domain:'api.country.is',limit:'免费 10 次/秒'},{id:'ipwhois',name:'ipwho.is',domain:'ipwho.is',limit:'免费 1,000 次/天'}];
const statusName=(status:string)=>({resolved:'已定位',manual:'手动映射',pending:'查询中',busy:'等待空闲',disabled:'自动查询已关闭',private:'非公网地址',unavailable:'暂未查到',conflict:'来源存在分歧'}[status]||'未定位');
const confidenceName=(confidence:string)=>({high:'高',medium:'中',low:'低',conflict:'冲突',manual:'手动',unknown:'未知'}[confidence]||'未知');
export const geoLabel=(geo:GeoResult|undefined)=>geo?.country_code?countryName(geo.country_code):geo?statusName(geo.status):'未定位';

export function GeoEvidence({result}:{result:GeoResult}){
 return <section className="waf-geo-evidence" aria-label="IP 定位结果" aria-live="polite">
  <div className="waf-geo-result-head"><div><span>{statusName(result.status)}</span><strong>{result.country_code?countryName(result.country_code):'未定位'}{(result.region||result.city)&&<small>{[result.region,result.city].filter(Boolean).join(' · ')}</small>}</strong><code>{result.ip}</code></div><div className={`waf-geo-score is-${result.confidence}`}><b>{result.responded?result.score:'—'}{result.responded>0&&<small>/100</small>}</b><span>{result.status==='manual'?'手动修正，不计分':`国家置信度 · ${confidenceName(result.confidence)}`}</span></div></div>
  {result.sources.length>0&&<><div className="waf-geo-agreement"><span>{result.agreement} / {result.responded} 个有效结果一致</span><span>{result.responded} / {result.sources.length} 个接口返回位置</span></div><div className="waf-geo-sources">{result.sources.map(source=><div key={source.provider} className={source.status==='ok'?'has-location':'has-error'}><div><strong>{providers.find(p=>p.id===source.provider)?.name||source.provider}</strong><span>{source.status==='ok'?(source.country_code===result.country_code?'支持当前结果':'不同结果'):source.status==='limited'?'限流':'查询失败'}</span></div><p>{source.status==='ok'?[countryName(source.country_code||''),source.region,source.city].filter(Boolean).join(' · '):source.message||'暂无结果'}</p><small>{source.duration_ms>0?`${source.duration_ms} 毫秒`:'未发起请求'}</small></div>)}</div></>}
  <p className="waf-geo-explanation">{result.status==='manual'?'已采用手动网段映射。移除映射并保存后，可使用自动查询。':result.status==='private'?'私网、回环、保留和测试地址不向外部接口查询。':result.status==='disabled'?'启用 WAF 和自动定位并保存后，可查询公网来源。':result.status==='pending'||result.status==='busy'?'后台正在处理，可稍后再次查询；不会重复查询已在处理的 IP。':'评分仅衡量国家或地区结果的一致性，不是准确率。多个接口可能使用相同数据库；城市以各接口原始结果为准。'}</p>
  {!result.queried_at.startsWith('0001-')&&<footer><span>{result.cached?'缓存结果':'最近查询'} · {time(result.queried_at,true)}</span><span>到期 {time(result.expires_at,true)}</span></footer>}
 </section>;
}

export function GeoLookup({settings,providerStatus,onChange,onLookup,locked,dirty}:{settings:Settings;providerStatus:GeoProviderStatus[];onChange:(update:(s:Settings)=>Settings)=>void;onLookup:(ip:string)=>Promise<GeoResult>;locked:boolean;dirty:boolean}){
 const [ip,setIP]=useState(''),[loading,setLoading]=useState(false),[result,setResult]=useState<GeoResult|null>(null),[error,setError]=useState('');
 const alive=useRef(true);useEffect(()=>{alive.current=true;return()=>{alive.current=false;};},[]);
 useEffect(()=>{setResult(null);},[settings.version]);
 function provider(id:string,enabled:boolean){onChange(s=>({...s,geo_lookup:{...s.geo_lookup,providers:enabled?[...s.geo_lookup.providers,id]:s.geo_lookup.providers.filter(p=>p!==id)}}));}
 async function lookup(event:FormEvent<HTMLFormElement>){event.preventDefault();if(locked||loading)return;setLoading(true);setError('');setResult(null);try{const value=await onLookup(ip.trim());if(alive.current)setResult(value);}catch(e){if(alive.current)setError(e instanceof Error?e.message:'查询失败');}finally{if(alive.current)setLoading(false);}}
 return <Card title="IP 自动定位" subtitle="对比多个接口的归属地，自动更新事件和地图。" className="waf-geo-lookup" action={<label className="waf-switch"><input type="checkbox" aria-label="启用 IP 自动定位" checked={settings.geo_lookup.enabled} disabled={locked} onChange={e=>onChange(s=>({...s,geo_lookup:{...s.geo_lookup,enabled:e.target.checked}}))}/><span/></label>}>
  <p className="waf-geo-disclosure">开启后，服务器会将事件中的公网 IP 发送给下方勾选的接口。仅发送 IP；手动映射优先。更改后点击「保存策略」生效。</p>
  <div className="waf-geo-providers">{providers.map(p=>{const live=providerStatus.find(item=>item.id===p.id),cooling=live&&Date.parse(live.cooldown_until)>Date.now();return <label key={p.id} className={settings.geo_lookup.providers.includes(p.id)?'is-selected':''}><span className="waf-geo-provider-top"><strong>{p.name}</strong><input type="checkbox" aria-label={`使用 ${p.name}`} checked={settings.geo_lookup.providers.includes(p.id)} disabled={locked} onChange={e=>provider(p.id,e.target.checked)}/></span><span>{p.limit}</span><code>{p.domain}</code><small>{live?`今日已用 ${live.used_today} 次`:'尚未查询'}{cooling?` · 冷却至 ${time(live.cooldown_until,true)}`:''}</small>{live?.last_message&&<small className="waf-geo-provider-error">{live.last_message}</small>}</label>;})}</div>
  <div className="waf-geo-lookup-body"><form onSubmit={lookup}><label>查询公网 IP<input aria-label="查询公网 IP" disabled={loading||locked} required maxLength={64} spellCheck={false} placeholder="IPv4 或 IPv6 地址" value={ip} onChange={e=>{setIP(e.target.value);setResult(null);setError('');}}/></label><button className="waf-button" type="submit" disabled={locked||loading||dirty}><Icon name="search"/>{loading?'查询中…':'查询归属地'}</button></form>{dirty&&<p className="waf-geo-explanation">先保存策略，再使用已选接口查询。</p>}{error&&<p role="alert" className="waf-danger">{error}</p>}{result?<GeoEvidence result={result}/>:<div className="waf-geo-method"><span>评分说明</span><p>单来源 45 分，两个一致 80 分，三个一致 95 分。发生冲突时降分；无多数结果保留为未定位。成功结果最多缓存 24 小时，失败稍后重试。</p></div>}</div>
 </Card>;
}
