//go:build !windows

package desktop

import (
	"testing"
	"time"

	"git.notusmi.com/rob/calliope/internal/asserts"
)

func TestADeadChildAfterBootIsTheCrashOnlySignal(t *testing.T) {
	t.Parallel()
	_, payload := payloadOf(t, "1")
	root := t.TempDir()
	died := make(chan string, 4)
	engine, err := fastBoot(&fakePool{}).Start(bg(), payload, root, func(what string) { died <- what })
	asserts.NoErr(t, err)
	defer engine.Stop()
	killEngineChild(t, root)
	select {
	case what := <-died:
		if what != "postgres" {
			t.Fatalf("died = %s", what)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a killed postgres was never reported")
	}
}
