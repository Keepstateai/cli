package main

import (
	"bytes"
	"strings"
	"testing"
)

// The service says who ended a pipeline or a job, why and when; the client shows its words as they are.
func TestStoppedPipelineAndCancelledJobSayWhoEndedThem(t *testing.T) {
	var b bytes.Buffer
	v := &plView{ID: "pl_1", State: "stopped", Goal: "a weather app", CapMicroUSD: 5_000_000,
		Stop: &endRecord{By: "you", Code: "you_stopped", Words: "You stopped this pipeline.", At: "2026-12-11T10:03:44Z"}}
	printPipeline(&b, v)
	if !strings.Contains(b.String(), "You stopped this pipeline. When: 2026-12-11 10:03 UTC.") {
		t.Errorf("a stopped pipeline does not say who stopped it:\n%s", b.String())
	}
	b.Reset()
	v.State, v.Stop = "running", &endRecord{Words: "ignored"}
	printPipeline(&b, v)
	if strings.Contains(b.String(), "ignored") {
		t.Errorf("a running pipeline shows a stop record:\n%s", b.String())
	}
	var st jobLiveStatus
	st.State = "cancelled"
	st.Cancel = &endRecord{By: "pipeline", Code: "pipeline_stopped", Words: "Cancelled because its pipeline was stopped.", At: "2026-12-11T10:03:44Z"}
	if out := strings.Join(liveStatusLines(st), "\n"); !strings.Contains(out, "cancelled      Cancelled because its pipeline was stopped. When: 2026-12-11 10:03 UTC.") {
		t.Errorf("a cancelled job does not say who cancelled it:\n%s", out)
	}
	st.Cancel = nil
	if out := strings.Join(liveStatusLines(st), "\n"); strings.Contains(out, "cancelled      ") {
		t.Errorf("a job with no record says it:\n%s", out)
	}
}
