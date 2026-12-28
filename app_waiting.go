// What a pause left waiting, in an agent's window: one line that says how many
// instructions wait and the first of them, and the person's two choices, run
// or drop. The window asks with the same card it asks every yes with. Nothing
// is offered where the service does not say it keeps waiting work apart.
package main

import (
	"fmt"
	"strings"
)

// appHeldWork is what a pause left waiting in a session.
type appHeldWork struct {
	words []string // what each one says, in the order the queues hold them
	seen  []string // the instructions shown, which run and drop name
	// stopped: a person's Stop holds all of it, and no pause
	stopped bool
}

// appWaitingWork reads it; false when nothing a pause or a Stop holds waits, or
// the service does not keep waiting work apart.
func appWaitingWork(cr hostedCreds, sessionID string) (appHeldWork, bool) {
	var held appHeldWork
	set, err := fetchCapabilities(cr)
	if err != nil {
		return held, false
	}
	if row := set.find(waitingCapability); row == nil || row.Availability != "available" {
		return held, false
	}
	agents, err := fetchAgents(cr, sessionID)
	if err != nil {
		return held, false
	}
	paused := false
	for _, a := range agents {
		pv, err := fetchPending(cr, a.ID)
		if err != nil {
			return appHeldWork{}, false
		}
		for _, it := range pv.Pending {
			if !waitsForAWord(it, a.SessionRuntime == nil) {
				continue
			}
			words := sanitize(it.Summary)
			if words == "" {
				words = it.TaskID
			}
			paused = paused || it.HoldCause != "agent_stopped"
			held.words = append(held.words, words)
			held.seen = append(held.seen, it.TaskID)
		}
		if pv.CutOff != "" {
			paused = true
			held.words = append(held.words, "the instruction the pause cut off")
			held.seen = append(held.seen, pv.CutOff)
		}
	}
	held.stopped = !paused
	return held, len(held.seen) > 0
}

func (h appHeldWork) line() string {
	n := plural(len(h.seen), "instruction waits", "instructions wait")
	since := " since the session was paused: “"
	if h.stopped {
		since = " since the agent was stopped: “"
	}
	return n + since + clip(h.words[0], 60) + "”" + andMore(len(h.seen)-1) + "."
}

func andMore(n int) string {
	if n <= 0 {
		return ""
	}
	return fmt.Sprintf(" and %d more", n)
}

// offerWaiting puts the two choices up in an agent's window.
func offerWaiting(w *windowCtx) {
	held, ok := appWaitingWork(w.cr, agentSessionID(w.sess))
	if !ok || w.current() != nil {
		return
	}
	later := func() {
		w.scr.Print(dimNotice(iconState, toneDim, "It stays held. /queue lists it.", appTerminalWidth()))
	}
	run := card{title: "Waiting work", tone: toneWarn, icon: iconWarn, head: held.line(),
		lines:   []string{"Nothing of it starts until you say."},
		actions: [][2]string{{"y", "run it"}, {"d", "drop it"}, {"n", "leave it held"}}}
	dropped := "this instruction"
	if len(held.seen) > 1 {
		dropped = fmt.Sprintf("these %d instructions", len(held.seen))
	}
	drop := card{title: "Drop waiting work", tone: toneWarn, icon: iconWarn,
		head:    "Drop " + dropped + "? It will not run.",
		actions: [][2]string{{"y", "drop it"}, {"n", "keep it held"}}}
	for i, words := range held.words {
		if i == 5 {
			drop.lines = append(drop.lines, "and "+fmt.Sprint(len(held.words)-i)+" more")
			break
		}
		drop.lines = append(drop.lines, clip(words, 70))
	}
	w.ask(&confirmModal{c: run,
		yes: func() { appSayWaiting(w, "run", held.seen) },
		no:  later,
		details: func() {
			w.ask(&confirmModal{c: drop, yes: func() { appSayWaiting(w, "drop", held.seen) }, no: later})
		},
	})
}

// appSayWaiting sends the person's word with what was shown.
func appSayWaiting(w *windowCtx, word string, seen []string) {
	w.busy(map[string]string{"run": "Running what waited…", "drop": "Dropping what waited…"}[word])
	r, err := postResume(w.cr, agentSessionID(w.sess), map[string]any{"waiting": word, "seen": seen})
	w.busy("")
	if err != nil {
		ce := classify(err)
		w.scr.Print(errorLines(word+" what waited", sentence(ce.Message), ce.NextAction, appTerminalWidth()))
		return
	}
	said := map[string]string{"run": "What waited runs now.", "drop": "What waited was dropped and will not run."}[word]
	if keptWaiting(r) {
		said += " Something else is still held: /queue lists it."
	}
	w.scr.Print(notice(iconDone, toneOK, said, appTerminalWidth()))
}
