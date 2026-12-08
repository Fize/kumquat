// Shared scaffolding for desired-state forms: section layout with anchor
// navigation, a form/JSON tab pair kept in sync, and the request preview
// with a diff against the current version.
import {useState, type ReactNode} from 'react';
import {useI18n, type MessageKey} from '../../i18n';
import {Card, Message, Tabs, Textarea} from '../../design';
import {diff, type FieldError} from '../../lib/desired';

export interface Section {
  id: string;
  title: MessageKey;
  content: ReactNode;
  hidden?: boolean;
}

export function errorFor(errors: FieldError[], path: string, t: (k: MessageKey) => string): string | undefined {
  const match = errors.find((e) => e.path === path);
  return match ? t(match.message) : undefined;
}

export function DesiredForm<T extends object>({
  sections,
  desired,
  onDesiredChange,
  original,
  request,
  errors,
  actions,
  banner,
}: {
  sections: Section[];
  desired: T;
  onDesiredChange: (value: T) => void;
  original?: T;
  request: unknown;
  errors: FieldError[];
  actions: ReactNode;
  banner?: ReactNode;
}) {
  const {t} = useI18n();
  const [tab, setTab] = useState('form');
  const [text, setText] = useState('');
  const [jsonError, setJsonError] = useState('');
  const visible = sections.filter((s) => !s.hidden);
  const changes = original ? diff(original, desired) : [];

  const openJson = (value: string) => {
    if (value === 'json') {
      setText(JSON.stringify(desired, null, 2));
      setJsonError('');
    }
    setTab(value);
  };
  const editJson = (next: string) => {
    setText(next);
    try {
      const parsed = JSON.parse(next);
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new Error();
      setJsonError('');
      onDesiredChange(parsed as T);
    } catch {
      setJsonError(t('Enter a JSON object.'));
    }
  };

  return (
    <div className="form-layout">
      <nav className="form-layout__nav" aria-label={t('Form sections')}>
        {tab === 'form' &&
          visible.map((s) => (
            <a key={s.id} href={`#section-${s.id}`}>
              {t(s.title)}
            </a>
          ))}
      </nav>
      <div className="stack">
        {banner}
        <Tabs
          label={t('Editor mode')}
          value={tab}
          onChange={openJson}
          items={[
            {
              value: 'form',
              label: t('Form'),
              content: (
                <div className="stack">
                  {visible.map((s) => (
                    <Card key={s.id} id={`section-${s.id}`} title={t(s.title)} className="form-section">
                      {s.content}
                    </Card>
                  ))}
                </div>
              ),
            },
            {
              value: 'json',
              label: t('Desired state JSON'),
              content: (
                <Card>
                  <div className="stack stack--s">
                    <Textarea
                      code
                      rows={28}
                      aria-label={t('Desired state JSON')}
                      value={text}
                      onChange={(e) => editJson(e.target.value)}
                      aria-invalid={!!jsonError || undefined}
                      spellCheck={false}
                    />
                    {jsonError && <span className="field__error">{jsonError}</span>}
                    <span className="field__hint">{t('Valid JSON is applied to the form immediately.')}</span>
                  </div>
                </Card>
              ),
            },
          ]}
        />
        <div className="form-actions">{actions}</div>
      </div>
      <aside className="form-layout__aside">
        {errors.length > 0 && (
          <Message tone="warning" title={t('{count} fields need attention', {count: errors.length})}>
            <ul style={{margin: 0, paddingInlineStart: 'var(--spacing-l)'}}>
              {errors.slice(0, 8).map((e) => (
                <li key={e.path + e.message}>
                  <code>{e.path}</code>: {t(e.message)}
                </li>
              ))}
            </ul>
          </Message>
        )}
        {original && (
          <Card title={t('Changes')}>
            {changes.length === 0 ? (
              <span className="text-secondary">{t('No changes yet')}</span>
            ) : (
              <div className="diff">
                {changes.slice(0, 30).map((c) => (
                  <div key={c.path} className="stack" style={{gap: 'var(--spacing-xxs)'}}>
                    <span className="diff__path">{c.path}</span>
                    {c.before !== undefined && <span className="diff__before">- {JSON.stringify(c.before)}</span>}
                    {c.after !== undefined && <span className="diff__after">+ {JSON.stringify(c.after)}</span>}
                  </div>
                ))}
              </div>
            )}
          </Card>
        )}
        <Card title={t('Request body')}>
          <pre className="code" tabIndex={0} aria-label={t('Request body')}>
            {JSON.stringify(request, null, 2)}
          </pre>
        </Card>
      </aside>
    </div>
  );
}
