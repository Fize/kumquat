import {useI18n} from '../../i18n';
import {PageHeader} from '../../design';
import {PodsPanel} from '../resources/pods';

// FleetPodsPage answers what runs where across every cluster: which pods a
// node or a namespace holds, and which of them are failing.
export function FleetPodsPage() {
  const {t} = useI18n();
  return (
    <>
      <PageHeader title={t('All pods')} description={t('Pods across every cluster. Filter by node to see what a node runs, or by namespace.')} />
      <PodsPanel scope="fleet" />
    </>
  );
}
