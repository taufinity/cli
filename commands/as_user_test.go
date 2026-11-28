package commands

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/taufinity/cli/internal/api"
)

func TestRevokeImpersonation(t *testing.T) {
	run := func(t *testing.T, h http.HandlerFunc) string {
		srv := httptest.NewServer(h)
		defer srv.Close()
		c := api.New(srv.URL)
		c.SetAuth("bearer")
		var out bytes.Buffer
		revokeImpersonation(context.Background(), c, 42, &out)
		return out.String()
	}
	t.Run("no_content_is_success", func(t *testing.T) {
		out := run(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodDelete || r.URL.Path != "/api/auth/impersonate-token/42" {
				t.Errorf("%s %s", r.Method, r.URL.Path)
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8") // what an edge can add in front of a 204
			w.WriteHeader(http.StatusNoContent)
		})
		if strings.Contains(out, "failed") || !strings.Contains(out, "token revoked") {
			t.Errorf("out %q", out)
		}
	})
	t.Run("server_error_warns", func(t *testing.T) {
		out := run(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotImplemented)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
		})
		if !strings.Contains(out, "auto-revoke failed") || !strings.Contains(out, "501") {
			t.Errorf("out %q", out)
		}
	})
}
