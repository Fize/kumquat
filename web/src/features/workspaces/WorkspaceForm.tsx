import {useMemo, useState} from 'react';
import {Link, useNavigate, useParams} from 'react-router-dom';
import {endpoints} from '../../api/endpoints';
import {keys, useAllProjects, useApplications, useClusters, useSubmit, useWorkspace} from '../../api/queries';
import type {WorkspaceDesired, WorkspaceResource} from '../../api/types';
import {useI18n} from '../../i18n';
import {clone, compact, defaultWorkspace, effectiveSelector, selectorMatches, validateWorkspace} from '../../lib/desired';
import {
  Badge,
  Button,
  Field,
  Fieldset,
  Input,
  JsonObjectEditor,
  KeyValueEditor,
  Message,
  PageHeader,
  QueryState,
  Select,
  SelectorEditor,
  StatusBadge,
} from '../../design';
import {DesiredForm, errorFor, type Section} from '../resources/DesiredForm';
import {SubmitError, useAccepted} from '../resources/shared';

export function WorkspaceCreatePage() {
  return <WorkspaceForm />;
}

export function WorkspaceEditPage() {
  const {id} = useParams();
  const query = useWorkspace(id);
  return <QueryState query={query}>{(ws) => <WorkspaceForm key={ws.id} existing={ws} />}</QueryState>;
}

function WorkspaceForm({existing}: {existing?: WorkspaceResource}) {
  const {t} = useI18n();
  const navigate = useNavigate();
  const editing = !!existing;
  const original = useMemo(() => (existing ? clone(existing.desired.workspace) : undefined), [existing]);
  const [name, setName] = useState(existing?.name ?? '');
  const [projectId, setProjectId] = useState(existing?.projectId ?? '');
  const [desired, setDesired] = useState<WorkspaceDesired>(() => original ?? defaultWorkspace());
  const [constraintsValid, setConstraintsValid] = useState(true);
  const [touched, setTouched] = useState(false);
  const projects = useAllProjects(!editing);
  const clusters = useClusters();
  const apps = useApplications(editing);
  const hasApps = editing && (apps.data ?? []).some((a) => a.parentId === existing.id);

  const errors = validateWorkspace(desired);
  const err = (path: string) => (touched ? errorFor(errors, path, t) : undefined);
  const patch = (p: Partial<WorkspaceDesired>) => setDesired((d) => ({...d, ...p}));
  const advanced = !!desired.clusterSelector;

  const body = compact(desired);
  const request = editing ? {desired: {workspace: body}} : {name: name.trim(), projectId, desired: {workspace: body}};
  const accepted = useAccepted((op) => navigate(`/workspaces/${op.resourceId}`));
  const submit = useSubmit<void>(
    (_, key) =>
      editing
        ? endpoints.updateWorkspace(existing.id, {desired: {workspace: body}}, key)
        : endpoints.createWorkspace({name: name.trim(), projectId, desired: {workspace: body}}, key),
    {invalidate: [keys.workspaces], onAccepted: accepted},
  );
  const blocked = errors.length > 0 || !constraintsValid || (!editing && (!name.trim() || !projectId));
  const onSubmit = () => {
    setTouched(true);
    if (!blocked) submit.submit();
  };

  const selector = effectiveSelector(desired);
  const matched = (clusters.data ?? []).filter((c) => selectorMatches(selector, c.observed.cluster?.labels));

  // Switching modes converts between the shorthand labels map and the full
  // selector without losing the labels already entered.
  const setAdvanced = (on: boolean) => {
    if (on) setDesired({...desired, clusterSelector: {matchLabels: desired.clusterMatchLabels ?? {}}, clusterMatchLabels: undefined});
    else setDesired({...desired, clusterMatchLabels: desired.clusterSelector?.matchLabels ?? {}, clusterSelector: undefined});
  };

  const sections: Section[] = [
    {
      id: 'basics',
      title: 'Basics',
      content: (
        <div className="grid-2">
          <Field label={t('Name')} required hint={editing ? t('The name cannot be changed.') : undefined} error={touched && !editing && !name.trim() ? t('Required') : undefined}>
            <Input value={name} disabled={editing} onChange={(e) => setName(e.target.value)} />
          </Field>
          <Field label={t('Project')} required hint={editing ? t('The project cannot be changed.') : undefined} error={touched && !editing && !projectId ? t('Required') : undefined}>
            {editing ? (
              <Input value={existing.projectId ?? ''} disabled />
            ) : (
              <Select
                value={projectId}
                onChange={setProjectId}
                placeholder={t('Select…')}
                options={(projects.data ?? []).map((p) => ({value: p.id, label: p.module?.path ? `${p.name} · ${p.module.path}` : p.name}))}
              />
            )}
          </Field>
          <Field
            label={t('Namespace')}
            required
            error={err('namespace')}
            hint={hasApps ? t('The namespace cannot change while the workspace has applications.') : t('Created on every selected cluster.')}
          >
            <Input value={desired.namespace ?? ''} disabled={hasApps} onChange={(e) => patch({namespace: e.target.value})} />
          </Field>
        </div>
      ),
    },
    {
      id: 'clusters',
      title: 'Cluster selection',
      content: (
        <>
          <div className="row">
            <Button variant={advanced ? 'default' : 'primary'} onClick={() => setAdvanced(false)} aria-pressed={!advanced}>
              {t('Match labels')}
            </Button>
            <Button variant={advanced ? 'primary' : 'default'} onClick={() => setAdvanced(true)} aria-pressed={advanced}>
              {t('Label selector')}
            </Button>
          </div>
          {advanced ? (
            <SelectorEditor value={desired.clusterSelector} onChange={(clusterSelector) => patch({clusterSelector})} />
          ) : (
            <Fieldset legend={t('Cluster labels')} hint={t('Clusters carrying all of these labels are selected. An empty selector selects no cluster.')}>
              <KeyValueEditor value={desired.clusterMatchLabels} onChange={(clusterMatchLabels) => patch({clusterMatchLabels})} addLabel={t('Add label')} />
            </Fieldset>
          )}
          {err('clusterSelector') && <span className="field__error">{err('clusterSelector')}</span>}
          <Message tone={matched.length ? 'info' : 'warning'} title={t('{count} of {total} clusters match', {count: matched.length, total: clusters.data?.length ?? 0})}>
            <div className="row">
              {matched.map((c) => (
                <Badge key={c.id} tone="brand">
                  {c.name}
                </Badge>
              ))}
            </div>
          </Message>
          <ClusterLabels clusters={clusters.data ?? []} />
        </>
      ),
    },
    {
      id: 'constraints',
      title: 'Resource constraints',
      content: (
        <Fieldset legend={t('Resource constraints')} hint={t('Free-form object in the API contract; edit as JSON.')}>
          <JsonObjectEditor
            label={t('Resource constraints')}
            value={desired.resourceConstraints}
            onChange={(resourceConstraints) => patch({resourceConstraints})}
            onValidity={setConstraintsValid}
          />
        </Fieldset>
      ),
    },
  ];

  return (
    <>
      <PageHeader
        breadcrumb={
          <>
            <Link to="/workspaces">{t('Workspaces')}</Link>
            {editing && (
              <>
                <span>/</span>
                <Link to={`/workspaces/${existing.id}`}>{existing.name}</Link>
              </>
            )}
          </>
        }
        title={editing ? t('Edit {name}', {name: existing.name}) : t('Create workspace')}
        description={t('A workspace is a namespace provisioned on a set of clusters.')}
      />
      <DesiredForm
        sections={sections}
        desired={desired}
        onDesiredChange={setDesired}
        original={original}
        request={request}
        errors={touched ? errors : []}
        banner={<SubmitError submit={submit} />}
        actions={
          <>
            <Button onClick={() => navigate(editing ? `/workspaces/${existing.id}` : '/workspaces')}>{t('Cancel')}</Button>
            <Button variant="primary" size="large" disabled={submit.isPending || submit.uncertain} onClick={onSubmit}>
              {submit.isPending ? t('Submitting…') : editing ? t('Save changes') : t('Create workspace')}
            </Button>
          </>
        }
      />
    </>
  );
}

function ClusterLabels({clusters}: {clusters: {id: string; name: string; observed: {cluster?: {labels?: Record<string, string>; state: string}}}[]}) {
  const {t} = useI18n();
  if (clusters.length === 0) return null;
  return (
    <details>
      <summary>{t('Available cluster labels')}</summary>
      <div className="stack stack--s" style={{marginBlockStart: 'var(--spacing-s)'}}>
        {clusters.map((c) => (
          <div key={c.id} className="row">
            <strong>{c.name}</strong>
            <StatusBadge kind="cluster" value={c.observed.cluster?.state} />
            {Object.entries(c.observed.cluster?.labels ?? {}).map(([k, v]) => (
              <code key={k}>
                {k}={v}
              </code>
            ))}
          </div>
        ))}
      </div>
    </details>
  );
}
