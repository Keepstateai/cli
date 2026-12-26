// restore_save.go: going back to a saved point saves the current work first.
//
// The service saves a running machine's work as a new saved point before it
// replaces the machine; going back without saving is the person's own choice
// (--discard-unsaved), never made here. A service without this keeps no such
// choice: it saves nothing, its answer says nothing about it, and neither
// does this client.
package main

import (
	"bytes"
	"errors"
	"strings"
	"time"
)

const (
	discardFlag = "discard-unsaved"
	// restoreWait bounds the wait on a restore: a save of a large machine and
	// then its replacement take longer than other operations.
	restoreWait = 20 * time.Minute
)

// savedPointRef names the saved point the service took first.
type savedPointRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// serviceSavesFirst asks the service's own contract whether a restore takes
// unsaved_work. A contract that cannot be read reads as no: nothing is then
// claimed before the answer says it.
func serviceSavesFirst(cr hostedCreds) bool {
	resp, raw, err := doBounded(cr, "GET", "/api/v2/openapi.json", nil, nil)
	return err == nil && resp.StatusCode/100 == 2 && bytes.Contains(raw, []byte(`"unsaved_work"`))
}

// sendRestore sends a restore. retry is the command that was run, without
// --discard-unsaved, so a refusal can name the next step.
func sendRestore(cr hostedCreds, sessionID, sessShort, retry string, body map[string]any, discard bool, out any) error {
	if discard {
		body["unsaved_work"] = "discard"
	} else if serviceSavesFirst(cr) {
		progress("going back: KeepState saves the current work first and then replaces the machine; a large machine can take several minutes")
	}
	old := waitBound
	waitBound = restoreWait
	defer func() { waitBound = old }()
	err := hostedMutate(cr, "POST", "/api/v2/sessions/"+sessionID+"/restore", body, out)
	var he *hostedErr
	if errors.As(err, &he) {
		if ce := restoreRefusal(he, sessShort, retry, discard); ce != nil {
			return ce
		}
	}
	return err
}

// restoreRefusal words the refusals about the current work, each with its next
// step; nil for any other refusal.
func restoreRefusal(he *hostedErr, sessShort, retry string, discard bool) *cliError {
	without := retry + " --" + discardFlag + " goes back without saving: what was done since the last saved point is then gone"
	next := ""
	switch he.Type {
	case "ks_save_not_possible", "ks_point_not_protected":
		next = without
	case "ks_save_before_restore_failed":
		next = "run it again; or " + without
	case "ks_restore_save_in_progress":
		next = "ks session checkpoints " + sessShort + ", and run this again once the new saved point is listed; or " + without
	case "ks_restore_in_progress":
		next = "ks session show " + sessShort + " (one going back is already running)"
	case "ks_body_unknown_field":
		if !discard || !strings.Contains(he.Message, "unsaved_work") {
			return nil
		}
		return &cliError{Code: exitConflict, Kind: he.Type, HTTPStatus: he.Status, WorkStarted: workNo,
			Message:    "this service does not save before going back, so it takes no --" + discardFlag + "; nothing was changed",
			NextAction: retry + " (nothing is saved first: what was done since the last saved point is gone)"}
	default:
		return nil
	}
	ce := classify(he)
	// the service's words name its own field; this client names its flag below
	msg, _, _ := strings.Cut(he.Message, " Going back without saving is")
	ce.Message = sanitize(strings.TrimSuffix(msg, ".")) + " [" + he.Type + "]"
	ce.NextAction = next
	ce.WorkStarted = workNo // the service says nothing was replaced
	return ce
}

// discardArg keeps the person's own choice in a command printed to run again.
func discardArg(discard bool) string {
	if discard {
		return " --" + discardFlag
	}
	return ""
}

// unsavedWorkLines says what became of the work since the last saved point, as
// the service reports it; nothing when it reports nothing.
func unsavedWorkLines(res restoreAnswer, sessShort string) {
	switch res.UnsavedWork {
	case "saved":
		if p := res.SavedCheckpoint; p != nil {
			outf("  current work   saved first, as saved point %s %q\n", sanitize(p.ID), sanitize(p.Name))
			outf("                 to go forward to it: ks session restore %s --checkpoint %s --reason \"...\"\n", sessShort, sanitize(p.ID))
		} else {
			outf("  current work   saved first\n")
		}
	case "nothing_unsaved":
		outf("  current work   nothing to save: the machine was switched off, and its last save holds it\n")
	case "discarded":
		outf("  current work   not saved, as you chose: what was done since the last saved point is gone\n")
	case "":
	default:
		outf("  current work   %s\n", sanitize(res.UnsavedWork))
	}
}
