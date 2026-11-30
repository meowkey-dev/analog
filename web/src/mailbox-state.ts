import type { Mail, MailPage, Participant } from "./api";

/** Matches the server's MaxMailReadIDs cap for POST /spaces/{slug}/mail/read. */
export const MAX_MAIL_READ_BATCH = 200;

/** Deduplicate and split mail IDs into chunks within the server's batch cap. */
export function chunkMailReadIDs(ids: string[], size = MAX_MAIL_READ_BATCH): string[][] {
  const unique = [...new Set(ids.filter(Boolean))];
  const chunks: string[][] = [];
  for (let i = 0; i < unique.length; i += size) {
    chunks.push(unique.slice(i, i + size));
  }
  return chunks;
}

export interface MailBoardState<B extends object = object> {
  board: B;
  mail: Mail[];
  hasMore: boolean;
  nextBefore: string | null;
  pagedBack: boolean;
  participants: Participant[];
}

/**
 * Merge a freshly fetched latest MailPage into the current board's state.
 * Preserves any older messages the user already paged back into, while updating
 * read status and appending newly arrived messages from the latest window.
 */
export function applyLatestMailPage<B extends object>(
  prev: MailBoardState<B> | null,
  board: B,
  page: MailPage,
  participants: Participant[],
): MailBoardState<B> {
  if (!prev || prev.board !== board || !prev.pagedBack) {
    return {
      board,
      mail: page.mail,
      hasMore: page.has_more,
      nextBefore: page.next_before,
      pagedBack: false,
      participants,
    };
  }
  const freshById = new Map(page.mail.map((m) => [m.id, m]));
  const merged: Mail[] = [];
  const seen = new Set<string>();
  for (const old of prev.mail) {
    const updated = freshById.get(old.id) ?? old;
    merged.push(updated);
    seen.add(old.id);
  }
  for (const item of page.mail) {
    if (!seen.has(item.id)) {
      merged.push(item);
      seen.add(item.id);
    }
  }
  return {
    board,
    mail: merged,
    hasMore: prev.hasMore,
    nextBefore: prev.nextBefore,
    pagedBack: true,
    participants,
  };
}

/**
 * Prepend an older page returned by `GET /mail?before=...` without losing newer
 * messages or clobbering locally confirmed read states.
 */
export function prependOlderMailPage<B extends object>(
  prev: MailBoardState<B> | null,
  board: B,
  page: MailPage,
): MailBoardState<B> | null {
  if (!prev || prev.board !== board) return prev;
  const existing = new Set(prev.mail.map((m) => m.id));
  const older = page.mail.filter((m) => !existing.has(m.id));
  return {
    ...prev,
    mail: [...older, ...prev.mail],
    hasMore: page.has_more,
    nextBefore: page.next_before,
    pagedBack: true,
  };
}

export function appendSentMail<B extends object>(
  prev: MailBoardState<B> | null,
  board: B,
  sent: Mail,
): MailBoardState<B> {
  if (!prev || prev.board !== board) {
    return {
      board,
      mail: [sent],
      hasMore: false,
      nextBefore: null,
      pagedBack: false,
      participants: [],
    };
  }
  if (prev.mail.some((m) => m.id === sent.id)) return prev;
  return { ...prev, mail: [...prev.mail, sent] };
}

export function applyMarkedMailRead<B extends object>(
  prev: MailBoardState<B> | null,
  board: B,
  ids: string[],
  readAt: string,
): MailBoardState<B> | null {
  if (!prev || prev.board !== board) return prev;
  const marked = new Set(ids);
  return {
    ...prev,
    mail: prev.mail.map((m) => (marked.has(m.id) ? { ...m, read: true, read_at: m.read_at ?? readAt } : m)),
  };
}

export function unreadCountForBoard<B extends object>(
  state: MailBoardState<B> | null,
  activeBoard: B | null,
  viewer: string,
): number {
  if (!activeBoard || !state || state.board !== activeBoard) return 0;
  return state.mail.filter((m) => !m.read && m.from !== viewer).length;
}
