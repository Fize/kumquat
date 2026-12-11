import {Outlet, useLocation} from 'react-router-dom';
import {useI18n} from '../../i18n';
import {RouteTabs} from '../../app/RouteTabs';

// ClustersLayout puts the fleet's pods beside the clusters. Pods belong to an
// application, a workspace or a cluster and are usually reached from there;
// the fleet-wide list is for incidents that cross clusters.
export function ClustersLayout() {
  const {t} = useI18n();
  const {pathname} = useLocation();
  const pods = pathname === '/clusters/pods';
  return (
    <>
      <RouteTabs
        label={t('Clusters')}
        items={[
          {to: '/clusters', label: t('Clusters'), active: !pods},
          {to: '/clusters/pods', label: t('All pods'), active: pods},
        ]}
      />
      <Outlet />
    </>
  );
}
