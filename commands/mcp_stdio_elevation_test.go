package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/taufinity/cli/internal/auth"
	"github.com/taufinity/cli/internal/testhome"
)

// The bug: `taufinity auth elevate --env staging` stored an elevation token,
// but `taufinity mcp stdio --env staging` only ever sent the login's access
// token, so Studio saw an unelevated session (is_admin_elevated false, the
// system-admin tools hidden, admin routes refused).
func TestStdioBridge_SendsLiveElevation(t *testing.T) {
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, r.Header.Get(elevationHeader))
		mu.Unlock()
		var f struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal(body, &f)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"ok":true}}`, f.ID)
	}))
	defer srv.Close()

	var emu sync.Mutex
	elevation := ""
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	in, out, stderr, done := runBridgeAsyncWithConfig(t, ctx, StdioBridgeConfig{
		UpstreamURL: srv.URL + "/mcp",
		Token:       "login-token",
		Elevation: func() string {
			emu.Lock()
			defer emu.Unlock()
			return elevation
		},
	})
	defer func() { _ = in.Close(); <-done }()

	send := func(id int) string {
		t.Helper()
		if _, err := in.Write([]byte(`{"jsonrpc":"2.0","id":` + itoa(id) + `,"method":"tools/list"}` + "\n")); err != nil {
			t.Fatal(err)
		}
		_ = readNextFrame(t, out, 5*time.Second)
		mu.Lock()
		defer mu.Unlock()
		return got[len(got)-1]
	}
	set := func(v string) { emu.Lock(); elevation = v; emu.Unlock() }

	if h := send(1); h != "" {
		t.Fatalf("no elevation yet, header = %q", h)
	}
	// Elevating while the bridge runs takes effect on the next request.
	set("elev-token")
	if h := send(2); h != "elev-token" {
		t.Fatalf("after elevating, header = %q, want the elevation token", h)
	}
	// Expired or revoked (the source answers ""): the header goes away again.
	set("")
	if h := send(3); h != "" {
		t.Fatalf("after expiry, header = %q, want none", h)
	}
	_ = stderr
}

// End to end through the real binary: what `auth elevate --env <host>` stored
// for this host reaches /mcp; an expired one, or one stored for another host,
// does not.
func TestCLIBinary_MCPStdioCarriesElevation(t *testing.T) {
	binary := buildTestBinary(t)

	cases := []struct {
		name    string
		host    func(upstream string) string // host the token is stored for
		expires time.Duration
		want    bool
	}{
		{"live elevation for this host", func(u string) string { return u }, time.Hour, true},
		{"expired elevation", func(u string) string { return u }, -time.Minute, false},
		{"elevation for another host", func(string) string { return "https://staging-studio.taufinity.io" }, time.Hour, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var seen []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				mu.Lock()
				seen = append(seen, r.Header.Get(elevationHeader))
				mu.Unlock()
				var f struct {
					ID json.RawMessage `json:"id"`
				}
				_ = json.Unmarshal(body, &f)
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"ok":true}}`, f.ID)
			}))
			defer srv.Close()

			home := writeE2EHome(t, srv.URL)
			storeElevation(t, home, tc.host(srv.URL), "elev-e2e", time.Now().Add(tc.expires))

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			frame := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}` + "\n"
			cmd := exec.CommandContext(ctx, binary, "mcp", "stdio")
			// No detached repair-prompt child: it writes into home after the
			// bridge exits and races the temp dir clean-up.
			cmd.Env = append(append(filteredEnv(), testhome.Env(home)...), "TAUFINITY_NO_REPAIR_PROMPT=1")
			cmd.Stdin = bytes.NewReader([]byte(frame))
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			runBinary(t, cmd)

			mu.Lock()
			defer mu.Unlock()
			if len(seen) == 0 {
				t.Fatalf("upstream never called; stderr: %s", stderr.String())
			}
			for _, h := range seen {
				if tc.want && h != "elev-e2e" {
					t.Fatalf("header = %q, want the stored elevation", h)
				}
				if !tc.want && h != "" {
					t.Fatalf("header = %q, want none", h)
				}
			}
		})
	}
}

// storeElevation writes the elevation file the way `auth elevate` does for
// apiURL, inside home.
func storeElevation(t *testing.T, home, apiURL, token string, expiresAt time.Time) {
	t.Helper()
	testhome.Set(t, home)
	auth.UseAPIURL(apiURL)
	t.Cleanup(func() { auth.UseAPIURL("") })
	if err := auth.SaveElevationToken(token, 7, expiresAt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "taufinity", filepath.Base(auth.ElevationTokenPathFor(apiURL)))); err != nil {
		t.Fatalf("elevation file not written: %v", err)
	}
}
