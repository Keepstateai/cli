// cruise_why_test: ks cruise why and ks cruise pipeline retry --goal, as the built binary against a
// recording control plane. The words are the service's; the client prints them, says where a reason is
// a guess, names the next step, and sends a new task with the digest it just read.
package main

import (
	"strings"
	"testing"
)

func failureOf(sure bool) map[string]any {
	tag := ""
	if !sure {
		tag = "Best guess"
	}
	return map[string]any{"kind": "task", "sure": sure, "basis": "rule", "reason": "The tests still do not pass. It is most likely the task, but KeepState is not sure.",
		"checks": []any{map[string]any{"attempt": 1, "model": "Claude Haiku 4.5", "passed": false, "words": "Did not pass", "actions": []any{"Read src/totals.py", "Ran: pytest -q"}, "actions_more": 2},
			map[string]any{"attempt": 2, "model": "Claude Sonnet 5", "passed": false, "words": "Did not pass"}},
		"buttons": []any{map[string]any{"action": "edit_goal", "label": "Change the task and run again", "primary": true, "tag": tag}, map[string]any{"action": "retry", "label": "Retry it as it is"}, map[string]any{"action": "stop", "label": "Stop the pipeline"}}}
}

func reviewFake(t *testing.T, sure bool) (*pipeFake, string, string) {
	t.Helper()
	f, bin, cfg := startPipeFake(t, "review")
	st := f.view["stages"].([]any)[0].(map[string]any)
	st["state"] = "review"
	st["failure"] = failureOf(sure)
	return f, bin, cfg
}

// A step in review is explained: the reason, that it is a guess where it is, each attempt's check and what the
// agent did, and the commands that act on it.
func TestCruiseWhyExplainsAStepInReview(t *testing.T) {
	_, bin, cfg := reviewFake(t, false)
	out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "why", fakePipelineID)
	if code != 0 {
		t.Fatalf("why: exit %d\n%s%s", code, out, errs)
	}
	for _, want := range []string{"Step 1, Design the app, did not finish.", "What happened: The tests still do not pass.", "Not sure: this is a best reading, not a fact.", "Attempt 1, Claude Haiku 4.5: Did not pass",
		"1. Read src/totals.py", "2. Ran: pytest -q", "and 2 more, not kept", "Best guess: ks cruise pipeline retry " + fakePipelineID + " --goal", "Or run it as it is: ks cruise pipeline retry " + fakePipelineID, "ks cruise pipeline stop " + fakePipelineID + " --confirm " + fakePipelineID} {
		if !strings.Contains(out, want) {
			t.Errorf("why does not say %q:\n%s", want, out)
		}
	}
	_, bin2, cfg2 := reviewFake(t, true)
	out2, _, _ := ksIn(t, bin2, cfg2, t.TempDir(), "cruise", "why", fakePipelineID)
	if strings.Contains(out2, "Not sure") || strings.Contains(out2, "Best guess") {
		t.Errorf("a settled reason is called a guess:\n%s", out2)
	}
	if j, _, c := ksIn(t, bin, cfg, t.TempDir(), "cruise", "why", fakePipelineID, "--json"); c != 0 || !strings.Contains(j, `"failure"`) || !strings.Contains(j, `"kind":"task"`) {
		t.Errorf("--json: exit %d\n%s", c, j)
	}
}

// A pipeline that is not waiting says so in one sentence and exits 0; a name that is neither is refused before any request.
func TestCruiseWhyHasNothingToExplainWhenNothingFailed(t *testing.T) {
	f, bin, cfg := startPipeFake(t, "running")
	out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "why", fakePipelineID)
	if code != 0 || !strings.Contains(out, "no step is waiting for your answer") {
		t.Fatalf("why of a running pipeline: exit %d\n%s%s", code, out, errs)
	}
	before := len(f.seen())
	if out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "why", "nonsense"); code != exitUsage || len(f.seen()) != before {
		t.Fatalf("a name that is neither: exit %d, requests %v\n%s%s", code, f.seen(), out, errs)
	}
}

// A job in review is explained from its status.
func TestCruiseWhyExplainsAJobFromItsStatus(t *testing.T) {
	f, bin, cfg := startPipeFake(t, "review")
	f.jobStatus = map[string]any{"job_id": "job_0123456789ab", "state": "review", "failure": failureOf(true)}
	out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "why", "job_0123456789ab")
	if code != 0 || !strings.Contains(out, "What happened:") || !strings.Contains(out, "Attempt 2, Claude Sonnet 5: Did not pass") || !strings.Contains(out, "Next: ks cruise status job_0123456789ab") {
		t.Fatalf("why of a job: exit %d\n%s%s", code, out, errs)
	}
	f.jobStatus = map[string]any{"job_id": "job_0123456789ab", "state": "running"}
	if out, _, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "why", "job_0123456789ab"); code != 0 || !strings.Contains(out, "not waiting for your decision") {
		t.Fatalf("why of a running job: exit %d\n%s", code, out)
	}
}

// --goal sends the new task with the digest just read and nothing else; an empty task, and a pipeline
// that is not waiting, are refused before anything is sent.
func TestCruisePipelineRetryWithAGoalSendsTheTaskAndTheDigest(t *testing.T) {
	f, bin, cfg := reviewFake(t, false)
	out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "retry", fakePipelineID, "--goal", "  Round half up, so 2.5 becomes 3  ")
	if code != 0 || !strings.Contains(out, "Steps that passed are not run again.") {
		t.Fatalf("retry --goal: exit %d\n%s%s", code, out, errs)
	}
	b := f.body("POST /api/v2/pipelines/" + fakePipelineID + "/decide")
	if b["action"] != "retry_with_goal" || b["plan_sha"] != fakePlanDigest || b["goal"] != "Round half up, so 2.5 becomes 3" || len(b) != 3 {
		t.Fatalf("the request: %v", b)
	}
	f2, bin2, cfg2 := reviewFake(t, false)
	if _, _, code := ksIn(t, bin2, cfg2, t.TempDir(), "cruise", "pipeline", "retry", fakePipelineID, "--goal", "   "); code != 0 || f2.body("POST /api/v2/pipelines/" + fakePipelineID + "/decide")["action"] != "retry" {
		// an all-blank --goal is the plain retry, which sends no task
		t.Fatalf("a blank goal sent a task: %v", f2.seen())
	}
	f3, bin3, cfg3 := startPipeFake(t, "running")
	if _, _, code := ksIn(t, bin3, cfg3, t.TempDir(), "cruise", "pipeline", "retry", fakePipelineID, "--goal", "x"); code != exitConflict || f3.count("POST ") != 0 {
		t.Fatalf("a running pipeline took a task: exit %d, %v", code, f3.seen())
	}
}

// A reason that came from the one cheap model call is labelled where it is read, never given as a rule's finding.
func TestCruiseWhyLabelsABestGuessReason(t *testing.T) {
	f, bin, cfg := reviewFake(t, false)
	fl := f.view["stages"].([]any)[0].(map[string]any)["failure"].(map[string]any)
	fl["guess"], fl["basis"], fl["reason"] = true, "model", "The task does not say how to round halves."
	out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "why", fakePipelineID)
	if code != 0 || !strings.Contains(out, "What happened (Best guess): The task does not say how to round halves.") {
		t.Fatalf("why: exit %d\n%s%s", code, out, errs)
	}
}
