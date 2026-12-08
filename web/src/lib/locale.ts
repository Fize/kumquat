import type {Language} from './messages';

export function resolveLanguage(saved: string | null, preferred: readonly string[], primary?: string): Language {
  if (saved === 'en' || saved === 'zh') return saved;
  for (const locale of [...preferred, ...(primary ? [primary] : [])]) {
    const base = locale.trim().toLowerCase().split('-')[0];
    if (base === 'en' || base === 'zh') return base;
  }
  return 'en';
}
