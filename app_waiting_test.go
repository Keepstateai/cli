// The app's window offers what a pause left waiting, once, with two choices; a
// drop asks first; where the service does not say it keeps such work apart,
// nothing is offered.
package main

import (
	"bytes"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAppOffersWhatAPauseLeftWaiting(t *testing.T) {
	c := &resumeCtl{cause: "paused"}
	syncFixture(t, &c.mu)
	srv := httptest.NewServer(c)
	defer srv.Close()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	cr := hostedCreds{CTL: srv.URL, Token: "t"}
	if _, ok := appWaitingWork(cr, "session_1"); ok {
		t.Fatal("offered by a service that does not say it keeps waiting work apart")
	}
	c.mu.Lock()
	c.rule, c.cause = true, "failed"
	c.mu.Unlock()
	if _, ok := appWaitingWork(cr, "session_1"); ok {
		t.Fatal("offered for a queue no pause holds")
	}
	// a person's Stop holds it: offered, and said as a Stop's
	c.mu.Lock()
	c.cause = "agent_stopped"
	c.mu.Unlock()
	if held, ok := appWaitingWork(cr, "session_1"); !ok || !strings.Contains(held.line(), "since the agent was stopped") {
		t.Fatalf("a Stop's hold: %v %q", ok, held.line())
	}
	// queued with no hold: next in line while running, waiting when paused
	c.mu.Lock()
	c.cause = ""
	c.mu.Unlock()
	if _, ok := appWaitingWork(cr, "session_1"); ok {
		t.Fatal("offered what is only queued in a session that runs")
	}
	c.mu.Lock()
	c.parked = true
	c.mu.Unlock()
	if held, ok := appWaitingWork(cr, "session_1"); !ok || !strings.Contains(held.line(), "since the session was paused") {
		t.Fatalf("queued while paused: %v", ok)
	}
	c.mu.Lock()
	c.parked, c.cause = false, "paused"
	c.mu.Unlock()
	held, ok := appWaitingWork(cr, "session_1")
	if !ok || held.line() != "1 instruction waits since the session was paused: “write the release notes”." {
		t.Fatalf("offer: %v %q", ok, held.line())
	}
	var out bytes.Buffer
	w := &windowCtx{cr: cr, scr: newScreen(&out), sess: inventoryRow{RecordID: "session_1", ShortID: "s1"}, busy: func(string) {}, restore: func() {}}
	press := func(r rune) { w.key(keyEvent{kind: keyRune, r: r}) }
	sent := func(n int) []string {
		for i := 0; i < 200; i++ {
			c.mu.Lock()
			got := append([]string{}, c.bodies...)
			c.mu.Unlock()
			if len(got) >= n {
				return got
			}
			time.Sleep(10 * time.Millisecond)
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		return append([]string{}, c.bodies...)
	}
	// left held: nothing is sent; Enter takes nothing
	offerWaiting(w)
	w.key(keyEvent{kind: keyEnter})
	if w.current() == nil {
		t.Fatal("Enter answered the card")
	}
	press('n')
	if got := sent(0); len(got) != 0 {
		t.Fatalf("leaving it sent %q", got)
	}
	// a drop asks first, and no keeps it
	offerWaiting(w)
	press('d')
	if w.current() == nil || !strings.Contains(w.current().c.head, "Drop this instruction?") {
		t.Fatal("drop did not ask")
	}
	press('n')
	if got := sent(0); len(got) != 0 {
		t.Fatalf("an unconfirmed drop sent %q", got)
	}
	offerWaiting(w)
	press('d')
	press('y')
	if got := sent(1); len(got) != 1 || !strings.Contains(got[0], `"waiting":"drop"`) || !strings.Contains(got[0], `"seen":["tsk_2"]`) {
		t.Fatalf("drop sent %q", got)
	}
	offerWaiting(w)
	press('y')
	if got := sent(2); len(got) != 2 || !strings.Contains(got[1], `"waiting":"run"`) || !strings.Contains(got[1], `"seen":["tsk_2"]`) {
		t.Fatalf("run sent %q", got)
	}
}
