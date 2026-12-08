import {useState, type FormEvent} from 'react';
import {Link} from 'react-router-dom';
import {endpoints} from '../../api/endpoints';
import {useSave} from '../../api/queries';
import {useI18n} from '../../i18n';
import {formatTime} from '../../lib/format';
import {Button, Card, CopyId, ErrorMessage, Field, Input, Message, PageHeader} from '../../design';
import {useSession} from '../../app/session';
import {PermissionMatrix} from '../organization/RolesPage';

export function AccountPage() {
  const {t, locale} = useI18n();
  const {user} = useSession();
  if (!user) return null;
  return (
    <>
      <PageHeader title={t('Account')} />
      <div className="grid-2">
        <div className="stack">
          <Card title={t('Profile')}>
            <dl className="meta">
              <dt>{t('ID')}</dt>
              <dd>
                <CopyId value={user.id} />
              </dd>
              <dt>{t('Username')}</dt>
              <dd>{user.username}</dd>
              <dt>{t('Display name')}</dt>
              <dd>{user.nickname || '—'}</dd>
              <dt>{t('Email')}</dt>
              <dd>{user.email}</dd>
              <dt>{t('Role')}</dt>
              <dd>{user.role?.name ?? '—'}</dd>
              <dt>{t('Module')}</dt>
              <dd>{user.module ? <Link to={`/organization/modules?selected=${user.module.id}`}>{user.module.path || user.module.name}</Link> : t('No module')}</dd>
              <dt>{t('Created')}</dt>
              <dd>{formatTime(user.createdAt, locale)}</dd>
            </dl>
          </Card>
          <Card title={t('Your permissions')} flush>
            <PermissionMatrix permissions={user.permissions ?? []} />
          </Card>
        </div>
        <ChangePassword />
      </div>
    </>
  );
}

function ChangePassword() {
  const {t} = useI18n();
  const [current, setCurrent] = useState('');
  const [next, setNext] = useState('');
  const [confirm, setConfirm] = useState('');
  const [done, setDone] = useState(false);
  const save = useSave(() => endpoints.changePassword(current, next), [], () => {
    setCurrent('');
    setNext('');
    setConfirm('');
    setDone(true);
  });
  const tooShort = next.length > 0 && (next.length < 6 || next.length > 32);
  const mismatch = confirm.length > 0 && confirm !== next;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    setDone(false);
    if (!current || !next || tooShort || mismatch || confirm !== next) return;
    save.mutate(undefined);
  };
  return (
    <Card title={t('Change password')}>
      <form className="stack" onSubmit={submit}>
        <Field label={t('Current password')} required>
          <Input type="password" autoComplete="current-password" value={current} onChange={(e) => setCurrent(e.target.value)} />
        </Field>
        <Field label={t('New password')} required hint={t('6–32 characters.')} error={tooShort ? t('6–32 characters.') : undefined}>
          <Input type="password" autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)} />
        </Field>
        <Field label={t('Confirm new password')} required error={mismatch ? t('Passwords do not match.') : undefined}>
          <Input type="password" autoComplete="new-password" value={confirm} onChange={(e) => setConfirm(e.target.value)} />
        </Field>
        <ErrorMessage error={save.error} />
        {done && <Message tone="success">{t('Password changed.')}</Message>}
        <div className="row row--end">
          <Button type="submit" variant="primary" disabled={save.isPending}>
            {save.isPending ? t('Saving…') : t('Change password')}
          </Button>
        </div>
      </form>
    </Card>
  );
}
