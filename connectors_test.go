// The connector verbs from a terminal: ks connector list, add and remove, and
// ks session connectors show and set. A key is read from standard input and
// never comes back, whatever the service's reply holds; removing a key is
// confirmed by naming it; setting a session's list is confirmed before it is
// sent; while the switch is off every verb says so and changes nothing.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const fakeVendorKey = "fakevendorkey-0123456789abcdef"

type connectorsCtl struct {
	mu sync.Mutex
	// off: the switch is off and the routes do not exist
	off bool
	// linear and notion: a key is stored for the connector
	linear bool
	notion bool
	// echoWords: the service puts the key in its reply's words
	echoWords bool
	// calls: method and path of every request that is not setup
	calls []string
	// puts: the body of every PUT
	puts []map[string]any
	// session: the list the session carries
	session []string
}

func (c *connectorsCtl) row(id string) map[string]any {
	words := "paste a key from the vendor; it is stored once and never shown again"
	switch id {
	case "linear":
		return map[string]any{"id": "linear", "name": "Linear", "group": "work", "how": "key", "connected": c.linear, "words": words}
	case "notion":
		return map[string]any{"id": "notion", "name": "Notion", "group": "work", "how": "key", "connected": c.notion, "words": words}
	}
	return map[string]any{"id": "github", "name": "GitHub", "group": "code", "how": "github_app", "connected": true, "words": "uses KeepState's GitHub connection, read-only"}
}

func (c *connectorsCtl) sessionRows() []map[string]any {
	rows := []map[string]any{}
	for _, id := range c.session {
		rows = append(rows, c.row(id))
	}
	return rows
}

func (c *connectorsCtl) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	env := func(code int, data any) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 2, "request_id": "r", "data": data})
	}
	refuse := func(code int, typ, msg string) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 2, "error": map[string]any{"code": typ, "type": typ, "message": msg, "work_started": "no"}})
	}
	fleet := map[string]any{"id": "fleetrun000000000000000000000001", "short_id": "fleetrun0000", "name": "checkout", "runtime_state": "running", "record_id": "session_run",
		"agent_activity": "ready", "task_state": "none", "key_alias": "prod", "observed_at": "x", "last_activity_at": "x", "created_at": "x", "image": "claude", "budget_tokens": 1, "execution_epoch": 1}
	c.mu.Lock()
	defer c.mu.Unlock()
	if r.URL.Path != "/api/capabilities" && !(r.URL.Path == "/api/v2/sessions" && r.URL.Query().Get("source") == "fleet") {
		c.calls = append(c.calls, r.Method+" "+r.URL.Path)
	}
	isConnectorRoute := strings.HasPrefix(r.URL.Path, "/api/v2/connectors") || strings.HasSuffix(r.URL.Path, "/connectors")
	if c.off && isConnectorRoute {
		refuse(404, "ks_not_found", "no such route")
		return
	}
	switch {
	case r.URL.Path == "/api/capabilities":
		fmt.Fprint(w, `{"schema_version":2,"data":{"registry_version":"t","build":"b","fetched_at":"x","price_book":"v1.3","capabilities":[{"id":"api.v2.workspace","availability":"available","summary":"s","surface":"api"},{"id":"session.list","availability":"available","summary":"s","surface":"api"}],"limits":{}}}`)
	case r.URL.Path == "/api/v2/sessions" && r.URL.Query().Get("source") == "fleet":
		env(200, map[string]any{"items": []map[string]any{fleet}, "next_cursor": "", "observed_at": "x"})
	case r.Method == "GET" && r.URL.Path == "/api/v2/connectors":
		env(200, map[string]any{"items": []map[string]any{c.row("linear"), c.row("notion"), c.row("github")}, "next_cursor": "", "observed_at": "x"})
	case r.Method == "PUT" && r.URL.Path == "/api/v2/connectors/linear/key":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		c.puts = append(c.puts, body)
		c.linear = true
		row := c.row("linear")
		if c.echoWords {
			row["words"], _ = body["key"].(string)
		}
		env(200, row)
	case r.Method == "DELETE" && r.URL.Path == "/api/v2/connectors/linear/key":
		c.linear = false
		env(200, c.row("linear"))
	case r.Method == "GET" && r.URL.Path == "/api/v2/sessions/session_run/connectors":
		env(200, map[string]any{"session_id": "session_run", "connectors": c.sessionRows()})
	case r.Method == "PUT" && r.URL.Path == "/api/v2/sessions/session_run/connectors":
		var body struct {
			Connectors []string `json:"connectors"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		c.puts = append(c.puts, map[string]any{"connectors": body.Connectors})
		c.session = body.Connectors
		env(200, map[string]any{"session_id": "session_run", "connectors": c.sessionRows()})
	default:
		refuse(404, "ks_not_found", "no such session")
	}
}

func (c *connectorsCtl) did(call string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, x := range c.calls {
		if x == call {
			n++
		}
	}
	return n
}

func (c *connectorsCtl) mutations() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, x := range c.calls {
		if strings.HasPrefix(x, "PUT ") || strings.HasPrefix(x, "DELETE ") {
			n++
		}
	}
	return n
}

func connSetup(t *testing.T) (*connectorsCtl, string, string, string, []string) {
	t.Helper()
	c := &connectorsCtl{linear: true, session: []string{"github"}}
	syncFixture(t, &c.mu)
	srv := httptest.NewServer(c)
	t.Cleanup(srv.Close)
	bin, cfg := buildAndAuth(t, srv)
	return c, bin, cfg, t.TempDir(), fastEnv(cfg)
}

// execWithStdin runs the binary with a standard input, which auditExec does not give.
func execWithStdin(t *testing.T, bin, cfg, dir string, env []string, stdin string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "XDG_CONFIG_HOME="+cfg), env...)
	cmd.Stdin = strings.NewReader(stdin)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	fixtureBarrier()
	err := cmd.Run()
	fixtureBarrier()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return o.String(), e.String(), code
}

func TestConnectorListShowsStatesAndNoKey(t *testing.T) {
	_, bin, cfg, dir, env := connSetup(t)
	out, errs, code := auditExec(t, bin, cfg, dir, env, "connector", "list")
	if code != 0 {
		t.Fatalf("list: %d %s %s", code, out, errs)
	}
	for _, want := range []string{"Linear", "Notion", "GitHub", "connected", "not connected", "never shown again", "ks connector add <connector>"} {
		if !strings.Contains(out, want) {
			t.Errorf("the list lacks %q:\n%s", want, out)
		}
	}
	j, _, code := auditExec(t, bin, cfg, dir, env, "connector", "list", "--json")
	if code != 0 || !strings.Contains(j, `"count": 3`) && !strings.Contains(j, `"count":3`) {
		t.Errorf("--json: %d %s", code, j)
	}
}

func TestConnectorAddReadsTheKeyFromStandardInputAndNeverShowsIt(t *testing.T) {
	c, bin, cfg, dir, env := connSetup(t)
	c.linear, c.echoWords = false, true // the service's reply even carries the key
	out, errs, code := execWithStdin(t, bin, cfg, dir, env, fakeVendorKey+"\n", "connector", "add", "linear")
	if code != 0 || !strings.Contains(out, "stored the key for Linear") || !strings.Contains(out, "never shown again") {
		t.Fatalf("add: %d\n%s%s", code, out, errs)
	}
	if strings.Contains(out, fakeVendorKey) || strings.Contains(errs, fakeVendorKey) {
		t.Fatalf("the key came back on the screen:\n%s%s", out, errs)
	}
	c.mu.Lock()
	puts := append([]map[string]any(nil), c.puts...)
	c.mu.Unlock()
	if len(puts) != 1 || puts[0]["key"] != fakeVendorKey || len(puts[0]) != 1 {
		t.Fatalf("what was sent: %v", puts)
	}
	// as json, too
	c.mu.Lock()
	c.linear = false
	c.mu.Unlock()
	j, _, code := execWithStdin(t, bin, cfg, dir, env, fakeVendorKey, "connector", "add", "linear", "--json")
	if code != 0 || strings.Contains(j, fakeVendorKey) {
		t.Fatalf("add as json: %d\n%s", code, j)
	}
	// the local record of the operation holds a digest, never the key
	b, _ := os.ReadFile(filepath.Join(cfg, "keepstate", "operations.jsonl"))
	if strings.Contains(string(b), fakeVendorKey) {
		t.Fatalf("the operation ledger holds the key:\n%s", b)
	}
}

func TestConnectorAddTakesNoKeyAsAnArgument(t *testing.T) {
	c, bin, cfg, dir, env := connSetup(t)
	// the key given where only the connector goes: it is read as a second argument and refused
	_, errs, code := execWithStdin(t, bin, cfg, dir, env, "", "connector", "add", "linear", fakeVendorKey)
	if code == 0 || c.mutations() != 0 {
		t.Fatalf("a key as an argument was taken: %d\n%s", code, errs)
	}
	// nothing on standard input: refused in words, nothing sent
	_, errs, code = execWithStdin(t, bin, cfg, dir, env, "\n", "connector", "add", "linear")
	if code != exitUsage || !strings.Contains(errs, "no key for Linear was read") || c.mutations() != 0 {
		t.Fatalf("an empty key: %d\n%s", code, errs)
	}
}

func TestConnectorAddRefusesGitHubAndAnUnknownNameBeforeReadingAKey(t *testing.T) {
	c, bin, cfg, dir, env := connSetup(t)
	_, errs, code := execWithStdin(t, bin, cfg, dir, env, fakeVendorKey, "connector", "add", "github")
	if code != exitUsage || !strings.Contains(errs, "GitHub is connected through KeepState's own connection") || !strings.Contains(errs, "nothing was stored") || c.mutations() != 0 {
		t.Fatalf("github: %d\n%s", code, errs)
	}
	_, errs, code = execWithStdin(t, bin, cfg, dir, env, fakeVendorKey, "connector", "add", "nonesuch")
	if code != exitUsage || !strings.Contains(errs, "no connector is named") || !strings.Contains(errs, "ks connector list") || c.mutations() != 0 {
		t.Fatalf("unknown: %d\n%s", code, errs)
	}
}

func TestConnectorRemoveIsConfirmedByNamingIt(t *testing.T) {
	c, bin, cfg, dir, env := connSetup(t)
	// no terminal: refused, and --yes does not confirm it
	_, errs, code := auditExec(t, bin, cfg, dir, env, "connector", "remove", "linear", "--yes")
	if code != exitUsage || !strings.Contains(errs, "--confirm linear") || !strings.Contains(errs, "--yes does not confirm it") || c.mutations() != 0 {
		t.Fatalf("no confirmation: %d\n%s", code, errs)
	}
	// the wrong name
	_, errs, code = auditExec(t, bin, cfg, dir, env, "connector", "remove", "linear", "--confirm", "notion")
	if code != exitUsage || !strings.Contains(errs, "does not name linear") || c.mutations() != 0 {
		t.Fatalf("wrong name: %d\n%s", code, errs)
	}
	// the right name
	out, errs, code := auditExec(t, bin, cfg, dir, env, "connector", "remove", "linear", "--confirm", "linear")
	if code != 0 || !strings.Contains(out, "removed the key for Linear") || c.did("DELETE /api/v2/connectors/linear/key") != 1 {
		t.Fatalf("confirmed: %d\n%s%s", code, out, errs)
	}
	// again: no key is stored, nothing is sent
	out, _, code = auditExec(t, bin, cfg, dir, env, "connector", "remove", "linear", "--confirm", "linear")
	if code != 0 || !strings.Contains(out, "no key is stored for Linear") || c.did("DELETE /api/v2/connectors/linear/key") != 1 {
		t.Fatalf("again: %d\n%s", code, out)
	}
	// GitHub has no key to remove
	_, errs, code = auditExec(t, bin, cfg, dir, env, "connector", "remove", "github", "--confirm", "github")
	if code != exitUsage || !strings.Contains(errs, "there is no key to remove") || c.mutations() != 1 {
		t.Fatalf("github: %d\n%s", code, errs)
	}
}

func TestSessionConnectorsShowAndSetConfirmTheListFirst(t *testing.T) {
	c, bin, cfg, dir, env := connSetup(t)
	out, errs, code := auditExec(t, bin, cfg, dir, env, "session", "connectors", "show", "fleetrun")
	if code != 0 || !strings.Contains(out, "GitHub") || !strings.Contains(out, "ks session connectors set fleetrun0000") {
		t.Fatalf("show: %d\n%s%s", code, out, errs)
	}
	// no terminal and no --yes: the list is named and nothing is sent
	_, errs, code = auditExec(t, bin, cfg, dir, env, "session", "connectors", "set", "fleetrun", "--connectors", "linear,github")
	if code != exitUsage || !strings.Contains(errs, "--yes") || c.mutations() != 0 {
		t.Fatalf("unconfirmed: %d\n%s", code, errs)
	}
	// confirmed: exactly the list, nothing else
	out, errs, code = auditExec(t, bin, cfg, dir, env, "session", "connectors", "set", "fleetrun", "--connectors", "Linear, github", "--yes")
	if code != 0 || !strings.Contains(out, "now may use: Linear, GitHub") {
		t.Fatalf("set: %d\n%s%s", code, out, errs)
	}
	c.mu.Lock()
	last := c.puts[len(c.puts)-1]
	c.mu.Unlock()
	if fmt.Sprint(last["connectors"]) != "[linear github]" || len(last) != 1 {
		t.Fatalf("what was sent: %v", last)
	}
	// none clears it
	out, _, code = auditExec(t, bin, cfg, dir, env, "session", "connectors", "set", "fleetrun", "--connectors", "none", "--yes")
	if code != 0 || !strings.Contains(out, "now has no connected service") {
		t.Fatalf("none: %d\n%s", code, out)
	}
	// a name that is not a connector is refused before anything is sent
	before := c.mutations()
	_, errs, code = auditExec(t, bin, cfg, dir, env, "session", "connectors", "set", "fleetrun", "--connectors", "linear,nonesuch", "--yes")
	if code != exitUsage || !strings.Contains(errs, "no connector is named") || c.mutations() != before {
		t.Fatalf("unknown: %d\n%s", code, errs)
	}
	// the list is required
	_, errs, code = auditExec(t, bin, cfg, dir, env, "session", "connectors", "set", "fleetrun", "--yes")
	if code != exitUsage || !strings.Contains(errs, "--connectors is required") || c.mutations() != before {
		t.Fatalf("no list: %d\n%s", code, errs)
	}
}

func TestEveryConnectorVerbSaysSoWhileTheSwitchIsOff(t *testing.T) {
	c, bin, cfg, dir, env := connSetup(t)
	c.off = true
	for _, args := range [][]string{
		{"connector", "list"},
		{"connector", "add", "linear"},
		{"connector", "remove", "linear", "--confirm", "linear"},
		{"session", "connectors", "show", "fleetrun"},
		{"session", "connectors", "set", "fleetrun", "--connectors", "none", "--yes"},
	} {
		_, errs, code := execWithStdin(t, bin, cfg, dir, env, fakeVendorKey, args...)
		if code == 0 || !strings.Contains(errs, "connectors are not available for your account yet") || strings.Contains(errs, "no such route") {
			t.Errorf("%v while off: %d\n%s", args, code, errs)
		}
	}
	if c.mutations() != 0 {
		t.Errorf("a change was sent while the switch is off")
	}
}
