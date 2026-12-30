import type { ProblemBody, ProblemPiece } from "./types.js";

export class Problem extends Error {
  constructor(
    public status: number,
    public type: string,
    public title: string,
    public detail?: string,
    public piece?: ProblemPiece,
    public requestId?: string,
    public details?: unknown,
    public ruleIds?: string[],
  ) {
    super(title);
  }
}

// uuidv7: 48-bit unix ms timestamp + random.
export function uuidv7(): string {
  const bytes = new Uint8Array(16);
  crypto.getRandomValues(bytes);
  const ts = Date.now();
  bytes[0] = (ts / 2 ** 40) & 0xff;
  bytes[1] = (ts / 2 ** 32) & 0xff;
  bytes[2] = (ts / 2 ** 24) & 0xff;
  bytes[3] = (ts / 2 ** 16) & 0xff;
  bytes[4] = (ts / 2 ** 8) & 0xff;
  bytes[5] = ts & 0xff;
  bytes[6] = (bytes[6] & 0x0f) | 0x70;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  const hex = [...bytes].map((b) => b.toString(16).padStart(2, "0")).join("");
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

let accessToken: string | null = null;

// Access tokens live in memory only: no localStorage, no cookies, and never
// in a URL. The token rides the Authorization header alone.
export function setAccessToken(token: string | null): void {
  accessToken = token;
}

export type AuthResolver = () => Promise<boolean>;

let onUnauthenticated: AuthResolver = async () => false;

export function setUnauthenticatedHandler(h: AuthResolver): void {
  onUnauthenticated = h;
}

async function parseProblem(res: Response): Promise<Problem> {
  const requestId = res.headers.get("x-request-id") ?? undefined;
  let body: ProblemBody = { type: "upstream", title: `Request failed (${res.status})`, status: res.status };
  try {
    const json = (await res.json()) as ProblemBody;
    if (json && typeof json === "object" && json.type) body = { ...json, status: res.status };
  } catch {
    // non-problem body: keep the generic shape
  }
  const ruleIds = Array.isArray((body as ProblemBody & { ruleIds?: unknown }).ruleIds)
    ? ((body as ProblemBody & { ruleIds: unknown[] }).ruleIds.filter((x) => typeof x === "string") as string[])
    : undefined;
  return new Problem(
    res.status,
    body.type,
    body.title,
    body.detail,
    body.piece,
    requestId ?? body.requestId,
    body.details,
    ruleIds,
  );
}

async function delay(ms: number): Promise<void> {
  return new Promise((r) => setTimeout(r, ms));
}

export interface RequestOptions {
  method?: string;
  body?: unknown;
  // Raw body for text editors (workflow YAML); mutually exclusive with body.
  rawBody?: string;
  rawContentType?: string;
  idempotencyKey?: string;
  signal?: AbortSignal;
  headers?: Record<string, string>;
  // Set on auth-surface calls so a 401 cannot re-enter the handler and await itself.
  noAuthRetry?: boolean;
}

export async function api<T>(path: string, opts: RequestOptions = {}): Promise<T> {
  const method = opts.method ?? "GET";
  const headers: Record<string, string> = {
    "x-weftplane-studio": "1",
    accept: "application/json",
    ...opts.headers,
  };
  if (accessToken) headers.authorization = `Bearer ${accessToken}`;
  if (opts.rawBody !== undefined) {
    headers["content-type"] = opts.rawContentType ?? "application/yaml";
  } else if (opts.body !== undefined) {
    headers["content-type"] = "application/json";
  }
  if (method !== "GET" && method !== "HEAD") headers["idempotency-key"] = opts.idempotencyKey ?? uuidv7();

  const attempt = async (): Promise<Response> =>
    fetch(path, {
      method,
      headers,
      body: opts.rawBody !== undefined ? opts.rawBody : opts.body !== undefined ? JSON.stringify(opts.body) : undefined,
      signal: opts.signal,
    });

  let res = await attempt();

  if (res.status === 429) {
    const ra = Number(res.headers.get("retry-after") ?? "0");
    const waitMs = Number.isFinite(ra) ? ra * 1000 : 1000;
    if (method === "GET") {
      await delay(waitMs);
      res = await attempt();
    }
  }

  if (res.status === 401 && !opts.noAuthRetry && (await onUnauthenticated())) {
    res = await attempt();
  }

  if (!res.ok) throw await parseProblem(res);
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}
