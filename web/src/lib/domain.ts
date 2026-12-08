import type {Json,Resource,User,Module} from '../types';
export const workloads=['Deployment','StatefulSet','DaemonSet','ReplicaSet','Job','CronJob'] as const;
export const clone=<T,>(v:T):T=>JSON.parse(JSON.stringify(v));
export function parseObject(text:string):Json{const v=JSON.parse(text);if(!v||typeof v!=='object'||Array.isArray(v))throw new Error('Invalid JSON object');return v;}
export function parseStringMap(text:string):Record<string,string>{const v=parseObject(text);if(Object.values(v).some(x=>typeof x!=='string'))throw new Error('A JSON string map is required.');return v;}
export function patchApplication(desired:Json,fields:{kind:string;image:string;containerName:string;replicas:number;schedule:string;suspend:boolean;env:unknown[]}):Json{const d=clone(desired);const a=d.application??={};const previousKind=a.workload?.kind;a.workload={...a.workload,kind:fields.kind,apiVersion:['Job','CronJob'].includes(fields.kind)?'batch/v1':'apps/v1'};a.template??={};a.template.containers??=[];a.template.containers[0]={...a.template.containers[0],name:fields.containerName,image:fields.image,env:fields.env};if(['Deployment','StatefulSet','ReplicaSet'].includes(fields.kind))a.replicas=fields.replicas;else if(previousKind!==fields.kind)delete a.replicas;if(fields.kind==='CronJob'){a.schedule=fields.schedule;a.suspend=fields.suspend;}else if(previousKind!==fields.kind){delete a.schedule;delete a.suspend;}return d;}
export function validateDesired(kind:'application'|'workspace',d:Json):string|undefined{if(!d[kind]||Object.keys(d).some(k=>k!==kind))return 'Desired state must contain only the matching resource kind.';if(kind==='workspace')return;const a=d.application;if(!workloads.includes(a.workload?.kind))return 'Choose a supported workload kind.';if(!Array.isArray(a.template?.containers)||!a.template.containers.length||a.template.containers.some((c:Json)=>!c.name?.trim()||!c.image?.trim()))return 'At least one named container with an image is required.';if(a.replicas!==undefined&&(!Number.isInteger(a.replicas)||a.replicas<0))return 'Replicas must be a non-negative integer.';if(a.workload.kind==='CronJob'&&!a.schedule?.trim())return 'CronJob requires a schedule.';for(const c of [...a.template.containers,...(a.overrides??[])])if(c.env!==undefined&&(!Array.isArray(c.env)||c.env.some((e:Json)=>!e.name||e.value||!e.valueFrom?.secretName||!e.valueFrom?.key)))return 'Environment variables require Secret references; inline values are forbidden.';}
export function can(user:User|null,resource:string,action:string){
 if(!user||!Array.isArray(user.permissions))return false;
 const matches=user.permissions.filter(p=>(p.resource==='*'||p.resource===resource)&&(p.action==='*'||p.action===action));
 return !matches.some(p=>p.effect==='deny')&&matches.some(p=>p.effect==='allow');
}
export function canAccess(user:User|null,area:string){
 if(!user)return false;
 if(area==='account')return true;
 // Operations are scoped server-side by module; every signed-in user may list them.
 if(area==='operation')return true;
 if(area==='settings')return settingsTabs.some(resource=>can(user,resource,'read'));
 return can(user,area,'read');
}
export function canReadCluster(user:User|null){return canAccess(user,'cluster');}
export function canWrite(user:User|null,resource:string){return can(user,resource,'write');}
export const settingsTabs=['module','project','user','role'] as const;
export function canChangeNamespace(workspace:Resource,apps:Resource[]){return !apps.some(a=>a.parentId===workspace.id);}
export type Attempt={method:'POST'|'PUT'|'DELETE';url:string;body?:unknown;key:string};
export function createAttempt(method:Attempt['method'],url:string,body?:unknown,key=typeof crypto.randomUUID==='function'?crypto.randomUUID():Array.from(crypto.getRandomValues(new Uint8Array(24)),b=>b.toString(16).padStart(2,'0')).join('')):Attempt{return {method,url,body:body===undefined?undefined:clone(body),key};}
export function attemptConfig(attempt:Attempt){return {method:attempt.method,url:attempt.url,data:attempt.body,headers:{'Idempotency-Key':attempt.key}};}
export function isAmbiguous(error:{response?:{status?:number};code?:string}){return !error.response&&error.code!=='ERR_CANCELED'||[502,503,504].includes(error.response?.status??0);}

// The modules endpoint returns a tree. Administration rows and all module
// selectors share this preorder collection, retaining the API's public IDs.
export function flattenModules(tree:Module[]):Module[]{
 const flat:Module[]=[];
 function visit(nodes:Module[],parentId?:string,parentPath=''){
  for(const node of nodes){
   const item={...node,parentId:node.parentId??parentId,path:node.path||`${parentPath}/${node.name}`};
   flat.push(item);
   visit(node.children??[],node.id,item.path);
  }
 }
 visit(tree);
 return flat;
}

// The unauthorized event may synchronously clear the session before an
// auth/me rejection reaches its caller. Never restore that expired error.
export function sessionFailure<T extends {status?:number}>(error:T,hasToken:boolean):T|null{
 return error.status===401||!hasToken?null:error;
}

// workspaceSpec prefers clusterSelector whenever it is non-null. The basic
// editor must read and patch that active selector without losing expressions.
export function workspaceMatchLabels(desired:Json):Record<string,string>{
 const workspace=desired.workspace??{};
 return workspace.clusterSelector!=null?workspace.clusterSelector.matchLabels??{}:workspace.clusterMatchLabels??{};
}
export function patchWorkspace(desired:Json,namespace:string,labels:Record<string,string>):Json{
 const next=clone(desired);const workspace=next.workspace??={};
 workspace.namespace=namespace;
 if(workspace.clusterSelector!=null)workspace.clusterSelector.matchLabels=clone(labels);
 else workspace.clusterMatchLabels=clone(labels);
 return next;
}
