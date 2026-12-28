// A resume runs or drops waiting work only where the service says it keeps it
// apart, only what was named, and a drop only after it is confirmed.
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

type resumeCtl struct {
	mu    sync.Mutex
	rule  bool
	empty bool
	// breaks: the second reading of what the service serves fails
	breaks bool
	cause  string
	// parked: the agent reads its session as not running
	parked bool
	reads  int
	bodies []string
}

func (c *resumeCtl) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	env := func(data any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 2, "data": data})
	}
	switch r.URL.Path {
	case "/api/capabilities":
		c.reads++
		if c.breaks && c.reads > 1 {
			w.WriteHeader(500)
			return
		}
		rows := `{"id":"agent.workspace","availability":"available","summary":"s","surface":"api"}`
		if c.rule {
			rows += `,{"id":"session.resume.waiting","availability":"available","summary":"s","surface":"api"}`
		}
		fmt.Fprintf(w, `{"schema_version":2,"data":{"registry_version":"t","build":"b","fetched_at":"x","price_book":"v1.3","capabilities":[%s],"limits":{}}}`, rows)
	case "/api/v2/sessions":
		env(map[string]any{"items": []any{map[string]any{"id": "fleetres0000000000000000000000001", "short_id": "fleetres0000", "name": "checkout", "runtime_state": "parked", "record_id": "session_1"}}, "next_cursor": ""})
	case "/api/v2/agents":
		agent := map[string]any{"id": "agent_1", "session_id": "session_1", "name": "main", "is_primary": true}
		if c.parked {
			agent["session_runtime"] = map[string]any{"state": "parked", "note": "n"}
		}
		env(map[string]any{"items": []any{agent}})
	case "/api/v2/agents/agent_1/pending":
		items := []any{map[string]any{"task_id": "tsk_2", "summary": "write the release notes", "waits_resume": true, "hold_cause": c.cause}}
		if c.empty {
			items = []any{}
		}
		env(map[string]any{"agent_id": "agent_1", "pending": items})
	case "/api/v2/sessions/session_1/resume":
		b, _ := io.ReadAll(r.Body)
		c.bodies = append(c.bodies, string(b))
		env(map[string]any{"session_id": "session_1", "runtime_state": "running", "note": ""})
	default:
		w.WriteHeader(404)
	}
}

func TestResumeRunsOrDropsOnlyWhereTheServiceKeepsWaitingWork(t *testing.T) {
	c := &resumeCtl{cause: "paused"}
	syncFixture(t, &c.mu)
	srv := httptest.NewServer(c)
	defer srv.Close()
	bin, cfg := buildAndAuth(t, srv)
	dir := t.TempDir()
	env := fastEnv(cfg)
	resume := func(args ...string) (string, int, []string) {
		c.mu.Lock()
		c.bodies, c.reads = nil, 0
		c.mu.Unlock()
		out, errs, code := auditExec(t, bin, cfg, dir, env, append([]string{"agent", "resume", "main", "--session", "fleetres"}, args...)...)
		c.mu.Lock()
		defer c.mu.Unlock()
		return out + errs, code, c.bodies
	}
	// an older service: neither word is sent, and nothing is resumed
	for _, flag := range []string{"--run-waiting", "--drop-waiting"} {
		said, code, bodies := resume(flag, "--yes")
		if code == 0 || len(bodies) != 0 || !strings.Contains(said, "does not say it takes "+flag) || !strings.Contains(said, "Nothing was resumed, run or dropped") {
			t.Errorf("%s on an older service: %d, sent %q\n%s", flag, code, bodies, said)
		}
	}
	if _, code, bodies := resume(); code != 0 || len(bodies) != 1 || strings.Contains(bodies[0], "waiting") {
		t.Errorf("a plain resume: %d %q", code, bodies)
	}
	// a service whose list cannot be read is refused the same way
	c.mu.Lock()
	c.rule, c.breaks = true, true
	c.mu.Unlock()
	for _, flag := range []string{"--run-waiting", "--drop-waiting"} {
		said, code, bodies := resume(flag, "--yes")
		if code != exitTemporary || len(bodies) != 0 || !strings.Contains(said, "does not say it takes "+flag) || !strings.Contains(said, "Nothing was resumed, run or dropped") {
			t.Errorf("%s with an unreadable list: %d, sent %q\n%s", flag, code, bodies, said)
		}
	}
	c.mu.Lock()
	c.breaks = false
	c.mu.Unlock()
	said, code, bodies := resume("--run-waiting")
	if code != 0 || len(bodies) != 1 || !strings.Contains(bodies[0], `"waiting":"run"`) || !strings.Contains(bodies[0], `"seen":["tsk_2"]`) || !strings.Contains(said, "to run: write the release notes") {
		t.Errorf("run: %d %q\n%s", code, bodies, said)
	}
	// a drop names first and is confirmed
	said, code, bodies = resume("--drop-waiting")
	if code != exitUsage || len(bodies) != 0 || !strings.Contains(said, "to drop: write the release notes") || !strings.Contains(said, "--yes") {
		t.Errorf("an unconfirmed drop: %d %q\n%s", code, bodies, said)
	}
	if _, code, bodies = resume("--drop-waiting", "--yes"); code != 0 || len(bodies) != 1 || !strings.Contains(bodies[0], `"waiting":"drop"`) || !strings.Contains(bodies[0], `"seen":["tsk_2"]`) {
		t.Errorf("a confirmed drop: %d %q", code, bodies)
	}
	// nothing waits: nothing is named, so no word about it is sent
	c.mu.Lock()
	c.empty = true
	c.mu.Unlock()
	said, code, bodies = resume("--drop-waiting")
	if code != 0 || len(bodies) != 1 || strings.Contains(bodies[0], "waiting") || !strings.Contains(said, "nothing waits in this session") {
		t.Errorf("an empty queue: %d %q\n%s", code, bodies, said)
	}
}
