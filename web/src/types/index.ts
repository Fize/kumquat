export type Json = Record<string, any>;
export interface Envelope<T> {code:number; message:string; data:T}
export interface Page<T> {list:T[]; total:number; page:number; size:number}
export interface Role {id:string; name:string; createdAt?:string; updatedAt?:string}
export interface Permission {resource:string; action:string; effect:string}
export interface User {id:string; username:string; email?:string; nickname?:string; roleId?:string; role?:Role; moduleId?:string; module?:Module; permissions?:Permission[]; createdAt?:string; updatedAt?:string}
export interface Module {id:string; name:string; parentId?:string; sort:number; level?:number; path?:string; children?:Module[]}
export interface Project {id:string; name:string; moduleId:string; config?:Json; module?:Module}
export interface Resource {id:string; kind:string; name:string; parentId?:string; projectId?:string; moduleId?:string; desired:Json; observed:Json; observedAt?:string; syncState:string; source:string; state?:string}
export interface Operation {id:string; resourceId:string; action:string; state:'pending'|'retrying'|'succeeded'|'failed'; error?:string; createdAt:string; updatedAt:string}
export interface Addon {name:string; enabled?:boolean; config?:Record<string,string>}
export interface Addons {addons:Addon[]; statuses:{name:string; state:string; message?:string}[]}
