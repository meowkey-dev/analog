package mcp

import (
	"net/http/httptest"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/meowkey-dev/analog/client"
	"github.com/meowkey-dev/analog/internal/api"
	"github.com/meowkey-dev/analog/internal/store"
)

// liveServer is a real store, API and SSE broker behind httptest, so await_feedback
// runs against the event stream rather than a double.
func liveServer(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "analog.db"), filepath.Join(dir, "media"))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(api.New(st, nil, fstest.MapFS{}))
	t.Cleanup(func() {
		ts.CloseClientConnections()
		ts.Close()
		_ = st.Close()
	})
	return ts.URL
}

func liveClient(base, actor, kind string) *client.Client {
	return client.New(client.Options{URL: base, Actor: actor, ActorKind: kind,
		Config: map[string]string{}})
}

type awaited struct {
	feedback client.Feedback
	after    time.Duration
	err      error
}

func awaitIn(server *Server, timeoutS float64) <-chan awaited {
	done := make(chan awaited, 1)
	start := time.Now()
	go func() {
		result, err := server.Call("await_feedback", map[string]any{
			"slug": "demo", "timeout_s": timeoutS,
			// Far longer than the test: only the event stream can wake it in time.
			"poll_s": 600.0})
		out := awaited{after: time.Since(start), err: err}
		if f, ok := result.(client.Feedback); ok {
			out.feedback = f
		}
		done <- out
	}()
	return done
}

// TestNotifyWakesOnlyTheNamedWaitingAgent is #126's acceptance case. Two agents are
// blocked in await_feedback while a comment is already open, which by #19 must not
// wake either of them. The human notifies one: that one returns promptly, through
// the stream rather than a poll, and the other keeps waiting until its timeout.
func TestNotifyWakesOnlyTheNamedWaitingAgent(t *testing.T) {
	base := liveServer(t)
	human := liveClient(base, "kai", "human")
	if _, err := human.CreateSpace("demo", "Demo", ""); err != nil {
		t.Fatal(err)
	}
	cards, err := human.CreateCards("demo", []client.CardDraft{
		{Title: "Draft", Content: "v1", Kind: "md"}})
	if err != nil {
		t.Fatal(err)
	}
	comment, err := human.CreateAnnotation("demo", cards[0]["id"].(string),
		"tighten this", nil, "editing")
	if err != nil {
		t.Fatal(err)
	}

	alpha := New(liveClient(base, "alpha", "agent"))
	beta := New(liveClient(base, "beta", "agent"))
	const betaTimeout = 2.0
	alphaDone := awaitIn(alpha, 20)
	betaDone := awaitIn(beta, betaTimeout)

	// Both must be past their first peek and blocked. A notify that beat the
	// subscription would still wake alpha (the stream replays from the peek), but
	// then this would not be testing a wait at all.
	time.Sleep(300 * time.Millisecond)
	select {
	case got := <-alphaDone:
		t.Fatalf("alpha returned before any notify: %+v", got)
	case got := <-betaDone:
		t.Fatalf("beta returned before any notify: %+v", got)
	default:
	}

	sent, err := human.Notify("demo", []string{"alpha"})
	if err != nil {
		t.Fatal(err)
	}
	notifiedAt := time.Now()

	select {
	case got := <-alphaDone:
		if got.err != nil {
			t.Fatal(got.err)
		}
		if waited := time.Since(notifiedAt); waited > time.Second {
			t.Errorf("alpha took %v after the notify; the stream should wake it at once", waited)
		}
		if len(got.feedback.Notifications) != 1 ||
			got.feedback.Notifications[0].ID != sent.ID ||
			got.feedback.Notifications[0].Actor != "kai" {
			t.Errorf("alpha's notifications = %+v, want the one kai sent",
				got.feedback.Notifications)
		}
		// The notify changes nothing about comments: the open one is still there.
		if len(got.feedback.Annotations) != 1 || got.feedback.Annotations[0].ID != comment.ID {
			t.Errorf("alpha's annotations = %+v, want the open comment", got.feedback.Annotations)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("alpha was never woken by the notify")
	}

	got := <-betaDone
	if got.err != nil {
		t.Fatal(got.err)
	}
	if got.after < time.Duration(betaTimeout*float64(time.Second))-100*time.Millisecond {
		t.Errorf("beta returned after %v, before its %vs timeout: the notify woke it",
			got.after, betaTimeout)
	}
	if len(got.feedback.Notifications) != 0 {
		t.Errorf("beta saw %+v; it was never named", got.feedback.Notifications)
	}
	if len(got.feedback.Annotations) != 1 {
		t.Errorf("beta's annotations = %+v, want the open comment still visible",
			got.feedback.Annotations)
	}

	// Delivered exactly once: alpha consumed it, so the next read is quiet, and
	// alpha's cursor is now at or past the notification (its "seen").
	again, err := alpha.Call("get_feedback", map[string]any{"slug": "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if n := again.(client.Feedback).Notifications; len(n) != 0 {
		t.Errorf("a second read redelivered %+v", n)
	}
	cursors, err := human.Cursors("demo")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int64{}
	for _, c := range cursors {
		seen[c.Actor] = c.Seq
	}
	if seen["alpha"] < sent.Seq {
		t.Errorf("alpha's cursor = %d, want >= %d", seen["alpha"], sent.Seq)
	}
	if _, ok := seen["beta"]; ok {
		t.Errorf("beta only peeked, so it has no cursor; got %d", seen["beta"])
	}
}
