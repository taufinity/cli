package commands

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/taufinity/cli/internal/testhome"
	"github.com/taufinity/cli/internal/updatecheck"
)

func TestBackupBinary_Hardlink(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "bin")
	dst := filepath.Join(dir, "bin.prev")

	if err := os.WriteFile(src, []byte("original content"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := backupBinary(src, dst); err != nil {
		t.Fatalf("backupBinary: %v", err)
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "original content" {
		t.Errorf("backup content = %q, want original content", got)
	}
}

func TestBackupBinary_OverwritesStalePrev(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "bin")
	dst := filepath.Join(dir, "bin.prev")

	if err := os.WriteFile(src, []byte("v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("v0-stale"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := backupBinary(src, dst); err != nil {
		t.Fatalf("backupBinary: %v", err)
	}

	got, _ := os.ReadFile(dst)
	if string(got) != "v2" {
		t.Errorf("backup = %q, want v2 (stale prev was overwritten)", got)
	}
}

func TestRestoreBackup_AtomicRename(t *testing.T) {
	dir := t.TempDir()
	current := filepath.Join(dir, "bin")
	backup := filepath.Join(dir, "bin.prev")

	if err := os.WriteFile(current, []byte("broken-new"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backup, []byte("good-old"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := restoreBackup(backup, current); err != nil {
		t.Fatalf("restoreBackup: %v", err)
	}

	got, _ := os.ReadFile(current)
	if string(got) != "good-old" {
		t.Errorf("after restore = %q, want good-old", got)
	}
	// .prev should be gone — rename consumed it.
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Errorf("backup still present after restore: %v", err)
	}
}

func TestPlatformAssetName(t *testing.T) {
	got := platformAssetName()
	want := "taufinity_" + runtime.GOOS + "_" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		want += ".exe"
	}
	if got != want {
		t.Errorf("platformAssetName() = %q, want %q", got, want)
	}
}

func TestParseChecksum(t *testing.T) {
	checksums := []byte(
		"aabbcc  taufinity_linux_amd64\n" +
			"ddeeff  taufinity_darwin_arm64\n" +
			"112233  checksums.txt\n",
	)
	tests := []struct {
		filename string
		want     string
	}{
		{"taufinity_linux_amd64", "aabbcc"},
		{"taufinity_darwin_arm64", "ddeeff"},
		{"checksums.txt", "112233"},
		{"taufinity_windows_amd64.exe", ""},
	}
	for _, tt := range tests {
		if got := parseChecksum(checksums, tt.filename); got != tt.want {
			t.Errorf("parseChecksum(%q) = %q, want %q", tt.filename, got, tt.want)
		}
	}
}

func TestRunRollback_NoBackup(t *testing.T) {
	testhome.Set(t, t.TempDir())

	exe, err := os.Executable()
	if err != nil {
		t.Skip("os.Executable unavailable")
	}
	_ = os.Remove(exe + ".prev")

	err = runRollback()
	if err == nil {
		t.Fatal("expected error when no .prev exists")
	}
	if !strings.Contains(err.Error(), "no backup") {
		t.Errorf("error message = %q, expected to mention 'no backup'", err.Error())
	}
}

func TestReplaceBinary(t *testing.T) {
	write := func(t *testing.T, p, content string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	read := func(t *testing.T, p string) string {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	t.Run("windows_moves_running_exe_aside", func(t *testing.T) {
		dir := t.TempDir()
		exe, next := filepath.Join(dir, "taufinity.exe"), filepath.Join(dir, ".taufinity-update-1")
		write(t, exe, "old binary")
		write(t, next, "new binary")
		if err := replaceBinary("windows", next, exe); err != nil {
			t.Fatal(err)
		}
		if read(t, exe) != "new binary" {
			t.Errorf("exe = %q", read(t, exe))
		}
		if read(t, exe+".old") != "old binary" {
			t.Errorf(".old = %q", read(t, exe+".old"))
		}
		if _, err := os.Stat(next); !os.IsNotExist(err) {
			t.Error("temp file still there")
		}
	})
	t.Run("leftover_old_removed_next_run", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "taufinity.exe")
		write(t, exe, "new binary")
		write(t, exe+".old", "old binary")
		removeLeftoverOld("windows", exe)
		if _, err := os.Stat(exe + ".old"); !os.IsNotExist(err) {
			t.Error(".old not removed")
		}
		if read(t, exe) != "new binary" {
			t.Error("exe touched")
		}
		removeLeftoverOld("windows", exe) // nothing left: silent
	})
	t.Run("unix_renames_in_place", func(t *testing.T) {
		dir := t.TempDir()
		exe, next := filepath.Join(dir, "taufinity"), filepath.Join(dir, ".taufinity-update-1")
		write(t, exe, "old binary")
		write(t, next, "new binary")
		if err := replaceBinary("linux", next, exe); err != nil {
			t.Fatal(err)
		}
		if read(t, exe) != "new binary" {
			t.Errorf("exe = %q", read(t, exe))
		}
		if _, err := os.Stat(exe + ".old"); !os.IsNotExist(err) {
			t.Error("unix must not leave a .old")
		}
		write(t, exe+".old", "x")
		removeLeftoverOld("linux", exe)
		if _, err := os.Stat(exe + ".old"); err != nil {
			t.Error("non-windows must not touch .old")
		}
	})
}

func TestVersionStatus(t *testing.T) {
	for _, tt := range []struct {
		current, latest, want string
		behind                bool
	}{
		{"v0.6.32", "v0.6.32", "up to date", false},
		{"0.6.32", "v0.6.32", "up to date", false},
		{"v0.6.32-3-gabcdef", "v0.6.32", "up to date", false},
		{"v0.6.33", "v0.6.32", "up to date", false},
		{"v0.6.31", "v0.6.32", "behind", true},
		{"dev", "v0.6.32", "from source", false},
		{"abc1234 (2026-05-12)", "v0.6.32", "from source", false},
	} {
		msg, behind := versionStatus(tt.current, tt.latest)
		if behind != tt.behind || !strings.Contains(msg, tt.want) {
			t.Errorf("versionStatus(%q, %q) = %q, %v", tt.current, tt.latest, msg, behind)
		}
	}
}

// After an update the notice must compare with what the update just learned.
func TestRememberLatestReplacesAnOldAnswer(t *testing.T) {
	testhome.Set(t, t.TempDir())
	if err := updatecheck.SaveCache(updatecheck.Cache{LatestVersion: "v0.6.40"}); err != nil {
		t.Fatal(err)
	}
	rememberLatest("v0.6.32")
	if c := updatecheck.LoadCache(); c.LatestVersion != "v0.6.32" || !c.IsFresh(time.Now(), updatecheck.DefaultCacheMaxAge) {
		t.Errorf("cache = %+v", c)
	}
}
