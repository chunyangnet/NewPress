import {object,text,integer,date,digest} from '../shared/plugin-data-common';

interface Item {id:string;kind:'backup'|'release'|'cache';version:string;bytes:number;created_at:string;protected:string}
interface History {policy:{backups:number;releases:number};revision:string;items:Item[];bytes:number;reclaimable:number}
function parse(value:unknown):History {
  if(!object(value)||!object(value.policy)||!integer(value.policy.backups,1,20)||!integer(value.policy.releases,1,20)||!digest(value.revision)||!integer(value.bytes)||!integer(value.reclaimable,0,value.bytes)||!Array.isArray(value.items)||value.items.length>10000)throw new Error('历史占用响应不完整，请刷新后重试。');
  const seen=new Set<string>();
  for(const item of value.items){
    if(!object(item)||!text(item.id,160)||seen.has(item.id)||!['backup','release','cache'].includes(String(item.kind))||!text(item.version,160)||!integer(item.bytes)||!date(item.created_at)||!text(item.protected,256))throw new Error('历史记录无效，已停止清理操作。');
    if(!new RegExp(item.kind==='cache'?'^cache:download-[0-9]+\\.zip$':`^${item.kind}:[a-f0-9]{32}$`).test(item.id))throw new Error('历史记录标识无效，已停止清理操作。');
    seen.add(item.id);
  }
  return value as unknown as History;
}

export function updateHistoryPanel(root:HTMLElement,api:(path:string,method?:string,body?:Record<string,unknown>)=>Promise<unknown>,action:(fn:()=>Promise<void>)=>Promise<void>,locked:()=>boolean){
  const panel=root.querySelector<HTMLElement>('[data-update-history]');
  if(!panel)return {controls(){},retire(){}};
  const get=<T extends HTMLElement>(name:string)=>{const el=panel.querySelector<T>(`[data-history-${name}]`);if(!el)throw new Error('历史面板不完整');return el;};
  const fields=get<HTMLFieldSetElement>('fields'),backups=get<HTMLInputElement>('backups'),releases=get<HTMLInputElement>('releases'),list=get<HTMLUListElement>('list'),message=get<HTMLElement>('message');
  let current:History|null=null,epoch=0,loading=false;
  function controls(){fields.disabled=locked()||loading;get<HTMLButtonElement>('save').disabled=!current;get<HTMLButtonElement>('cleanup').disabled=!current;for(const button of list.querySelectorAll<HTMLButtonElement>('button'))button.disabled=locked()||loading;}
  const size=(n:number)=>{const units=['B','KiB','MiB','GiB'];const k=n?Math.min(3,Math.floor(Math.log(n)/Math.log(1024))):0;return `${(n/1024**k).toFixed(k?1:0)} ${units[k]}`;};
  function render(h:History){
    current=h;backups.value=String(h.policy.backups);releases.value=String(h.policy.releases);
    get<HTMLElement>('summary').textContent=`占用 ${size(h.bytes)} · 可手动释放 ${size(h.reclaimable)} · ${h.items.length} 项`;
    list.replaceChildren();
    for(const item of h.items){
      const row=document.createElement('li'),detail=document.createElement('div'),title=document.createElement('strong'),meta=document.createElement('small');
      title.textContent=({backup:'升级前备份',release:'历史版本',cache:'下载缓存'})[item.kind]+(item.version?' · '+item.version:'');
      meta.textContent=`${new Date(item.created_at).toLocaleString()} · ${size(item.bytes)}`;
      detail.append(title,meta);row.append(detail);
      if(item.protected){const reason=document.createElement('span');reason.textContent=item.protected;reason.className='np-history-protected';row.append(reason);}
      else{const button=document.createElement('button');button.type='button';button.className='np-update-text-button';button.textContent='删除';button.setAttribute('aria-label','删除'+title.textContent);button.addEventListener('click',()=>{
        if(locked()||loading||!window.confirm(`删除${title.textContent}，释放 ${size(item.bytes)}？删除后无法恢复。`))return;
        void mutate('/history/cleanup','POST',{id:item.id},'已删除所选历史文件');
      });row.append(button);}
      list.append(row);
    }
    if(!h.items.length){const row=document.createElement('li');row.textContent='暂无历史备份或版本文件。';list.append(row);}
    controls();
  }
  async function mutate(path:string,method:string,body:Record<string,unknown>,success:string){
    const at=epoch;
    await action(async()=>{const value=parse(await api(path,method,body));if(at!==epoch)return;render(value);message.textContent=success;});
  }
  async function refresh(){
    if(locked()||loading)return;loading=true;controls();const at=epoch;
    try{const value=parse(await api('/history'));if(at===epoch){render(value);message.textContent='';}}
    catch(error){if(at===epoch)message.textContent=error instanceof Error?error.message:'无法读取历史占用';}
    finally{if(at===epoch){loading=false;controls();}}
  }
  get<HTMLButtonElement>('refresh').addEventListener('click',()=>void refresh());
  get<HTMLFormElement>('form').addEventListener('submit',event=>{
    event.preventDefault();if(locked()||loading||!current||!get<HTMLFormElement>('form').checkValidity())return;
    void mutate('/history/policy','PUT',{revision:current.revision,backups:backups.valueAsNumber,releases:releases.valueAsNumber},'保留规则已保存，空闲时自动轮替清理');
  });
  get<HTMLButtonElement>('cleanup').addEventListener('click',()=>{
    if(locked()||loading||!current||!window.confirm('按当前保留规则清理旧版本、旧备份和下载缓存？受保护文件会保留。'))return;
    void mutate('/history/cleanup','POST',{},'已按保留规则清理');
  });
  panel.addEventListener('toggle',()=>{if((panel as HTMLDetailsElement).open&&!current)void refresh();});
  controls();
  return {controls,retire(){epoch++;loading=false;current=null;list.replaceChildren();get<HTMLElement>('summary').textContent='展开查看历史占用';controls();}};
}
