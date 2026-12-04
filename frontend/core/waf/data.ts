export interface Rule {id:string;name:string;description:string;severity:string;icon:string}
export interface Access {network:string;action:'allow'|'deny';note:string;expires:string}
export interface Custom {id:string;name:string;target:string;operator:string;value:string;action:'block'|'log';enabled:boolean}
export interface GeoNetwork {network:string;country:string}
export interface GeoSettings {enabled:boolean;providers:string[]}
export interface GeoSource {provider:string;status:string;country_code?:string;region?:string;city?:string;message?:string;duration_ms:number}
export interface GeoResult {ip:string;status:string;country_code?:string;region?:string;city?:string;score:number;confidence:string;agreement:number;responded:number;sources:GeoSource[];queried_at:string;expires_at:string;cached:boolean}
export interface GeoProviderStatus {id:string;name:string;limit:string;enabled:boolean;used_today:number;cooldown_until:string;last_message:string}
export interface Settings {version:number;mode:'block'|'observe';rules:Record<string,boolean>;rate_per_minute:number;body_limit_kib:number;retention_days:number;access:Access[];custom:Custom[];geo_networks:GeoNetwork[];geo_lookup:GeoSettings}
export interface Decision {action:string;rule_id:string;rule_name:string;severity:string;reason:string}
export interface WAFEvent extends Decision {id:number;time:string;ip:string;method:string;path:string;request_id:string;country_code?:string}
export interface Bucket {time:string;requests:number;blocked:number;observed:number}
export interface Status {enabled:boolean;settings:Settings;rules:Rule[];since:string;now:string;events:WAFEvent[];buckets:Bucket[];last_error:string;max_events:number;geography:Record<string,GeoResult>;geo_providers:GeoProviderStatus[]}
export const number = (v:number)=>new Intl.NumberFormat('zh-CN').format(v);
export const timezone=document.documentElement.dataset.siteTimezone||'Asia/Shanghai';
export function time(value:string,full=false):string {
  if(!value||value.startsWith('0001-'))return '永久';
  try{return new Intl.DateTimeFormat('zh-CN',{timeZone:timezone,month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',...(full?{second:'2-digit'}:{})}).format(new Date(value));}catch{return '—';}
}
export function hour(value:string):string {try{return new Intl.DateTimeFormat('zh-CN',{timeZone:timezone,hour:'2-digit',minute:'2-digit',hour12:false}).format(new Date(value));}catch{return '—';}}
export function parseStatus(value:unknown):Status {
  const v=value as Status;
  if(!v||typeof v.enabled!=='boolean'||!v.settings||!Number.isSafeInteger(v.settings.version)||!['block','observe'].includes(v.settings.mode)||!Array.isArray(v.rules)||!Array.isArray(v.events)||!Array.isArray(v.buckets)||!Array.isArray(v.settings.access)||!Array.isArray(v.settings.custom)||!v.settings.rules)throw new Error('防护数据格式无效，请重新加载页面。');
  v.settings.geo_networks=Array.isArray(v.settings.geo_networks)?v.settings.geo_networks:[];
  v.settings.geo_lookup=v.settings.geo_lookup||{enabled:false,providers:[]};
  v.geography=v.geography||{};v.geo_providers=v.geo_providers||[];
  return v;
}
export const clone=(value:Settings):Settings=>structuredClone(value);
export const actionName=(value:string)=>value==='block'?'已拦截':value==='log'?'仅观察':'已放行';
export const severityName=(value:string)=>({critical:'严重',high:'高危',medium:'中危'}[value]||'低危');
export const colors=['#5a91ae','#d09b82','#9bb8aa','#8491a6','#c9b77d','#9a9fa8'];
export function aggregate(events:WAFEvent[],key:'rule_name'|'ip') {const map=new Map<string,number>();events.forEach(e=>map.set(e[key],(map.get(e[key])||0)+1));return [...map].map(([name,count])=>({name,count})).sort((a,b)=>b.count-a.count||a.name.localeCompare(b.name));}
