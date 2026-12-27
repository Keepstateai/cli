package main

import "testing"

// A resume sends a word about waiting work only when the person gave one, and
// the client lists it only when the service said it kept something.
func TestAResumeSaysRunOrDropOnlyWhenAsked(t *testing.T) {
	for flag, want := range map[string]string{"": "", "run-waiting": "run", "drop-waiting": "drop"} {
		inv := &Invocation{set: map[string]bool{}}
		if flag != "" {
			inv.set[flag] = true
		}
		got, _ := waitingSay(inv)["waiting"].(string)
		if got != want {
			t.Errorf("with %q the resume says %q, want %q", flag, got, want)
		}
	}
	for _, field := range []string{"still_held", "cut_off_held"} {
		if !keptWaiting(map[string]any{field: []any{"task_1"}}) {
			t.Errorf("%s in the answer is not read as kept work", field)
		}
	}
	if keptWaiting(map[string]any{"note": "1 instruction that waited is held until a person says to run or drop them"}) {
		t.Error("the note's words are read; only the fields may be")
	}
}
