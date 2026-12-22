package updatecheck

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/taufinity/cli/internal/testhome"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/taufinity/cli/internal/buildinfo"
)

// withTempHome redirects config.Dir() to a temp directory for the test.
// It works because config.Dir() reads HOME via os.UserHomeDir / $HOME.
func withTempHome(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	testhome.Set(t, tmp)
	return tmp
}

func TestCacheRoundTrip(t *testing.T) {
	withTempHome(t)

	c := Cache{CheckedAt: time.Now().UTC().Truncate(time.Second), LatestVersion: "v1.2.3"}
	if err := SaveCache(c); err != nil {
		t.Fatalf("SaveCache: %v", err)
	}

	got := LoadCache()
	if !got.CheckedAt.Equal(c.CheckedAt) {
		t.Errorf("CheckedAt = %v, want %v", got.CheckedAt, c.CheckedAt)
	}
	if got.LatestVersion != c.LatestVersion {
		t.Errorf("LatestVersion = %q, want %q", got.LatestVersion, c.LatestVersion)
	}
}

func TestSaveCacheAtomic_NoTmpLeftBehind(t *testing.T) {
	withTempHome(t)

	if err := SaveCache(Cache{CheckedAt: time.Now(), LatestVersion: "v1.0.0"}); err != nil {
		t.Fatalf("SaveCache: %v", err)
	}

	tmp := cachePath() + ".tmp"
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Errorf("expected %s to be cleaned up, stat err = %v", tmp, err)
	}

	// Cache must be valid JSON.
	data, err := os.ReadFile(cachePath())
	if err != nil {
		t.Fatalf("read cache: %v", err)
	}
	var c Cache
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatalf("cache not valid JSON: %v", err)
	}
}

func TestLoadCache_MissingFile(t *testing.T) {
	withTempHome(t)
	got := LoadCache()
	if !got.CheckedAt.IsZero() {
		t.Errorf("expected zero-value Cache for missing file, got %+v", got)
	}
}

func TestLoadCache_CorruptFile(t *testing.T) {
	home := withTempHome(t)
	dir := filepath.Join(home, ".config", "taufinity")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "update-check.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := LoadCache()
	if !got.CheckedAt.IsZero() {
		t.Errorf("expected zero-value Cache for corrupt file, got %+v", got)
	}
}

func TestCacheIsFresh(t *testing.T) {
	now := time.Date(2026, 5, 12, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		checkedAt time.Time
		maxAge    time.Duration
		want      bool
	}{
		{"zero is never fresh", time.Time{}, 24 * time.Hour, false},
		{"1h ago, 24h window: fresh", now.Add(-1 * time.Hour), 24 * time.Hour, true},
		{"25h ago, 24h window: stale", now.Add(-25 * time.Hour), 24 * time.Hour, false},
		{"exactly window: stale (strict <)", now.Add(-24 * time.Hour), 24 * time.Hour, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := Cache{CheckedAt: tt.checkedAt}
			if got := c.IsFresh(now, tt.maxAge); got != tt.want {
				t.Errorf("IsFresh = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestFetchLatestVersion_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v0.6.29"}`))
	}))
	defer srv.Close()

	sha, err := fetchLatestVersion(context.Background(), srv.URL, srv.Client())
	if err != nil {
		t.Fatalf("fetchLatestVersion: %v", err)
	}
	if sha != "v0.6.29" {
		t.Errorf("sha = %q", sha)
	}
}

func TestFetchLatestVersion_403(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	_, err := fetchLatestVersion(context.Background(), srv.URL, srv.Client())
	if err == nil {
		t.Fatal("expected error on 403, got nil")
	}
}

func TestFetchLatestVersion_5xx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	_, err := fetchLatestVersion(context.Background(), srv.URL, srv.Client())
	if err == nil {
		t.Fatal("expected error on 5xx, got nil")
	}
}

func TestFetchLatestVersion_EmptySHA(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":""}`))
	}))
	defer srv.Close()

	_, err := fetchLatestVersion(context.Background(), srv.URL, srv.Client())
	if err == nil {
		t.Fatal("expected error on empty sha, got nil")
	}
}

func TestRunner_SuccessWritesCache(t *testing.T) {
	withTempHome(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v9.9.9"}`))
	}))
	defer srv.Close()

	r := &Runner{
		APIURL:     srv.URL,
		HTTPClient: srv.Client(),
		Timeout:    2 * time.Second,
		Now:        func() time.Time { return time.Date(2026, 5, 12, 0, 0, 0, 0, time.UTC) },
	}
	r.Start(context.Background())
	r.Wait(5 * time.Second)

	got := LoadCache()
	if got.LatestVersion != "v9.9.9" {
		t.Errorf("LatestVersion = %q", got.LatestVersion)
	}
	if got.CheckedAt.IsZero() {
		t.Error("CheckedAt is zero after successful check")
	}
}

func TestRunner_FailureCachesEmptyVersion(t *testing.T) {
	withTempHome(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	r := &Runner{
		APIURL:     srv.URL,
		HTTPClient: srv.Client(),
		Timeout:    2 * time.Second,
		Now:        func() time.Time { return time.Date(2026, 5, 12, 0, 0, 0, 0, time.UTC) },
	}
	r.Start(context.Background())
	r.Wait(5 * time.Second)

	got := LoadCache()
	if got.LatestVersion != "" {
		t.Errorf("LatestVersion = %q, want empty (failure backs off)", got.LatestVersion)
	}
	if got.CheckedAt.IsZero() {
		t.Error("CheckedAt must be set even on failure so we back off 24h")
	}
}

func TestRunner_WaitTimeout(t *testing.T) {
	withTempHome(t)
	// Server that blocks long enough to force the bounded wait.
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-block
	}))

	r := &Runner{
		APIURL:     srv.URL,
		HTTPClient: srv.Client(),
		Timeout:    5 * time.Second,
	}
	r.Start(context.Background())
	// Let the check finish before the temp home is removed: it writes the cache
	// there once the server answers, and on Windows a write during the removal
	// fails the cleanup ("directory is not empty"). Registered after
	// withTempHome, so it runs first. The server closes last, because Close
	// waits for the blocked handler.
	t.Cleanup(func() {
		close(block)
		r.Wait(5 * time.Second)
		srv.Close()
	})

	start := time.Now()
	r.Wait(50 * time.Millisecond)
	elapsed := time.Since(start)

	if elapsed > 200*time.Millisecond {
		t.Errorf("Wait(50ms) took %v, expected ~50ms", elapsed)
	}
}

func TestShouldWarn(t *testing.T) {
	cache := func(v string) Cache { return Cache{CheckedAt: time.Now(), LatestVersion: v} }
	rel := func(v string) buildinfo.Info { return buildinfo.Info{Version: v, Commit: "abc1234567890abc"} }

	t.Run("older_cached_main_sha_no_warning", func(t *testing.T) {
		// The running v0.6.29 is the newest release; the cached value is the
		// head SHA of main from an older CLI. It must never count as newer.
		home := withTempHome(t)
		dir := filepath.Join(home, ".config", "taufinity")
		_ = os.MkdirAll(dir, 0o700)
		legacy := `{"checked_at":"` + time.Now().UTC().Format(time.RFC3339) + `","latest_sha":"db2c158aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`
		if err := os.WriteFile(filepath.Join(dir, "update-check.json"), []byte(legacy), 0o600); err != nil {
			t.Fatal(err)
		}
		if shouldWarn(buildinfo.Info{Version: "v0.6.29", Commit: "6b1d028"}, LoadCache(), Options{}) {
			t.Error("warned on a cached main SHA")
		}
	})
	t.Run("newer_release_warns", func(t *testing.T) {
		if !shouldWarn(rel("v0.6.29"), cache("v0.6.30"), Options{}) {
			t.Error("expected warning")
		}
		if !shouldWarn(rel("v0.6.29"), cache("v0.10.0"), Options{}) {
			t.Error("v0.10.0 must be newer than v0.6.29 (numeric, not text, compare)")
		}
		var buf bytes.Buffer
		if !MaybeWarn(&buf, rel("v0.6.29"), cache("v0.6.30"), Options{}) || !contains(buf.String(), "v0.6.30") || !contains(buf.String(), "taufinity update") {
			t.Errorf("message %q", buf.String())
		}
	})
	t.Run("same_version_silent", func(t *testing.T) {
		if shouldWarn(rel("v0.6.29"), cache("v0.6.29"), Options{}) {
			t.Error("warned on same version")
		}
	})
	t.Run("older_release_silent", func(t *testing.T) {
		if shouldWarn(rel("v0.6.29"), cache("v0.6.28"), Options{}) {
			t.Error("warned on an older release")
		}
	})
	t.Run("dev_build_silent", func(t *testing.T) {
		for _, info := range []buildinfo.Info{
			{Version: "dev", Commit: "unknown"},
			{Version: "abc1234", Commit: "abc1234567890abc"},
			{Version: "abc1234 (2026-05-12)", Commit: "abc1234567890abc"},
			{Version: "v0.6.29+dirty", Commit: "abc1234567890abc", Dirty: true},
		} {
			if shouldWarn(info, cache("v9.9.9"), Options{}) {
				t.Errorf("warned for build %q", info.Version)
			}
		}
	})
	t.Run("legacy_cache_refetched", func(t *testing.T) {
		home := withTempHome(t)
		dir := filepath.Join(home, ".config", "taufinity")
		_ = os.MkdirAll(dir, 0o700)
		legacy := `{"checked_at":"` + time.Now().UTC().Format(time.RFC3339) + `","latest_sha":"db2c158aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`
		if err := os.WriteFile(filepath.Join(dir, "update-check.json"), []byte(legacy), 0o600); err != nil {
			t.Fatal(err)
		}
		c := LoadCache()
		if c.IsFresh(time.Now(), DefaultCacheMaxAge) {
			t.Error("legacy cache counted as fresh: it would not be fetched again")
		}
		if shouldWarn(rel("v0.6.29"), c, Options{}) {
			t.Error("legacy cache warned")
		}
	})
	t.Run("opt_outs", func(t *testing.T) {
		newer := cache("v9.9.9")
		for name, o := range map[string]Options{"quiet": {Quiet: true}, "config": {ConfigDisabled: true}, "annotation": {CommandSuppress: true}} {
			if shouldWarn(rel("v0.6.29"), newer, o) {
				t.Errorf("%s did not suppress", name)
			}
		}
		t.Setenv(EnvDisable, "1")
		if shouldWarn(rel("v0.6.29"), newer, Options{}) {
			t.Error("env var did not suppress")
		}
	})
	t.Run("fixture_shape", func(t *testing.T) {
		// Real response shape of GitHub's releases/latest, captured in testdata.
		data, err := os.ReadFile(filepath.Join("testdata", "release_latest.json"))
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(data) }))
		defer srv.Close()
		tag, err := fetchLatestVersion(context.Background(), srv.URL, srv.Client())
		if err != nil || tag == "" {
			t.Fatalf("tag %q err %v", tag, err)
		}
		if _, ok := parseSemver(tag); !ok {
			t.Errorf("tag %q is not a release version", tag)
		}
	})
}

func TestIsNewerVersion(t *testing.T) {
	for _, tt := range []struct {
		cur, latest string
		want        bool
	}{
		{"v0.6.29", "v0.6.30", true}, {"v0.6.29", "v1.0.0", true}, {"v1.0.0-rc1", "v1.0.0", true},
		{"v1.0.0", "v1.0.0-rc1", false}, {"v0.6.29", "v0.6.29", false}, {"dev", "v1.0.0", false}, {"v1.0.0", "main", false},
	} {
		if got := IsNewerVersion(tt.cur, tt.latest); got != tt.want {
			t.Errorf("IsNewerVersion(%q,%q)=%v", tt.cur, tt.latest, got)
		}
	}
}

func TestMaybeWarn_NoWriteWhenSuppressed(t *testing.T) {
	var buf bytes.Buffer
	info := buildinfo.Info{Version: "v0.6.29", Commit: "abc1234567890"}
	cache := Cache{CheckedAt: time.Now(), LatestVersion: "v0.7.0"}

	if MaybeWarn(&buf, info, cache, Options{Quiet: true}) || buf.Len() != 0 {
		t.Errorf("wrote despite Quiet: %q", buf.String())
	}
}

func contains(haystack, needle string) bool {
	return bytes.Contains([]byte(haystack), []byte(needle))
}

// DSlab feedback of 18 December: the notice stayed after updating.
func TestNoNoticeOnTheLatestRelease(t *testing.T) {
	t.Run("no update notice when the running version is the latest release, with or without a v prefix, also with a stale cache", func(t *testing.T) {
		old := time.Now().Add(-30 * 24 * time.Hour)
		caches := map[string]Cache{
			"fresh":                       {CheckedAt: time.Now(), LatestVersion: "v0.6.32"},
			"fresh, no v":                 {CheckedAt: time.Now(), LatestVersion: "0.6.32"},
			"stale, this release":         {CheckedAt: old, LatestVersion: "v0.6.32"},
			"stale, from before updating": {CheckedAt: old, LatestVersion: "v0.6.31"},
			"failed check":                {CheckedAt: old},
		}
		for name, c := range caches {
			withTempHome(t)
			if err := SaveCache(c); err != nil {
				t.Fatal(err)
			}
			// v0.6.32-3-gabcdef: built from source, three commits past the release.
			for _, v := range []string{"v0.6.32", "0.6.32", "v0.6.32-3-gabcdef", "0.6.32-3-gabcdef", "v0.6.32-dirty", "v0.6.32-3-gabcdef-dirty"} {
				var buf bytes.Buffer
				if MaybeWarn(&buf, buildinfo.Info{Version: v}, LoadCache(), Options{}) || buf.Len() != 0 {
					t.Errorf("cache %q, running %s: notice %q", name, v, buf.String())
				}
			}
			// The other way round still warns, or silence would prove nothing.
			if c.LatestVersion != "" && !MaybeWarn(&bytes.Buffer{}, buildinfo.Info{Version: "v0.6.30"}, LoadCache(), Options{}) {
				t.Errorf("cache %q: v0.6.30 got no notice", name)
			}
		}
		// A real pre-release is still older than its release.
		if !IsNewerVersion("v0.6.32-rc1", "v0.6.32") {
			t.Error("v0.6.32-rc1 must be behind v0.6.32")
		}
		if IsNewerVersion("v0.6.33-rc1", "v0.6.32") {
			t.Error("v0.6.33-rc1 is not behind v0.6.32")
		}
	})
}

func TestSameVersion(t *testing.T) {
	for _, tt := range []struct {
		a, b string
		want bool
	}{{"v1.2.3", "1.2.3", true}, {"v1.2.3", "v1.2.4", false}, {"v1.2.3-rc1", "v1.2.3", false}, {"dev", "dev", true}, {"dev", "v1.2.3", false}} {
		if got := SameVersion(tt.a, tt.b); got != tt.want {
			t.Errorf("SameVersion(%q,%q) = %v", tt.a, tt.b, got)
		}
	}
}

// The same feedback, along the whole path of a command: the version as the build
// sets it, the cache file as it lies on disk, before and after the refresh.
func TestNoUpdateNoticeWhenRunningLatest(t *testing.T) {
	fresh := time.Now().UTC().Format(time.RFC3339)
	old := time.Now().Add(-30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	for _, tt := range []struct{ name, version, file, tag string }{
		{"latest with a v prefix", "v0.6.32", `{"checked_at":"` + fresh + `","latest_version":"v0.6.32"}`, "v0.6.32"},
		{"latest without a v prefix", "v0.6.32", `{"checked_at":"` + fresh + `","latest_version":"0.6.32"}`, "0.6.32"},
		{"running without a v prefix", "0.6.32", `{"checked_at":"` + fresh + `","latest_version":"v0.6.32"}`, "v0.6.32"},
		{"dev suffix", "v0.6.32-3-gabcdef", `{"checked_at":"` + fresh + `","latest_version":"v0.6.32"}`, "v0.6.32"},
		{"dirty dev suffix", "v0.6.32-3-gabcdef-dirty", `{"checked_at":"` + fresh + `","latest_version":"v0.6.32"}`, "v0.6.32"},
		{"stale cache file from before the update", "v0.6.32", `{"checked_at":"` + old + `","latest_version":"v0.6.31"}`, "v0.6.32"},
		{"stale cache file naming this release", "v0.6.32", `{"checked_at":"` + old + `","latest_version":"v0.6.32"}`, "v0.6.32"},
		{"cache file of an old CLI, with a commit", "v0.6.32", `{"checked_at":"` + fresh + `","latest_sha":"db2c158aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`, "v0.6.32"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			withTempHome(t)
			if err := os.MkdirAll(filepath.Dir(cachePath()), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cachePath(), []byte(tt.file), 0o600); err != nil {
				t.Fatal(err)
			}
			info := buildinfo.Resolve(buildinfo.Inputs{LDFlagVersion: tt.version})
			silent := func(when string) {
				t.Helper()
				var buf bytes.Buffer
				if MaybeWarn(&buf, info, LoadCache(), Options{}) || buf.Len() != 0 {
					t.Errorf("%s the refresh: notice %q", when, buf.String())
				}
			}
			silent("before")

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"tag_name":"` + tt.tag + `"}`))
			}))
			defer srv.Close()
			r := &Runner{APIURL: srv.URL, HTTPClient: srv.Client()}
			r.Start(context.Background())
			r.Wait(5 * time.Second)
			if got := LoadCache().LatestVersion; got != tt.tag {
				t.Fatalf("refresh stored %q, want %q", got, tt.tag)
			}
			silent("after")

			// The release before it does get the notice, or silence proves nothing.
			if !MaybeWarn(&bytes.Buffer{}, buildinfo.Info{Version: "v0.6.31"}, LoadCache(), Options{}) {
				t.Error("v0.6.31 got no notice")
			}
		})
	}
}

func TestHasDescribeTail(t *testing.T) {
	for v, want := range map[string]bool{
		"v0.6.32":                   false,
		"0.6.32":                    false,
		"v0.6.32-rc1":               false,
		"v0.6.32-3-gabcdef":         true,
		"v0.6.32-3-gabcdef12-dirty": true,
		"dev":                       false,
	} {
		if got := HasDescribeTail(v); got != want {
			t.Errorf("HasDescribeTail(%q) = %v, want %v", v, got, want)
		}
	}
}
