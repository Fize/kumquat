import {createContext,useContext,useState,useEffect,ReactNode} from 'react';
import {Language,Key,translate} from './messages';
import {resolveLanguage} from './locale';
import {ChoiceSelect} from '../components/ChoiceSelect';
const Context=createContext<{language:Language;setLanguage:(v:Language)=>void;t:(k:Key)=>string}>(null!);
export function I18nProvider({children}:{children:ReactNode}){
 const [language,set]=useState<Language>(()=>{
  let saved:string|null=null;try{saved=localStorage.getItem('kumquat_language')}catch{/* Browser language still works when preference storage is unavailable. */}
  return resolveLanguage(saved,navigator.languages??[],navigator.language);
 });
 useEffect(()=>{document.documentElement.lang=language==='en'?'en':'zh-CN'},[language]);
 function setLanguage(value:Language){set(value);try{localStorage.setItem('kumquat_language',value)}catch{/* Keep the explicit choice for this session. */}}
 return <Context.Provider value={{language,setLanguage,t:k=>translate(language,k)}}>{children}</Context.Provider>
}
export const useI18n=()=>useContext(Context);
export function LanguageSwitch(){const {language,setLanguage,t}=useI18n();return <ChoiceSelect className="language-switch" aria-label={t('Language')} value={language} onChange={e=>setLanguage(e.target.value as Language)} leadingIcon={<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3a18 18 0 0 1 0 18 18 18 0 0 1 0-18"/></svg>}><option value="en">English</option><option value="zh">简体中文</option></ChoiceSelect>}
