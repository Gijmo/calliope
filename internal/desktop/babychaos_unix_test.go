//go:build !windows

package desktop

import (
	"testing"
	"time"
)

func TestADeadChildAfterBootIsTheCrashOnlySignal(t *testing.T) {
	_, payload := payloadOf(t, "1")
	root := t.TempDir()
	died := make(chan string, 4)
	engine, err := fastBoot(&fakePool{}).Start(bg, payload, root, func(what string) { died <- what })
	if err != nil {
		t.Fatal(err)
	}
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
