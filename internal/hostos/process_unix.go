//go:build (aix || android || darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris) && !ios

package hostos

import (
	"os"
	"os/exec"
	"runtime"
	"syscall"
)

func findHostShell() (string, error) {
	path := "/bin/sh"
	if runtime.GOOS == "android" {
		path = "/system/bin/sh"
	}
	if _, err := exec.LookPath(path); err != nil {
		return "", err
	}
	return path, nil
}

// ShellAvailable reports whether a platform command processor can be started.
func ShellAvailable() bool {
	_, err := findHostShell()
	return err == nil
}

// NewShellCommand constructs an exec.Cmd for the platform's command processor.
func NewShellCommand(command string) (*exec.Cmd, error) {
	path, err := findHostShell()
	if err != nil {
		return nil, err
	}
	return exec.Command(path, "-c", command), nil
}

// PopenSupported reports whether io.popen is supported on this platform.
func PopenSupported() bool { return true }

// ProcessStatus converts a completed ProcessState into Lua's os.execute code.
func ProcessStatus(state *os.ProcessState) int {
	if state == nil {
		return -1
	}
	status, ok := state.Sys().(syscall.WaitStatus)
	if !ok {
		return -1
	}
	return int(status)
}
