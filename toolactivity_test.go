package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// toolRunSample is the run the console's guards also use: the agent's words, 40
// commands with reads and edits between them, one failure, a helper agent with
// steps of its own, then the agent's words again. Events are 1 s apart.
func toolRunSample() []journalEvent {
	var evs []journalEvent
	seq, n := int64(0), 0
	t := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	ev := func(p map[string]any) {
		seq++
		t = t.Add(time.Second)
		p["type"], p["task_id"], p["author_type"] = "agent.transcript", "task_1", "agent"
		b, _ := json.Marshal(p)
		evs = append(evs, journalEvent{StreamSeq: seq, SubjectType: "agent", SubjectID: "agt_main0001", ObservedAt: t.Format(time.RFC3339), Payload: b})
	}
	tool := func(name, input string, failed bool, reason string) {
		n++
		id := fmt.Sprintf("toolu_%d", n)
		ev(map[string]any{"kind": "tool_started", "tool_name": name, "tool_use_id": id, "text": input})
		ev(map[string]any{"kind": "tool_finished", "tool_name": name, "tool_use_id": id, "failed": failed, "text": reason})
	}
	ev(map[string]any{"kind": "assistant_text", "text": "I will look at the billing code and run the tests."})
	tool("Bash", "git status", false, "")
	tool("Read", `{"file_path":"/home/agent/repo/src/api/billing.ts"}`, false, "")
	tool("Grep", `{"pattern":"resumeSession"}`, false, "")
	cmds := []string{"ls -la src", "cat package.json", "rg -n resumeSession src", "git diff", "go vet ./...", "node scripts/check.js"}
	for i := 0; i < 18; i++ {
		tool("Bash", cmds[i%6], false, "")
	}
	tool("Bash", "npm ci", false, "")
	tool("Edit", `{"file_path":"/home/agent/repo/src/api/billing.ts","old_string":"a","new_string":"b"}`, false, "")
	tool("Edit", `{"file_path":"/home/agent/repo/src/api/invoice.ts","old_string":"c","new_string":"d"}`, false, "")
	tool("Bash", "cd /home/agent/repo && npm test -- --runInBand", true, "Error: 2 tests failed in billing.test.ts\n    at run (jest)")
	more := []string{"git log --oneline -5", "frobnicate --check billing", "cat src/api/invoice.ts"}
	for i := 0; i < 9; i++ {
		tool("Bash", more[i%3], false, "")
	}
	n++
	helper := fmt.Sprintf("toolu_%d", n)
	ev(map[string]any{"kind": "tool_started", "tool_name": "Task", "tool_use_id": helper, "text": `{"description":"Explore the invoice code","prompt":"Find every caller of invoiceTotal."}`})
	tool("Grep", `{"pattern":"invoiceTotal"}`, false, "")
	tool("Read", `{"file_path":"/home/agent/repo/src/api/invoice.ts"}`, false, "")
	tool("Bash", "rg -n invoiceTotal src", false, "")
	ev(map[string]any{"kind": "tool_finished", "tool_name": "Task", "tool_use_id": helper, "failed": false})
	last := []string{"npm test", "git diff --stat"}
	for i := 0; i < 10; i++ {
		tool("Bash", last[i%2], false, "")
	}
	tool("Read", `{"file_path":"/home/agent/repo/README.md"}`, false, "")
	ev(map[string]any{"kind": "assistant_text", "text": "The tests pass now. I changed billing.ts and invoice.ts."})
	return evs
}

// A step is named by what it did, from the tool and its input, by the same rules
// as the console; never by its tool alone.
func TestToolStepsAreNamedByWhatTheyDid(t *testing.T) {
	for _, c := range []struct{ tool, input, kind, label string }{
		{"Bash", "cd /repo && go test ./...", "cmd", "Running tests"},
		{"Bash", "npm test", "cmd", "Running tests"},
		{"Bash", "python3 -m pytest -q tests/", "cmd", "Running tests"},
		{"Bash", "timeout 60 cargo test 2>&1 | tail -20", "cmd", "Running tests"},
		{"Bash", "npm ci", "cmd", "Installing dependencies"},
		{"Bash", "pip install -r requirements.txt", "cmd", "Installing dependencies"},
		{"Bash", "go get example.com/x@v1", "cmd", "Installing dependencies"},
		{"Bash", "git status", "cmd", "Checking changes"},
		{"Bash", "git diff --stat", "cmd", "Checking changes"},
		{"Bash", "git log --oneline -5", "cmd", "Checking changes"},
		{"Bash", "cat src/api/billing.ts", "cmd", "Reading src/api/billing.ts"},
		{"Bash", "head -n 40 README.md", "cmd", "Reading README.md"},
		{"Bash", `grep -rn "resumeSession" ctl/`, "cmd", "Searching for resumeSession"},
		{"Bash", "rg -n resumeSession src", "cmd", "Searching for resumeSession"},
		{"Bash", "echo start && ls -la && npm test", "cmd", "Running tests"},
		{"Bash", "go build ./...", "cmd", "Building"},
		{"Bash", "go vet ./...", "cmd", "Checking the code"},
		{"Bash", "curl -s https://api.example.com/v1/x", "cmd", "Fetching api.example.com"},
		{"Read", `{"file_path":"src/api/billing.ts"}`, "read", "Reading src/api/billing.ts"},
		{"Read", "README.md", "read", "Reading README.md"},
		{"Edit", `{"file_path":"x.go","old_string":"a","new_string":"b"}`, "edit", "Editing x.go"},
		{"Write", `{"file_path":"notes/plan.md","content":"hi"}`, "edit", "Writing notes/plan.md"},
		{"Grep", `{"pattern":"resumeSession","path":"ctl"}`, "search", "Searching for resumeSession"},
		{"Glob", `{"pattern":"**/*.go"}`, "search", "Finding **/*.go"},
		{"WebFetch", `{"url":"https://docs.python.org/3/library/json.html"}`, "web", "Opening docs.python.org"},
		{"WebSearch", `{"query":"sqlite wal mode"}`, "web", "Searching the web for sqlite wal mode"},
		{"Task", `{"description":"Explore the billing code","prompt":"x"}`, "agent", "Helper agent: Explore the billing code"},
		{"TodoWrite", `{"todos":[]}`, "other", "Updating the to-do list"},
		{"mcp__ks__consult", `{}`, "agent", "Asking an adviser"},
		{"apply_patch", "*** Begin Patch\n*** Update File: ctl/a.go\n@@\n-x\n+y\n*** End Patch", "edit", "Editing ctl/a.go"},
		{"Bash", "", "cmd", "Running a command"},
		{"Read", "", "read", "Reading a file"},
		{"Edit", "", "edit", "Editing a file"},
	} {
		label, kind, _, _ := toolLabel(c.tool, c.input)
		if label != c.label || kind != c.kind {
			t.Errorf("%s %q: got %s %q, want %s %q", c.tool, c.input, kind, label, c.kind, c.label)
		}
		if strings.EqualFold(label, c.tool) {
			t.Errorf("%s: the label is the tool's name", c.tool)
		}
	}
	// a command no rule knows: the command itself (its first line), short
	if label, _, mono, _ := toolLabel("Bash", "frobnicate --check billing\nsecond line"); !mono || label != "frobnicate --check billing" {
		t.Errorf("fallback: %q mono=%v", label, mono)
	}
	if label, _, _, _ := toolLabel("Bash", "frobnicate "+strings.Repeat("x", 300)); len([]rune(label)) > toolLabelMax || !strings.HasSuffix(label, "…") {
		t.Errorf("a long command is not capped: %d", len([]rune(label)))
	}
}

// A run of steps between the agent's words is one summary: what was done, how
// many failed, how long; every failure is listed with its first line; a helper
// agent's steps are its own, nested under it.
func TestARunOfToolStepsIsOneSummary(t *testing.T) {
	run := &appRun{}
	var shape []string
	for _, e := range toolRunSample() {
		done, joined := run.take(e, 200)
		if joined {
			continue
		}
		if done != "" {
			shape = append(shape, "run")
		}
		shape = append(shape, transcriptOf(e).Kind)
	}
	if got := strings.Join(shape, ","); got != "assistant_text,run,assistant_text" {
		t.Fatalf("the run is not one summary between the agent's words: %s", got)
	}
	g := &toolActivity{}
	for _, e := range toolRunSample() {
		if tr := transcriptOf(e); tr != nil && strings.HasPrefix(tr.Kind, "tool_") {
			at, _ := time.Parse(time.RFC3339, e.ObservedAt)
			g.add(*tr, at)
		}
	}
	state, text := g.summary()
	if state != "bad" || text != "Ran 40 commands · 2 files read · 2 files edited · 1 search · 1 helper agent · 1 failed · 1m 37s" {
		t.Errorf("summary: %s %q", state, text)
	}
	if f := g.failures(); len(f) != 1 || f[0] != "Running tests: Error: 2 tests failed in billing.test.ts" {
		t.Errorf("failures: %q", f)
	}
	var helper *toolStep
	for _, x := range g.steps {
		if x.kind == "agent" {
			helper = x
		}
	}
	if helper == nil || len(helper.kids) != 3 || helper.label != "Helper agent: Explore the invoice code" {
		t.Errorf("the helper agent's steps are not nested under it: %+v", helper)
	}
	lines := appActivityLines(g, 200)
	if !strings.Contains(lines, "1 failed") || !strings.Contains(lines, "Running tests: Error: 2 tests failed") || strings.Contains(lines, "Bash") {
		t.Errorf("the app's summary:\n%s", lines)
	}
}

// On a terminal the steps of a run are one line that redraws itself (the step on
// now and a count), then one summary line; in a pipe, a file or with --verbose
// every step is a plain line with no control codes, named by what it did.
func TestToolActivityOnATerminalIsOneLiveLineThenASummary(t *testing.T) {
	var buf bytes.Buffer
	p := newActivityPrinter(&buf, true)
	steps := 0
	for _, e := range toolRunSample() {
		if p.step(e) {
			steps++
			continue
		}
		p.flush()
	}
	if steps != 98 {
		t.Fatalf("tool events taken: %d", steps)
	}
	out := buf.String()
	if strings.Count(out, "\n") != 2 {
		t.Errorf("a run of 98 tool events printed %d lines, want the summary and its one failure:\n%q", strings.Count(out, "\n"), out)
	}
	if !strings.Contains(out, "\r\x1b[K") || !strings.Contains(out, "Running tests · step") {
		t.Errorf("the live line does not redraw with the current step: %q", out[:min(len(out), 300)])
	}
	if !strings.Contains(out, "tool   "+iconFailed+" Ran 40 commands · 2 files read · 2 files edited · 1 search · 1 helper agent · 1 failed · 1m 37s\n") {
		t.Errorf("the summary line: %q", out[max(0, len(out)-400):])
	}
	// not a terminal: every step its own plain line, as before, named by what it did
	plain := newActivityPrinter(&buf, false)
	var lines []string
	for _, e := range toolRunSample() {
		if plain.step(e) {
			t.Fatal("a plain window held back a step")
		}
		lines = append(lines, agentEventLine(e))
	}
	all := strings.Join(lines, "\n")
	if strings.Contains(all, "\x1b") || strings.Contains(all, "\r") {
		t.Error("a plain line carries a control code")
	}
	for _, want := range []string{"started  Running tests (Bash)", "failed   Running tests (Bash): Error: 2 tests failed in billing.test.ts …", "done     Reading /home/agent/repo/README.md (Read)", "started  Helper agent: Explore the invoice code (Task)"} {
		if !strings.Contains(all, want) {
			t.Errorf("the plain lines lack %q", want)
		}
	}
}

// The words are the agent's: no terminal codes, direction marks or credentials.
func TestToolWordsAreCleanForATerminal(t *testing.T) {
	for _, in := range []string{
		"frob \x1b[2J\x1b[31mred\x07 a‮b",
		"frob --token=ghp_abcdefghijklmnopqrstuvwxyz0123456789AB",
		`curl -H "Authorization: Bearer sk-ant-abcdefghijklmnopqrstuvwxyz0123" https://x.example/y`,
	} {
		label, _, _, _ := toolLabel("Bash", in)
		line := stepLine(transcriptEntry{Kind: "tool_started", ToolName: "Bash", Text: in})
		for _, s := range []string{label, line} {
			if strings.ContainsAny(s, "\x1b\x07‮") || strings.Contains(s, "ghp_abc") || strings.Contains(s, "sk-ant-abc") {
				t.Errorf("%q reached the terminal as %q", in, s)
			}
		}
	}
}
