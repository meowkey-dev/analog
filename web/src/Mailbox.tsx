import { useMemo, useState } from "react";
import type { Mail, Node, Participant } from "./api";

function relative(ts: string): string {
  const seconds = (Date.now() - Date.parse(ts)) / 1000;
  if (seconds < 60) return "just now";
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m ago`;
  if (seconds < 86_400) return `${Math.floor(seconds / 3600)}h ago`;
  return new Date(ts).toLocaleDateString();
}

const CUSTOM_TARGET = "__custom__";

export function Mailbox(props: {
  mail: Mail[];
  hasMore?: boolean;
  loadingOlder?: boolean;
  participants: Participant[];
  nodes: Node[];
  viewer: string;
  readOnly?: boolean;
  sending: boolean;
  notifying: boolean;
  onSend: (to: string, body: string, cardId: string | null) => Promise<boolean>;
  onMarkRead: (ids: string[]) => Promise<void>;
  onNotify: (to: string[]) => Promise<void>;
  onLoadOlder?: () => Promise<void>;
  onFocusCard: (cardId: string) => void;
  onClose?: () => void;
}) {
  const [filter, setFilter] = useState<"all" | "unread">("all");
  const [toChoice, setToChoice] = useState<string>("*");
  const [customTo, setCustomTo] = useState("");
  const [cardId, setCardId] = useState<string>("");
  const [body, setBody] = useState("");
  const [notifyChoice, setNotifyChoice] = useState<string>("*");
  const [customNotify, setCustomNotify] = useState("");

  const others = useMemo(() => {
    const names = new Set<string>();
    for (const p of props.participants) {
      if (p.actor !== props.viewer) names.add(p.actor);
    }
    for (const m of props.mail) {
      if (m.from !== props.viewer) names.add(m.from);
      if (m.to !== "*" && m.to !== props.viewer) names.add(m.to);
    }
    return [...names].sort((a, b) => a.localeCompare(b));
  }, [props.participants, props.mail, props.viewer]);

  const cardTitles = useMemo(() => {
    const map = new Map<string, string>();
    for (const n of props.nodes) map.set(n.id, n.sp_title || n.id);
    return map;
  }, [props.nodes]);

  const unreadIds = useMemo(
    () => props.mail.filter((m) => !m.read && m.from !== props.viewer).map((m) => m.id),
    [props.mail, props.viewer],
  );

  const visible = useMemo(
    () => (filter === "unread" ? props.mail.filter((m) => !m.read && m.from !== props.viewer) : props.mail),
    [props.mail, filter, props.viewer],
  );

  const resolvedTo = toChoice === CUSTOM_TARGET ? customTo.trim() : toChoice;
  const resolvedNotify = notifyChoice === CUSTOM_TARGET ? customNotify.trim() : notifyChoice;

  const submitSend = async () => {
    const trimmed = body.trim();
    if (!trimmed || !resolvedTo || props.sending || props.readOnly) return;
    const ok = await props.onSend(resolvedTo, trimmed, cardId || null);
    if (ok) setBody("");
  };

  const submitNotify = async () => {
    if (!resolvedNotify || props.notifying || props.readOnly) return;
    await props.onNotify([resolvedNotify]);
  };

  return (
    <div className="panel mail-panel">
      <header>
        <h2>Mailbox{unreadIds.length > 0 ? ` (${unreadIds.length})` : ""}</h2>
        <div className="mail-header-actions">
          <button
            type="button"
            className={`mail-filter${filter === "unread" ? " on" : ""}`}
            onClick={() => setFilter((f) => (f === "all" ? "unread" : "all"))}
          >
            {filter === "unread" ? "Show all" : "Unread"}
          </button>
          {unreadIds.length > 0 && !props.readOnly && (
            <button type="button" onClick={() => void props.onMarkRead(unreadIds)}>
              Mark all read
            </button>
          )}
          {props.onClose && (
            <button type="button" className="icon" onClick={props.onClose} aria-label="Close">✕</button>
          )}
        </div>
      </header>

      {!props.readOnly && (
        <div className="mail-notify-bar">
          <label className="mail-inline-label">
            <span>Notify</span>
            <select
              aria-label="Notify recipient"
              value={notifyChoice}
              onChange={(e) => setNotifyChoice(e.target.value)}
            >
              <option value="*">Everyone with unread (*)</option>
              {others.map((actor) => (
                <option key={actor} value={actor}>{actor}</option>
              ))}
              <option value={CUSTOM_TARGET}>Other actor…</option>
            </select>
          </label>
          {notifyChoice === CUSTOM_TARGET && (
            <input
              aria-label="Custom notify actor"
              placeholder="actor name"
              maxLength={64}
              value={customNotify}
              onChange={(e) => setCustomNotify(e.target.value)}
            />
          )}
          <button
            type="button"
            disabled={props.notifying || !resolvedNotify}
            title="Wake recipients who have unread mail"
            onClick={() => void submitNotify()}
          >
            {props.notifying ? "Notifying…" : "Notify unread"}
          </button>
        </div>
      )}

      {visible.length === 0 ? (
        <p className="empty">
          {filter === "unread" ? "No unread mail." : "No messages on this board yet."}
        </p>
      ) : (
        <ul className="mail-list">
          {props.hasMore && props.onLoadOlder && (
            <li className="mail-load-more">
              <button
                type="button"
                disabled={props.loadingOlder}
                onClick={() => void props.onLoadOlder?.()}
              >
                {props.loadingOlder ? "Loading older…" : "Load older messages"}
              </button>
            </li>
          )}
          {visible.map((m) => {
            const isUnread = !m.read && m.from !== props.viewer;
            const isDirect = m.to !== "*";
            const linkedTitle = m.card_id ? (m.card_title || cardTitles.get(m.card_id) || m.card_id) : null;
            return (
              <li key={m.id} className={`mail-row${isUnread ? " unread" : ""}`}>
                <div className="mail-meta">
                  <span className={`actor ${m.from_kind}`}>
                    {m.from === props.viewer ? "you" : m.from}
                  </span>
                  <span className={`mail-scope${isDirect ? " direct" : " board"}`}>
                    {isDirect ? `→ ${m.to === props.viewer ? "you" : m.to}` : "→ everyone"}
                  </span>
                  <time dateTime={m.created_at} title={new Date(m.created_at).toLocaleString()}>
                    {relative(m.created_at)}
                  </time>
                  {isUnread && !props.readOnly && (
                    <button
                      type="button"
                      className="mail-ack"
                      onClick={() => void props.onMarkRead([m.id])}
                    >
                      Mark read
                    </button>
                  )}
                </div>
                {m.card_id && linkedTitle && (
                  <button
                    type="button"
                    className="mail-card-chip"
                    onClick={() => props.onFocusCard(m.card_id!)}
                    title={`Jump to card ${linkedTitle}`}
                  >
                    ↗ {linkedTitle}
                  </button>
                )}
                <p className="mail-body">{m.body}</p>
              </li>
            );
          })}
        </ul>
      )}

      {!props.readOnly && (
        <form
          className="mail-composer"
          onSubmit={(e) => {
            e.preventDefault();
            void submitSend();
          }}
        >
          <div className="mail-composer-row">
            <label className="mail-inline-label">
              <span>To</span>
              <select
                aria-label="Mail recipient"
                value={toChoice}
                onChange={(e) => setToChoice(e.target.value)}
              >
                <option value="*">Everyone (*)</option>
                {others.map((actor) => (
                  <option key={actor} value={actor}>{actor}</option>
                ))}
                <option value={CUSTOM_TARGET}>Other actor…</option>
              </select>
            </label>
            {toChoice === CUSTOM_TARGET && (
              <input
                aria-label="Custom mail recipient"
                placeholder="actor name"
                maxLength={64}
                value={customTo}
                onChange={(e) => setCustomTo(e.target.value)}
              />
            )}
          </div>
          <label className="mail-inline-label">
            <span>Card</span>
            <select
              aria-label="Link a card"
              value={cardId}
              onChange={(e) => setCardId(e.target.value)}
            >
              <option value="">No card link</option>
              {props.nodes.map((node) => (
                <option key={node.id} value={node.id}>
                  {node.sp_title || node.id}
                </option>
              ))}
            </select>
          </label>
          <textarea
            rows={3}
            placeholder="Write a message… (sending does not notify)"
            value={body}
            onChange={(e) => setBody(e.target.value)}
            onKeyDown={(e) => {
              if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
                e.preventDefault();
                void submitSend();
              }
            }}
          />
          <div className="mail-composer-foot">
            <span className="mail-hint">Sending does not notify</span>
            <button type="submit" disabled={props.sending || !body.trim() || !resolvedTo}>
              {props.sending ? "Sending…" : "Send"}
            </button>
          </div>
        </form>
      )}
    </div>
  );
}
