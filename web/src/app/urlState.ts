import {useCallback} from 'react';
import {useSearchParams} from 'react-router-dom';

// useUrlState keeps page state in the query string, so a link, a refresh or
// the back button lands on the same tab, filter and selection. Empty values
// are removed from the URL. Updates replace the history entry: filters are
// refinements of one view, not separate pages.
export function useUrlState<K extends string>(names: readonly K[]) {
  const [params, setParams] = useSearchParams();
  const values = Object.fromEntries(names.map((n) => [n, params.get(n) ?? ''])) as Record<K, string>;
  const set = useCallback(
    (patch: Partial<Record<K, string | number | undefined>>) =>
      setParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          for (const [k, v] of Object.entries(patch)) {
            if (v === undefined || v === '' || v === null) next.delete(k);
            else next.set(k, String(v));
          }
          return next;
        },
        {replace: true},
      ),
    [setParams],
  );
  return [values, set] as const;
}

// useTab is the selected tab of a detail page, in ?tab=. An unknown value
// falls back to the first tab. Switching tabs drops the previous tab's
// filters, which would not apply to the new one.
export function useTab(tabs: readonly string[]) {
  const [params, setParams] = useSearchParams();
  const current = params.get('tab');
  const tab = current && tabs.includes(current) ? current : tabs[0];
  const setTab = useCallback(
    (next: string, extra?: Record<string, string>) => setParams(next === tabs[0] && !extra ? {} : {tab: next, ...extra}),
    [setParams, tabs],
  );
  return [tab, setTab] as const;
}
