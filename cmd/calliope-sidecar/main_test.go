package main

import (
	"os"
	"testing"
)

func TestMainExitsWithTheStatusOfARunThatCannotStart(t *testing.T) {
	saved := os.Args
	defer func() { os.Args = saved }()
	os.Args = []string{"calliope-sidecar"}
	code := -1
	restore := exit
	exit = func(c int) { code = c }
	defer func() { exit = restore }()
	main()
	if code != 1 {
		t.Fatalf("exit = %d, want 1 for a run with no --root", code)
	}
}
