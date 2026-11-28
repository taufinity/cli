package commands

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreviewFill_SendsAnswerLayout(t *testing.T) {
	t.Run("field_sent", func(t *testing.T) {
		f := newFakeBanner(t)
		if _, err := f.source(t, templateDir(t, nil)).Fill(context.Background()); err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.answerLayouts) != 1 || f.answerLayouts[0] != "shared" {
			t.Fatalf("answer_layout fields = %q, want [shared]", f.answerLayouts)
		}
	})
}

func TestPreviewReportLayout(t *testing.T) {
	for _, tc := range []struct {
		name, layout, want string
	}{
		{name: "shared_read", layout: "shared", want: "shared"},
		{name: "missing_means_rows", want: "rows"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			rep := map[string]any{
				"entry": "index.html", "width": 300, "height": 250,
				"rows": []map[string]any{{"index": 0, "label": "voorbeeld"}},
			}
			if tc.layout != "" {
				rep["layout"] = tc.layout
			}
			raw, err := json.Marshal(rep)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "report.json"), raw, 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := readBannerReport(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got.Layout != tc.want {
				t.Fatalf("layout = %q, want %q", got.Layout, tc.want)
			}
		})
	}
}

func TestBannerServerSharedLayout(t *testing.T) {
	t.Run("row_file_wins", func(t *testing.T) {
		rep := simpleReport()
		rep.Layout = "shared"
		s, _, _ := startBanner(t, rep, map[string]string{
			"rows/0/style.css": "row", "shared/style.css": "shared",
		})
		code, body := httpGet(t, s.BannerBase()+"/rows/0/style.css")
		if code != http.StatusOK || body != "row" {
			t.Fatalf("got (%d, %q), want (200, row)", code, body)
		}
	})

	t.Run("falls_back_to_shared", func(t *testing.T) {
		rep := simpleReport()
		rep.Layout = "shared"
		s, _, _ := startBanner(t, rep, map[string]string{"shared/style.css": "shared"})
		code, body := httpGet(t, s.BannerBase()+"/rows/0/style.css")
		if code != http.StatusOK || body != "shared" {
			t.Fatalf("got (%d, %q), want (200, shared)", code, body)
		}
	})

	t.Run("entry_from_shared_gets_ready_hook", func(t *testing.T) {
		rep := simpleReport()
		rep.Layout = "shared"
		s, _, _ := startBanner(t, rep, map[string]string{"shared/index.html": "<html><head></head><body>x</body></html>"})
		code, body := httpGet(t, s.BannerBase()+"/rows/0/index.html")
		if code != http.StatusOK || !strings.Contains(body, "__taufinityReady") {
			t.Fatalf("entry did not receive ready hook: (%d, %q)", code, body)
		}
	})

	t.Run("rows_layout_no_fallback", func(t *testing.T) {
		rep := simpleReport()
		rep.Layout = "rows"
		s, _, _ := startBanner(t, rep, map[string]string{"shared/style.css": "shared"})
		if code, _ := httpGet(t, s.BannerBase()+"/rows/0/style.css"); code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", code)
		}
	})
}

func TestBannerServerSharedLayoutPathSafety(t *testing.T) {
	tests := []struct {
		name  string
		check func(*testing.T, func(string) int)
	}{
		{
			name: "encoded_dotdot_refused",
			check: func(t *testing.T, status func(string) int) {
				for _, target := range []string{
					"/rows/%2e%2e/report.json", "/rows/..%2freport.json",
					"/rows/0/%2e%2e/%2e%2e/report.json", "/rows/0/..%5c..%5creport.json",
				} {
					if code := status(target); code != http.StatusNotFound {
						t.Errorf("%s: status = %d, want 404", target, code)
					}
				}
			},
		},
		{
			name: "backslash_refused",
			check: func(t *testing.T, status func(string) int) {
				if code := status("/rows/0/a%5cb.css"); code != http.StatusNotFound {
					t.Fatalf("status = %d, want 404", code)
				}
			},
		},
		{
			name: "direct_shared_path_refused",
			check: func(t *testing.T, status func(string) int) {
				if code := status("/shared/index.html"); code != http.StatusNotFound {
					t.Fatalf("status = %d, want 404", code)
				}
			},
		},
		{
			name: "report_json_unreachable",
			check: func(t *testing.T, status func(string) int) {
				if code := status("/rows/0/report.json"); code != http.StatusNotFound {
					t.Fatalf("status = %d, want 404", code)
				}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, layout := range []string{"shared", "rows"} {
				t.Run(layout, func(t *testing.T) {
					dir := t.TempDir()
					for name, contents := range map[string]string{
						"rows/0/index.html": "row", "shared/index.html": "shared",
						"report.json": "secret", "rows/0/a\\b.css": "secret",
					} {
						file := filepath.Join(dir, filepath.FromSlash(name))
						if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(file, []byte(contents), 0o644); err != nil {
							t.Fatal(err)
						}
					}
					rep := simpleReport()
					rep.Layout = layout
					s := newBannerServer()
					s.Swap(&bannerResult{Dir: dir, Report: rep})
					handler := s.bannerHandler()
					status := func(target string) int {
						r := httptest.NewRequest(http.MethodGet, "http://localhost/"+s.bannerKey+target, nil)
						w := httptest.NewRecorder()
						handler.ServeHTTP(w, r)
						return w.Code
					}
					tc.check(t, status)
				})
			}
		})
	}
}
