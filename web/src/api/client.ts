import axios, {AxiosError, type AxiosRequestConfig} from 'axios';

export const API_BASE = (import.meta.env.VITE_API_BASE_URL || '').replace(/\/$/, '');
export const TOKEN_KEY = 'kumquat_token';
export const UNAUTHORIZED_EVENT = 'kumquat:unauthorized';

interface Envelope<T> {
  code: number;
  message: string;
  data: T;
}

// RequestError carries the HTTP status and whether the outcome is unknown
// (network failure or gateway timeout): an uncertain write may have been
// applied, so the UI offers "retry with the same idempotency key".
export class RequestError extends Error {
  constructor(
    message: string,
    public status?: number,
    public uncertain = false,
  ) {
    super(message);
  }
}

export function isUncertain(error: {response?: {status?: number}; code?: string}): boolean {
  if (!error.response) return error.code !== 'ERR_CANCELED';
  return [502, 503, 504].includes(error.response.status ?? 0);
}

const http = axios.create({
  baseURL: API_BASE + '/api/v1',
  timeout: 20000,
  headers: {'Content-Type': 'application/json'},
});

http.interceptors.request.use((config) => {
  const token = localStorage.getItem(TOKEN_KEY);
  if (token) config.headers.Authorization = `Bearer ${token}`;
  return config;
});

http.interceptors.response.use(
  (response) => {
    if (response.data?.code !== 0) {
      throw new RequestError(response.data?.message || 'Request failed', response.status);
    }
    return response;
  },
  (error: AxiosError<Envelope<unknown>>) => {
    if (error.response?.status === 401) {
      localStorage.removeItem(TOKEN_KEY);
      window.dispatchEvent(new Event(UNAUTHORIZED_EVENT));
    }
    throw new RequestError(
      error.response?.data?.message || error.message || 'Request failed',
      error.response?.status,
      isUncertain(error),
    );
  },
);

export async function request<T>(config: AxiosRequestConfig): Promise<T> {
  const response = await http.request<Envelope<T>>(config);
  return response.data.data;
}

export function newIdempotencyKey(): string {
  if (typeof crypto.randomUUID === 'function') return crypto.randomUUID();
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('');
}
