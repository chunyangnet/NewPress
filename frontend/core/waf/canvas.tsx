import {useEffect,useRef,useState} from 'react';
import type {CSSProperties,PointerEvent,ReactNode} from 'react';

export type Paint=(context:CanvasRenderingContext2D,time:number,dark:boolean)=>void;

// High-DPI drawing, suspended offscreen and in hidden tabs. Both the dashboard
// motion control and the operating system's reduced-motion setting are honored.
export function Canvas({width,height,draw,label,className='',animate=false,children,onPoint,onLeave}:{width:number;height:number;draw:Paint;label:string;className?:string;animate?:boolean;children?:ReactNode;onPoint?:(x:number,y:number)=>void;onLeave?:()=>void}) {
 const ref=useRef<HTMLCanvasElement>(null),paint=useRef(draw),redraw=useRef<()=>void>(()=>{});paint.current=draw;
 useEffect(()=>{
  const canvas=ref.current!,context=canvas.getContext('2d');if(!context)return;
  const root=canvas.closest('[data-waf]')!,media=matchMedia('(prefers-reduced-motion: reduce)');let frame=0,visible=true,last=0,ended=false;
  const active=()=>animate&&visible&&!document.hidden&&!media.matches&&root.getAttribute('data-waf-motion')!=='false';
  const render=(stamp=0)=>{if(ended)return;const rect=canvas.getBoundingClientRect();if(rect.width<1||rect.height<1)return;const ratio=Math.min(devicePixelRatio||1,2),w=Math.round(rect.width*ratio),h=Math.round(rect.height*ratio);
   if(canvas.width!==w||canvas.height!==h){canvas.width=w;canvas.height=h;}context.setTransform(w/width,0,0,h/height,0,0);context.clearRect(0,0,width,height);context.save();paint.current(context,active()?stamp:0,document.documentElement.dataset.theme==='dark');context.restore();canvas.dataset.motion=active()?'running':'paused';canvas.dataset.painted='true';};
  const tick=(stamp:number)=>{if(stamp-last>=32){render(stamp);last=stamp;}if(active())frame=requestAnimationFrame(tick);};
  const schedule=()=>{cancelAnimationFrame(frame);render();if(active())frame=requestAnimationFrame(tick);};redraw.current=schedule;
  const resize=new ResizeObserver(schedule);resize.observe(canvas);
  const intersection=new IntersectionObserver(entries=>{visible=entries[0]?.isIntersecting??true;schedule();});intersection.observe(canvas);
  const theme=new MutationObserver(schedule);theme.observe(document.documentElement,{attributes:true,attributeFilter:['data-theme']});theme.observe(root,{attributes:true,attributeFilter:['data-waf-motion']});
  media.addEventListener('change',schedule);document.addEventListener('visibilitychange',schedule);window.addEventListener('resize',schedule);schedule();
  return()=>{ended=true;cancelAnimationFrame(frame);resize.disconnect();intersection.disconnect();theme.disconnect();media.removeEventListener('change',schedule);document.removeEventListener('visibilitychange',schedule);window.removeEventListener('resize',schedule);redraw.current=()=>{};};
 },[width,height,animate]);
 useEffect(()=>redraw.current(),[draw]);
 const point=(event:PointerEvent<HTMLCanvasElement>)=>{const rect=event.currentTarget.getBoundingClientRect();onPoint?.((event.clientX-rect.left)/rect.width*width,(event.clientY-rect.top)/rect.height*height);};
 return <div className={`waf-canvas ${className}`} style={{aspectRatio:`${width}/${height}`} as CSSProperties}><canvas ref={ref} role="img" aria-label={label} onPointerMove={point} onPointerLeave={onLeave}>{label}</canvas>{children}</div>;
}
export function useDarkTheme(){const [dark,setDark]=useState(()=>document.documentElement.dataset.theme==='dark');useEffect(()=>{const observer=new MutationObserver(()=>setDark(document.documentElement.dataset.theme==='dark'));observer.observe(document.documentElement,{attributes:true,attributeFilter:['data-theme']});return()=>observer.disconnect();},[]);return dark;}
export const palette=(dark:boolean)=>({ink:dark?'#e3e9ef':'#2c3a48',muted:dark?'#93a6b5':'#788b99',line:dark?'#2c3b4a':'#e8edf1',track:dark?'#2b3946':'#edf1f4',accent:dark?'#a2cee3':'#548ba6'});
export function line(ctx:CanvasRenderingContext2D,points:number[][],color:string,width=1){ctx.beginPath();points.forEach((p,i)=>i?ctx.lineTo(p[0]!,p[1]!):ctx.moveTo(p[0]!,p[1]!));ctx.strokeStyle=color;ctx.lineWidth=width;ctx.stroke();}
export function label(ctx:CanvasRenderingContext2D,text:string,x:number,y:number,color:string,size=11,align:CanvasTextAlign='left'){ctx.fillStyle=color;ctx.font=`${size}px "Segoe UI", "Microsoft YaHei", sans-serif`;ctx.textAlign=align;ctx.fillText(text,x,y);}
export function dot(ctx:CanvasRenderingContext2D,x:number,y:number,r:number,color:string){ctx.beginPath();ctx.arc(x,y,r,0,Math.PI*2);ctx.fillStyle=color;ctx.fill();}
export function arc(ctx:CanvasRenderingContext2D,x:number,y:number,r:number,start:number,end:number,color:string,width:number){ctx.beginPath();ctx.arc(x,y,r,start,end);ctx.strokeStyle=color;ctx.lineWidth=width;ctx.stroke();}
export function Donut({groups,total,selected=-1,label:description}:{groups:{name:string;count:number;color:string}[];total:number;selected?:number;label:string}){return <Canvas width={200} height={200} label={description} draw={(ctx,_,dark)=>{const p=palette(dark);arc(ctx,100,100,76,0,Math.PI*2,p.track,17);let angle=-Math.PI/2;groups.forEach((g,i)=>{const sweep=g.count/(total||1)*Math.PI*2;if(sweep>.03)arc(ctx,100,100,76,angle+.015,angle+sweep-.015,g.color,selected===i?21:17);angle+=sweep;});}}/>;}
