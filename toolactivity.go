package main

// What the agent did, said as what it did. A tool step is named by fixed rules over
// the tool's name and its input ("Running tests", "Reading src/api/billing.ts"), never
// by the tool alone, and a run of steps between the agent's messages is one activity:
// on a terminal one live line with the current step and a count, then one summary
// line ("Ran 40 commands · 2 files read · 1 failed · 1m 37s") with every failed step
// under it; in a pipe, a file or with --verbose, one plain line per step. No model is
// asked. The input is the agent's: a label is one line, control and direction
// characters dropped, capped, and anything shaped like a credential replaced. The
// same rules are the console's (the service's ctl/webagents/app.js actLabel).

import (
	"encoding/json"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	toolLabelMax = 80
	toolCodeMax  = 4000
)

var (
	toolSecretShapes = []*regexp.Regexp{
		regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(-----END [A-Z ]*PRIVATE KEY-----|$)`),
		regexp.MustCompile(`\bsk-(?:ant-|proj-)?[A-Za-z0-9_\-]{16,}`),
		regexp.MustCompile(`\bks_sk_[A-Za-z0-9._\-]{12,}`),
		regexp.MustCompile(`\bksk_[A-Za-z0-9]{16,}`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{30,}`),
		regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{30,}`),
		regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`),
		regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._\-]{20,}`),
	}
	toolSecretKV = regexp.MustCompile(`(?i)\b(api[_-]?key|secret|token|password|passwd)(["'\s]*[:=]\s*["']?)[^\s"']{12,}`)
	// control characters, terminal sequences, and the invisible and direction marks
	// that make text read other than it is
	toolHidden = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|[\x00-\x08\x0b-\x1f\x7f\x{80}-\x{9f}\x{200b}-\x{200f}\x{2028}\x{2029}\x{202a}-\x{202e}\x{2060}-\x{2069}\x{feff}]`)
	toolSpace  = regexp.MustCompile(`\s+`)
)

// toolClean is text the agent wrote, made safe to show: one line (line) capped at
// max runes, or its lines kept and capped at toolCodeMax.
func toolClean(s string, max int, line bool) string {
	for _, re := range toolSecretShapes {
		s = re.ReplaceAllString(s, "[redacted secret]")
	}
	s = toolSecretKV.ReplaceAllString(s, "${1}${2}[redacted secret]")
	s = sanitize(s)
	if line {
		s = toolHidden.ReplaceAllString(s, " ")
		s = strings.TrimSpace(toolSpace.ReplaceAllString(s, " "))
	} else {
		s = strings.ReplaceAll(s, "\r", "")
		s = strings.Map(func(r rune) rune {
			if r == '\n' || r == '\t' {
				return r
			}
			if toolHidden.MatchString(string(r)) {
				return -1
			}
			return r
		}, s)
		s = strings.TrimRight(s, "\n")
	}
	if max <= 0 {
		max = toolLabelMax
		if !line {
			max = toolCodeMax
		}
	}
	if utf8.RuneCountInString(s) > max {
		r := []rune(s)
		s = strings.TrimRight(string(r[:max-1]), " ") + "…"
	}
	return s
}

// toolPath names a file as a label does: the end of a long path.
func toolPath(p string) string {
	p = strings.Trim(toolClean(p, 400, true), `"'`)
	if utf8.RuneCountInString(p) <= 48 {
		return p
	}
	parts := strings.FieldsFunc(p, func(r rune) bool { return r == '/' })
	if len(parts) == 0 {
		return toolClean(p, 48, true)
	}
	out := parts[len(parts)-1]
	for i := len(parts) - 2; i >= 0 && len(parts[i])+len(out)+1 <= 44; i-- {
		out = parts[i] + "/" + out
	}
	return toolClean("…/"+out, 48, true)
}

// shellSegments splits a command into its commands: quotes honoured; && || | ; &
// and a new line separate; redirections are dropped.
func shellSegments(cmd string) [][]string {
	type tok struct {
		w      string
		op     bool
		quoted bool
	}
	var toks []tok
	var cur strings.Builder
	has, quoted := false, false
	var q rune
	push := func() {
		if has {
			toks = append(toks, tok{w: cur.String(), quoted: quoted})
		}
		cur.Reset()
		has, quoted = false, false
	}
	rs := []rune(cmd)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		if q != 0 {
			switch {
			case c == q:
				q = 0
			case c == '\\' && q == '"' && i+1 < len(rs):
				i++
				cur.WriteRune(rs[i])
			default:
				cur.WriteRune(c)
			}
			continue
		}
		switch {
		case c == '\'' || c == '"':
			q, has, quoted = c, true, true
		case c == '\\' && i+1 < len(rs):
			i++
			cur.WriteRune(rs[i])
			has, quoted = true, true
		case c == '\n' || c == ';' || c == '|' || c == '&':
			if c == '&' && i > 0 && rs[i-1] == '>' {
				cur.WriteRune(c)
				has = true
				continue
			}
			push()
			if i+1 < len(rs) && (c == '&' || c == '|') && rs[i+1] == c {
				i++
			}
			toks = append(toks, tok{op: true})
		case c == ' ' || c == '\t' || c == '\r':
			push()
		default:
			cur.WriteRune(c)
			has = true
		}
	}
	push()
	segs := [][]string{{}}
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		switch {
		case t.op:
			segs = append(segs, []string{})
		case !t.quoted && bareRedirect.MatchString(t.w):
			i++
		case !t.quoted && redirect.MatchString(t.w):
		default:
			segs[len(segs)-1] = append(segs[len(segs)-1], t.w)
		}
	}
	var out [][]string
	for _, s := range segs {
		if len(s) > 0 {
			out = append(out, s)
		}
	}
	return out
}

var (
	toolWrappers  = map[string]bool{"sudo": true, "time": true, "nohup": true, "env": true, "command": true, "exec": true, "nice": true, "npx": true, "bunx": true, "xargs": true}
	toolRunners   = map[string]string{"uv": "run", "poetry": "run", "pipenv": "run", "bundle": "exec", "pnpm": "exec", "yarn": "dlx"}
	toolMinorCmds = map[string]bool{"cd": true, "pushd": true, "popd": true, "export": true, "set": true, "source": true, ".": true, "unset": true, "true": true, ":": true, "echo": true, "printf": true, "sleep": true, "pwd": true, "clear": true, "wait": true}
	toolStrong    = map[string]bool{"Running tests": true, "Installing dependencies": true, "Building": true, "Checking the code": true, "Formatting code": true, "Committing changes": true, "Pushing changes": true}
	envAssign     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	numberish     = regexp.MustCompile(`^[0-9.]+[smhd]?$`)
	bareRedirect  = regexp.MustCompile(`^[0-9]*(>>?|<)&?[0-9-]*$`)
	redirect      = regexp.MustCompile(`^[0-9]*(>>?|<)`)
	pythonCmd     = regexp.MustCompile(`^python[0-9.]*$`)
	patchFile     = regexp.MustCompile(`(?m)^\*\*\* (?:Update|Add|Delete) File: (.+)$`)
	urlStart      = regexp.MustCompile(`^(?i:https?://)?([^/\s:?#]+)`)
	mcpToolName   = regexp.MustCompile(`^mcp__(.+?)__(.+)$`)
)

func toolBare(w []string) []string {
	w = append([]string(nil), w...)
	for guard := 0; guard < 8 && len(w) > 0; guard++ {
		c := w[0]
		switch {
		case envAssign.MatchString(c):
			w = w[1:]
		case toolWrappers[c]:
			w = w[1:]
			for len(w) > 0 && strings.HasPrefix(w[0], "-") {
				w = w[1:]
			}
		case c == "timeout":
			w = w[1:]
			for len(w) > 0 && strings.HasPrefix(w[0], "-") {
				w = w[1:]
			}
			if len(w) > 0 && numberish.MatchString(w[0]) {
				w = w[1:]
			}
		case toolRunners[c] != "" && len(w) > 1 && w[1] == toolRunners[c]:
			w = w[2:]
		default:
			return w
		}
	}
	return w
}

func toolArgs(w []string) []string {
	var out []string
	for _, a := range w[1:] {
		if !strings.HasPrefix(a, "-") {
			out = append(out, a)
		}
	}
	return out
}

func grepPattern(w []string) string {
	takes := map[string]bool{"-A": true, "-B": true, "-C": true, "-m": true, "-d": true, "-f": true, "-g": true, "-t": true, "--glob": true, "--type": true,
		"--include": true, "--exclude": true, "--exclude-dir": true, "--max-count": true, "--context": true, "--after-context": true, "--before-context": true, "--max-depth": true}
	for i := 1; i < len(w); i++ {
		a := w[i]
		switch {
		case a == "-e" || a == "--regexp":
			if i+1 < len(w) {
				return w[i+1]
			}
			return ""
		case strings.HasPrefix(a, "--regexp="):
			return a[len("--regexp="):]
		case takes[a]:
			i++
		case strings.HasPrefix(a, "-"):
		default:
			return a
		}
	}
	return ""
}

func urlHost(w []string) string {
	for _, a := range w[1:] {
		l := strings.ToLower(a)
		for _, p := range []string{"https://", "http://"} {
			if strings.HasPrefix(l, p) {
				h := a[len(p):]
				if i := strings.IndexAny(h, "/:?#"); i >= 0 {
					h = h[:i]
				}
				return h
			}
		}
	}
	return ""
}

func oneOf(s string, xs ...string) bool {
	for _, x := range xs {
		if s == x {
			return true
		}
	}
	return false
}

// toolCmdRule is what one command does, in words; ok false when no rule knows it.
// minor marks a command that says less than the rest of its chain.
func toolCmdRule(w0 []string) (label string, minor, ok bool) {
	w := toolBare(w0)
	if len(w) == 0 {
		return "", false, false
	}
	c := strings.ToLower(path.Base(w[0]))
	at := func(i int) string {
		if i < len(w) {
			return w[i]
		}
		return ""
	}
	a1, a2 := at(1), at(2)
	args := toolArgs(w)
	last := ""
	if len(args) > 0 {
		last = args[len(args)-1]
	}
	isPy := pythonCmd.MatchString(c)
	pkg := oneOf(c, "npm", "yarn", "pnpm", "bun")
	script := a1
	if a1 == "run" {
		script = a2
	}
	has := func(f string) bool {
		for _, x := range w {
			if x == f {
				return true
			}
		}
		return false
	}
	r := func(l string) (string, bool, bool) { return l, false, true }
	switch {
	case oneOf(c, "sh", "bash", "zsh", "dash") && a1 == "-c" && a2 != "":
		var first string
		for _, s := range shellSegments(a2) {
			if l, m, ok := toolCmdRule(s); ok {
				if !m {
					return l, false, true
				}
				if first == "" {
					first = l
				}
			}
		}
		if first != "" {
			return first, true, true
		}
		return "", false, false
	case isPy && a1 == "-m" && a2 != "":
		if a2 == "unittest" {
			return r("Running tests")
		}
		return toolCmdRule(w[2:])
	// tests
	case oneOf(c, "pytest", "py.test", "jest", "vitest", "mocha", "rspec", "phpunit", "tox", "nox", "ava", "karma", "ctest"),
		oneOf(c, "go", "cargo", "deno", "dotnet", "mvn", "gradle", "gradlew", "swift", "mix", "zig") && (a1 == "test" || (c == "mvn" && a1 == "verify")),
		pkg && (oneOf(a1, "test", "t") || (a1 == "run" && strings.HasPrefix(a2, "test")) || (c != "npm" && strings.HasPrefix(a1, "test"))),
		c == "make" && oneOf(a1, "test", "tests", "check"),
		c == "node" && a1 == "--test", c == "playwright" && a1 == "test":
		return r("Running tests")
	// dependencies
	case c == "npm" && oneOf(a1, "install", "i", "ci", "add"), c == "yarn" && oneOf(a1, "", "install", "add"), oneOf(c, "pnpm", "bun") && oneOf(a1, "install", "i", "add"),
		strings.HasPrefix(c, "pip") && a1 == "install", c == "uv" && ((a1 == "pip" && a2 == "install") || oneOf(a1, "sync", "add")),
		oneOf(c, "poetry", "pipenv") && oneOf(a1, "install", "add"), c == "go" && (a1 == "get" || (a1 == "mod" && oneOf(a2, "download", "tidy"))),
		c == "cargo" && oneOf(a1, "add", "fetch"), c == "bundle" && oneOf(a1, "", "install", "add"), c == "gem" && a1 == "install",
		c == "composer" && oneOf(a1, "install", "require", "update"), oneOf(c, "apt", "apt-get", "brew", "dnf", "yum") && a1 == "install", c == "apk" && a1 == "add":
		return r("Installing dependencies")
	// style and checks
	case c == "go" && a1 == "vet", oneOf(c, "golangci-lint", "staticcheck", "eslint", "flake8", "pylint", "mypy", "pyright", "shellcheck", "rubocop"),
		c == "ruff" && a1 != "format", c == "cargo" && oneOf(a1, "clippy", "check"), c == "tsc" && has("--noEmit"),
		pkg && (strings.HasPrefix(script, "lint") || strings.HasPrefix(script, "typecheck")):
		return r("Checking the code")
	case oneOf(c, "gofmt", "goimports", "prettier", "black", "rustfmt", "isort"), oneOf(c, "go", "cargo") && a1 == "fmt", c == "ruff" && a1 == "format",
		pkg && strings.HasPrefix(script, "format"):
		return r("Formatting code")
	// building
	case c == "go" && oneOf(a1, "build", "install"), c == "cargo" && a1 == "build", c == "tsc", oneOf(c, "cmake", "ninja", "webpack", "vite", "esbuild", "rollup") && a1 != "dev",
		pkg && strings.HasPrefix(script, "build"), c == "make", c == "mvn" && oneOf(a1, "package", "compile", "install"),
		oneOf(c, "gradle", "gradlew") && oneOf(a1, "build", "assemble"), c == "dotnet" && a1 == "build", c == "docker" && (a1 == "build" || (a1 == "compose" && a2 == "build")):
		return r("Building")
	case c == "git":
		switch {
		case oneOf(a1, "status", "diff", "log", "show", "blame", "shortlog", "describe"):
			return r("Checking changes")
		case oneOf(a1, "add", "commit", "rm", "mv"):
			return r("Committing changes")
		case a1 == "push":
			return r("Pushing changes")
		case oneOf(a1, "pull", "fetch", "clone"):
			return r("Fetching code")
		case oneOf(a1, "checkout", "switch", "branch", "merge", "rebase", "cherry-pick", "worktree"):
			return r("Working with branches")
		case a1 == "grep":
			if p := grepPattern(w[1:]); p != "" {
				return r("Searching for " + toolClean(p, 48, true))
			}
			return r("Searching the code")
		case oneOf(a1, "stash", "reset", "restore", "revert"):
			return r("Undoing changes")
		}
		return r("Running git " + toolClean(a1, 24, true))
	case c == "gh":
		switch a1 {
		case "pr":
			return r("Working on a pull request")
		case "issue":
			return r("Working on an issue")
		case "run":
			return r("Checking CI")
		}
		return r("Using GitHub")
	// reading, listing, searching
	case oneOf(c, "cat", "head", "tail", "less", "more", "bat", "nl", "wc"):
		var files []string
		for _, a := range args {
			if strings.Trim(a, "0123456789+") != "" {
				files = append(files, a)
			}
		}
		if len(files) == 0 {
			return "", false, false
		}
		verb := "Reading "
		if c == "wc" {
			verb = "Counting lines in "
		}
		if len(files) > 1 {
			return r(verb + fmt.Sprintf("%d files", len(files)))
		}
		return r(verb + toolPath(files[0]))
	case c == "sed":
		verb := "Reading "
		for _, a := range w {
			if strings.HasPrefix(a, "-i") || a == "--in-place" {
				verb = "Editing "
			}
		}
		if len(args) > 1 {
			return r(verb + toolPath(args[len(args)-1]))
		}
		return r(verb + "a file")
	case oneOf(c, "ls", "tree", "du", "stat", "file"):
		if last != "" {
			return r("Listing " + toolPath(last))
		}
		return r("Listing files")
	case oneOf(c, "find", "fd"):
		for i, a := range w {
			if oneOf(a, "-name", "-iname", "-path") && i+1 < len(w) {
				return r("Finding " + toolClean(w[i+1], 48, true))
			}
		}
		return r("Finding files")
	case oneOf(c, "grep", "egrep", "fgrep", "rg", "ag", "ack"):
		if p := grepPattern(w); p != "" {
			return r("Searching for " + toolClean(p, 48, true))
		}
		return r("Searching the code")
	case oneOf(c, "jq", "yq"):
		if len(args) > 1 {
			return r("Reading " + toolPath(last))
		}
		return r("Reading data")
	case oneOf(c, "diff", "cmp"):
		return r("Comparing files")
	// changing files
	case c == "mkdir":
		return r("Creating folder " + toolPath(last))
	case oneOf(c, "rm", "rmdir", "unlink", "shred"):
		if len(args) > 1 {
			return r(fmt.Sprintf("Removing %d files", len(args)))
		}
		if last != "" {
			return r("Removing " + toolPath(last))
		}
		return r("Removing files")
	case oneOf(c, "mv", "cp"):
		verb := map[string]string{"mv": "Moving ", "cp": "Copying "}[c]
		if len(args) > 2 {
			return r(verb + fmt.Sprintf("%d files", len(args)-1))
		}
		if len(args) > 0 {
			return r(verb + toolPath(args[0]))
		}
		return r(verb + "files")
	case c == "touch":
		return r("Creating " + toolPath(last))
	case oneOf(c, "chmod", "chown"):
		return r("Changing permissions of " + toolPath(last))
	case c == "ln":
		return r("Linking " + toolPath(last))
	case c == "tar":
		if strings.Contains(a1, "x") {
			return r("Unpacking files")
		}
		return r("Packing files")
	case oneOf(c, "zip", "gzip"):
		return r("Packing files")
	case oneOf(c, "unzip", "gunzip"):
		return r("Unpacking files")
	// the network
	case oneOf(c, "curl", "wget", "http", "https", "xh"):
		if h := urlHost(w); h != "" {
			return r("Fetching " + toolClean(h, 60, true))
		}
		return r("Fetching a web page")
	// running programs
	case pkg && oneOf(script, "start", "dev", "serve"):
		return r("Starting the app")
	case pkg && a1 == "run" && a2 != "":
		return r("Running the " + toolClean(a2, 40, true) + " script")
	case c == "go" && a1 == "run":
		if len(args) > 1 {
			return r("Running " + toolPath(args[1]))
		}
		return r("Running the program")
	case c == "cargo" && a1 == "run":
		return r("Running the program")
	case (isPy || oneOf(c, "node", "deno", "bun", "ruby", "perl", "php", "tsx", "ts-node")) && len(args) > 0:
		target := args[0]
		if c == "deno" && args[0] == "run" && len(args) > 1 {
			target = args[1]
		}
		return r("Running " + toolPath(target))
	case oneOf(c, "sh", "bash", "zsh") && len(args) > 0:
		return r("Running " + toolPath(args[0]))
	case strings.HasPrefix(w[0], "/") || strings.HasPrefix(w[0], "./") || strings.HasPrefix(w[0], "../"):
		return r("Running " + toolPath(w[0]))
	case oneOf(c, "docker", "podman"):
		switch {
		case oneOf(a1, "ps", "logs", "inspect", "images"):
			return r("Checking containers")
		case a1 == "compose" && a2 == "up":
			return r("Starting containers")
		}
		return r("Running a container")
	case oneOf(c, "sqlite3", "psql", "mysql", "redis-cli", "mongosh"):
		return r("Querying the database")
	case oneOf(c, "kill", "pkill", "killall"):
		return r("Stopping a process")
	case oneOf(c, "ps", "top", "lsof", "pgrep"):
		return r("Checking processes")
	// the small ones: said only when nothing else in the chain says more
	case oneOf(c, "echo", "printf"):
		return "Printing a message", true, true
	case c == "sleep":
		if numberish.MatchString(a1) && !strings.ContainsAny(a1, "smhd") {
			return "Waiting " + a1 + "s", true, true
		}
		return "Waiting", true, true
	case oneOf(c, "pwd", "whoami", "uname", "printenv", "which", "type", "hostname", "id", "date", "nproc", "df", "free"):
		return "Checking the environment", true, true
	case oneOf(c, "cd", "pushd"):
		return "Changing folder", true, true
	}
	return "", false, false
}

// toolCommandLabel is a shell command's label: the part of a chain that is its
// point, else the first part no rule knows, as written; mono says it is the command.
func toolCommandLabel(cmd string) (label string, mono bool) {
	segs := shellSegments(cmd)
	type rule struct {
		label  string
		minor  bool
		strong bool
	}
	rules := make([]*rule, len(segs))
	for i, s := range segs {
		if l, m, ok := toolCmdRule(s); ok {
			rules[i] = &rule{l, m, toolStrong[l]}
		}
	}
	for _, r := range rules {
		if r != nil && r.strong {
			return r.label, false
		}
	}
	for _, r := range rules {
		if r != nil && !r.minor {
			return r.label, false
		}
	}
	for _, s := range segs {
		b := toolBare(s)
		if len(b) > 0 && !toolMinorCmds[b[0]] {
			return toolClean(strings.Join(s, " "), toolLabelMax, true), true
		}
	}
	for _, r := range rules {
		if r != nil {
			return r.label, false
		}
	}
	if l := toolClean(cmd, toolLabelMax, true); l != "" {
		return l, true
	}
	return "Running a command", false
}

var toolKsLabels = map[string]string{"consult": "Asking an adviser", "advisers": "Listing advisers", "history": "Reading the history", "outbox_write": "Writing to the outbox", "adviser_files": "Fetching files from an adviser"}

// toolLabel is one step's words, from its tool and its input (JSON, or a plain
// string such as a command or a path). kind is what a summary counts it as: cmd,
// read, edit, search, web, agent or other. file is the file an edit names.
func toolLabel(name, input string) (label, kind string, mono bool, file string) {
	tool := strings.TrimSpace(name)
	t := strings.ToLower(tool)
	in := map[string]any{}
	if s := strings.TrimSpace(input); strings.HasPrefix(s, "{") {
		_ = json.Unmarshal([]byte(s), &in)
	}
	if len(in) == 0 && strings.TrimSpace(input) != "" {
		in["_text"] = input
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := in[k].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	f := str("file_path", "notebook_path", "path", "filename", "_text")
	clean := func(l string) string { return toolClean(l, toolLabelMax, true) }
	switch {
	case oneOf(t, "bash", "shell", "local_shell", "exec", "exec_command", "run_shell_command", "terminal", "commandexecution"):
		cmd := str("command", "cmd", "_text")
		if arr, ok := in["command"].([]any); ok {
			parts := make([]string, 0, len(arr))
			for _, p := range arr {
				parts = append(parts, fmt.Sprint(p))
			}
			cmd = strings.Join(parts, " ")
		}
		if strings.TrimSpace(cmd) == "" {
			return "Running a command", "cmd", false, ""
		}
		l, m := toolCommandLabel(cmd)
		return l, "cmd", m, ""
	case oneOf(t, "read", "view", "notebookread", "read_file", "view_image", "cat"):
		if f != "" {
			return clean("Reading " + toolPath(f)), "read", false, ""
		}
		return "Reading a file", "read", false, ""
	case oneOf(t, "edit", "multiedit", "notebookedit", "str_replace_editor", "str_replace_based_edit_tool", "replace", "edit_file"):
		if f != "" {
			return clean("Editing " + toolPath(f)), "edit", false, f
		}
		return "Editing a file", "edit", false, ""
	case oneOf(t, "write", "create", "write_file", "create_file"):
		if f != "" {
			return clean("Writing " + toolPath(f)), "edit", false, f
		}
		return "Writing a file", "edit", false, ""
	case oneOf(t, "apply_patch", "filechange"):
		patch := str("patch", "input", "_text")
		var files []string
		for _, m := range patchFile.FindAllStringSubmatch(patch, -1) {
			files = append(files, strings.TrimSpace(m[1]))
		}
		switch len(files) {
		case 0:
			return "Changing files", "edit", false, ""
		case 1:
			return clean("Editing " + toolPath(files[0])), "edit", false, files[0]
		}
		return fmt.Sprintf("Editing %d files", len(files)), "edit", false, strings.Join(files, "\n")
	case oneOf(t, "grep", "search_file_content", "search"):
		if p := str("pattern", "query", "_text"); p != "" {
			return clean("Searching for " + toolClean(p, 48, true)), "search", false, ""
		}
		return "Searching the code", "search", false, ""
	case oneOf(t, "glob", "find_files"):
		if p := str("pattern", "_text"); p != "" {
			return clean("Finding " + toolClean(p, 48, true)), "search", false, ""
		}
		return "Finding files", "search", false, ""
	case oneOf(t, "ls", "list_directory", "list_dir"):
		if f != "" {
			return clean("Listing " + toolPath(f)), "search", false, ""
		}
		return "Listing files", "search", false, ""
	case oneOf(t, "webfetch", "web_fetch", "fetch"):
		u := strings.TrimSpace(str("url", "_text"))
		if m := urlStart.FindStringSubmatch(u); m != nil {
			return clean("Opening " + toolClean(m[1], 60, true)), "web", false, ""
		}
		return "Opening a web page", "web", false, ""
	case oneOf(t, "websearch", "web_search", "google_web_search"):
		if q := str("query", "_text"); q != "" {
			return clean("Searching the web for " + toolClean(q, 48, true)), "web", false, ""
		}
		return "Searching the web", "web", false, ""
	case t == "task" || t == "agent" || strings.HasPrefix(t, "collaboration"):
		if d := str("description", "subagent_type", "_text"); d != "" {
			return clean("Helper agent: " + toolClean(d, 60, true)), "agent", false, ""
		}
		return "Starting a helper agent", "agent", false, ""
	case oneOf(t, "todowrite", "todoread", "update_plan", "write_todos"):
		return "Updating the to-do list", "other", false, ""
	case oneOf(t, "bashoutput", "bash_output"):
		return "Reading a background command", "cmd", false, ""
	case oneOf(t, "killshell", "killbash", "kill_shell"):
		return "Stopping a background command", "cmd", false, ""
	case t == "exitplanmode":
		return "Finishing the plan", "other", false, ""
	case t == "askuserquestion":
		return "Asking a question", "other", false, ""
	}
	if m := mcpToolName.FindStringSubmatch(tool); m != nil {
		if m[1] == "ks" && toolKsLabels[m[2]] != "" {
			kind := "other"
			if m[2] == "consult" {
				kind = "agent"
			}
			return toolKsLabels[m[2]], kind, false, ""
		}
		sp := func(s string) string { return strings.NewReplacer("_", " ", "-", " ").Replace(s) }
		return clean("Using " + toolClean(sp(m[2]), 40, true) + " (" + toolClean(sp(m[1]), 30, true) + ")"), "other", false, ""
	}
	if tool == "" {
		return "Using a tool", "other", false, ""
	}
	return clean("Using " + toolClean(tool, 40, true)), "other", false, ""
}

// ---- the activity model ----------------------------------------------------------

type toolStep struct {
	id, name, task, label, kind, file string
	mono                              bool
	state                             string // run, ok, bad, stopped
	started, finished                 time.Time
	reason                            string
	kids                              []*toolStep
}

// toolActivity is one run of steps between the agent's messages.
type toolActivity struct {
	steps []*toolStep
	byID  map[string]*toolStep
	last  *toolStep // the step started last
}

func toolEach(steps []*toolStep, f func(*toolStep)) {
	for _, s := range steps {
		f(s)
		toolEach(s.kids, f)
	}
}

func (g *toolActivity) empty() bool { return g == nil || len(g.steps) == 0 }

func (g *toolActivity) find(t transcriptEntry) *toolStep {
	if t.ToolUseID != "" && g.byID[t.ToolUseID] != nil {
		return g.byID[t.ToolUseID]
	}
	var hit *toolStep
	toolEach(g.steps, func(x *toolStep) {
		if hit == nil && x.state == "run" && x.name == t.ToolName && x.task == t.TaskID && (t.ToolUseID == "" || x.id == "") {
			hit = x
		}
	})
	return hit
}

// add takes one tool event. A start opens a step, under the one helper agent of
// that instruction still running when there is exactly one; a finish closes its
// step, or is added already ended when its start was before this window.
func (g *toolActivity) add(t transcriptEntry, at time.Time) *toolStep {
	if g.byID == nil {
		g.byID = map[string]*toolStep{}
	}
	if t.Kind == "tool_finished" {
		x := g.find(t)
		if x == nil {
			x = g.add(transcriptEntry{Kind: "tool_started", ToolName: t.ToolName, ToolUseID: t.ToolUseID, TaskID: t.TaskID}, time.Time{})
		}
		x.state, x.finished = "ok", at
		if t.Failed {
			x.state = "bad"
			if l := strings.TrimSpace(strings.SplitN(strings.TrimSpace(t.Text), "\n", 2)[0]); l != "" {
				x.reason = toolClean(l, 160, true)
			}
		}
		return x
	}
	label, kind, mono, file := toolLabel(t.ToolName, t.Text)
	x := &toolStep{id: t.ToolUseID, name: t.ToolName, task: t.TaskID, label: label, kind: kind, mono: mono, file: file, state: "run", started: at}
	var helpers []*toolStep
	toolEach(g.steps, func(y *toolStep) {
		if y.kind == "agent" && y.state == "run" && y.task == t.TaskID {
			helpers = append(helpers, y)
		}
	})
	if len(helpers) == 1 && kind != "agent" {
		helpers[0].kids = append(helpers[0].kids, x)
	} else {
		g.steps = append(g.steps, x)
	}
	if x.id != "" {
		g.byID[x.id] = x
	}
	g.last = x
	return x
}

// stop: the instruction ended; a step of it still running did not report an end.
func (g *toolActivity) stop(task string) {
	toolEach(g.steps, func(x *toolStep) {
		if x.state == "run" && (task == "" || x.task == task) {
			x.state = "stopped"
		}
	})
}

var toolNouns = map[string][4]string{
	"cmd": {"Ran %d command", "Ran %d commands", "%d command", "%d commands"}, "read": {"Read %d file", "Read %d files", "%d file read", "%d files read"},
	"edit": {"Edited %d file", "Edited %d files", "%d file edited", "%d files edited"}, "search": {"%d search", "%d searches", "%d search", "%d searches"},
	"web": {"Opened %d web page", "Opened %d web pages", "%d web page opened", "%d web pages opened"}, "agent": {"%d helper agent", "%d helper agents", "%d helper agent", "%d helper agents"},
	"other": {"%d other step", "%d other steps", "%d other step", "%d other steps"},
}

func toolDuration(d time.Duration) string {
	s := int(d.Round(time.Second) / time.Second)
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		if s%60 == 0 {
			return fmt.Sprintf("%dm", s/60)
		}
		return fmt.Sprintf("%dm %ds", s/60, s%60)
	}
	if s%3600/60 == 0 {
		return fmt.Sprintf("%dh", s/3600)
	}
	return fmt.Sprintf("%dh %dm", s/3600, s%3600/60)
}

type toolSummary struct {
	state                    string // run, bad, stopped, ok
	parts                    []string
	failed, running, stopped int
	total                    int
	current                  *toolStep
	failures                 []*toolStep
	elapsed                  string
}

func summarize(steps []*toolStep) toolSummary {
	var m toolSummary
	count := map[string]int{}
	edited := map[string]bool{}
	unknown := 0
	var first, last time.Time
	span := func(t time.Time) {
		if t.IsZero() {
			return
		}
		if first.IsZero() || t.Before(first) {
			first = t
		}
		if t.After(last) {
			last = t
		}
	}
	toolEach(steps, func(x *toolStep) {
		switch x.state {
		case "bad":
			m.failed++
			m.failures = append(m.failures, x)
		case "run":
			m.running++
			m.current = x
		case "stopped":
			m.stopped++
		}
		span(x.started)
		span(x.finished)
	})
	for _, x := range steps {
		if x.kind == "edit" {
			if x.file != "" {
				for _, f := range strings.Split(x.file, "\n") {
					edited[f] = true
				}
			} else {
				unknown++
			}
			continue
		}
		count[x.kind]++
	}
	count["edit"] = len(edited) + unknown
	for _, k := range []string{"cmd", "read", "edit", "search", "web", "agent", "other"} {
		n := count[k]
		if n == 0 {
			continue
		}
		i := 0
		if len(m.parts) > 0 {
			i = 2
		}
		if n != 1 {
			i++
		}
		m.parts = append(m.parts, fmt.Sprintf(toolNouns[k][i], n))
	}
	m.total = len(steps)
	switch {
	case m.running > 0:
		m.state = "run"
	case m.failed > 0:
		m.state = "bad"
	case m.stopped > 0:
		m.state = "stopped"
	default:
		m.state = "ok"
	}
	if last.After(first) {
		m.elapsed = toolDuration(last.Sub(first))
	}
	return m
}

// live is the one line a terminal shows while the run goes on: the step running
// now and how far the run has got.
func (g *toolActivity) live() string {
	m := summarize(g.steps)
	cur := "Working"
	if m.current != nil {
		cur = m.current.label
	} else if g.last != nil {
		cur = g.last.label // between two steps: the one just done
	}
	n := 0
	toolEach(g.steps, func(*toolStep) { n++ })
	s := cur + " · step " + commas(int64(n))
	if m.failed > 0 {
		s += fmt.Sprintf(" · %d failed", m.failed)
	}
	return s
}

// summary is the run said once: what was done, how many failed, how long.
func (g *toolActivity) summary() (state, text string) {
	m := summarize(g.steps)
	parts := append([]string(nil), m.parts...)
	if len(g.steps) == 1 && len(g.steps[0].kids) == 0 {
		parts = []string{g.steps[0].label}
	}
	if m.failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", m.failed))
	}
	if m.stopped > 0 {
		parts = append(parts, fmt.Sprintf("%d did not report an end", m.stopped))
	}
	if m.elapsed != "" {
		parts = append(parts, m.elapsed)
	}
	return m.state, strings.Join(parts, " · ")
}

// failures are the failed steps, each with the first line of why where it is known.
func (g *toolActivity) failures() []string {
	var out []string
	for _, x := range summarize(g.steps).failures {
		l := x.label
		if x.reason != "" {
			l += ": " + x.reason
		}
		out = append(out, l)
	}
	return out
}

// stepLabels remembers each started step's words by the runner's id, so its finish
// line says them too; bounded, it starts again when full.
var (
	stepLabelsMu sync.Mutex
	stepLabels   = map[string]string{}
)

// stepKey names a step for its finish line: the runner's id, else its tool and task.
func stepKey(t transcriptEntry) string {
	if t.ToolUseID != "" {
		return t.ToolUseID
	}
	return t.ToolName + "\x00" + t.TaskID
}

// stepLine is one step as a plain line, for a pipe, a file, --verbose and the
// history: what it did and its tool, and on the start (when the label is not the
// input itself) the input's first line, as the window always showed it.
func stepLine(t transcriptEntry) string {
	tool := toolClean(orUnnamedTool(t.ToolName), 60, true)
	if t.Kind == "tool_started" {
		label, _, mono, _ := toolLabel(t.ToolName, t.Text)
		stepLabelsMu.Lock()
		if len(stepLabels) > 4096 {
			stepLabels = map[string]string{}
		}
		stepLabels[stepKey(t)] = label
		stepLabelsMu.Unlock()
		s := "started  " + label + " (" + tool + ")"
		if d := firstLineOf(t.Text); d != "" && !mono && !strings.HasPrefix(strings.TrimSpace(t.Text), "{") {
			s += ": " + toolClean(d, toolCodeMax, true)
		}
		return s
	}
	stepLabelsMu.Lock()
	label := stepLabels[stepKey(t)]
	stepLabelsMu.Unlock()
	if label == "" {
		label, _, _, _ = toolLabel(t.ToolName, "")
	}
	outcome := "done     "
	if t.Failed {
		outcome = "failed   "
	}
	s := outcome + label + " (" + tool + ")"
	if d := firstLineOf(t.Text); d != "" {
		s += ": " + toolClean(d, toolCodeMax, true)
	}
	return s
}

// ---- the line windows (ks agent open) --------------------------------------------

// activityPrinter keeps a window's run of steps. On a terminal (and not verbose)
// a step only redraws one live line, and the run is printed as its summary when
// the next other line arrives; otherwise every step is a plain line.
type activityPrinter struct {
	w     io.Writer
	live  bool // a terminal, not --verbose, not --json
	draw  bool // redraw the live line (not for the history printed at open)
	g     *toolActivity
	head  string // the first step's position and time, for the summary line
	shown bool   // the live line is on the screen
	spin  int
}

func newActivityPrinter(w io.Writer, live bool) *activityPrinter {
	return &activityPrinter{w: w, live: live, draw: live, g: &toolActivity{}}
}

// step takes one journal event; it answers false for anything that is not a tool
// step, which the caller prints after calling flush.
func (p *activityPrinter) step(e journalEvent) bool {
	t := transcriptOf(e)
	if t == nil || (t.Kind != "tool_started" && t.Kind != "tool_finished") {
		return false
	}
	if !p.live {
		return false
	}
	if p.g.empty() {
		p.head = fmt.Sprintf("%-6d %s", e.StreamSeq, clock(e.ObservedAt))
	}
	at, _ := time.Parse(time.RFC3339Nano, firstNonEmpty(e.ObservedAt, e.RecordedAt))
	p.g.add(*t, at)
	if !p.draw {
		return true
	}
	p.spin++
	frame := spinFrames[p.spin%len(spinFrames)]
	fmt.Fprint(p.w, "\r\x1b[K"+fitWidth(frame+" "+p.g.live(), max(20, termColumns()-1)))
	p.shown = true
	return true
}

// endOf: an event that ends an instruction closes its steps still open (they did
// not report an end).
func (p *activityPrinter) endOf(e journalEvent) {
	if p.g.empty() {
		return
	}
	var v struct {
		Type   string `json:"type"`
		TaskID string `json:"task_id"`
	}
	_ = json.Unmarshal(e.Payload, &v)
	if v.Type != "task.finished" {
		return
	}
	task := firstNonEmpty(v.TaskID, e.TaskID)
	if task == "" && e.SubjectType == "task" {
		task = e.SubjectID
	}
	p.g.stop(task)
}

// flush prints the run as its summary (and its failures) and clears the live line.
func (p *activityPrinter) flush() {
	if p.shown {
		fmt.Fprint(p.w, "\r\x1b[K")
		p.shown = false
	}
	if p.g.empty() {
		return
	}
	state, text := p.g.summary()
	mark := map[string]string{"ok": iconDone, "bad": iconFailed, "stopped": "■", "run": iconState}[state]
	fmt.Fprintln(p.w, p.head+" "+fmt.Sprintf("%-6s %s %s", "tool", mark, text))
	for _, f := range p.g.failures() {
		fmt.Fprintln(p.w, strings.Repeat(" ", len(p.head)+1)+fmt.Sprintf("%-6s   %s %s", "", iconFailed, f))
	}
	p.g = &toolActivity{}
}

// ---- the app's conversation -------------------------------------------------------

// appActivityLines is a finished run as the app prints it: one summary line with one
// state mark, then each failed step with the first line of why.
func appActivityLines(g *toolActivity, width int) string {
	if g.empty() {
		return ""
	}
	state, text := g.summary()
	var mark string
	switch state {
	case "bad":
		mark = th.bad(iconFailed)
	case "stopped":
		mark = th.dim("■")
	case "run":
		mark = th.accent(iconState)
	default:
		mark = th.ok(iconDone)
	}
	lines := wrapHang("  "+mark+" ", "    ", th.dim(text), width)
	for _, f := range g.failures() {
		lines = append(lines, wrapHang("    "+th.bad(iconFailed)+" ", "      ", th.bad(f), width)...)
	}
	return strings.Join(lines, "\n")
}

// appActivityLive is the live region's line while a run goes on.
func appActivityLive(g *toolActivity) string {
	if g.empty() {
		return ""
	}
	return "  " + th.accent(iconState) + " " + th.dim(g.live())
}

// appRun keeps the app's current run of steps: a tool event joins it (true), and
// anything else ends it, answering the lines to print first.
type appRun struct{ g *toolActivity }

func (r *appRun) take(e journalEvent, width int) (lines string, joined bool) {
	if r.g == nil {
		r.g = &toolActivity{}
	}
	if t := transcriptOf(e); t != nil && (t.Kind == "tool_started" || t.Kind == "tool_finished") {
		at, _ := time.Parse(time.RFC3339Nano, firstNonEmpty(e.ObservedAt, e.RecordedAt))
		r.g.add(*t, at)
		return "", true
	}
	var v struct {
		Type   string `json:"type"`
		TaskID string `json:"task_id"`
	}
	_ = json.Unmarshal(e.Payload, &v)
	if v.Type == "task.finished" && !r.g.empty() {
		task := firstNonEmpty(v.TaskID, e.TaskID)
		if task == "" && e.SubjectType == "task" {
			task = e.SubjectID
		}
		r.g.stop(task)
	}
	return r.end(width), false
}

// end prints nothing more for the run: its lines, and a fresh run after it.
func (r *appRun) end(width int) string {
	if r.g == nil || r.g.empty() {
		return ""
	}
	s := appActivityLines(r.g, width)
	r.g = &toolActivity{}
	return s
}
