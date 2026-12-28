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

type warnCtl struct {
	mu    sync.Mutex
	offer bool
	sent  []string
}

func (c *warnCtl) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	env := func(data any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 2, "data": data})
	}
	switch {
	case r.URL.Path == "/api/capabilities":
		rows := `{"id":"agent.workspace","availability":"available","summary":"s","surface":"api"}`
		if c.offer {
			rows += `,{"id":"billing.warnings","availability":"available","summary":"s","surface":"api"}`
		}
		fmt.Fprintf(w, `{"schema_version":2,"data":{"registry_version":"t","build":"b","fetched_at":"x","price_book":"v1.3","capabilities":[%s],"limits":{}}}`, rows)
	case strings.HasSuffix(r.URL.Path, "/credit-warnings"):
		b, _ := io.ReadAll(r.Body)
		c.sent = append(c.sent, r.Method+" "+r.URL.Path+" "+string(b))
		env(map[string]any{"low_microusd": 5000000, "last_microusd": 2000000, "chosen": r.Method == "PUT"})
	default:
		w.WriteHeader(404)
	}
}

func TestCreditWarningsShowAndSet(t *testing.T) {
	c := &warnCtl{offer: true}
	syncFixture(t, &c.mu)
	srv := httptest.NewServer(c)
	defer srv.Close()
	bin, cfg := buildAndAuth(t, srv)
	dir := t.TempDir()
	env := fastEnv(cfg)
	run := func(args ...string) (string, int, []string) {
		c.mu.Lock()
		c.sent = nil
		c.mu.Unlock()
		out, errs, code := auditExec(t, bin, cfg, dir, env, args...)
		c.mu.Lock()
		defer c.mu.Unlock()
		return out + errs, code, c.sent
	}
	said, code, sent := run("credit", "warnings")
	if code != 0 || len(sent) != 1 || !strings.HasPrefix(sent[0], "GET /api/v2/credit-warnings") || !strings.Contains(said, "your account is told when less than $5.00 of credit is left, and again below $2.00 (the service's own amounts)") {
		t.Errorf("show: %d %q\n%s", code, sent, said)
	}
	said, code, sent = run("credit", "warnings", "set", "--first", "5", "--again", "2", "--organization", "org_a")
	if code != 0 || len(sent) != 1 || !strings.HasPrefix(sent[0], "PUT /api/v2/orgs/org_a/credit-warnings") || !strings.Contains(sent[0], `"low_microusd":5000000`) || !strings.Contains(sent[0], `"last_microusd":2000000`) || !strings.Contains(said, "Saved. organization org_a is told") {
		t.Errorf("set: %d %q\n%s", code, sent, said)
	}
	for _, args := range [][]string{{"--first", "5"}, {"--first", "five", "--again", "2"}, {"--first", "0.001", "--again", "1"}} {
		if _, code, sent := run(append([]string{"credit", "warnings", "set"}, args...)...); code != exitUsage || len(sent) != 0 {
			t.Errorf("%v: %d %q", args, code, sent)
		}
	}
	c.mu.Lock()
	c.offer = false
	c.mu.Unlock()
	if said, code, sent := run("credit", "warnings"); code == 0 || len(sent) != 0 || !strings.Contains(said, "billing.warnings") {
		t.Errorf("an older service: %d %q\n%s", code, sent, said)
	}
}
