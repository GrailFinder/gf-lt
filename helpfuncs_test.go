package main

import "testing"

func TestRollReqToRollResultRejectsInvalidMax(t *testing.T) {
	for _, in := range []string{"/roll 0", "/roll -1", "/roll", "/roll abc"} {
		if got := rollReqToRollResult(in); got != "" {
			t.Errorf("rollReqToRollResult(%q) = %q, want empty result", in, got)
		}
	}
}

func TestRollReqToRollResultOneSidedDie(t *testing.T) {
	if got, want := rollReqToRollResult("/roll 1"), "roll of 1; result is 1"; got != want {
		t.Errorf("rollReqToRollResult(/roll 1) = %q, want %q", got, want)
	}
}
