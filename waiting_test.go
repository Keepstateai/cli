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
	if !keptWaiting("x; 1 instruction that waited is held until a person says to run or drop them") {
		t.Error("the service's words for kept work are not recognised")
	}
	if keptWaiting("the session is running; what waited runs now") {
		t.Error("work that runs is said to be kept")
	}
}
