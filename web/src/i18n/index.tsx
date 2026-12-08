import {createContext, useContext, useEffect, useState, type ReactNode} from 'react';
import {zh, type MessageKey} from './messages';

export type Language = 'en' | 'zh';
export type {MessageKey};
export type Translate = (key: MessageKey, vars?: Record<string, string | number>) => string;

const STORAGE_KEY = 'kumquat_language';

export function resolveLanguage(saved: string | null, preferred: readonly string[]): Language {
  if (saved === 'en' || saved === 'zh') return saved;
  for (const locale of preferred) {
    const base = locale.trim().toLowerCase().split('-')[0];
    if (base === 'en' || base === 'zh') return base;
  }
  return 'en';
}

// English keys double as the English copy; zh holds every translation.
export function translate(language: Language, key: MessageKey, vars?: Record<string, string | number>): string {
  const text: string = language === 'zh' ? zh[key] : key;
  if (!vars) return text;
  return text.replace(/\{(\w+)\}/g, (match, name) => (name in vars ? String(vars[name]) : match));
}

interface I18n {
  language: Language;
  locale: string;
  setLanguage: (language: Language) => void;
  t: Translate;
}

const Context = createContext<I18n | null>(null);

function readSaved(): string | null {
  try {
    return localStorage.getItem(STORAGE_KEY);
  } catch {
    return null;
  }
}

export function I18nProvider({children}: {children: ReactNode}) {
  const [language, setState] = useState<Language>(() =>
    resolveLanguage(readSaved(), [...(navigator.languages ?? []), navigator.language]),
  );
  useEffect(() => {
    document.documentElement.lang = language === 'zh' ? 'zh-CN' : 'en';
  }, [language]);
  const setLanguage = (next: Language) => {
    setState(next);
    try {
      localStorage.setItem(STORAGE_KEY, next);
    } catch {
      // The choice still applies for this session.
    }
  };
  const value: I18n = {
    language,
    locale: language === 'zh' ? 'zh-CN' : 'en',
    setLanguage,
    t: (key, vars) => translate(language, key, vars),
  };
  return <Context.Provider value={value}>{children}</Context.Provider>;
}

export function useI18n(): I18n {
  const value = useContext(Context);
  if (!value) throw new Error('useI18n outside I18nProvider');
  return value;
}
