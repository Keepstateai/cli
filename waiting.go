package main

// Waiting work and a resume. The service holds what waited when a session was
// paused: a resume that says nothing starts the machine and keeps it held.
// Only the person says to run it or drop it.

import (
	"net/url"
)

// waitingFlags are the two words a person may say at a resume.
var waitingFlags = []Flag{
	{Name: "run-waiting", Kind: flagBool, Summary: "also run what waited when the session was paused, and carry on what the pause cut off"},
	{Name: "drop-waiting", Kind: flagBool, Summary: "also cancel what waited when the session was paused; it will not run"},
}

// waitingSay is the resume body for the flags given.
func waitingSay(inv *Invocation) map[string]any {
	run, drop := inv.Bool("run-waiting"), inv.Bool("drop-waiting")
	switch {
	case run && drop:
		die(&cliError{Code: exitUsage, Kind: "usage", Message: "give one of --run-waiting and --drop-waiting, not both", NextAction: "ks agent resume --help"})
	case run:
		return map[string]any{"waiting": "run"}
	case drop:
		return map[string]any{"waiting": "drop"}
	}
	return map[string]any{}
}

// sayWaiting is the resume's body for this session. Run and drop name what was
// read and shown a moment ago, so that nothing which arrives afterwards is run
// or dropped unseen: the service keeps it held and names it.
func sayWaiting(cr hostedCreds, inv *Invocation, sessionID string) map[string]any {
	say := waitingSay(inv)
	word, _ := say["waiting"].(string)
	if word == "" {
		return say
	}
	agents, err := fetchAgents(cr, sessionID)
	if err != nil {
		die(err)
	}
	seen := []string{}
	for _, a := range agents {
		pv, err := fetchPending(cr, a.ID)
		if err != nil {
			die(err)
		}
		for _, it := range pv.Pending {
			if !it.WaitsResume {
				continue
			}
			words := sanitize(it.Summary)
			if words == "" {
				words = it.TaskID
			}
			progress("to %s: %s", word, clip(words, 80))
			seen = append(seen, it.TaskID)
		}
		if pv.CutOff != "" {
			progress("to %s: the instruction the pause cut off (%s)", word, pv.CutOff)
			seen = append(seen, pv.CutOff)
		}
	}
	say["seen"] = seen
	return say
}

// keptWaiting reads the resume answer's fields: what stays held, and what the
// pause cut off that stays stopped. The note is for people and is never read.
func keptWaiting(res map[string]any) bool {
	for _, field := range []string{"still_held", "cut_off_held"} {
		if ids, _ := res[field].([]any); len(ids) > 0 {
			return true
		}
	}
	return false
}

// waitingLines lists what an agent still holds after a resume, and the two
// commands that decide it.
func waitingLines(cr hostedCreds, agentID, agentName, session string, res map[string]any) []string {
	if !keptWaiting(res) {
		return nil
	}
	out := []string{}
	var env struct {
		Data pendingView `json:"data"`
	}
	if err := hostedCall(cr, "GET", "/api/v2/agents/"+url.PathEscape(agentID)+"/pending", nil, &env); err != nil {
		out = append(out, "  what waits could not be listed just now: ks agent queue show "+agentName+" --session "+session)
	}
	for _, it := range env.Data.Pending {
		if !it.WaitsResume {
			continue
		}
		words := sanitize(it.Summary)
		if words == "" {
			words = it.TaskID
		}
		out = append(out, "  waits: "+clip(words, 80))
	}
	return append(out,
		"  to run what waits: ks agent resume "+agentName+" --session "+session+" --run-waiting",
		"  to drop it:        ks agent resume "+agentName+" --session "+session+" --drop-waiting")
}
