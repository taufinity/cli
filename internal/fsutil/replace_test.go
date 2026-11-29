package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// inject replaces the package seams for one test; time only moves when sleep
// is called.
func inject(t *testing.T, fn func(src, dst string) error, os_ string) (calls *int, elapsed *time.Duration) {
	t.Helper()
	oldR, oldG, oldN, oldS := rename, goos, now, sleep
	t.Cleanup(func() { rename, goos, now, sleep = oldR, oldG, oldN, oldS })
	calls, elapsed = new(int), new(time.Duration)
	base := time.Unix(1000, 0)
	rename = func(s, d string) error { *calls++; return fn(s, d) }
	goos = os_
	now = func() time.Time { return base.Add(*elapsed) }
	sleep = func(d time.Duration) { *elapsed += d }
	return
}

func TestReplaceFile(t *testing.T) {
	t.Run("renames_file", func(t *testing.T) {
		dir := t.TempDir()
		src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
		os.WriteFile(src, []byte("new"), 0o600)
		os.WriteFile(dst, []byte("old"), 0o600)
		if err := ReplaceFile(src, dst); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(dst); string(b) != "new" {
			t.Fatalf("dst = %q", b)
		}
		if _, err := os.Stat(src); !os.IsNotExist(err) {
			t.Fatalf("src still there: %v", err)
		}
	})

	t.Run("retries_then_succeeds", func(t *testing.T) {
		n := 0
		calls, _ := inject(t, func(string, string) error {
			n++
			if n <= 2 {
				return &os.LinkError{Op: "rename", Err: syscall.Errno(32)}
			}
			return nil
		}, "windows")
		if err := ReplaceFile("a", "b"); err != nil {
			t.Fatal(err)
		}
		if *calls != 3 {
			t.Fatalf("calls = %d, want 3", *calls)
		}
	})

	t.Run("gives_up_after_deadline", func(t *testing.T) {
		calls, elapsed := inject(t, func(string, string) error { return syscall.Errno(5) }, "windows")
		err := ReplaceFile("a", "b")
		if !errors.Is(err, syscall.Errno(5)) {
			t.Fatalf("err = %v, want Errno 5", err)
		}
		if *calls < 2 {
			t.Fatalf("calls = %d: gave up immediately", *calls)
		}
		if *elapsed < 300*time.Millisecond || *elapsed > 500*time.Millisecond {
			t.Fatalf("waited %v, want about 500ms", *elapsed)
		}
	})

	t.Run("other_error_not_retried", func(t *testing.T) {
		boom := errors.New("boom")
		calls, _ := inject(t, func(string, string) error { return boom }, "windows")
		if err := ReplaceFile("a", "b"); !errors.Is(err, boom) {
			t.Fatalf("err = %v", err)
		}
		if *calls != 1 {
			t.Fatalf("calls = %d, want 1", *calls)
		}
	})

	t.Run("no_retry_off_windows", func(t *testing.T) {
		calls, _ := inject(t, func(string, string) error { return syscall.Errno(5) }, "linux")
		if err := ReplaceFile("a", "b"); !errors.Is(err, syscall.Errno(5)) {
			t.Fatalf("err = %v", err)
		}
		if *calls != 1 {
			t.Fatalf("calls = %d, want 1", *calls)
		}
	})
}
