// Fetch wrapper. In mock mode (VITE_MOCK=1) requests are served by src/mocks,
// which is only ever loaded through a dynamic import guarded by
// import.meta.env so it is tree-shaken out of production bundles.

export const MOCK = import.meta.env.VITE_MOCK === "1";

export class ApiError extends Error {
  status: number;
  code: string;
  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

export type Method = "GET" | "POST" | "PUT" | "DELETE";

type MockHandler = (method: Method, path: string, body: unknown) => Promise<unknown>;
let mockHandler: Promise<MockHandler> | null = null;

export function loadMockHandler(): Promise<MockHandler> {
  if (!mockHandler) {
    mockHandler = import.meta.env.VITE_MOCK === "1"
      ? import("../mocks/server").then((m) => m.handle)
      : Promise.reject(new Error("mock mode disabled"));
  }
  return mockHandler;
}

export async function request<T>(method: Method, path: string, body?: unknown): Promise<T> {
  if (import.meta.env.VITE_MOCK === "1") {
    const handle = await loadMockHandler();
    return (await handle(method, path, body)) as T;
  }
  let res: Response;
  try {
    res = await fetch(path, {
      method,
      credentials: "include",
      headers: body !== undefined ? { "Content-Type": "application/json" } : undefined,
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
  } catch (e) {
    throw new ApiError(0, "NETWORK", e instanceof Error ? e.message : "Network error");
  }
  const text = await res.text();
  let data: unknown = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = null;
    }
  }
  if (!res.ok) {
    const err = (data as { error?: { code?: string; message?: string } } | null)?.error;
    throw new ApiError(res.status, err?.code ?? `HTTP_${res.status}`, err?.message ?? res.statusText ?? "Request failed");
  }
  return data as T;
}

export const api = {
  get: <T>(path: string) => request<T>("GET", path),
  post: <T>(path: string, body: unknown = {}) => request<T>("POST", path, body),
  put: <T>(path: string, body: unknown) => request<T>("PUT", path, body),
};

export function qs(params: Record<string, string | number | undefined | null>): string {
  const u = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== null && v !== "") u.set(k, String(v));
  }
  const s = u.toString();
  return s ? `?${s}` : "";
}
