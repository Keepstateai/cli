// keys.go: the provider-key inventory on the command line (KS-023 to
// KS-025). Every verb here reads or changes metadata: an id, a provider,
// an alias, the last four characters, whether the key is enabled. The
// secret itself enters once, through standard input on ks key add, and
// never appears in an argument, a log, an error or an answer. A session
// is bound to a key by its id (ks session key set), so a rotation or a
// second key of the same provider can never be substituted for it.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

type customerKey struct {
	ID        string `json:"id"`
	Provider  string `json:"provider"`
	Alias     string `json:"alias"`
	Last4     string `json:"last4"`
	Enabled   bool   `json:"enabled"`
	Revision  int64  `json:"revision"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	// Kind, ExpiresAt, State and StateWords are on a Claude plan sign-in's
	// row only (claude_plan.go); every other key's row has none of them
	Kind       string `json:"kind,omitempty"`
	ExpiresAt  string `json:"expires_at,omitempty"`
	State      string `json:"state,omitempty"`
	StateWords string `json:"state_words,omitempty"`
}

func fetchKeys(cr hostedCreds) ([]customerKey, error) { return fetchKeysIn(cr, "") }

// keyPath is a key route in a context: the organization's keys (its owners'
// and admins') when org names one, your own otherwise, exactly as before.
func keyPath(org, path string) string {
	if org == "" {
		return path
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "context=" + url.QueryEscape(org)
}

// keyContext is the context the key verbs act in: ks context use names it.
// In an organization's context they manage the organization's own keys,
// never yours; in your personal context, your own, as always.
func keyContext(cr hostedCreds) string { return currentContext(cr) }

func fetchKeysIn(cr hostedCreds, org string) ([]customerKey, error) {
	var env struct {
		Data struct {
			Items []customerKey `json:"items"`
		} `json:"data"`
	}
	if err := hostedCall(cr, "GET", keyPath(org, "/api/v2/keys"), nil, &env); err != nil {
		return nil, keyOrgErr(err, org)
	}
	return env.Data.Items, nil
}

// keyOrgErr says, for a refusal in an organization's context, whose keys
// these are; a person's own refusals pass through as they were.
func keyOrgErr(err error, org string) error {
	if org == "" {
		return err
	}
	var he *hostedErr
	if errors.As(err, &he) && he.Status == 403 && he.Type == "ks_forbidden" {
		return &cliError{Code: exitFailed, Kind: "forbidden", Message: "the organization " + org + "'s keys are managed by its owners and admins; your role there does not reach them. Your own keys: ks context use personal", NextAction: "ks context use personal"}
	}
	return orgErr(err, "nothing was done")
}

// resolveKey answers the one key an argument names: its id, or its alias
// when exactly one key carries it.
func resolveKey(cr hostedCreds, arg string) (customerKey, error) { return resolveKeyIn(cr, "", arg) }

func resolveKeyIn(cr hostedCreds, org, arg string) (customerKey, error) {
	keys, err := fetchKeysIn(cr, org)
	if err != nil {
		return customerKey{}, err
	}
	var byAlias []customerKey
	for _, k := range keys {
		if k.ID == arg {
			return k, nil
		}
		if k.Alias != "" && k.Alias == arg {
			byAlias = append(byAlias, k)
		}
	}
	switch len(byAlias) {
	case 1:
		return byAlias[0], nil
	case 0:
		if org != "" {
			return customerKey{}, &cliError{Code: exitUsage, Kind: "not_found", Message: fmt.Sprintf("no key of the organization %s is %q (an id or an alias); your own keys are not the organization's (ks context use personal)", org, arg), NextAction: "ks key list"}
		}
		return customerKey{}, &cliError{Code: exitUsage, Kind: "not_found", Message: fmt.Sprintf("no key of yours is %q (an id or an alias)", arg), NextAction: "ks key list"}
	}
	return customerKey{}, &cliError{Code: exitUsage, Kind: "ambiguous", Message: fmt.Sprintf("%d keys carry the alias %q; give the id", len(byAlias), arg), NextAction: "ks key list"}
}

// keyCells are a key's cells in a list: id, provider, alias, last four, state.
func keyCells(k customerKey) []string {
	if k.Provider == claudePlanProvider {
		return planKeyCells(k, time.Now())
	}
	state := "enabled"
	if !k.Enabled {
		state = "disabled"
	}
	alias := k.Alias
	if alias == "" {
		alias = "-"
	}
	return []string{k.ID, k.Provider, alias, "…" + k.Last4, state}
}

func keyLine(k customerKey) string {
	c := keyCells(k)
	return fmt.Sprintf("%-14s %-11s %-18s %-6s %s", c[0], c[1], c[2], c[3], c[4])
}

// keyCols are the columns of a key list.
var keyCols = []Col{{Title: "Key"}, {Title: "Provider"}, {Title: "Alias"}, {Title: "Last 4"}, {Title: "State"}}

func keyRows(keys []customerKey) [][]string {
	var rows [][]string
	for _, k := range keys {
		rows = append(rows, keyCells(k))
	}
	return rows
}

// keyListScreen is ks key list: the keys, then (beside your own, where the
// service lists it) KeepState's key, in sentences.
func keyListScreen(org string, keys []customerKey, managed []string, offerPlan bool, planWords string) listScreen {
	title := "Your keys"
	if org != "" {
		title = "The organization " + org + "'s keys"
	}
	s := listScreen{Title: title, Detail: listCount(len(keys), "key", "keys"), Cols: keyCols, Rows: keyRows(keys)}
	if org != "" {
		s.Lead = []string{"These are the organization's own keys, the ones your context uses. Yours: ks context use personal."}
		if len(keys) == 0 {
			s.Empty = "The organization has no keys yet. An owner or admin adds one."
			s.Next = []string{"ks key add --provider anthropic < key.txt"}
		}
		return s
	}
	if len(keys) == 0 {
		s.Empty = "You have no provider keys yet. Add one, and your agents call with it."
		s.Next = []string{"ks key add --provider anthropic < key.txt"}
		if offerPlan {
			s.Notes = append(s.Notes, "Or sign in to your Claude plan once, and your Claude Code agents use it: ks login claude")
		}
	}
	for _, m := range managed {
		s.Notes = append(s.Notes, m)
	}
	if len(keys) > 0 && offerPlan {
		s.Notes = append(s.Notes, "Your Claude plan can be a key too: sign in once with ks login claude.")
	}
	if planWords != "" {
		s.Notes = append(s.Notes, planWords)
	}
	return s
}

func hostedKeyList(cr hostedCreds, inv *Invocation) {
	org := keyContext(cr)
	keys, err := fetchKeysIn(cr, org)
	if err != nil {
		die(err)
	}
	facts := map[string]any{"keys": keys, "count": len(keys)}
	if org != "" {
		facts["organization"] = org
		emit(facts, func() {
			o, _ := cmdUI()
			o.List(keyListScreen(org, keys, nil, false, ""))
		})
		return
	}
	// KeepState's key beside your own, only where the service lists it
	var managed []string
	if _, listed := managedListed(cr); listed {
		if doc, err := fetchModelKeys(cr); err == nil {
			facts["managed"], facts["defaults"], facts["defaults_revision"] = doc.Managed, doc.Defaults, doc.Revision
			managed = managedKeyRows(doc, currentContext(cr))
		}
	}
	offerPlan := planKeyOf(keys) == nil && claudePlanListed(cr)
	emit(facts, func() {
		words := ""
		if p := planKeyOf(keys); p != nil {
			words = planStateWords(*p, time.Now())
		}
		o, _ := cmdUI()
		o.List(keyListScreen("", keys, managed, offerPlan, words))
	})
}

func hostedKeyShow(cr hostedCreds, inv *Invocation) {
	k, err := resolveKeyIn(cr, keyContext(cr), inv.Arg(0))
	if err != nil {
		die(err)
	}
	emit(k, func() {
		outln(keyLine(k))
		outf("  created %s · updated %s · revision %d\n", k.CreatedAt, k.UpdatedAt, k.Revision)
	})
}

// noEcho turns terminal echo off for the duration of a secret read and
// returns a restore func plus whether it actually took effect.
//
// `stty` reads the terminal from ITS OWN standard input, so the child is
// given os.Stdin explicitly. Omitting that is not a detail: a stty child
// with no Stdin gets /dev/null, `stty -g` fails on it, and the suppression
// silently does nothing while appearing to succeed.
//
// Echo only -- not raw mode. The line discipline stays canonical so paste,
// backspace and Ctrl-C keep working while the key is being entered.
//
// A no-op when stdin is not a terminal, so the piped path every gate drives
// is unchanged.
func noEcho() (func(), bool) {
	saved, err := sttyOut("-g")
	if err != nil || saved == "" {
		return func() {}, false
	}
	if err := sttyRun("-echo"); err != nil {
		return func() {}, false
	}
	var once sync.Once
	restore := func() { once.Do(func() { _ = sttyRun(saved) }) }

	// A terminal left with echo off is a worse bug than the one this fixes,
	// and fail() ends in os.Exit, which runs no defers. Restore on the
	// signals that would otherwise kill us first, then re-raise so the exit
	// status is still the signal's.
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGHUP)
	go func() {
		s, ok := <-ch
		if !ok {
			return
		}
		restore()
		signal.Stop(ch)
		signal.Reset(s)
		if p, err := os.FindProcess(os.Getpid()); err == nil {
			_ = p.Signal(s)
		}
	}()
	return func() { signal.Stop(ch); restore() }, true
}

// readSecretInput reads one secret, whole, from a terminal with echo off or
// from standard input, and returns it trimmed. Nothing about it is echoed,
// logged or kept; it is never an argument. what is the word in the prompt
// ("key"), next the command line a refusal points to.
func readSecretInput(what, next string) (string, error) {
	tty := false
	if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 && !out.noInput {
		tty = true
	}
	restore := func() {}
	if tty {
		// Suppress FIRST, then say what is actually true. The prompt used
		// to promise "it is not echoed" while nothing suppressed anything,
		// so a pasted key stayed in the user's scrollback.
		var off bool
		restore, off = noEcho()
		defer restore()
		if off {
			fmt.Fprintln(os.Stderr, "paste the "+what+", then Enter and Ctrl-D (it is not echoed and not kept):")
		} else {
			fmt.Fprintln(os.Stderr, "paste the "+what+", then Enter and Ctrl-D (this terminal will SHOW it; it is not kept):")
		}
	}
	raw, err := io.ReadAll(io.LimitReader(bufio.NewReader(os.Stdin), 8192))
	// Before anything that can exit: fail() calls os.Exit and runs no defers.
	if tty {
		restore()
		fmt.Fprintln(os.Stderr)
	}
	if err != nil {
		return "", err
	}
	secret := strings.TrimSpace(string(raw))
	if len(secret) < 8 {
		return "", &cliError{Code: exitUsage, Kind: "usage", Message: "no " + what + " was read from standard input", NextAction: next}
	}
	return secret, nil
}

// hostedKeyAdd reads the secret from standard input, whole, and sends it
// once. Nothing about the secret is echoed, logged or kept.
func hostedKeyAdd(cr hostedCreds, inv *Invocation) {
	provider := inv.Str("provider")
	if provider == "" {
		fail(&cliError{Code: exitUsage, Kind: "usage", Message: "--provider is required (anthropic, openai or openrouter)", NextAction: "ks key add --provider anthropic < key.txt"})
	}
	if provider == claudePlanProvider || provider == claudePlanKeyArg {
		// a Claude plan token is made and read by ks login claude, which keeps
		// it off the screen and out of every log; it is not a pasted key
		fail(&cliError{Code: exitUsage, Kind: "usage", WorkStarted: workNo,
			Title:      "A Claude plan sign-in is made with ks login claude",
			Why:        []string{"That command runs Claude Code's sign-in for you and keeps the token off the screen.", "Nothing was stored."},
			Message:    "a Claude plan sign-in is made with ks login claude, not ks key add. Nothing was stored",
			NextAction: "ks login claude"})
	}
	secret, err := readSecretInput("key", "ks key add --provider "+provider+" < key.txt")
	if err != nil {
		die(err)
	}
	var env struct {
		Data customerKey `json:"data"`
	}
	body := map[string]any{"provider": provider, "secret": secret}
	if a := inv.Str("alias"); a != "" {
		body["alias"] = a
	}
	org := keyContext(cr)
	if err := hostedCall(cr, "POST", keyPath(org, "/api/v2/keys"), body, &env); err != nil {
		die(keyOrgErr(err, org))
	}
	k := env.Data
	emit(k, func() {
		if org != "" {
			outf("stored in the organization %s's own keys (your context), never yours: %s\n", org, keyLine(k))
			outln("the organization's sessions bind it: ks run --agent --key " + k.ID)
			return
		}
		outf("stored: %s\n", keyLine(k))
		outln("bind it to a session: ks session key set <session> --key " + k.ID)
	})
}

func hostedKeySetEnabled(enabled bool) func(cr hostedCreds, inv *Invocation) {
	return func(cr hostedCreds, inv *Invocation) {
		org := keyContext(cr)
		k, err := resolveKeyIn(cr, org, inv.Arg(0))
		if err != nil {
			die(err)
		}
		var env struct {
			Data customerKey `json:"data"`
		}
		if err := hostedMutate(cr, "PATCH", keyPath(org, "/api/v2/keys/"+k.ID), map[string]any{"enabled": enabled, "expected_revision": k.Revision}, &env); err != nil {
			die(keyOrgErr(err, org))
		}
		emit(env.Data, func() { outln(keyLine(env.Data)) })
	}
}

func hostedKeyDelete(cr hostedCreds, inv *Invocation) {
	org := keyContext(cr)
	k, err := resolveKeyIn(cr, org, inv.Arg(0))
	if err != nil {
		die(err)
	}
	var plan struct {
		Data struct {
			ID   string         `json:"id"`
			Plan map[string]any `json:"plan"`
		} `json:"data"`
	}
	if err := hostedCall(cr, "POST", keyPath(org, "/api/v2/keys/"+k.ID+"/deletion-plan"), map[string]any{}, &plan); err != nil {
		die(keyOrgErr(err, org))
	}
	bound := 0
	if b, ok := plan.Data.Plan["bindings"].(map[string]any); ok {
		if ss, ok := b["sessions"].([]any); ok {
			bound = len(ss)
		}
	}
	if !out.yes {
		progress("plan %s: delete %s (%s …%s); %d session binding(s) would be dropped; confirm with --yes", plan.Data.ID, k.ID, k.Provider, k.Last4, bound)
		emit(map[string]any{"plan_id": plan.Data.ID, "key": k, "bindings_dropped": bound, "confirmed": false}, func() {
			outln("nothing deleted; run again with --yes to execute this plan")
		})
		return
	}
	var res map[string]any
	if err := hostedMutate(cr, "DELETE", keyPath(org, "/api/v2/keys/"+k.ID+"?plan_id="+plan.Data.ID), nil, &res); err != nil {
		die(keyOrgErr(err, org))
	}
	emit(res, func() {
		outf("deleted %s (%s …%s); %v binding(s) dropped\n", k.ID, k.Provider, k.Last4, figure(res["bindings_dropped"]))
	})
}

// hostedPreflight is the run-readiness check: the service's facts and
// the local upload preview, no request that starts anything.
func hostedPreflight(cr hostedCreds, inv *Invocation) {
	body := map[string]any{}
	if p := inv.Str("provider"); p != "" {
		body["provider"] = p
	}
	if m := inv.Str("mode"); m != "" {
		body["mode"] = m
	}
	// the key the run would use: KeepState's key or your own; absent, the
	// service judges by your account's default
	switch inv.Str("key") {
	case keepstateKeyArg:
		body["managed"] = []string{firstNonEmptyStr(inv.Str("provider"), runnerProvider)}
	case ownKeyArg:
		body["managed"] = []string{}
	}
	// KS-029: what only this client can measure is measured here and sent;
	// a quantity not sent is reported NOT CHECKED by the service, never passed
	local := map[string]any{}
	var localChecks []preflightCheck
	if root, err := os.Getwd(); err == nil {
		if _, sel, err := scanSelected(root, nil, readSelectionOverrides(root)); err == nil {
			local = map[string]any{"files": sel.Files, "bytes": int64(sel.Bytes), "excluded": len(sel.Excluded), "selection_digest": sel.Digest}
			body["workspace_bytes"], body["workspace_files"] = int64(sel.Bytes), int64(sel.Files)
		} else {
			local = map[string]any{"error": err.Error()}
			localChecks = append(localChecks, preflightCheck{Check: "workspace", Status: "unavailable", Category: "setup",
				Detail: "the workspace could not be read here, so its size was not sent: " + sanitize(err.Error())})
		}
	}
	check, ladder := draftFacts()
	if c := inv.Str("check"); c != "" {
		check = c
	}
	if l := csvList(inv.Str("ladder")); len(l) > 0 {
		ladder = l
	}
	if check != "" {
		body["check_command"] = check
	}
	if len(ladder) > 0 {
		body["ladder"] = ladder
	}
	var env struct {
		Data map[string]any `json:"data"`
	}
	if err := hostedCall(cr, "POST", "/api/v2/preflight", body, &env); err != nil {
		var te transportErr
		if errors.As(err, &te) {
			// the one category only the client can report
			fail(&cliError{Code: exitTemporary, Kind: "network", Message: "preflight could not reach the control plane (category: network): " + sanitize(te.err.Error()) + "; readiness is not known and nothing was reserved"})
		}
		die(err)
	}
	d := env.Data
	checks := append(preflightChecks(d), localChecks...)
	// a service that predates KS-029 does not check the size it was sent;
	// then it is checked here, against the limit it states
	servedWorkspace := false
	for _, c := range checks {
		if c.Check == "workspace" {
			servedWorkspace = true
		}
	}
	if !servedWorkspace {
		if b, ok := local["bytes"].(int64); ok {
			limit := int64(0)
			if l, ok := d["limits"].(map[string]any); ok {
				if n, ok := l["workspace_bytes"].(float64); ok {
					limit = int64(n)
				}
			}
			switch {
			case limit <= 0:
				checks = append(checks, preflightCheck{Check: "workspace", Status: "unavailable", Category: "service", Detail: "the service did not state its workspace limit, so the size could not be checked"})
			case b > limit:
				checks = append(checks, preflightCheck{Check: "workspace", Status: "block", Category: "setup",
					Detail:     fmt.Sprintf("the workspace selection is %d bytes, over the %d-byte limit", b, limit),
					NextAction: "ks cruise preview (to see what is selected and exclude the largest files)"})
			default:
				checks = append(checks, preflightCheck{Check: "workspace", Status: "pass", Detail: fmt.Sprintf("%v files, %d bytes, within the limit", local["files"], b)})
			}
		}
	}
	notChecked := []string{}
	if nc, ok := d["not_checked"].([]any); ok {
		for _, x := range nc {
			notChecked = append(notChecked, sanitize(fmt.Sprint(x)))
		}
	}
	reservation := strOr(d["reservation"])
	if reservation == "" {
		reservation = "a preflight is an observation: it reserves nothing, and credit, keys and capacity can change before you start"
	}
	blocked, unknown := 0, 0
	for _, c := range checks {
		switch c.Status {
		case "block":
			blocked++
		case "unavailable":
			unknown++
		}
	}
	ready := blocked == 0 && unknown == 0
	if r, ok := d["ready"].(bool); ok && !r {
		ready = false
	}
	emit(map[string]any{"service": d, "workspace": local, "sent": body, "checks": checks, "not_checked": notChecked, "reservation": reservation, "ready": ready}, func() {
		outf("account %v (%v) · credit %s · registry %v\n", d["account_id"], d["cohort_state"], microdollars(d["credit_microusd"]), d["registry_version"])
		for _, c := range checks {
			line := fmt.Sprintf("%-12s %-11s %s", c.Check, strings.ToUpper(c.Status), sanitize(c.Detail))
			if c.Category != "" && c.Status != "pass" {
				line += " [" + c.Category + "]"
			}
			if c.NextAction != "" && c.Status != "pass" {
				line += " → " + sanitize(c.NextAction)
			}
			outln(line)
			if c.Check == "managed" && c.Status != "pass" {
				outln(padTo("", 24) + " (the check of a run on KeepState's key; ks preflight --key own checks a run on your own key)")
			}
		}
		if len(notChecked) > 0 {
			outln("not checked: " + strings.Join(notChecked, "; "))
		}
		switch {
		case ready:
			outln("ready")
		case blocked > 0:
			outln("not ready; clear the blockers above")
		default:
			outln("not ready; a check could not be made, so readiness is not known")
		}
		outln(sanitize(reservation) + " (a passing preflight reserves nothing)")
	})
	switch {
	case blocked > 0:
		os.Exit(exitConflict)
	case !ready:
		os.Exit(exitTemporary)
	}
}

// draftFacts reads what a Cruise job would run from the local draft, if
// there is one: its acceptance check and the model families on its ladder.
func draftFacts() (check string, ladder []string) {
	m, err := readDraft()
	if err != nil {
		return "", nil
	}
	if v, ok := m["verifier"].(map[string]any); ok {
		check, _ = v["command"].(string)
	}
	seen := map[string]bool{}
	if l, ok := m["ladder"].([]any); ok {
		for _, r := range l {
			if rr, ok := r.(map[string]any); ok {
				if f, _ := rr["family"].(string); f != "" && !seen[f] {
					seen[f] = true
					ladder = append(ladder, f)
				}
			}
		}
	}
	return check, ladder
}

type preflightCheck struct {
	Check      string `json:"check"`
	Status     string `json:"status"`
	Detail     string `json:"detail"`
	NextAction string `json:"next_action,omitempty"`
	Category   string `json:"category,omitempty"`
}

// preflightChecks reads the service's per-check answers; a control plane that
// predates them sends blockers only, and each is shown as a block.
func preflightChecks(d map[string]any) []preflightCheck {
	var out []preflightCheck
	if items, ok := d["checks"].([]any); ok {
		for _, it := range items {
			if c, ok := it.(map[string]any); ok {
				out = append(out, preflightCheck{Check: fmt.Sprint(c["check"]), Status: fmt.Sprint(c["status"]),
					Detail: fmt.Sprint(c["detail"]), NextAction: strOr(c["next_action"]), Category: strOr(c["category"])})
			}
		}
		return out
	}
	if b, ok := d["blockers"].([]any); ok {
		for _, x := range b {
			out = append(out, preflightCheck{Check: "service", Status: "block", Detail: fmt.Sprint(x)})
		}
	}
	return out
}

func strOr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// microdollars renders a possibly-absent microdollar amount as dollars:
// -31673162 is -$31.673162, a missing value is "unavailable". The service
// reports credit in microdollars; printing that integer beside the
// currency code read a -$31.67 balance as "-31,673,162 USD".
func microdollars(v any) string {
	switch n := v.(type) {
	case nil:
		return "unavailable"
	case float64:
		return dollars(int64(n))
	case int64:
		return dollars(n)
	case int:
		return dollars(int64(n))
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return dollars(i)
		}
	}
	return "unavailable"
}
