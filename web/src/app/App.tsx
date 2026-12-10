import {Navigate, Route, Routes} from 'react-router-dom';
import {useI18n} from '../i18n';
import {Button, ErrorMessage, Skeleton} from '../design';
import {useSession} from './session';
import {Login} from './Login';
import {NotFound, RequirePermission, Shell} from './Shell';
import {ScopeProvider} from './scope';
import {WorkbenchPage} from '../features/overview/WorkbenchPage';
import {ApplicationDetailPage, ApplicationListPage} from '../features/applications/ApplicationPages';
import {ApplicationCreatePage, ApplicationEditPage} from '../features/applications/ApplicationForm';
import {WorkspaceDetailPage, WorkspaceListPage} from '../features/workspaces/WorkspacePages';
import {WorkspaceCreatePage, WorkspaceEditPage} from '../features/workspaces/WorkspaceForm';
import {ClusterDetailPage, ClusterListPage} from '../features/clusters/ClusterPages';
import {OperationDetailPage, OperationListPage} from '../features/operations/OperationPages';
import {FleetPodsPage} from '../features/clusters/FleetPodsPage';
import {ModulesPage} from '../features/organization/ModulesPage';
import {ProjectsPage} from '../features/organization/ProjectsPage';
import {UsersPage} from '../features/organization/UsersPage';
import {RolesPage} from '../features/organization/RolesPage';
import {AccountPage} from '../features/account/AccountPage';

export function App() {
  const {t} = useI18n();
  const {user, loading, error, retry, logout} = useSession();

  if (loading) {
    return (
      <main className="login">
        <div className="card login__card">
          <Skeleton />
        </div>
      </main>
    );
  }
  if (!user && error) {
    return (
      <main className="login">
        <div className="card login__card">
          <h1 className="page-header__title">{t('Session check failed')}</h1>
          <ErrorMessage error={error} onRetry={retry} />
          <Button onClick={logout}>{t('Sign out')}</Button>
        </div>
      </main>
    );
  }
  if (!user) return <Login />;

  return (
    <ScopeProvider>
      <Routes>
        <Route element={<Shell />}>
          <Route index element={<WorkbenchPage />} />
          <Route element={<RequirePermission resource="application" />}>
            <Route path="applications" element={<ApplicationListPage />} />
            <Route path="applications/:id" element={<ApplicationDetailPage />} />
          </Route>
          <Route element={<RequirePermission resource="application" action="write" />}>
            <Route path="applications/new" element={<ApplicationCreatePage />} />
            <Route path="applications/:id/edit" element={<ApplicationEditPage />} />
          </Route>
          <Route element={<RequirePermission resource="workspace" />}>
            <Route path="workspaces" element={<WorkspaceListPage />} />
            <Route path="workspaces/:id" element={<WorkspaceDetailPage />} />
          </Route>
          <Route element={<RequirePermission resource="workspace" action="write" />}>
            <Route path="workspaces/new" element={<WorkspaceCreatePage />} />
            <Route path="workspaces/:id/edit" element={<WorkspaceEditPage />} />
          </Route>
          <Route element={<RequirePermission resource="cluster" />}>
            <Route path="clusters" element={<ClusterListPage />} />
            <Route path="clusters/:id" element={<ClusterDetailPage />} />
            <Route path="pods" element={<FleetPodsPage />} />
          </Route>
          <Route path="operations" element={<OperationListPage />} />
          <Route path="operations/:id" element={<OperationDetailPage />} />
          <Route path="organization">
            <Route index element={<Navigate to="modules" replace />} />
            <Route element={<RequirePermission resource="module" />}>
              <Route path="modules" element={<ModulesPage />} />
            </Route>
            <Route element={<RequirePermission resource="project" />}>
              <Route path="projects" element={<ProjectsPage />} />
            </Route>
            <Route element={<RequirePermission resource="user" />}>
              <Route path="users" element={<UsersPage />} />
            </Route>
            <Route element={<RequirePermission resource="role" />}>
              <Route path="roles" element={<RolesPage />} />
            </Route>
          </Route>
          <Route path="account" element={<AccountPage />} />
          <Route path="*" element={<NotFound />} />
        </Route>
      </Routes>
    </ScopeProvider>
  );
}
