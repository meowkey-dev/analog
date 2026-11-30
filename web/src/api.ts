// Types and fetch wrappers for contracts/openapi.json.
//
// The server may be same-origin (it serves this bundle, and the dev server proxies
// /api to 127.0.0.1:8787) or remote (the Tauri shell, or any browser pointed at
// another host). Both are the same code path: a base URL and an optional per-actor
// bearer token, held in connection.ts.
import { loadConnection, type Connection } from "./connection";

export type ActorKind = "human" | "agent";
export type Kind = "md" | "html" | "svg" | "plain";
export type Motivation = "commenting" | "assessing" | "editing";
export type Side = "top" | "right" | "bottom" | "left";

export interface Node {
  id: string;
  type: "text" | "file" | "link" | "group";
  x: number;
  y: number;
  width: number;
  height: number;
  color?: string;
  text?: string;
  file?: string;
  sp_kind?: Kind;
  sp_title?: string;
  sp_created_by?: string;
  sp_rev?: number;
  sp_superseded_by?: string;
  sp_deleted_at?: string;
  sp_meta?: Record<string, unknown>;
}

export interface Edge {
  id: string;
  fromNode: string;
  fromSide?: Side;
  toNode: string;
  toSide?: Side;
  label?: string;
  color?: string;
  sp_created_by?: string;
}

export interface Canvas {
  nodes: Node[];
  edges: Edge[];
}

export interface Space {
  id: string;
  slug: string;
  title: string;
  revision_mode: "replace" | "branch";
  seq: number;
  created_at: string;
  counts?: { cards: number; links: number; open_annotations: number };
}

export type Selector =
  | null
  | { type: "point"; x: number; y: number }
  | { type: "rect"; x: number; y: number; w: number; h: number };

export interface Annotation {
  id: string;
  card_id: string;
  card_title?: string;
  /** Branch mode only: the card that replaced this one. Absent while it is current. */
  card_superseded_by?: string;
  card_rev: number;
  selector: Selector;
  body: string;
  motivation: Motivation;
  creator: string;
  creator_kind: ActorKind;
  resolved: boolean;
  resolved_reply: string | null;
  stale: boolean;
  created_at: string;
}

export type EventType =
  | "space.created" | "space.deleted"
  | "card.created" | "card.updated" | "card.moved" | "card.deleted"
  | "link.created" | "link.deleted"
  | "annotation.created" | "annotation.resolved"
  | "notification.sent";

export interface AnalogEvent {
  seq: number;
  ts: string;
  type: EventType;
  subject_id: string;
  actor: string;
  actor_kind: ActorKind;
  payload?: Record<string, any>;
}

export interface ActorCursor {
  actor: string;
  seq: number;
}

export interface Notification {
  id: string;
  seq: number;
  to: string[];
  actor: string;
  actor_kind: ActorKind;
  sent_at: string;
}

export interface Mail {
  id: string;
  from: string;
  from_kind: ActorKind;
  to: string;
  card_id: string | null;
  card_title: string | null;
  body: string;
  created_at: string;
  read: boolean;
  read_at: string | null;
}

export interface MailPage {
  mail: Mail[];
  has_more: boolean;
  next_before: string | null;
}

export interface MailNotifyResult {
  notified: string[];
  skipped: string[];
  notification: Notification | null;
}

export interface Participant {
  actor: string;
  actor_kind: ActorKind | null;
}

export interface Health {
  ok: true;
  service: "analog";
  version: string;
  // binary version (`analog-server --version`); absent on servers before it existed.
  release?: string;
  // the oldest contract a client may speak; absent before 0.8.0, meaning no minimum.
  min_client?: string;
  // started with --ui-only: serves this bundle, holds no data.
  ui_only?: boolean;
  auth_required: boolean;
}

export interface UpgradeStatus {
  current: string;
  latest?: string;
  available: boolean;
  supported: boolean;
  reason?: string;
}

export interface Whoami {
  authenticated: boolean;
  actor: string | null;
  actor_kind: ActorKind | null;
}

export interface Media {
  url: string;
  content_type: string;
  bytes: number;
}

let connection: Connection = loadConnection();

/** Who this UI writes as. "human" until a token says otherwise (SPEC §2.2). */
let identity = { actor: "human", actor_kind: "human" as ActorKind };

export function setConnection(next: Connection): void {
  connection = next;
}

export function getConnection(): Connection {
  return connection;
}

export function setIdentity(actor: string, actor_kind: ActorKind): void {
  identity = { actor, actor_kind };
}

export function getIdentity(): { actor: string; actor_kind: ActorKind } {
  return identity;
}

/** actor/actor_kind on every mutation, and they must match the token (0.3.0). */
function ACTOR_PARAMS(): Record<string, string> {
  return { actor: identity.actor, actor_kind: identity.actor_kind };
}

export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    readonly body: any,
  ) {
    super(message);
  }
}

function url(path: string, params: Record<string, unknown> = {}, base = connection.baseUrl): string {
  const query = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value !== undefined && value !== null) query.set(key, String(value));
  }
  const suffix = query.toString();
  return `${base}/api${path}${suffix ? `?${suffix}` : ""}`;
}

/** Absolute URL for a path the server handed us, e.g. a file node's `file`. */
export function resolveUrl(path: string): string {
  const base = connection.baseUrl || (typeof window === "undefined" ? "http://localhost/" : window.location.href);
  try {
    return new URL(path, base).toString();
  } catch {
    return path;
  }
}

/**
 * Bearers are valid only for the server's own media route. A file node can be
 * imported from elsewhere, so external media remains useful as an anonymous
 * fetch, but it must never inherit Analog's credential.
 */
export function isAnalogMediaUrl(path: string): boolean {
  if (typeof window === "undefined" && !connection.baseUrl) return false;
  const base = connection.baseUrl || window.location.href;
  try {
    const target = new URL(path, base);
    const server = new URL(base);
    if (target.origin !== server.origin || target.username || target.password) return false;
    return /^\/api\/spaces\/[^/]+\/media\/[^/]+$/.test(target.pathname);
  } catch {
    return false;
  }
}

function authHeaders(token: string | null = connection.token): Record<string, string> {
  return token ? { authorization: `Bearer ${token}` } : {};
}

async function request<T>(
  method: string,
  path: string,
  params: Record<string, unknown> = {},
  body?: unknown,
  headers: Record<string, string> = {},
  signal?: AbortSignal,
): Promise<T> {
  const response = await fetch(url(path, params), {
    method,
    headers: {
      ...authHeaders(),
      ...(body === undefined ? {} : { "content-type": "application/json" }),
      ...headers,
    },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal,
  });
  if (!response.ok) {
    let payload: any = null;
    try {
      payload = await response.json();
    } catch {
      /* non-JSON error body */
    }
    throw new ApiError(
      response.status,
      payload?.error ?? "error",
      payload?.message ?? response.statusText,
      payload,
    );
  }
  if (response.status === 204) return undefined as T;
  return (await response.json()) as T;
}

export const api = {
  /** Probe any server, with any token, without changing the current connection. */
  probe: async (baseUrl: string, token: string | null): Promise<Health> => {
    const response = await fetch(url("/health", {}, baseUrl), { headers: authHeaders(token) });
    if (!response.ok) throw new ApiError(response.status, "error", response.statusText, null);
    return (await response.json()) as Health;
  },

  probeWhoami: async (baseUrl: string, token: string | null): Promise<Whoami> => {
    const response = await fetch(url("/whoami", {}, baseUrl), { headers: authHeaders(token) });
    if (!response.ok) {
      let payload: any = null;
      try { payload = await response.json(); } catch { /* non-JSON */ }
      throw new ApiError(response.status, payload?.error ?? "error",
        payload?.message ?? response.statusText, payload);
    }
    return (await response.json()) as Whoami;
  },

  health: () => request<Health>("GET", "/health"),

  upgradeStatus: () => request<UpgradeStatus>("GET", "/upgrade"),

  upgrade: () => request<UpgradeStatus>("POST", "/upgrade", {}, {}, { "X-Analog-Upgrade": "1" }),

  whoami: () => request<Whoami>("GET", "/whoami"),

  /** Media cannot be an <img src>: an image request carries no Authorization
   *  header. Fetch it and hand back an object URL the caller must revoke. An
   *  imported external URL is fetched without the Analog bearer. */
  mediaObjectUrl: async (path: string): Promise<string> => {
    const target = resolveUrl(path);
    const response = await fetch(target, {
      credentials: "omit",
      headers: isAnalogMediaUrl(target) ? authHeaders() : {},
    });
    if (!response.ok) throw new ApiError(response.status, "error", response.statusText, null);
    return URL.createObjectURL(await response.blob());
  },

  listSpaces: () => request<Space[]>("GET", "/spaces"),

  createSpace: (slug: string, title: string, revision_mode: "replace" | "branch" = "replace") =>
    request<Space>("POST", "/spaces", ACTOR_PARAMS(), { slug, title, revision_mode }),

  getSpace: (slug: string) => request<Space>("GET", `/spaces/${slug}`),

  getCanvas: (slug: string, includeDeleted = false) =>
    request<Canvas>("GET", `/spaces/${slug}/canvas`, { include_deleted: includeDeleted }),

  createCards: (slug: string, cards: Array<Partial<Node> & { title?: string; content?: string; kind?: Kind }>) =>
    request<Node[]>("POST", `/spaces/${slug}/cards`, ACTOR_PARAMS(), { cards }),

  /** raw JSON Canvas nodes — the only way to create a `file` node (AMENDMENTS.md #7). */
  createNodes: (slug: string, nodes: Array<Partial<Node>>) =>
    request<Node[]>("POST", `/spaces/${slug}/cards`, ACTOR_PARAMS(), { nodes }),

  /**
   * multipart POST /media. the browser must set the multipart boundary, so this
   * does not go through `request` (which would stamp application/json).
   */
  uploadMedia: async (slug: string, file: File, contentType?: string): Promise<Media> => {
    const payload = contentType && contentType !== file.type
      ? new File([file], file.name || "upload", { type: contentType })
      : file;
    const body = new FormData();
    body.append("file", payload, payload.name || "upload");
    const response = await fetch(url(`/spaces/${slug}/media`, ACTOR_PARAMS()), {
      method: "POST",
      headers: authHeaders(),
      body,
    });
    if (!response.ok) {
      let errBody: any = null;
      try {
        errBody = await response.json();
      } catch {
        /* non-JSON error body */
      }
      throw new ApiError(
        response.status,
        errBody?.error ?? "error",
        errBody?.message ?? response.statusText,
        errBody,
      );
    }
    return (await response.json()) as Media;
  },

  updateCard: (slug: string, id: string, patch: Partial<Node>, ifMatch?: number) =>
    request<Node>("PATCH", `/spaces/${slug}/cards/${id}`, ACTOR_PARAMS(), patch,
      ifMatch === undefined ? {} : { "If-Match": String(ifMatch) }),

  deleteCard: (slug: string, id: string) =>
    request<void>("DELETE", `/spaces/${slug}/cards/${id}`, ACTOR_PARAMS()),

  createLink: (
    slug: string,
    fromNode: string,
    toNode: string,
    label?: string,
    sides?: { fromSide?: Side; toSide?: Side },
    color?: string,
  ) =>
    request<Edge[]>("POST", `/spaces/${slug}/links`, ACTOR_PARAMS(), {
      edges: [{ fromNode, toNode, label, ...sides, ...(color ? { color } : {}) }],
    }).then((edges) => edges[0]!),

  deleteLink: (slug: string, id: string) =>
    request<void>("DELETE", `/spaces/${slug}/links/${id}`, ACTOR_PARAMS()),

  listAnnotations: (slug: string, resolved?: boolean) =>
    request<Annotation[]>("GET", `/spaces/${slug}/annotations`, { resolved }),

  createAnnotation: (slug: string, card_id: string, body: string, selector: Selector, motivation: Motivation) =>
    request<Annotation>("POST", `/spaces/${slug}/annotations`, ACTOR_PARAMS(), {
      card_id, body, selector, motivation,
    }),

  resolveAnnotation: (slug: string, id: string, reply?: string, resolved = true) =>
    request<Annotation>("PATCH", `/spaces/${slug}/annotations/${id}`, ACTOR_PARAMS(), { resolved, reply }),

  listCursors: (slug: string, signal?: AbortSignal) =>
    request<ActorCursor[]>("GET", `/spaces/${slug}/cursors`, {}, undefined, {}, signal),

  listParticipants: (slug: string, signal?: AbortSignal) =>
    request<Participant[]>("GET", `/spaces/${slug}/participants`, {}, undefined, {}, signal),

  listMail: (
    slug: string,
    opts: { unread?: boolean; card_id?: string; before?: string; limit?: number } = {},
    signal?: AbortSignal,
  ) =>
    request<MailPage>("GET", `/spaces/${slug}/mail`, {
      actor: identity.actor,
      ...(opts.unread ? { unread: true } : {}),
      ...(opts.card_id ? { card_id: opts.card_id } : {}),
      ...(opts.before ? { before: opts.before } : {}),
      ...(opts.limit ? { limit: opts.limit } : {}),
    }, undefined, {}, signal),

  sendMail: (slug: string, to: string, body: string, card_id?: string | null) =>
    request<Mail>("POST", `/spaces/${slug}/mail`, ACTOR_PARAMS(), {
      to,
      body,
      ...(card_id ? { card_id } : {}),
    }),

  markMailRead: (slug: string, mail_ids: string[]) =>
    request<{ marked: string[] }>("POST", `/spaces/${slug}/mail/read`, ACTOR_PARAMS(), { mail_ids }),

  notifyMail: (slug: string, to: string[]) =>
    request<MailNotifyResult>("POST", `/spaces/${slug}/mail/notify`, ACTOR_PARAMS(), { to }),

  notify: (slug: string, to: string[]) =>
    request<Notification>("POST", `/spaces/${slug}/notify`, ACTOR_PARAMS(), { to }),

  listEvents: (slug: string, since = 0, limit = 500) =>
    request<{ events: AnalogEvent[]; cursor: number }>("GET", `/spaces/${slug}/events`, { since, limit }),

  /** The whole log from `since`: "what changed" and recent order need every event, not a first page. */
  listAllEvents: (slug: string, since = 0) =>
    pageEvents((from) => api.listEvents(slug, from, EVENT_PAGE), since),
};

/** The server's largest page (openapi `limit` maximum). */
export const EVENT_PAGE = 1000;

/**
 * Follow the cursor until a short page. The stream picks up from the space's
 * seq, so anything written while paging arrives twice at worst, never not at all.
 */
export async function pageEvents(
  fetchPage: (since: number) => Promise<{ events: AnalogEvent[]; cursor: number }>,
  since = 0,
): Promise<AnalogEvent[]> {
  const all: AnalogEvent[] = [];
  let cursor = since;
  for (;;) {
    const page = await fetchPage(cursor);
    all.push(...page.events);
    // A cursor that does not advance would loop forever; stop instead.
    if (page.events.length < EVENT_PAGE || page.cursor <= cursor) return all;
    cursor = page.cursor;
  }
}

/**
 * Subscribe to the event stream, falling back to 2s polling if it drops (SPEC §5).
 * Returns an unsubscribe function.
 */
export function subscribe(
  slug: string,
  since: number,
  onEvent: (event: AnalogEvent) => void,
  onStatus?: (status: "live" | "polling") => void,
): () => void {
  let cursor = since;
  let closed = false;
  let controller: AbortController | null = null;
  let pollTimer: number | undefined;

  const deliver = (event: AnalogEvent) => {
    cursor = Math.max(cursor, event.seq);
    onEvent(event);
  };

  const poll = async () => {
    if (closed) return;
    try {
      const page = await api.listEvents(slug, cursor);
      page.events.forEach(deliver);
    } catch {
      /* keep polling: the server may be restarting */
    }
    if (!closed) pollTimer = window.setTimeout(poll, 2000);
  };

  const startPolling = () => {
    if (closed || pollTimer !== undefined) return;
    onStatus?.("polling");
    pollTimer = window.setTimeout(poll, 2000);
  };

  const stopPolling = () => {
    if (pollTimer !== undefined) {
      window.clearTimeout(pollTimer);
      pollTimer = undefined;
    }
  };

  /**
   * EventSource cannot set an Authorization header, and a token in the query
   * string would leak into logs and referrers. So the stream is read off fetch,
   * and SSE framing is parsed here — about fifteen lines, and it also gives us
   * honest control over reconnection.
   */
  const connect = async () => {
    while (!closed) {
      controller = new AbortController();
      try {
        const response = await fetch(url(`/spaces/${slug}/events/stream`), {
          headers: {
            accept: "text/event-stream",
            "Last-Event-ID": String(cursor),
            ...authHeaders(),
          },
          signal: controller.signal,
        });
        if (!response.ok || !response.body) throw new Error(`stream ${response.status}`);

        onStatus?.("live");
        stopPolling();

        const reader = response.body.getReader();
        const decoder = new TextDecoder();
        let buffer = "";
        for (;;) {
          const { done, value } = await reader.read();
          if (done) break;
          buffer += decoder.decode(value, { stream: true });
          let split: number;
          while ((split = buffer.indexOf("\n\n")) >= 0) {
            const frame = buffer.slice(0, split);
            buffer = buffer.slice(split + 2);
            const data = frame
              .split("\n")
              .filter((line) => line.startsWith("data:"))
              .map((line) => line.slice(5).trim())
              .join("\n");
            if (!data) continue;              // a comment frame, i.e. a keepalive
            try {
              deliver(JSON.parse(data) as AnalogEvent);
            } catch {
              /* a partial or malformed frame is not worth dropping the stream for */
            }
          }
        }
      } catch {
        /* fall through to the backoff below */
      }
      if (closed) return;
      startPolling();                          // cover the gap while we reconnect
      await new Promise((resolve) => window.setTimeout(resolve, 2000));
    }
  };

  void connect();

  return () => {
    closed = true;
    controller?.abort();
    stopPolling();
  };
}
