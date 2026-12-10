import {useEffect, useState, type FormEvent} from 'react';
import {Link, NavLink, Outlet, useLocation, useNavigate} from 'react-router-dom';
import {DropdownMenu} from 'radix-ui';
import {useI18n, type Language, type MessageKey} from '../i18n';
import {can, type Action} from '../lib/permissions';
import {resourcePath} from '../lib/format';
import {Button, Icon, Input, Select, type IconName} from '../design';
import {useSession} from './session';
import {ActivityTray} from './activity';
import {ScopeSelect} from './scope';

interface NavEntry {
  to: string;
  label: MessageKey;
  icon: IconName;
  resource?: string;
}

const groups: {label?: MessageKey; items: NavEntry[]}[] = [
  {items: [{to: '/', label: 'Workbench', icon: 'home'}]},
  {
    label: 'Delivery',
    items: [
      {to: '/applications', label: 'Applications', icon: 'app', resource: 'application'},
      {to: '/workspaces', label: 'Workspaces', icon: 'workspace', resource: 'workspace'},
    ],
  },
  {
    // The platform is for those who run the clusters. Everyone else follows
    // their own changes on the workbench and in each resource's history; the
    // operation log stays reachable from there.
    label: 'Platform',
    items: [
      {to: '/clusters', label: 'Clusters', icon: 'cluster', resource: 'cluster'},
      {to: '/operations', label: 'Operation log', icon: 'activity', resource: 'cluster'},
    ],
  },
  {
    label: 'Organization',
    items: [
      {to: '/organization/modules', label: 'Modules', icon: 'module', resource: 'module'},
      {to: '/organization/projects', label: 'Projects', icon: 'project', resource: 'project'},
      {to: '/organization/users', label: 'Users', icon: 'users', resource: 'user'},
      {to: '/organization/roles', label: 'Roles and permissions', icon: 'shield', resource: 'role'},
    ],
  },
];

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
        <nav className="nav" aria-label={t('Main navigation')}>
          {groups.map((group, i) => {
            const items = group.items.filter((item) => !item.resource || can(user, item.resource, 'read'));
            if (items.length === 0) return null;
            return (
              <div key={group.label ?? i} className="nav">
                {group.label && <div className="nav__group">{t(group.label)}</div>}
                {items.map((item) => (
                  <NavLink key={item.to} to={item.to} end={item.to === '/'} className="nav__item">
                    <Icon name={item.icon} />
                    {t(item.label)}
                  </NavLink>
                ))}
              </div>
            );
          })}
        </nav>
      </aside>
      <div className="main">
        <header className="topbar">
          <ScopeSelect />
          <IdJump />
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

// IdJump opens any resource by its public ID; the prefix selects the page.
function IdJump() {
  const {t} = useI18n();
  const navigate = useNavigate();
  const [value, setValue] = useState('');
  const [invalid, setInvalid] = useState(false);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const path = resourcePath(value);
    if (!path) {
      setInvalid(true);
      return;
    }
    setValue('');
    setInvalid(false);
    navigate(path);
  };
  return (
    <form className="topbar__search row" role="search" onSubmit={submit}>
      <Input
        aria-label={t('Go to ID')}
        placeholder={t('Go to ID, e.g. application_…')}
        value={value}
        aria-invalid={invalid || undefined}
        onChange={(e) => {
          setValue(e.target.value);
          setInvalid(false);
        }}
      />
    </form>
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
        <Link to="/">{t('Back to the workbench')}</Link>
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
      <span>{t('Nothing lives at this address. Check the link, or start again from the workbench.')}</span>
      <Link to="/">{t('Back to the workbench')}</Link>
    </div>
  );
}
