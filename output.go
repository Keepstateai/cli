// output.go: one shape for what the client says (KS-007). Humans get lines;
// scripts get --json: a document with schema_version, request_id and either
// data or error, on stdout and nothing else there, with progress and
// warnings on stderr. Every failure names what failed, whether remote work
// started, the one safe next command, and the operation or request id when
// there is one, and exits by the table in C03. A missing figure is null,
// never zero; a secret that a server message might carry never reaches
// the terminal.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// exit codes, C03
const (
	exitOK           = 0
	exitFailed       = 1 // a known operation failure
	exitUsage        = 2 // syntax, missing selection, unsupported local input, untrusted configuration
	exitAuth         = 3 // authentication or authorization
	exitTemporary    = 4 // transport, unavailable, timeout; remote work may exist
	exitConflict     = 5 // revision or state conflict, quota, admission
	exitIntegrity    = 6 // integrity or security-policy rejection
	exitNeedsAnswers = 7 // a plan is waiting for your answers and none could be asked for here (no terminal, no --answer, no --accept-defaults)
	exitInterrupt    = 130
)

// globalFlags are accepted by every command, after its own options.
var globalFlags = []Flag{
	{Name: "json", Kind: flagBool, Summary: "stable JSON on stdout: schema_version, request_id, data or error; progress stays on stderr"},
	{Name: "plain", Kind: flagBool, Summary: "one fact per line, no alignment or colour (the human output is already plain; this pins it)"},
	{Name: "no-color", Kind: flagBool, Summary: "no colour codes; colour is also off in a pipe, in a file, in CI and when the terminal asks for none"},
	{Name: "quiet", Kind: flagBool, Summary: "no progress lines on stderr; results and errors still print"},
	{Name: "no-input", Kind: flagBool, Summary: "never prompt or open a browser; a decision that needs you fails with exit 2 and the flag to pass"},
	{Name: "yes", Kind: flagBool, Summary: "skip a displayed confirmation when every input is already exact; never a grant, budget, approval or trust, and of the deletion plans only ks key delete's, which it shows first"},
	{Name: "wait-timeout", Kind: flagString, Value: "DURATION", Summary: "how long to wait for an accepted operation before reporting it as continuing; default 120s"},
}

type outputSettings struct {
	json, plain, noColor, quiet, noInput, yes bool
	requestID                                 string
}

var out outputSettings

// applyGlobals reads the global flags of a parsed invocation once.
func applyGlobals(inv *Invocation) error {
	out = outputSettings{json: inv.Bool("json"), plain: inv.Bool("plain"), noColor: inv.Bool("no-color"), quiet: inv.Bool("quiet"), noInput: inv.Bool("no-input"), yes: inv.Bool("yes"), requestID: "req_" + newIdempotencyKey()[5:17]}
	if inv.Set("wait-timeout") {
		d, err := time.ParseDuration(inv.Str("wait-timeout"))
		if err != nil || d <= 0 {
			return fmt.Errorf("--wait-timeout %q is not a duration like 120s or 5m", inv.Str("wait-timeout"))
		}
		waitBound = d
	}
	return nil
}

var waitBound = waitTimeout

// progress writes a progress or warning line to stderr, never to stdout.
func progress(format string, a ...any) {
	if out.quiet {
		return
	}
	if appSink != nil {
		appSink(fmt.Sprintf(format, a...))
		return
	}
	fmt.Fprintf(os.Stderr, format+"\n", a...)
}

// emit prints a read's result or a mutation's receipt. In --json mode the
// envelope goes to stdout; in human mode the caller's text does.
func emit(data any, human func()) {
	if out.json {
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(map[string]any{"schema_version": 2, "request_id": out.requestID, "data": data})
		return
	}
	human()
}

// emitLine prints one event object per line in --json mode (a follow or
// log stream), or the human line otherwise.
func emitLine(data any, human string) {
	if out.json {
		b, _ := json.Marshal(data)
		fmt.Println(string(b))
		return
	}
	if appSink != nil {
		appSink(human)
		return
	}
	fmt.Println(human)
}

// cliError is the one error shape.
type cliError struct {
	Code        int    `json:"-"`
	Kind        string `json:"code"`
	Message     string `json:"message"`
	WorkStarted string `json:"work_started"` // yes | no | unknown; unknown is a real answer, never rounded to no
	NextAction  string `json:"next_action,omitempty"`
	OperationID string `json:"operation_id,omitempty"`
	HTTPStatus  int    `json:"http_status,omitempty"`
	// Detail is the refusal's own facts, as FIELDS. A refusal that a person
	// has to act on — which record is blocked, what it is known to have
	// done, what was never established, what waits behind it, what may
	// actually be done next — is not one sentence to be read apart again:
	// it is a document in --json and an aligned block for a reader, and the
	// message above is the summary of it rather than the only copy of it.
	// Errors that have no such facts carry none and read exactly as before.
	Detail any `json:"detail,omitempty"`
	// Title and Why are the words of the designed error block a person sees
	// at a terminal: "Can't X" and one or two short sentences. Both are
	// optional and never part of --json; when they are empty the block
	// splits Message at its first "; " or ". ".
	Title string   `json:"-"`
	Why   []string `json:"-"`
}

// errorDetail is a Detail that can also state itself to a person. The block
// is printed ABOVE the message, because somebody reading a refusal needs the
// facts before the sentence that summarises them.
type errorDetail interface{ detailLines() []string }

const (
	workNo      = "no"
	workYes     = "yes"
	workUnknown = "unknown"
)

func (e *cliError) Error() string { return e.Message }

// hostedErr carries the control plane's status and typed reason so the
// exit code follows the table rather than the message. Mutation marks a
// request that could have started remote work.
type hostedErr struct {
	Status   int
	Type     string
	Message  string
	Mutation bool
	// Raw is the refusal's body, kept for the few refusals that carry facts
	// beyond the message (a decision that lost says what was decided, and by
	// whom). Never printed as is.
	Raw []byte
}

func (e *hostedErr) Error() string {
	if e.Type != "" {
		return fmt.Sprintf("%s (%s)", e.Message, e.Type)
	}
	return e.Message
}

// classify maps any error to the exit table and the error shape.
func classify(err error) *cliError {
	var ce *cliError
	if errors.As(err, &ce) {
		if ce.WorkStarted == "" {
			ce.WorkStarted = workNo
		}
		return ce
	}
	var ue *UsageError
	if errors.As(err, &ue) {
		return &cliError{Code: exitUsage, Kind: "usage", Message: ue.Message, NextAction: ue.Suggestion, WorkStarted: workNo}
	}
	var te transportErr
	if errors.As(err, &te) {
		ws := workNo
		if te.mutation {
			ws = workUnknown // the request may have arrived; nothing came back
		}
		return &cliError{Code: exitTemporary, Kind: "unreachable", Message: "the control plane did not answer: " + sanitize(te.err.Error()), WorkStarted: ws}
	}
	var he *hostedErr
	if errors.As(err, &he) && he.Type == "ks_client_too_old" {
		// the service refused by name an operation newer than this client's
		// declared protocol: nothing was done, and the message names the
		// capability it belongs to
		return &cliError{Code: exitFailed, Kind: he.Type, Message: sanitize(he.Message), HTTPStatus: he.Status, WorkStarted: workNo,
			NextAction: "ks update (this client speaks protocol " + clientProtocolText + ")"}
	}
	if errors.As(err, &he) {
		// KS-090: the service's rollout and recovery refusals, by name
		switch he.Type {
		case "ks_account_waiting_erasure":
			// signing in again changes nothing: the website is where the
			// account is kept
			var doc struct {
				Error struct {
					NextAction string `json:"next_action"`
				} `json:"error"`
			}
			next := "sign in on the website to keep the account"
			if json.Unmarshal(he.Raw, &doc) == nil && strings.HasPrefix(doc.Error.NextAction, "https://") {
				next = "open " + sanitize(doc.Error.NextAction) + " and sign in to keep the account"
			}
			return &cliError{Code: exitAuth, Kind: he.Type, HTTPStatus: he.Status, WorkStarted: workNo,
				Message: sanitize(he.Message) + " [" + he.Type + "]", NextAction: next}
		case "ks_rollout_paused":
			return &cliError{Code: exitTemporary, Kind: he.Type, HTTPStatus: he.Status, WorkStarted: workNo,
				Message:    "the service has paused new actions of this kind: " + sanitize(he.Message) + " [ks_rollout_paused]",
				NextAction: "retry later; status, cancellation and results still work"}
		case "ks_read_only_recovery":
			return &cliError{Code: exitTemporary, Kind: he.Type, HTTPStatus: he.Status, WorkStarted: workNo,
				Message:    "the service is in read-only recovery: " + sanitize(he.Message) + " [ks_read_only_recovery]",
				NextAction: "retry after the service's repair; reading (status, lists, results) still works"}
		case "ks_legacy_retired":
			return &cliError{Code: exitFailed, Kind: he.Type, HTTPStatus: he.Status, WorkStarted: workNo,
				Message:    sanitize(he.Message) + " [ks_legacy_retired]",
				NextAction: "start an agent session instead: ks run --agent (existing sessions keep their status, saves and results)"}
		case "ks_context_unsupported":
			// the chosen organization's context, on a list or a creation
			// that has no organization view: nothing personal is shown there
			// the service may name a better step than leaving the context (a
			// plain machine names the agent session that runs as the
			// organization); a step that is not a ks command is not shown
			next := "ks context use personal"
			var doc struct {
				Error struct {
					NextAction string `json:"next_action"`
				} `json:"error"`
			}
			if json.Unmarshal(he.Raw, &doc) == nil && strings.HasPrefix(doc.Error.NextAction, "ks ") {
				next = sanitize(doc.Error.NextAction)
			}
			return &cliError{Code: exitUsage, Kind: he.Type, HTTPStatus: he.Status, WorkStarted: workNo,
				Message:    sanitize(he.Message) + " [ks_context_unsupported]",
				NextAction: next}
		}
		if m := managedRefusal(he); m != nil {
			// a call or a choice on KeepState's key refused before anything
			// was sent: the service's words and the next step
			return m
		}
		c := &cliError{Kind: he.Type, Message: sanitize(he.Message), HTTPStatus: he.Status, WorkStarted: workNo}
		if c.Kind == "" {
			c.Kind = "http_" + fmt.Sprint(he.Status)
		}
		switch {
		case he.Status == http.StatusUnauthorized || he.Status == http.StatusForbidden:
			c.Code = exitAuth
			c.NextAction = "ks login"
		case he.Status == http.StatusConflict || he.Status == http.StatusTooManyRequests || he.Status == http.StatusPaymentRequired:
			c.Code = exitConflict
		case he.Status == http.StatusUnprocessableEntity:
			c.Code = exitIntegrity
		case he.Status == http.StatusBadGateway || he.Status == http.StatusGatewayTimeout:
			// the control plane answered for a fleet it could not hear from:
			// the fleet may have done the work before the door closed
			c.Code = exitTemporary
			if he.Mutation {
				c.WorkStarted = workUnknown
			}
		case he.Status == http.StatusServiceUnavailable:
			c.Code = exitTemporary
		default:
			c.Code = exitFailed
		}
		return c
	}
	if errors.Is(err, errNoOperations) {
		return &cliError{Code: exitFailed, Kind: "no_operation_records", Message: err.Error(), WorkStarted: workNo}
	}
	msg := sanitize(err.Error())
	if strings.Contains(msg, "CHECKSUM MISMATCH") || strings.Contains(msg, "sha256") && strings.Contains(msg, "refused") {
		return &cliError{Code: exitIntegrity, Kind: "integrity", Message: msg, WorkStarted: workNo}
	}
	return &cliError{Code: exitFailed, Kind: "failed", Message: msg, WorkStarted: workNo}
}

// fail prints the error in the mode's shape and exits by the table.
// failPrelude, when set, runs first in fail: a line being redrawn on the
// terminal (a spinner) is closed before the failure's words are printed.
var failPrelude func()

// exitFn ends the process by the table; a command that carries on past one
// path's failure (ks file upload with several paths) swaps it for the length
// of that path.
var exitFn = os.Exit

func fail(err error) {
	if f := failPrelude; f != nil {
		failPrelude = nil
		f()
	}
	ce := classify(err)
	if out.json {
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(map[string]any{"schema_version": 2, "request_id": out.requestID, "error": ce})
	} else if appChild() {
		failInApp(ce)
	} else if _, eu := cmdUI(); eu.tty && eu.t.on() {
		// a person at a terminal with colour on: the designed block. Every
		// other stream (--plain, NO_COLOR, a pipe, a file) gets the contract
		// lines below, byte for byte.
		renderError(eu, ce)
	} else {
		if d, ok := ce.Detail.(errorDetail); ok {
			for _, line := range d.detailLines() {
				fmt.Fprintln(os.Stderr, line)
			}
		}
		fmt.Fprintln(os.Stderr, "error:", ce.Message)
		if ce.OperationID != "" {
			fmt.Fprintln(os.Stderr, "operation:", ce.OperationID)
		}
		switch ce.WorkStarted {
		case workYes:
			fmt.Fprintln(os.Stderr, "Remote work started: yes.")
		case workUnknown:
			fmt.Fprintln(os.Stderr, "Remote work started: unknown. Do not rerun this command blindly.")
		default:
			fmt.Fprintln(os.Stderr, "Remote work started: no.")
		}
		if ce.NextAction != "" {
			fmt.Fprintln(os.Stderr, "Next:", ce.NextAction)
		}
	}
	runExitHooks()
	exitFn(ce.Code)
}

// exitHooks run once before a failure exits the process: what a stream
// put on the terminal (its status) is taken back on that way out too.
var exitHooks struct {
	sync.Mutex
	fns []func()
}

func onExit(f func()) {
	exitHooks.Lock()
	exitHooks.fns = append(exitHooks.fns, f)
	exitHooks.Unlock()
}

func runExitHooks() {
	exitHooks.Lock()
	fns := exitHooks.fns
	exitHooks.fns = nil
	exitHooks.Unlock()
	for _, f := range fns {
		f()
	}
}

// appChild: this process is a / command running inside the app (the app sets
// KS_IN_APP for the commands it runs). Its refusals then read in the app's
// words: what went wrong and what to do next, as a / command. The contract
// lines a script reads (Remote work started, Next: ks ...) stay exactly as
// they are everywhere else, and --json is untouched.
func appChild() bool { return os.Getenv("KS_IN_APP") == "1" }

// appConfirmMarker starts the line a / command prints when it needs a
// confirmation the app can ask for itself: the app shows a confirm card and,
// on yes, runs the command that confirms it. Never shown to a person.
const appConfirmMarker = "\x1eks-confirm "

func failInApp(ce *cliError) {
	if ce.Kind == "confirmation_required" && ce.NextAction != "" {
		b, _ := json.Marshal(map[string]string{"message": ce.Message, "next": ce.NextAction})
		fmt.Fprintln(os.Stderr, appConfirmMarker+string(b))
		exitFn(ce.Code)
	}
	if d, ok := ce.Detail.(errorDetail); ok {
		for _, line := range d.detailLines() {
			fmt.Fprintln(os.Stderr, line)
		}
	}
	fmt.Fprintln(os.Stderr, iconFailed+" "+sentence(ce.Message))
	switch ce.WorkStarted {
	case workYes:
		fmt.Fprintln(os.Stderr, "  It had already started on the service.")
	case workUnknown:
		fmt.Fprintln(os.Stderr, "  Whether it started on the service is not known, so don't run it again blindly.")
	}
	if ce.OperationID != "" {
		fmt.Fprintln(os.Stderr, "  /operation show "+ce.OperationID+" shows where it stands.")
	}
	if ce.NextAction != "" {
		fmt.Fprintln(os.Stderr, "  Next: "+asSlash(ce.NextAction))
	}
}

var ksCommandWords = regexp.MustCompile(`(^|[\s(:"'])ks ([a-z])`)

// asSlash rewrites the ks commands in a next step as the / commands that
// run them in the app.
func asSlash(s string) string {
	return ksCommandWords.ReplaceAllString(s, "$1/$2")
}

var (
	controlChars = regexp.MustCompile(`[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]|\x1b\[[0-9;?]*[ -/]*[@-~]`)
	secretShapes = regexp.MustCompile(`(?i)(ksk_[a-z0-9]+|sk-[a-z0-9_-]{8,}|bearer\s+[a-z0-9._-]+|ks_sk_[a-z0-9]+)`)
)

// sanitize strips terminal control sequences and redacts anything shaped
// like a credential from text the client did not write itself.
func sanitize(s string) string {
	s = controlChars.ReplaceAllString(s, "")
	return secretShapes.ReplaceAllString(s, "[redacted]")
}

// figure renders a possibly-absent number for humans: a missing value is
// "unavailable", a present zero is "0".
func figure(v any) string {
	switch n := v.(type) {
	case nil:
		return "unavailable"
	case float64:
		return commas(int64(n))
	case int64:
		return commas(n)
	case int:
		return commas(int64(n))
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return commas(i)
		}
		return n.String()
	case string:
		if n == "" {
			return "unavailable"
		}
		return n
	}
	return fmt.Sprint(v)
}

// confirmByNaming is the refusal of a step confirmed only by naming what it
// acts on, where nobody can be asked to type the name (no terminal, --no-input,
// or a / command in the app). It names the flag that confirms it, and speaks of
// --yes only when --yes was given: a refusal that blames a flag the person
// never typed sends them looking for the wrong thing.
func confirmByNaming(what, confirmFlag, nothing string) string {
	msg := fmt.Sprintf("%s is confirmed by naming it: add %s", what, confirmFlag)
	if out.yes {
		msg += " (--yes does not confirm it)"
	}
	return msg + "; " + nothing
}
