// session_subagents.go: the helper agents a session's main agent started.
//
//	ks session agents <session>
//
// When the agent on the Claude Code runner hands work to helper agents (its Task or
// Agent tool), this lists them as the console's strip above the message box does:
// those running now with how long each has run and the latest tool it used, and the
// latest that ended with their outcome. It changes nothing.
package main

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

type subagentView struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Type        string `json:"type"`
	State       string `json:"state"`
	StartedAt   string `json:"started_at"`
	FinishedAt  string `json:"finished_at"`
	LastStatus  string `json:"last_status"`
	Seconds     int    `json:"seconds"`
}

type subagentsData struct {
	SessionID string         `json:"session_id"`
	Active    []subagentView `json:"active"`
	Recent    []subagentView `json:"recent"`
	Note      string         `json:"note"`
}

func hostedSessionAgents(cr hostedCreds, inv *Invocation) {
	sess, err := resolveSession(cr, inv.Arg(0))
	if err != nil {
		die(err)
	}
	var env struct {
		Data subagentsData `json:"data"`
	}
	if err := hostedCall(cr, "GET", "/api/v2/sessions/"+url.PathEscape(agentSessionID(sess))+"/subagents", nil, &env); err != nil {
		var he *hostedErr
		if errors.As(err, &he) && he.Status == 404 {
			fail(&cliError{Code: exitFailed, Kind: "session_agents_unavailable", WorkStarted: workNo,
				Message: "Sub-agent view is not available on this service yet. Nothing was changed"})
		}
		die(err)
	}
	d := env.Data
	if d.Active == nil {
		d.Active = []subagentView{}
	}
	if d.Recent == nil {
		d.Recent = []subagentView{}
	}
	emit(d, func() {
		if len(d.Active) == 0 && len(d.Recent) == 0 {
			outf("session %s: no helper agents running, and none started lately\n", sess.ShortID)
			return
		}
		outf("session %s: %d helper agent(s) running\n", sess.ShortID, len(d.Active))
		for _, r := range d.Active {
			outln("  " + subagentLine(r))
		}
		if len(d.Recent) > 0 {
			outln("  ended")
			for _, r := range d.Recent {
				outln("  " + subagentLine(r))
			}
		}
	})
}

// subagentLine is one helper as a line: description, type, state with its time, latest tool
func subagentLine(r subagentView) string {
	span := (time.Duration(r.Seconds) * time.Second).String()
	line := sanitize(r.Description)
	if r.Type != "" {
		line += " (" + sanitize(r.Type) + ")"
	}
	if r.State == "running" {
		line += " · running " + span
	} else {
		line += " · " + r.State + " after " + span
	}
	if r.LastStatus != "" {
		line += " · latest tool " + sanitize(r.LastStatus)
	}
	return strings.TrimSpace(fmt.Sprint(line))
}
