const test = require('node:test');
const assert = require('node:assert/strict');
const desired = require('../.test-build/lib/desired.js');
const {can, isAdmin} = require('../.test-build/lib/permissions.js');
const {flattenModules, descendants, moduleLabel} = require('../.test-build/lib/modules.js');
const {resourcePath} = require('../.test-build/lib/format.js');

const allow = (resource, action) => ({resource, action, effect: 'allow'});
const deny = (resource, action) => ({resource, action, effect: 'deny'});

test('can: exact, wildcard and deny-wins', () => {
  const user = {permissions: [allow('application', 'read'), allow('workspace', '*'), allow('*', 'read'), deny('user', '*')]};
  assert.equal(can(user, 'application', 'read'), true);
  assert.equal(can(user, 'application', 'write'), false);
  assert.equal(can(user, 'workspace', 'write'), true);
  assert.equal(can(user, 'cluster', 'read'), true);
  assert.equal(can(user, 'user', 'read'), false);
  assert.equal(can(null, 'application', 'read'), false);
  assert.equal(can({permissions: undefined}, 'application', 'read'), false);
});

test('admin is the built-in role name', () => {
  assert.equal(isAdmin({role: {name: 'admin'}}), true);
  assert.equal(isAdmin({role: {name: 'operator'}}), false);
});

test('setWorkloadKind drops fields the new kind does not accept', () => {
  const app = {...desired.defaultApplication(), schedule: '* * * * *', jobAttributes: {completions: 1}};
  const job = desired.setWorkloadKind(app, 'Job');
  assert.deepEqual(job.workload, {kind: 'Job', apiVersion: 'batch/v1'});
  assert.equal(job.replicas, undefined);
  assert.equal(job.schedule, undefined);
  assert.deepEqual(job.jobAttributes, {completions: 1});
  const cron = desired.setWorkloadKind({...job, schedule: '*/5 * * * *'}, 'CronJob');
  assert.equal(cron.schedule, '*/5 * * * *');
  const deploy = desired.setWorkloadKind(cron, 'Deployment');
  assert.equal(deploy.replicas, 1);
  assert.equal(deploy.jobAttributes, undefined);
  assert.equal(deploy.schedule, undefined);
  assert.equal(app.workload.kind, 'Deployment', 'input is not mutated');
});

test('validateApplication', () => {
  const ok = desired.defaultApplication();
  ok.template.containers[0].image = 'nginx';
  assert.deepEqual(desired.validateApplication(ok), []);

  const bad = desired.clone(ok);
  bad.template.containers.push({name: 'app', image: ''});
  bad.replicas = -1;
  bad.resiliency = {minAvailable: '50', maxUnavailable: '25%'};
  bad.selector = {matchExpressions: [{key: 'tier', operator: 'Exists', values: ['x']}]};
  const paths = desired.validateApplication(bad).map((e) => `${e.path}:${e.message}`);
  assert.ok(paths.includes('template.containers.1.name:Container names must be unique'));
  assert.ok(paths.includes('template.containers.1.image:Required'));
  assert.ok(paths.includes('replicas:Must be a non-negative integer'));
  assert.ok(paths.includes('resiliency.minAvailable:Must be an integer or a percentage'));
  assert.ok(!paths.some((p) => p.startsWith('resiliency.maxUnavailable')));
  assert.ok(paths.includes('selector.matchExpressions.0.values:Values must be empty for Exists and DoesNotExist'));

  const cron = desired.setWorkloadKind(ok, 'CronJob');
  assert.ok(desired.validateApplication(cron).some((e) => e.path === 'schedule'));
});

test('validateApplication checks variables, configs and secret mounts', () => {
  const ok = desired.defaultApplication();
  ok.template.containers[0].image = 'nginx';
  ok.template.containers[0].env = [
    {name: 'PORT', value: '8080'},
    {name: 'TOKEN', valueFrom: {secret: {name: 'db', key: 'token'}}},
    {name: 'POD_IP', valueFrom: {pod: 'ip'}},
  ];
  ok.configs = [
    {name: 'runtime', type: 'env', data: {LOG_LEVEL: 'info'}},
    {name: 'nginx', type: 'file', path: '/etc/nginx', mode: '0644', data: {'nginx.conf': 'x'}},
  ];
  ok.secrets = [{name: 'tls', path: '/etc/tls'}];
  ok.overrides = [{configs: [{name: 'runtime', data: {LOG_LEVEL: 'debug'}}]}];
  assert.deepEqual(desired.validateApplication(ok), []);

  const bad = desired.clone(ok);
  bad.template.containers[0].env.push({name: 'KUMQUAT_CLUSTER', value: 'x'}, {name: 'PORT', value: '1'}, {name: 'S', valueFrom: {secret: {name: '', key: ''}}});
  bad.configs.push({name: 'runtime', type: 'env'}, {name: 'Bad', type: 'file', path: 'rel', mode: '999', data: {'a b': ''}});
  bad.configs[0].data['1X'] = 'y';
  bad.secrets.push({name: 'x', path: ''});
  bad.overrides[0].configs[0].data['KUMQUAT_X'] = 'z';
  const paths = desired.validateApplication(bad).map((e) => `${e.path}:${e.message}`);
  for (const want of [
    'template.containers.0.env.3.name:Reserved for the platform',
    'template.containers.0.env.4.name:Variable names must be unique',
    'template.containers.0.env.5.valueFrom:Set the Secret and its key',
    'configs.0.data:Must be a valid variable name',
    'configs.2.name:Config names must be unique',
    'configs.3.name:Lowercase letters, digits and hyphens, at most 40',
    'configs.3.path:Must be an absolute path',
    'configs.3.mode:Must be an octal permission such as 0644',
    'configs.3.data:Must be a valid file name',
    'secrets.1.path:Required',
    'overrides.0.configs.0.data:Reserved for the platform',
  ]) {
    assert.ok(paths.includes(want), `${want} missing from ${paths.join(', ')}`);
  }
  assert.equal(desired.configDir({name: 'app'}), '/etc/kumquat/app');
  assert.equal(desired.configDir({name: 'app', path: '/etc/x'}), '/etc/x');
});

test('validateWorkspace rejects an empty cluster selector', () => {
  const ws = desired.defaultWorkspace();
  const messages = desired.validateWorkspace(ws).map((e) => e.message);
  assert.ok(messages.includes('Required'));
  assert.ok(messages.includes('Add at least one label or expression to select clusters'));
  assert.deepEqual(desired.validateWorkspace({namespace: 'team-a', clusterMatchLabels: {env: 'prod'}}), []);
  const expr = {namespace: 'team-a', clusterSelector: {matchExpressions: [{key: 'env', operator: 'In', values: []}]}};
  assert.ok(desired.validateWorkspace(expr).some((e) => e.message === 'Values are required for In and NotIn'));
});

test('effectiveSelector prefers clusterSelector and treats empty as null', () => {
  assert.equal(desired.effectiveSelector({namespace: 'a', clusterMatchLabels: {}}), null);
  assert.equal(desired.effectiveSelector({namespace: 'a', clusterMatchLabels: {env: 'prod'}, clusterSelector: {}}), null);
  assert.deepEqual(desired.effectiveSelector({namespace: 'a', clusterMatchLabels: {env: 'prod'}}), {matchLabels: {env: 'prod'}});
});

test('selectorMatches follows Kubernetes semantics; null matches nothing', () => {
  const labels = {env: 'prod', region: 'eu'};
  assert.equal(desired.selectorMatches(null, labels), false);
  assert.equal(desired.selectorMatches({matchLabels: {env: 'prod'}}, labels), true);
  assert.equal(desired.selectorMatches({matchLabels: {env: 'dev'}}, labels), false);
  const expr = (operator, values) => ({matchExpressions: [{key: 'region', operator, values}]});
  assert.equal(desired.selectorMatches(expr('In', ['eu', 'us']), labels), true);
  assert.equal(desired.selectorMatches(expr('NotIn', ['eu']), labels), false);
  assert.equal(desired.selectorMatches(expr('Exists'), labels), true);
  assert.equal(desired.selectorMatches(expr('DoesNotExist'), labels), false);
  assert.equal(desired.selectorMatches(expr('NotIn', ['eu']), {}), true);
});

test('compact omits blank optional sections', () => {
  const input = {a: 1, b: undefined, c: [], d: {}, e: {f: {g: []}}, h: [{i: undefined, j: 'x'}], k: ''};
  assert.deepEqual(desired.compact(input), {a: 1, h: [{j: 'x'}], k: ''});
});

test('diff lists leaf changes', () => {
  const changes = desired.diff({replicas: 1, template: {containers: [{image: 'a'}]}}, {replicas: 2, template: {containers: [{image: 'b'}]}, suspend: true});
  assert.deepEqual(
    changes.map((c) => c.path),
    ['replicas', 'suspend', 'template.containers[0].image'],
  );
  assert.deepEqual(desired.diff({a: 1}, {a: 1}), []);
});

test('diff lists a section added or removed as a whole field by field', () => {
  const changes = desired.diff({replicas: 1}, {replicas: 1, resiliency: {minAvailable: 1, selector: {matchLabels: {app: 'web'}}}});
  assert.deepEqual(
    changes.map((c) => [c.path, c.before, c.after]),
    [
      ['resiliency.minAvailable', undefined, 1],
      ['resiliency.selector.matchLabels.app', undefined, 'web'],
    ],
  );
  assert.deepEqual(desired.diff({args: ['a']}, {}).map((c) => c.path), ['args[0]']);
});

test('modules: flatten, descendants, label', () => {
  const tree = [{id: 'module_a', name: 'a', children: [{id: 'module_b', name: 'b', children: [{id: 'module_c', name: 'c'}]}]}, {id: 'module_d', name: 'd'}];
  const flat = flattenModules(tree);
  assert.deepEqual(flat.map((m) => m.path), ['/a', '/a/b', '/a/b/c', '/d']);
  assert.equal(flat[2].parentId, 'module_b');
  assert.deepEqual([...descendants('module_a', flat)].sort(), ['module_a', 'module_b', 'module_c']);
  assert.equal(moduleLabel(flat, 'module_c'), '/a/b/c');
  assert.equal(moduleLabel(flat, 'module_x'), 'module_x');
  assert.equal(moduleLabel(flat, undefined), '');
});

test('resourcePath maps public IDs by prefix', () => {
  assert.equal(resourcePath('application_abc123'), '/applications/application_abc123');
  assert.equal(resourcePath(' op_9z '), '/operations/op_9z');
  assert.equal(resourcePath('module_x1'), '/modules?selected=module_x1');
  assert.equal(resourcePath('user_u1'), '/access/users?selected=user_u1');
  assert.equal(resourcePath('42'), null);
  assert.equal(resourcePath('secret_abc'), null);
});

test('quantities split, format and compare', () => {
  assert.deepEqual(desired.parseQuantity('500m'), {amount: '500', unit: 'm'});
  assert.deepEqual(desired.parseQuantity('2'), {amount: '2', unit: ''});
  assert.equal(desired.formatQuantity({amount: '', unit: 'Mi'}), undefined);
  assert.equal(desired.formatQuantity({amount: '1.5', unit: 'Gi'}), '1.5Gi');
  assert.equal(desired.quantityValue('500m'), 0.5);
  assert.equal(desired.quantityValue('1Gi'), 2 ** 30);
  assert.ok(Number.isNaN(desired.quantityValue('lots')));
  assert.equal(desired.usageRatio('512Mi', '1Gi'), 0.5);
  assert.equal(desired.usageRatio(undefined, '4'), 0);
  assert.equal(desired.usageRatio('1', undefined), null);
});

test('cluster affinity: required terms are ORed, preferred terms add weight', () => {
  const affinity = {
    required: [
      {matchExpressions: [{key: 'region', operator: 'In', values: ['eu']}, {key: 'gpu', operator: 'Exists'}]},
      {matchExpressions: [{key: 'tier', operator: 'Gt', values: ['2']}]},
    ],
    preferred: [{weight: 30, preference: {matchExpressions: [{key: 'zone', operator: 'NotIn', values: ['a']}]}}],
  };
  assert.deepEqual(desired.affinityAdmits(affinity, {region: 'eu', gpu: 'true', zone: 'b'}), {admitted: true, score: 30});
  assert.deepEqual(desired.affinityAdmits(affinity, {region: 'eu', zone: 'a'}), {admitted: false, score: 0});
  assert.equal(desired.affinityAdmits(affinity, {tier: '3', zone: 'a'}).admitted, true);
  assert.equal(desired.affinityAdmits(affinity, {tier: 'x'}).admitted, false);
  assert.deepEqual(desired.affinityAdmits(undefined, {}), {admitted: true, score: 0});
});

test('catalogs gather the keys and values already in use', () => {
  assert.deepEqual(desired.labelCatalog([{env: 'prod', region: 'bj'}, {env: 'dev'}, undefined]), {env: ['dev', 'prod'], region: ['bj']});
  assert.deepEqual(desired.taintCatalog([{key: 'gpu', effect: 'NoSchedule'}, {key: 'tier', value: 'edge', effect: 'NoExecute'}]), {gpu: [], tier: ['edge']});
});

test('nearlyFull lists resources at or above the threshold, fullest first', () => {
  const full = desired.nearlyFull([
    {name: 'cpu', used: '3400m', hard: '4'},
    {name: 'memory', used: '15Gi', hard: '16Gi'},
    {name: 'pods', used: '10', hard: '110'},
    {name: 'unknown', used: '1', hard: undefined},
  ]);
  assert.deepEqual(full.map((i) => i.name), ['memory', 'cpu']);
  assert.equal(desired.nearlyFull([{name: 'cpu', used: '3', hard: '4'}]).length, 0);
});

test('quotaNearlyFull names the fullest quotas per cluster', () => {
  const full = desired.quotaNearlyFull([
    {cluster: 'hub', hard: {cpu: '4', memory: '8Gi'}, used: {cpu: '3.6', memory: '1Gi'}},
    {cluster: 'member', hard: {pods: '10'}, used: {pods: '10'}},
  ]);
  assert.deepEqual(full.map((f) => f.name), ['member pods', 'hub cpu']);
  assert.equal(full[0].ratio, 1);
  assert.deepEqual(desired.quotaNearlyFull(undefined), []);
});
