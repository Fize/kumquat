import {useState, type FormEvent} from 'react';
import {useI18n} from '../i18n';
import {Button, ErrorMessage, Field, Input, Message} from '../design';
import {useSession} from './session';

export function Login() {
  const {t} = useI18n();
  const {login, expired} = useSession();
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      await login(username, password);
    } catch (err) {
      setError(err);
      setPassword('');
    } finally {
      setBusy(false);
    }
  };

  return (
    <main className="login">
      <form className="card login__card" onSubmit={submit}>
        <div className="brand">
          <span className="brand__mark" aria-hidden="true">
            K
          </span>
          Kumquat
        </div>
        <div className="stack stack--s">
          <h1 className="page-header__title">{t('Sign in')}</h1>
          <p className="text-secondary">{t('Multi-cluster application delivery console')}</p>
        </div>
        {expired && <Message tone="warning">{t('Your session expired. Sign in again.')}</Message>}
        <Field label={t('Username')} required>
          <Input autoComplete="username" value={username} onChange={(e) => setUsername(e.target.value)} required />
        </Field>
        <Field label={t('Password')} required>
          <Input
            type="password"
            autoComplete="current-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            required
          />
        </Field>
        <ErrorMessage error={error} />
        <Button type="submit" variant="primary" size="large" block disabled={busy}>
          {busy ? t('Signing in…') : t('Sign in')}
        </Button>
      </form>
    </main>
  );
}
