package store

import (
	"github.com/meowkey-dev/analog/internal/apierr"
	"github.com/meowkey-dev/analog/internal/ids"
)

// Notification is one explicit "look now" from one actor to named others (#126).
//
// It carries no content. What to look at is already on the board — open comments,
// edits, and later mail (#133) — so a notification is only the moment, which keeps
// it from becoming a second, cursor-governed comment channel. Its durable record is
// the notification.sent event itself (schema.sql note 7).
type Notification struct {
	ID        string   `json:"id"`
	Seq       int64    `json:"seq"`
	To        []string `json:"to"`
	Actor     string   `json:"actor"`
	ActorKind string   `json:"actor_kind"`
	SentAt    string   `json:"sent_at"`
}

// MaxRecipients bounds one notification's `to` as sent, repeats included: the
// same thing openapi's maxItems means, so a schema validator and this agree. A
// board has a handful of actors; a longer list is a client bug, not a use case.
const MaxRecipients = 64

// Notify records a notification and publishes it, which is what wakes a recipient
// blocked on the event stream. Recipients are not checked against any registry:
// actors are not enrolled per board, and an agent that has never read this one is
// a legitimate target. The sender is rejected because own-event filtering would
// make a self-notification a silent no-op.
func (s *Store) Notify(slug string, to []string, actor, actorKind string) (Notification, error) {
	space, err := s.spaceRow(s.read, slug)
	if err != nil {
		return Notification{}, err
	}
	recipients, err := recipientsOf(to, actor)
	if err != nil {
		return Notification{}, err
	}
	out := Notification{ID: ids.NotificationID(), To: recipients, Actor: actor,
		ActorKind: actorKind}
	err = s.withWrite(func(t *tx) error {
		event, err := t.emit(space.ID, "notification.sent", out.ID, actor, actorKind,
			map[string]any{"to": recipients})
		out.Seq, out.SentAt = event.Seq, event.TS
		return err
	})
	if err != nil {
		return Notification{}, err
	}
	return out, nil
}

// recipientsOf validates `to`, dropping repeats but keeping the caller's order.
func recipientsOf(to []string, sender string) ([]string, error) {
	if len(to) == 0 {
		return nil, apierr.ValidationFailed("to must name at least one recipient")
	}
	if len(to) > MaxRecipients {
		return nil, apierr.ValidationFailed("too many recipients",
			apierr.Detail{"max": MaxRecipients, "given": len(to)})
	}
	out := make([]string, 0, len(to))
	for _, name := range to {
		if name == "" || len(name) > 64 {
			return nil, apierr.ValidationFailed("each recipient is an actor name of 1-64 characters",
				apierr.Detail{"to": to})
		}
		if name == sender {
			return nil, apierr.ValidationFailed(
				"you cannot notify yourself: your own events never reach your feedback",
				apierr.Detail{"to": to})
		}
		if !contains(out, name) {
			out = append(out, name)
		}
	}
	return out, nil
}

// Cursor is the high-water mark of one actor's consuming feedback reads: the seq
// the last one scanned through.
type Cursor struct {
	Actor string `json:"actor"`
	Seq   int64  `json:"seq"`
}

// Cursors lists every stored per-actor cursor. For an event that is feedback for
// that actor, such as a notification naming it, a cursor at or past its seq means
// it was returned (seen), which is what a sent/seen indicator reads (#126 item 2).
// It says nothing about events never eligible for that actor. An actor that has
// never made a consuming read has no row.
func (s *Store) Cursors(slug string) ([]Cursor, error) {
	space, err := s.spaceRow(s.read, slug)
	if err != nil {
		return nil, err
	}
	rows, err := s.read.Query(
		"SELECT actor, seq FROM actor_cursor WHERE space_id = ? ORDER BY actor", space.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Cursor{}
	for rows.Next() {
		var c Cursor
		if err := rows.Scan(&c.Actor, &c.Seq); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// stringsOf reads a decoded JSON array of strings, skipping anything else.
func stringsOf(v any) []string {
	raw, _ := v.([]any)
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
