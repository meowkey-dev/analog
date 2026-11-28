package store

import (
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/meowkey-dev/analog/internal/apierr"
)

// schemaV0 is schema.sql exactly as contract 0.8.0 shipped it, the shape every
// database created before user_version existed is in.
//
//go:embed testdata/schema.v0.sql
var schemaV0 string

// v0Database builds a database the way an 0.8.0 server left it: old CHECK,
// user_version 0, and some history in the log.
func v0Database(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "analog.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range []string{
		schemaV0,
		"INSERT INTO space (id, slug, title, seq, created_at)" +
			" VALUES ('s_1', 'demo', 'Demo', 2, '2026-08-28T10:00:00Z')",
		"INSERT INTO event (space_id, seq, ts, type, subject_id, actor, actor_kind, payload)" +
			" VALUES ('s_1', 1, '2026-08-28T10:00:00Z', 'space.created', 's_1', 'kai', 'human', NULL)," +
			" ('s_1', 2, '2026-08-28T10:01:00Z', 'card.created', 'c_1', 'kai', 'human', '{\"title\":\"A\"}')",
		"INSERT INTO actor_cursor (space_id, actor, seq) VALUES ('s_1', 'claude-code', 1)",
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	// The old schema really does reject the new event type: this is the database
	// the migration exists for.
	_, err = db.Exec("INSERT INTO event (space_id, seq, ts, type, subject_id, actor," +
		" actor_kind) VALUES ('s_1', 3, 'x', 'notification.sent', 'n_1', 'kai', 'human')")
	if err == nil {
		t.Fatal("the v0 schema accepted notification.sent; the fixture is wrong")
	}
	return path
}

func schemaOf(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	rows, err := db.Query("SELECT type || ':' || name, coalesce(sql, '') FROM sqlite_master" +
		" WHERE name NOT LIKE 'sqlite_%'")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, ddl string
		if err := rows.Scan(&name, &ddl); err != nil {
			t.Fatal(err)
		}
		out[name] = ddl
	}
	return out
}

func userVersion(t *testing.T, db *sql.DB) int {
	t.Helper()
	var v int
	if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestAFreshDatabaseStartsAtTheLatestSchemaVersion(t *testing.T) {
	s := newTestStore(t)
	if got := userVersion(t, s.read); got != SchemaVersion() {
		t.Errorf("user_version = %d, want %d: schema.sql and the migrations disagree",
			got, SchemaVersion())
	}
}

func TestAnOlderDatabaseIsMigratedInPlace(t *testing.T) {
	path := v0Database(t)
	s, err := Open(path, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if got := userVersion(t, s.read); got != SchemaVersion() {
		t.Errorf("user_version = %d after migrating, want %d", got, SchemaVersion())
	}
	// History survives the table rebuild, seq and payload intact.
	events, err := s.Events("s_1", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[1].Type != "card.created" ||
		events[1].Payload["title"] != "A" {
		t.Fatalf("events after migrating = %+v", events)
	}
	// So does everything else, including the space's seq.
	f, err := s.Feedback("demo", "claude-code", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if f.Cursor != 2 {
		t.Errorf("cursor = %d, want 2", f.Cursor)
	}

	// The point of it: the new event type is now writable, and continues the log.
	n, err := s.Notify("demo", []string{"claude-code"}, "kai", "human")
	if err != nil {
		t.Fatalf("notify on a migrated database: %v", err)
	}
	if n.Seq != 3 {
		t.Errorf("seq = %d, want 3", n.Seq)
	}

	// And it is indistinguishable from a database created at this version.
	fresh := newTestStore(t)
	if got, want := schemaOf(t, s.read), schemaOf(t, fresh.read); !reflect.DeepEqual(got, want) {
		t.Errorf("migrated schema differs from a fresh one:\n got %v\nwant %v", got, want)
	}
}

func TestReopeningAMigratedDatabaseIsANoOp(t *testing.T) {
	path := v0Database(t)
	for i := 0; i < 2; i++ {
		s, err := Open(path, t.TempDir())
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		s.Close()
	}
}

func TestADatabaseFromANewerBuildIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "analog.db")
	s, err := Open(path, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.write.Exec("PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(path, t.TempDir()); err == nil ||
		!strings.Contains(err.Error(), "newer") {
		t.Errorf("err = %v, want a refusal naming the newer schema", err)
	}
}

// --- notify ---------------------------------------------------------------------

func notifySpace(t *testing.T) *Store {
	t.Helper()
	s := newTestStore(t)
	if _, err := s.CreateSpace("demo", "Demo", "", "kai", "human"); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestNotifyRecordsOneEventAndPublishesIt(t *testing.T) {
	s := notifySpace(t)
	var published []Event
	s.SetPublisher(func(_ string, e Event) { published = append(published, e) })

	n, err := s.Notify("demo", []string{"alpha", "beta", "alpha"}, "kai", "human")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(n.ID, "n_") || !reflect.DeepEqual(n.To, []string{"alpha", "beta"}) {
		t.Errorf("notification = %+v; want an n_ id and repeats dropped in order", n)
	}
	if len(published) != 1 || published[0].Type != "notification.sent" ||
		published[0].SubjectID != n.ID || published[0].Seq != n.Seq {
		t.Fatalf("published = %+v", published)
	}
	// Durable: the log holds it, with the recipients as its payload.
	page, err := s.ListEvents("demo", n.Seq-1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Events) != 1 || page.Events[0].Type != "notification.sent" ||
		!reflect.DeepEqual(stringsOf(page.Events[0].Payload["to"]), n.To) {
		t.Errorf("stored = %+v", page.Events)
	}
}

func TestNotifyRejectsBadRecipients(t *testing.T) {
	s := notifySpace(t)
	long := strings.Repeat("x", 65)
	many := make([]string, MaxRecipients+1)
	for i := range many {
		many[i] = "agent-" + string(rune('a'+i%26)) + strings.Repeat("z", i/26)
	}
	// The bound is on entries as sent, repeats included, the way maxItems counts.
	repeated := make([]string, MaxRecipients+1)
	for i := range repeated {
		repeated[i] = "alpha"
	}
	for name, to := range map[string][]string{
		"none": nil, "empty name": {""}, "too long": {long},
		"self": {"alpha", "kai"}, "too many": many, "too many, all repeats": repeated,
	} {
		_, err := s.Notify("demo", to, "kai", "human")
		var e *apierr.Error
		if !errors.As(err, &e) || e.Code != "validation_failed" {
			t.Errorf("%s: err = %v, want validation_failed", name, err)
		}
	}
	if _, err := s.Notify("demo", repeated[:MaxRecipients], "kai", "human"); err != nil {
		t.Errorf("exactly %d entries must be accepted: %v", MaxRecipients, err)
	}
	// A rejected notify writes nothing: only the one accepted above landed.
	f, err := s.Feedback("demo", "alpha", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if f.Cursor != 2 {
		t.Errorf("seq = %d, want 2: space.created and the one accepted notify", f.Cursor)
	}
}

func TestNotifyOnAnUnknownSpaceIs404(t *testing.T) {
	s := newTestStore(t)
	_, err := s.Notify("nope", []string{"alpha"}, "kai", "human")
	var e *apierr.Error
	if !errors.As(err, &e) || e.Status != 404 {
		t.Errorf("err = %v, want 404", err)
	}
}

func TestFeedbackDeliversANotificationOnceAndOnlyToItsRecipients(t *testing.T) {
	s := notifySpace(t)
	sent, err := s.Notify("demo", []string{"alpha", "gamma"}, "kai", "human")
	if err != nil {
		t.Fatal(err)
	}

	alpha, err := s.Feedback("demo", "alpha", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(alpha.Notifications) != 1 || alpha.Notifications[0].ID != sent.ID {
		t.Fatalf("alpha's notifications = %+v", alpha.Notifications)
	}
	got := alpha.Notifications[0]
	if got.Actor != "kai" || got.ActorKind != "human" || got.Seq != sent.Seq ||
		got.SentAt != sent.SentAt || !reflect.DeepEqual(got.To, []string{"alpha", "gamma"}) {
		t.Errorf("delivered %+v, want it to match what was sent, %+v", got, sent)
	}
	if !strings.HasPrefix(alpha.Summary, "1 notification from kai") {
		t.Errorf("summary = %q, want the notification first", alpha.Summary)
	}

	// Once: the cursor moved past it.
	again, err := s.Feedback("demo", "alpha", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Notifications) != 0 || again.Summary != "" {
		t.Errorf("second read = %+v, want nothing", again)
	}

	// Only to recipients: beta was not named.
	beta, err := s.Feedback("demo", "beta", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(beta.Notifications) != 0 || beta.Summary != "" {
		t.Errorf("beta = %+v, want nothing", beta)
	}

	// And never to the sender, by the own-event rule.
	kai, err := s.Feedback("demo", "kai", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(kai.Notifications) != 0 {
		t.Errorf("the sender read its own notification back: %+v", kai.Notifications)
	}
}

func TestCursorsReportWhatEachActorHasRead(t *testing.T) {
	s := notifySpace(t)
	if got, err := s.Cursors("demo"); err != nil || len(got) != 0 {
		t.Fatalf("cursors = %v, %v; want none before anyone reads", got, err)
	}
	sent, err := s.Notify("demo", []string{"alpha", "beta"}, "kai", "human")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Feedback("demo", "beta", nil, false); err != nil { // a peek
		t.Fatal(err)
	}
	if _, err := s.Feedback("demo", "alpha", nil, true); err != nil {
		t.Fatal(err)
	}
	got, err := s.Cursors("demo")
	if err != nil {
		t.Fatal(err)
	}
	if want := []Cursor{{Actor: "alpha", Seq: sent.Seq}}; !reflect.DeepEqual(got, want) {
		t.Errorf("cursors = %+v, want %+v: a peek is not a read", got, want)
	}
}

func TestSummarizeNamesEachSenderOnce(t *testing.T) {
	f := Feedback{Notifications: []Notification{
		{Actor: "kai"}, {Actor: "codex"}, {Actor: "kai"}}}
	if got, want := Summarize(f), "3 notifications from kai and codex."; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
}

// TestConcurrentReadsDeliverEachNotificationExactlyOnce is the overlap the cursor
// claim has to survive: notifies landing while several consuming reads by the same
// actor run at once. Every notification must arrive exactly once across all of
// them, never with a seq past the cursor its read reported, and the cursor must
// never move backwards.
func TestConcurrentReadsDeliverEachNotificationExactlyOnce(t *testing.T) {
	s := notifySpace(t)
	const notifies, readers = 60, 4

	var mu sync.Mutex
	delivered := map[string]int{}
	var problems []string
	record := func(f Feedback, last *int64) {
		mu.Lock()
		defer mu.Unlock()
		if f.Cursor < *last {
			problems = append(problems, fmt.Sprintf("cursor went back %d -> %d", *last, f.Cursor))
		}
		*last = f.Cursor
		for _, n := range f.Notifications {
			delivered[n.ID]++
			if n.Seq > f.Cursor {
				problems = append(problems,
					fmt.Sprintf("%s has seq %d past its read's cursor %d", n.ID, n.Seq, f.Cursor))
			}
		}
	}

	var sent []string
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < notifies; i++ {
			n, err := s.Notify("demo", []string{"alpha"}, "kai", "human")
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			sent = append(sent, n.ID)
			mu.Unlock()
		}
	}()
	stop := make(chan struct{})
	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var last int64
			for {
				select {
				case <-stop:
					return
				default:
				}
				f, err := s.Feedback("demo", "alpha", nil, true)
				if err != nil {
					t.Error(err)
					return
				}
				record(f, &last)
			}
		}()
	}
	// Let the readers overlap the whole run of notifies, then drain.
	for {
		mu.Lock()
		done := len(sent) == notifies
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(stop)
	wg.Wait()
	var last int64
	final, err := s.Feedback("demo", "alpha", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	record(final, &last)

	for _, p := range problems {
		t.Error(p)
	}
	for _, id := range sent {
		if delivered[id] != 1 {
			t.Errorf("%s delivered %d times, want exactly once", id, delivered[id])
		}
	}
}

// The review's reproduction: one notification, then many consuming reads by its
// recipient at once. Exactly one of them may return it.
func TestOverlappingConsumingReadsClaimANotificationOnce(t *testing.T) {
	s := notifySpace(t)
	if _, err := s.Notify("demo", []string{"alpha"}, "kai", "human"); err != nil {
		t.Fatal(err)
	}
	const readers = 32
	var wg sync.WaitGroup
	var mu sync.Mutex
	deliveries := 0
	start := make(chan struct{})
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			f, err := s.Feedback("demo", "alpha", nil, true)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			deliveries += len(f.Notifications)
			mu.Unlock()
		}()
	}
	close(start)
	wg.Wait()
	if deliveries != 1 {
		t.Errorf("%d overlapping reads delivered it %d times, want once", readers, deliveries)
	}
}
