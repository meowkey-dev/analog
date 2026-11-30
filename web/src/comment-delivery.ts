import { useEffect, useState } from "react";
import { api, type AnalogEvent, type Annotation, type Participant } from "./api";

export interface CommentRecipient {
  recipient: string;
  seq: number;
}

export function commentDelivery(
  events: AnalogEvent[],
  annotations: Annotation[],
  viewer: string,
  participants: Participant[] = [],
) {
  const agents = new Set<string>();
  const cardAuthors = new Map<string, AnalogEvent>();
  const created = new Map<string, number>();
  const previouslyResolved = new Set<string>();
  for (const event of events) {
    if (event.actor_kind === "agent" && event.actor !== viewer) agents.add(event.actor);
    if (event.type === "card.created") cardAuthors.set(event.subject_id, event);
    if (event.type === "annotation.created") created.set(event.subject_id, event.seq);
    if (event.type === "annotation.resolved") previouslyResolved.add(event.subject_id);
  }
  for (const participant of participants) {
    // Include reader-only agents (kind "agent" or unknown on an open server).
    if (participant.actor !== viewer && participant.actor_kind !== "human") {
      agents.add(participant.actor);
    }
  }

  const recipients = [...agents].sort((a, b) => a.localeCompare(b));
  const comments = new Map<string, CommentRecipient>();
  for (const annotation of annotations) {
    if (annotation.resolved || annotation.creator_kind !== "human") continue;
    const seq = created.get(annotation.id);
    // Reopening emits no event. The original seq cannot tell whether a read
    // happened before or after a comment was reopened.
    if (seq === undefined || previouslyResolved.has(annotation.id)) continue;
    const author = cardAuthors.get(annotation.card_id);
    const recipient = author?.actor_kind === "agent"
      ? author.actor
      : recipients.length === 1 ? recipients[0] : undefined;
    if (recipient && recipient !== viewer) comments.set(annotation.id, { recipient, seq });
  }
  return { recipients, comments };
}

// Feedback reads advance cursors without emitting events, so poll only while
// there are visible delivery statuses to update.
export function useCommentCursors(board: { slug: string } | null): ReadonlyMap<string, number> | null {
  const [snapshot, setSnapshot] = useState<{ board: object; cursors: Map<string, number> } | null>(null);
  useEffect(() => {
    if (!board) return;
    const controller = new AbortController();
    let timer: number | undefined;
    const read = async () => {
      try {
        const cursors = await api.listCursors(board.slug, controller.signal);
        if (!controller.signal.aborted) {
          setSnapshot({ board, cursors: new Map(cursors.map(({ actor, seq }) => [actor, seq])) });
        }
      } catch {
        if (!controller.signal.aborted) setSnapshot(null);
      }
      if (!controller.signal.aborted) timer = window.setTimeout(read, 2000);
    };
    void read();
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [board]);
  return snapshot?.board === board ? snapshot.cursors : null;
}
