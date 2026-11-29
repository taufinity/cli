package testhome

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/taufinity/cli/internal/config"
)

func TestSet(t *testing.T) {
	t.Run("user_home_dir_follows", func(t *testing.T) {
		dir := t.TempDir()
		Set(t, dir)
		got, err := os.UserHomeDir()
		if err != nil || got != dir {
			t.Fatalf("UserHomeDir = %q, %v; want %q", got, err, dir)
		}
	})
	t.Run("config_dir_follows", func(t *testing.T) {
		dir := t.TempDir()
		Set(t, dir)
		if got := config.Dir(); !strings.HasPrefix(got, dir+string(filepath.Separator)) {
			t.Fatalf("config.Dir() = %q, want under %q", got, dir)
		}
	})
	t.Run("temp_dir_follows", func(t *testing.T) {
		dir := t.TempDir()
		SetTemp(t, dir)
		if got := os.TempDir(); got != dir {
			t.Fatalf("TempDir = %q, want %q", got, dir)
		}
	})
	t.Run("env_for_child", func(t *testing.T) {
		dir := t.TempDir()
		env := strings.Join(Env(dir), "\n")
		for _, want := range []string{"HOME=" + dir, "USERPROFILE=" + dir} {
			if !strings.Contains(env, want) {
				t.Fatalf("env %q lacks %q", env, want)
			}
		}
	})
}
