// cruise_pipeline_answer_test: the planner's questions in ks cruise pipeline, as the built binary
// against a recording control plane. A plan that asks is answered from the command line (--answer,
// --accept-defaults), later (ks cruise pipeline answer), or stopped; with no terminal and no flag the
// verb stops with its own exit code and names the plan; a question that was not asked is refused
// before anything is sent; a terminal reads one answer per question.
package main

import (
	"os"
	"strings"
	"testing"
)

func questionsFake(t *testing.T) (*pipeFake, string, string) {
	t.Helper()
	f, bin, cfg := startPipeFake(t, "draft")
	f.asking = []any{
		map[string]any{"id": "result", "text": "What should you see when it is done?", "options": []any{"A folder of sorted photos", "Stop, do not build"}, "default": "A folder of sorted photos"},
		map[string]any{"id": "language", "text": "Which language should it use?", "default": "Python"},
	}
	return f, bin, cfg
}

func answersOf(f *pipeFake) map[string]any {
	a, _ := f.body("POST /api/v2/pipelines/plan/" + fakePlanRecID + "/answers")["answers"].(map[string]any)
	return a
}

// A plan request says this client can answer, so the service may ask.
func TestCruisePipelinePlanSaysItCanAnswerQuestions(t *testing.T) {
	f, bin, cfg := startPipeFake(t, "draft")
	if out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "plan", "--goal", "g"); code != 0 {
		t.Fatalf("plan: exit %d\n%s%s", code, out, errs)
	}
	if b := f.body("POST /api/v2/pipelines/plan"); b["ask_questions"] != true {
		t.Fatalf("the plan request: %v", b)
	}
	if f.count("POST /api/v2/pipelines/plan/") != 0 {
		t.Fatalf("a plan that asked nothing was answered: %v", f.seen())
	}
}

// --answer id=value and --accept-defaults answer without a terminal; a question left out keeps its default.
func TestCruisePipelinePlanAnswersFromTheFlags(t *testing.T) {
	f, bin, cfg := questionsFake(t)
	out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "plan", "--goal", "sort my photos", "--answer", "language=Go")
	if code != 0 || !strings.Contains(out, "PLAN READY TO READ") {
		t.Fatalf("plan with --answer: exit %d\n%s%s", code, out, errs)
	}
	if a := answersOf(f); a["language"] != "Go" || len(a) != 1 {
		t.Fatalf("the answers sent: %v", a)
	}
	f2, bin2, cfg2 := questionsFake(t)
	if out, errs, code := ksIn(t, bin2, cfg2, t.TempDir(), "cruise", "pipeline", "plan", "--goal", "sort my photos", "--accept-defaults"); code != 0 || !strings.Contains(out, "PLAN READY TO READ") {
		t.Fatalf("plan with --accept-defaults: exit %d\n%s%s", code, out, errs)
	}
	if b := f2.body("POST /api/v2/pipelines/plan/" + fakePlanRecID + "/answers"); b["answers"] == nil || len(b["answers"].(map[string]any)) != 0 {
		t.Fatalf("the defaults are accepted with an empty set of answers: %v", b)
	}
}

// With no terminal and neither flag the verb stops with its own exit code and names the plan; nothing
// is answered, and the plan is answered later with ks cruise pipeline answer.
func TestCruisePipelinePlanWithNoTerminalStopsWithItsOwnExitCodeAndTheID(t *testing.T) {
	f, bin, cfg := questionsFake(t)
	out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "plan", "--goal", "sort my photos")
	if code != 7 {
		t.Fatalf("exit %d, want 7\n%s%s", code, out, errs)
	}
	for _, want := range []string{fakePlanRecID, "waiting for your answers", "What should you see when it is done?", "ks cruise pipeline answer " + fakePlanRecID + " --accept-defaults"} {
		if !strings.Contains(out+errs, want) {
			t.Errorf("the refusal does not say %q:\n%s%s", want, out, errs)
		}
	}
	if f.count("POST /api/v2/pipelines/plan/") != 0 {
		t.Fatalf("answers were sent with none given: %v", f.seen())
	}
	// --json names the plan and the questions as fields
	jo, _, jcode := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "plan", "--goal", "sort my photos", "--json")
	if jcode != 7 || !strings.Contains(jo, `"plan_id":"`+fakePlanRecID+`"`) || !strings.Contains(jo, `"code":"plan_needs_answers"`) {
		t.Fatalf("--json: exit %d\n%s", jcode, jo)
	}
	// then the plan is answered by id
	out, errs, code = ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "answer", fakePlanRecID, "--accept-defaults")
	if code != 0 || !strings.Contains(out, "PLAN READY TO READ") {
		t.Fatalf("answer: exit %d\n%s%s", code, out, errs)
	}
	if a := answersOf(f); a == nil || len(a) != 0 {
		t.Fatalf("answers: %v", a)
	}
}

// --stop ends the plan with nothing built.
func TestCruisePipelineAnswerStopsAPlan(t *testing.T) {
	f, bin, cfg := questionsFake(t)
	out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "answer", fakePlanRecID, "--stop")
	if code != 0 || !strings.Contains(out, "Nothing was built and nothing more was spent") {
		t.Fatalf("answer --stop: exit %d\n%s%s", code, out, errs)
	}
	if b := f.body("POST /api/v2/pipelines/plan/" + fakePlanRecID + "/answers"); b["stop"] != true || b["answers"] != nil {
		t.Fatalf("the stop: %v", b)
	}
}

// A question that was not asked, an answer line that cannot be read, a stop that contradicts an answer,
// a plan that is not waiting and a name that is not a plan are refused with nothing sent.
func TestCruisePipelineAnswerRefusesWhatItShouldBeforeSending(t *testing.T) {
	f, bin, cfg := questionsFake(t)
	for _, args := range [][]string{
		{"answer", fakePlanRecID, "--answer", "nothing=x"},
		{"answer", fakePlanRecID, "--answer", "language"},
		{"answer", fakePlanRecID, "--answer", "language=Go", "--answer", "language=Rust"},
		{"answer", fakePlanRecID, "--stop", "--accept-defaults"},
		{"answer", fakePipelineID, "--accept-defaults"},
		{"plan", "--goal", "g", "--answer", "nothing=x"},
	} {
		argv := append([]string{"cruise", "pipeline"}, args...)
		before := f.count("POST /api/v2/pipelines/plan/" + fakePlanRecID + "/answers")
		if out, errs, code := ksIn(t, bin, cfg, t.TempDir(), argv...); code != exitUsage {
			t.Errorf("%v: exit %d\n%s%s", args, code, out, errs)
		}
		if f.count("POST /api/v2/pipelines/plan/"+fakePlanRecID+"/answers") != before {
			t.Errorf("%v sent answers", args)
		}
	}
	// a plan that is not waiting
	f.asking, f.answered = nil, false
	if out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "answer", fakePlanRecID, "--accept-defaults"); code != exitConflict || !strings.Contains(out+errs, "is not waiting for answers") {
		t.Errorf("a plan that is not waiting: exit %d\n%s%s", code, out, errs)
	}
}

// A plan still waiting, read later, says what it asks and how to answer; the verb is the console's
// card in words.
func TestCruisePipelineShowSaysWhatAWaitingPlanAsks(t *testing.T) {
	_, bin, cfg := questionsFake(t)
	out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "show", fakePlanRecID)
	if code != 0 {
		t.Fatalf("show: exit %d\n%s%s", code, out, errs)
	}
	for _, want := range []string{"WAITING FOR YOUR ANSWERS", "1. What should you see when it is done?", "choices: A folder of sorted photos | Stop, do not build", "default: Python; answer it with --answer language=VALUE", "Next: ks cruise pipeline answer " + fakePlanRecID + " --accept-defaults"} {
		if !strings.Contains(out, want) {
			t.Errorf("show does not say %q:\n%s", want, out)
		}
	}
}

// A terminal reads one answer per question: Enter keeps the default, a number picks a choice, text is the answer.
func TestAskAtTerminalReadsOneAnswerPerQuestion(t *testing.T) {
	rec := plPlanRec{ID: fakePlanRecID, Questions: []plQuestion{
		{ID: "result", Text: "What should you see?", Options: []string{"A folder", "Stop, do not build"}, Default: "A folder"},
		{ID: "language", Text: "Which language?", Default: "Python"},
		{ID: "where", Text: "Where?", Default: "here"},
	}}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteString("2\n\nin /tmp/photos\n"); err != nil {
		t.Fatal(err)
	}
	w.Close()
	prev := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = prev; r.Close() }()
	got := askAtTerminal(rec)
	if got["result"] != "Stop, do not build" || got["language"] != "" || got["where"] != "in /tmp/photos" || len(got) != 2 {
		t.Fatalf("the answers read: %v", got)
	}
}

// A declined plan names the way on: the session command, not the plan command again.
func TestCruisePipelinePlanThatNeedsABrowserOffersASession(t *testing.T) {
	f, bin, cfg := startPipeFake(t, "draft")
	f.planEnd = map[string]any{"id": fakePlanRecID, "state": "declined", "code": "ks_pipeline_needs_browser", "message": "Cruise does not support a browser yet. A session can: start one and ask it for this. Nothing was started and nothing was spent.",
		"offer": map[string]any{"kind": "session", "words": "w", "href": "/console/agents#new", "command": "ks agent create"}}
	out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "plan", "--goal", "reply to my LinkedIn messages")
	if code != exitConflict || !strings.Contains(out+errs, "does not support a browser yet") || !strings.Contains(out+errs, "ks agent create") {
		t.Fatalf("a browser goal: exit %d\n%s%s", code, out, errs)
	}
}
