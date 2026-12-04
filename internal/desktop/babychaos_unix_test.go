//go:build !windows

package desktop

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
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
	raw, err := os.ReadFile(filepath.Join(root, ".grace", "babychaos", "pgdata", "helper.pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	select {
	case what := <-died:
		if what != "postgres" {
			t.Fatalf("died = %s", what)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a killed postgres was never reported")
	}
}
