package commands

import "testing"

func TestTempEnvVar(t *testing.T) {
	t.Run("windows_says_tmp", func(t *testing.T) {
		if got := tempEnvVar("windows"); got != "TMP" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("unix_says_tmpdir", func(t *testing.T) {
		for _, goos := range []string{"linux", "darwin"} {
			if got := tempEnvVar(goos); got != "TMPDIR" {
				t.Fatalf("%s: got %q", goos, got)
			}
		}
	})
}
