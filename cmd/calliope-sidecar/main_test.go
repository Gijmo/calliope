package main

import (
	"testing"
)

func TestMainExitsWithTheStatusOfARunThatCannotStart(t *testing.T) {
	t.Parallel()
	code, _ := runBin(t, buildBin(t), nil)
	if code != 1 {
		t.Fatalf("exit = %d, want 1 for a run with no --root", code)
	}
}
