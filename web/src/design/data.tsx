import {useMemo, useState, type ReactNode} from 'react';
import {Tabs as RTabs} from 'radix-ui';
import type {UseQueryResult} from '@tanstack/react-query';
import {useI18n} from '../i18n';
import {Icon} from './Icon';
import {Button, ErrorMessage} from './primitives';

/* Table ------------------------------------------------------------------- */

export interface Column<T> {
  key: string;
  header: ReactNode;
  render: (row: T) => ReactNode;
  // sortValue enables client-side sorting on this column.
  sortValue?: (row: T) => string | number;
  className?: string;
}

export function DataTable<T>({
  columns,
  rows,
  rowKey,
  empty,
  selectedKey,
  onRowClick,
  caption,
}: {
  columns: Column<T>[];
  rows: T[];
  rowKey: (row: T) => string;
  empty?: ReactNode;
  selectedKey?: string;
  onRowClick?: (row: T) => void;
  caption: string;
}) {
  const {t} = useI18n();
  const [sort, setSort] = useState<{key: string; dir: 1 | -1} | null>(null);
  const sorted = useMemo(() => {
    const column = columns.find((c) => c.key === sort?.key);
    if (!column?.sortValue || !sort) return rows;
    const value = column.sortValue;
    return [...rows].sort((a, b) => {
      const x = value(a);
      const y = value(b);
      return (x < y ? -1 : x > y ? 1 : 0) * sort.dir;
    });
  }, [rows, columns, sort]);

  if (rows.length === 0) return <>{empty ?? <Empty title={t('No results')} />}</>;

  const toggle = (key: string) =>
    setSort((s) => (s?.key === key ? (s.dir === 1 ? {key, dir: -1} : null) : {key, dir: 1}));

  return (
    <div className="table-wrap">
      <table className="table">
        <caption className="visually-hidden">{caption}</caption>
        <thead>
          <tr>
            {columns.map((c) => (
              <th
                key={c.key}
                className={c.className}
                aria-sort={sort?.key === c.key ? (sort.dir === 1 ? 'ascending' : 'descending') : undefined}
              >
                {c.sortValue ? (
                  <button type="button" className="table__sort" onClick={() => toggle(c.key)}>
                    {c.header}
                    {sort?.key === c.key && <Icon name={sort.dir === 1 ? 'chevronDown' : 'chevronRight'} />}
                  </button>
                ) : (
                  c.header
                )}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {sorted.map((row) => {
            const key = rowKey(row);
            return (
              <tr
                key={key}
                data-selected={selectedKey === key || undefined}
                onClick={onRowClick ? () => onRowClick(row) : undefined}
                style={onRowClick ? {cursor: 'pointer'} : undefined}
              >
                {columns.map((c) => (
                  <td key={c.key} className={c.className}>
                    {c.render(row)}
                  </td>
                ))}
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

export function Pagination({
  page,
  size,
  total,
  onPage,
}: {
  page: number;
  size: number;
  total: number;
  onPage: (page: number) => void;
}) {
  const {t} = useI18n();
  const pages = Math.max(1, Math.ceil(total / size));
  return (
    <nav className="pagination" aria-label={t('Pagination')}>
      <span className="text-secondary">{t('{total} items · page {page} of {pages}', {total, page, pages})}</span>
      <div className="row">
        <Button icon="chevronLeft" disabled={page <= 1} onClick={() => onPage(page - 1)}>
          {t('Previous')}
        </Button>
        <Button disabled={page >= pages} onClick={() => onPage(page + 1)}>
          {t('Next')}
          <Icon name="chevronRight" />
        </Button>
      </div>
    </nav>
  );
}

/* Tabs -------------------------------------------------------------------- */

export interface TabItem {
  value: string;
  label: ReactNode;
  content: ReactNode;
}

export function Tabs({items, value, onChange, label}: {items: TabItem[]; value?: string; onChange?: (v: string) => void; label: string}) {
  return (
    <RTabs.Root value={value} defaultValue={value ? undefined : items[0]?.value} onValueChange={onChange}>
      <RTabs.List className="tabs__list" aria-label={label}>
        {items.map((item) => (
          <RTabs.Trigger key={item.value} value={item.value} className="tabs__trigger">
            {item.label}
          </RTabs.Trigger>
        ))}
      </RTabs.List>
      {items.map((item) => (
        <RTabs.Content key={item.value} value={item.value}>
          {item.content}
        </RTabs.Content>
      ))}
    </RTabs.Root>
  );
}

/* States ------------------------------------------------------------------ */

export function Empty({title, children}: {title: ReactNode; children?: ReactNode}) {
  return (
    <div className="empty">
      <span className="empty__title">{title}</span>
      {children}
    </div>
  );
}

export function Skeleton({lines = 3}: {lines?: number}) {
  const {t} = useI18n();
  return (
    <div className="stack stack--s" role="status" aria-label={t('Loading…')}>
      {Array.from({length: lines}, (_, i) => (
        <span key={i} className="skeleton" style={{inlineSize: `${90 - i * 15}%`}} />
      ))}
    </div>
  );
}

// QueryState renders loading and error states for a query and its data
// otherwise. Background refetch errors keep the last data visible.
export function QueryState<T>({
  query,
  children,
  lines,
}: {
  query: UseQueryResult<T>;
  children: (data: T) => ReactNode;
  lines?: number;
}) {
  if (query.isPending) return <Skeleton lines={lines} />;
  if (query.isError && query.data === undefined) {
    return <ErrorMessage error={query.error} onRetry={() => void query.refetch()} />;
  }
  return <>{children(query.data as T)}</>;
}
