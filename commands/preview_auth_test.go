package commands

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPreviewAuth_ImpersonationToken(t *testing.T) {
	t.Run("uses_impersonation_token", func(t *testing.T) {
		var got string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"stop"}`))
		}))
		defer srv.Close()

		old := flagAPIURL
		flagAPIURL = srv.URL
		defer func() { flagAPIURL = old }()
		// No login exists (HOME is a throwaway directory); only the env tokens.
		t.Setenv("TAUFINITY_IMPERSONATION_TOKEN", "imp-token")
		t.Setenv("TAUFINITY_ADMIN_TOKEN", "admin-token")

		src := &bannerSource{Client: newBannerClient(), Dir: templateDir(t, nil)}
		_, _ = src.Fill(context.Background())
		if got != "Bearer imp-token" {
			t.Errorf("Authorization = %q, want the impersonation token", got)
		}

		// Without the impersonation token the admin token is next in line.
		t.Setenv("TAUFINITY_IMPERSONATION_TOKEN", "")
		got = ""
		_, _ = src.Fill(context.Background())
		if got != "Bearer admin-token" {
			t.Errorf("Authorization = %q, want the admin token", got)
		}
	})
}
