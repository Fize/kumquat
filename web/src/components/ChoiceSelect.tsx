import {Children,createContext,isValidElement,useContext,useEffect,useId,useLayoutEffect,useRef,useState,ReactNode,SelectHTMLAttributes,KeyboardEvent} from 'react';
import {createPortal} from 'react-dom';

export const ChoiceField = createContext<{labelId:string;descriptionId?:string}|null>(null);
type Choice = {value:string;label:string;disabled:boolean};
function choices(children:ReactNode,disabled=false):Choice[] {
  return Children.toArray(children).flatMap(child=>{
    if(!isValidElement<{value?:string|number;label?:string;disabled?:boolean;children?:ReactNode}>(child))return [];
    const p=child.props;
    if(child.type==='option')return [{value:String(p.value??p.children??''),label:p.label??Children.toArray(p.children).join(''),disabled:disabled||!!p.disabled}];
    return choices(p.children,disabled||!!p.disabled);
  });
}

// Keep the native control for form values, change events and constraint validation,
// while rendering the entire visible popup ourselves, including inside dialogs.
export function ChoiceSelect({children,className='',value,defaultValue,onChange,onInvalid,disabled,required,requiredMessage='Required',leadingIcon,...props}:SelectHTMLAttributes<HTMLSelectElement>&{requiredMessage?:string;leadingIcon?:ReactNode}) {
  const field=useContext(ChoiceField),uid=useId(),native=useRef<HTMLSelectElement>(null),trigger=useRef<HTMLButtonElement>(null),panel=useRef<HTMLDivElement>(null);
  const options=choices(children),[fallback,setFallback]=useState(String(defaultValue??options[0]?.value??'')),selected=String(value??fallback);
  const [open,setOpen]=useState(false),[active,setActive]=useState(0),[invalid,setInvalid]=useState(false),[position,setPosition]=useState({left:0,top:0,width:0,maxHeight:280});
  const typed=useRef({value:'',time:0}),unavailable=()=>!!disabled||!!native.current?.matches(':disabled');
  const enabled=options.map((o,i)=>o.disabled?-1:i).filter(i=>i>=0);
  function close(restore=false){setOpen(false);typed.current.value='';if(restore)trigger.current?.focus();}
  function expand(last=false){if(unavailable())return;const index=options.findIndex(o=>o.value===selected&&!o.disabled);setActive(index>=0?index:(last?enabled[enabled.length-1]:enabled[0])??0);setOpen(true);}
  function choose(index:number){if(unavailable()||!options[index]||options[index].disabled)return;const next=options[index].value;setFallback(next);setInvalid(false);if(native.current){Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype,'value')!.set!.call(native.current,next);native.current.dispatchEvent(new Event('change',{bubbles:true}));}close(true);}
  function keydown(e:KeyboardEvent<HTMLButtonElement>){
    if(unavailable())return;
    if(e.key==='Escape'&&open){e.preventDefault();e.stopPropagation();close(true);return;}
    if(e.key==='Tab'){close();return;}
    if(['ArrowDown','ArrowUp','Home','End'].includes(e.key)){
      e.preventDefault();if(!open){expand(e.key==='ArrowUp'||e.key==='End');if(e.key==='Home')setActive(enabled[0]??0);if(e.key==='End')setActive(enabled[enabled.length-1]??0);return;}
      const index=enabled.indexOf(active),step=e.key==='ArrowUp'?-1:1;
      setActive(e.key==='Home'?enabled[0]??0:e.key==='End'?enabled[enabled.length-1]??0:enabled[(index+step+enabled.length)%enabled.length]??0);return;
    }
    if(e.key==='Enter'||e.key===' '){e.preventDefault();open?choose(active):expand();return;}
    if(e.key.length===1&&!e.ctrlKey&&!e.metaKey&&!e.altKey){
      e.preventDefault();const now=Date.now();typed.current.value=(now-typed.current.time<700?typed.current.value:'')+e.key.toLocaleLowerCase();typed.current.time=now;
      const found=enabled.find(i=>options[i].label.toLocaleLowerCase().startsWith(typed.current.value));if(found!==undefined){setActive(found);setOpen(true);}
    }
  }
  useLayoutEffect(()=>{
    if(!open)return;
    function place(){const r=trigger.current!.getBoundingClientRect(),viewport=window.visualViewport;const height=viewport?.height??innerHeight,width=viewport?.width??innerWidth;const availableBelow=height-r.bottom-12,availableAbove=r.top-12;const limit=Math.min(280,Math.max(availableBelow,availableAbove));const actual=Math.min(panel.current?.scrollHeight??280,limit);const below=availableBelow>=actual;const menuWidth=Math.min(Math.max(r.width,176),width-24);setPosition({left:Math.max(12,Math.min(r.left,width-menuWidth-12)),top:below?r.bottom+6:Math.max(12,r.top-actual-6),width:menuWidth,maxHeight:Math.max(48,limit)});}
    place();window.addEventListener('resize',place);window.addEventListener('scroll',place,true);return()=>{window.removeEventListener('resize',place);window.removeEventListener('scroll',place,true)};
  },[open,options.length]);
  useEffect(()=>{if(!open)return;function outside(e:PointerEvent){if(!trigger.current?.contains(e.target as Node)&&!panel.current?.contains(e.target as Node))close();}document.addEventListener('pointerdown',outside);return()=>document.removeEventListener('pointerdown',outside)},[open]);
  useEffect(()=>{if(open)panel.current?.querySelector<HTMLElement>('[data-active=true]')?.scrollIntoView({block:'nearest'})},[open,active]);
  const current=options.find(o=>o.value===selected),listId=uid+'-list',errorId=uid+'-error';
  const popup=open&&<div ref={panel} id={listId} role="listbox" aria-label={props['aria-label']} aria-labelledby={props['aria-label']?undefined:field?.labelId} className="choice-menu" style={{position:'fixed',...position}} onPointerDown={e=>e.preventDefault()}>
    {options.map((option,i)=><div id={uid+'-option-'+i} key={i} role="option" aria-selected={option.value===selected} aria-disabled={option.disabled||undefined} data-active={active===i} className="choice-option" onPointerMove={()=>{if(!option.disabled)setActive(i)}} onClick={e=>{e.preventDefault();e.stopPropagation();choose(i)}}><span>{option.label||'—'}</span>{option.value===selected&&<svg viewBox="0 0 24 24" aria-hidden="true"><path d="m5 12 4 4L20 5"/></svg>}</div>)}
  </div>;
  return <span className={'choice-select '+className}>
    <select {...props} ref={native} className="choice-native" value={value} defaultValue={value===undefined?defaultValue:undefined} disabled={disabled} required={required} tabIndex={-1} aria-hidden="true" onFocus={()=>trigger.current?.focus()} onChange={e=>{setFallback(e.target.value);setInvalid(false);onChange?.(e)}} onInvalid={e=>{e.preventDefault();setInvalid(true);trigger.current?.focus();onInvalid?.(e)}}>{children}</select>
    <button ref={trigger} type="button" role="combobox" className="choice-trigger" disabled={disabled} aria-label={props['aria-label']} aria-labelledby={props['aria-labelledby']??(props['aria-label']?undefined:field?.labelId)} aria-describedby={[props['aria-describedby']??field?.descriptionId,invalid?errorId:undefined].filter(Boolean).join(' ')||undefined} aria-invalid={invalid||props['aria-invalid']||undefined} aria-required={required||undefined} aria-haspopup="listbox" aria-expanded={open} aria-controls={open?listId:undefined} aria-activedescendant={open?uid+'-option-'+active:undefined} onKeyDown={keydown} onClick={e=>{e.preventDefault();open?close():expand()}}>
      {leadingIcon}<span className="choice-value">{current?.label||'—'}</span><svg className="choice-chevron" viewBox="0 0 24 24" aria-hidden="true"><path d="m6 9 6 6 6-6"/></svg>
    </button>
    {invalid&&<small id={errorId} className="choice-error" role="alert">{requiredMessage}</small>}
    {popup&&createPortal(popup,trigger.current?.closest('dialog')??document.body)}
  </span>;
}
