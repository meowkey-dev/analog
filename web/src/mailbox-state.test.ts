import { describe, expect, it } from "vitest";
import type { Mail, MailPage, Participant } from "./api";
import {
  appendSentMail, applyLatestMailPage, applyMarkedMailRead, chunkMailReadIDs,
  MAX_MAIL_READ_BATCH, prependOlderMailPage, unreadCountForBoard,
} from "./mailbox-state";

const msg = (id: string, fields: Partial<Mail> = {}): Mail => ({
  id,
  from: "alpha",
  from_kind: "agent",
  to: "kai",
  card_id: null,
  card_title: null,
  body: id,
  created_at: "2026-11-30T12:00:00.000Z",
  read: false,
  read_at: null,
  ...fields,
});

const participants: Participant[] = [{ actor: "alpha", actor_kind: "agent" }];

describe("mailbox board-scoped state", () => {
  it("reports zero unread when activeBoard is null or does not match the cached board", () => {
    const boardA = { id: 1, slug: "a" };
    const boardB = { id: 2, slug: "b" };
    const state = applyLatestMailPage(null, boardA, {
      mail: [msg("msg_1"), msg("msg_2", { from: "kai", read: true })],
      has_more: false,
      next_before: null,
    }, participants);

    expect(unreadCountForBoard(state, boardA, "kai")).toBe(1);
    expect(unreadCountForBoard(state, null, "kai")).toBe(0);
    expect(unreadCountForBoard(state, boardB, "kai")).toBe(0);
  });

  it("preserves paged-back older history across latest polls and ignores cross-board updates", () => {
    const boardA = { id: 1, slug: "a" };
    const boardB = { id: 2, slug: "b" };

    const initial = applyLatestMailPage(null, boardA, {
      mail: [msg("msg_3"), msg("msg_4")],
      has_more: true,
      next_before: "msg_3",
    }, participants);

    const olderPage: MailPage = {
      mail: [msg("msg_1"), msg("msg_2")],
      has_more: false,
      next_before: null,
    };
    const paged = prependOlderMailPage(initial, boardA, olderPage)!;
    expect(paged.mail.map((m) => m.id)).toEqual(["msg_1", "msg_2", "msg_3", "msg_4"]);
    expect(paged.hasMore).toBe(false);

    // Latest poll arrives with msg_5 and msg_4 now read: older msg_1/msg_2 stay intact.
    const refreshed = applyLatestMailPage(paged, boardA, {
      mail: [msg("msg_3"), msg("msg_4", { read: true, read_at: "t" }), msg("msg_5")],
      has_more: true,
      next_before: "msg_3",
    }, participants);
    expect(refreshed.mail.map((m) => m.id)).toEqual(["msg_1", "msg_2", "msg_3", "msg_4", "msg_5"]);
    expect(refreshed.mail[3]!.read).toBe(true);
    expect(refreshed.hasMore).toBe(false);

    // Mutations scoped to another board do not touch boardA's state.
    expect(prependOlderMailPage(refreshed, boardB, olderPage)).toBe(refreshed);
    expect(applyMarkedMailRead(refreshed, boardB, ["msg_1"], "t")).toBe(refreshed);

    // Local send and mark-read update boardA cleanly.
    const sent = appendSentMail(refreshed, boardA, msg("msg_6", { from: "kai", read: true }));
    expect(sent.mail.at(-1)?.id).toBe("msg_6");
    const acked = applyMarkedMailRead(sent, boardA, ["msg_1"], "2026-11-30T12:05:00.000Z")!;
    expect(acked.mail[0]!.read).toBe(true);
    expect(acked.mail[1]!.read).toBe(false);
  });

  it("chunks >200 unread IDs within MaxMailReadIDs and applies batches incrementally", () => {
    const board = { id: 1, slug: "big" };
    const ids = Array.from({ length: 450 }, (_, i) => `msg_${i + 1}`);
    const chunks = chunkMailReadIDs([...ids, "msg_1", ""]);
    expect(MAX_MAIL_READ_BATCH).toBe(200);
    expect(chunks.map((c) => c.length)).toEqual([200, 200, 50]);

    let state = applyLatestMailPage(null, board, {
      mail: ids.map((id) => msg(id)),
      has_more: false,
      next_before: null,
    }, participants);

    // First batch commits; if a subsequent batch fails, only the committed 200 are marked read.
    state = applyMarkedMailRead(state, board, chunks[0]!, "2026-11-30T12:10:00.000Z")!;
    expect(unreadCountForBoard(state, board, "kai")).toBe(250);
    state = applyMarkedMailRead(state, board, chunks[1]!, "2026-11-30T12:10:01.000Z")!;
    state = applyMarkedMailRead(state, board, chunks[2]!, "2026-11-30T12:10:02.000Z")!;
    expect(unreadCountForBoard(state, board, "kai")).toBe(0);
  });
});
