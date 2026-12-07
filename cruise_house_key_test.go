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
	if code != 0 || routes != "anthropic=keepstate" || !strings.Contains(out, "anthropic: KeepState's key, paid from your credit") || strings.Contains(out, "vlt_anthropic1") {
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
	if code != 0 || routes != "anthropic=keepstate" || !strings.Contains(out, "anthropic: KeepState's key, paid from your credit") {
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
	if code != 0 || routes != "anthropic=keepstate" || !strings.Contains(out, "anthropic: KeepState's key, paid from your credit") {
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

func TestApproveRefusesWhenTheDefaultCannotBeRead(t *testing.T) {
	_, out, errs, code, routes := approveWith(t, func(f *fakeCtl) { f.mkFail = true })
	if code == 0 || routes != "" || !strings.Contains(errs, "could not be read") || strings.Contains(out, "vlt_anthropic1") {
		t.Fatalf("exit %d routes %q\n%s%s", code, routes, out, errs)
	}
}

func TestApproveRefusesAKeyFlagForAProviderOffTheLadder(t *testing.T) {
	for _, a := range []string{"typo=keepstate", "openai=keepstate"} {
		_, _, errs, code, _ := approveWith(t, func(f *fakeCtl) { f.mkServed = true }, "--key", a)
		if code == 0 || !strings.Contains(errs, "ladder does not use") {
			t.Fatalf("%s: exit %d\n%s", a, code, errs)
		}
	}
}

func TestOrganizationKeepStateRefusalSaysWhy(t *testing.T) {
	_, _, err := planCruiseKeys(nil, []string{"anthropic"}, map[string]string{"anthropic": "keepstate"}, nil, true)
	if err == nil || !strings.Contains(err.Error(), "organization's own keys") || strings.Contains(err.Error(), "offers no") {
		t.Fatalf("%v", err)
	}
}

func TestRefusalNeverCarriesTheServiceNote(t *testing.T) {
	doc := &modelKeysDoc{}
	doc.Managed.Available = false
	doc.Managed.Note = "internal acct_123 hold"
	_, _, err := planCruiseKeys(nil, []string{"anthropic"}, map[string]string{"anthropic": "keepstate"}, doc, false)
	if err == nil || strings.Contains(err.Error(), "acct_123") {
		t.Fatalf("%v", err)
	}
}

func TestStatusNamesTheKeySource(t *testing.T) {
	ladder := []any{map[string]any{"family": "anthropic", "model": "x"}}
	job := func(routes any, ks any) map[string]any {
		m := map[string]any{"binding_version": float64(1), "ladder": ladder}
		if routes != nil {
			m["routes"] = routes
		}
		j := map[string]any{"manifest": m}
		if ks != nil {
			j["key_sources"] = ks
		}
		return j
	}
	houseRoute := []any{map[string]any{"provider": "anthropic", "key_id": "keepstate", "key_created_at": "keepstate"}}
	ownRoute := []any{map[string]any{"provider": "anthropic", "key_id": "vlt_a"}}
	cases := []struct {
		name string
		j    map[string]any
		want string
	}{
		{"keepstate route", job(houseRoute, nil), "anthropic: KeepState's key, paid from your credit"},
		{"own route", job(ownRoute, nil), "anthropic: your own key vlt_a"},
		{"empty routes are legacy", job([]any{}, nil), "anthropic: key unknown"},
		{"no routes", job(nil, nil), "anthropic: key unknown"},
		{"malformed route", job([]any{map[string]any{"provider": "anthropic"}}, nil), "anthropic: key unknown"},
		{"service says house", job([]any{}, map[string]any{"anthropic": "house"}), "anthropic: KeepState's key, paid from your credit"},
		{"service says own", job([]any{}, map[string]any{"anthropic": "own"}), "anthropic: your own key"},
	}
	for _, c := range cases {
		if l := jobKeyLine(c.j); l != c.want {
			t.Errorf("%s: %q, want %q", c.name, l, c.want)
		}
	}
}

func TestRunDoesNotTreatTheKeepStateRouteAsAChangedKey(t *testing.T) {
	if ch := routeChanges(nil, []any{map[string]any{"provider": "anthropic", "key_id": "keepstate", "key_created_at": "keepstate"}}); len(ch) != 0 {
		t.Fatalf("%v", ch)
	}
}
