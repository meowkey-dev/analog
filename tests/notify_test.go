// Contract 0.9.0 — notify (#126): an explicit, addressed "look now".
//
// What is pinned here: it is durable (one notification.sent event), addressed (only
// the named actors receive it, each once, through `notifications` in feedback),
// pushed (the event reaches the stream live, which is what wakes a waiting agent),
// and inert towards comments (an open one is still returned on every read).
package conformance

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func notifySpace(t *testing.T) *server {
	t.Helper()
	s := startServer(t)
	makeSpace(t, s, "demo", "Demo", "")
	return s
}

func notify(t *testing.T, s *server, from url.Values, to ...string) *response {
	t.Helper()
	return s.post(t, "/api/spaces/demo/notify", from, map[string]any{"to": to})
}

func TestNotify_CreatesOneDurableEvent(t *testing.T) {
	s := notifySpace(t)
	r := notify(t, s, humanP(), "claude-code", "codex")
	if r.status != 201 {
		t.Fatalf("notify: %d %s", r.status, r.str())
	}
	assertValid(t, r.body, "Notification", false)
	sent := r.obj()
	if !strings.HasPrefix(asStr(sent["id"]), "n_") {
		t.Errorf("id = %v, want an n_ id", sent["id"])
	}
	if asStr(sent["actor"]) != "human" || asStr(sent["actor_kind"]) != "human" {
		t.Errorf("attribution = %v/%v", sent["actor"], sent["actor_kind"])
	}

	log := asArr(s.get(t, "/api/spaces/demo/events", params("since", "1")).obj()["events"])
	if len(log) != 1 {
		t.Fatalf("notify emitted %d events, want exactly one", len(log))
	}
	event := asMap(log[0])
	assertValid(t, event, "Event", false)
	if asStr(event["type"]) != "notification.sent" ||
		asStr(event["subject_id"]) != asStr(sent["id"]) ||
		num(t, event["seq"]) != num(t, sent["seq"]) {
		t.Errorf("event = %s, want notification.sent for %v", canonical(event), sent["id"])
	}
	assertJSONEq(t, "payload", jlit(t, `{"to": ["claude-code", "codex"]}`), event["payload"])
}

func TestNotify_DropsRepeatedRecipients(t *testing.T) {
	s := notifySpace(t)
	r := notify(t, s, humanP(), "codex", "claude-code", "codex")
	assertJSONEq(t, "to", jlit(t, `["codex", "claude-code"]`), r.obj()["to"])
}

func TestNotify_RejectsWhatCouldNeverBeDelivered(t *testing.T) {
	s := notifySpace(t)
	// maxItems counts entries as sent, repeats included, as a schema validator does.
	repeated := make([]any, 65)
	for i := range repeated {
		repeated[i] = "codex"
	}
	for name, body := range map[string]any{
		"65 entries": map[string]any{"to": repeated},
		"no to":      map[string]any{},
		"empty to":   map[string]any{"to": []any{}},
		"empty name": map[string]any{"to": []any{""}},
		// Own events never reach your own feedback, so this would be a silent no-op.
		"yourself": map[string]any{"to": []any{"codex", "human"}},
	} {
		r := s.post(t, "/api/spaces/demo/notify", humanP(), body)
		if r.status != 400 || asStr(r.obj()["error"]) != "validation_failed" {
			t.Errorf("%s: %d %s, want 400 validation_failed", name, r.status, r.str())
		}
	}
	if r := notify(t, s, nil, "codex"); r.status != 400 {
		t.Errorf("no actor: %d, want 400", r.status)
	}
	if r := s.post(t, "/api/spaces/nope/notify", humanP(),
		map[string]any{"to": []any{"codex"}}); r.status != 404 {
		t.Errorf("unknown space: %d, want 404", r.status)
	}
	log := asArr(s.get(t, "/api/spaces/demo/events", nil).obj()["events"])
	if len(log) != 1 {
		t.Errorf("rejected notifies wrote %d events", len(log)-1)
	}
}

func TestNotify_ActorMustMatchTheToken(t *testing.T) {
	s := securedServer(t)
	kai := params("actor", "kai", "actor_kind", "human")
	s.post(t, "/api/spaces", kai,
		map[string]any{"slug": "demo", "title": "Demo"}, bearer(s, "kai"))
	r := s.post(t, "/api/spaces/demo/notify", kai,
		map[string]any{"to": []any{"claude-code"}}, bearer(s, "claude-code"))
	if r.status != 403 {
		t.Errorf("notify as kai with claude-code's token: %d, want 403", r.status)
	}
}

func TestNotify_ReachesOnlyItsRecipientsAndEachOnce(t *testing.T) {
	s := notifySpace(t)
	sent := notify(t, s, humanP(), "claude-code").obj()

	fb := feedback(t, s, "claude-code")
	got := asArr(fb["notifications"])
	if len(got) != 1 {
		t.Fatalf("claude-code's notifications = %s, want one", canonical(got))
	}
	assertJSONEq(t, "delivered", sent, got[0])
	if !strings.HasPrefix(asStr(fb["summary"]), "1 notification from human") {
		t.Errorf("summary = %q, want the notification first", fb["summary"])
	}
	if again := feedback(t, s, "claude-code"); len(asArr(again["notifications"])) != 0 {
		t.Error("a notification is cursor-governed: it must not be delivered twice")
	}

	emptyBuckets(t, feedback(t, s, "codex"), "notifications")
	emptyBuckets(t, feedback(t, s, "human"), "notifications")
}

func TestNotify_PeekingDoesNotConsumeIt(t *testing.T) {
	s := notifySpace(t)
	notify(t, s, humanP(), "claude-code")
	for i := 0; i < 2; i++ {
		if n := asArr(feedback(t, s, "claude-code", "advance", "false")["notifications"]); len(n) != 1 {
			t.Fatalf("peek %d: notifications = %s", i, canonical(n))
		}
	}
}

// The comment-delivery rule is untouched: an open comment is still returned on every
// read, before and after a notify, to everyone.
func TestNotify_LeavesOpenCommentsAlone(t *testing.T) {
	s := notifySpace(t)
	card := oneCard(t, s, "demo")
	s.post(t, "/api/spaces/demo/annotations", humanP(),
		map[string]any{"card_id": card["id"], "body": "tighten this"})
	feedback(t, s, "claude-code")
	feedback(t, s, "codex")

	notify(t, s, humanP(), "claude-code")
	for _, actor := range []string{"claude-code", "codex", "claude-code"} {
		if n := len(asArr(feedback(t, s, actor)["annotations"])); n != 1 {
			t.Errorf("%s sees %d open comments, want 1", actor, n)
		}
	}
}

// The push half: the event reaches a subscriber live. A waiting agent's wake is
// built on exactly this, so it is pinned at the wire.
func TestNotify_IsPushedOnTheEventStream(t *testing.T) {
	s := notifySpace(t)
	_, reader := openStream(t, s.base, "demo", "1")
	go func() {
		time.Sleep(300 * time.Millisecond)
		notify(t, s, humanP(), "claude-code")
	}()
	frames := readFrames(t, reader, 1)
	if len(frames) != 1 || frames[0].event != "notification.sent" {
		t.Fatalf("frames = %+v, want notification.sent", frames)
	}
	assertJSONEq(t, "to", jlit(t, `["claude-code"]`), asMap(frames[0].data["payload"])["to"])
}

func TestCursors_ReportWhatEachActorHasRead(t *testing.T) {
	s := notifySpace(t)
	empty := s.get(t, "/api/spaces/demo/cursors", nil)
	if empty.status != 200 || len(empty.arr()) != 0 {
		t.Fatalf("cursors before any read = %d %s, want 200 []", empty.status, empty.str())
	}
	sent := notify(t, s, humanP(), "claude-code", "codex").obj()
	feedback(t, s, "codex", "advance", "false") // a peek is not a read
	feedback(t, s, "claude-code")

	r := s.get(t, "/api/spaces/demo/cursors", nil)
	assertValid(t, r.body, "Cursor", true)
	assertJSONEq(t, "cursors",
		[]any{map[string]any{"actor": "claude-code", "seq": sent["seq"]}}, r.body)

	if r := s.get(t, "/api/spaces/nope/cursors", nil); r.status != 404 {
		t.Errorf("unknown space: %d, want 404", r.status)
	}
}

// Reading feedback consumes the cursor that notifications and /cursors depend on,
// so with tokens configured it is bound to the token like a write. One agent
// holding a valid token must not be able to drain another's notifications or
// fake its "seen".
func TestFeedback_IsBoundToTheTokensActor(t *testing.T) {
	s := securedServer(t)
	kai := params("actor", "kai", "actor_kind", "human")
	s.post(t, "/api/spaces", kai,
		map[string]any{"slug": "demo", "title": "Demo"}, bearer(s, "kai"))
	if r := s.post(t, "/api/spaces/demo/notify", kai,
		map[string]any{"to": []any{"claude-code"}}, bearer(s, "kai")); r.status != 201 {
		t.Fatalf("notify: %d %s", r.status, r.str())
	}

	for _, advance := range []string{"true", "false"} {
		r := s.get(t, "/api/spaces/demo/feedback",
			params("actor", "claude-code", "advance", advance), bearer(s, "kai"))
		if r.status != 403 || asStr(r.obj()["error"]) != "forbidden" {
			t.Errorf("kai's token reading claude-code (advance=%s): %d %s, want 403",
				advance, r.status, r.str())
		}
	}
	viaHeader := s.get(t, "/api/spaces/demo/feedback", nil, map[string]string{
		"Authorization":  bearer(s, "kai")["Authorization"],
		"X-Analog-Actor": "claude-code"})
	if viaHeader.status != 403 {
		t.Errorf("actor by header: %d, want 403", viaHeader.status)
	}

	// Nothing was consumed: no cursor for claude-code, and its own read still gets it.
	cursors := s.get(t, "/api/spaces/demo/cursors", nil, bearer(s, "kai")).arr()
	for _, c := range cursors {
		if asStr(asMap(c)["actor"]) == "claude-code" {
			t.Errorf("a refused read moved claude-code's cursor: %s", canonical(cursors))
		}
	}
	own := s.get(t, "/api/spaces/demo/feedback", params("actor", "claude-code"),
		bearer(s, "claude-code"))
	if own.status != 200 || len(asArr(own.obj()["notifications"])) != 1 {
		t.Errorf("claude-code's own read: %d %s, want its notification", own.status, own.str())
	}
	if r := s.get(t, "/api/spaces/demo/feedback", params("actor", "kai"),
		bearer(s, "kai")); r.status != 200 {
		t.Errorf("kai reading as kai: %d, want 200", r.status)
	}
}
