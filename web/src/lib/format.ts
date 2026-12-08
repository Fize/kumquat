export function formatTime(value: string | null | undefined, locale: string): string {
  if (!value) return '—';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return date.toLocaleString(locale, {dateStyle: 'medium', timeStyle: 'short'});
}

export function relativeTime(value: string | null | undefined, locale: string, now = Date.now()): string {
  if (!value) return '—';
  const time = new Date(value).getTime();
  if (Number.isNaN(time)) return value;
  const seconds = Math.round((time - now) / 1000);
  const rtf = new Intl.RelativeTimeFormat(locale, {numeric: 'auto'});
  const units: [Intl.RelativeTimeFormatUnit, number][] = [
    ['day', 86400],
    ['hour', 3600],
    ['minute', 60],
  ];
  for (const [unit, size] of units) {
    if (Math.abs(seconds) >= size) return rtf.format(Math.round(seconds / size), unit);
  }
  return rtf.format(seconds, 'second');
}

// resourcePath maps a public ID to its console route by prefix.
export function resourcePath(id: string): string | null {
  const prefixes: Record<string, string> = {
    application: '/applications/',
    workspace: '/workspaces/',
    cluster: '/clusters/',
    op: '/operations/',
    module: '/organization/modules?selected=',
    project: '/organization/projects?selected=',
    user: '/organization/users?selected=',
    role: '/organization/roles?selected=',
  };
  const match = /^([a-z]+)_[a-z0-9]+$/.exec(id.trim());
  if (!match || !prefixes[match[1]]) return null;
  return prefixes[match[1]] + encodeURIComponent(id.trim());
}
