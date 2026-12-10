// Shared scaffolding for desired-state forms: section layout with anchor
// navigation, validation hints and the changes against the current version.
import type {ReactNode} from 'react';
import {useI18n, type MessageKey} from '../../i18n';
import {Card, Message} from '../../design';
import {diff, type FieldError} from '../../lib/desired';
import {FieldPath} from './fields';
import {ChangeList} from './shared';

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
  original,
  errors,
  actions,
  banner,
}: {
  sections: Section[];
  desired: T;
  original?: T;
  errors: FieldError[];
  actions: ReactNode;
  banner?: ReactNode;
}) {
  const {t} = useI18n();
  const visible = sections.filter((s) => !s.hidden);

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
