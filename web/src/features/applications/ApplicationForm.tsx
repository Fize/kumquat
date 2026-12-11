import {useMemo, useState, type ReactNode} from 'react';
import {Link, useNavigate, useParams, useSearchParams} from 'react-router-dom';
import {endpoints} from '../../api/endpoints';
import {keys, useApplication, useApplications, useClusters, useSubmit, useWorkspaces} from '../../api/queries';
import type {ApplicationDesired, ApplicationResource, Container, PolicyOverride, WorkloadKind} from '../../api/types';
import {useI18n} from '../../i18n';
import {
  clone,
  compact,
  defaultApplication,
  kindTraits,
  labelCatalog,
  setWorkloadKind,
  taintCatalog,
  validateApplication,
  workloadKinds,
} from '../../lib/desired';
import {
  Button,
  ChoiceInput,
  EnvEditor,
  Field,
  Fieldset,
  IconButton,
  Input,
  KeyValueEditor,
  NumberInput,
  PageHeader,
  QueryState,
  Select,
  SelectorEditor,
  StringListEditor,
  Switch,
  TolerationsEditor,
} from '../../design';
import {ConfigOverridesEditor, ConfigsEditor, ContainerOverridesEditor, SecretMountsEditor} from '../../design/configEditors';
import {ClusterAffinityEditor, ResourceRequirementsEditor, RolloutStrategyEditor} from '../../design/specEditors';
import {DesiredForm, errorFor, type Section} from '../resources/DesiredForm';
import {Breadcrumb, SubmitError, useAccepted, useOwnerTrail} from '../resources/shared';
import {useSession} from '../../app/session';
import {useScope} from '../../app/scope';
import {can} from '../../lib/permissions';

// ContainerMore folds the optional container settings away while a new
// application is created; they stay open once anything in them is set.
function ContainerMore({open, children}: {open: boolean; children: ReactNode}) {
  const {t} = useI18n();
  return (
    <details className="disclosure" open={open}>
      <summary>{t('Command, environment variables and resources')}</summary>
      <div className="stack">{children}</div>
    </details>
  );
}

export function ApplicationCreatePage() {
  return <ApplicationForm />;
}

export function ApplicationEditPage() {
  const {id} = useParams();
  const query = useApplication(id);
  return <QueryState query={query}>{(app) => <ApplicationForm key={app.id} existing={app} />}</QueryState>;
}

const jobFields = [
  ['completions', 'Completions'],
  ['parallelism', 'Parallelism'],
  ['backoffLimit', 'Backoff limit'],
  ['ttlSecondsAfterFinished', 'TTL after finished (s)'],
  ['successfulJobsHistoryLimit', 'Successful jobs history'],
  ['failedJobsHistoryLimit', 'Failed jobs history'],
] as const;

const schedules = [
  ['*/5 * * * *', 'Every 5 minutes'],
  ['0 * * * *', 'Every hour'],
  ['0 0 * * *', 'Every day at 00:00'],
  ['0 0 * * 1', 'Every Monday at 00:00'],
  ['0 0 1 * *', 'On the 1st of every month'],
] as const;

const parseIntOrPercent = (text: string): number | string | undefined => {
  if (text.trim() === '') return undefined;
  return /^\d+$/.test(text.trim()) ? Number(text.trim()) : text.trim();
};

function ApplicationForm({existing}: {existing?: ApplicationResource}) {
  const {t} = useI18n();
  const navigate = useNavigate();
  const editing = !!existing;
  const original = useMemo(() => (existing ? clone(existing.desired.application) : undefined), [existing]);
  const [name, setName] = useState(existing?.name ?? '');
  const [params] = useSearchParams();
  const [workspaceId, setWorkspaceId] = useState(existing?.parentId ?? params.get('workspaceId') ?? '');
  const [desired, setDesired] = useState<ApplicationDesired>(() => original ?? defaultApplication());
  const [touched, setTouched] = useState(false);
  const workspaces = useWorkspaces();
  // The trail follows the workspace being deployed into, so opening the form
  // from a project or workspace keeps the user where they came from.
  const parent = workspaces.data?.find((w) => w.id === (existing?.parentId ?? workspaceId));
  const trail = useOwnerTrail(parent?.projectId ?? existing?.projectId, parent && {id: parent.id, name: parent.name});
  const {user} = useSession();
  const {inScope} = useScope();
  const selectable = (workspaces.data ?? []).filter((w) => w.state !== 'unassigned' && w.syncState !== 'deleting' && (w.id === workspaceId || inScope(w.moduleId)));
  const clusters = useClusters();
  const apps = useApplications();
  const adopted = (clusters.data ?? []).filter((c) => c.state !== 'discovered');
  const clusterLabels = clusters.data && adopted.map((c) => ({name: c.name, labels: c.observed.cluster?.labels}));
  // What the clusters and the other applications already use, offered in
  // the editors so that only new values need typing.
  const clusterCatalog = labelCatalog(adopted.map((c) => c.observed.cluster?.labels));
  const taints = taintCatalog(adopted.flatMap((c) => c.observed.cluster?.taints ?? c.desired.cluster?.taints ?? []));
  const others = (apps.data ?? []).filter((a) => a.id !== existing?.id);
  const podLabels = labelCatalog(others.map((a) => a.desired.application.template?.labels));
  const images = [...new Set(others.flatMap((a) => (a.desired.application.template?.containers ?? []).map((c) => c.image)).filter(Boolean))].sort();

  const errors = validateApplication(desired);
  const basicsError = !editing && (!name.trim() ? 'name' : !workspaceId ? 'workspace' : '');
  const err = (path: string) => (touched ? errorFor(errors, path, t) : undefined);
  const patch = (p: Partial<ApplicationDesired>) => setDesired((d) => ({...d, ...p}));
  const traits = kindTraits(desired.workload.kind);
  const containers = desired.template?.containers ?? [];
  const setContainer = (i: number, c: Partial<Container>) =>
    patch({template: {...desired.template, containers: containers.map((x, j) => (j === i ? {...x, ...c} : x))}});
  const containerNames = containers.map((c) => c.name).filter(Boolean);
  const overrides = desired.overrides ?? [];
  const setOverride = (i: number, o: Partial<PolicyOverride>) =>
    patch({overrides: overrides.map((x, j) => (j === i ? {...x, ...o} : x))});

  const body = compact(desired);

  const accepted = useAccepted((op) => navigate(`/applications/${op.resourceId}`));
  const submit = useSubmit<void>(
    (_, key) =>
      editing
        ? endpoints.updateApplication(existing.id, {desired: {application: body}}, key)
        : endpoints.createApplication({name: name.trim(), workspaceId, desired: {application: body}}, key),
    {invalidate: [keys.applications], onAccepted: accepted},
  );
  const blocked = errors.length > 0 || !!basicsError;
  const onSubmit = () => {
    setTouched(true);
    if (!blocked) submit.submit();
  };

  const sections: Section[] = [
    {
      id: 'basics',
      title: 'Basics',
      content: (
        <div className="grid-2">
          <Field label={t('Name')} required hint={editing ? t('The name cannot be changed.') : t('Lowercase letters, digits and hyphens.')} error={touched && !editing && !name.trim() ? t('Required') : undefined}>
            <Input value={name} disabled={editing} onChange={(e) => setName(e.target.value)} />
          </Field>
          <Field label={t('Workspace')} required hint={editing ? t('The workspace cannot be changed.') : undefined} error={touched && !editing && !workspaceId ? t('Required') : undefined}>
            {editing ? (
              <Input value={workspaces.data?.find((w) => w.id === existing.parentId)?.name ?? existing.parentId ?? ''} disabled />
            ) : workspaces.data && selectable.length === 0 ? (
              <span className="text-secondary">
                {can(user, 'workspace', 'write') ? (
                  <Link to="/workspaces/new">{t('Create a workspace first: applications run in one.')}</Link>
                ) : (
                  t('Applications run in a workspace. Ask an administrator for one.')
                )}
              </span>
            ) : (
              <Select
                value={workspaceId}
                onChange={setWorkspaceId}
                placeholder={t('Select…')}
                options={selectable.map((w) => ({value: w.id, label: `${w.name} (${w.desired.workspace.namespace ?? ''})`}))}
              />
            )}
          </Field>
        </div>
      ),
    },
    {
      id: 'workload',
      title: 'Workload',
      content: (
        <>
          <div className="grid-2">
            <Field label={t('Workload kind')} required>
              <Select
                value={desired.workload.kind}
                onChange={(v) => setDesired(setWorkloadKind(desired, v as WorkloadKind))}
                options={workloadKinds.map((k) => ({value: k, label: k}))}
              />
            </Field>
            {traits.replicas && (
              <Field label={t('Replicas')} required hint={t('Total replicas across all clusters.')} error={err('replicas')}>
                <NumberInput min={0} value={desired.replicas} onChange={(replicas) => patch({replicas})} />
              </Field>
            )}
          </div>
          {traits.schedule && (
            <div className="grid-2">
              <Field label={t('Schedule')} required hint={t('Choose a common schedule, or Other… for a cron expression.')} error={err('schedule')}>
                <ChoiceInput
                  value={desired.schedule ?? ''}
                  placeholder="*/5 * * * *"
                  choices={schedules.map(([value, label]) => ({
                    value,
                    label: (
                      <>
                        {t(label)} <span className="mono text-secondary">{value}</span>
                      </>
                    ),
                  }))}
                  onChange={(schedule) => patch({schedule})}
                />
              </Field>
              <Fieldset legend={t('Suspend')}>
                <Switch label={t('Suspend')} checked={!!desired.suspend} onChange={(suspend) => patch({suspend: suspend || undefined})} />
              </Fieldset>
            </div>
          )}
          {traits.job && (
            <div className="grid-3">
              {jobFields.map(([f, label]) => (
                <Field key={f} label={t(label)} error={err(`jobAttributes.${f}`)}>
                  <NumberInput
                    min={0}
                    value={desired.jobAttributes?.[f]}
                    onChange={(v) => patch({jobAttributes: {...desired.jobAttributes, [f]: v}})}
                  />
                </Field>
              ))}
            </div>
          )}
        </>
      ),
    },
    {
      id: 'containers',
      title: 'Containers',
      content: (
        <>
          {err('template.containers') && <span className="field__error">{err('template.containers')}</span>}
          {containers.map((c, i) => (
            <div className="subcard" key={i}>
              <div className="row row--between">
                <strong>{t('Container {n}', {n: i + 1})}</strong>
                <IconButton
                  label={t('Remove container')}
                  icon="trash"
                  disabled={containers.length <= 1}
                  onClick={() => patch({template: {...desired.template, containers: containers.filter((_, j) => j !== i)}})}
                />
              </div>
              <div className="grid-2">
                <Field label={t('Container name')} required error={err(`template.containers.${i}.name`)}>
                  <Input value={c.name} onChange={(e) => setContainer(i, {name: e.target.value})} />
                </Field>
                <Field label={t('Image')} required error={err(`template.containers.${i}.image`)}>
                  <Input list="known-images" value={c.image} placeholder="registry/app:1.0.0" onChange={(e) => setContainer(i, {image: e.target.value})} />
                </Field>
              </div>
              <ContainerMore open={editing || !!(c.command?.length || c.args?.length || c.env?.length || c.resources)}>
              <div className="grid-2">
                <Fieldset legend={t('Command')} hint={t('Overrides the image entrypoint.')}>
                  <StringListEditor value={c.command} onChange={(command) => setContainer(i, {command})} itemLabel={t('Command')} addLabel={t('Add command part')} />
                </Fieldset>
                <Fieldset legend={t('Arguments')}>
                  <StringListEditor value={c.args} onChange={(args) => setContainer(i, {args})} itemLabel={t('Arguments')} addLabel={t('Add argument')} />
                </Fieldset>
              </div>
              <Fieldset legend={t('Environment variables')} hint={t('Values are stored in plain text: read passwords and keys from a Secret. These win over env configs of the same name.')}>
                <EnvEditor value={c.env} onChange={(env) => setContainer(i, {env})} />
              </Fieldset>
              <Fieldset legend={t('Resources')} hint={t('Requests reserve capacity for scheduling; limits cap what the container may use.')}>
                <ResourceRequirementsEditor value={c.resources} onChange={(resources) => setContainer(i, {resources})} />
              </Fieldset>
              </ContainerMore>
            </div>
          ))}
          <div>
            <Button
              icon="plus"
              onClick={() =>
                patch({template: {...desired.template, containers: [...containers, {name: `container-${containers.length + 1}`, image: ''}]}})
              }
            >
              {t('Add container')}
            </Button>
          </div>
        </>
      ),
    },
    {
      id: 'configuration',
      advanced: true,
      title: 'Configuration',
      content: (
        <>
          <span className="text-secondary">
            {t('Configs reach every container without any mount or variable to set: env configs as variables, file configs as files. A change rolls the pods out like a new image. Keep passwords and keys in Secrets.')}
          </span>
          <Fieldset legend={t('Configs')}>
            <ConfigsEditor value={desired.configs} onChange={(configs) => patch({configs})} containers={containerNames} errorFor={err} />
          </Fieldset>
          <Fieldset
            legend={t('Secret mounts')}
            hint={t('Existing Secrets of the member clusters, mounted read-only. The directory shows only the Secret, and rotated values reach running pods. A missing Secret keeps the application off that cluster.')}
          >
            <SecretMountsEditor value={desired.secrets} onChange={(secrets) => patch({secrets})} containers={containerNames} />
          </Fieldset>
        </>
      ),
    },
    {
      id: 'labels',
      advanced: true,
      title: 'Labels and selector',
      content: (
        <>
          <Fieldset legend={t('Pod labels')}>
            <KeyValueEditor
              value={desired.template?.labels}
              onChange={(labels) => patch({template: {...desired.template, labels}})}
              addLabel={t('Add label')}
              catalog={podLabels}
            />
          </Fieldset>
          <Fieldset legend={t('Pod selector')} hint={t('Leave empty to derive the selector from the pod labels.')}>
            <SelectorEditor value={desired.selector} onChange={(selector) => patch({selector})} catalog={labelCatalog([desired.template?.labels])} />
          </Fieldset>
        </>
      ),
    },
    {
      id: 'scheduling',
      advanced: true,
      title: 'Cluster scheduling',
      content: (
        <>
          <Fieldset legend={t('Cluster tolerations')} hint={t('Allow placement on clusters with matching taints.')}>
            <TolerationsEditor value={desired.clusterTolerations} onChange={(clusterTolerations) => patch({clusterTolerations})} catalog={taints} />
          </Fieldset>
          <Fieldset legend={t('Cluster affinity')} hint={t('Narrow down the workspace clusters by their labels.')}>
            <ClusterAffinityEditor
              value={desired.clusterAffinity}
              onChange={(clusterAffinity) => patch({clusterAffinity})}
              clusters={clusterLabels}
            />
          </Fieldset>
        </>
      ),
    },
    {
      id: 'overrides',
      advanced: true,
      title: 'Per-cluster overrides',
      content: (
        <>
          {overrides.length === 0 && <span className="text-secondary">{t('No overrides: every cluster runs the same template.')}</span>}
          {overrides.map((o, i) => (
            <div className="subcard" key={i}>
              <div className="row row--between">
                <strong>{t('Override {n}', {n: i + 1})}</strong>
                <IconButton label={t('Remove override')} icon="trash" onClick={() => patch({overrides: overrides.filter((_, j) => j !== i)})} />
              </div>
              <Fieldset legend={t('Target clusters')}>
                <SelectorEditor value={o.clusterSelector} onChange={(clusterSelector) => setOverride(i, {clusterSelector})} catalog={clusterCatalog} />
              </Fieldset>
              <Fieldset legend={t('Containers')}>
                <ContainerOverridesEditor value={o.containers} onChange={(containers) => setOverride(i, {containers})} containers={containerNames} />
              </Fieldset>
              {(desired.configs ?? []).length > 0 && (
                <Fieldset legend={t('Configs')}>
                  <ConfigOverridesEditor value={o.configs} onChange={(configs) => setOverride(i, {configs})} configs={desired.configs ?? []} />
                </Fieldset>
              )}
            </div>
          ))}
          <div>
            <Button icon="plus" onClick={() => patch({overrides: [...overrides, {}]})}>
              {t('Add override')}
            </Button>
          </div>
        </>
      ),
    },
    {
      id: 'resiliency',
      advanced: true,
      title: 'Resiliency',
      content: (
        <div className="grid-2">
          <Field label={t('Minimum available')} hint={t('Integer or percentage, e.g. 2 or 50%.')} error={err('resiliency.minAvailable')}>
            <Input
              value={desired.resiliency?.minAvailable?.toString() ?? ''}
              onChange={(e) => patch({resiliency: {...desired.resiliency, minAvailable: parseIntOrPercent(e.target.value)}})}
            />
          </Field>
          <Field label={t('Maximum unavailable')} hint={t('Integer or percentage, e.g. 1 or 25%.')} error={err('resiliency.maxUnavailable')}>
            <Input
              value={desired.resiliency?.maxUnavailable?.toString() ?? ''}
              onChange={(e) => patch({resiliency: {...desired.resiliency, maxUnavailable: parseIntOrPercent(e.target.value)}})}
            />
          </Field>
        </div>
      ),
    },
    {
      id: 'rollout',
      advanced: true,
      title: 'Rollout strategy',
      content: (
        <RolloutStrategyEditor
          clusters={adopted.map((c) => c.name)}
          value={desired.rolloutStrategy}
          onChange={(rolloutStrategy) => patch({rolloutStrategy: rolloutStrategy && {...rolloutStrategy, control: desired.rolloutStrategy?.control}})}
        />
      ),
    },
  ];

  return (
    <>
      <PageHeader
        breadcrumb={
          <Breadcrumb
            items={[...trail, editing && {to: `/applications/${existing.id}`, label: existing.name}]}
          />
        }
        title={editing ? t('Edit {name}', {name: existing.name}) : t('Deploy application')}
        description={t('The desired state is applied asynchronously; progress appears in the activity tray.')}
      />
      <datalist id="known-images">
        {images.map((image) => (
          <option key={image} value={image} />
        ))}
      </datalist>
      <DesiredForm
        sections={sections}
        collapseAdvanced={!editing}
        desired={desired}
        original={original}
        errors={touched ? errors : []}
        banner={<SubmitError submit={submit} />}
        actions={
          <>
            <Button onClick={() => navigate(editing ? `/applications/${existing.id}` : '/applications')}>{t('Cancel')}</Button>
            <Button variant="primary" size="large" disabled={submit.isPending || submit.uncertain} onClick={onSubmit}>
              {submit.isPending ? t('Submitting…') : editing ? t('Save changes') : t('Deploy')}
            </Button>
          </>
        }
      />
    </>
  );
}
