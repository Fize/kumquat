import axios,{AxiosError} from 'axios';
import type {Envelope,Page} from '../types';
import {attemptConfig,Attempt,isAmbiguous} from './domain';
export const API_BASE=(import.meta.env.VITE_API_BASE_URL||'').replace(/\/$/,'');
export const api=axios.create({baseURL:API_BASE+'/api/v1',timeout:20000,headers:{'Content-Type':'application/json'}});
api.interceptors.request.use(config=>{const token=localStorage.getItem('kumquat_token');if(token)config.headers.Authorization=`Bearer ${token}`;return config});
export class RequestError extends Error {constructor(message:string,public status?:number,public uncertain=false){super(message)}}
api.interceptors.response.use(r=>{if(r.data?.code!==0)throw new RequestError(r.data?.message||'Request failed',r.status);return r},(e:AxiosError<Envelope<unknown>>)=>{if(e.response?.status===401){localStorage.removeItem('kumquat_token');window.dispatchEvent(new Event('kumquat:unauthorized'));localStorage.removeItem('kumquat_user');}throw new RequestError(e.response?.data?.message||'Request failed',e.response?.status,isAmbiguous(e))});
export async function get<T>(url:string,params?:Record<string,unknown>,signal?:AbortSignal):Promise<T>{return (await api.get<Envelope<T>>(url,{params,signal})).data.data;}
export async function mutate<T>(attempt:Attempt):Promise<T>{return (await api.request<Envelope<T>>(attemptConfig(attempt))).data.data;}
export async function allPages<T>(url:string,signal?:AbortSignal):Promise<T[]>{const result:T[]=[];let page=1;while(true){const p=await get<Page<T>>(url,{page,size:100},signal);result.push(...p.list);if(result.length>=p.total||!p.list.length)return result;page++;}}
