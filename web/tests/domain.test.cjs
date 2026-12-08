const {test}=require('node:test');const assert=require('node:assert/strict');const fs=require('node:fs');const path=require('node:path');
const d=require('../.test-build/lib/domain.js'),{messages,dictionaries}=require('../.test-build/lib/messages.js');
test('first visit follows the first supported browser language, otherwise English',()=>{
 const {resolveLanguage}=require('../.test-build/lib/locale.js');
 for(const [languages,expected] of [[['zh-CN'],'zh'],[['zh-Hant-TW'],'zh'],[['en-US','zh-CN'],'en'],[['fr-FR','zh-SG'],'zh'],[['de-DE'],'en'],[[],'en']])assert.equal(resolveLanguage(null,languages),expected);
 assert.equal(resolveLanguage(null,[],'zh-CN'),'zh');
});
test('explicit saved language wins over browser preferences; invalid preferences are ignored',()=>{
 const {resolveLanguage}=require('../.test-build/lib/locale.js');
 assert.equal(resolveLanguage('en',['zh-CN']),'en');assert.equal(resolveLanguage('zh',['en-US']),'zh');
 assert.equal(resolveLanguage('invalid',['zh-CN']),'zh');assert.equal(resolveLanguage('', ['fr']),'en');
});
const base={application:{workload:{apiVersion:'apps/v1',kind:'Deployment'},replicas:3,template:{labels:{app:'api'},containers:[{name:'api',image:'old',command:['run'],args:['--safe'],env:[]},{name:'sidecar',image:'sidecar'}]},clusterAffinity:{labelSelector:{matchLabels:{region:'east'}}},selector:{matchLabels:{app:'api'}},overrides:[{image:'override',env:[{name:'TOKEN',valueFrom:{secretName:'app-secret',key:'token'}}]}],rolloutStrategy:{rollingUpdate:{maxUnavailable:1}},resiliency:{minAvailable:1}}};
const fields={kind:'Deployment',image:'new',containerName:'api',replicas:4,schedule:'',suspend:false,env:[]};
test('basic edits preserve full advanced desired, extra containers and commands without mutating snapshot',()=>{const original=structuredClone(base),out=d.patchApplication(base,fields);assert.deepEqual(base,original);assert.equal(out.application.replicas,4);assert.equal(out.application.template.containers[0].image,'new');for(const k of ['clusterAffinity','selector','overrides','rolloutStrategy','resiliency'])assert.deepEqual(out.application[k],base.application[k]);assert.deepEqual(out.application.template.containers[1],base.application.template.containers[1]);assert.deepEqual(out.application.template.containers[0].command,['run']);});
test('unchanged Job fields including API-supported replicas survive basic image update',()=>{const job=structuredClone(base);job.application.workload={apiVersion:'batch/v1',kind:'Job'};job.application.jobAttributes={completions:2,backoffLimit:3};const out=d.patchApplication(job,{...fields,kind:'Job'});assert.equal(out.application.replicas,3);assert.deepEqual(out.application.jobAttributes,job.application.jobAttributes);});
test('all six workload kinds use correct API group',()=>{for(const kind of d.workloads){const out=d.patchApplication(base,{...fields,kind,schedule:'*/5 * * * *'});assert.equal(out.application.workload.apiVersion,['Job','CronJob'].includes(kind)?'batch/v1':'apps/v1');assert.equal(d.validateDesired('application',out),undefined)}});
test('inline env values and missing Secret reference rejected in every container and override',()=>{for(const target of ['container','override']){const v=structuredClone(base);(target==='container'?v.application.template.containers[0]:v.application.overrides[0]).env=[{name:'TOKEN',value:'forbidden'}];assert.match(d.validateDesired('application',v),/Secret references/)}const v=structuredClone(base);v.application.template.containers[0].env=[{name:'TOKEN'}];assert.match(d.validateDesired('application',v),/Secret references/)});
test('negative and fractional replicas, missing containers and missing schedule rejected',()=>{for(const replicas of [-1,0.5]){const v=structuredClone(base);v.application.replicas=replicas;assert.match(d.validateDesired('application',v),/non-negative integer/)}const v={application:{workload:{kind:'CronJob'},template:{containers:[{name:'app',image:'image'}]}}};assert.match(d.validateDesired('application',v),/schedule/);v.application.template.containers=[];assert.match(d.validateDesired('application',v),/container/)});
test('workspace validates desired discriminant and string maps reject arrays/null/non-string values',()=>{assert.equal(d.validateDesired('workspace',{workspace:{namespace:'test',resourceConstraints:{requests:{cpu:'1'}}}}),undefined);assert.ok(d.validateDesired('workspace',{application:{}}));for(const value of ['[]','null','{"a":1}'])assert.throws(()=>d.parseStringMap(value));assert.deepEqual(d.parseStringMap('{"region":"east"}'),{region:'east'})});
test('idempotent retry preserves body and key despite later draft edits, corrected attempt gets fresh key',()=>{const body={desired:structuredClone(base)},a=d.createAttempt('POST','/applications',body,'original-key');body.desired.application.replicas=99;const first=d.attemptConfig(a),retry=d.attemptConfig(a);assert.deepEqual(first,retry);assert.equal(retry.data.desired.application.replicas,3);assert.equal(retry.headers['Idempotency-Key'],'original-key');assert.notEqual(d.createAttempt('POST','/applications',body,'corrected-key').key,a.key)});
test('network timeout and gateway failure uncertain; validation/conflict/cancellation not ambiguous',()=>{assert.equal(d.isAmbiguous({code:'ECONNABORTED'}),true);assert.equal(d.isAmbiguous({response:{status:504}}),true);for(const status of [400,401,403,409])assert.equal(d.isAmbiguous({response:{status}}),false);assert.equal(d.isAmbiguous({code:'ERR_CANCELED'}),false)});
test('permission decisions follow the permission table, not role names',()=>{const u=(name,permissions)=>({role:{name},permissions});const all=[{resource:'*',action:'*',effect:'allow'}],admin=u('admin',all),guest=u('guest',[{resource:'*',action:'read',effect:'allow'}]),member=u('member',[{resource:'application',action:'*',effect:'allow'},{resource:'workspace',action:'*',effect:'allow'}]);assert.equal(d.canAccess(null,'account'),false);assert.equal(d.canAccess(u('admin'), 'cluster'),false);assert.equal(d.canAccess(admin,'cluster'),true);assert.equal(d.canAccess(guest,'cluster'),true);assert.equal(d.canAccess(member,'cluster'),false);assert.equal(d.canAccess(member,'operation'),true);assert.equal(d.canAccess(guest,'settings'),true);assert.equal(d.canAccess(member,'settings'),false);assert.equal(d.canAccess(guest,'account'),true);assert.equal(d.canWrite(member,'application'),true);assert.equal(d.canWrite(guest,'application'),false);assert.equal(d.can(u('admin',[...all,{resource:'application',action:'write',effect:'deny'}]),'application','write'),false)});
test('namespace child guard uses public parent ID',()=>{assert.equal(d.canChangeNamespace({id:'workspace_a'},[{parentId:'workspace_a'}]),false);assert.equal(d.canChangeNamespace({id:'workspace_a'},[{parentId:'workspace_b'}]),true)});
test('English and Chinese dictionary parity and all literal translation keys exist',()=>{assert.deepEqual(Object.keys(dictionaries.en).sort(),Object.keys(dictionaries.zh).sort());for(const [key,value] of Object.entries(messages)){assert.ok(key.length&&value.length);assert.equal(dictionaries.en[key],key)}function files(dir){return fs.readdirSync(dir,{withFileTypes:true}).flatMap(e=>e.isDirectory()?files(path.join(dir,e.name)):[path.join(dir,e.name)])}for(const file of files('src').filter(f=>/\.tsx$/.test(f))){for(const match of fs.readFileSync(file,'utf8').matchAll(/\bt\('([^']+)'\)/g))assert.ok(match[1] in messages,`${file}: ${match[1]}`)}});
test('text and interactive input borders meet WCAG AA contrast on approved light surfaces',()=>{function lum(h){const v=h.match(/\w\w/g).map(x=>parseInt(x,16)/255).map(v=>v<=.04045?v/12.92:((v+.055)/1.055)**2.4);return v[0]*.2126+v[1]*.7152+v[2]*.0722}function ratio(a,b){return (Math.max(lum(a),lum(b))+.05)/(Math.min(lum(a),lum(b))+.05)}for(const [fg,bg] of [['202523','ffffff'],['626a65','ffffff'],['ffffff','c2410c'],['15734b','eaf6ef'],['925900','fff5de'],['b42332','fff0f1'],['285ca6','eef4ff']])assert.ok(ratio(fg,bg)>=4.5,`${fg}/${bg}`);assert.ok(ratio('858d86','ffffff')>=3)});

test('actual nested module DTO is flattened once for editable rows and every public-ID selector',()=>{
 const tree=[{id:'module_aa',name:'Team',parentId:undefined,path:'/Team',sort:0,level:1,children:[{id:'module_bb',name:'Services',parentId:'module_aa',path:'/Team/Services',sort:1,level:2,children:[{id:'module_cc',name:'Payments',parentId:'module_bb',path:'/Team/Services/Payments',sort:0,level:3}]}]},{id:'module_dd',name:'Other',path:'/Other',sort:2,level:1}];
 const before=structuredClone(tree),flat=d.flattenModules(tree);
 assert.deepEqual(flat.map(m=>m.id),['module_aa','module_bb','module_cc','module_dd']);
 assert.equal(flat[1].parentId,'module_aa');assert.equal(flat[2].parentId,'module_bb');
 assert.equal(flat[2].path,'/Team/Services/Payments');assert.equal(flat[2].name,'Payments');
 assert.equal(flat[2].level,3);assert.equal(flat[1].sort,1);assert.deepEqual(tree,before);
 // The same array drives parent/project/filter options, so descendants remain selectable.
 const options=flat.map(m=>({value:m.id,label:m.path||m.name}));
 assert.deepEqual(options.find(m=>m.value==='module_cc'),{value:'module_cc',label:'/Team/Services/Payments'});
 const sparse=d.flattenModules([{id:'module_a',name:'A',sort:0,children:[{id:'module_b',name:'B',sort:0}]}]);
 assert.equal(sparse[1].parentId,'module_a');assert.equal(sparse[1].path,'/A/B');
});

test('auth/me unauthorized-event race returns sign-in; transient failure retains retryable session',()=>{
 const unauthorized={status:401,message:'expired'},unavailable={status:503,message:'temporarily unavailable'};
 // Mirrors actual ordering: interceptor dispatches logout, then auth/me rejects.
 const signedOut={token:null,user:null,error:null};
 signedOut.error=d.sessionFailure(unauthorized,!!signedOut.token);
 assert.equal(signedOut.error,null);assert.equal(signedOut.token,null);assert.equal(signedOut.user,null);
 // Even if the interceptor ordering changes, a 401 is never a transient error.
 assert.equal(d.sessionFailure(unauthorized,true),null);
 const retained={token:'opaque-session-marker',error:null};
 retained.error=d.sessionFailure(unavailable,!!retained.token);
 assert.strictEqual(retained.error,unavailable);assert.equal(retained.token,'opaque-session-marker');
 const network={message:'network timeout'};assert.strictEqual(d.sessionFailure(network,true),network);
 // A late transient rejection after an explicit logout cannot resurrect its error.
 assert.equal(d.sessionFailure(unavailable,false),null);
});

test('workspace basic labels patch the adapter-preferred selector and preserve nested expressions/full desired',()=>{
 const desired={workspace:{namespace:'team',clusterSelector:{matchLabels:{region:'west'},matchExpressions:[{key:'tier',operator:'In',values:['app','worker']},{key:'maintenance',operator:'DoesNotExist'}]},clusterMatchLabels:{ignored:'legacy'},resourceConstraints:{resources:{requests:{cpu:'2'}},custom:{nested:['preserve']}}}};
 const before=structuredClone(desired),labels={region:'east'};
 assert.deepEqual(d.workspaceMatchLabels(desired),{region:'west'});
 const next=d.patchWorkspace(desired,'team',labels);
 assert.deepEqual(next.workspace.clusterSelector.matchLabels,{region:'east'});
 assert.deepEqual(next.workspace.clusterSelector.matchExpressions,before.workspace.clusterSelector.matchExpressions);
 assert.deepEqual(next.workspace.resourceConstraints,before.workspace.resourceConstraints);
 assert.deepEqual(next.workspace.clusterMatchLabels,{ignored:'legacy'});
 assert.deepEqual(desired,before);labels.region='changed-after-patch';
 assert.equal(next.workspace.clusterSelector.matchLabels.region,'east');
 // This is the same precedence as workspaceSpec: a non-null selector wins.
 const effective=next.workspace.clusterSelector??{matchLabels:next.workspace.clusterMatchLabels};
 assert.deepEqual(effective.matchLabels,{region:'east'});
 const legacy={workspace:{namespace:'legacy',clusterMatchLabels:{region:'west'},resourceConstraints:{limits:{cpu:'4'}}}};
 assert.deepEqual(d.workspaceMatchLabels(legacy),{region:'west'});
 const updated=d.patchWorkspace(legacy,'legacy',{region:'east'});
 assert.deepEqual(updated.workspace.clusterMatchLabels,{region:'east'});assert.equal(updated.workspace.clusterSelector,undefined);
 const nullSelector={workspace:{clusterSelector:null,clusterMatchLabels:{region:'west'}}};
 assert.deepEqual(d.workspaceMatchLabels(nullSelector),{region:'west'});
 assert.deepEqual(d.patchWorkspace(nullSelector,'legacy',{region:'east'}).workspace.clusterMatchLabels,{region:'east'});
});
