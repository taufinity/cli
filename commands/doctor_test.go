package commands

import (
	"bytes"
	"context"
	"errors"
	"github.com/taufinity/cli/internal/testhome"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/taufinity/cli/internal/api"
	"github.com/taufinity/cli/internal/auth"
	"github.com/taufinity/cli/internal/buildinfo"
)

// doctorFixture runs the doctor against an httptest Studio. orgs is the body
// of GET /api/organizations (the shape Studio returns). loggedIn controls
// whether a session is stored for that Studio.
func doctorFixture(t *testing.T, orgs string, loggedIn bool) (string, bool) {
	t.Helper()
	testhome.Set(t, t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/organizations" {
			if r.Header.Get("Authorization") != "Bearer SECRET-ACCESS-TOKEN" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(orgs))
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)

	prev, prevOrg := flagAPIURL, flagOrg
	flagAPIURL, flagOrg = srv.URL, ""
	t.Cleanup(func() { flagAPIURL, flagOrg = prev, prevOrg })

	if loggedIn {
		c := &auth.Credentials{
			AccessToken: "SECRET-ACCESS-TOKEN", RefreshToken: "SECRET-REFRESH-TOKEN",
			AccessTokenExpiresAt: time.Now().Add(time.Hour), ExpiresAt: time.Now().Add(time.Hour),
			Email: "tester@dslab.nl", OrganizationName: "DSlab",
		}
		c.BindTo(srv.URL)
		if err := c.Save(); err != nil {
			t.Fatal(err)
		}
	}
	client := api.New(srv.URL)
	latest := func(context.Context) (string, error) { return "v0.6.29", nil }
	in := gatherDoctor(context.Background(), client, buildinfo.Info{Version: "v0.6.29"}, latest)
	var out bytes.Buffer
	ok := writeDoctor(&out, in)
	return out.String(), ok
}

const doctorOrgsApproved = `[{"id":32,"name":"DSlab","slug":"dslab","status":"approved"}]`
const doctorOrgsRejected = `[{"id":7,"name":"DSlab","slug":"dslab","status":"rejected"},{"id":32,"name":"Anders","slug":"anders","status":"approved"}]`

func TestDoctor(t *testing.T) {
	t.Run("all_ok", func(t *testing.T) {
		out, ok := doctorFixture(t, doctorOrgsApproved, true)
		if !ok || strings.Contains(out, "FIX") {
			t.Fatalf("expected all OK, ok=%v:\n%s", ok, out)
		}
		for _, w := range []string{"tester@dslab.nl", "met verversingstoken", "DSlab (32), status approved", "antwoordt", "v0.6.29"} {
			if !strings.Contains(out, w) {
				t.Errorf("missing %q in:\n%s", w, out)
			}
		}
	})
	t.Run("not_logged_in", func(t *testing.T) {
		out, ok := doctorFixture(t, doctorOrgsApproved, false)
		if ok || !strings.Contains(out, "niet ingelogd: taufinity auth login") {
			t.Errorf("ok=%v:\n%s", ok, out)
		}
	})
	t.Run("rejected_org_flagged", func(t *testing.T) {
		out, ok := doctorFixture(t, doctorOrgsRejected, true)
		if ok || !strings.Contains(out, "organisatie niet goedgekeurd: taufinity org use <id>") || !strings.Contains(out, "status rejected") {
			t.Errorf("ok=%v:\n%s", ok, out)
		}
	})
	t.Run("output_has_no_token", func(t *testing.T) {
		out, _ := doctorFixture(t, doctorOrgsApproved, true)
		for _, secret := range []string{"SECRET-ACCESS-TOKEN", "SECRET-REFRESH-TOKEN", "SECRET", "Bearer"} {
			if strings.Contains(out, secret) {
				t.Errorf("output contains %q:\n%s", secret, out)
			}
		}
	})
}

func TestDoctor_UnreachableStudio(t *testing.T) {
	var out bytes.Buffer
	ok := writeDoctor(&out, doctorInput{
		Info: buildinfo.Info{Version: "v0.6.28"}, Latest: "v0.6.29", GOOS: "windows", GOARCH: "amd64",
		APIURL: "http://x", Reachable: errors.New("dial tcp: no such host"),
	})
	if ok || !strings.Contains(out.String(), "taufinity update") || !strings.Contains(out.String(), "antwoordt niet") {
		t.Errorf("ok=%v:\n%s", ok, out.String())
	}
}
