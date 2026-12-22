//go:build !windows

package commands

import (
	"strings"
	"syscall"
	"testing"
	"time"
)

// A real Ctrl-C (SIGINT), kill (SIGTERM) or closed terminal (SIGHUP) sent to the
// process ends the command itself normally, with the credits as its last line.
func TestPreviewStopSignalsPrintCreditsUsed(t *testing.T) {
	for _, sig := range previewStopSignals() { // without SIGHUP under nohup
		t.Run(sig.String(), func(t *testing.T) {
			s, dir := setupOrgPreview(t)
			s.charge = &bannerCharge{Credits: 1, SessionUntil: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
			out, err := previewUntil(t, s, "",
				func() error { return runBannerPreview(nil, []string{dir}) },
				func() { _ = syscall.Kill(syscall.Getpid(), sig.(syscall.Signal)) })
			if err != nil {
				t.Fatal(err)
			}
			if want := "Gestopt.\nVerbruikt in deze sessie: 1 credit voor de preview.\n"; !strings.HasSuffix(out, want) {
				t.Errorf("output ends with %q, want %q", out[max(0, len(out)-120):], want)
			}
		})
	}
}
