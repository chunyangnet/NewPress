import {useMemo,useState} from 'react';
import type {GeoResult,WAFEvent} from './data';
import {number} from './data';
import {Canvas,arc,dot,label,line,useDarkTheme} from './canvas';
import {Icon} from './visuals';
import {rank} from './insights-data';
import {world} from './world-data';

export const countries=world.filter(c=>c.code).sort((a,b)=>a.name.localeCompare(b.name,'zh-CN'));
export const countryName=(code:string)=>countries.find(c=>c.code===code)?.name||'未定位';
const mapWidth=920,mapHeight=442;
// A compact equal-area-looking atlas: longitude spacing narrows toward the
// poles. Coordinates remain approximate country labels, never IP precision.
const project=(x:number,y:number)=>{const lat=84-y/2.4;return [460+(x-432)*.97*Math.cos(lat*Math.PI/360),42+y*.89];};

export function ThreatMap({events,onCountry,onConfigure,configured,automatic,geography}:{events:WAFEvent[];onCountry:(code:string)=>void;onConfigure:()=>void;configured:number;automatic:boolean;geography:Record<string,GeoResult>}) {
 const dark=useDarkTheme();
 const [view,setView]=useState<'flows'|'heat'>('flows'),[zoom,setZoom]=useState(1),[focus,setFocus]=useState(''),[selected,setSelected]=useState('');
 const groups=useMemo(()=>rank(events,'country_code'),[events]),counts=new Map(groups.map(g=>[g.name,g.count]));
 const known=groups.filter(g=>g.name!=='unknown'&&countries.some(c=>c.code===g.name)),unknown=counts.get('unknown')||0,located=known.reduce((s,g)=>s+g.count,0),maximum=Math.max(1,...known.map(g=>g.count));
 const active=selected||known[0]?.name||'',activeCountry=countries.find(c=>c.code===active),center=countries.find(c=>c.code===focus),origin=center?project(center.x,center.y):[460,208];
 const place=(x:number,y:number)=>{const pt=project(x,y);return [460+(pt[0]!-origin[0]!)*zoom,208+(pt[1]!-origin[1]!)*zoom];};
 const select=(code:string)=>{setSelected(code);if(zoom>1)setFocus(code);};
 const markers=known.slice(0,32).map(g=>{const c=countries.find(c=>c.code===g.name)!;return {...c,count:g.count,point:place(c.x,c.y)};});
 // Rasterize the geographic layer once per selection/zoom/data change. Flow
 // animation only composites the cached bitmap and a handful of particles.
 const background=useMemo(()=>{
  const bitmap=document.createElement('canvas');bitmap.width=mapWidth*2;bitmap.height=mapHeight*2;const ctx=bitmap.getContext('2d')!;ctx.scale(2,2);
  const halo=ctx.createRadialGradient(460,210,15,460,210,440);halo.addColorStop(0,dark?'#7cbbdf0f':'#87bde719');halo.addColorStop(1,'#7cbbdf00');ctx.fillStyle=halo;ctx.fillRect(0,0,mapWidth,mapHeight);
  ctx.save();ctx.beginPath();ctx.rect(12,18,896,375);ctx.clip();
  for(let lon=-180;lon<=180;lon+=30){const pts=[];for(let lat=-60;lat<=80;lat+=3)pts.push(place((lon+180)*2.4,(84-lat)*2.4));line(ctx,pts,dark?'#9dbeda0d':'#47779c0d');}
  for(let lat=-60;lat<=80;lat+=20){const pts=[];for(let lon=-180;lon<=180;lon+=5)pts.push(place((lon+180)*2.4,(84-lat)*2.4));line(ctx,pts,dark?'#9dbeda0d':'#47779c0d');}
  world.forEach(c=>{const n=counts.get(c.code)||0;ctx.beginPath();c.rings.forEach(ring=>{ring.forEach((pt,i)=>{const [x,y]=place(pt[0]!,pt[1]!);if(i)ctx.lineTo(x!,y!);else ctx.moveTo(x!,y!);});ctx.closePath();});ctx.fillStyle=active===c.code?(dark?'#477590':'#a6c7dc'):view==='heat'&&n?`rgba(82,142,177,${.18+n/maximum*.45})`:n?(dark?'#304b5d':'#b9d0de'):(dark?'#253747':'#e0e7ed');ctx.fill('evenodd');ctx.strokeStyle=active===c.code?(dark?'#9ec5de99':'#78a5c3'):(dark?'#96badb24':'#9fb6c557');ctx.lineWidth=.55;ctx.stroke();});
  ctx.restore();
  for(let x=18;x<910;x+=38){dot(ctx,x,15,1,dark?'#a9c6df29':'#7c96ac40');dot(ctx,x,410,1,dark?'#a9c6df29':'#7c96ac40');}
  label(ctx,'西经 180°',23,433,dark?'#7192ac':'#849baa',9);label(ctx,'0°',460,433,dark?'#7192ac':'#849baa',9,'center');label(ctx,'东经 180°',895,433,dark?'#7192ac':'#849baa',9,'right');
  return bitmap;
 },[events,zoom,focus,active,view,dark]);
 return <article className="waf-world" aria-label="事件来源分布" data-view={view} data-zoom={zoom}>
  <header className="waf-world-heading"><div><h3>事件来源分布</h3></div><div className="waf-world-switch" aria-label="地图视图"><button aria-pressed={view==='flows'} onClick={()=>setView('flows')}>攻击流向</button><button aria-pressed={view==='heat'} onClick={()=>setView('heat')}>区域热度</button></div></header>
  <div className="waf-world-body"><div className="waf-world-main"><div className="waf-map-stats"><span><b>{number(located)}</b><small>已定位事件</small></span><span><b>{known.length.toString().padStart(2,'0')}</b><small>国家 / 地区</small></span><span><b>{events.length?(located/events.length*100).toFixed(0):0}<em>%</em></b><small>定位覆盖</small></span></div>
   <div className="waf-world-canvas"><Canvas width={mapWidth} height={mapHeight} label={`全球地图，${known.length} 个已定位地区，${unknown} 条未定位事件`} animate={view==='flows'} draw={(ctx,stamp)=>{
    ctx.drawImage(background,0,0,mapWidth,mapHeight);
    const target=[460,385];
    if(view==='flows'){markers.slice(0,12).forEach((m,i)=>{const [x,y]=m.point;if(x!<16||x!>904||y!<18||y!>370)return;const cx=x!+(target[0]!-x!)*.25,cy=Math.max(140,y!+80);ctx.beginPath();ctx.moveTo(x!,y!);ctx.quadraticCurveTo(cx,cy,target[0]!,target[1]!);const gradient=ctx.createLinearGradient(x!,y!,target[0]!,target[1]!);gradient.addColorStop(0,active===m.code?(dark?'#b8dbeccc':'#4e8bbccc'):(dark?'#6ba1c680':'#6c9db777'));gradient.addColorStop(1,dark?'#88bada16':'#6c9db71a');ctx.strokeStyle=gradient;ctx.lineWidth=active===m.code?1.4:.7;ctx.stroke();const t=((stamp/6000+i*.137)%1),px=(1-t)**2*x!+2*(1-t)*t*cx+t*t*target[0]!,py=(1-t)**2*y!+2*(1-t)*t*cy+t*t*target[1]!;ctx.shadowBlur=8;ctx.shadowColor='#b5e2ff';dot(ctx,px,py,1.6,dark?'#c5eaff':'#4f93c3');ctx.shadowBlur=0;});
     arc(ctx,460,385,18,0,Math.PI*2,dark?'#93c5e533':'#779db433',1);arc(ctx,460,385,29,0,Math.PI*2,dark?'#93c5e510':'#779db418',1);dot(ctx,460,385,8,dark?'#99bdd8':'#668eac');line(ctx,[[456,385],[459,388],[464,382]],dark?'#1b3447':'#ffffff',1.6);
    }
    markers.forEach((m,i)=>{const [x,y]=m.point;if(x!<16||x!>904||y!<18||y!>370)return;const t=stamp?(stamp/2800+i*.21)%1:.35;arc(ctx,x!,y!,5+t*12,0,Math.PI*2,`rgba(113,174,213,${.5*(1-t)})`,1);dot(ctx,x!,y!,3,active===m.code?(dark?'#fff1c5':'#477fa8'):(dark?'#abcde6':'#73a3bf'));});
   }}/>
   <div className="waf-map-hit-layer" aria-label="地图地区">{markers.map(m=>{const [x,y]=m.point;return x!>=16&&x!<=904&&y!>=18&&y!<=370?<button key={m.code} className={`waf-map-marker ${m.code===active?'is-selected':''}`} style={{left:`${x!/mapWidth*100}%`,top:`${y!/mapHeight*100}%`}} aria-label={`选择地区 ${m.name}`} onClick={()=>select(m.code)} title={`${m.name} · ${m.count} 条事件`}><span>{m.name}<b>{number(m.count)}</b></span></button>:null;})}</div>
   {!located&&<div className="waf-map-empty"><strong>暂无已定位事件</strong><p>{unknown?`${number(unknown)} 条事件尚未匹配`:'公网事件将在后台查询归属地。'}</p><button onClick={onConfigure}>配置归属地 →</button></div>}
   <div className="waf-map-tools"><button aria-label="放大地图" disabled={zoom>=2.2} onClick={()=>{setZoom(z=>Math.min(2.2,z+.4));if(active)setFocus(active);}}>+</button><button aria-label="缩小地图" disabled={zoom<=1} onClick={()=>setZoom(z=>Math.max(1,z-.4))}>−</button><button aria-label="重置地图" onClick={()=>{setZoom(1);setFocus('');}}>⛶</button></div><span className="waf-map-node-note">{view==='flows'?'本站防护节点 · 示意位置':'深浅反映保留事件数量'}</span>
  </div></div><aside className="waf-map-sidebar"><div className="waf-map-sidebar-title"><span>来源地区</span></div><div className="waf-map-ranks">{known.length?known.slice(0,6).map((g,i)=><button key={g.name} className={active===g.name?'is-selected':''} onClick={()=>select(g.name)}><span className="waf-map-rank">{String(i+1).padStart(2,'0')}</span><span className="waf-map-country-name">{countryName(g.name)}<progress value={g.count} max={maximum}/></span><b>{number(g.count)}</b></button>):<p className="waf-map-wait">暂无已定位来源</p>}</div><div className="waf-map-selection"><span>当前选中</span><strong>{activeCountry?.name||'—'}<small>{active?number(counts.get(active)||0):0} 条事件</small></strong><span className="waf-map-confidence">{(()=>{const ips=new Set(events.filter(e=>e.country_code===active).map(e=>e.ip)),list=Object.entries(geography).filter(([ip,g])=>ips.has(ip)&&g.country_code===active).map(([,g])=>g),scores=list.filter(g=>g.responded>0);return scores.length?`国家置信度 ${Math.min(...scores.map(g=>g.score))}–${Math.max(...scores.map(g=>g.score))} 分${scores.some(g=>g.status==='conflict')?' · 存在分歧':''}`:list.some(g=>g.status==='manual')?'手动网段映射':'暂无定位结果';})()}</span><button disabled={!active} onClick={()=>onCountry(active)}>查看该地区事件<Icon name="arrow-up-right"/></button></div><button className="waf-map-unknown" disabled={!unknown} onClick={()=>onCountry('unknown')}><span><i/>未定位来源</span><b>{number(unknown)}<Icon name="chevron-right"/></b></button></aside></div>
  <footer><span><i/>{automatic?'自动定位已开启':'自动定位已关闭'}{configured?` · ${configured} 条手动映射`:''}<em>·</em>底图：Natural Earth · 地区位置示意</span><button onClick={onConfigure}>管理归属地<Icon name="arrow-up-right"/></button></footer>
 </article>;
}
