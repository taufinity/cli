package auth

import (
	"testing"
	"time"

	"github.com/taufinity/cli/internal/testhome"
)

func TestSafeForCredentials(t *testing.T) {
	for url, want := range map[string]bool{
		"https://studio.taufinity.io":         true,
		"https://staging-studio.taufinity.io": true,
		"http://localhost:8090":               true,
		"http://127.0.0.1:54321/mcp":          true,
		"http://[::1]:8080":                   true,
		"http://studio.taufinity.io":          false, // maps to the production credentials file
		"http://staging-studio.taufinity.io":  false,
		"http://10.0.0.5:8080":                false,
		"ftp://studio.taufinity.io":           false,
		"":                                    false,
	} {
		if got := SafeForCredentials(url); got != want {
			t.Errorf("SafeForCredentials(%q) = %v, want %v", url, got, want)
		}
	}
}

// --api-url http://studio.taufinity.io reads the production elevation (same
// host): it must not be handed out for a plain-http request.
func TestLiveElevationTokenRefusesPlainHTTP(t *testing.T) {
	testhome.Set(t, t.TempDir())
	t.Cleanup(func() { UseAPIURL("") })
	UseAPIURL("https://studio.taufinity.io")
	if err := SaveElevationToken("prod-elev", 1, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if LiveElevationToken() != "prod-elev" {
		t.Fatal("https: elevation expected")
	}
	UseAPIURL("http://studio.taufinity.io")
	if got := LiveElevationToken(); got != "" {
		t.Fatalf("plain http to production got the elevation: %q", got)
	}
}
