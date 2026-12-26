// What the service does since 2026-12-26, as the built binary against a fake
// control plane: going back saves first, the library check, the maker's price,
// free credit for models, a few hidden tests, a queue that is not held, and an
// account that waits to be erased. Each fake also stands for a service without
// the change (the field is missing), and then nothing is said about it.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type svcCtl struct {
	mu       sync.Mutex
	old      bool              // a service without these changes
	refuse   map[string]string // "METHOD path" -> error code
	status   map[string]int    // the refusal's status
	routes   map[string]any    // "METHOD path" -> data
	raw      map[string]string // "METHOD path" -> body served as it is
	sent     []string
	accepted map[string]bool // answered 202, the outcome on operation op_1
}

func (c *svcCtl) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, _ := io.ReadAll(r.Body)
	key := r.Method + " " + r.URL.Path
	c.sent = append(c.sent, key+" "+string(b))
	w.Header().Set("Content-Type", "application/json")
	if code := c.refuse[key]; code != "" {
		w.WriteHeader(c.status[key])
		msg := "the service's words. Going back without saving is your own choice: choose it in the console, or send unsaved_work=\"discard\""
		if code == "ks_account_waiting_erasure" {
			msg = "this account is waiting to be erased: nothing of it starts, runs or is charged. Sign in on the website to keep it"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 2, "error": map[string]any{"code": code, "type": code,
			"message": msg, "next_action": "https://ctl.example/account/waiting"}})
		return
	}
	if c.accepted[key] {
		w.WriteHeader(202)
		fmt.Fprint(w, `{"schema_version":2,"data":{"operation_id":"op_1","state":"running"}}`)
		return
	}
	if key == "GET /api/v2/openapi.json" {
		if c.old {
			fmt.Fprint(w, `{"openapi":"3.1.0"}`)
		} else {
			fmt.Fprint(w, `{"openapi":"3.1.0","components":{"schemas":{"restoreBody":{"properties":{"unsaved_work":{"type":"string"}}}}}}`)
		}
		return
	}
	if raw, ok := c.raw[key]; ok {
		fmt.Fprint(w, raw)
		return
	}
	if data, ok := c.routes[key]; ok {
		_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 2, "data": data})
		return
	}
	w.WriteHeader(404)
	fmt.Fprint(w, `{"schema_version":2,"error":{"code":"ks_not_found","type":"ks_not_found","message":"no route"}}`)
}

func (c *svcCtl) last(key string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := len(c.sent) - 1; i >= 0; i-- {
		if strings.HasPrefix(c.sent[i], key+" ") {
			return strings.TrimPrefix(c.sent[i], key+" ")
		}
	}
	return ""
}

func svcStart(t *testing.T, c *svcCtl) func(args ...string) (string, string, int) {
	t.Helper()
	syncFixture(t, &c.mu)
	srv := httptest.NewServer(c)
	t.Cleanup(srv.Close)
	bin, cfg := buildAndAuth(t, srv)
	env := fastEnv(cfg)
	return func(args ...string) (string, string, int) {
		return auditExec(t, bin, cfg, t.TempDir(), env, args...)
	}
}

func svcRoutes(more map[string]any) map[string]any {
	routes := map[string]any{
		"GET /api/v2/sessions": map[string]any{"items": []any{map[string]any{"id": "fleetsvc0000000000000000000000001", "short_id": "fleetsvc0000", "name": "c", "runtime_state": "running", "record_id": "session_1"}}, "next_cursor": ""},
		"GET /api/v2/agents":   map[string]any{"items": []any{map[string]any{"id": "agent_1", "session_id": "session_1", "name": "main", "is_primary": true}}},
	}
	for k, v := range more {
		routes[k] = v
	}
	return routes
}

const svcCaps = `{"schema_version":2,"data":{"registry_version":"t","build":"b","fetched_at":"x","price_book":"v1.3","capabilities":[{"id":"agent.workspace","availability":"available","summary":"s","surface":"api"},{"id":"agents.stop","availability":"available","summary":"s","surface":"api"},{"id":"org_library","availability":"available","summary":"s","surface":"api"},{"id":"session.list","availability":"available","summary":"s","surface":"api"}],"limits":{}}}`

func wantAll(t *testing.T, what, got string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, got)
		}
	}
}

func wantNone(t *testing.T, what, got string, nots ...string) {
	t.Helper()
	for _, w := range nots {
		if strings.Contains(got, w) {
			t.Errorf("%s says %q:\n%s", what, w, got)
		}
	}
}

func TestService1226GoingBackSavesFirst(t *testing.T) {
	answer := map[string]any{"session_id": "session_1", "checkpoint_id": "ck_1", "continuation": "exact_runtime", "stack_compatibility": "verified",
		"unsaved_work": "saved", "saved_checkpoint": map[string]any{"id": "ck_new", "name": "Before going back to 2026-12-26 10:00 UTC"}}
	c := &svcCtl{raw: map[string]string{"GET /api/capabilities": svcCaps}, routes: svcRoutes(map[string]any{
		"GET /api/v2/sessions/session_1":          map[string]any{"id": "session_1", "revision": 7, "execution_epoch": 3},
		"POST /api/v2/sessions/session_1/restore": answer,
		"GET /api/v2/sessions/session_1/checkpoints": map[string]any{"items": []any{map[string]any{"id": "ck_new", "state": "valid", "usable": true, "position": 1,
			"name": "Before going back to 2026-12-26 10:00 UTC"}}, "next_cursor": ""},
	})}
	run := svcStart(t, c)
	restore := []string{"session", "restore", "fleetsvc", "--checkpoint", "ck_1", "--reason", "broke"}
	out, errs, code := run(restore...)
	if code != 0 {
		t.Fatalf("restore: %d\n%s%s", code, out, errs)
	}
	wantAll(t, "restore", out, "saved first", "ck_new", "Before going back to 2026-12-26 10:00 UTC")
	wantAll(t, "restore progress", errs, "saves the current work first")
	wantNone(t, "the default body", c.last("POST /api/v2/sessions/session_1/restore"), "unsaved_work")

	out, errs, code = run("session", "checkpoints", "fleetsvc")
	wantAll(t, "checkpoints", out+errs, "Before going back to 2026-12-26 10:00 UTC")

	answer["unsaved_work"] = "discarded"
	delete(answer, "saved_checkpoint")
	out, errs, code = run(append(restore, "--discard-unsaved")...)
	if code != 0 {
		t.Fatalf("discard: %d\n%s%s", code, out, errs)
	}
	wantAll(t, "discard body", c.last("POST /api/v2/sessions/session_1/restore"), `"unsaved_work":"discard"`)
	wantAll(t, "discard", out, "not saved")

	for name, st := range map[string]int{"ks_save_not_possible": 409, "ks_point_not_protected": 409, "ks_save_before_restore_failed": 502,
		"ks_restore_save_in_progress": 504, "ks_restore_in_progress": 409} {
		c.mu.Lock()
		c.refuse = map[string]string{"POST /api/v2/sessions/session_1/restore": name}
		c.status = map[string]int{"POST /api/v2/sessions/session_1/restore": st}
		c.mu.Unlock()
		out, errs, code = run(restore...)
		want := "--discard-unsaved"
		if name == "ks_restore_in_progress" {
			want = "ks session show"
		}
		wantAll(t, name, errs, name, want, "Next:")
		wantNone(t, name, errs, "send unsaved_work", "Remote work started: unknown")
		if code == 0 {
			t.Errorf("%s: exit 0", name)
		}
	}

	// the live service answers 202 and keeps the refusal on the operation
	c.mu.Lock()
	c.refuse = nil
	c.accepted = map[string]bool{"POST /api/v2/sessions/session_1/restore": true}
	c.raw["GET /api/operations/op_1"] = `{"schema_version":2,"data":{"operation_id":"op_1","state":"failed","http_status":502,"response":{"schema_version":2,"error":{"code":"ks_save_before_restore_failed","type":"ks_save_before_restore_failed","message":"the current work could not be saved. Going back without saving is your own choice: x"}}}}`
	c.mu.Unlock()
	_, errs, code = run(restore...)
	wantAll(t, "refusal through the operation", errs, "the current work could not be saved [ks_save_before_restore_failed]", "--discard-unsaved")
	wantNone(t, "refusal through the operation", errs, "Remote work started: unknown", "your own choice")
	if code != exitTemporary {
		t.Errorf("operation refusal: exit %d", code)
	}

	c.mu.Lock()
	c.accepted, c.old = nil, true
	delete(answer, "unsaved_work")
	c.mu.Unlock()
	out, errs, code = run(restore...)
	if code != 0 {
		t.Fatalf("old service: %d\n%s%s", code, out, errs)
	}
	wantNone(t, "old service", out+errs, "current work", "saves the current work")
}

func TestService1226TheLibraryCheck(t *testing.T) {
	check := map[string]any{"state": "waiting", "words": "Waits for an owner or admin.", "version": 1, "added_by": "Ann", "note": "first try",
		"files": []string{"src/a.go", "node_modules/ (not listed file by file)"}, "conversation": "Everyone who can use it can read its files and its whole conversation.", "may_decide": false}
	entry := map[string]any{"id": "lib_1", "handle": "helper", "title": "Helper", "state": "active", "revision": 1, "your_role": "member", "harness": "claude-code", "model": "m", "check": check}
	c := &svcCtl{raw: map[string]string{"GET /api/capabilities": svcCaps}, routes: svcRoutes(map[string]any{
		"GET /api/v2/orgs/org_a/library": map[string]any{"items": []any{entry}, "next_cursor": ""},
		"GET /api/v2/library/lib_1":      entry,
		"GET /api/v2/library/lib_1/versions": map[string]any{"items": []any{
			map[string]any{"seq": 2, "state": "withdrawn", "review_state": "declined", "review_reason": "it holds a password", "published_at": "2026-12-26T10:00:00Z"},
			map[string]any{"seq": 1, "state": "withdrawn", "review_state": "replaced", "published_at": "2026-12-25T10:00:00Z"}}},
		"POST /api/v2/library/lib_1/versions/2/review": map[string]any{"seq": 2, "state": "withdrawn", "review_state": "declined"},
		"POST /api/v2/library/lib_1/versions":          map[string]any{"seq": 3, "state": "pending", "review_state": "waiting", "review_words": "Waits for an owner or admin."},
	})}
	run := svcStart(t, c)
	out, errs, code := run("library", "show", "@helper", "--organization", "org_a")
	if code != 0 {
		t.Fatalf("show: %d\n%s", code, errs)
	}
	wantAll(t, "show", out, "Waits for an owner or admin", "src/a.go", "node_modules/", "Ann", "first try", "whole conversation", "Not let in", "it holds a password", "replaced")
	out, _, _ = run("library", "list", "--organization", "org_a")
	wantAll(t, "list", out, "waits for an owner or admin")
	out, _, _ = run("library", "publish", "@helper", "--save-now", "--organization", "org_a")
	wantAll(t, "publish", out, "Waits for an owner or admin")
	out, errs, code = run("library", "review", "@helper", "2", "decline", "--reason", "it holds a password", "--organization", "org_a")
	if code != 0 {
		t.Fatalf("decline: %d\n%s%s", code, out, errs)
	}
	wantAll(t, "decline body", c.last("POST /api/v2/library/lib_1/versions/2/review"), `"reason":"it holds a password"`)
	run("library", "review", "@helper", "2", "approve", "--organization", "org_a")
	wantNone(t, "approve body", c.last("POST /api/v2/library/lib_1/versions/2/review"), "reason")
	c.mu.Lock()
	c.refuse = map[string]string{"POST /api/v2/library/lib_1/versions/2/review": "ks_library_reason_required"}
	c.status = map[string]int{"POST /api/v2/library/lib_1/versions/2/review": 422}
	c.mu.Unlock()
	_, errs, code = run("library", "review", "@helper", "2", "decline", "--organization", "org_a")
	wantAll(t, "no reason", errs, "--reason")
	if code != exitIntegrity {
		t.Errorf("no reason: exit %d", code)
	}
}

func TestService1226TheMakersPrice(t *testing.T) {
	model := map[string]any{"id": "claude-x", "name": "Claude X", "offer": map[string]any{"standing": "offered"}, "tested_on": "2.1.251",
		"price": map[string]any{"standing": "priced", "list_microusd_per_mtok": map[string]any{"input": 2000000, "output": 10000000},
			"list_long_context": map[string]any{"above_prompt_tokens": 200000, "input": 4000000, "output": 15000000}},
		"managed_offer": map[string]any{"standing": "offered", "charged_microusd_per_mtok": map[string]any{"input": 2080000, "output": 10400000}}}
	doc := map[string]any{"catalog_version": "c1", "served_at": "x", "models": []any{},
		"harnesses": []any{map[string]any{"id": "claude-code", "name": "Claude Code", "provider": "anthropic", "offer": map[string]any{"standing": "offered"}, "models": []any{model}}}}
	c := &svcCtl{routes: map[string]any{"GET /api/v2/models": doc}}
	run := svcStart(t, c)
	out, errs, code := run("cruise", "models")
	if code != 0 {
		t.Fatalf("models: %d\n%s", code, errs)
	}
	wantAll(t, "models", out, "$2.00 read, $10.00 written", "$4.00 read, $15.00 written", "200,000", "plus 4%", "KeepState charges nothing", "Claude Code 2.1.251")
	c.mu.Lock()
	delete(model, "price")
	delete(model, "tested_on")
	c.mu.Unlock()
	out, _, _ = run("cruise", "models")
	wantNone(t, "a catalog without prices", out, "what the models cost", "plus 4%")
}

func TestService1226AFewHiddenTests(t *testing.T) {
	job := map[string]any{"id": "job_1", "state": "review", "goal": "g", "verdict": "unseen-few-failed", "key_sources": map[string]any{}}
	status := map[string]any{"job_id": "job_1", "state": "review", "state_label": "Waiting for your decision", "verdict": "unseen-few-failed",
		"decided": map[string]any{"code": "unseen-tests-few-failed", "words": "1 of 8 tests the agent can't see did not pass.", "advice": "Look at the result and choose."},
		"review": map[string]any{"reason": "unseen-few-failed", "attempts": []any{}, "options": []any{
			map[string]any{"action": "use_on_page", "label": "Use the result", "effect": "a person accepts these files"}}},
		"next_actions": []any{map[string]any{"action": "use_on_page", "label": "Use the result: on the job's page"}}}
	c := &svcCtl{raw: map[string]string{}, routes: map[string]any{}}
	set := func(j, s map[string]any) {
		c.mu.Lock()
		defer c.mu.Unlock()
		jb, _ := json.Marshal(j)
		sb, _ := json.Marshal(s)
		c.raw["GET /api/jobs/job_1"], c.raw["GET /api/jobs/job_1/status"] = string(jb), string(sb)
	}
	set(job, status)
	run := svcStart(t, c)
	out, errs, code := run("cruise", "status", "job_1")
	if code != 0 {
		t.Fatalf("status: %d\n%s", code, errs)
	}
	wantAll(t, "status", out, "a few hidden tests did not pass", "1 of 8 tests", "/console/jobs/job_1", "no command does it")
	out, _, _ = run("cruise", "review", "job_1")
	wantAll(t, "review", out, "/console/jobs/job_1", "1 of 8 tests")
	wantNone(t, "review", out, "no client command for use_on_page")

	words := "Accepted by a person although 1 of 8 tests you do not see did not pass."
	set(map[string]any{"id": "job_1", "state": "accepted", "goal": "g", "verdict": "accepted-by-person", "artifact_sha": "ab", "key_sources": map[string]any{}},
		map[string]any{"job_id": "job_1", "state": "accepted", "state_label": words, "verdict": "accepted-by-person",
			"result": map[string]any{"badge": "accepted_by_person", "artifact_sha256": "ab"}})
	out, _, _ = run("cruise", "status", "job_1")
	wantAll(t, "accepted status", out, words)
	out, _, _ = run("cruise", "result", "job_1")
	wantAll(t, "accepted result", out, "Accepted by a person")
	wantNone(t, "accepted result", out, "does not know")

	set(map[string]any{"id": "job_1", "state": "running", "goal": "g", "key_sources": map[string]any{}}, map[string]any{"job_id": "job_1", "state": "running"})
	out, _, _ = run("cruise", "status", "job_1")
	wantNone(t, "a running job", out, "hidden tests", "/console/jobs/")
}

func TestService1226AStopWithNothingWaitingHoldsNothing(t *testing.T) {
	stop := map[string]any{"session_runtime_state": "running", "charges": "still charged", "held_tasks": []string{}, "hold": nil,
		"note": "the agent is stopped. Nothing was waiting, so its queue is not held: your next message runs"}
	c := &svcCtl{raw: map[string]string{"GET /api/capabilities": svcCaps}, routes: svcRoutes(map[string]any{"POST /api/v2/agents/agent_1/stop": stop})}
	run := svcStart(t, c)
	out, errs, code := run("agent", "stop", "main", "--session", "fleetsvc", "--confirm", "main")
	if code != 0 {
		t.Fatalf("stop: %d\n%s", code, errs)
	}
	wantAll(t, "stop", out, "queue is not held")
	wantNone(t, "stop", out, "the queue is held", "wait and nothing further starts")
	c.mu.Lock()
	stop["hold"], stop["held_tasks"], stop["note"] = map[string]any{"id": "hold_1"}, []string{"tsk_2"}, ""
	c.mu.Unlock()
	out, _, _ = run("agent", "stop", "main", "--session", "fleetsvc", "--confirm", "main")
	wantAll(t, "held stop", out, "the queue is held (hold_1)", "1 instruction(s) wait")
	out, _, _ = run("agent", "stop", "--help")
	wantNone(t, "stop help", out, "its queue is held")
}

func TestService1226AnAccountThatWaitsToBeErased(t *testing.T) {
	c := &svcCtl{raw: map[string]string{"GET /api/capabilities": svcCaps}, refuse: map[string]string{"GET /api/v2/sessions": "ks_account_waiting_erasure"}, status: map[string]int{"GET /api/v2/sessions": 403}}
	run := svcStart(t, c)
	_, errs, code := run("session", "list")
	if code != exitAuth {
		t.Errorf("exit %d", code)
	}
	wantAll(t, "waiting", errs, "waiting to be erased", "https://ctl.example/account/waiting")
	wantNone(t, "waiting", errs, "Next: ks login")
}

// The app asks before going back, as the web page does: saving first is the
// pick it starts on, and going without it is a move and an Enter.
func TestService1226TheAppAsksBeforeGoingBack(t *testing.T) {
	restore, _, _ := lookup(registry, []string{"session", "restore"})
	argv := []string{"session", "restore", "abc", "--checkpoint", "ck_1", "--reason", "r"}
	if !restoreAsks(restore, argv, []string{"abc"}) {
		t.Error("a restore is not asked about")
	}
	if restoreAsks(restore, append(argv, "--discard-unsaved"), []string{"abc"}) {
		t.Error("a choice already made is asked again")
	}
	if restoreAsks(restore, argv[:3], []string{"abc"}) {
		t.Error("a command missing its saved point is asked about")
	}
	card := strings.Join(restoreCard(0).render(100), "\n")
	wantAll(t, "card", card, "> ", "Save now first, then go back", "Go back without saving")
	for i, line := range strings.Split(card, "\n") {
		if strings.Contains(line, "> ") && !strings.Contains(line, "Save now first") {
			t.Errorf("line %d: the pick is not on saving first: %s", i, line)
		}
	}
}
