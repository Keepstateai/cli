// Cruise approve follows the account's default key per provider: KeepState's
// key binds no vault key and is said plainly; an own key binds as before.
package main

import (
	"strings"
	"testing"
)

func approveWith(t *testing.T, set func(f *fakeCtl), args ...string) (*fakeCtl, string, string, int, string) {
	t.Helper()
	f, bin, cfg := startFake(t)
	repo := demoRepo(t)
	if _, errs, code := ksIn(t, bin, cfg, repo, "cruise", "init"); code != 0 {
		t.Fatalf("init: %s", errs)
	}
	f.mu.Lock()
	set(f)
	f.mu.Unlock()
	out, errs, code := ksIn(t, bin, cfg, repo, append([]string{"cruise", "approve"}, args...)...)
	m, _ := readDraftAt(repo)
	routes := ""
	if rs, ok := m["routes"].([]any); ok {
		routes = routesWords(rs)
	}
	return f, out, errs, code, routes
}

func TestApproveDefaultKeepStateBindsNoVaultKey(t *testing.T) {
	_, out, errs, code, routes := approveWith(t, func(f *fakeCtl) { f.mkServed, f.mkHouse = true, true })
	if code != 0 || routes != "" || !strings.Contains(out, "anthropic: KeepState's key, paid from your credit") || strings.Contains(out, "vlt_anthropic1") {
		t.Fatalf("exit %d routes %q\n%s%s", code, routes, out, errs)
	}
}

func TestApproveDefaultOwnBindsTheKey(t *testing.T) {
	_, out, errs, code, routes := approveWith(t, func(f *fakeCtl) { f.mkServed = true })
	if code != 0 || routes != "anthropic=vlt_anthropic1" || strings.Contains(out, "KeepState's key") {
		t.Fatalf("exit %d routes %q\n%s%s", code, routes, out, errs)
	}
}

func TestApproveExplicitKeepStateOverridesOwnDefault(t *testing.T) {
	_, out, errs, code, routes := approveWith(t, func(f *fakeCtl) { f.mkServed = true }, "--key", "anthropic=keepstate")
	if code != 0 || routes != "" || !strings.Contains(out, "anthropic: KeepState's key, paid from your credit") {
		t.Fatalf("exit %d routes %q\n%s%s", code, routes, out, errs)
	}
}

func TestApproveExplicitVaultKeyOverridesKeepStateDefault(t *testing.T) {
	_, out, errs, code, routes := approveWith(t, func(f *fakeCtl) { f.mkServed, f.mkHouse = true, true }, "--key", "anthropic=vlt_anthropic1")
	if code != 0 || routes != "anthropic=vlt_anthropic1" || strings.Contains(out, "KeepState's key") {
		t.Fatalf("exit %d routes %q\n%s%s", code, routes, out, errs)
	}
}

func TestApproveNoKeyUsesKeepStateAndIsNotRefused(t *testing.T) {
	_, out, errs, code, routes := approveWith(t, func(f *fakeCtl) { f.mkServed, f.keyNone = true, true })
	if code != 0 || routes != "" || !strings.Contains(out, "anthropic: KeepState's key, paid from your credit") {
		t.Fatalf("exit %d routes %q\n%s%s", code, routes, out, errs)
	}
}

func TestApproveNoKeyAndNoKeepStateIsStillRefused(t *testing.T) {
	_, _, errs, code, _ := approveWith(t, func(f *fakeCtl) { f.keyNone = true })
	if code == 0 || !strings.Contains(errs, "no enabled anthropic key") {
		t.Fatalf("exit %d\n%s", code, errs)
	}
	_, _, errs, code, _ = approveWith(t, func(f *fakeCtl) { f.keyNone = true }, "--key", "anthropic=keepstate")
	if code == 0 || !strings.Contains(errs, "offers no KeepState key") {
		t.Fatalf("explicit: exit %d\n%s", code, errs)
	}
}

func TestStatusNamesTheKeySource(t *testing.T) {
	house := map[string]any{"binding_version": float64(1), "ladder": []any{map[string]any{"family": "anthropic", "model": "x"}}, "routes": []any{}}
	if l := jobKeyLine(house); l != "anthropic: KeepState's key, paid from your credit" {
		t.Fatalf("house: %q", l)
	}
	own := map[string]any{"binding_version": float64(1), "ladder": house["ladder"], "routes": []any{map[string]any{"provider": "anthropic", "key_id": "vlt_a"}}}
	if l := jobKeyLine(own); l != "anthropic: your own key vlt_a" {
		t.Fatalf("own: %q", l)
	}
}
