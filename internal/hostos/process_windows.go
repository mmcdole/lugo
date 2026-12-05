//go:build windows

package hostos

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
)

func findHostShell() (string, error) {
	path := strings.TrimSpace(os.Getenv("COMSPEC"))
	if path != "" {
		path = strings.Trim(path, `"`)
	}
	var err error
	if path != "" {
		path, err = exec.LookPath(path)
	}
	if path == "" || err != nil {
		path, err = exec.LookPath("cmd.exe")
	}
	if err != nil {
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
	cmd := exec.Command(path)
	cmd.Args = nil
	line := `"` + path + `" /c `
	if command == "" {
		line += `""`
	} else {
		line += command
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line}
	return cmd, nil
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
	return int(int32(status.ExitCode))
}
