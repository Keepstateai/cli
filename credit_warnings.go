// The two amounts at which a person, or an organization, is told that credit
// runs low. The service sends and shows them; this only reads and sets them.
package main

import (
	"fmt"
	"net/url"
	"strings"
)

type customerCreditWarnings struct {
	LowMicroUSD  int64 `json:"low_microusd"`
	LastMicroUSD int64 `json:"last_microusd"`
	Chosen       bool  `json:"chosen"`
}

// warningsPlace is the route and whose amounts it holds: --organization, else the
// organization of the context, else the person's own.
func warningsPlace(cr hostedCreds, inv *Invocation) (path, whose string) {
	org := strings.TrimSpace(inv.Str("organization"))
	if org == "" {
		org = currentContext(cr)
	}
	if org == "" {
		return "/api/v2/credit-warnings", "your account"
	}
	return "/api/v2/orgs/" + url.PathEscape(org) + "/credit-warnings", "organization " + sanitize(org)
}

func warningsLine(w customerCreditWarnings, whose string) string {
	by := "the service's own amounts"
	if w.Chosen {
		by = "amounts that were chosen"
	}
	return fmt.Sprintf("%s is told when less than %s of credit is left, and again below %s (%s)", whose, dollars(w.LowMicroUSD), dollars(w.LastMicroUSD), by)
}

func hostedCreditWarnings(cr hostedCreds, inv *Invocation) {
	path, whose := warningsPlace(cr, inv)
	var env struct {
		Data customerCreditWarnings `json:"data"`
	}
	if err := hostedCall(cr, "GET", path, nil, &env); err != nil {
		die(orgErr(err, "nothing was read"))
	}
	emit(env.Data, func() { outln(warningsLine(env.Data, whose)) })
}

// warningAmount reads one amount in dollars and whole cents.
func warningAmount(inv *Invocation, flag string) int64 {
	s := strings.TrimSpace(inv.Str(flag))
	m, err := parseUSD(s)
	if err != nil || m <= 0 || m%10_000 != 0 {
		fail(&cliError{Code: exitUsage, Kind: "usage", Message: fmt.Sprintf("--%s is a dollar amount in whole cents, like 5 or 2.50 (%q is not); nothing was changed", flag, s), WorkStarted: workNo})
	}
	return m
}

func hostedCreditWarningsSet(cr hostedCreds, inv *Invocation) {
	if !inv.Set("first") || !inv.Set("again") {
		fail(&cliError{Code: exitUsage, Kind: "usage", Message: "give both amounts: --first DOLLARS and --again DOLLARS (the second below the first); nothing was changed", WorkStarted: workNo})
	}
	body := map[string]any{"low_microusd": warningAmount(inv, "first"), "last_microusd": warningAmount(inv, "again")}
	path, whose := warningsPlace(cr, inv)
	var env struct {
		Data customerCreditWarnings `json:"data"`
	}
	if err := hostedMutate(cr, "PUT", path, body, &env); err != nil {
		die(orgErr(err, "nothing was changed"))
	}
	emit(env.Data, func() { outln("Saved. " + warningsLine(env.Data, whose) + ".") })
}
