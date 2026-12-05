//go:build ios || (!aix && !android && !darwin && !dragonfly && !freebsd && !illumos && !linux && !netbsd && !openbsd && !solaris && !windows)

package hostos

import (
	"os"
	"os/exec"
)

// ShellAvailable reports whether a platform command processor can be started.
func ShellAvailable() bool {
	return false
}

// NewShellCommand constructs an exec.Cmd for the platform's command processor.
func NewShellCommand(string) (*exec.Cmd, error) {
	return nil, exec.ErrNotFound
}

// PopenSupported reports whether io.popen is supported on this platform.
func PopenSupported() bool { return false }

// ProcessStatus converts a completed ProcessState into Lua's os.execute code.
func ProcessStatus(*os.ProcessState) int {
	return -1
}
