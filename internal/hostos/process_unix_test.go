//go:build (aix || android || darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris) && !ios

package hostos

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestExecuteShellDoesNotSpawnAfterContextCancellation(t *testing.T) {
	path := t.TempDir() + string(os.PathSeparator) + "should-not-exist"
	command := "printf spawned > '" + strings.ReplaceAll(path, "'", `'\''`) + "'"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	status, cancelled := ExecuteShell(ctx, command)
	if status != -1 || !cancelled {
		t.Fatalf(
			"pre-cancelled execute = (%d, %v); want (-1, true)",
			status,
			cancelled,
		)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pre-cancelled command created %q: %v", path, err)
	}
}

func TestChildProcessPublishesOneReusableWaitResult(t *testing.T) {
	command, err := NewShellCommand("exit 9")
	if err != nil {
		t.Fatalf("host shell is unavailable: %v", err)
	}
	process, err := StartChildProcess(command)
	if err != nil {
		t.Fatal(err)
	}
	first, cancelled := process.Wait(context.Background())
	if cancelled ||
		ProcessStatus(first.State) != 9<<8 ||
		first.WaitErr == nil ||
		WaitError(first) != nil {
		t.Fatalf(
			"first wait = (status=%d, err=%v, cancelled=%v)",
			ProcessStatus(first.State),
			first.WaitErr,
			cancelled,
		)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	second, cancelled := process.Wait(ctx)
	if cancelled ||
		second.State != first.State ||
		second.WaitErr != first.WaitErr {
		t.Fatalf(
			"repeated wait = (%+v, %v); want published result",
			second,
			cancelled,
		)
	}
	process.Abandon()
}
