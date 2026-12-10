// Shared scaffolding for desired-state forms: section layout with anchor
// navigation, validation hints and the changes against the current version.
import {useState, type ReactNode} from 'react';
import {useI18n, type MessageKey} from '../../i18n';
import {Button, Card, Message} from '../../design';
import {diff, type FieldError} from '../../lib/desired';
import {FieldPath} from './fields';
import {ChangeList} from './shared';

export interface Section {
  id: string;
  title: MessageKey;
  content: ReactNode;
  hidden?: boolean;
  // advanced sections start collapsed in a form that collapses them, so a
  // new resource asks only for what it needs.
  advanced?: boolean;
}

export function errorFor(errors: FieldError[], path: string, t: (k: MessageKey) => string): string | undefined {
  const match = errors.find((e) => e.path === path);
  return match ? t(match.message) : undefined;
}

export function DesiredForm<T extends object>({
  sections,
  desired,
  original,
  errors,
  actions,
  banner,
  collapseAdvanced,
}: {
  sections: Section[];
  desired: T;
  original?: T;
  errors: FieldError[];
  actions: ReactNode;
  banner?: ReactNode;
  collapseAdvanced?: boolean;
}) {
  const {t} = useI18n();
  const [expanded, setExpanded] = useState(!collapseAdvanced);
  const advanced = sections.filter((s) => !s.hidden && s.advanced);
  const visible = sections.filter((s) => !s.hidden && (expanded || !s.advanced));

  return (
    <div className="form-layout">
      <nav className="form-layout__nav" aria-label={t('Form sections')}>
        {visible.map((s) => (
          <a key={s.id} href={`#section-${s.id}`}>
            {t(s.title)}
          </a>
        ))}
      </nav>
      <div className="stack">
        {banner}
        {visible.map((s) => (
          <Card key={s.id} id={`section-${s.id}`} title={t(s.title)} className="form-section">
            {s.content}
          </Card>
        ))}
        {!expanded && advanced.length > 0 && (
          <Card title={t('Advanced settings')} className="form-section">
            <div className="stack stack--s">
              <span className="text-secondary">
                {t('Optional, with defaults that suit most applications: {sections}.', {sections: advanced.map((s) => t(s.title)).join(t(', '))})}
              </span>
              <div>
                <Button icon="chevronDown" onClick={() => setExpanded(true)}>
                  {t('Show advanced settings')}
                </Button>
              </div>
            </div>
          </Card>
        )}
        <div className="form-actions">{actions}</div>
      </div>
      <aside className="form-layout__aside">
        {errors.length > 0 && (
          <Message tone="warning" title={t('{count} fields need attention', {count: errors.length})}>
            <ul style={{margin: 0, paddingInlineStart: 'var(--spacing-l)'}}>
              {errors.slice(0, 8).map((e) => (
                <li key={e.path + e.message}>
                  <FieldPath path={e.path} />: {t(e.message)}
                </li>
              ))}
            </ul>
          </Message>
        )}
        {original && (
          <Card title={t('Changes')}>
            <ChangeList changes={diff(original, desired)} empty={t('No changes yet')} />
          </Card>
        )}
      </aside>
    </div>
  );
}
