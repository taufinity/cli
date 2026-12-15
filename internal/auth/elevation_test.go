package auth

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/taufinity/cli/internal/config"
	"github.com/taufinity/cli/internal/testhome"
)

func TestElevationTokenPathFor(t *testing.T) {
	testhome.Set(t, t.TempDir())
	for url, want := range map[string]string{
		"":                                    "elevation.token",
		"https://studio.taufinity.io":         "elevation.token",
		"https://staging-studio.taufinity.io": "elevation-staging-studio.taufinity.io.token",
		"http://localhost:8090":               "elevation-localhost_8090.token",
	} {
		if got := filepath.Base(ElevationTokenPathFor(url)); got != want {
			t.Errorf("ElevationTokenPathFor(%q) = %q, want %q", url, got, want)
		}
	}
}

// One file for every host meant a staging elevation replaced production's, and
// a sender of the stored token would hand a staging credential to production.
func TestElevationIsPerHost(t *testing.T) {
	testhome.Set(t, t.TempDir())
	t.Cleanup(func() { UseAPIURL("") })
	exp := time.Now().Add(time.Hour)

	UseAPIURL("https://staging-studio.taufinity.io")
	if err := SaveElevationToken("stg-elev", 1, exp); err != nil {
		t.Fatal(err)
	}
	if got := LiveElevationToken(); got != "stg-elev" {
		t.Fatalf("staging elevation = %q", got)
	}

	UseAPIURL("https://studio.taufinity.io")
	if got := LiveElevationToken(); got != "" {
		t.Fatalf("production sees staging's elevation: %q", got)
	}
	if err := SaveElevationToken("prod-elev", 2, exp); err != nil {
		t.Fatal(err)
	}
	if err := RemoveElevationToken(); err != nil {
		t.Fatal(err)
	}

	UseAPIURL("https://staging-studio.taufinity.io")
	if got := LiveElevationToken(); got != "stg-elev" {
		t.Fatalf("removing production's elevation touched staging's: %q", got)
	}
}

// A file whose recorded host is not the current one (copied, or written by a
// CLI from before the host was recorded) is no elevation.
func TestElevationFromAnotherHostIsIgnored(t *testing.T) {
	testhome.Set(t, t.TempDir())
	t.Cleanup(func() { UseAPIURL("") })
	if err := os.MkdirAll(config.Dir(), 0700); err != nil {
		t.Fatal(err)
	}
	exp := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	for name, body := range map[string]string{
		"legacy, no host":   `{"token":"old","session_id":1,"expires_at":"` + exp + `"}`,
		"other host's file": `{"token":"stg","session_id":1,"expires_at":"` + exp + `","host":"staging-studio.taufinity.io"}`,
	} {
		t.Run(name, func(t *testing.T) {
			UseAPIURL("https://studio.taufinity.io")
			if err := os.WriteFile(ElevationTokenPathFor(""), []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			tok, _, _, err := LoadElevationToken()
			if err != nil || tok != "" {
				t.Fatalf("got token %q err %v, want none", tok, err)
			}
		})
	}
}

func TestLiveElevationTokenKeepsExpiry(t *testing.T) {
	testhome.Set(t, t.TempDir())
	t.Cleanup(func() { UseAPIURL("") })
	UseAPIURL("https://staging-studio.taufinity.io")
	if err := SaveElevationToken("e", 1, time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := LiveElevationToken(); got != "" {
		t.Fatalf("expired elevation returned: %q", got)
	}
	if err := SaveElevationToken("e", 1, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := LiveElevationToken(); got != "e" {
		t.Fatalf("live elevation = %q", got)
	}
}
