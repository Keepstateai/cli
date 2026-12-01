package main

// connectors.go: connecting a service once, from a terminal.
//
//	ks connector list                    the services you can connect, and which are
//	ks connector add <connector>         connect the service: store its key (read
//	                                     from a terminal with no echo, or standard
//	                                     input), or, for a service that is connected
//	                                     by signing in (Google), open the vendor's
//	                                     page and wait for the approval
//	ks connector remove <connector>      delete the stored key, or revoke the
//	                                     sign-in, once you name it
//	ks session connectors show [session] the services a session may use
//	ks session connectors set [session] --connectors LIST
//	                                     choose them, after the list is confirmed
//
// A key goes in once and is never read back: it is never an argument, never
// printed, and the answer to adding it is written here, never copied from the
// service's reply. A service connected by signing in has no key: the link the
// service gives is opened in a browser signed in to KeepState, the vendor's page
// asks for the approval, and this client waits and says how it ended (nothing
// is ever typed here). GitHub is connected by KeepState's own GitHub connection
// (read only), not by a key, so it has no key to add or remove. While the
// service has connectors switched off for the account its routes do not
// exist, and every verb says so in plain words and changes nothing.

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

type connectorRow struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Group     string `json:"group"`
	How       string `json:"how"`
	Connected bool   `json:"connected"`
	Words     string `json:"words"`
	// NeedsReconnect: the vendor stopped honouring a sign-in; connect it again
	NeedsReconnect bool `json:"needs_reconnect"`
}

func (c connectorRow) state() string {
	switch {
	case c.Connected:
		return "connected"
	case c.NeedsReconnect:
		return "needs reconnecting"
	}
	return "not connected"
}

// connectorsOffErr turns the service's answer for a route that does not
// exist (the switch is off for the account) into plain words, and passes
// every other refusal through unchanged.
func connectorsOffErr(err error, nothing string) error {
	var he *hostedErr
	if errors.As(err, &he) && he.Status == 404 && he.Type == "ks_not_found" && strings.Contains(strings.ToLower(he.Message), "no such route") {
		return &cliError{Code: exitFailed, Kind: "connectors_unavailable", WorkStarted: workNo,
			Message: "connectors are not available for your account yet; " + nothing}
	}
	return err
}

func fetchConnectors(cr hostedCreds, nothing string) ([]connectorRow, error) {
	var env struct {
		Data struct {
			Items []connectorRow `json:"items"`
		} `json:"data"`
	}
	if err := hostedCall(cr, "GET", "/api/v2/connectors", nil, &env); err != nil {
		return nil, connectorsOffErr(err, nothing)
	}
	return env.Data.Items, nil
}

// findConnector answers the one connector an argument names, by its id.
func findConnector(rows []connectorRow, arg string) (connectorRow, error) {
	want := strings.ToLower(strings.TrimSpace(arg))
	for _, c := range rows {
		if strings.ToLower(c.ID) == want {
			return c, nil
		}
	}
	return connectorRow{}, &cliError{Code: exitUsage, Kind: "not_found", WorkStarted: workNo,
		Message:    "no connector is named " + quoteWord(sanitize(arg)) + "; the ids are listed by ks connector list",
		NextAction: "ks connector list"}
}

func quoteWord(s string) string { return "\"" + s + "\"" }

func connectorListScreen(rows []connectorRow) listScreen {
	n := 0
	for _, c := range rows {
		if c.Connected {
			n++
		}
	}
	s := listScreen{Title: "Services you can connect",
		Detail: listCount(n, "service", "services") + " connected",
		Cols:   []Col{{Title: "Connector"}, {Title: "Name"}, {Title: "State"}, {Title: "How", Wrap: true}}}
	if len(rows) == 0 {
		s.Empty = "No service can be connected yet."
		return s
	}
	for _, c := range rows {
		s.Rows = append(s.Rows, []string{c.ID, sanitize(c.Name), c.state(), sanitize(c.Words)})
	}
	s.Next = []string{"ks connector add <connector>", "ks session connectors set --connectors <list>"}
	return s
}

func hostedConnectorList(cr hostedCreds, inv *Invocation) {
	rows, err := fetchConnectors(cr, "nothing was read")
	if err != nil {
		die(err)
	}
	connected := 0
	for _, c := range rows {
		if c.Connected {
			connected++
		}
	}
	emit(map[string]any{"connectors": rows, "count": len(rows), "connected": connected}, func() {
		o, _ := cmdUI()
		o.List(connectorListScreen(rows))
	})
}

// keyless is the refusal for a connector that has no key to add or remove.
func keyless(c connectorRow, nothing string) error {
	return &cliError{Code: exitUsage, Kind: "no_key", WorkStarted: workNo,
		Message: sanitize(c.Name) + " is connected through KeepState's own connection, read only, not with a key; " + nothing}
}

func hostedConnectorAdd(cr hostedCreds, inv *Invocation) {
	arg := strings.TrimSpace(inv.Arg(0))
	rows, err := fetchConnectors(cr, "nothing was stored")
	if err != nil {
		die(err)
	}
	c, err := findConnector(rows, arg)
	if err != nil {
		die(err)
	}
	if c.How == "oauth" {
		connectBySignIn(cr, c)
		return
	}
	if c.How != "key" {
		die(keyless(c, "nothing was stored"))
	}
	secret, err := readSecretInput("key for "+sanitize(c.Name), "ks connector add "+c.ID+" < key.txt")
	if err != nil {
		die(err)
	}
	var env struct {
		Data connectorRow `json:"data"`
	}
	if err := hostedMutate(cr, "PUT", "/api/v2/connectors/"+url.PathEscape(c.ID)+"/key", map[string]any{"key": secret}, &env); err != nil {
		die(connectorsOffErr(err, "nothing was stored"))
	}
	// the answer is this client's own words: nothing of the service's reply
	// is printed, so a key can never come back on the screen
	row := connectorRow{ID: c.ID, Name: c.Name, Group: c.Group, How: c.How, Connected: env.Data.Connected}
	emit(map[string]any{"connector": row.ID, "name": row.Name, "connected": row.Connected, "stored": true}, func() {
		outf("stored the key for %s; it is kept sealed and is never shown again\n", sanitize(c.Name))
		outln("give it to a session: ks session connectors set --connectors " + c.ID)
	})
}

// connectBySignIn connects a service whose sign-in is at the vendor: the
// service gives a link, it is shown and opened, and the approval is awaited.
func connectBySignIn(cr hostedCreds, c connectorRow) {
	var env struct {
		Data struct {
			Attempt   string `json:"attempt"`
			URL       string `json:"url"`
			ExpiresAt string `json:"expires_at"`
			Note      string `json:"note"`
		} `json:"data"`
	}
	if err := hostedCall(cr, "POST", "/api/v2/connectors/"+url.PathEscape(c.ID)+"/connect", map[string]any{}, &env); err != nil {
		die(connectorsOffErr(err, "nothing was connected"))
	}
	st := env.Data
	if st.Attempt == "" || !approvalLinkOK(st.URL, cr, "accounts.google.com") {
		fail(&cliError{Code: exitFailed, Kind: "connect_link_missing", Message: "the service named no https link on the vendor's own page to approve the connection at; nothing was connected"})
	}
	// the link and the note on stderr, so --json stdout is the outcome alone
	fmt.Fprintf(os.Stderr, "Open this link to connect %s:\n  %s\n", sanitize(c.Name), sanitize(st.URL))
	if st.Note != "" {
		fmt.Fprintln(os.Stderr, sanitize(st.Note))
	}
	if !out.noInput && openBrowser(st.URL) {
		fmt.Fprintln(os.Stderr, "Opened it in your browser.")
	}
	deadline := time.Now().Add(10 * time.Minute)
	if t, err := time.Parse(time.RFC3339, st.ExpiresAt); err == nil {
		deadline = t
	}
	fmt.Fprintln(os.Stderr, "Waiting for the approval...")
	pollPath := "/api/v2/connector-starts/" + url.PathEscape(st.Attempt)
	again := "ks connector add " + c.ID
	for {
		var p struct {
			Data struct {
				State   string `json:"state"`
				Message string `json:"message"`
			} `json:"data"`
		}
		err := hostedCall(cr, "GET", pollPath, nil, &p)
		if err == nil {
			switch r := p.Data; r.State {
			case "connected":
				emit(map[string]any{"connector": c.ID, "name": c.Name, "connected": true, "signed_in": true}, func() {
					outf("connected %s\n", sanitize(c.Name))
					outln("give it to a session: ks session connectors set --connectors " + c.ID)
				})
				return
			case "refused", "expired":
				msg := "the connection was " + r.State
				if r.Message != "" {
					msg += ": " + sanitize(r.Message)
				}
				fail(&cliError{Code: exitFailed, Kind: "connect_" + r.State, Message: msg + "; nothing was connected", NextAction: again})
			}
		} else {
			var he *hostedErr
			if errors.As(err, &he) && he.Status/100 == 4 && he.Status != 429 {
				die(connectorsOffErr(err, "nothing was connected"))
			}
			// anything else is transient; the deadline bounds the wait
		}
		if time.Now().After(deadline) {
			fail(&cliError{Code: exitFailed, Kind: "connect_expired", Message: "the link expired before the connection was approved; nothing was connected", NextAction: again})
		}
		time.Sleep(waitPoll())
	}
}

func hostedConnectorRemove(cr hostedCreds, inv *Invocation) {
	arg := strings.TrimSpace(inv.Arg(0))
	rows, err := fetchConnectors(cr, "nothing was removed")
	if err != nil {
		die(err)
	}
	c, err := findConnector(rows, arg)
	if err != nil {
		die(err)
	}
	signIn := c.How == "oauth"
	if c.How != "key" && !signIn {
		die(keyless(c, "there is no key to remove; nothing was removed"))
	}
	if !c.Connected && !(signIn && c.NeedsReconnect) {
		note := "no key was stored"
		if signIn {
			note = "it is not connected"
		}
		emit(map[string]any{"connector": c.ID, "name": c.Name, "removed": false, "note": note}, func() {
			if signIn {
				outf("%s is not connected; nothing changed\n", sanitize(c.Name))
				return
			}
			outf("no key is stored for %s; nothing changed\n", sanitize(c.Name))
		})
		return
	}
	if !out.json {
		if signIn {
			progress("remove the connection to %s (%s):", sanitize(c.Name), c.ID)
			progress("  KeepState revokes the sign-in at the vendor and deletes what it holds; sessions that carry %s can no longer use it until you connect again", sanitize(c.Name))
		} else {
			progress("remove the key for %s (%s):", sanitize(c.Name), c.ID)
			progress("  KeepState deletes the sealed key; sessions that carry %s can no longer use it until you add a key again", sanitize(c.Name))
		}
	}
	what := "removing the key for"
	if signIn {
		what = "removing the connection to"
	}
	confirmByID(c.ID, inv.Str("confirm"), what, "nothing was removed")
	var env struct {
		Data connectorRow `json:"data"`
	}
	if err := hostedMutate(cr, "DELETE", "/api/v2/connectors/"+url.PathEscape(c.ID)+"/key", nil, &env); err != nil {
		die(connectorsOffErr(err, "nothing was removed"))
	}
	emit(map[string]any{"connector": c.ID, "name": c.Name, "removed": true, "connected": env.Data.Connected}, func() {
		if signIn {
			// the service says whether the vendor revoked the sign-in; these words hold no secret
			outf("removed the connection to %s\n", sanitize(c.Name))
			outln(sanitize(env.Data.Words))
			return
		}
		outf("removed the key for %s\n", sanitize(c.Name))
		outln("the key at the service itself is not touched: revoke it there too if it should stop working")
	})
}

// ---- a session's connectors ---------------------------------------------------------------

type sessionConnectorsDoc struct {
	SessionID  string         `json:"session_id"`
	Connectors []connectorRow `json:"connectors"`
}

func fetchSessionConnectors(cr hostedCreds, record, nothing string) (sessionConnectorsDoc, error) {
	var env struct {
		Data sessionConnectorsDoc `json:"data"`
	}
	if err := hostedCall(cr, "GET", "/api/v2/sessions/"+url.PathEscape(record)+"/connectors", nil, &env); err != nil {
		return sessionConnectorsDoc{}, connectorsOffErr(err, nothing)
	}
	return env.Data, nil
}

func connectorIDs(rows []connectorRow) []string {
	ids := []string{}
	for _, c := range rows {
		ids = append(ids, c.ID)
	}
	return ids
}

func connectorNames(rows []connectorRow) string {
	var n []string
	for _, c := range rows {
		n = append(n, sanitize(c.Name))
	}
	return strings.Join(n, ", ")
}

func hostedSessionConnectorsShow(cr hostedCreds, inv *Invocation) {
	sess, how, explicit := targetSession(cr, strings.TrimSpace(inv.Arg(0)))
	if !explicit {
		showTarget(sess, how)
	}
	if sess.RecordID == "" {
		fail(&cliError{Code: exitFailed, Kind: "no_record", WorkStarted: workNo,
			Message:    "session " + sess.ShortID + " has no workspace record, so it carries no connectors; nothing was read",
			NextAction: "ks run --agent"})
	}
	doc, err := fetchSessionConnectors(cr, sess.RecordID, "nothing was read")
	if err != nil {
		die(err)
	}
	emit(map[string]any{"session": sess.ID, "record": sess.RecordID, "connectors": doc.Connectors, "count": len(doc.Connectors)}, func() {
		o, _ := cmdUI()
		s := listScreen{Title: "Services session " + sess.ShortID + " may use", Detail: listCount(len(doc.Connectors), "service", "services"),
			Cols: []Col{{Title: "Connector"}, {Title: "Name"}, {Title: "State"}}}
		for _, c := range doc.Connectors {
			s.Rows = append(s.Rows, []string{c.ID, sanitize(c.Name), c.state()})
		}
		if len(doc.Connectors) == 0 {
			s.Empty = "This session may use no connected service."
		}
		s.Next = []string{"ks session connectors set " + sess.ShortID + " --connectors <list>"}
		o.List(s)
	})
}

func hostedSessionConnectorsSet(cr hostedCreds, inv *Invocation) {
	if !inv.Set("connectors") {
		fail(&cliError{Code: exitUsage, Kind: "usage", WorkStarted: workNo,
			Message:    "--connectors is required: the ids to give the session, separated by commas, or none to give it no service; nothing changed",
			NextAction: "ks session connectors set --connectors <list>"})
	}
	var want []string
	for _, id := range csvList(inv.Str("connectors")) {
		if strings.EqualFold(id, "none") {
			continue
		}
		want = append(want, strings.ToLower(id))
	}
	sess, how, explicit := targetSession(cr, strings.TrimSpace(inv.Arg(0)))
	if !explicit {
		showTarget(sess, how)
	}
	if sess.RecordID == "" {
		fail(&cliError{Code: exitFailed, Kind: "no_record", WorkStarted: workNo,
			Message:    "session " + sess.ShortID + " has no workspace record, so it carries no connectors; nothing changed",
			NextAction: "ks run --agent"})
	}
	rows, err := fetchConnectors(cr, "nothing changed")
	if err != nil {
		die(err)
	}
	var chosen []connectorRow
	seen := map[string]bool{}
	for _, id := range want {
		c, err := findConnector(rows, id)
		if err != nil {
			die(err)
		}
		if !seen[c.ID] {
			seen[c.ID] = true
			chosen = append(chosen, c)
		}
	}
	// the list this applies, said before anything is asked
	_, ue := cmdUI()
	q := "Give session " + sess.ShortID + " no connected service?"
	if len(chosen) > 0 {
		q = "Give session " + sess.ShortID + " these services: " + connectorNames(chosen) + "?"
	}
	var idle []string
	for _, c := range chosen {
		if !c.Connected {
			idle = append(idle, sanitize(c.Name))
		}
	}
	if len(idle) > 0 {
		progress("not connected yet, so the session cannot use %s until you add a key: ks connector add <connector>", strings.Join(idle, ", "))
	}
	ok, cerr := ue.Confirm(q, false, "--yes", "Nothing changed.")
	if cerr != nil {
		fail(cerr)
	}
	if !ok {
		return
	}
	var env struct {
		Data sessionConnectorsDoc `json:"data"`
	}
	if err := hostedMutate(cr, "PUT", "/api/v2/sessions/"+url.PathEscape(sess.RecordID)+"/connectors", map[string]any{"connectors": connectorIDs(chosen)}, &env); err != nil {
		die(connectorsOffErr(err, "nothing changed"))
	}
	emit(map[string]any{"session": sess.ID, "record": sess.RecordID, "connectors": env.Data.Connectors, "count": len(env.Data.Connectors)}, func() {
		if len(env.Data.Connectors) == 0 {
			outf("session %s now has no connected service\n", sess.ShortID)
			return
		}
		outf("session %s now may use: %s\n", sess.ShortID, connectorNames(env.Data.Connectors))
	})
}

// approvalLinkOK says whether a link the service gave is safe to print as one
// to open and to open: https, no user name or password, no port, no fragment,
// and a host that is exactly one the caller names (a provider's own page) or
// the service's own host. A link that fails is never shown as one to open.
func approvalLinkOK(raw string, cr hostedCreds, vendors ...string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" || strings.ContainsAny(raw, " \\\t\r\n") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if u.Port() != "" || host == "" {
		return false
	}
	for _, v := range vendors {
		if host == strings.ToLower(v) {
			return true
		}
	}
	if own, err := url.Parse(cr.CTL); err == nil && own.Hostname() != "" && host == strings.ToLower(own.Hostname()) {
		return true
	}
	return false
}
