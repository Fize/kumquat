import {createContext, useCallback, useContext, useEffect, useState, type ReactNode} from 'react';
import {useQueryClient} from '@tanstack/react-query';
import {endpoints} from '../api/endpoints';
import {TOKEN_KEY, UNAUTHORIZED_EVENT} from '../api/client';
import {keys, useMe} from '../api/queries';
import type {User} from '../api/types';

interface Session {
  user: User | null;
  loading: boolean;
  error: unknown;
  expired: boolean;
  login: (username: string, password: string) => Promise<void>;
  logout: () => void;
  retry: () => void;
}

const Context = createContext<Session | null>(null);

// The session is the current user from /auth/me. Its permission table
// drives every navigation entry and action in the console.
export function SessionProvider({children}: {children: ReactNode}) {
  const client = useQueryClient();
  const [token, setToken] = useState(() => localStorage.getItem(TOKEN_KEY));
  const [expired, setExpired] = useState(false);
  const me = useMe(!!token);

  const logout = useCallback(() => {
    localStorage.removeItem(TOKEN_KEY);
    setToken(null);
    client.clear();
  }, [client]);

  useEffect(() => {
    const onUnauthorized = () => {
      if (localStorage.getItem(TOKEN_KEY) === null && token) setExpired(true);
      logout();
    };
    window.addEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
    return () => window.removeEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
  }, [logout, token]);

  const login = async (username: string, password: string) => {
    const result = await endpoints.login(username, password);
    localStorage.setItem(TOKEN_KEY, result.token);
    client.setQueryData(keys.me, result.user);
    setExpired(false);
    setToken(result.token);
  };

  const value: Session = {
    user: token ? (me.data ?? null) : null,
    loading: !!token && me.isPending,
    error: token ? me.error : null,
    expired,
    login,
    logout,
    retry: () => void me.refetch(),
  };
  return <Context.Provider value={value}>{children}</Context.Provider>;
}

export function useSession(): Session {
  const value = useContext(Context);
  if (!value) throw new Error('useSession outside SessionProvider');
  return value;
}
