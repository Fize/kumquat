import {useEffect} from 'react';
import {Link, NavLink, Outlet, useLocation, useNavigate} from 'react-router-dom';
import {DropdownMenu} from 'radix-ui';
import {useI18n, type Language, type MessageKey} from '../i18n';
import {can, type Action} from '../lib/permissions';
import {Button, Icon, Select, type IconName} from '../design';
import {useSession} from './session';
import {ActivityTray} from './activity';
import {ScopeSelect} from './scope';
import {GlobalSearch} from './search';
import {useDashboard} from '../features/overview/tasks';
import {accessTabs} from '../features/access/AccessLayout';

interface NavEntry {
  to: string;
  label: MessageKey;
  icon: IconName;
  resource: string;
  // Paths that also belong to this entry: workspaces and applications live
  // inside projects, so their pages keep "Projects" current.
  also?: string[];
}

// The business is entered by project: workspaces and applications belong to
// one and are reached from it. Modules are the view over the whole business.
const business: NavEntry[] = [
  {to: '/projects', label: 'Projects', icon: 'project', resource: 'project', also: ['/workspaces', '/applications']},
  {to: '/modules', label: 'Modules', icon: 'module', resource: 'module'},
];
// Pods sit inside clusters (and inside applications and workspaces), so the
// platform has no separate entry for them.
const platform: NavEntry[] = [
  {to: '/clusters', label: 'Clusters', icon: 'cluster', resource: 'cluster'},
  {to: '/operations', label: 'Operation log', icon: 'activity', resource: 'cluster'},
];

// The sections keep one order for everyone, so an entry is always where it
// was: the business first, then the platform it runs on. A section shows to
// anyone who can read it; access control only to those who manage it.
function useSections() {
  const {user} = useSession();
  const readable = (items: NavEntry[]) => items.filter((item) => can(user, item.resource, 'read'));
  const sections = [
    {label: 'Business' as MessageKey, items: readable(business)},
    {label: 'Platform' as MessageKey, items: readable(platform)},
  ].filter((section) => section.items.length > 0);
  return {sections, access: accessTabs(user).length > 0};
}

const within = (pathname: string, base: string) => pathname === base || pathname.startsWith(`${base}/`);

function NavCount({count}: {count: number}) {
  const {t} = useI18n();
  if (count === 0) return null;
  return (
    <span className="nav__count" aria-label={t('{count} items need you', {count})}>
      {count}
    </span>
  );
}

function SidebarNav() {
  const {t} = useI18n();
  const {pathname} = useLocation();
  const {sections, access} = useSections();
  const {tasks, loading} = useDashboard();

  return (
    <nav className="nav" aria-label={t('Main navigation')}>
      <NavLink to="/" end className="nav__item">
        <Icon name="home" />
        {t('Dashboard')}
        {!loading && <NavCount count={tasks.length} />}
      </NavLink>
      {sections.map((section) => (
        <div key={section.label} className="nav">
          <div className="nav__group">{t(section.label)}</div>
          {section.items.map((item) => {
            const current = [item.to, ...(item.also ?? [])].some((base) => within(pathname, base));
            return (
              <Link key={item.to} to={item.to} className="nav__item" aria-current={current ? 'page' : undefined}>
                <Icon name={item.icon} />
                {t(item.label)}
              </Link>
            );
          })}
        </div>
      ))}
      {access && (
        <div className="nav">
          <div className="nav__divider" />
          <NavLink to="/access" className="nav__item">
            <Icon name="shield" />
            {t('Access control')}
          </NavLink>
        </div>
      )}
    </nav>
  );
}

export function Shell() {
  const {t} = useI18n();
  const {user} = useSession();
  const location = useLocation();
  useEffect(() => {
    window.scrollTo(0, 0);
  }, [location.pathname]);
  const readOnly = !can(user, 'application', 'write') && !can(user, 'workspace', 'write');

  return (
    <div className="shell">
      <a className="skip-link" href="#main-content">
        {t('Skip to content')}
      </a>
      <aside className="sidebar">
        <Link to="/" className="brand">
          <span className="brand__mark" aria-hidden="true">
            K
          </span>
          Kumquat
        </Link>
        <SidebarNav />
      </aside>
      <div className="main">
        <header className="topbar">
          <ScopeSelect />
          <GlobalSearch />
          <div className="grow" />
          <ActivityTray />
          <LanguageSelect />
          <UserMenu />
        </header>
        {readOnly && <div className="banner">{t('Read-only access: you can inspect resources but not change them.')}</div>}
        <main id="main-content" className="content" tabIndex={-1}>
          <Outlet />
        </main>
      </div>
    </div>
  );
}

function LanguageSelect() {
  const {t, language, setLanguage} = useI18n();
  return (
    <div style={{inlineSize: 128}}>
      <Select
        aria-label={t('Language')}
        value={language}
        onChange={(v) => setLanguage(v as Language)}
        options={[
          {value: 'en', label: 'English'},
          {value: 'zh', label: '简体中文'},
        ]}
      />
    </div>
  );
}

function UserMenu() {
  const {t} = useI18n();
  const {user, logout} = useSession();
  const navigate = useNavigate();
  return (
    <DropdownMenu.Root>
      <DropdownMenu.Trigger asChild>
        <Button variant="subtle" icon="user">
          {user?.nickname || user?.username}
        </Button>
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content className="menu-content" align="end" sideOffset={4}>
          <DropdownMenu.Label className="menu-item text-secondary">{user?.role?.name}</DropdownMenu.Label>
          <DropdownMenu.Item className="menu-item" onSelect={() => navigate('/account')}>
            <Icon name="user" />
            {t('Account')}
          </DropdownMenu.Item>
          <DropdownMenu.Separator className="menu-separator" />
          <DropdownMenu.Item className="menu-item" onSelect={logout}>
            <Icon name="logout" />
            {t('Sign out')}
          </DropdownMenu.Item>
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  );
}

// RequirePermission guards a route by the permission table.
export function RequirePermission({resource, action = 'read'}: {resource: string; action?: Action}) {
  const {t} = useI18n();
  const {user} = useSession();
  if (!can(user, resource, action)) {
    return (
      <div className="empty">
        <span className="empty__title">{t('Access denied')}</span>
        <span>{t('Your role does not permit this page.')}</span>
        <Link to="/">{t('Back to the dashboard')}</Link>
      </div>
    );
  }
  return <Outlet />;
}

// NotFound answers an address no page lives at, instead of silently showing
// the overview.
export function NotFound() {
  const {t} = useI18n();
  return (
    <div className="empty">
      <span className="empty__title">{t('Page not found')}</span>
      <span>{t('Nothing lives at this address. Check the link, or start again from the dashboard.')}</span>
      <Link to="/">{t('Back to the dashboard')}</Link>
    </div>
  );
}
