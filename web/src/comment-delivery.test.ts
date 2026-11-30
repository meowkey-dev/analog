// @vitest-environment jsdom

import { describe, expect, it } from "vitest";
import type { AnalogEvent, Annotation } from "./api";
import { commentDelivery } from "./comment-delivery";

const event = (
  seq: number, type: AnalogEvent["type"], subject_id: string,
  actor = "kai", actor_kind: AnalogEvent["actor_kind"] = "human",
): AnalogEvent => ({ seq, type, subject_id, actor, actor_kind, ts: "" });

const comment = (id: string, card_id: string, fields: Partial<Annotation> = {}): Annotation => ({
  id, card_id, card_rev: 1, selector: null, body: "review", motivation: "commenting",
  creator: "kai", creator_kind: "human", resolved: false, resolved_reply: null,
  stale: false, created_at: "", ...fields,
});

describe("comment delivery", () => {
  it("routes comments to the card's agent author on a multi-agent board", () => {
    const events = [
      event(1, "card.created", "c_codex", "codex", "agent"),
      event(2, "card.created", "c_claude", "claude-code", "agent"),
      event(3, "card.created", "c_human"),
      event(4, "annotation.created", "a_codex"),
      event(5, "annotation.created", "a_claude"),
      event(6, "annotation.created", "a_human"),
      event(7, "card.updated", "c_codex", "claude-code", "agent"),
    ];
    const delivery = commentDelivery(events, [
      comment("a_codex", "c_codex"), comment("a_claude", "c_claude"), comment("a_human", "c_human"),
    ], "kai");
    expect(delivery.recipients).toEqual(["claude-code", "codex"]);
    expect([...delivery.comments]).toEqual([
      ["a_codex", { recipient: "codex", seq: 4 }],
      ["a_claude", { recipient: "claude-code", seq: 5 }],
    ]);
  });

  it("uses the board's sole agent for human cards and skips comments without a reliable delivery event", () => {
    const events = [
      event(1, "card.created", "c_human"),
      event(2, "link.created", "l_link", "codex", "agent"),
      event(3, "annotation.created", "a_open"),
      event(4, "annotation.created", "a_closed"),
      event(5, "annotation.created", "a_reopened"),
      event(6, "annotation.created", "a_agent", "codex", "agent"),
      event(7, "annotation.resolved", "a_reopened"),
    ];
    const delivery = commentDelivery(events, [
      comment("a_open", "c_human"),
      comment("a_closed", "c_human", { resolved: true }),
      comment("a_reopened", "c_human"),
      comment("a_agent", "c_human", { creator_kind: "agent" }),
      comment("pending:1", "c_human"),
    ], "kai");
    expect([...delivery.comments]).toEqual([["a_open", { recipient: "codex", seq: 3 }]]);
    expect(commentDelivery(events, [], "codex").recipients).toEqual([]);
  });

  it("includes reader-only agent participants in recipients while excluding humans", () => {
    const delivery = commentDelivery([], [], "kai", [
      { actor: "kai", actor_kind: "human" },
      { actor: "victoria", actor_kind: "human" },
      { actor: "reader-agent", actor_kind: "agent" },
      { actor: "open-reader", actor_kind: null },
    ]);
    expect(delivery.recipients).toEqual(["open-reader", "reader-agent"]);
  });
});
