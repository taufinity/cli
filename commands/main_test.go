package commands

import (
	"os"
	"strings"
	"testing"

	"github.com/taufinity/cli/internal/testhome"
)

// TestMain points the home directory at a throwaway directory for the whole
// package, so no test can write into the developer's real ~/.config/taufinity.
// The bridge, for one, records a tool catalog there whenever a test forwards
// tools/list. Tests that need their own home set it with testhome.Set.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "taufinity-commands-test-home-")
	if err != nil {
		panic(err)
	}
	for _, kv := range testhome.Env(home) {
		k, v, _ := strings.Cut(kv, "=")
		os.Setenv(k, v)
	}
	code := m.Run()
	stopSharedBrowser()
	os.RemoveAll(home)
	os.Exit(code)
}
