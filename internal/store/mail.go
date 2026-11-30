package store

import (
	"database/sql"
	"strings"

	"github.com/meowkey-dev/analog/internal/apierr"
	"github.com/meowkey-dev/analog/internal/ids"
)

const (
	// BoardWide addresses every actor on a space other than the sender.
	BoardWide = "*"
	// MaxMailReadIDs bounds a single markMailRead batch.
	MaxMailReadIDs = 200
)

// Mail is one message in a space's per-board mailbox (#133).
//
// `To` is either a concrete actor name (direct, visible strictly to sender and
// recipient) or "*" (board-wide, visible to every actor on the space). Mail lives
// in its own tables rather than `event`, so sending a message does not bump
// space.seq, cannot leak private content into the board-wide event stream, and
// leaves a waiting await_feedback blocked until an explicit notify fires.
type Mail struct {
	ID        string  `json:"id"`
	From      string  `json:"from"`
	FromKind  string  `json:"from_kind"`
	To        string  `json:"to"`
	CardID    *string `json:"card_id"`
	CardTitle *string `json:"card_title"`
	Body      string  `json:"body"`
	CreatedAt string  `json:"created_at"`
	Read      bool    `json:"read"`
	ReadAt    *string `json:"read_at"`
}

// MailPage is one chronological window of mailbox history. Without `before`,
// it holds the latest `limit` visible messages; `NextBefore` pages backwards.
type MailPage struct {
	Mail       []Mail  `json:"mail"`
	HasMore    bool    `json:"has_more"`
	NextBefore *string `json:"next_before"`
}

// MailNotifyResult reports who was woken by an explicit mail notify and who was
// skipped because they had no unread mail visible to the caller.
type MailNotifyResult struct {
	Notified     []string      `json:"notified"`
	Skipped      []string      `json:"skipped"`
	Notification *Notification `json:"notification"`
}

// Participant is an actor known to have mutated or read a space.
type Participant struct {
	Actor     string  `json:"actor"`
	ActorKind *string `json:"actor_kind"`
}

func validateActorName(name, field string) error {
	if name == "" || len(name) > 64 {
		return apierr.ValidationFailed(field+" must be an actor name of 1-64 characters",
			apierr.Detail{field: name})
	}
	if name == BoardWide {
		return apierr.ValidationFailed(field+" cannot be '*'", apierr.Detail{field: name})
	}
	return nil
}

func upsertParticipant(q querier, spaceID, actor, actorKind, ts string) error {
	if actor == "" || actor == BoardWide {
		return nil
	}
	var kind any
	if actorKind == "human" || actorKind == "agent" {
		kind = actorKind
	}
	_, err := q.Exec(
		"INSERT INTO space_participant (space_id, actor, actor_kind, first_seen_at, last_seen_at)"+
			" VALUES (?,?,?,?,?)"+
			" ON CONFLICT(space_id, actor) DO UPDATE SET"+
			" actor_kind = coalesce(excluded.actor_kind, space_participant.actor_kind),"+
			" last_seen_at = excluded.last_seen_at",
		spaceID, actor, kind, ts, ts)
	return err
}

func (s *Store) recordParticipant(spaceID, actor, actorKind string) {
	if spaceID == "" || actor == "" || actor == BoardWide {
		return
	}
	key := participantKey{spaceID: spaceID, actor: actor}
	s.mu.RLock()
	cached, ok := s.participants[key]
	s.mu.RUnlock()
	if ok && (cached != "" || actorKind == "") {
		return
	}
	if err := s.withWrite(func(t *tx) error {
		return upsertParticipant(t, spaceID, actor, actorKind, Now())
	}); err != nil {
		return
	}
	s.mu.Lock()
	if cur := s.participants[key]; cur == "" || actorKind != "" {
		if actorKind != "" {
			s.participants[key] = actorKind
		} else {
			s.participants[key] = cur
		}
	}
	s.mu.Unlock()
}

// RecordParticipant records that an actor interacted with a space by reading it.
// Cached in memory per (space, actor) so repeated reads do not write SQLite.
func (s *Store) RecordParticipant(slug, actor, actorKind string) {
	if actor == "" || actor == BoardWide {
		return
	}
	space, err := s.spaceRow(s.read, slug)
	if err != nil {
		return
	}
	s.recordParticipant(space.ID, actor, actorKind)
}

func (s *Store) evictSpaceParticipants(spaceID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.participants {
		if k.spaceID == spaceID {
			delete(s.participants, k)
		}
	}
}

// Participants lists every actor known to have mutated or read the space.
// Unvisited direct-message targets are deliberately absent so private DM targets
// are never disclosed.
func (s *Store) Participants(slug string) ([]Participant, error) {
	space, err := s.spaceRow(s.read, slug)
	if err != nil {
		return nil, err
	}
	rows, err := s.read.Query(
		"SELECT actor, actor_kind FROM space_participant WHERE space_id = ? ORDER BY actor",
		space.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Participant{}
	for rows.Next() {
		var actor string
		var kind sql.NullString
		if err := rows.Scan(&actor, &kind); err != nil {
			return nil, err
		}
		var kp *string
		if kind.Valid {
			v := kind.String
			kp = &v
		}
		out = append(out, Participant{Actor: actor, ActorKind: kp})
	}
	return out, rows.Err()
}

// SendMail stores a direct or board-wide ("*") message on a space without emitting
// a canvas event. If cardID is non-nil and non-empty, it must reference a live
// card on the same space.
func (s *Store) SendMail(slug, to, body string, cardID *string, actor, actorKind string) (Mail, error) {
	if err := validateActorName(actor, "actor"); err != nil {
		return Mail{}, err
	}
	if to == "" || len(to) > 64 {
		return Mail{}, apierr.ValidationFailed("to must be '*' or an actor name of 1-64 characters",
			apierr.Detail{"to": to})
	}
	if to == actor {
		return Mail{}, apierr.ValidationFailed("you cannot send mail to yourself",
			apierr.Detail{"to": to})
	}
	if strings.TrimSpace(body) == "" {
		return Mail{}, apierr.ValidationFailed("body must not be empty")
	}
	var linkedCard *string
	if cardID != nil && *cardID != "" {
		v := *cardID
		linkedCard = &v
	}

	var recipient any
	if to != BoardWide {
		recipient = to
	}

	var out Mail
	err := s.withWrite(func(t *tx) error {
		space, err := s.spaceRow(t, slug)
		if err != nil {
			return err
		}
		var cardTitle *string
		if linkedCard != nil {
			card, err := cardRowByID(t, space.ID, *linkedCard, false)
			if err != nil {
				return err
			}
			node, err := decodeObject([]byte(card.NodeJSON))
			if err != nil {
				return err
			}
			title := stringOf(node["sp_title"])
			cardTitle = &title
		}
		id := ids.MailID()
		ts := Now()
		var storedCard any
		if linkedCard != nil {
			storedCard = *linkedCard
		}
		if _, err := t.Exec(
			"INSERT INTO mail (id, space_id, sender, sender_kind, recipient, card_id, body, created_at)"+
				" VALUES (?,?,?,?,?,?,?,?)",
			id, space.ID, actor, actorKind, recipient, storedCard, body, ts); err != nil {
			return err
		}
		if err := upsertParticipant(t, space.ID, actor, actorKind, ts); err != nil {
			return err
		}
		out = Mail{
			ID:        id,
			From:      actor,
			FromKind:  actorKind,
			To:        to,
			CardID:    linkedCard,
			CardTitle: cardTitle,
			Body:      body,
			CreatedAt: ts,
			Read:      true,
			ReadAt:    nil,
		}
		return nil
	})
	return out, err
}

func queryMailIn(q querier, spaceID, actor string, index map[string]cardSummary,
	unread bool, cardID string, limit int) ([]Mail, error) {
	// Visibility rule: board-wide (recipient IS NULL), direct to actor, or sent by actor.
	// Direct messages between other actors are never returned.
	query := "SELECT m.id, m.sender, m.sender_kind, m.recipient, m.card_id, m.body, m.created_at, mr.read_at" +
		" FROM mail m" +
		" LEFT JOIN mail_read mr ON mr.mail_id = m.id AND mr.actor = ?" +
		" WHERE m.space_id = ? AND (m.recipient IS NULL OR m.recipient = ? OR m.sender = ?)"
	args := []any{actor, spaceID, actor, actor}
	if unread {
		query += " AND m.sender != ? AND mr.mail_id IS NULL"
		args = append(args, actor)
	}
	if cardID != "" {
		query += " AND m.card_id = ?"
		args = append(args, cardID)
	}
	query += " ORDER BY m.rowid ASC"
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}

	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Mail{}
	for rows.Next() {
		var id, sender, senderKind, body, createdAt string
		var recipient, cid, readAt sql.NullString
		if err := rows.Scan(&id, &sender, &senderKind, &recipient, &cid, &body, &createdAt, &readAt); err != nil {
			return nil, err
		}
		to := BoardWide
		if recipient.Valid {
			to = recipient.String
		}
		var cardIDPtr, cardTitlePtr *string
		if cid.Valid {
			v := cid.String
			cardIDPtr = &v
			if card, ok := index[v]; ok {
				title := card.Title
				cardTitlePtr = &title
			}
		}
		var readAtPtr *string
		read := sender == actor
		if readAt.Valid {
			v := readAt.String
			readAtPtr = &v
			read = true
		}
		out = append(out, Mail{
			ID:        id,
			From:      sender,
			FromKind:  senderKind,
			To:        to,
			CardID:    cardIDPtr,
			CardTitle: cardTitlePtr,
			Body:      body,
			CreatedAt: createdAt,
			Read:      read,
			ReadAt:    readAtPtr,
		})
	}
	return out, rows.Err()
}

// ListMail peeks mailbox history visible to actor. Without `before`, it fetches
// the latest `limit` messages and returns them in chronological (oldest-to-newest)
// order; passing `before=next_before` pages backwards into older history. A
// non-visible or unknown `before` id returns 404 so private message ids cannot be
// probed. Always a peek: read state is updated only by MarkMailRead or consuming
// Feedback.
func (s *Store) ListMail(slug, actor, actorKind string, unread bool, cardID, before string,
	limit int) (MailPage, error) {
	if err := validateActorName(actor, "actor"); err != nil {
		return MailPage{}, err
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}

	snapshot, err := s.read.Begin()
	if err != nil {
		return MailPage{}, err
	}
	space, err := s.spaceRow(snapshot, slug)
	if err != nil {
		_ = snapshot.Rollback()
		return MailPage{}, err
	}
	var beforeRowID *int64
	if before != "" {
		var rid int64
		err := snapshot.QueryRow(
			"SELECT rowid FROM mail WHERE id = ? AND space_id = ?"+
				" AND (recipient IS NULL OR recipient = ? OR sender = ?)",
			before, space.ID, actor, actor).Scan(&rid)
		if err == sql.ErrNoRows {
			_ = snapshot.Rollback()
			return MailPage{}, apierr.NotFound("no mail '" + before + "' in this space")
		}
		if err != nil {
			_ = snapshot.Rollback()
			return MailPage{}, err
		}
		beforeRowID = &rid
	}
	index, err := cardIndex(snapshot, space.ID)
	if err != nil {
		_ = snapshot.Rollback()
		return MailPage{}, err
	}
	page, err := queryMailPageIn(snapshot, space.ID, actor, index, unread, cardID, beforeRowID, limit)
	_ = snapshot.Rollback()
	if err != nil {
		return MailPage{}, err
	}
	s.recordParticipant(space.ID, actor, actorKind)
	return page, nil
}

func queryMailPageIn(q querier, spaceID, actor string, index map[string]cardSummary,
	unread bool, cardID string, beforeRowID *int64, limit int) (MailPage, error) {
	query := "SELECT m.id, m.sender, m.sender_kind, m.recipient, m.card_id, m.body, m.created_at, mr.read_at" +
		" FROM mail m" +
		" LEFT JOIN mail_read mr ON mr.mail_id = m.id AND mr.actor = ?" +
		" WHERE m.space_id = ? AND (m.recipient IS NULL OR m.recipient = ? OR m.sender = ?)"
	args := []any{actor, spaceID, actor, actor}
	if unread {
		query += " AND m.sender != ? AND mr.mail_id IS NULL"
		args = append(args, actor)
	}
	if cardID != "" {
		query += " AND m.card_id = ?"
		args = append(args, cardID)
	}
	if beforeRowID != nil {
		query += " AND m.rowid < ?"
		args = append(args, *beforeRowID)
	}
	query += " ORDER BY m.rowid DESC LIMIT ?"
	args = append(args, limit+1)

	rows, err := q.Query(query, args...)
	if err != nil {
		return MailPage{}, err
	}
	defer rows.Close()

	desc := []Mail{}
	for rows.Next() {
		m, err := scanMailRow(rows.Scan, actor, index)
		if err != nil {
			return MailPage{}, err
		}
		desc = append(desc, m)
	}
	if err := rows.Err(); err != nil {
		return MailPage{}, err
	}

	hasMore := false
	if len(desc) > limit {
		hasMore = true
		desc = desc[:limit]
	}
	// Reverse back into chronological order (oldest -> newest) so page[0] is the
	// oldest item on the page and the natural `before` cursor for the next page.
	for i, j := 0, len(desc)-1; i < j; i, j = i+1, j-1 {
		desc[i], desc[j] = desc[j], desc[i]
	}
	var nextBefore *string
	if hasMore && len(desc) > 0 {
		id := desc[0].ID
		nextBefore = &id
	}
	return MailPage{Mail: desc, HasMore: hasMore, NextBefore: nextBefore}, nil
}

func scanMailRow(scan func(...any) error, actor string, index map[string]cardSummary) (Mail, error) {
	var id, sender, senderKind, body, createdAt string
	var recipient, cid, readAt sql.NullString
	if err := scan(&id, &sender, &senderKind, &recipient, &cid, &body, &createdAt, &readAt); err != nil {
		return Mail{}, err
	}
	to := BoardWide
	if recipient.Valid {
		to = recipient.String
	}
	var cardIDPtr, cardTitlePtr *string
	if cid.Valid {
		v := cid.String
		cardIDPtr = &v
		if card, ok := index[v]; ok {
			title := card.Title
			cardTitlePtr = &title
		}
	}
	var readAtPtr *string
	read := sender == actor
	if readAt.Valid {
		v := readAt.String
		readAtPtr = &v
		read = true
	}
	return Mail{
		ID:        id,
		From:      sender,
		FromKind:  senderKind,
		To:        to,
		CardID:    cardIDPtr,
		CardTitle: cardTitlePtr,
		Body:      body,
		CreatedAt: createdAt,
		Read:      read,
		ReadAt:    readAtPtr,
	}, nil
}

// MarkMailRead explicitly marks visible messages read for actor without moving
// actor_cursor. Any unknown, cross-space, or non-visible message ID fails the
// whole batch with 404 so private message IDs cannot be probed.
func (s *Store) MarkMailRead(slug string, mailIDs []string, actor, actorKind string) ([]string, error) {
	if err := validateActorName(actor, "actor"); err != nil {
		return nil, err
	}
	if len(mailIDs) == 0 {
		return nil, apierr.ValidationFailed("mail_ids must name at least one message")
	}
	if len(mailIDs) > MaxMailReadIDs {
		return nil, apierr.ValidationFailed("too many mail_ids",
			apierr.Detail{"max": MaxMailReadIDs, "given": len(mailIDs)})
	}
	dedup := make([]string, 0, len(mailIDs))
	for _, id := range mailIDs {
		if id == "" {
			return nil, apierr.ValidationFailed("each mail_id must be non-empty")
		}
		if !contains(dedup, id) {
			dedup = append(dedup, id)
		}
	}

	err := s.withWrite(func(t *tx) error {
		space, err := s.spaceRow(t, slug)
		if err != nil {
			return err
		}
		now := Now()
		if err := upsertParticipant(t, space.ID, actor, actorKind, now); err != nil {
			return err
		}
		for _, id := range dedup {
			var sender string
			err := t.QueryRow(
				"SELECT sender FROM mail WHERE id = ? AND space_id = ?"+
					" AND (recipient IS NULL OR recipient = ? OR sender = ?)",
				id, space.ID, actor, actor).Scan(&sender)
			if err == sql.ErrNoRows {
				return apierr.NotFound("no mail '" + id + "' in this space")
			}
			if err != nil {
				return err
			}
			if sender == actor {
				continue
			}
			if _, err := t.Exec(
				"INSERT OR IGNORE INTO mail_read (mail_id, space_id, actor, read_at) VALUES (?,?,?,?)",
				id, space.ID, actor, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return dedup, nil
}

// NotifyMail wakes only candidates who currently have at least one unread mail
// message visible to the caller (board-wide mail or direct mail sent by caller
// to that candidate). Checking only caller-visible mail prevents one actor from
// using notifyMail to probe whether another actor has unread private DMs from a
// third party. If no candidate qualifies, no event is emitted.
func (s *Store) NotifyMail(slug string, to []string, actor, actorKind string) (MailNotifyResult, error) {
	if err := validateActorName(actor, "actor"); err != nil {
		return MailNotifyResult{}, err
	}
	explicit, wildcard, err := mailNotifyTargets(to, actor)
	if err != nil {
		return MailNotifyResult{}, err
	}

	out := MailNotifyResult{Notified: []string{}, Skipped: []string{}}
	err = s.withWrite(func(t *tx) error {
		space, err := s.spaceRow(t, slug)
		if err != nil {
			return err
		}
		if err := upsertParticipant(t, space.ID, actor, actorKind, Now()); err != nil {
			return err
		}

		candidates := make([]string, 0, len(explicit))
		candidates = append(candidates, explicit...)
		if wildcard {
			rows, err := t.Query(
				"SELECT actor FROM ("+
					" SELECT actor FROM space_participant WHERE space_id = ? AND actor != ?"+
					" UNION"+
					" SELECT DISTINCT recipient AS actor FROM mail WHERE space_id = ? AND sender = ? AND recipient IS NOT NULL"+
					") ORDER BY actor",
				space.ID, actor, space.ID, actor)
			if err != nil {
				return err
			}
			for rows.Next() {
				var name string
				if err := rows.Scan(&name); err != nil {
					rows.Close()
					return err
				}
				if !contains(candidates, name) {
					candidates = append(candidates, name)
				}
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return err
			}
			rows.Close()
		}

		for _, candidate := range candidates {
			var one int
			err := t.QueryRow(
				"SELECT 1 FROM mail m"+
					" LEFT JOIN mail_read mr ON mr.mail_id = m.id AND mr.actor = ?"+
					" WHERE m.space_id = ?"+
					" AND m.sender != ?"+
					" AND (m.recipient IS NULL OR (m.recipient = ? AND m.sender = ?))"+
					" AND mr.mail_id IS NULL"+
					" LIMIT 1",
				candidate, space.ID, candidate, candidate, actor).Scan(&one)
			if err == nil {
				out.Notified = append(out.Notified, candidate)
			} else if err == sql.ErrNoRows {
				out.Skipped = append(out.Skipped, candidate)
			} else {
				return err
			}
		}

		if len(out.Notified) == 0 {
			return nil
		}

		note := Notification{
			ID:        ids.NotificationID(),
			To:        out.Notified,
			Actor:     actor,
			ActorKind: actorKind,
		}
		event, err := t.emit(space.ID, "notification.sent", note.ID, actor, actorKind,
			map[string]any{"to": out.Notified})
		if err != nil {
			return err
		}
		note.Seq, note.SentAt = event.Seq, event.TS
		out.Notification = &note
		return nil
	})
	return out, err
}

func mailNotifyTargets(to []string, sender string) ([]string, bool, error) {
	if len(to) == 0 {
		return nil, false, apierr.ValidationFailed("to must name at least one recipient or '*'")
	}
	if len(to) > MaxRecipients {
		return nil, false, apierr.ValidationFailed("too many recipients",
			apierr.Detail{"max": MaxRecipients, "given": len(to)})
	}
	var explicit []string
	wildcard := false
	for _, name := range to {
		if name == "" || len(name) > 64 {
			return nil, false, apierr.ValidationFailed("each recipient is '*' or an actor name of 1-64 characters",
				apierr.Detail{"to": to})
		}
		if name == sender {
			return nil, false, apierr.ValidationFailed(
				"you cannot notify yourself: your own events never reach your feedback",
				apierr.Detail{"to": to})
		}
		if name == BoardWide {
			wildcard = true
			continue
		}
		if !contains(explicit, name) {
			explicit = append(explicit, name)
		}
	}
	return explicit, wildcard, nil
}
