package commands

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/taufinity/cli/internal/auth"
	"github.com/taufinity/cli/internal/testhome"
)

// revokeServer answers DELETE /api/auth/cli-elevate/{id} with status, and
// records the path and bearer it saw.
func revokeServer(t *testing.T, status int) (*httptest.Server, *string, *string) {
	t.Helper()
	var path, bearer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Errorf("method %s, want DELETE", r.Method)
		}
		path, bearer = r.URL.Path, r.Header.Get("Authorization")
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, &path, &bearer
}

func TestRevokeElevation_CurrentHost(t *testing.T) {
	testhome.Set(t, t.TempDir())
	srv, path, bearer := revokeServer(t, http.StatusNoContent)
	withTestAPIURL(t, srv)
	if err := auth.SaveElevationToken("elev-now", 42, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := runAuthRevokeElevation(nil, nil); err != nil {
		t.Fatal(err)
	}
	if *path != "/api/auth/cli-elevate/42" || *bearer != "Bearer elev-now" {
		t.Fatalf("server saw %s with %q", *path, *bearer)
	}
	if auth.LiveElevationToken() != "" {
		t.Fatal("local elevation kept after the server confirmed")
	}
}

// After upgrading, an elevation saved by an older CLI (no host recorded) is no
// longer used, but must still be revocable on the server that issued it.
func TestRevokeElevation_LegacyFile(t *testing.T) {
	home := t.TempDir()
	testhome.Set(t, home)
	legacy := auth.ElevationTokenPathFor("")
	write := func() {
		if err := os.MkdirAll(home+"/.config/taufinity", 0700); err != nil {
			t.Fatal(err)
		}
		body := `{"token":"elev-old","session_id":7,"expires_at":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`
		if err := os.WriteFile(legacy, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("revoked_and_removed", func(t *testing.T) {
		write()
		srv, path, bearer := revokeServer(t, http.StatusNoContent)
		withTestAPIURL(t, srv)
		if err := runAuthRevokeElevation(nil, nil); err != nil {
			t.Fatal(err)
		}
		if *path != "/api/auth/cli-elevate/7" || *bearer != "Bearer elev-old" {
			t.Fatalf("server saw %s with %q", *path, *bearer)
		}
		if _, err := os.Stat(legacy); !os.IsNotExist(err) {
			t.Fatal("legacy file kept after the server confirmed the revoke")
		}
	})

	t.Run("other_server_keeps_file", func(t *testing.T) {
		write()
		srv, _, _ := revokeServer(t, http.StatusUnauthorized)
		withTestAPIURL(t, srv)
		if err := runAuthRevokeElevation(nil, nil); err == nil {
			t.Fatal("expected an error when this server did not issue the elevation")
		}
		if _, err := os.Stat(legacy); err != nil {
			t.Fatal("legacy file removed although nothing was revoked")
		}
	})
}
