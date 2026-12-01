// A service that is connected by signing in at the vendor (Google): ks
// connector add starts the sign-in, prints the link and opens it, waits for the
// approval and says how it ended; it never asks for a key. Removing it revokes
// the sign-in at the vendor, so the service's own words are shown. While the
// switch is off every verb says so and changes nothing.
package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type signInCtl struct {
	mu sync.Mutex
	// state of the sign-in a poll answers once it has been polled twice: connected, refused or expired
	end string
	// link is what the service says to open
	link string
	// gmail is whether the sign-in is stored; again says the vendor stopped honouring it
	gmail, again bool
	// off: the switch is off and the routes do not exist
	off bool
	// notReady: the vendor's client is not placed on the service
	notReady bool
	polls    int
	calls    []string
	bodies   []string
}

func (c *signInCtl) row() map[string]any {
	return map[string]any{"id": "gmail", "name": "Gmail", "group": "google-workspace", "how": "oauth", "connected": c.gmail && !c.again, "needs_reconnect": c.again,
		"words": "sign in with Google; the sign-in is kept sealed in your vault and never shown, and you can revoke it at any time"}
}

func (c *signInCtl) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	env := func(code int, data any) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 2, "request_id": "r", "data": data})
	}
	refuse := func(code int, typ, msg string) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 2, "error": map[string]any{"code": typ, "type": typ, "message": msg, "work_started": "no"}})
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if r.URL.Path != "/api/capabilities" {
		c.calls = append(c.calls, r.Method+" "+r.URL.Path)
	}
	if r.Method != "GET" {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		b, _ := json.Marshal(body)
		c.bodies = append(c.bodies, r.Method+" "+r.URL.Path+" "+string(b))
	}
	if c.off && strings.HasPrefix(r.URL.Path, "/api/v2/connector") {
		refuse(404, "ks_not_found", "no such route")
		return
	}
	switch {
	case r.URL.Path == "/api/capabilities":
		_, _ = w.Write([]byte(`{"schema_version":2,"data":{"registry_version":"t","build":"b","fetched_at":"x","price_book":"v1.3","capabilities":[{"id":"api.v2.workspace","availability":"available","summary":"s","surface":"api"}],"limits":{}}}`))
	case r.Method == "GET" && r.URL.Path == "/api/v2/connectors":
		env(200, map[string]any{"items": []map[string]any{c.row()}, "next_cursor": "", "observed_at": "x"})
	case r.Method == "POST" && r.URL.Path == "/api/v2/connectors/gmail/connect":
		if c.notReady {
			refuse(503, "ks_provider_not_set_up", "connecting Google is not set up on this service yet; nothing was started")
			return
		}
		env(201, map[string]any{"attempt": "cat_1", "url": c.link, "expires_at": "2099-01-01T00:00:00Z", "poll": "GET /api/v2/connector-starts/cat_1",
			"note": "open the link in a browser signed in to KeepState as you, and approve KeepState at Google; the link works once, for 10 minutes"})
	case r.Method == "GET" && r.URL.Path == "/api/v2/connector-starts/cat_1":
		c.polls++
		switch {
		case c.polls < 2:
			env(200, map[string]any{"state": "waiting"})
		case c.end == "refused":
			env(200, map[string]any{"state": "refused", "message": "Google said the request was not approved"})
		case c.end == "expired":
			env(200, map[string]any{"state": "expired", "message": "the link expired before it was used; start again"})
		default:
			c.gmail, c.again = true, false
			env(200, map[string]any{"state": "connected", "message": "connected"})
		}
	case r.Method == "DELETE" && r.URL.Path == "/api/v2/connectors/gmail/key":
		c.gmail, c.again = false, false
		row := c.row()
		row["words"] = "KeepState no longer holds the sign-in, and Google revoked it"
		env(200, row)
	case r.Method == "PUT" && r.URL.Path == "/api/v2/connectors/gmail/key":
		refuse(422, "ks_connector_no_key", "Gmail is connected by signing in at Google, not with a key")
	default:
		refuse(404, "ks_not_found", "no such route")
	}
}

func (c *signInCtl) did(prefix string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, x := range c.calls {
		if strings.HasPrefix(x, prefix) {
			n++
		}
	}
	return n
}

func signInSetup(t *testing.T) (*signInCtl, string, string, string, []string) {
	t.Helper()
	c := &signInCtl{link: "https://accounts.google.com/o/oauth2/v2/auth?state=abc", end: "connected"}
	syncFixture(t, &c.mu)
	srv := httptest.NewServer(c)
	t.Cleanup(srv.Close)
	bin, cfg := buildAndAuth(t, srv)
	return c, bin, cfg, t.TempDir(), fastEnv(cfg)
}

func TestConnectorAddSignsInAtTheVendorAndNeverAsksForAKey(t *testing.T) {
	c, bin, cfg, dir, env := signInSetup(t)
	// nothing on standard input: a sign-in reads none
	out, errs, code := execWithStdin(t, bin, cfg, dir, env, "", "connector", "add", "gmail")
	if code != 0 {
		t.Fatalf("add: %d\n%s%s", code, out, errs)
	}
	for _, want := range []string{"https://accounts.google.com/o/oauth2/v2/auth?state=abc", "approve KeepState at Google", "Waiting for the approval"} {
		if !strings.Contains(errs, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errs)
		}
	}
	if !strings.Contains(out, "connected Gmail") || strings.Count(out, "connected Gmail") != 1 {
		t.Errorf("the outcome is printed once:\n%s", out)
	}
	if !strings.Contains(out, "ks session connectors set --connectors gmail") {
		t.Errorf("the next step is not named:\n%s", out)
	}
	if c.did("POST /api/v2/connectors/gmail/connect") != 1 || c.did("GET /api/v2/connector-starts/cat_1") < 2 {
		t.Errorf("the calls: %v", c.calls)
	}
	if c.did("PUT ") != 0 {
		t.Errorf("a key was sent for a sign-in: %v", c.calls)
	}
	for _, b := range c.bodies {
		if strings.Contains(b, "key") && !strings.Contains(b, "/connect {}") {
			t.Errorf("a body carries a key field: %s", b)
		}
	}
	// as json: the outcome alone on standard output
	j, _, code := execWithStdin(t, bin, cfg, dir, env, "", "connector", "add", "gmail", "--json")
	if code != 0 || !strings.Contains(j, `"connected"`) {
		t.Errorf("--json: %d\n%s", code, j)
	}
}

func TestConnectorAddSaysHowARefusedOrExpiredSignInEnded(t *testing.T) {
	for _, end := range []string{"refused", "expired"} {
		c, bin, cfg, dir, env := signInSetup(t)
		c.end = end
		_, errs, code := execWithStdin(t, bin, cfg, dir, env, "", "connector", "add", "gmail")
		if code == 0 || !strings.Contains(errs, "the connection was "+end) || !strings.Contains(errs, "nothing was connected") || !strings.Contains(errs, "ks connector add gmail") {
			t.Errorf("%s: %d\n%s", end, code, errs)
		}
	}
	// the vendor's client is not placed on the service: said in words
	c, bin, cfg, dir, env := signInSetup(t)
	c.notReady = true
	_, errs, code := execWithStdin(t, bin, cfg, dir, env, "", "connector", "add", "gmail")
	if code == 0 || !strings.Contains(errs, "not set up on this service yet") || c.did("GET /api/v2/connector-starts/") != 0 {
		t.Errorf("not set up: %d\n%s", code, errs)
	}
}

func TestConnectorAddOpensOnlyTheVendorsOwnHTTPSLink(t *testing.T) {
	for _, bad := range []string{
		"http://accounts.google.com/o/oauth2/v2/auth?state=abc",
		"javascript:alert(1)",
		"https://evil.example/o/oauth2/v2/auth?state=abc",
		"https://accounts.google.com.evil.example/o/oauth2/v2/auth?state=abc",
		"https://accounts.google.com@evil.example/o/oauth2/v2/auth?state=abc",
		"https://user:pass@accounts.google.com/o/oauth2/v2/auth?state=abc",
		"https://accounts.google.com:8443/o/oauth2/v2/auth?state=abc",
		"https://accounts.google.com\\@evil.example/",
		"//accounts.google.com/o/oauth2/v2/auth",
	} {
		c, bin, cfg, dir, env := signInSetup(t)
		c.link = bad
		_, errs, code := execWithStdin(t, bin, cfg, dir, env, "", "connector", "add", "gmail")
		if code == 0 || strings.Contains(errs, "Opened it in your browser") || !strings.Contains(errs, "nothing was connected") || c.did("GET /api/v2/connector-starts/") != 0 {
			t.Errorf("the link %q was taken: %d\n%s", bad, code, errs)
		}
		if strings.Contains(errs, "evil.example") {
			t.Errorf("a refused link was printed as one to open: %s", errs)
		}
	}
	// the vendor's own page is taken
	c, bin, cfg, dir, env := signInSetup(t)
	_, errs, code := execWithStdin(t, bin, cfg, dir, env, "", "connector", "add", "gmail")
	if code != 0 || !strings.Contains(errs, "https://accounts.google.com/o/oauth2/v2/auth?state=abc") {
		t.Errorf("the vendor's link: %d\n%s", code, errs)
	}
	_ = c
}

func TestConnectorListSaysWhichSignInsNeedConnectingAgain(t *testing.T) {
	c, bin, cfg, dir, env := signInSetup(t)
	c.gmail, c.again = true, true
	out, errs, code := auditExec(t, bin, cfg, dir, env, "connector", "list")
	if code != 0 || !strings.Contains(out, "needs reconnecting") {
		t.Fatalf("list: %d\n%s%s", code, out, errs)
	}
	c.again = false
	out, _, _ = auditExec(t, bin, cfg, dir, env, "connector", "list")
	if !strings.Contains(out, "connected") || strings.Contains(out, "needs reconnecting") {
		t.Errorf("a good sign-in:\n%s", out)
	}
}

func TestConnectorRemoveRevokesASignInAndSaysWhatTheVendorDid(t *testing.T) {
	c, bin, cfg, dir, env := signInSetup(t)
	c.gmail = true
	_, errs, code := auditExec(t, bin, cfg, dir, env, "connector", "remove", "gmail", "--yes")
	if code != exitUsage || !strings.Contains(errs, "--confirm gmail") || c.did("DELETE ") != 0 {
		t.Fatalf("no confirmation: %d\n%s", code, errs)
	}
	out, errs, code := auditExec(t, bin, cfg, dir, env, "connector", "remove", "gmail", "--confirm", "gmail")
	if code != 0 || c.did("DELETE /api/v2/connectors/gmail/key") != 1 {
		t.Fatalf("remove: %d\n%s%s", code, out, errs)
	}
	if !strings.Contains(out, "removed the connection to Gmail") || !strings.Contains(out, "Google revoked it") {
		t.Errorf("the words:\n%s", out)
	}
	if strings.Contains(out, "revoke it there too") {
		t.Errorf("a sign-in revoked by the service is told to be revoked by hand:\n%s", out)
	}
	// not connected: nothing is sent
	out, _, code = auditExec(t, bin, cfg, dir, env, "connector", "remove", "gmail", "--confirm", "gmail")
	if code != 0 || !strings.Contains(out, "is not connected") || c.did("DELETE ") != 1 {
		t.Errorf("again: %d\n%s", code, out)
	}
}

func TestSignInVerbsSaySoWhileTheSwitchIsOff(t *testing.T) {
	c, bin, cfg, dir, env := signInSetup(t)
	c.off = true
	for _, args := range [][]string{{"connector", "list"}, {"connector", "add", "gmail"}, {"connector", "remove", "gmail", "--confirm", "gmail"}} {
		_, errs, code := execWithStdin(t, bin, cfg, dir, env, "", args...)
		if code == 0 || !strings.Contains(errs, "connectors are not available for your account yet") || strings.Contains(errs, "no such route") {
			t.Errorf("%v while off: %d\n%s", args, code, errs)
		}
	}
	if c.did("POST ") != 0 || c.did("DELETE ") != 0 {
		t.Errorf("a change was sent while the switch is off: %v", c.calls)
	}
}
