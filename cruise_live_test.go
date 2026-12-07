package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// A running job's status says whether it is working and what it has spent so
// far, in the service's words; a job with no live part prints neither line.
func TestCruiseStatusShowsTheLiveLines(t *testing.T) {
	raw := `{"job_id":"job_1","state":"running","state_label":"Running","rungs":2,"attempts":1,
	 "live":{"active":true,"quiet":false,"words":"Working · last model call 12 s ago · 3 calls so far","spend_words":"about $0.31 so far, estimated from 3 settled calls"}}`
	var st jobLiveStatus
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		t.Fatal(err)
	}
	out := strings.Join(liveStatusLines(st), "\n")
	for _, want := range []string{"activity       Working · last model call 12 s ago · 3 calls so far", "spend so far   about $0.31 so far, estimated from 3 settled calls"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	st.Live = nil
	if out = strings.Join(liveStatusLines(st), "\n"); strings.Contains(out, "activity") || strings.Contains(out, "spend so far") {
		t.Errorf("a job with no live part prints live lines:\n%s", out)
	}
	quiet := &jobLive{Active: true, Quiet: true, Words: "No activity for 4 min · 0 calls so far · not an error yet"}
	if l := liveLines(quiet); len(l) != 1 || !strings.Contains(l[0], "No activity for 4 min") {
		t.Errorf("quiet line: %v", l)
	}
}
