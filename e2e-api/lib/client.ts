import { parse as parseSetCookie, type ParsedCookie } from 'set-cookie-parser';

// A fetch-based HTTP client with the one thing plain `fetch` refuses to do:
// keep cookies. The API's whole session contract lives in Set-Cookie, so a
// black-box suite needs a browser-ish jar — including Path scoping, which is
// load-bearing here (the refresh cookie is scoped to /api/v1/auth and MUST
// NOT be sent anywhere else).

export interface ApiResponse {
  status: number;
  headers: Headers;
  /** Parsed body when the response claims JSON, otherwise undefined. */
  json: unknown;
  /** Raw body text — empty for 204s. */
  text: string;
}

interface JarEntry {
  name: string;
  value: string | null;
  path: string;
}

/** RFC 6265 §5.1.4 path-match, simplified to the single-origin case. */
function cookieCovers(cookiePath: string, requestPath: string): boolean {
  if (cookiePath === '/') return true;
  const cookie = cookiePath.endsWith('/') ? cookiePath : `${cookiePath}/`;
  return requestPath === cookiePath || requestPath.startsWith(cookie);
}

export class ApiClient {
  readonly baseUrl: string;
  #jar: JarEntry[] = [];

  constructor(baseUrl: string) {
    this.baseUrl = baseUrl.replace(/\/$/, '');
  }

  get(path: string, init?: RequestInit): Promise<ApiResponse> {
    return this.#request('GET', path, undefined, init);
  }

  post(path: string, body?: unknown, init?: RequestInit): Promise<ApiResponse> {
    return this.#request('POST', path, body, init);
  }

  patch(path: string, body?: unknown, init?: RequestInit): Promise<ApiResponse> {
    return this.#request('PATCH', path, body, init);
  }

  put(path: string, body?: unknown, init?: RequestInit): Promise<ApiResponse> {
    return this.#request('PUT', path, body, init);
  }

  del(path: string, body?: unknown, init?: RequestInit): Promise<ApiResponse> {
    return this.#request('DELETE', path, body, init);
  }

  /** Current value of a jar cookie whose path covers `path`. Test assertions only. */
  peekCookie(name: string, path = '/'): string | undefined {
    const entry = this.#jar.find((e) => e.name === name && cookieCovers(e.path, path));
    return entry?.value ?? undefined; // a cleared (null-valued) cookie reads as absent
  }

  /** Plant a cookie in the jar — replaying a spent token needs one. */
  seedCookie(name: string, value: string, path = '/'): void {
    this.#jar.push({ name, value, path });
  }

  async #request(method: string, path: string, body?: unknown, init?: RequestInit): Promise<ApiResponse> {
    const headers = new Headers(init?.headers);
    if (body !== undefined) headers.set('content-type', 'application/json');
    const requestPath = new URL(path, `${this.baseUrl}/`).pathname;
    const cookieHeader = this.#cookieHeader(requestPath);
    if (cookieHeader) headers.set('cookie', cookieHeader);

    // redirect: 'manual' — the contract includes the raw 3xx, not whatever a
    // followed redirect would hide. The init's own `headers` is NOT passed on:
    // it was already merged with the jar above.
    const rest = { ...(init ?? {}) } as Record<string, unknown>;
    delete rest.headers;
    const response = await fetch(new URL(path, `${this.baseUrl}/`), {
      method,
      headers,
      body: body === undefined ? (rest.body as BodyInit | undefined) : JSON.stringify(body),
      redirect: 'manual',
      ...rest,
    });

    this.#absorbCookies(response.headers, requestPath);

    const text = await response.text();
    const contentType = response.headers.get('content-type') ?? '';
    let json: unknown;
    if (contentType.includes('application/json') && text !== '') {
      json = JSON.parse(text) as unknown;
    }
    return { status: response.status, headers: response.headers, json, text };
  }

  #cookieHeader(requestPath: string): string {
    // Longest path first, per RFC 6265 §5.4 ordering.
    const live = this.#jar
      .filter((e) => e.value !== null && cookieCovers(e.path, requestPath))
      .sort((a, b) => b.path.length - a.path.length);
    return live.map((e) => `${e.name}=${e.value}`).join('; ');
  }

  #absorbCookies(headers: Headers, fromPath: string): void {
    for (const raw of headers.getSetCookie()) {
      const [parsed]: ParsedCookie[] = parseSetCookie(raw);
      if (!parsed) continue;
      // The API always sets its own cookies, never a bare Delete-Cookie from a
      // proxy; default the path like a browser would when none is given.
      const entry: JarEntry = { name: parsed.name, value: parsed.value ?? null, path: parsed.path ?? fromPath };

      const expired = (parsed.maxAge !== undefined && parsed.maxAge <= 0) || (parsed.expires !== undefined && Date.parse(parsed.expires) <= Date.now());
      this.#jar = this.#jar.filter((e) => !(e.name === entry.name && e.path === entry.path));
      if (!expired && parsed.value !== undefined && parsed.value !== '') {
        this.#jar.push(entry);
      }
    }
  }
}

export function createClient(baseUrl: string): ApiClient {
  return new ApiClient(baseUrl);
}

/** Parse a response's Set-Cookie headers into per-cookie records. */
export function setCookies(response: ApiResponse): ParsedCookie[] {
  return response.headers.getSetCookie().flatMap((raw) => parseSetCookie(raw));
}
