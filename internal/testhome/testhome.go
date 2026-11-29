// Package testhome points every home and temp lookup the CLI uses at a test
// directory. On Unix os.UserHomeDir reads HOME; on Windows it reads
// USERPROFILE, and the desktop config reads APPDATA. A test that sets only HOME
// would touch the real home of the Windows runner.
package testhome

import (
	"path/filepath"
	"testing"
)

// Set points HOME, USERPROFILE, APPDATA and LOCALAPPDATA at dir (AppData
// folders below it) for the duration of the test.
func Set(t testing.TB, dir string) {
	t.Helper()
	for _, kv := range pairs(dir) {
		t.Setenv(kv[0], kv[1])
	}
}

// SetTemp points TMPDIR (Unix), TMP and TEMP (Windows) at dir.
func SetTemp(t testing.TB, dir string) {
	t.Helper()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
}

// Env returns the home entries for a child process's cmd.Env.
func Env(dir string) []string {
	var out []string
	for _, kv := range pairs(dir) {
		out = append(out, kv[0]+"="+kv[1])
	}
	return out
}

func pairs(dir string) [][2]string {
	return [][2]string{
		{"HOME", dir},
		{"USERPROFILE", dir},
		{"APPDATA", filepath.Join(dir, "AppData", "Roaming")},
		{"LOCALAPPDATA", filepath.Join(dir, "AppData", "Local")},
	}
}
