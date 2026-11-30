package store

import (
	"database/sql"
	_ "embed"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/meowkey-dev/analog/internal/apierr"
)

//go:embed testdata/schema.v1.sql
var schemaV1 string

func v1Database(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "analog.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range []string{
		schemaV1,
		"INSERT INTO space (id, slug, title, seq, created_at)" +
			" VALUES ('s_1', 'demo', 'Demo', 3, '2026-11-28T10:00:00Z')",
		"INSERT INTO event (space_id, seq, ts, type, subject_id, actor, actor_kind, payload)" +
			" VALUES ('s_1', 1, '2026-11-28T10:00:00Z', 'space.created', 's_1', 'kai', 'human', NULL)," +
			" ('s_1', 2, '2026-11-28T10:01:00Z', 'card.created', 'c_1', 'alpha', 'agent', '{\"title\":\"A\"}')," +
			" ('s_1', 3, '2026-11-28T10:02:00Z', 'notification.sent', 'n_1', 'kai', 'human', '{\"to\":[\"alpha\"]}')",
		"INSERT INTO actor_cursor (space_id, actor, seq)" +
			" VALUES ('s_1', 'alpha', 2), ('s_1', 'reader-only', 1)",
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestV1DatabaseMigratesToV2AndBackfillsParticipants(t *testing.T) {
	migrated, err := Open(v1Database(t), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer migrated.Close()

	if got := userVersion(t, migrated.read); got != SchemaVersion() {
		t.Fatalf("user_version = %d, want %d", got, SchemaVersion())
	}

	fresh := newTestStore(t)
	if got, want := schemaOf(t, migrated.read), schemaOf(t, fresh.read); !reflect.DeepEqual(got, want) {
		t.Fatalf("migrated v1->v2 schema differs from fresh schema:\ngot:  %v\nwant: %v", got, want)
	}

	parts, err := migrated.Participants("demo")
	if err != nil {
		t.Fatal(err)
	}
	byActor := map[string]*string{}
	for _, p := range parts {
		byActor[p.Actor] = p.ActorKind
	}
	if byActor["kai"] == nil || *byActor["kai"] != "human" {
		t.Errorf("kai participant = %v, want human", byActor["kai"])
	}
	if byActor["alpha"] == nil || *byActor["alpha"] != "agent" {
		t.Errorf("alpha participant = %v, want agent", byActor["alpha"])
	}
	if _, ok := byActor["reader-only"]; !ok || byActor["reader-only"] != nil {
		t.Errorf("reader-only participant = (%v, %v), want present with nil kind", byActor["reader-only"], ok)
	}

	// Mail works immediately on the upgraded database without losing old events.
	sent, err := migrated.SendMail("demo", "*", "welcome", nil, "kai", "human")
	if err != nil {
		t.Fatal(err)
	}
	res, err := migrated.NotifyMail("demo", []string{"*"}, "kai", "human")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Notified, []string{"alpha", "reader-only"}) {
		t.Errorf("notified = %v, want [alpha reader-only]", res.Notified)
	}
	fb, err := migrated.FeedbackAs("demo", "reader-only", "", nil, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(fb.Mail) != 1 || fb.Mail[0].ID != sent.ID || !fb.Mail[0].Read {
		t.Errorf("reader-only feedback mail = %+v, want %s marked read", fb.Mail, sent.ID)
	}
}

func TestMailVisibilityCardLinksAndNoEvents(t *testing.T) {
	s := newTestStore(t)
	space, err := s.CreateSpace("demo", "Demo", "", "kai", "human")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSpace("other", "Other", "", "kai", "human"); err != nil {
		t.Fatal(err)
	}
	cards, err := s.CreateCards("demo", []CardDraft{{Title: "Plan", Content: "v1"}}, nil, "kai", "human")
	if err != nil {
		t.Fatal(err)
	}
	cardID := cards[0]["id"].(string)
	otherCards, err := s.CreateCards("other", []CardDraft{{Title: "Foreign", Content: "x"}}, nil, "kai", "human")
	if err != nil {
		t.Fatal(err)
	}
	otherCardID := otherCards[0]["id"].(string)

	before, err := s.Space("demo")
	if err != nil {
		t.Fatal(err)
	}

	dm, err := s.SendMail("demo", "beta", "private note", &cardID, "alpha", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(dm.ID, "msg_") || dm.CardTitle == nil || *dm.CardTitle != "Plan" || !dm.Read {
		t.Fatalf("dm = %+v", dm)
	}
	board, err := s.SendMail("demo", "*", "board update", nil, "alpha", "agent")
	if err != nil {
		t.Fatal(err)
	}

	// Sending mail must not advance space.seq or append to the event log.
	after, err := s.Space("demo")
	if err != nil {
		t.Fatal(err)
	}
	if after.Seq != before.Seq {
		t.Errorf("space.seq moved from %d to %d on SendMail", before.Seq, after.Seq)
	}
	events, err := s.Events(space.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if strings.Contains(ev.Type, "mail") || ev.SubjectID == dm.ID || ev.SubjectID == board.ID {
			t.Errorf("mail leaked into event log: %+v", ev)
		}
	}

	// Cross-space card link is rejected.
	if _, err := s.SendMail("demo", "beta", "wrong card", &otherCardID, "alpha", "agent"); err == nil {
		t.Fatal("cross-space card_id was accepted")
	} else {
		var ae *apierr.Error
		if !errors.As(err, &ae) || ae.Status != 404 {
			t.Errorf("cross-space card_id err = %v, want 404", err)
		}
	}

	// Direct message visibility: alpha and beta see dm + board; gamma and kai see only board.
	for _, tc := range []struct {
		viewer string
		want   []string
	}{
		{"alpha", []string{dm.ID, board.ID}},
		{"beta", []string{dm.ID, board.ID}},
		{"gamma", []string{board.ID}},
		{"kai", []string{board.ID}},
	} {
		page, err := s.ListMail("demo", tc.viewer, "", false, "", "", 0)
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]string, len(page.Mail))
		for i, m := range page.Mail {
			ids[i] = m.ID
		}
		if !reflect.DeepEqual(ids, tc.want) {
			t.Errorf("%s saw %v, want %v", tc.viewer, ids, tc.want)
		}
	}

	// Private DM ID cannot be probed via ListMail's `before` cursor either.
	if _, err := s.ListMail("demo", "gamma", "", false, "", dm.ID, 0); err == nil {
		t.Fatal("gamma paged with private dm id as before")
	} else {
		var ae *apierr.Error
		if !errors.As(err, &ae) || ae.Status != 404 {
			t.Errorf("non-visible before err = %v, want 404", err)
		}
	}

	// MarkMailRead rejects non-visible direct messages with 404 (not 403) and rolls back the batch.
	if _, err := s.MarkMailRead("demo", []string{board.ID, dm.ID}, "gamma", "agent"); err == nil {
		t.Fatal("gamma marked alpha->beta dm read")
	} else {
		var ae *apierr.Error
		if !errors.As(err, &ae) || ae.Status != 404 {
			t.Errorf("non-visible mark read err = %v, want 404", err)
		}
	}
	// Because the batch rolled back, board is still unread for gamma.
	unread, err := s.ListMail("demo", "gamma", "", true, "", "", 0)
	if err != nil || len(unread.Mail) != 1 || unread.Mail[0].ID != board.ID {
		t.Errorf("gamma unread after failed batch = %+v, err=%v", unread, err)
	}
}

func TestFeedbackMarksReturnedMailReadAtomicallyAndPeeksLeaveUnread(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.CreateSpace("demo", "Demo", "", "kai", "human"); err != nil {
		t.Fatal(err)
	}
	m1, err := s.SendMail("demo", "alpha", "first", nil, "kai", "human")
	if err != nil {
		t.Fatal(err)
	}

	// Peeking leaves mail unread and creates no cursor, but DOES record alpha as a participant.
	peek, err := s.Feedback("demo", "alpha", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(peek.Mail) != 1 || peek.Mail[0].ID != m1.ID || peek.Mail[0].Read {
		t.Fatalf("peek.Mail = %+v, want 1 unread", peek.Mail)
	}
	if !strings.Contains(peek.Summary, "1 unread message") {
		t.Errorf("summary = %q, want '1 unread message'", peek.Summary)
	}
	cursors, err := s.Cursors("demo")
	if err != nil || len(cursors) != 0 {
		t.Fatalf("cursors after peek = %+v, want empty", cursors)
	}

	// Legacy-shaped consuming read (ackMail=false) advances actor_cursor without marking mail read,
	// so pre-0.10.0 clients that ignore Feedback.Mail never silently lose unread mail.
	legacy, err := s.Feedback("demo", "alpha", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(legacy.Mail) != 1 || legacy.Mail[0].Read {
		t.Fatalf("legacy consuming feedback mail = %+v, want 1 still-unread", legacy.Mail)
	}
	cursors, err = s.Cursors("demo")
	if err != nil || len(cursors) != 1 || cursors[0].Actor != "alpha" {
		t.Fatalf("legacy read did not advance cursor: %+v", cursors)
	}

	// Peek with ackMail=true MUST still never mark mail read.
	peekAck, err := s.FeedbackAs("demo", "alpha", "agent", nil, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(peekAck.Mail) != 1 || peekAck.Mail[0].Read {
		t.Fatalf("peek with ackMail=true acked mail: %+v", peekAck.Mail)
	}

	// Overlapping consuming reads with ackMail=true must deliver m1 to exactly one caller.
	const readers = 16
	var wg sync.WaitGroup
	delivered := make([]int, readers)
	errs := make([]error, readers)
	start := make(chan struct{})
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			fb, err := s.FeedbackAs("demo", "alpha", "agent", nil, true, true)
			errs[idx] = err
			delivered[idx] = len(fb.Mail)
		}(i)
	}
	close(start)
	wg.Wait()
	total := 0
	for i := 0; i < readers; i++ {
		if errs[i] != nil {
			t.Fatalf("reader %d: %v", i, errs[i])
		}
		total += delivered[i]
	}
	if total != 1 {
		t.Fatalf("concurrent consuming reads delivered mail %d times, want exactly 1 (%v)", total, delivered)
	}

	// History remains available in ListMail with read=true.
	hist, err := s.ListMail("demo", "alpha", "agent", false, "", "", 0)
	if err != nil || len(hist.Mail) != 1 || !hist.Mail[0].Read || hist.Mail[0].ReadAt == nil {
		t.Errorf("history after consume = %+v, err=%v", hist, err)
	}
}

func TestNotifyMailWakesOnlyUnreadVisibleAndAvoidsPrivacyOracle(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.CreateSpace("demo", "Demo", "", "kai", "human"); err != nil {
		t.Fatal(err)
	}
	// reader-agent starts on the board by peeking only (never posted).
	if _, err := s.FeedbackAs("demo", "reader-agent", "agent", nil, false, false); err != nil {
		t.Fatal(err)
	}
	// beta also starts by reading.
	s.RecordParticipant("demo", "beta", "agent")

	// alpha sends a private DM to beta.
	if _, err := s.SendMail("demo", "beta", "secret for beta", nil, "alpha", "agent"); err != nil {
		t.Fatal(err)
	}

	// Privacy oracle check: gamma cannot see alpha->beta DM, so notifying beta must NOT fire.
	oracle, err := s.NotifyMail("demo", []string{"beta"}, "gamma", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if len(oracle.Notified) != 0 || !reflect.DeepEqual(oracle.Skipped, []string{"beta"}) || oracle.Notification != nil {
		t.Fatalf("privacy oracle leaked: %+v", oracle)
	}

	// alpha CAN notify beta (or '*') and only beta qualifies (reader-agent has no unread mail).
	res, err := s.NotifyMail("demo", []string{"*"}, "alpha", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Notified, []string{"beta"}) || res.Notification == nil {
		t.Fatalf("alpha notify '*' = %+v, want only beta", res)
	}
	// The emitted notification.sent event must carry ONLY {"to": [...]} (no mail reason/ids).
	space, _ := s.Space("demo")
	events, err := s.Events(space.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	last := events[len(events)-1]
	if last.Type != "notification.sent" || len(last.Payload) != 1 || last.Payload["to"] == nil {
		t.Fatalf("notification.sent payload = %+v, want only generic {to}", last.Payload)
	}

	// After beta consumes feedback with ackMail=true, alpha notifying beta again emits nothing.
	if _, err := s.FeedbackAs("demo", "beta", "agent", nil, true, true); err != nil {
		t.Fatal(err)
	}
	res2, err := s.NotifyMail("demo", []string{"beta"}, "alpha", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Notified) != 0 || res2.Notification != nil {
		t.Fatalf("notify after read = %+v, want no notification", res2)
	}

	// Board-wide mail wakes reader-agent (who started by reading) when '*' is notified.
	if _, err := s.SendMail("demo", "*", "for everyone", nil, "kai", "human"); err != nil {
		t.Fatal(err)
	}
	// beta reads it first; reader-agent does not.
	if _, err := s.FeedbackAs("demo", "beta", "agent", nil, true, true); err != nil {
		t.Fatal(err)
	}
	res3, err := s.NotifyMail("demo", []string{"*"}, "kai", "human")
	if err != nil {
		t.Fatal(err)
	}
	if !contains(res3.Notified, "reader-agent") || contains(res3.Notified, "beta") {
		t.Fatalf("board-wide notify = %+v, want reader-agent notified and beta skipped", res3)
	}
}

func TestParticipantsNeverExposeUnvisitedDMTargets(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.CreateSpace("demo", "Demo", "", "kai", "human"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SendMail("demo", "unvisited-agent", "hello", nil, "alpha", "agent"); err != nil {
		t.Fatal(err)
	}
	parts, err := s.Participants("demo")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range parts {
		if p.Actor == "unvisited-agent" {
			t.Fatalf("unvisited DM target leaked into Participants: %+v", parts)
		}
	}
}

func TestMailPaginationPastDefaultLimitAndLegacyFeedbackActors(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.CreateSpace("demo", "Demo", "", "kai", "human"); err != nil {
		t.Fatal(err)
	}
	const total = 215
	sentIDs := make([]string, 0, total)
	for i := 0; i < total; i++ {
		m, err := s.SendMail("demo", "*", "msg", nil, "kai", "human")
		if err != nil {
			t.Fatal(err)
		}
		sentIDs = append(sentIDs, m.ID)
	}

	// Default ListMail returns the latest 200 (indices 15..214) chronologically.
	latest, err := s.ListMail("demo", "beta", "agent", false, "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(latest.Mail) != 200 || !latest.HasMore || latest.NextBefore == nil {
		t.Fatalf("latest page = len:%d has_more:%v next:%v", len(latest.Mail), latest.HasMore, latest.NextBefore)
	}
	if latest.Mail[0].ID != sentIDs[15] || latest.Mail[199].ID != sentIDs[total-1] {
		t.Fatalf("latest bounds = [%s .. %s], want [%s .. %s]",
			latest.Mail[0].ID, latest.Mail[199].ID, sentIDs[15], sentIDs[total-1])
	}
	if *latest.NextBefore != sentIDs[15] {
		t.Fatalf("next_before = %s, want %s", *latest.NextBefore, sentIDs[15])
	}

	// Paging backwards with before=next_before returns the remaining oldest 15 (indices 0..14).
	older, err := s.ListMail("demo", "beta", "agent", false, "", *latest.NextBefore, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(older.Mail) != 15 || older.HasMore || older.NextBefore != nil {
		t.Fatalf("older page = len:%d has_more:%v next:%v", len(older.Mail), older.HasMore, older.NextBefore)
	}
	if older.Mail[0].ID != sentIDs[0] || older.Mail[14].ID != sentIDs[14] {
		t.Fatalf("older bounds = [%s .. %s], want [%s .. %s]",
			older.Mail[0].ID, older.Mail[14].ID, sentIDs[0], sentIDs[14])
	}

	// Legacy tokenless actor names (>64 chars or '*') remain accepted on Feedback.
	longLegacy := strings.Repeat("a", 80)
	for _, legacyActor := range []string{longLegacy, "*"} {
		fb, err := s.Feedback("demo", legacyActor, nil, false)
		if err != nil {
			t.Errorf("legacy Feedback(%q) failed: %v", legacyActor, err)
		}
		if len(fb.Mail) != total {
			t.Errorf("legacy Feedback(%q) saw %d unread board-wide mail, want %d", legacyActor, len(fb.Mail), total)
		}
	}
}
