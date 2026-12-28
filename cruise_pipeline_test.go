// cruise_pipeline_test: ks cruise pipeline as the built binary, against a
// recording control plane. The verbs speak the routes the console's Pipelines
// screen calls; an approval names the plan's digest and nothing else
// approves; a command the service reports unavailable (the switch off) says
// so and sends nothing.
package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const (
	fakePipelineID = "pl_0123456789abcdef"
	fakePlanRecID  = "ppl_0123456789ab"
	fakePlanDigest = "3f2a1c9b8d7e6f5a4b3c2d1e0f9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a"
)

type pipeFake struct {
	mu       sync.Mutex
	hits     []string
	posted   map[string][]byte
	caps     string // available or unavailable
	planGet  int
	planEnd  map[string]any // the plan record once it is no longer planning
	planFail int            // how many plan requests are answered 503 before one is accepted
	planKeys []string       // the Idempotency-Key of each plan request
	view     map[string]any
	asking   []any // the planner's questions: the plan reads as asking until its answers arrive
	answered bool
	stopped  bool

	jobStatus map[string]any // GET /api/jobs/{id}/status of the fake job, plain JSON
}

func (f *pipeFake) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.hits...)
}

func (f *pipeFake) count(prefix string) int {
	n := 0
	for _, h := range f.seen() {
		if strings.HasPrefix(h, prefix) {
			n++
		}
	}
	return n
}

func (f *pipeFake) body(key string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var m map[string]any
	_ = json.Unmarshal(f.posted[key], &m)
	return m
}

func (f *pipeFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hits = append(f.hits, r.Method+" "+r.URL.Path)
	f.posted[r.Method+" "+r.URL.Path] = body
	w.Header().Set("Content-Type", "application/json")
	data := func(code int, v any) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 2, "request_id": "req_fake", "data": v})
	}
	view := func(state string) map[string]any {
		v := map[string]any{}
		for k, x := range f.view {
			v[k] = x
		}
		v["state"] = state
		return v
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/api/capabilities":
		data(200, map[string]any{"registry_version": "test", "build": "b", "fetched_at": "2026-11-30T00:00:00Z", "price_book": "v1.3",
			"capabilities": []any{map[string]any{"id": "cruise.pipelines", "availability": f.caps, "summary": "pipelines", "surface": "api", "since_protocol": 2, "customer_note": "Cruise pipelines are not switched on for this service yet"}}, "limits": map[string]any{}})
	case r.Method == "POST" && r.URL.Path == "/api/v2/pipelines/plan":
		f.planKeys = append(f.planKeys, r.Header.Get("Idempotency-Key"))
		if f.planFail > 0 {
			f.planFail--
			w.WriteHeader(503)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "ks_unavailable", "type": "ks_unavailable", "message": "the service is busy"}})
			return
		}
		data(202, map[string]any{"id": fakePlanRecID, "state": "planning", "level": "medium"})
	case r.Method == "POST" && r.URL.Path == "/api/v2/pipelines/plan/"+fakePlanRecID+"/answers":
		var b map[string]any
		_ = json.Unmarshal(body, &b)
		f.answered = true
		if b["stop"] == true {
			f.stopped = true
			data(200, map[string]any{"id": fakePlanRecID, "state": "stopped", "code": "ks_pipeline_plan_stopped", "message": "Stopped, as you asked. Nothing was built and nothing more was spent."})
			return
		}
		data(202, map[string]any{"id": fakePlanRecID, "state": "planning", "level": "medium"})
	case r.Method == "GET" && r.URL.Path == "/api/v2/pipelines/plan/"+fakePlanRecID && f.asking != nil && !f.answered:
		f.planGet++
		data(200, map[string]any{"id": fakePlanRecID, "state": "asking", "level": "medium", "questions": f.asking})
	case r.Method == "GET" && r.URL.Path == "/api/v2/pipelines/plan/"+fakePlanRecID && f.stopped:
		data(200, map[string]any{"id": fakePlanRecID, "state": "stopped", "code": "ks_pipeline_plan_stopped", "message": "Stopped, as you asked. Nothing was built and nothing more was spent."})
	case r.Method == "GET" && r.URL.Path == "/api/v2/pipelines/plan/"+fakePlanRecID:
		f.planGet++
		if f.planEnd == nil {
			data(200, map[string]any{"id": fakePlanRecID, "state": "drafted", "pipeline_id": fakePipelineID})
			return
		}
		data(200, f.planEnd)
	case r.Method == "GET" && r.URL.Path == "/api/jobs/job_0123456789ab/status" && f.jobStatus != nil:
		_ = json.NewEncoder(w).Encode(f.jobStatus)
	case r.Method == "GET" && r.URL.Path == "/api/v2/pipelines":
		data(200, map[string]any{"items": []any{view("running")}, "next_cursor": ""})
	case r.Method == "GET" && r.URL.Path == "/api/v2/pipelines/"+fakePipelineID:
		data(200, f.view)
	case r.Method == "POST" && r.URL.Path == "/api/v2/pipelines/"+fakePipelineID+"/another-plan":
		data(202, map[string]any{"id": fakePlanRecID, "state": "planning", "level": "medium"})
	case r.Method == "POST" && r.URL.Path == "/api/v2/pipelines/"+fakePipelineID+"/approve":
		data(200, view("running"))
	case r.Method == "POST" && r.URL.Path == "/api/v2/pipelines/"+fakePipelineID+"/decide":
		var b map[string]any
		_ = json.Unmarshal(body, &b)
		if b["action"] == "stop" {
			data(200, view("stopped"))
		} else {
			data(200, view("running"))
		}
	case r.Method == "POST" && r.URL.Path == "/api/v2/pipelines":
		data(201, view("draft"))
	default:
		w.WriteHeader(404)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "ks_not_found", "type": "ks_not_found", "message": "no such route"}})
	}
}

func startPipeFake(t *testing.T, state string) (*pipeFake, string, string) {
	t.Helper()
	stage := func(i int, title, role, st string) map[string]any {
		return map[string]any{"index": i, "id": "s", "title": title, "goal": "do the " + role + " work", "harness": "claude-code", "model": "claude-sonnet-5-5", "state": st,
			"hold_microusd": 1500000, "spent_microusd": 0, "spent_basis": "none", "jobs": 0, "job_id": "", "reason_code": "", "reason": "",
			"role": role, "acceptance": "the " + role + " work is finished and the tests pass", "note": "", "held_out": role == "build", "ladder": []any{"claude-sonnet-5-5", "claude-opus-5-5"},
			"artifacts": []any{map[string]any{"path": "docs/DESIGN.md", "min_bytes": 400, "max_bytes": 200000, "headings": []any{"Overview"}}}}
	}
	f := &pipeFake{posted: map[string][]byte{}, caps: "available"}
	f.view = map[string]any{"id": fakePipelineID, "state": state, "goal": "build a weather app", "cap_microusd": 5000000, "spent_microusd": 0, "spent_basis": "measured",
		"plan_sha": fakePlanDigest, "current_stage": 0, "question": "", "level": "medium", "approved_at": "",
		"planner":     map[string]any{"model": "claude-opus-5-5", "cost_microusd": "unavailable"},
		"not_checked": []any{"held-out checks are asked for on the code stages of this level and are not run in a pipeline yet"},
		"stages":      []any{stage(0, "Design the app", "design", "waiting"), stage(1, "Build the app", "build", "waiting")}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	bin, cfg := buildAndAuth(t, srv)
	return f, bin, cfg
}

// Another plan of a draft: what should be different goes to the service, a yes
// to paying only with --pay, and the new plan is shown when it is drafted.
func TestCruisePipelineAnotherSendsTheWishAndShowsTheNewPlan(t *testing.T) {
	f, bin, cfg := startPipeFake(t, "draft")
	route := "POST /api/v2/pipelines/" + fakePipelineID + "/another-plan"
	out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "another", fakePipelineID, "--wish", "fewer steps")
	if code != 0 || !strings.Contains(out, "approving either discards the other") || !strings.Contains(out, "PLAN READY TO READ") {
		t.Fatalf("another: exit %d\n%s%s", code, out, errs)
	}
	if b := f.body(route); b["wish"] != "fewer steps" || b["pay"] != nil {
		t.Errorf("sent: %v", b)
	}
	if _, _, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "another", fakePipelineID, "--wish", "fewer steps", "--pay"); code != 0 || f.body(route)["pay"] != true {
		t.Errorf("with --pay: exit %d, sent %v", code, f.body(route))
	}
	before := len(f.seen())
	if out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "another", fakePipelineID); code != exitUsage || len(f.seen()) != before {
		t.Errorf("with no --wish: exit %d, %v\n%s%s", code, f.seen()[before:], out, errs)
	}
}

// A plan is made in the background and read by its id; the card then says what the person approves.
func TestCruisePipelinePlanWaitsForTheBackgroundPlanThenShowsTheCard(t *testing.T) {
	f, bin, cfg := startPipeFake(t, "draft")
	out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "plan", "--goal", "build a weather app", "--level", "medium", "--cap", "5")
	if code != 0 {
		t.Fatalf("plan: exit %d\n%s%s", code, out, errs)
	}
	for _, want := range []string{"pipeline " + fakePipelineID, "PLAN READY TO READ", "1. Design the app (design)", "2. Build the app (build)", "model claude-sonnet-5-5, then claude-opus-5-5", "budget up to $1.50",
		"done when: the design work is finished and the tests pass", "it must leave docs/DESIGN.md with the headings Overview", "this step is also judged by tests the agent does not see",
		"what cannot be checked:", "most it can spend: $5.00", "planned by claude-opus-5-5; planning is free to you", "Next: ks cruise pipeline approve " + fakePipelineID} {
		if !strings.Contains(out, want) {
			t.Errorf("the plan card does not say %q:\n%s", want, out)
		}
	}
	b := f.body("POST /api/v2/pipelines/plan")
	if b["goal"] != "build a weather app" || b["level"] != "medium" || b["cap_microusd"] != float64(5_000_000) || b["new_project"] != true || b["workspace_b64"] != nil || b["draft_id"] != nil {
		t.Fatalf("the plan request: %v", b)
	}
	if f.planGet < 1 || f.count("GET /api/v2/pipelines/"+fakePipelineID) != 1 {
		t.Fatalf("the plan was not read back: %v", f.seen())
	}
}

// Files come from a folder or a ready draft, never both; a folder is packed and sent, a draft is named.
func TestCruisePipelinePlanFilesAreAFolderOrADraft(t *testing.T) {
	f, bin, cfg := startPipeFake(t, "draft")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.py"), []byte("print('hi')\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, errs, code := ksIn(t, bin, cfg, dir, "cruise", "pipeline", "plan", "--goal", "g", "--dir", dir, "--draft", "crd_1"); code != exitUsage || f.count("POST ") != 0 {
		t.Fatalf("both --dir and --draft: exit %d, requests %v\n%s%s", code, f.seen(), out, errs)
	}
	if out, errs, code := ksIn(t, bin, cfg, dir, "cruise", "pipeline", "plan", "--goal", "g", "--dir", dir, "--no-wait"); code != 0 || !strings.Contains(out, fakePlanRecID) {
		t.Fatalf("--dir: exit %d\n%s%s", code, out, errs)
	}
	b := f.body("POST /api/v2/pipelines/plan")
	if s, _ := b["workspace_b64"].(string); s == "" || b["new_project"] != nil {
		t.Fatalf("a folder is sent packed: %v", b)
	}
	if f.count("GET /api/v2/pipelines/plan/") != 0 {
		t.Fatalf("--no-wait read the plan: %v", f.seen())
	}
	if out, errs, code := ksIn(t, bin, cfg, dir, "cruise", "pipeline", "plan", "--goal", "g", "--draft", "crd_0123456789ab", "--no-wait"); code != 0 {
		t.Fatalf("--draft: exit %d\n%s%s", code, out, errs)
	}
	if b := f.body("POST /api/v2/pipelines/plan"); b["draft_id"] != "crd_0123456789ab" || b["workspace_b64"] != nil || b["new_project"] != nil {
		t.Fatalf("a draft is named: %v", b)
	}
}

// What cannot be sent is refused before any request.
func TestCruisePipelinePlanRefusesBadWordsBeforeAnyRequest(t *testing.T) {
	f, bin, cfg := startPipeFake(t, "draft")
	for _, args := range [][]string{
		{"plan"},
		{"plan", "--goal", "g", "--level", "extreme"},
		{"plan", "--goal", "g", "--level", "high", "--cap", "1"},
		{"plan", "--goal", "g", "--cap", "five"},
	} {
		argv := append([]string{"cruise", "pipeline"}, args...)
		if out, errs, code := ksIn(t, bin, cfg, t.TempDir(), argv...); code != exitUsage {
			t.Errorf("%v: exit %d\n%s%s", args, code, out, errs)
		}
	}
	if n := f.count("POST "); n != 0 {
		t.Fatalf("a refused command line sent %d requests: %v", n, f.seen())
	}
}

// A plan the service could not make says so in its words and sends the person to the same command.
func TestCruisePipelinePlanThatFailedSaysWhy(t *testing.T) {
	f, bin, cfg := startPipeFake(t, "draft")
	f.planEnd = map[string]any{"id": fakePlanRecID, "state": "failed", "code": "ks_pipeline_plan_invalid", "message": "The planner's plan did not meet the rules of the medium level. Nothing was recorded, and the planning was free."}
	out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "plan", "--goal", "g")
	if code != exitConflict || !strings.Contains(out+errs, "did not meet the rules of the medium level") {
		t.Fatalf("a failed plan: exit %d\n%s%s", code, out, errs)
	}
	if f.count("GET /api/v2/pipelines/"+fakePipelineID) != 0 {
		t.Fatalf("a pipeline was read for a plan that failed: %v", f.seen())
	}
}

// An approval is confirmed by the plan's digest; nothing else approves, and --yes does not.
func TestCruisePipelineApproveNeedsThePlanDigest(t *testing.T) {
	f, bin, cfg := startPipeFake(t, "draft")
	if out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "approve", fakePipelineID); code != exitUsage || f.count("POST ") != 0 {
		t.Fatalf("no --confirm: exit %d, requests %v\n%s%s", code, f.seen(), out, errs)
	}
	if out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "approve", fakePipelineID, "--yes"); code != exitUsage || f.count("POST ") != 0 {
		t.Fatalf("--yes: exit %d, requests %v\n%s%s", code, f.seen(), out, errs)
	}
	if out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "approve", fakePipelineID, "--confirm", "deadbeefdead"); code != exitUsage || f.count("POST ") != 0 {
		t.Fatalf("a wrong digest: exit %d, requests %v\n%s%s", code, f.seen(), out, errs)
	}
	out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "approve", fakePipelineID, "--confirm", fakePlanDigest[:12])
	if code != 0 || !strings.Contains(out, "the whole plan is locked") {
		t.Fatalf("approve: exit %d\n%s%s", code, out, errs)
	}
	if b := f.body("POST /api/v2/pipelines/" + fakePipelineID + "/approve"); b["plan_sha"] != fakePlanDigest {
		t.Fatalf("the approval names %v, want the whole digest", b)
	}
}

// A plan that is not a draft is not approved again here.
func TestCruisePipelineApproveRefusesAPlanThatIsNotADraft(t *testing.T) {
	f, bin, cfg := startPipeFake(t, "stopped")
	if out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "approve", fakePipelineID, "--confirm", fakePlanDigest[:12]); code != exitConflict || f.count("POST ") != 0 {
		t.Fatalf("a stopped pipeline: exit %d, requests %v\n%s%s", code, f.seen(), out, errs)
	}
}

// A stage that did not finish is answered with retry or stop and nothing else.
func TestCruisePipelineRetryAndStopSendTheirAction(t *testing.T) {
	f, bin, cfg := startPipeFake(t, "review")
	// a pipeline waiting on you is stopped only by naming it; --yes never does
	if out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "stop", fakePipelineID); code != exitUsage || f.count("POST ") != 0 {
		t.Fatalf("stop without naming it: exit %d, requests %v\n%s%s", code, f.seen(), out, errs)
	}
	if out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "stop", fakePipelineID, "--yes"); code != exitUsage || f.count("POST ") != 0 {
		t.Fatalf("stop with --yes: exit %d, requests %v\n%s%s", code, f.seen(), out, errs)
	}
	if out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "stop", fakePipelineID, "--confirm", "pl_other"); code != exitUsage || f.count("POST ") != 0 {
		t.Fatalf("stop naming another: exit %d, requests %v\n%s%s", code, f.seen(), out, errs)
	}
	for _, verb := range []string{"retry", "stop"} {
		args := []string{"cruise", "pipeline", verb, fakePipelineID}
		if verb == "stop" {
			args = append(args, "--confirm", fakePipelineID)
		}
		if out, errs, code := ksIn(t, bin, cfg, t.TempDir(), args...); code != 0 {
			t.Fatalf("%s: exit %d\n%s%s", verb, code, out, errs)
		}
		if b := f.body("POST /api/v2/pipelines/" + fakePipelineID + "/decide"); b["action"] != verb || len(b) != 1 {
			t.Fatalf("%s sent %v", verb, b)
		}
	}
}

// A running pipeline is read with its stage, its spend against the cap and the question a stage waits on.
func TestCruisePipelineShowSaysWhereItIsAndWhatItIsWaitingOn(t *testing.T) {
	f, bin, cfg := startPipeFake(t, "review")
	st := f.view["stages"].([]any)
	st[0].(map[string]any)["state"], st[0].(map[string]any)["spent_basis"], st[0].(map[string]any)["spent_microusd"] = "passed", "measured", 420000
	st[1].(map[string]any)["state"], st[1].(map[string]any)["reason"] = "review", "the project's own tests did not pass on the result"
	f.view["current_stage"], f.view["spent_microusd"] = 1, 420000
	f.view["question"] = "Stage 2 did not pass its checks: the project's own tests did not pass on the result. Retry it or stop the pipeline."
	out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "show", fakePipelineID)
	if code != 0 {
		t.Fatalf("show: exit %d\n%s%s", code, out, errs)
	}
	for _, want := range []string{"WAITING FOR YOU", "1. Design the app (design)  passed its checks", "spent $0.42", "2. Build the app (build)  needs your answer", "spent $0.42 of the $5.00 cap",
		"Retry it or stop the pipeline.", "Next: ks cruise pipeline retry " + fakePipelineID} {
		if !strings.Contains(out, want) {
			t.Errorf("show does not say %q:\n%s", want, out)
		}
	}
	if f.count("POST ") != 0 {
		t.Fatalf("a read posted: %v", f.seen())
	}
}

func TestCruisePipelineListShowsEachPipeline(t *testing.T) {
	_, bin, cfg := startPipeFake(t, "running")
	out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "list")
	if code != 0 || !strings.Contains(out, fakePipelineID) || !strings.Contains(out, "running") {
		t.Fatalf("list: exit %d\n%s%s", code, out, errs)
	}
	out, _, code = ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "list", "--json")
	var doc struct {
		Data struct {
			Count     int               `json:"count"`
			Pipelines []json.RawMessage `json:"pipelines"`
		} `json:"data"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &doc) != nil || doc.Data.Count != 1 {
		t.Fatalf("list --json: exit %d\n%s", code, out)
	}
}

// With the switch off the service reports the capability unavailable: the client says so and sends nothing.
func TestCruisePipelineIsNotAvailableWhileTheSwitchIsOff(t *testing.T) {
	f, bin, cfg := startPipeFake(t, "draft")
	f.caps = "unavailable"
	for _, args := range [][]string{{"plan", "--goal", "g"}, {"list"}, {"show", fakePipelineID}, {"approve", fakePipelineID, "--confirm", "x"}, {"retry", fakePipelineID}, {"stop", fakePipelineID}} {
		out, errs, code := ksIn(t, bin, cfg, t.TempDir(), append([]string{"cruise", "pipeline"}, args...)...)
		if code == 0 || !strings.Contains(out+errs, "cruise.pipelines") || !strings.Contains(out+errs, "unavailable") {
			t.Errorf("%v with the capability off: exit %d\n%s%s", args, code, out, errs)
		}
	}
	for _, h := range f.seen() {
		if h != "GET /api/capabilities" {
			t.Errorf("a request other than the capability read went out: %s", h)
		}
	}
}

// Every help path makes zero requests.
func TestCruisePipelineHelpMakesNoRequest(t *testing.T) {
	f, bin, cfg := startPipeFake(t, "draft")
	for _, v := range []string{"plan", "create", "list", "show", "approve", "retry", "stop"} {
		if out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", v, "--help"); code != 0 || !strings.Contains(out+errs, "ks cruise pipeline "+v) {
			t.Fatalf("help of %s: exit %d\n%s%s", v, code, out, errs)
		}
	}
	if n := len(f.seen()); n != 0 {
		t.Fatalf("help made %d requests: %v", n, f.seen())
	}
}

// A hand-written plan is recorded as a draft from a file and a folder.
func TestCruisePipelineCreateRecordsAHandWrittenPlan(t *testing.T) {
	f, bin, cfg := startPipeFake(t, "draft")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.py"), []byte("x = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plan := filepath.Join(dir, "plan.json")
	if err := os.WriteFile(plan, []byte(`{"goal":"g","cap_microusd":3000000,"stages":[{"title":"One","manifest":{}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, errs, code := ksIn(t, bin, cfg, dir, "cruise", "pipeline", "create", "--from", plan); code != exitUsage || f.count("POST ") != 0 {
		t.Fatalf("no --dir: exit %d\n%s%s", code, out, errs)
	}
	out, errs, code := ksIn(t, bin, cfg, dir, "cruise", "pipeline", "create", "--from", plan, "--dir", dir)
	if code != 0 || !strings.Contains(out, fakePipelineID) {
		t.Fatalf("create: exit %d\n%s%s", code, out, errs)
	}
	if b := f.body("POST /api/v2/pipelines"); b["goal"] != "g" || b["workspace_b64"] == nil || b["stages"] == nil {
		t.Fatalf("create sent %v", b)
	}
}

// A plan that was only a draft is discarded without being named: nothing ran.
func TestCruisePipelineStopOfADraftNeedsNoNaming(t *testing.T) {
	f, bin, cfg := startPipeFake(t, "draft")
	if out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "stop", fakePipelineID); code != 0 {
		t.Fatalf("stop of a draft: exit %d\n%s%s", code, out, errs)
	}
	if b := f.body("POST /api/v2/pipelines/" + fakePipelineID + "/decide"); b["action"] != "stop" {
		t.Fatalf("stop sent %v", b)
	}
}

// A reply that is lost (here a 503) is answered by asking again under the same key and the same body,
// and the key is in the local operation record before anything is sent.
func TestCruisePipelinePlanResendsUnderTheSameKeyWhenTheReplyIsLost(t *testing.T) {
	t.Setenv("KS_PLAN_RETRY_MS", "0")
	f, bin, cfg := startPipeFake(t, "draft")
	f.planFail = 1
	out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "plan", "--goal", "g", "--no-wait")
	if code != 0 || !strings.Contains(out, fakePlanRecID) {
		t.Fatalf("plan after a lost reply: exit %d\n%s%s", code, out, errs)
	}
	f.mu.Lock()
	keys := append([]string(nil), f.planKeys...)
	f.mu.Unlock()
	if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
		t.Fatalf("the plan request was sent under keys %v, want two sends under one key", keys)
	}
	journal, err := os.ReadFile(filepath.Join(cfg, "keepstate", "operations.jsonl"))
	if err != nil || !strings.Contains(string(journal), keys[0]) {
		t.Fatalf("the operation record does not hold the key %s: %v %s", keys[0], err, journal)
	}
}

// When every try is lost it says so, names the key, and points at the list; it never sends a fourth.
func TestCruisePipelinePlanThatNeverAnswersSaysWhatToCheck(t *testing.T) {
	t.Setenv("KS_PLAN_RETRY_MS", "0")
	f, bin, cfg := startPipeFake(t, "draft")
	f.planFail = 99
	out, errs, code := ksIn(t, bin, cfg, t.TempDir(), "cruise", "pipeline", "plan", "--goal", "g")
	if code != exitTemporary || !strings.Contains(out+errs, "3 tries") || !strings.Contains(out+errs, "ks cruise pipeline list") || !strings.Contains(out+errs, "ksop_") {
		t.Fatalf("a plan that never answered: exit %d\n%s%s", code, out, errs)
	}
	f.mu.Lock()
	keys := append([]string(nil), f.planKeys...)
	f.mu.Unlock()
	if len(keys) != 3 || keys[0] != keys[1] || keys[1] != keys[2] {
		t.Fatalf("the sends were %v, want three under one key", keys)
	}
}
