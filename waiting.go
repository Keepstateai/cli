package main

// Waiting work and a resume. The service holds what waited when a session was
// paused: a resume that says nothing starts the machine and keeps it held.
// Only the person says to run it or drop it.

import (
	"bufio"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
)

// waitingCapability is the service's word that it keeps waiting work apart at a
// resume. A service without it starts that work by itself and would not read
// run or drop, so neither is sent to it.
const waitingCapability = "session.resume.waiting"

// needWaitingRule refuses --run-waiting and --drop-waiting unless the service
// says it knows them. A list that cannot be read is refused the same way:
// nothing is guessed, and nothing has been sent.
func needWaitingRule(cr hostedCreds, flag string) {
	set, err := fetchCapabilities(cr)
	if err == nil {
		if row := set.find(waitingCapability); row != nil && row.Availability == "available" {
			return
		}
	}
	why, code := "", exitFailed
	if err != nil && !errors.Is(err, errNoCapabilities) {
		why, code = " (what it serves could not be read just now: "+sanitize(err.Error())+")", exitTemporary
	}
	fail(&cliError{Code: code, Kind: "waiting_not_offered",
		Message:     fmt.Sprintf("this service does not say it takes %s%s, and a service that does not starts waiting work by itself when a session resumes. Nothing was resumed, run or dropped", flag, why),
		NextAction:  "resume without the flag, and cancel what you do not want first: ks agent queue show <agent>",
		WorkStarted: workNo})
}

// confirmDrop asks before waiting work is dropped, after it was named.
func confirmDrop(n int) {
	switch {
	case out.yes:
		return
	case out.noInput || !stdinIsTerminal():
		fail(&cliError{Code: exitUsage, Kind: "confirmation_required",
			Message: fmt.Sprintf("dropping %d waiting instruction(s) is confirmed by --yes; nothing was resumed or dropped", n), NextAction: "add --yes", WorkStarted: workNo})
	}
	fmt.Fprintf(os.Stderr, "type drop to drop what is named above (%d), or anything else to stop: ", n)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if strings.TrimSpace(line) != "drop" {
		fail(&cliError{Code: exitFailed, Kind: "not_confirmed", Message: "not confirmed; nothing was resumed or dropped", WorkStarted: workNo})
	}
}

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

// waitsForAWord says whether run or drop is about this queued instruction.
// Held by a pause or by a person's Stop: yes. Queued with no hold: only where
// the session is not running, when it was queued during the pause; in a running
// session it is simply next in line.
func waitsForAWord(it pendingItem, running bool) bool {
	switch {
	case !it.WaitsResume:
		return false
	case strings.HasPrefix(it.HoldCause, "paused"), it.HoldCause == "agent_stopped":
		return true
	}
	return it.HoldCause == "" && !running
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
	needWaitingRule(cr, "--"+word+"-waiting")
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
			if !waitsForAWord(it, a.SessionRuntime == nil) {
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
	// nothing was named, so nothing may be run or dropped: an empty list is not
	// sent as "everything"
	if len(seen) == 0 {
		progress("nothing waits in this session, so there is nothing to %s; resuming it", word)
		return map[string]any{}
	}
	if word == "drop" {
		confirmDrop(len(seen))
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
	// what the service says stays held, never everything that is queued
	kept := map[string]bool{}
	ids, _ := res["still_held"].([]any)
	for _, id := range ids {
		kept[fmt.Sprint(id)] = true
	}
	for _, it := range env.Data.Pending {
		if !kept[it.TaskID] {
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
