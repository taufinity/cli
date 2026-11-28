package commands

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/taufinity/cli/internal/api"
	"github.com/taufinity/cli/internal/config"
)

// orgsBody has the shape of Studio's GET /api/organizations (a JSON array of
// organisations with id, name, slug and status).
const orgsBody = `[
 {"id":7,"name":"Persoonlijk","slug":"persoonlijk","status":"rejected"},
 {"id":32,"name":"DSlab","slug":"dslab","status":"approved"},
 {"id":40,"name":"Dubbel","slug":"dubbel-a","status":"approved"},
 {"id":41,"name":"dubbel","slug":"dubbel-b","status":"pending"},
 {"id":50,"name":"Nieuw","slug":"nieuw","status":"pending"}
]`

func orgsFromServer(t *testing.T) []orgEntry {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/organizations" {
			t.Errorf("path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(orgsBody))
	}))
	t.Cleanup(srv.Close)
	c := api.New(srv.URL)
	c.SetAuth("test-token")
	orgs, _, err := fetchOrgs(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	return orgs
}

func TestOrgUse(t *testing.T) {
	orgs := orgsFromServer(t)
	saved := func(t *testing.T) string {
		v, err := config.Get("org")
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	t.Run("by_id", func(t *testing.T) {
		var out bytes.Buffer
		if err := useOrg(&out, orgs, "32"); err != nil {
			t.Fatal(err)
		}
		if out.String() != "Je werkt nu in DSlab (32).\n" {
			t.Errorf("out %q", out.String())
		}
		if saved(t) != "32" {
			t.Errorf("config org %q", saved(t))
		}
	})
	t.Run("by_name_case_insensitive", func(t *testing.T) {
		var out bytes.Buffer
		if err := useOrg(&out, orgs, "dslab"); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "Je werkt nu in DSlab (32).") || saved(t) != "32" {
			t.Errorf("out %q saved %q", out.String(), saved(t))
		}
	})
	t.Run("ambiguous_name_refused", func(t *testing.T) {
		_ = config.Set("org", "1")
		err := useOrg(&bytes.Buffer{}, orgs, "DUBBEL")
		if err == nil || !strings.Contains(err.Error(), "40") || !strings.Contains(err.Error(), "41") {
			t.Fatalf("err %v", err)
		}
		if saved(t) != "1" {
			t.Errorf("config changed to %q", saved(t))
		}
	})
	t.Run("unknown_refused", func(t *testing.T) {
		_ = config.Set("org", "1")
		err := useOrg(&bytes.Buffer{}, orgs, "bestaatniet")
		if err == nil || !strings.Contains(err.Error(), "DSlab") || !strings.Contains(err.Error(), "Persoonlijk") {
			t.Fatalf("err %v", err)
		}
		if saved(t) != "1" {
			t.Errorf("config changed to %q", saved(t))
		}
	})
	t.Run("non_approved_warns", func(t *testing.T) {
		var out bytes.Buffer
		if err := useOrg(&out, orgs, "7"); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "Let op: Studio meldt status rejected; previews en renders worden geweigerd.") {
			t.Errorf("out %q", out.String())
		}
	})
}

func TestOrgList_ShowsStatusAndHint(t *testing.T) {
	orgs := orgsFromServer(t)
	var out bytes.Buffer
	writeOrgTable(&out, orgs, "32")
	t.Run("status_column", func(t *testing.T) {
		s := out.String()
		if !strings.Contains(s, "STATUS") {
			t.Errorf("no STATUS header: %q", s)
		}
		for _, line := range strings.Split(s, "\n") {
			if strings.HasPrefix(line, "7 ") && !strings.Contains(line, "rejected") {
				t.Errorf("row 7: %q", line)
			}
			if strings.HasPrefix(line, "32 ") && (!strings.Contains(line, "approved") || !strings.Contains(line, "(actief)")) {
				t.Errorf("row 32: %q", line)
			}
			if strings.HasPrefix(line, "50 ") && !strings.Contains(line, "pending") {
				t.Errorf("row 50: %q", line)
			}
		}
	})
	t.Run("switch_hint", func(t *testing.T) {
		if !strings.HasSuffix(out.String(), "Wisselen: taufinity org use <id>\n") {
			t.Errorf("last line wrong: %q", out.String())
		}
	})
}

func TestLoginReportsOrg(t *testing.T) {
	orgs := orgsFromServer(t)
	t.Run("approved_org_one_line", func(t *testing.T) {
		var out bytes.Buffer
		reportLoginOrg(&out, orgs, "DSlab")
		if out.String() != "Je werkt in DSlab (32), status approved.\n" {
			t.Errorf("out %q", out.String())
		}
	})
	t.Run("rejected_org_lists_alternatives", func(t *testing.T) {
		var out bytes.Buffer
		reportLoginOrg(&out, orgs, "Persoonlijk")
		s := out.String()
		for _, w := range []string{
			"Je werkt in Persoonlijk (7), status rejected.",
			"Deze organisatie is niet goedgekeurd. Kies een andere met: taufinity org use <id>",
			"DSlab",
		} {
			if !strings.Contains(s, w) {
				t.Errorf("missing %q in %q", w, s)
			}
		}
	})
}
