// Package fsutil holds small filesystem helpers shared by the CLI.
package fsutil

import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"time"
)

// Package-level so a test can replace them.
var (
	rename = os.Rename
	goos   = runtime.GOOS
	now    = time.Now
	sleep  = time.Sleep
)

const (
	errnoAccessDenied     = syscall.Errno(5)  // ERROR_ACCESS_DENIED
	errnoSharingViolation = syscall.Errno(32) // ERROR_SHARING_VIOLATION

	retryWindow  = 500 * time.Millisecond
	retryBackoff = 10 * time.Millisecond
	retryMaxStep = 100 * time.Millisecond
)

// ReplaceFile renames src over dst like os.Rename.
//
// On Windows a rename over a file that another process has open fails with
// "Access is denied" or a sharing violation, because Go opens files without
// FILE_SHARE_DELETE. That happens for real: the MCP stdio server reads
// credentials.json while `taufinity auth login` saves it. The other process
// holds the file only briefly, so on those two errors the rename is retried
// with a short backoff for at most about 500 ms; then the last error is
// returned. Any other error, and any error on another system, is returned at
// once.
func ReplaceFile(src, dst string) error {
	start := now()
	wait := retryBackoff
	for {
		err := rename(src, dst)
		if err == nil || goos != "windows" || !retryable(err) {
			return err
		}
		if now().Sub(start)+wait > retryWindow {
			return err
		}
		sleep(wait)
		if wait *= 2; wait > retryMaxStep {
			wait = retryMaxStep
		}
	}
}

func retryable(err error) bool {
	return errors.Is(err, errnoAccessDenied) || errors.Is(err, errnoSharingViolation)
}
