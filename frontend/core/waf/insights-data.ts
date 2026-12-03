import type {Bucket,WAFEvent} from './data';

export interface EventFilter {country?:string;severity?:string;rule?:string;method?:string;path?:string;hour?:string;since?:number;until?:number;action?:string}
export function matchesEvent(event:WAFEvent,filter:EventFilter):boolean {
 return (!filter.country||(event.country_code||'unknown')===filter.country)
  &&(!filter.severity||event.severity===filter.severity)
  &&(!filter.rule||event.rule_id===filter.rule)
  &&(!filter.method||event.method===filter.method)
  &&(!filter.path||event.path===filter.path)
  &&(!filter.action||event.action===filter.action)
  &&(!filter.hour||Math.floor(Date.parse(event.time)/3600000)===Math.floor(Date.parse(filter.hour)/3600000))
  &&(filter.since===undefined||Date.parse(event.time)>=filter.since)
  &&(filter.until===undefined||Date.parse(event.time)<filter.until);
}
export function rank(events:WAFEvent[],key:'country_code'|'path'|'method'|'rule_id'|'severity') {
 const counts=new Map<string,number>();
 for(const event of events){const name=event[key]||'unknown';counts.set(name,(counts.get(name)||0)+1);}
 return [...counts].map(([name,count])=>({name,count})).sort((a,b)=>b.count-a.count||a.name.localeCompare(b.name));
}
export function outcomes(buckets:Bucket[]) {
 const total=buckets.reduce((sum,b)=>({requests:sum.requests+b.requests,blocked:sum.blocked+b.blocked,observed:sum.observed+b.observed}),{requests:0,blocked:0,observed:0});
 return {...total,allowed:Math.max(0,total.requests-total.blocked-total.observed)};
}
export function heatmap(buckets:Bucket[],now:string,zone:string) {
 const formatter=new Intl.DateTimeFormat('en-CA',{timeZone:zone,year:'numeric',month:'2-digit',day:'2-digit',hour:'2-digit',hourCycle:'h23'});
 const parts=(date:number)=>{const p=Object.fromEntries(formatter.formatToParts(new Date(date)).map(p=>[p.type,p.value]));return {day:`${p.year}-${p.month}-${p.day}`,hour:Number(p.hour)};};
 const finish=Math.floor(Date.parse(now)/3600000)*3600000,byTime=new Map(buckets.map(b=>[Date.parse(b.time),b]));
 const days=new Map<string,Map<number,Bucket[]>>();
 // Exactly 168 elapsed hours; DST repeated hours occupy the same local cell.
 for(let i=167;i>=0;i--){const t=finish-i*3600000,{day,hour}=parts(t),row=days.get(day)||new Map<number,Bucket[]>();const cell=row.get(hour)||[];cell.push(byTime.get(t)||{time:new Date(t).toISOString(),requests:0,blocked:0,observed:0});row.set(hour,cell);days.set(day,row);}
 return [...days].map(([day,cells])=>({day,cells:Array.from({length:24},(_,hour)=>{const values=cells.get(hour)||[];return {hour,available:!!values.length,times:values.map(b=>b.time),...outcomes(values)};})}));
}
