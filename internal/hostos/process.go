// Package hostos provides self-contained host operating-system helpers used
// by Lua's os and io libraries: process CPU time, strftime date formatting,
// and shell/pipe child processes.
package hostos

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
)

// ProcessResult holds the completion state published by a ChildProcess waiter.
type ProcessResult struct {
	State   *os.ProcessState
	WaitErr error
}

// PipeDirection selects which standard stream OpenShellPipe connects to the
// caller's pipe.
type PipeDirection uint8

const (
	PipeRead PipeDirection = iota
	PipeWrite
)

// ChildProcess owns one started command-processor root and the result
// published by the only goroutine allowed to call Wait. That waiter retains
// the exec.Cmd until the root exits because Cmd.Wait owns os/exec's process
// bookkeeping. It retains no Lua state or operation context.
type ChildProcess struct {
	process       *os.Process
	done          chan struct{}
	result        ProcessResult
	terminateOnce sync.Once
}

// NewCompletedProcess returns a ChildProcess whose wait has already published
// result. Intended for deterministic unit testing of process-file teardown.
func NewCompletedProcess(result ProcessResult) *ChildProcess {
	done := make(chan struct{})
	close(done)
	return &ChildProcess{
		done:   done,
		result: result,
	}
}

// ExecuteShell runs one command through the platform's ordinary command
// processor. It inherits process descriptors, environment, and working
// directory rather than any virtual stream endpoints.
func ExecuteShell(
	ctx context.Context,
	command string,
) (status int, cancelled bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	done := ctx.Done()
	if done != nil {
		select {
		case <-done:
			return -1, true
		default:
		}
	}

	cmd, err := NewShellCommand(command)
	if err != nil {
		return -1, false
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if done == nil {
		err := cmd.Run()
		return completedProcessStatus(ProcessResult{
			State:   cmd.ProcessState,
			WaitErr: err,
		}), false
	}

	process, err := StartChildProcess(cmd)
	if err != nil {
		if done != nil {
			select {
			case <-done:
				return -1, true
			default:
			}
		}
		return -1, false
	}
	result, cancelled := process.Wait(ctx)
	if cancelled {
		return -1, true
	}
	return completedProcessStatus(result), false
}

// OpenShellPipe starts a shell with one standard descriptor connected to a
// manually owned pipe. Using os.Pipe lets the permanent waiter call
// exec.Cmd.Wait immediately while the caller operates on the parent descriptor;
// os/exec does not need a copying goroutine.
func OpenShellPipe(
	ctx context.Context,
	command string,
	direction PipeDirection,
) (
	*os.File,
	*ChildProcess,
	error,
	bool,
) {
	if ctx == nil {
		ctx = context.Background()
	}
	if done := ctx.Done(); done != nil {
		select {
		case <-done:
			return nil, nil, nil, true
		default:
		}
	}

	cmd, err := NewShellCommand(command)
	if err != nil {
		return nil, nil, err, false
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, nil, err, false
	}

	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	parent, child := reader, writer
	switch direction {
	case PipeRead:
		cmd.Stdout = child
	case PipeWrite:
		parent, child = writer, reader
		cmd.Stdin = child
	default:
		_ = reader.Close()
		_ = writer.Close()
		return nil, nil, os.ErrInvalid, false
	}

	process, startErr := StartChildProcess(cmd)
	childCloseErr := child.Close()
	if startErr != nil {
		_ = parent.Close()
		return nil, nil, startErr, false
	}
	if childCloseErr != nil {
		_ = parent.Close()
		process.TerminateAndWait()
		return nil, nil, childCloseErr, false
	}

	if done := ctx.Done(); done != nil {
		select {
		case <-done:
			_ = parent.Close()
			process.TerminateAndWait()
			return nil, nil, nil, true
		default:
		}
	}
	return parent, process, nil, false
}

func completedProcessStatus(result ProcessResult) int {
	if WaitError(result) != nil {
		return -1
	}
	return ProcessStatus(result.State)
}

// WaitError reports only infrastructure failure. exec.Cmd.Wait returns
// ExitError for an ordinary nonzero or signalled child, so a published process
// state makes that error normal completion.
func WaitError(result ProcessResult) error {
	if result.State != nil {
		if result.WaitErr == nil {
			return nil
		}
		var exitError *exec.ExitError
		if errors.As(result.WaitErr, &exitError) {
			return nil
		}
	}
	if result.WaitErr != nil {
		return result.WaitErr
	}
	return os.ErrProcessDone
}

// StartChildProcess starts cmd and launches its single permanent reaper
// goroutine.
func StartChildProcess(cmd *exec.Cmd) (*ChildProcess, error) {
	if cmd == nil {
		return nil, os.ErrInvalid
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	process := &ChildProcess{
		process: cmd.Process,
		done:    make(chan struct{}),
	}
	go func(command *exec.Cmd) {
		process.result.WaitErr = command.Wait()
		process.result.State = command.ProcessState
		close(process.done)
	}(cmd)
	return process, nil
}

// Wait blocks until process exits or ctx is cancelled.
func (process *ChildProcess) Wait(
	ctx context.Context,
) (ProcessResult, bool) {
	if process == nil {
		return ProcessResult{}, false
	}
	if ctx == nil || ctx.Done() == nil {
		<-process.done
		return process.result, false
	}
	done := ctx.Done()
	select {
	case <-process.done:
		return process.result, false
	case <-done:
		// Completion already published wins a simultaneous cancellation.
		select {
		case <-process.done:
			return process.result, false
		default:
		}
		process.Terminate()
		<-process.done
		return process.result, true
	}
}

// Abandon terminates the command-processor root without blocking. The
// permanent waiter still reaps it after it exits.
func (process *ChildProcess) Abandon() {
	if process != nil {
		process.Terminate()
	}
}

// TerminateAndWait kills the child process and waits for the reaper goroutine.
func (process *ChildProcess) TerminateAndWait() ProcessResult {
	if process == nil {
		return ProcessResult{}
	}
	process.Terminate()
	<-process.done
	return process.result
}

// Terminate signals the child process to exit at most once.
func (process *ChildProcess) Terminate() {
	if process == nil || process.process == nil {
		return
	}
	process.terminateOnce.Do(func() {
		_ = process.process.Kill()
	})
}
