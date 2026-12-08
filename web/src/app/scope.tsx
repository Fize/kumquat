import {createContext, useContext, useMemo, useState, type ReactNode} from 'react';
import {useModules} from '../api/queries';
import type {Module} from '../api/types';
import {descendants, flattenModules} from '../lib/modules';
import {can} from '../lib/permissions';
import {useI18n} from '../i18n';
import {Select} from '../design';
import {useSession} from './session';

interface Scope {
  moduleId: string;
  setModuleId: (id: string) => void;
  modules: Module[];
  // inScope reports whether a resource's module is inside the selected
  // module subtree (always true when no module is selected).
  inScope: (moduleId: string | undefined) => boolean;
}

const Context = createContext<Scope | null>(null);
const STORAGE_KEY = 'kumquat_scope';

// The module scope is a view filter only; authorization stays server-side.
export function ScopeProvider({children}: {children: ReactNode}) {
  const {user} = useSession();
  const modulesQuery = useModules(can(user, 'module', 'read'));
  const modules = useMemo(() => flattenModules(modulesQuery.data ?? []), [modulesQuery.data]);
  const [stored, setStored] = useState(() => sessionStorage.getItem(STORAGE_KEY) ?? '');
  const moduleId = modules.some((m) => m.id === stored) ? stored : '';
  const subtree = useMemo(() => (moduleId ? descendants(moduleId, modules) : null), [moduleId, modules]);

  const value: Scope = {
    moduleId,
    modules,
    setModuleId: (id) => {
      setStored(id);
      sessionStorage.setItem(STORAGE_KEY, id);
    },
    inScope: (id) => !subtree || (!!id && subtree.has(id)),
  };
  return <Context.Provider value={value}>{children}</Context.Provider>;
}

export function useScope(): Scope {
  const value = useContext(Context);
  if (!value) throw new Error('useScope outside ScopeProvider');
  return value;
}

export function ScopeSelect() {
  const {t} = useI18n();
  const {moduleId, setModuleId, modules} = useScope();
  if (modules.length === 0) return null;
  return (
    <div style={{inlineSize: 220}}>
      <Select
        aria-label={t('Module scope')}
        value={moduleId}
        onChange={setModuleId}
        options={[{value: '', label: t('All modules')}, ...modules.map((m) => ({value: m.id, label: m.path || m.name}))]}
      />
    </div>
  );
}
