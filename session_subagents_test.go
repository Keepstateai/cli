package main

// ks session agents: the helper agents of a session, as the service lists them.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type subagentsCtl struct {
	mu     sync.Mutex
	active bool
}

func (c *subagentsCtl) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	env := func(data any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 2, "data": data})
	}
	switch {
	case r.URL.Path == "/api/capabilities":
		fmt.Fprint(w, `{"schema_version":2,"data":{"registry_version":"t","build":"b","fetched_at":"x","price_book":"v1.3","capabilities":[{"id":"agent.workspace","availability":"available","summary":"s","surface":"api"}],"limits":{}}}`)
	case r.URL.Path == "/api/v2/sessions":
		env(map[string]any{"items": []any{map[string]any{"id": "fleetsub0000000000000000000000001", "short_id": "fleetsub0000", "name": "c", "runtime_state": "running", "record_id": "session_1"}}, "next_cursor": ""})
	case r.URL.Path == "/api/v2/sessions/session_1/subagents":
		if !c.active {
			env(map[string]any{"session_id": "session_1", "active": []any{}, "recent": []any{}, "note": "n"})
			return
		}
		env(map[string]any{"session_id": "session_1", "note": "n",
			"active": []any{map[string]any{"id": "toolu_c", "description": "Run the tests", "type": "general-purpose", "state": "running", "started_at": "2026-12-07T10:00:00Z", "last_status": "Bash", "seconds": 130}},
			"recent": []any{map[string]any{"id": "toolu_a", "description": "Scan the billing code", "type": "Explore", "state": "done", "seconds": 61}}})
	default:
		w.WriteHeader(404)
	}
}

func TestSessionAgentsListsTheHelpersAndSaysWhenThereAreNone(t *testing.T) {
	c := &subagentsCtl{}
	syncFixture(t, &c.mu)
	srv := httptest.NewServer(c)
	defer srv.Close()
	bin, cfg := buildAndAuth(t, srv)
	env := fastEnv(cfg)
	repo := project(t)
	out, _, code := auditExec(t, bin, cfg, repo, env, "session", "agents", "fleetsub")
	if code != 0 || !strings.Contains(out, "no helper agents running") {
		t.Fatalf("none: %d\n%s", code, out)
	}
	c.mu.Lock()
	c.active = true
	c.mu.Unlock()
	out, _, code = auditExec(t, bin, cfg, repo, env, "session", "agents", "fleetsub")
	for _, want := range []string{"1 helper agent(s) running", "Run the tests (general-purpose) · running 2m10s · latest tool Bash", "Scan the billing code (Explore) · done after 1m1s"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("missing %q: %d\n%s", want, code, out)
		}
	}
	out, _, code = auditExec(t, bin, cfg, repo, env, "session", "agents", "fleetsub", "--json")
	if code != 0 || !strings.Contains(out, `"description": "Run the tests"`) && !strings.Contains(out, `"description":"Run the tests"`) {
		t.Fatalf("json: %d\n%s", code, out)
	}
}

// A service that does not have the route answers its console page with a 404:
// the client says so in plain words and never prints the page.
func TestSessionAgentsSaysPlainlyWhenTheServiceLacksTheRoute(t *testing.T) {
	c := &subagentsCtl{}
	syncFixture(t, &c.mu)
	inner := http.Handler(c)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/subagents") {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(404)
			fmt.Fprint(w, "<!doctype html><title>KeepState console</title><style>:root{--a:1}</style>")
			return
		}
		inner.ServeHTTP(w, r)
	}))
	defer srv.Close()
	bin, cfg := buildAndAuth(t, srv)
	out, errOut, code := auditExec(t, bin, cfg, project(t), fastEnv(cfg), "session", "agents", "fleetsub")
	all := out + errOut
	if code == 0 || !strings.Contains(all, "Sub-agent view is not available on this service yet") {
		t.Fatalf("want the plain line: %d\n%s", code, all)
	}
	if strings.Contains(all, "<") || strings.Contains(all, "doctype") || strings.Contains(all, "style") {
		t.Fatalf("a web page was printed:\n%s", all)
	}
}

func TestPlainBodyNeverShowsAWebPage(t *testing.T) {
	for _, in := range []string{"<!doctype html><title>x</title>", "  <html><body>hi</body></html>", "Not Found <!DOCTYPE html>"} {
		if got := plainBody([]byte(in)); strings.Contains(got, "<") || !strings.Contains(got, "web page") {
			t.Errorf("%q -> %q", in, got)
		}
	}
	if got := plainBody([]byte("plain words")); got != "plain words" {
		t.Errorf("plain text changed: %q", got)
	}
	if got := plainBody([]byte(strings.Repeat("x", 1000))); len([]rune(got)) > 304 {
		t.Errorf("long text not cut: %d", len(got))
	}
}
