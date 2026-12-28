package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Pipelines run on a person's own account only. In an organization's context
// nothing of one is started, changed or spent, and a read says whose it shows.
func TestPipelinesRefuseToWorkFromAnOrganizationsContext(t *testing.T) {
	f, bin, cfg := startPipeFake(t, "draft")
	dir := t.TempDir()
	// what ks context use org_a records for this service
	var tok struct{ Ctl string }
	raw, err := os.ReadFile(filepath.Join(cfg, "keepstate", "token.json"))
	if err != nil || json.Unmarshal(raw, &tok) != nil {
		t.Fatal(err)
	}
	ctx, _ := json.Marshal(map[string]string{strings.TrimRight(tok.Ctl, "/"): "org_a"})
	if err := os.WriteFile(filepath.Join(cfg, "keepstate", "context.json"), ctx, 0o600); err != nil {
		t.Fatal(err)
	}
	plan := dir + "/plan.json"
	if err := os.WriteFile(plan, []byte(`{"goal":"g","cap_microusd":1,"stages":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"plan":    {"cruise", "pipeline", "plan", "--goal", "g"},
		"create":  {"cruise", "pipeline", "create", "--from", plan},
		"answer":  {"cruise", "pipeline", "answer", fakePlanRecID, "--stop"},
		"approve": {"cruise", "pipeline", "approve", fakePipelineID, "--yes"},
		"another": {"cruise", "pipeline", "another", fakePipelineID, "--wish", "fewer steps"},
		"retry":   {"cruise", "pipeline", "retry", fakePipelineID, "--goal", "other"},
		"stop":    {"cruise", "pipeline", "stop", fakePipelineID, "--confirm", fakePipelineID},
	} {
		before := len(f.seen())
		out, errs, code := ksIn(t, bin, cfg, dir, args...)
		if code != exitUsage || !strings.Contains(out+errs, "organization org_a") || !strings.Contains(out+errs, "ks context use personal") {
			t.Errorf("%s: exit %d\n%s%s", name, code, out, errs)
		}
		if got := f.seen()[before:]; len(got) != 0 {
			t.Errorf("%s asked the service before refusing: %v", name, got)
		}
		out, errs, code = ksIn(t, bin, cfg, dir, append(append([]string{}, args...), "--json")...)
		if code != exitUsage || !strings.Contains(out+errs, `"code":"ks_context_unsupported"`) || !strings.Contains(out+errs, `"work_started":"no"`) {
			t.Errorf("%s --json: exit %d\n%s%s", name, code, out, errs)
		}
	}
	for name, args := range map[string][]string{"list": {"cruise", "pipeline", "list"}, "show": {"cruise", "pipeline", "show", fakePipelineID}} {
		out, errs, code := ksIn(t, bin, cfg, dir, args...)
		if code != 0 || !strings.HasPrefix(out, ownPipelinesLine+"\n") {
			t.Errorf("%s: exit %d\n%s%s", name, code, out, errs)
		}
		out, _, code = ksIn(t, bin, cfg, dir, append(append([]string{}, args...), "--json")...)
		if code != 0 || !strings.HasPrefix(out, "{") {
			t.Errorf("%s --json: exit %d, the output is not only the answer:\n%s", name, code, out)
		}
	}
}
