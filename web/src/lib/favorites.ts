import {useSyncExternalStore} from 'react';

// Applications someone marked as a favorite, kept per browser. The workbench
// lists them first. A favorite is an explicit choice, so the list only
// changes when they change it, unlike the recently opened ones.
const KEY = 'kumquat_favorite_applications';
const listeners = new Set<() => void>();
let cache: {raw: string | null; ids: string[]} = {raw: null, ids: []};

function read(): string[] {
  let raw: string | null = null;
  try {
    raw = localStorage.getItem(KEY);
  } catch {
    return cache.ids;
  }
  if (raw === cache.raw) return cache.ids;
  let ids: string[] = [];
  try {
    const value = JSON.parse(raw ?? '[]');
    if (Array.isArray(value)) ids = value.filter((v): v is string => typeof v === 'string');
  } catch {
    // A damaged value starts the list over.
  }
  cache = {raw, ids};
  return ids;
}

function write(ids: string[]) {
  try {
    localStorage.setItem(KEY, JSON.stringify(ids));
  } catch {
    // Storage may be full or disabled; favorites are a convenience.
  }
  listeners.forEach((notify) => notify());
}

function subscribe(notify: () => void) {
  listeners.add(notify);
  // A change in another tab updates this one too.
  const onStorage = (e: StorageEvent) => e.key === KEY && notify();
  window.addEventListener('storage', onStorage);
  return () => {
    listeners.delete(notify);
    window.removeEventListener('storage', onStorage);
  };
}

export function useFavoriteApplications(): string[] {
  return useSyncExternalStore(subscribe, read);
}

export function setFavorite(id: string, favorite: boolean) {
  const ids = read().filter((v) => v !== id);
  write(favorite ? [...ids, id] : ids);
}
