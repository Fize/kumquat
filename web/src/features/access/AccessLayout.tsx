import {Navigate, Outlet, useLocation} from 'react-router-dom';
import {RouteTabs} from '../../app/RouteTabs';
import {useI18n, type MessageKey} from '../../i18n';
import {can} from '../../lib/permissions';
import {useSession} from '../../app/session';

// Access control is who may do what: accounts and roles. Modules and
// projects are not here; they are the business structure applications
// belong to and sit beside them in the navigation.
export const accessPages: {path: string; label: MessageKey; resource: string}[] = [
  {path: 'users', label: 'Users', resource: 'user'},
  {path: 'roles', label: 'Roles and permissions', resource: 'role'},
];

// accessTabs are the pages someone manages; pages they can only read stay
// reachable by link but do not take a tab.
export function accessTabs(user: Parameters<typeof can>[0]) {
  return accessPages.filter((p) => can(user, p.resource, 'write'));
}

// AccessLayout is one entry for the low-frequency access pages: a tab per
// page the user manages, plus the page they are on.
export function AccessLayout() {
  const {t} = useI18n();
  const {user} = useSession();
  const {pathname} = useLocation();
  const current = accessPages.find((p) => pathname.startsWith(`/access/${p.path}`));
  const managed = accessTabs(user);
  const tabs = accessPages.filter((p) => managed.includes(p) || p === current);

  if (!current) {
    const first = managed[0] ?? accessPages.find((p) => can(user, p.resource, 'read'));
    return <Navigate to={first ? first.path : '/'} replace />;
  }
  return (
    <>
      <RouteTabs label={t('Access control')} items={tabs.map((p) => ({to: `/access/${p.path}`, label: t(p.label), active: p === current}))} />
      <Outlet />
    </>
  );
}
