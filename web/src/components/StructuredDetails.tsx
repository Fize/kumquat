import {useI18n} from '../lib/i18n';
import {JsonView} from './UI';
import './structured-details.css';

const labels:Record<string,[string,string]>={
 application:['Application','应用'],workspace:['Workspace','工作空间'],workload:['Workload','工作负载'],
 apiVersion:['API version','API 版本'],kind:['Workload kind','工作负载类型'],replicas:['Replicas','副本数'],
 template:['Pod template','Pod 模板'],containers:['Containers','容器'],name:['Name','名称'],image:['Image','镜像'],
 command:['Command','命令'],args:['Arguments','参数'],env:['Environment variables','环境变量'],valueFrom:['Value from','值来源'],
 secretName:['Secret name','Secret 名称'],key:['Key','键'],optional:['Optional','可选'],labels:['Labels','标签'],
 schedule:['Schedule','定时计划'],suspend:['Suspended','已暂停'],selector:['Selector','选择器'],
 matchLabels:['Match labels','匹配标签'],matchExpressions:['Match expressions','匹配表达式'],operator:['Operator','运算符'],values:['Values','值'],
 jobAttributes:['Job settings','任务设置'],completions:['Completions','完成数'],parallelism:['Parallelism','并行数'],
 backoffLimit:['Backoff limit','重试上限'],ttlSecondsAfterFinished:['TTL after completion (seconds)','完成后保留时间（秒）'],
 successfulJobsHistoryLimit:['Successful job history limit','成功任务历史上限'],failedJobsHistoryLimit:['Failed job history limit','失败任务历史上限'],
 clusterAffinity:['Cluster affinity','集群亲和性'],clusterTolerations:['Cluster tolerations','集群容忍'],overrides:['Overrides','覆盖配置'],
 clusterSelector:['Cluster selector','集群选择器'],resources:['Resources','资源'],resiliency:['Resiliency','弹性策略'],
 minAvailable:['Minimum available','最小可用数'],maxUnavailable:['Maximum unavailable','最大不可用数'],rolloutStrategy:['Rollout strategy','发布策略'],
 namespace:['Namespace','命名空间'],clusterMatchLabels:['Cluster match labels','集群匹配标签'],resourceConstraints:['Resource constraints','资源约束'],
 schedulingPhase:['Scheduling','调度状态'],healthPhase:['Runtime health','运行健康'],globalReplicas:['Total replicas','总副本数'],
 globalReadyReplicas:['Ready replicas','就绪副本数'],clusters:['Clusters','集群'],clusterName:['Cluster','集群'],phase:['Status','状态'],
 readyReplicas:['Ready replicas','就绪副本数'],message:['Message','消息'],ready:['Ready','就绪'],appliedClusters:['Applied clusters','已应用集群'],
 failedClusters:['Failed clusters','失败集群'],lastTransitionTime:['Last transition','最近状态变更'],connectionMode:['Connection mode','连接模式'],
 state:['State','状态'],kubernetesVersion:['Kubernetes version','Kubernetes 版本'],agentVersion:['Agent version','Agent 版本'],lastKeepAliveTime:['Last heartbeat','最近心跳'],
};
type ObjectValue=Record<string,unknown>;
function isObject(value:unknown):value is ObjectValue{return value!==null&&typeof value==='object'&&!Array.isArray(value)}
function fieldLabel(key:string,language:'en'|'zh'){return labels[key]?.[language==='zh'?1:0]??key.replace(/([a-z0-9])([A-Z])/g,'$1 $2').replace(/[_-]+/g,' ').replace(/^./,v=>v.toUpperCase())}

function Value({value}:{value:unknown}){
 const {language}=useI18n();
 if(value===null||value===undefined||value==='')return <span className="muted">—</span>;
 if(typeof value==='boolean')return <>{language==='zh'?(value?'是':'否'):(value?'Yes':'No')}</>;
 if(typeof value==='string'||typeof value==='number')return <span className="structured-scalar">{value}</span>;
 if(Array.isArray(value)){
  if(!value.length)return <span className="muted">{language==='zh'?'无':'None'}</span>;
  if(value.every(item=>!isObject(item)&&!Array.isArray(item)))return <ul className="structured-list">{value.map((item,index)=><li key={index}><Value value={item}/></li>)}</ul>;
  if(value.every(isObject)){
   const keys=Array.from(new Set(value.flatMap(item=>Object.keys(item))));
   if(keys.length)return <div className="structured-table-wrap"><table className="structured-table"><thead><tr>{keys.map(key=><th scope="col" key={key}>{fieldLabel(key,language)}</th>)}</tr></thead><tbody>{value.map((item,index)=><tr key={index}>{keys.map(key=><td key={key}><Value value={item[key]}/></td>)}</tr>)}</tbody></table></div>;
  }
  return <ol className="structured-items">{value.map((item,index)=><li key={index}><Value value={item}/></li>)}</ol>;
 }
 if(isObject(value)){
  const entries=Object.entries(value);
  if(!entries.length)return <span className="muted">{language==='zh'?'无':'None'}</span>;
  return <dl className="structured-fields">{entries.map(([key,item])=><div className="structured-field" key={key}><dt>{fieldLabel(key,language)}</dt><dd><Value value={item}/></dd></div>)}</dl>;
 }
 return <span className="muted">—</span>;
}

export function StructuredDetails({value,raw=true}:{value:unknown;raw?:boolean}){
 const {language}=useI18n();
 return <div className="structured-details"><Value value={value}/>{raw&&<details className="structured-raw"><summary>{language==='zh'?'高级：原始 JSON':'Advanced: raw JSON'}</summary><JsonView value={value}/></details>}</div>;
}
