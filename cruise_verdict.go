// cruise_verdict.go: what decided a job when the tests the agent could see did
// not, in the service's own words, and a result a person decides on.
//
// A job where only a few hidden tests did not pass waits for a person: use the
// result, run it again or cancel. Using it is a button on the job's page, for
// a person signed in there; no command, token or agent can do it. A service
// without these states sends none of the fields, and nothing is added.
package main

import (
	"net/url"
	"strings"
)

const (
	verdictFewFailed = "unseen-few-failed"
	verdictByPerson  = "accepted-by-person"
	badgeByPerson    = "accepted_by_person"
	useOnPageAction  = "use_on_page"
)

// decidedView is what decided a check that did not pass although the visible
// tests did.
type decidedView struct {
	Code   string `json:"code"`
	Words  string `json:"words"`
	Advice string `json:"advice"`
}

// jobPageURL is the job's page on the service's website.
func jobPageURL(ctl, id string) string {
	return strings.TrimRight(ctl, "/") + "/console/jobs/" + url.PathEscape(id)
}

// useOnPageWords says where a result is used, since no command does it.
func useOnPageWords(page string) string {
	if page == "" {
		page = "the job's page"
	}
	return "no command does it: open " + page + " and choose there, signed in"
}

// waitsForAPerson says whether the job waits because only a few hidden tests
// did not pass.
func waitsForAPerson(s jobLiveStatus) bool {
	return s.State == "review" && s.Verdict != nil && *s.Verdict == verdictFewFailed
}

// verdictLines is what a job's status adds about how it was decided.
func verdictLines(s jobLiveStatus) []string {
	var out []string
	words := ""
	if d := s.Decided; d != nil {
		words = strings.TrimSpace(sanitize(d.Words) + " " + sanitize(d.Advice))
	}
	switch {
	case waitsForAPerson(s):
		out = append(out, "  decision       a few hidden tests did not pass, so a person decides. "+words,
			"  use it         "+useOnPageWords(s.page),
			"  or             ks cruise resume "+s.JobID+" (run it again), ks cruise cancel "+s.JobID)
	case words != "":
		out = append(out, "  decided by     "+words)
	}
	if s.State == "accepted" && s.Verdict != nil && *s.Verdict == verdictByPerson && s.StateLabel != "" {
		out = append(out, "  accepted       "+sanitize(s.StateLabel))
	}
	for i := range out {
		out[i] = strings.TrimRight(out[i], " ")
	}
	return out
}
