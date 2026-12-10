import {useEffect, useRef, useState, type KeyboardEvent} from 'react';
import {useNavigate} from 'react-router-dom';
import {useApplications, useClusters, useWorkspaces} from '../api/queries';
import type {Resource} from '../api/types';
import {useI18n, type MessageKey} from '../i18n';
import {can} from '../lib/permissions';
import {resourcePath} from '../lib/format';
import {Icon, Input, PhaseBadge, type IconName} from '../design';
import {useSession} from './session';

const kinds: Record<Resource['kind'], {label: MessageKey; icon: IconName; path: string}> = {
  application: {label: 'Application', icon: 'app', path: '/applications/'},
  workspace: {label: 'Workspace', icon: 'workspace', path: '/workspaces/'},
  cluster: {label: 'Cluster', icon: 'cluster', path: '/clusters/'},
};

const LIMIT = 8;

// GlobalSearch finds applications, workspaces and clusters by name or ID, so
// someone who knows what they look for goes there directly. ⌘K or Ctrl+K
// focuses it; any public ID, including operations and users, opens too.
export function GlobalSearch() {
  const {t} = useI18n();
  const {user} = useSession();
  const navigate = useNavigate();
  const input = useRef<HTMLInputElement>(null);
  const [query, setQuery] = useState('');
  const [open, setOpen] = useState(false);
  const [active, setActive] = useState(0);
  // The lists load only once someone searches.
  const wanted = open && query.trim() !== '';
  const apps = useApplications(wanted && can(user, 'application', 'read'));
  const spaces = useWorkspaces(wanted && can(user, 'workspace', 'read'));
  const clusters = useClusters(wanted && can(user, 'cluster', 'read'));

  useEffect(() => {
    const onKey = (e: globalThis.KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        input.current?.focus();
        input.current?.select();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  const q = query.trim().toLowerCase();
  const all: Resource[] = [...(apps.data ?? []), ...(spaces.data ?? []), ...(clusters.data ?? [])];
  // Names that start with the query first, then names containing it, then IDs.
  const score = (r: Resource) => (r.name.toLowerCase().startsWith(q) ? 0 : r.name.toLowerCase().includes(q) ? 1 : r.id.includes(q) ? 2 : -1);
  const results = q
    ? all
        .map((r) => ({r, s: score(r)}))
        .filter((x) => x.s >= 0)
        .sort((a, b) => a.s - b.s || a.r.name.localeCompare(b.r.name))
        .slice(0, LIMIT)
        .map((x) => x.r)
    : [];
  const idPath = resourcePath(query);
  const loading = wanted && (apps.isFetching || spaces.isFetching || clusters.isFetching) && results.length === 0;

  const go = (path: string) => {
    setQuery('');
    setOpen(false);
    input.current?.blur();
    navigate(path);
  };
  const choose = (i: number) => {
    const r = results[i];
    if (r) go(kinds[r.kind].path + r.id);
    else if (idPath) go(idPath);
  };
  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      setActive((i) => Math.min(i + 1, Math.max(results.length - 1, 0)));
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      setActive((i) => Math.max(i - 1, 0));
    } else if (e.key === 'Enter') {
      e.preventDefault();
      choose(active);
    } else if (e.key === 'Escape') {
      setOpen(false);
      input.current?.blur();
    }
  };

  const listId = 'global-search-results';
  const showList = open && q !== '';
  return (
    <div className="search topbar__search" role="search">
      <Input
        ref={input}
        role="combobox"
        aria-label={t('Search')}
        aria-expanded={showList}
        aria-controls={listId}
        aria-activedescendant={showList && results[active] ? `search-${results[active].id}` : undefined}
        placeholder={t('Search applications, workspaces, clusters… (⌘K)')}
        value={query}
        onChange={(e) => {
          setQuery(e.target.value);
          setActive(0);
          setOpen(true);
        }}
        onFocus={() => setOpen(true)}
        // Leave time for a click on a result to land.
        onBlur={() => setTimeout(() => setOpen(false), 150)}
        onKeyDown={onKeyDown}
      />
      {showList && (
        <ul id={listId} className="search__results" role="listbox" aria-label={t('Search results')}>
          {results.map((r, i) => (
            <li
              key={r.id}
              id={`search-${r.id}`}
              role="option"
              aria-selected={i === active}
              className="search__result"
              onMouseEnter={() => setActive(i)}
              onMouseDown={(e) => {
                e.preventDefault();
                choose(i);
              }}
            >
              <Icon name={kinds[r.kind].icon} />
              <span className="search__name">{r.name}</span>
              <span className="text-secondary text-small">{t(kinds[r.kind].label)}</span>
              <PhaseBadge status={r.status} />
            </li>
          ))}
          {results.length === 0 && idPath && (
            <li role="option" aria-selected className="search__result" onMouseDown={(e) => (e.preventDefault(), go(idPath))}>
              <Icon name="link" />
              <span className="search__name mono">{query.trim()}</span>
              <span className="text-secondary text-small">{t('Open by ID')}</span>
            </li>
          )}
          {results.length === 0 && !idPath && (
            <li className="search__empty" role="presentation">
              {loading ? t('Loading…') : t('Nothing matches “{query}”.', {query: query.trim()})}
            </li>
          )}
        </ul>
      )}
    </div>
  );
}
