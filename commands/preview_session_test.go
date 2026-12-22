package commands

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/taufinity/cli/internal/auth"
	"github.com/taufinity/cli/internal/config"
	"github.com/taufinity/cli/internal/testhome"
)

// previewStudio answers a fill and a token renewal, and records in which
// organisation and with which token each fill came in.
type previewStudio struct {
	srv *httptest.Server

	mu       sync.Mutex
	orgs     []string
	tokens   []string
	renewals int
	refuse   string // organisation id that is refused
	charge   *bannerCharge
	answer   func(bannerReport) []byte
}

func newPreviewStudio(t *testing.T) *previewStudio {
	t.Helper()
	s := &previewStudio{answer: func(r bannerReport) []byte { return answerZip(t, r, 0, 0) }}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch r.URL.Path {
		case "/api/cli/token/refresh":
			s.renewals++
			w.Header().Set("Content-Type", "application/json")
			// The renewed session names another organisation, as a login does.
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": rotNewAccess, "refresh_token": rotNewRefresh,
				"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339), "organization_name": "Andere BV"})
		case bannerEndpoint:
			org := r.Header.Get("X-Organization-ID")
			s.orgs = append(s.orgs, org)
			s.tokens = append(s.tokens, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
			if s.refuse != "" && org == s.refuse {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"code":"org_not_found","error":"onbekend"}`))
				return
			}
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(s.answer(bannerReport{Entry: "index.html", Width: 300, Height: 250,
				Rows: []bannerRow{{Index: 0, Label: "voorbeeld"}}, Charge: s.charge}))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *previewStudio) lastOrg(t *testing.T) string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.orgs) == 0 {
		t.Fatal("no fill reached Studio")
	}
	return s.orgs[len(s.orgs)-1]
}

// expireSession stores a session whose access token has run out.
func expireSession(t *testing.T, apiURL string) {
	t.Helper()
	past := time.Now().Add(-time.Hour)
	c := &auth.Credentials{AccessToken: rotOldAccess, RefreshToken: rotOldRefresh, AccessTokenExpiresAt: past, ExpiresAt: past, OrganizationName: "Login BV"}
	c.BindTo(apiURL)
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
}

// previewRun is one `taufinity [--org org] preview` as a new process does it:
// globals clean, config read from disk. It stops, as on Ctrl-C, once the preview
// is up, and returns what the terminal showed.
func previewRun(t *testing.T, s *previewStudio, dir, org string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	return previewUntil(t, s, org, func() error { return previewFolder(ctx, dir) }, cancel)
}

// previewUntil runs preview and calls stop once its first fill is in and the
// page is up.
func previewUntil(t *testing.T, s *previewStudio, org string, preview func() error, stop func()) (string, error) {
	t.Helper()
	resetGlobals(t)
	oldCfg, oldOpen, oldWatch := cfg, bannerNoOpen, bannerNoWatch
	defer func() {
		cfg, bannerNoOpen, bannerNoWatch = oldCfg, oldOpen, oldWatch
		resetGlobals(t)
	}()
	var err error
	if cfg, err = config.Load(); err != nil {
		t.Fatal(err)
	}
	flagAPIURL, flagOrg = s.srv.URL, org
	auth.UseAPIURL(flagAPIURL)
	bannerNoOpen, bannerNoWatch = true, false

	s.mu.Lock()
	before := len(s.orgs)
	s.mu.Unlock()
	ended, watcher := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watcher)
		wait := 10 * time.Millisecond
		for {
			select {
			case <-ended: // it stopped by itself, on an error
				return
			case <-time.After(wait):
			}
			if wait > 10*time.Millisecond {
				stop()
				return
			}
			s.mu.Lock()
			if len(s.orgs) > before {
				wait = 300 * time.Millisecond // until the page server is up
			}
			s.mu.Unlock()
		}
	}()
	out := captureStdout(t, func() { err = preview() })
	close(ended)
	<-watcher // no stop may arrive after this run
	return out, err
}

// setupOrgPreview is a Studio, a login whose access token has run out, and a
// template folder that has not been previewed yet.
func setupOrgPreview(t *testing.T) (*previewStudio, string) {
	t.Helper()
	t.Setenv("TAUFINITY_ORG", "")
	testhome.Set(t, t.TempDir())
	s := newPreviewStudio(t)
	expireSession(t, s.srv.URL)
	return s, templateDir(t, nil)
}

// runInOrg is one preview run that must be filled in organisation want.
func runInOrg(t *testing.T, s *previewStudio, dir, org, want string) string {
	t.Helper()
	out, err := previewRun(t, s, dir, org)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if got := s.lastOrg(t); got != want {
		t.Fatalf("fill ran in organisation %q, want %q\n%s", got, want, out)
	}
	return out
}

func TestChosenOrgSurvivesRenewalAndNewRun(t *testing.T) {
	t.Run("chosen with --org", func(t *testing.T) {
		s, dir := setupOrgPreview(t)
		runInOrg(t, s, dir, "5", "5")
		if s.renewals != 1 || s.tokens[0] != rotNewAccess {
			t.Fatalf("renewals = %d: the first fill must run on a renewed token", s.renewals)
		}
		expireSession(t, s.srv.URL) // the next run is an hour later
		out := runInOrg(t, s, dir, "", "5")
		if s.renewals != 2 {
			t.Fatalf("renewals = %d, want 2", s.renewals)
		}
		if !strings.Contains(out, "Organisatie: 5, onthouden voor deze map") {
			t.Fatalf("the run does not say which organisation it uses:\n%s", out)
		}
	})
	t.Run("chosen with the environment", func(t *testing.T) {
		s, dir := setupOrgPreview(t)
		t.Setenv("TAUFINITY_ORG", "6")
		runInOrg(t, s, dir, "", "6")
		t.Setenv("TAUFINITY_ORG", "") // a new terminal
		expireSession(t, s.srv.URL)
		runInOrg(t, s, dir, "", "6")
	})
	t.Run("chosen with org use", func(t *testing.T) {
		s, dir := setupOrgPreview(t)
		if err := config.Set("org", "7"); err != nil {
			t.Fatal(err)
		}
		runInOrg(t, s, dir, "", "7")
		expireSession(t, s.srv.URL)
		runInOrg(t, s, dir, "", "7")
	})
}

func TestPreviewOrganisationIsKept(t *testing.T) {
	t.Run("a later choice wins", func(t *testing.T) {
		s, dir := setupOrgPreview(t)
		runInOrg(t, s, dir, "5", "5")
		runInOrg(t, s, dir, "8", "8")
		runInOrg(t, s, dir, "", "8")
		if err := config.Set("org", "9"); err != nil { // taufinity org use 9
			t.Fatal(err)
		}
		runInOrg(t, s, dir, "", "9")
	})

	t.Run("another folder does not inherit it", func(t *testing.T) {
		s, dir := setupOrgPreview(t)
		runInOrg(t, s, dir, "5", "5")
		runInOrg(t, s, templateDir(t, nil), "", "")
		// A copy brings .taufinity/preview.json along.
		raw, err := os.ReadFile(filepath.Join(dir, bannerStateDir, bannerKeyFile))
		if err != nil {
			t.Fatal(err)
		}
		runInOrg(t, s, templateDir(t, map[string]string{bannerStateDir + "/" + bannerKeyFile: string(raw)}), "", "")
	})

	t.Run("a refused choice is not kept", func(t *testing.T) {
		s, dir := setupOrgPreview(t)
		s.refuse = "5"
		if _, err := previewRun(t, s, dir, "5"); err == nil {
			t.Fatal("expected a refusal")
		}
		s.refuse = ""
		runInOrg(t, s, dir, "", "")

		runInOrg(t, s, dir, "5", "5")
		s.refuse = "5" // no longer a member
		_, err := previewRun(t, s, dir, "")
		if err == nil || !strings.Contains(err.Error(), "taufinity org use") || !strings.Contains(err.Error(), "gewist") {
			t.Fatalf("err = %v, want how to choose and that the choice is gone", err)
		}
		runInOrg(t, s, dir, "", "")
	})
}

func TestPreviewSessionEndPrintsCreditsUsed(t *testing.T) {
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	for name, tc := range map[string]struct {
		charge *bannerCharge
		want   string
	}{
		"first hour":      {&bannerCharge{Credits: 1, SessionUntil: until}, "Verbruikt in deze sessie: 1 credit voor de preview."},
		"inside the hour": {&bannerCharge{Credits: 0, SessionUntil: until}, "Verbruikt in deze sessie: 0 credits, je zat nog in een betaald uur."},
		"not reported":    {nil, "Verbruikt in deze sessie: onbekend, Studio meldde geen credits."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("TAUFINITY_ORG", "")
			testhome.Set(t, t.TempDir())
			s := newPreviewStudio(t)
			s.charge = tc.charge
			expireSession(t, s.srv.URL)
			out, err := previewRun(t, s, templateDir(t, nil), "")
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(out), "\n")
			if got := lines[len(lines)-1]; got != tc.want {
				t.Fatalf("last line = %q, want %q\n%s", got, tc.want, out)
			}
		})
	}
}

func TestPreviewPrintsCreditsAtTheEnd(t *testing.T) {
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	t.Run("fills add up and real renders are named apart", func(t *testing.T) {
		src := &bannerSource{Say: func(string) {}}
		for _, credits := range []int{1, 0, 0, 1} { // two paid hours
			src.noteCharge(&bannerReport{Charge: &bannerCharge{Credits: credits, SessionUntil: until}})
		}
		if got := src.UsageText(0); got != "Verbruikt in deze sessie: 2 credits voor de preview." {
			t.Errorf("two hours: %q", got)
		}
		if got := src.UsageText(2); got != "Verbruikt in deze sessie: 2 credits voor de preview; plus 2 echte renders tegen de normale prijs." {
			t.Errorf("with renders: %q", got)
		}
	})

	t.Run("a real render is counted", func(t *testing.T) {
		srv, base := startRenderServer(t, newFakeRenderStudio(t))
		if code, body := postRender(t, base, srv.token, "", `{"row":0,"format":"png"}`); code != http.StatusOK {
			t.Fatalf("render: %d %s", code, body)
		}
		if code, _ := postRender(t, base, srv.token, "", `{"row":0,"format":"bmp"}`); code == http.StatusOK {
			t.Fatal("an unknown format was rendered")
		}
		if n := srv.rendersDone.Load(); n != 1 {
			t.Fatalf("renders counted = %d, want 1", n)
		}
	})
}

func TestUnfinishedRendersNoteSaysSoWhenARenderDidNotFinish(t *testing.T) {
	if got := unfinishedRendersNote(2, 2); got != "" {
		t.Fatalf("all renders finished must say nothing, got %q", got)
	}
	if got := unfinishedRendersNote(0, 0); got != "" {
		t.Fatalf("no renders must say nothing, got %q", got)
	}
	one := unfinishedRendersNote(2, 1)
	if !strings.Contains(one, "1 echte render") || !strings.Contains(one, "Controleer je verbruik in Studio") {
		t.Fatalf("one unfinished render must be named and point at Studio, got %q", one)
	}
	two := unfinishedRendersNote(3, 1)
	if !strings.Contains(two, "2 echte renders") {
		t.Fatalf("two unfinished renders must be counted, got %q", two)
	}
}
