// Contract 0.10.0 — per-board mailbox (#133).
//
// Exercises all mailbox & participant endpoints over HTTP:
//   - POST/GET /spaces/{slug}/mail (direct and '*' board-wide, optional same-board card links)
//   - POST /spaces/{slug}/mail/read (explicit ack, 404 isolation for private DMs, no cursor move)
//   - POST /spaces/{slug}/mail/notify (wakes only recipients with unread caller-visible mail)
//   - GET /spaces/{slug}/participants (includes reader-only actors, hides unvisited DM targets)
//   - Feedback.mail consumption vs peek, zero event/SSE leakage on send, auth isolation,
//     and in-place migration of pre-0.10.0 databases.
package conformance

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sendMail(t *testing.T, s *server, slug string, from url.Values, body map[string]any, headers ...map[string]string) *response {
	t.Helper()
	return s.post(t, "/api/spaces/"+slug+"/mail", from, body, headers...)
}

func TestMail_DirectBoardWideCardLinksAndNoEvents(t *testing.T) {
	s := startServer(t)
	makeSpace(t, s, "demo", "Demo", "")
	makeSpace(t, s, "other", "Other", "")
	card := oneCard(t, s, "demo")
	otherCard := oneCard(t, s, "other")

	beforeSeq := num(t, s.get(t, "/api/spaces/demo", nil).obj()["seq"])

	// Direct mail with same-space card link.
	r := sendMail(t, s, "demo", agentP(), map[string]any{
		"to": "codex", "body": "check this card", "card_id": card["id"],
	})
	if r.status != 201 {
		t.Fatalf("send direct mail: %d %s", r.status, r.str())
	}
	assertValid(t, r.body, "Mail", false)
	dm := r.obj()
	if !strings.HasPrefix(asStr(dm["id"]), "msg_") || asStr(dm["to"]) != "codex" ||
		asStr(dm["card_id"]) != asStr(card["id"]) || asStr(dm["card_title"]) == "" || !asBool(dm["read"]) {
		t.Fatalf("unexpected dm: %s", canonical(dm))
	}

	// Board-wide mail without card link.
	r2 := sendMail(t, s, "demo", humanP(), map[string]any{
		"to": "*", "body": "all hands note",
	})
	if r2.status != 201 {
		t.Fatalf("send board mail: %d %s", r2.status, r2.str())
	}
	assertValid(t, r2.body, "Mail", false)
	board := r2.obj()

	// Cross-space card link is 404.
	if bad := sendMail(t, s, "demo", agentP(), map[string]any{
		"to": "codex", "body": "bad card", "card_id": otherCard["id"],
	}); bad.status != 404 {
		t.Errorf("cross-space card_id = %d %s, want 404", bad.status, bad.str())
	}
	// Self-mail, empty body, and '*' actor are 400.
	if bad := sendMail(t, s, "demo", agentP(), map[string]any{
		"to": "claude-code", "body": "to myself",
	}); bad.status != 400 {
		t.Errorf("self-mail = %d, want 400", bad.status)
	}
	if bad := sendMail(t, s, "demo", agentP(), map[string]any{
		"to": "codex", "body": "   ",
	}); bad.status != 400 {
		t.Errorf("blank body = %d, want 400", bad.status)
	}

	// Sending mail must NOT advance space.seq or append any event to /events.
	afterSeq := num(t, s.get(t, "/api/spaces/demo", nil).obj()["seq"])
	if afterSeq != beforeSeq {
		t.Errorf("space.seq moved from %v to %v on sendMail", beforeSeq, afterSeq)
	}
	events := asArr(s.get(t, "/api/spaces/demo/events", params("since", "0")).obj()["events"])
	for _, raw := range events {
		ev := asMap(raw)
		if asStr(ev["subject_id"]) == asStr(dm["id"]) || asStr(ev["subject_id"]) == asStr(board["id"]) {
			t.Errorf("mail leaked into /events: %s", canonical(ev))
		}
	}

	// Visibility: codex sees dm + board; claude-code sees dm + board; human and gamma see only board.
	for actor, wantCount := range map[string]int{
		"codex": 2, "claude-code": 2, "human": 1, "gamma": 1,
	} {
		list := s.get(t, "/api/spaces/demo/mail", params("actor", actor))
		if list.status != 200 {
			t.Fatalf("listMail(%s): %d %s", actor, list.status, list.str())
		}
		assertValid(t, list.body, "MailPage", false)
		if got := len(asArr(list.obj()["mail"])); got != wantCount {
			t.Errorf("listMail(%s) = %d items, want %d (%s)", actor, got, wantCount, list.str())
		}
	}

	// Third actor cannot probe private DM id via `before`.
	if probe := s.get(t, "/api/spaces/demo/mail", params("actor", "gamma", "before", asStr(dm["id"]))); probe.status != 404 {
		t.Errorf("gamma probing dm via before = %d %s, want 404", probe.status, probe.str())
	}

	// Filter by card_id.
	byCard := s.get(t, "/api/spaces/demo/mail", params("actor", "codex", "card_id", asStr(card["id"])))
	items := asArr(byCard.obj()["mail"])
	if len(items) != 1 || asStr(asMap(items[0])["id"]) != asStr(dm["id"]) {
		t.Errorf("card_id filter = %s", byCard.str())
	}
}

func TestMail_FeedbackConsumptionPeekHistoryAndExplicitAck(t *testing.T) {
	s := startServer(t)
	makeSpace(t, s, "demo", "Demo", "")

	dm := sendMail(t, s, "demo", humanP(), map[string]any{"to": "codex", "body": "dm"}).obj()
	board := sendMail(t, s, "demo", humanP(), map[string]any{"to": "*", "body": "all"}).obj()

	// Peek feedback leaves mail unread and creates no cursor.
	peek := feedback(t, s, "codex", "advance", "false")
	assertValid(t, peek, "Feedback", false)
	if len(asArr(peek["mail"])) != 2 {
		t.Fatalf("peek mail = %s, want 2", canonical(peek["mail"]))
	}
	if !strings.Contains(asStr(peek["summary"]), "2 unread messages") {
		t.Errorf("peek summary = %q", peek["summary"])
	}
	if len(s.get(t, "/api/spaces/demo/cursors", nil).arr()) != 0 {
		t.Error("peek created a cursor")
	}

	// Reader-only participant IS visible in /participants without creating a cursor.
	parts := s.get(t, "/api/spaces/demo/participants", nil)
	assertValid(t, parts.body, "Participant", true)
	foundCodex := false
	for _, p := range parts.arr() {
		if asStr(asMap(p)["actor"]) == "codex" {
			foundCodex = true
		}
	}
	if !foundCodex {
		t.Errorf("reader-only codex missing from /participants: %s", parts.str())
	}

	// Peek with ack_mail=true must STILL leave mail unread and create no cursor.
	peekAck := feedback(t, s, "codex", "advance", "false", "ack_mail", "true")
	if len(asArr(peekAck["mail"])) != 2 || asBool(asMap(asArr(peekAck["mail"])[0])["read"]) {
		t.Fatalf("peek with ack_mail=true acked mail: %s", canonical(peekAck["mail"]))
	}
	if len(s.get(t, "/api/spaces/demo/cursors", nil).arr()) != 0 {
		t.Error("peek with ack_mail=true created a cursor")
	}

	// Legacy 0.8/0.9-shaped request (advance=true without ack_mail): advances actor_cursor
	// normally, but leaves unread mail UNREAD so older clients never silently drop mail.
	legacy := feedback(t, s, "codex")
	if len(asArr(legacy["mail"])) != 2 || asBool(asMap(asArr(legacy["mail"])[0])["read"]) {
		t.Fatalf("legacy consuming feedback unexpectedly acked mail: %s", canonical(legacy["mail"]))
	}
	if len(s.get(t, "/api/spaces/demo/cursors", nil).arr()) != 1 {
		t.Error("legacy consuming feedback did not advance cursor")
	}

	// Modern 0.10.0 consuming feedback (advance=true&ack_mail=true) marks returned mail read;
	// next read returns mail: [].
	consumed := feedback(t, s, "codex", "ack_mail", "true")
	if len(asArr(consumed["mail"])) != 2 || !asBool(asMap(asArr(consumed["mail"])[0])["read"]) {
		t.Fatalf("consumed mail = %s, want 2 marked read", canonical(consumed["mail"]))
	}
	again := feedback(t, s, "codex", "ack_mail", "true")
	if len(asArr(again["mail"])) != 0 {
		t.Fatalf("mail redelivered after consuming feedback with ack_mail=true: %s", canonical(again["mail"]))
	}

	// Full history stays available in GET /mail with read=true.
	hist := asArr(s.get(t, "/api/spaces/demo/mail", params("actor", "codex")).obj()["mail"])
	if len(hist) != 2 || !asBool(asMap(hist[0])["read"]) || !asBool(asMap(hist[1])["read"]) {
		t.Errorf("history = %s, want 2 read messages", canonical(hist))
	}

	// Explicit POST /mail/read acknowledges board for gamma without advancing gamma's cursor,
	// and rejects non-visible dm with 404 (not 403).
	gammaP := params("actor", "gamma", "actor_kind", "agent")
	if bad := s.post(t, "/api/spaces/demo/mail/read", gammaP,
		map[string]any{"mail_ids": []any{dm["id"]}}); bad.status != 404 {
		t.Errorf("gamma marking private dm read = %d %s, want 404", bad.status, bad.str())
	}
	ack := s.post(t, "/api/spaces/demo/mail/read", gammaP,
		map[string]any{"mail_ids": []any{board["id"]}})
	if ack.status != 200 {
		t.Fatalf("markMailRead: %d %s", ack.status, ack.str())
	}
	for _, c := range s.get(t, "/api/spaces/demo/cursors", nil).arr() {
		if asStr(asMap(c)["actor"]) == "gamma" {
			t.Errorf("markMailRead moved gamma's feedback cursor: %s", canonical(c))
		}
	}
	if unread := asArr(s.get(t, "/api/spaces/demo/mail", params("actor", "gamma", "unread", "true")).obj()["mail"]); len(unread) != 0 {
		t.Errorf("gamma still has unread mail after markMailRead: %s", canonical(unread))
	}
}

func TestMail_NotifyWakesOnlyUnreadAndEnforcesAuthIsolation(t *testing.T) {
	s := startServer(t, withTokens(
		[2]string{"kai", "human"},
		[2]string{"alpha", "agent"},
		[2]string{"beta", "agent"},
		[2]string{"gamma", "agent"},
	))
	kaiP := params("actor", "kai", "actor_kind", "human")
	alphaP := params("actor", "alpha", "actor_kind", "agent")
	betaP := params("actor", "beta", "actor_kind", "agent")
	gammaP := params("actor", "gamma", "actor_kind", "agent")

	s.post(t, "/api/spaces", kaiP, map[string]any{"slug": "demo", "title": "Demo"}, bearer(s, "kai"))

	// beta starts on the board purely by reading /canvas (authenticated).
	if r := s.get(t, "/api/spaces/demo/canvas", nil, bearer(s, "beta")); r.status != 200 {
		t.Fatalf("beta read canvas: %d", r.status)
	}
	// gamma starts by peeking /mail.
	if r := s.get(t, "/api/spaces/demo/mail", params("actor", "gamma"), bearer(s, "gamma")); r.status != 200 {
		t.Fatalf("gamma list mail: %d", r.status)
	}

	// Token mismatch on GET /mail is 403.
	if r := s.get(t, "/api/spaces/demo/mail", params("actor", "beta"), bearer(s, "gamma")); r.status != 403 {
		t.Errorf("gamma reading beta's mail = %d, want 403", r.status)
	}

	// alpha sends a private DM to beta.
	dm := sendMail(t, s, "demo", alphaP, map[string]any{"to": "beta", "body": "top secret"}, bearer(s, "alpha")).obj()

	// gamma cannot see alpha->beta DM via GET /mail or feedback, and cannot probe it via mail/notify or before.
	if got := asArr(s.get(t, "/api/spaces/demo/mail", params("actor", "gamma"), bearer(s, "gamma")).obj()["mail"]); len(got) != 0 {
		t.Errorf("gamma saw private DM: %s", canonical(got))
	}
	if got := s.get(t, "/api/spaces/demo/mail", params("actor", "gamma", "before", asStr(dm["id"])), bearer(s, "gamma")); got.status != 404 {
		t.Errorf("gamma probing private DM via before = %d, want 404", got.status)
	}
	// kai (human) also cannot see alpha->beta DM (strict sender/recipient visibility).
	if got := asArr(s.get(t, "/api/spaces/demo/mail", params("actor", "kai"), bearer(s, "kai")).obj()["mail"]); len(got) != 0 {
		t.Errorf("kai saw private agent-to-agent DM: %s", canonical(got))
	}
	probe := s.post(t, "/api/spaces/demo/mail/notify", gammaP, map[string]any{"to": []any{"beta"}}, bearer(s, "gamma"))
	if probe.status != 200 {
		t.Fatalf("probe mail/notify: %d %s", probe.status, probe.str())
	}
	assertValid(t, probe.body, "MailNotifyResult", false)
	if len(asArr(probe.obj()["notified"])) != 0 || probe.obj()["notification"] != nil {
		t.Fatalf("gamma probed beta's private DM via mail/notify: %s", probe.str())
	}

	// alpha calls mail/notify with "*": only beta is notified (kai and gamma have no unread mail).
	res := s.post(t, "/api/spaces/demo/mail/notify", alphaP, map[string]any{"to": []any{"*"}}, bearer(s, "alpha"))
	if res.status != 200 {
		t.Fatalf("alpha mail/notify: %d %s", res.status, res.str())
	}
	assertValid(t, res.body, "MailNotifyResult", false)
	assertJSONEq(t, "notified", jlit(t, `["beta"]`), res.obj()["notified"])
	if res.obj()["notification"] == nil {
		t.Fatal("expected non-null notification")
	}

	// Emitted notification.sent event must carry ONLY generic {"to": ["beta"]} — no mail reason/ids/body.
	evLog := asArr(s.get(t, "/api/spaces/demo/events", nil, bearer(s, "kai")).obj()["events"])
	lastEv := asMap(evLog[len(evLog)-1])
	if asStr(lastEv["type"]) != "notification.sent" {
		t.Fatalf("last event = %s, want notification.sent", canonical(lastEv))
	}
	assertJSONEq(t, "notification.sent payload", jlit(t, `{"to": ["beta"]}`), lastEv["payload"])

	// beta gets both the notification and the DM in consuming feedback with ack_mail=true; gamma gets neither.
	betaFB := s.get(t, "/api/spaces/demo/feedback", params("actor", "beta", "ack_mail", "true"), bearer(s, "beta")).obj()
	if len(asArr(betaFB["notifications"])) != 1 || len(asArr(betaFB["mail"])) != 1 ||
		asStr(asMap(asArr(betaFB["mail"])[0])["id"]) != asStr(dm["id"]) {
		t.Fatalf("beta feedback = %s", canonical(betaFB))
	}
	gammaFB := s.get(t, "/api/spaces/demo/feedback", params("actor", "gamma", "ack_mail", "true"), bearer(s, "gamma")).obj()
	if len(asArr(gammaFB["notifications"])) != 0 || len(asArr(gammaFB["mail"])) != 0 {
		t.Fatalf("gamma feedback = %s, want empty", canonical(gammaFB))
	}

	// After beta read the DM, alpha notifying beta again emits NO event.
	beforeEvents := len(asArr(s.get(t, "/api/spaces/demo/events", nil, bearer(s, "kai")).obj()["events"]))
	res2 := s.post(t, "/api/spaces/demo/mail/notify", alphaP, map[string]any{"to": []any{"beta"}}, bearer(s, "alpha"))
	if len(asArr(res2.obj()["notified"])) != 0 || res2.obj()["notification"] != nil {
		t.Fatalf("mail/notify after read = %s", res2.str())
	}
	afterEvents := len(asArr(s.get(t, "/api/spaces/demo/events", nil, bearer(s, "kai")).obj()["events"]))
	if afterEvents != beforeEvents {
		t.Errorf("empty mail/notify emitted %d events", afterEvents-beforeEvents)
	}

	// Existing POST /notify for comments STILL wakes beta even with zero unread mail.
	commentNote := s.post(t, "/api/spaces/demo/notify", kaiP, map[string]any{"to": []any{"beta"}}, bearer(s, "kai"))
	if commentNote.status != 201 {
		t.Fatalf("POST /notify: %d %s", commentNote.status, commentNote.str())
	}
	betaFB2 := s.get(t, "/api/spaces/demo/feedback", params("actor", "beta"), bearer(s, "beta")).obj()
	if len(asArr(betaFB2["notifications"])) != 1 {
		t.Errorf("existing comment notify failed to reach beta: %s", canonical(betaFB2))
	}
	_ = betaP
}

func TestMail_OldDatabaseMigratesOnServerStart(t *testing.T) {
	// Build a pre-0.9.0 (v0) database on disk and start bin/analog-server against it.
	rawSchema, err := os.ReadFile(filepath.Join(repoRoot, "internal", "store", "testdata", "schema.v0.sql"))
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "analog.db")
	db, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		string(rawSchema),
		"INSERT INTO space (id, slug, title, seq, created_at) VALUES ('s_old', 'legacy', 'Legacy', 1, '2026-08-28T10:00:00Z')",
		"INSERT INTO event (space_id, seq, ts, type, subject_id, actor, actor_kind, payload)" +
			" VALUES ('s_old', 1, '2026-08-28T10:00:00Z', 'space.created', 's_old', 'kai', 'human', NULL)",
		"INSERT INTO actor_cursor (space_id, actor, seq) VALUES ('s_old', 'reader', 1)",
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()

	s := startServer(t, withEnv("ANALOG_DB="+dbPath))
	// Migrated space is intact and backfilled participants include kai and reader.
	parts := s.get(t, "/api/spaces/legacy/participants", nil)
	if parts.status != 200 || len(parts.arr()) != 2 {
		t.Fatalf("participants on migrated DB = %d %s, want 2", parts.status, parts.str())
	}

	// Send board-wide mail and notify '*' -> wakes reader over SSE!
	_, reader := openStream(t, s.base, "legacy", "1")
	sent := sendMail(t, s, "legacy", params("actor", "kai", "actor_kind", "human"),
		map[string]any{"to": "*", "body": "after upgrade"})
	if sent.status != 201 {
		t.Fatalf("sendMail on migrated DB: %d %s", sent.status, sent.str())
	}
	go func() {
		time.Sleep(150 * time.Millisecond)
		s.post(t, "/api/spaces/legacy/mail/notify",
			params("actor", "kai", "actor_kind", "human"),
			map[string]any{"to": []any{"*"}})
	}()
	frames := readFrames(t, reader, 1)
	if len(frames) != 1 || frames[0].event != "notification.sent" {
		t.Fatalf("frames = %+v, want notification.sent", frames)
	}
	assertJSONEq(t, "payload", jlit(t, `{"to": ["reader"]}`), frames[0].data["payload"])
}

func TestMail_PaginationPastDefaultLimitAndLegacyFeedbackCompatibility(t *testing.T) {
	s := startServer(t)
	makeSpace(t, s, "demo", "Demo", "")

	// Send 205 board-wide messages (past the default limit of 200).
	const total = 205
	sentIDs := make([]string, 0, total)
	for i := 0; i < total; i++ {
		r := sendMail(t, s, "demo", humanP(), map[string]any{"to": "*", "body": "message"})
		if r.status != 201 {
			t.Fatalf("send %d: %d %s", i, r.status, r.str())
		}
		sentIDs = append(sentIDs, asStr(r.obj()["id"]))
	}

	// Default GET /mail returns the latest 200 messages chronologically (indices 5..204),
	// so new messages are never hidden past the default limit.
	p1 := s.get(t, "/api/spaces/demo/mail", params("actor", "codex"))
	if p1.status != 200 {
		t.Fatalf("page 1: %d %s", p1.status, p1.str())
	}
	assertValid(t, p1.body, "MailPage", false)
	items1 := asArr(p1.obj()["mail"])
	if len(items1) != 200 || !asBool(p1.obj()["has_more"]) || asStr(p1.obj()["next_before"]) != sentIDs[5] {
		t.Fatalf("page 1 meta = len:%d has_more:%v next_before:%v",
			len(items1), p1.obj()["has_more"], p1.obj()["next_before"])
	}
	if asStr(asMap(items1[0])["id"]) != sentIDs[5] || asStr(asMap(items1[199])["id"]) != sentIDs[total-1] {
		t.Errorf("page 1 bounds = [%v .. %v], want [%s .. %s]",
			asMap(items1[0])["id"], asMap(items1[199])["id"], sentIDs[5], sentIDs[total-1])
	}

	// Paging backwards with before=next_before returns the oldest 5 messages (indices 0..4).
	p2 := s.get(t, "/api/spaces/demo/mail", params("actor", "codex", "before", sentIDs[5]))
	if p2.status != 200 {
		t.Fatalf("page 2: %d %s", p2.status, p2.str())
	}
	assertValid(t, p2.body, "MailPage", false)
	items2 := asArr(p2.obj()["mail"])
	if len(items2) != 5 || asBool(p2.obj()["has_more"]) || p2.obj()["next_before"] != nil {
		t.Fatalf("page 2 meta = len:%d has_more:%v next_before:%v",
			len(items2), p2.obj()["has_more"], p2.obj()["next_before"])
	}
	if asStr(asMap(items2[0])["id"]) != sentIDs[0] || asStr(asMap(items2[4])["id"]) != sentIDs[4] {
		t.Errorf("page 2 bounds = [%v .. %v], want [%s .. %s]",
			asMap(items2[0])["id"], asMap(items2[4])["id"], sentIDs[0], sentIDs[4])
	}

	// Legacy tokenless actor names (>64 chars) stay accepted on GET /feedback.
	legacy := strings.Repeat("legacy-actor-", 6)
	r := s.get(t, "/api/spaces/demo/feedback", params("actor", legacy, "advance", "false"))
	if r.status != 200 || len(asArr(r.obj()["mail"])) != total {
		t.Errorf("legacy feedback = %d len=%d, want 200 with %d unread",
			r.status, len(asArr(r.obj()["mail"])), total)
	}

	// Single POST /mail/read past MaxMailReadIDs (200) is rejected with 400, while chunked
	// batches of <=200 mark all 205 read cleanly.
	allAny := make([]any, total)
	for i, id := range sentIDs {
		allAny[i] = id
	}
	codexP := params("actor", "codex", "actor_kind", "agent")
	if tooBig := s.post(t, "/api/spaces/demo/mail/read", codexP, map[string]any{"mail_ids": allAny}); tooBig.status != 400 {
		t.Errorf("205 mail_ids in one markMailRead = %d, want 400", tooBig.status)
	}
	for start := 0; start < total; start += 200 {
		end := start + 200
		if end > total {
			end = total
		}
		if batch := s.post(t, "/api/spaces/demo/mail/read", codexP, map[string]any{"mail_ids": allAny[start:end]}); batch.status != 200 {
			t.Fatalf("chunk [%d:%d] markMailRead = %d %s", start, end, batch.status, batch.str())
		}
	}
	if rem := asArr(s.get(t, "/api/spaces/demo/mail", params("actor", "codex", "unread", "true")).obj()["mail"]); len(rem) != 0 {
		t.Errorf("unread remaining after chunked markMailRead = %d, want 0", len(rem))
	}
}
