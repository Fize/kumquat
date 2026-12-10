import {useEffect} from 'react';

// Recently opened applications, newest first, kept per browser. The
// workbench lists them first under "my applications": a developer's own
// applications are the ones they open.
const KEY = 'kumquat_recent_applications';
const MAX = 12;

export function recentApplications(): string[] {
  try {
    const value = JSON.parse(localStorage.getItem(KEY) ?? '[]');
    return Array.isArray(value) ? value.filter((v): v is string => typeof v === 'string') : [];
  } catch {
    return [];
  }
}

export function rememberApplication(id: string) {
  try {
    localStorage.setItem(KEY, JSON.stringify([id, ...recentApplications().filter((v) => v !== id)].slice(0, MAX)));
  } catch {
    // Storage may be full or disabled; recents are a convenience.
  }
}

// useRecent records an application once it has loaded.
export function useRecent(app: {id: string} | undefined) {
  const id = app?.id;
  useEffect(() => {
    if (id) rememberApplication(id);
  }, [id]);
}
