import {createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode} from 'react';
import {Link} from 'react-router-dom';
import {Popover} from 'radix-ui';
import {useQueryClient} from '@tanstack/react-query';
import {isTerminal, keys, useOperation, useOperations} from '../api/queries';
import type {Operation} from '../api/types';
import {useI18n} from '../i18n';
import {Button, Icon, StatusBadge, useToast} from '../design';
import {resourcePath} from '../lib/format';

// The activity tray tracks operations submitted in this tab until they
// finish, then notifies and refreshes the affected resource views. Its
// history section reads GET /operations.
const Context = createContext<(op: Operation) => void>(() => undefined);

export function ActivityProvider({children}: {children: ReactNode}) {
  const [tracked, setTracked] = useState<string[]>([]);
  const track = useCallback((op: Operation) => {
    setTracked((ids) => (ids.includes(op.id) ? ids : [op.id, ...ids].slice(0, 20)));
  }, []);
  const untrack = useCallback((id: string) => setTracked((ids) => ids.filter((x) => x !== id)), []);
  return (
    <Context.Provider value={track}>
      {children}
      {tracked.map((id) => (
        <Watcher key={id} id={id} onDone={untrack} />
      ))}
    </Context.Provider>
  );
}

export const useTrack = () => useContext(Context);

const resourceKey = (resourceId: string) => {
  if (resourceId.startsWith('application_')) return keys.applications;
  if (resourceId.startsWith('workspace_')) return keys.workspaces;
  return keys.clusters;
};

function Watcher({id, onDone}: {id: string; onDone: (id: string) => void}) {
  const {t} = useI18n();
  const notify = useToast();
  const client = useQueryClient();
  const op = useOperation(id);
  const reported = useRef(false);
  useEffect(() => {
    if (!op.data || !isTerminal(op.data) || reported.current) return;
    reported.current = true;
    void client.invalidateQueries({queryKey: resourceKey(op.data.resourceId)});
    void client.invalidateQueries({queryKey: keys.operations});
    const ok = op.data.state === 'succeeded';
    notify({
      tone: ok ? 'success' : 'danger',
      title: ok ? t('Operation succeeded') : t('Operation failed'),
      body: (
        <span>
          <Link to={`/operations/${op.data.id}`}>{op.data.id}</Link>
          {op.data.error ? ` — ${op.data.error}` : ''}
        </span>
      ),
    });
    onDone(id);
  }, [op.data, client, notify, t, id, onDone]);
  return null;
}

export function ActivityTray() {
  const {t} = useI18n();
  const recent = useOperations({page: 1, size: 8});
  const active = (recent.data?.list ?? []).filter((op) => !isTerminal(op)).length;
  return (
    <Popover.Root>
      <Popover.Trigger asChild>
        <Button variant="subtle" className="tray-trigger btn--icon" aria-label={t('Activity')}>
          <Icon name="activity" />
          {active > 0 && <span className="tray-trigger__count">{active}</span>}
        </Button>
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content className="popover-content tray" align="end" sideOffset={8}>
          <div className="tray__header">{t('Recent operations')}</div>
          {(recent.data?.list ?? []).map((op) => (
            <div className="tray__item" key={op.id}>
              <StatusBadge kind="operation" value={op.state} />
              <div className="grow stack" style={{gap: 0}}>
                <Link to={`/operations/${op.id}`} className="mono">
                  {op.id}
                </Link>
                <span className="text-small text-secondary">
                  {op.action} · {resourcePath(op.resourceId) ? <Link to={resourcePath(op.resourceId)!}>{op.resourceId}</Link> : op.resourceId}
                </span>
              </div>
            </div>
          ))}
          {recent.data?.list.length === 0 && <div className="tray__item text-secondary">{t('No operations yet')}</div>}
          <div className="tray__footer">
            <Link to="/operations">{t('View all operations')}</Link>
          </div>
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  );
}
