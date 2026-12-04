//go:build windows

package desktop

import "testing"

func killEngineChild(t *testing.T, _ string) {
	t.Skip("the engine stand-ins are shell scripts")
}
