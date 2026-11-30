package mcp

import (
	"testing"
	"time"
)

// TestMailSendDoesNotWakeAwaitFeedbackAndNotifyMailWakesOnlyUnread is #133's
// end-to-end acceptance test over a real in-process server and SSE broker.
//
// Both agents start on the board purely by reading/waiting (never posting).
// Sending direct or board-wide mail leaves both blocked; notify_mail wakes
// strictly the recipients who currently have unread mail visible to the caller.
func TestMailSendDoesNotWakeAwaitFeedbackAndNotifyMailWakesOnlyUnread(t *testing.T) {
	base := liveServer(t)
	kai := liveClient(base, "kai", "human")
	if _, err := kai.CreateSpace("demo", "Demo", ""); err != nil {
		t.Fatal(err)
	}

	alpha := New(liveClient(base, "alpha", "agent"))
	beta := New(liveClient(base, "beta", "agent"))

	// Both start by waiting (never posted a card/event).
	const betaTimeout = 2.0
	alphaDone := awaitIn(alpha, 20)
	betaDone := awaitIn(beta, betaTimeout)

	// Let both finish their initial peek and attach to SSE.
	time.Sleep(300 * time.Millisecond)

	// Sending direct mail to alpha alone must leave BOTH alpha and beta blocked.
	dm, err := kai.SendMail("demo", "alpha", "check option B", nil)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(350 * time.Millisecond)
	select {
	case got := <-alphaDone:
		t.Fatalf("sending mail alone woke alpha without notify: %+v", got)
	case got := <-betaDone:
		t.Fatalf("sending mail alone woke beta without notify: %+v", got)
	default:
	}

	// Explicit board-wide mail notify wakes ONLY alpha (who has unread mail),
	// leaving beta blocked until its timeout.
	notifiedAt := time.Now()
	res, err := kai.NotifyMail("demo", []string{"*"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Notified) != 1 || res.Notified[0] != "alpha" {
		t.Fatalf("NotifyMail('*') = %+v, want only alpha", res)
	}

	select {
	case got := <-alphaDone:
		if got.err != nil {
			t.Fatal(got.err)
		}
		if waited := time.Since(notifiedAt); waited > time.Second {
			t.Errorf("alpha took %v after notify_mail; stream should wake immediately", waited)
		}
		if len(got.feedback.Notifications) != 1 {
			t.Errorf("alpha notifications = %+v, want 1", got.feedback.Notifications)
		}
		if len(got.feedback.Mail) != 1 || got.feedback.Mail[0].ID != dm.ID || !got.feedback.Mail[0].Read {
			t.Errorf("alpha mail = %+v, want %s marked read", got.feedback.Mail, dm.ID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("alpha was never woken by notify_mail")
	}

	gotBeta := <-betaDone
	if gotBeta.err != nil {
		t.Fatal(gotBeta.err)
	}
	if gotBeta.after < time.Duration(betaTimeout*float64(time.Second))-100*time.Millisecond {
		t.Errorf("beta returned after %v, before its %vs timeout: notify_mail woke it with no unread mail",
			gotBeta.after, betaTimeout)
	}
	if len(gotBeta.feedback.Mail) != 0 || len(gotBeta.feedback.Notifications) != 0 {
		t.Errorf("beta saw unexpected feedback: %+v", gotBeta.feedback)
	}

	// Now alpha has already read dm; calling notify_mail again must emit nothing and
	// leave a fresh await_feedback blocked.
	alphaAgain := awaitIn(alpha, 0.8)
	time.Sleep(150 * time.Millisecond)
	res2, err := kai.NotifyMail("demo", []string{"alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Notified) != 0 || res2.Notification != nil {
		t.Fatalf("second NotifyMail after read = %+v, want no notification", res2)
	}
	gotAgain := <-alphaAgain
	if gotAgain.err != nil {
		t.Fatal(gotAgain.err)
	}
	if gotAgain.after < 700*time.Millisecond {
		t.Errorf("alpha returned after %v on empty notify_mail; should have timed out", gotAgain.after)
	}
}

// TestBoardWideMailNotifyWakesReaderOnlyParticipant verifies an actor who started
// on a board purely by reading (await_feedback) gets woken for board-wide mail,
// while another participant who already read it stays blocked.
func TestBoardWideMailNotifyWakesReaderOnlyParticipant(t *testing.T) {
	base := liveServer(t)
	kai := liveClient(base, "kai", "human")
	if _, err := kai.CreateSpace("demo", "Demo", ""); err != nil {
		t.Fatal(err)
	}
	reader := New(liveClient(base, "reader-agent", "agent"))
	betaClient := liveClient(base, "beta", "agent")
	beta := New(betaClient)

	// Send board-wide mail; beta reads it via consuming feedback first.
	msg, err := kai.SendMail("demo", "*", "sync up", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := betaClient.GetFeedback("demo", nil, true); err != nil {
		t.Fatal(err)
	}

	// Both enter await_feedback. reader-agent has NEVER posted and never consumed yet.
	const betaTimeout = 1.5
	readerDone := awaitIn(reader, 15)
	betaDone := awaitIn(beta, betaTimeout)
	time.Sleep(300 * time.Millisecond)

	res, err := kai.NotifyMail("demo", []string{"*"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Notified) != 1 || res.Notified[0] != "reader-agent" {
		t.Fatalf("NotifyMail('*') = %+v, want only reader-agent", res)
	}

	select {
	case got := <-readerDone:
		if got.err != nil {
			t.Fatal(got.err)
		}
		if len(got.feedback.Mail) != 1 || got.feedback.Mail[0].ID != msg.ID {
			t.Errorf("reader-agent mail = %+v, want %s", got.feedback.Mail, msg.ID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reader-agent was never woken by board-wide notify_mail")
	}

	gotBeta := <-betaDone
	if gotBeta.err != nil {
		t.Fatal(gotBeta.err)
	}
	if gotBeta.after < time.Duration(betaTimeout*float64(time.Second))-100*time.Millisecond {
		t.Errorf("beta returned early after %v; it already read the board-wide mail", gotBeta.after)
	}
}
