package commands

import (
	"context"
	"strings"
	"testing"
)

func TestStudioAccessError(t *testing.T) {
	t.Run("org_rejected_suggests_org_use", func(t *testing.T) {
		err := studioAccessError(403, []byte(`{"code":"org_rejected","error":"Organization has been rejected"}`), "7")
		for _, w := range []string{"(7)", "Organization has been rejected", "taufinity org use <id>", "taufinity org list toont ze"} {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("missing %q in %q", w, err)
			}
		}
		if strings.Contains(err.Error(), "auth login") {
			t.Errorf("must not advise login: %q", err)
		}
	})
	t.Run("org_pending_suggests_org_use", func(t *testing.T) {
		err := studioAccessError(403, []byte(`{"code":"org_pending","error":"Organization is pending approval"}`), "8")
		if !strings.Contains(err.Error(), "taufinity org use") || !strings.Contains(err.Error(), "pending approval") {
			t.Errorf("got %q", err)
		}
	})
	t.Run("org_not_found", func(t *testing.T) {
		err := studioAccessError(403, []byte(`{"code":"org_not_found","error":"Organization not found"}`), "99")
		want := "Organisatie 99 bestaat niet of je bent er geen lid van. Kies er een met: taufinity org use <id>"
		if err.Error() != want {
			t.Errorf("got %q", err)
		}
	})
	t.Run("unauthorized_says_login", func(t *testing.T) {
		err := studioAccessError(401, []byte(`{"error":"unauthorized"}`), "1")
		if !strings.Contains(err.Error(), "taufinity auth login") {
			t.Errorf("got %q", err)
		}
	})
	t.Run("other_forbidden_shows_server_text", func(t *testing.T) {
		err := studioAccessError(403, []byte(`{"error":"Insufficient permissions"}`), "1")
		if err.Error() != "geen toegang (HTTP 403): Insufficient permissions" {
			t.Errorf("got %q", err)
		}
	})
	t.Run("non_json_body_falls_back", func(t *testing.T) {
		err := studioAccessError(403, []byte("Forbidden"), "1")
		if err.Error() != "geen toegang (HTTP 403): Forbidden" {
			t.Errorf("got %q", err)
		}
	})
}

func TestPreviewFill_OrgRejected(t *testing.T) {
	t.Run("rejected_org_message", func(t *testing.T) {
		f := newFakeBanner(t)
		f.mu.Lock()
		f.status = 403
		f.body = `{"code":"org_rejected","error":"Organization has been rejected"}`
		f.mu.Unlock()
		_, err := f.source(t, templateDir(t, nil)).Fill(context.Background())
		if err == nil {
			t.Fatal("expected error")
		}
		if !strings.Contains(err.Error(), "taufinity org use") || strings.Contains(err.Error(), "auth login") {
			t.Errorf("got %q", err)
		}
	})
}
