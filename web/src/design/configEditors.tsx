// Editors for application configuration: configs the platform renders into
// ConfigMaps, Secret mounts, and the per-cluster overrides of both and of
// containers. Injection is implicit, so nothing here names a volume or mount.
import type {AppConfig, ConfigOverride, ConfigType, ContainerOverride, SecretMount} from '../api/types';
import {useI18n} from '../i18n';
import {configDir} from '../lib/desired';
import {MultiChoiceInput} from './choice';
import {EnvEditor, Fieldset, KeyValueEditor, StringListEditor, useRows} from './editors';
import {Button, Field, IconButton, Input, Select, Switch, Textarea} from './primitives';
import {ResourceRequirementsEditor} from './specEditors';

/* Files ------------------------------------------------------------------- */

type FileRow = {name: string; content: string};
const fileRows = (v: Record<string, string> | undefined): FileRow[] => Object.entries(v ?? {}).map(([name, content]) => ({name, content}));
const fileValue = (rows: FileRow[]) => Object.fromEntries(rows.filter((r) => r.name.trim()).map((r) => [r.name.trim(), r.content]));

// FilesEditor edits the files of a file config: one file per key, shown with
// the path it lands at in the containers.
export function FilesEditor({value, onChange, dir}: {value: Record<string, string> | undefined; onChange: (value: Record<string, string>) => void; dir: string}) {
  const {t} = useI18n();
  const [rows, setRows] = useRows(value, fileRows, fileValue, onChange);
  const set = (i: number, patch: Partial<FileRow>) => setRows(rows.map((r, j) => (j === i ? {...r, ...patch} : r)));
  return (
    <div className="editor-rows">
      {rows.map((row, i) => (
        <div className="editor-row editor-row--file" key={i}>
          <div className="stack stack--xs">
            <Input aria-label={t('File name')} placeholder={t('File name')} value={row.name} onChange={(e) => set(i, {name: e.target.value})} />
            {row.name.trim() && <span className="field__hint mono">{`${dir}/${row.name.trim()}`}</span>}
          </div>
          <Textarea code rows={6} aria-label={t('Content')} placeholder={t('Content')} value={row.content} onChange={(e) => set(i, {content: e.target.value})} />
          <IconButton label={t('Remove')} icon="trash" onClick={() => setRows(rows.filter((_, j) => j !== i))} />
        </div>
      ))}
      <div>
        <Button icon="plus" onClick={() => setRows([...rows, {name: '', content: ''}])}>
          {t('Add file')}
        </Button>
      </div>
    </div>
  );
}

// ConfigData edits the data of a config the way its type reads it.
function ConfigData({type, dir, value, onChange}: {type: ConfigType; dir: string; value: Record<string, string> | undefined; onChange: (value: Record<string, string>) => void}) {
  const {t} = useI18n();
  return type === 'env' ? (
    <KeyValueEditor value={value} onChange={onChange} keyLabel={t('Variable name')} valueLabel={t('Value')} addLabel={t('Add variable')} />
  ) : (
    <FilesEditor value={value} onChange={onChange} dir={dir} />
  );
}

function BinaryNote({data}: {data: Record<string, string> | undefined}) {
  const {t} = useI18n();
  const count = Object.keys(data ?? {}).length;
  return count ? <span className="field__hint">{t('{count} binary files are kept as they are; change them through the API.', {count})}</span> : null;
}

/* Configs ----------------------------------------------------------------- */

export function ConfigsEditor({
  value,
  onChange,
  containers,
  errorFor,
}: {
  value: AppConfig[] | undefined;
  onChange: (value: AppConfig[]) => void;
  containers: string[];
  errorFor: (path: string) => string | undefined;
}) {
  const {t} = useI18n();
  const configs = value ?? [];
  const set = (i: number, patch: Partial<AppConfig>) => onChange(configs.map((c, j) => (j === i ? {...c, ...patch} : c)));
  const setType = (i: number, type: ConfigType) => {
    const {path: _path, mode: _mode, binaryData: _binary, ...rest} = configs[i];
    onChange(configs.map((c, j) => (j === i ? (type === 'env' ? {...rest, type} : {...c, type}) : c)));
  };
  return (
    <div className="stack">
      {configs.length === 0 && <span className="text-secondary">{t('No configs.')}</span>}
      {configs.map((c, i) => (
        <div className="subcard" key={i}>
          <div className="row row--between">
            <strong>{c.name || t('Config {n}', {n: i + 1})}</strong>
            <IconButton label={t('Remove config')} icon="trash" onClick={() => onChange(configs.filter((_, j) => j !== i))} />
          </div>
          <div className="grid-3">
            <Field label={t('Name')} required hint={t('Lowercase letters, digits and hyphens.')} error={errorFor(`configs.${i}.name`)}>
              <Input value={c.name} onChange={(e) => set(i, {name: e.target.value})} />
            </Field>
            <Field label={t('Type')} required>
              <Select
                value={c.type}
                onChange={(type) => setType(i, type as ConfigType)}
                options={[
                  {value: 'env', label: t('Environment variables')},
                  {value: 'file', label: t('Files')},
                ]}
              />
            </Field>
            <Field label={t('Containers')} hint={t('Empty means every container.')} error={errorFor(`configs.${i}.containers`)}>
              <MultiChoiceInput
                aria-label={t('Containers')}
                placeholder={t('All containers')}
                value={c.containers ?? []}
                choices={containers}
                onChange={(names) => set(i, {containers: names.length ? names : undefined})}
              />
            </Field>
          </div>
          {c.type === 'file' && (
            <div className="grid-2">
              <Field label={t('Directory')} hint={t('Each file is mounted on its own, so the rest of the directory stays.')} error={errorFor(`configs.${i}.path`)}>
                <Input className="mono" value={c.path ?? ''} placeholder={configDir({...c, path: undefined})} onChange={(e) => set(i, {path: e.target.value || undefined})} />
              </Field>
              <Field label={t('File mode')} hint={t('Octal, such as 0644 or 0755.')} error={errorFor(`configs.${i}.mode`)}>
                <Input className="mono" value={c.mode ?? ''} placeholder="0644" onChange={(e) => set(i, {mode: e.target.value || undefined})} />
              </Field>
            </div>
          )}
          <Fieldset legend={c.type === 'env' ? t('Variables') : t('Files')} error={errorFor(`configs.${i}.data`)}>
            <ConfigData type={c.type} dir={configDir(c)} value={c.data} onChange={(data) => set(i, {data})} />
            <BinaryNote data={c.binaryData} />
          </Fieldset>
        </div>
      ))}
      <div>
        <Button icon="plus" onClick={() => onChange([...configs, {name: '', type: 'env'}])}>
          {t('Add config')}
        </Button>
      </div>
    </div>
  );
}

/* Secret mounts ----------------------------------------------------------- */

const mountRows = (v: SecretMount[] | undefined) => (v ?? []).map((m) => ({...m}));
const mountValue = (rows: SecretMount[]) => rows;

export function SecretMountsEditor({
  value,
  onChange,
  containers,
}: {
  value: SecretMount[] | undefined;
  onChange: (value: SecretMount[]) => void;
  containers: string[];
}) {
  const {t} = useI18n();
  const [rows, setRows] = useRows(value, mountRows, mountValue, onChange);
  const set = (i: number, patch: Partial<SecretMount>) => setRows(rows.map((r, j) => (j === i ? {...r, ...patch} : r)));
  return (
    <div className="editor-rows">
      {rows.map((row, i) => (
        <div className="stack stack--xs" key={i}>
          <div className="editor-row editor-row--mount">
            <Input aria-label={t('Secret')} placeholder={t('Secret')} value={row.name} onChange={(e) => set(i, {name: e.target.value})} />
            <Input className="mono" aria-label={t('Directory')} placeholder="/etc/tls" value={row.path} onChange={(e) => set(i, {path: e.target.value})} />
            <Input className="mono" aria-label={t('File mode')} placeholder="0400" value={row.mode ?? ''} onChange={(e) => set(i, {mode: e.target.value || undefined})} />
            <MultiChoiceInput
              aria-label={t('Containers')}
              placeholder={t('All containers')}
              value={row.containers ?? []}
              choices={containers}
              onChange={(names) => set(i, {containers: names.length ? names : undefined})}
            />
            <IconButton label={t('Remove')} icon="trash" onClick={() => setRows(rows.filter((_, j) => j !== i))} />
          </div>
          <Switch label={t('Optional: pods start while the Secret is missing')} checked={!!row.optional} onChange={(optional) => set(i, {optional: optional || undefined})} />
        </div>
      ))}
      <div>
        <Button icon="key" onClick={() => setRows([...rows, {name: '', path: ''}])}>
          {t('Mount a Secret')}
        </Button>
      </div>
    </div>
  );
}

/* Overrides --------------------------------------------------------------- */

export function ContainerOverridesEditor({
  value,
  onChange,
  containers,
}: {
  value: ContainerOverride[] | undefined;
  onChange: (value: ContainerOverride[]) => void;
  containers: string[];
}) {
  const {t} = useI18n();
  const items = value ?? [];
  const set = (i: number, patch: Partial<ContainerOverride>) => onChange(items.map((c, j) => (j === i ? {...c, ...patch} : c)));
  const free = containers.filter((name) => !items.some((c) => c.name === name));
  return (
    <div className="stack stack--s">
      {items.map((c, i) => (
        <div className="subcard" key={i}>
          <div className="row row--between">
            <Field label={t('Container')} required>
              <Select value={c.name} onChange={(name) => set(i, {name})} options={[...new Set([c.name, ...free])].filter(Boolean).map((n) => ({value: n, label: n}))} placeholder={t('Select…')} />
            </Field>
            <IconButton label={t('Remove')} icon="trash" onClick={() => onChange(items.filter((_, j) => j !== i))} />
          </div>
          <Field label={t('Image')}>
            <Input list="known-images" value={c.image ?? ''} onChange={(e) => set(i, {image: e.target.value || undefined})} />
          </Field>
          <div className="grid-2">
            <Fieldset legend={t('Command')}>
              <StringListEditor value={c.command} onChange={(command) => set(i, {command})} itemLabel={t('Command')} addLabel={t('Add command part')} />
            </Fieldset>
            <Fieldset legend={t('Arguments')}>
              <StringListEditor value={c.args} onChange={(args) => set(i, {args})} itemLabel={t('Arguments')} addLabel={t('Add argument')} />
            </Fieldset>
          </div>
          <Fieldset legend={t('Environment variables')} hint={t('Replace variables of the same name or add new ones.')}>
            <EnvEditor value={c.env} onChange={(env) => set(i, {env})} />
          </Fieldset>
          <Fieldset legend={t('Resources')}>
            <ResourceRequirementsEditor value={c.resources} onChange={(resources) => set(i, {resources})} />
          </Fieldset>
        </div>
      ))}
      <div>
        <Button icon="plus" disabled={free.length === 0} onClick={() => onChange([...items, {name: free[0]}])}>
          {t('Override a container')}
        </Button>
      </div>
    </div>
  );
}

export function ConfigOverridesEditor({
  value,
  onChange,
  configs,
}: {
  value: ConfigOverride[] | undefined;
  onChange: (value: ConfigOverride[]) => void;
  configs: AppConfig[];
}) {
  const {t} = useI18n();
  const items = value ?? [];
  const set = (i: number, patch: Partial<ConfigOverride>) => onChange(items.map((c, j) => (j === i ? {...c, ...patch} : c)));
  const named = configs.filter((c) => c.name);
  const free = named.filter((c) => !items.some((o) => o.name === c.name)).map((c) => c.name);
  return (
    <div className="stack stack--s">
      {items.map((o, i) => {
        const base = named.find((c) => c.name === o.name);
        return (
          <div className="subcard" key={i}>
            <div className="row row--between">
              <Field label={t('Config')} required>
                <Select value={o.name} onChange={(name) => set(i, {name, data: undefined})} options={[...new Set([o.name, ...free])].filter(Boolean).map((n) => ({value: n, label: n}))} placeholder={t('Select…')} />
              </Field>
              <IconButton label={t('Remove')} icon="trash" onClick={() => onChange(items.filter((_, j) => j !== i))} />
            </div>
            {base && (
              <Fieldset legend={base.type === 'env' ? t('Variables') : t('Files')} hint={t('Replace keys of the same name or add new ones.')}>
                <ConfigData type={base.type} dir={configDir(base)} value={o.data} onChange={(data) => set(i, {data})} />
                <BinaryNote data={o.binaryData} />
              </Fieldset>
            )}
          </div>
        );
      })}
      <div>
        <Button icon="plus" disabled={free.length === 0} onClick={() => onChange([...items, {name: free[0]}])}>
          {t('Override a config')}
        </Button>
      </div>
    </div>
  );
}
