package lua

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"
)

// ErrMainThread reports an attempt to resume a State's main Thread through
// the coroutine interface.
var ErrMainThread = errors.New("lua: main thread cannot be resumed")

// ThreadStatus describes a Thread's execution state.
type ThreadStatus uint8

const (
	// ThreadReady identifies a Thread that has not started or is idle.
	ThreadReady ThreadStatus = iota
	// ThreadRunning identifies the currently executing Thread.
	ThreadRunning
	// ThreadNormal identifies a coroutine waiting for a coroutine it resumed.
	ThreadNormal
	// ThreadSuspended identifies a coroutine stopped at yield.
	ThreadSuspended
	// ThreadDead identifies a coroutine that returned or failed.
	ThreadDead
	// ThreadClosed identifies a Thread whose State has closed.
	ThreadClosed
)

// Thread is an opaque owning handle for a Lua thread.
//
// Repeated publication of the same live Lua thread returns the same handle
// pointer. Execution slots retain the compact thread directly and do not pass
// through this handle. Resume operations must be serialized with every other
// operation on the owning State.
//
// A Thread must not be copied after first use. Retain and pass its pointer.
type Thread hostToken

// NewThread constructs a suspended coroutine whose first resume invokes
// callable.
//
// Callable may be a Function or a value with a Function-valued __call
// metamethod. It must belong to state. Construction does not execute Lua.
// The new Thread inherits the creating Thread's global-environment pointer;
// later pointer replacement on either Thread is isolated.
// Lua's coroutine.create is intentionally narrower and accepts only Lua
// Functions, as required by Lua 5.1.
func (state *State) NewThread(callable Value) (*Thread, error) {
	if err := state.checkOpen(); err != nil {
		return nil, err
	}
	if err := state.runtime.accept(callable); err != nil {
		return nil, err
	}
	compact := slotFromValue(callable)
	if err := state.validateThreadCallable(compact); err != nil {
		return nil, err
	}
	compact = state.runtime.importAcceptedSlot(compact)
	thread := state.constructThread(compact)
	runtime.KeepAlive(callable)
	return thread.owningHandle(), nil
}

// Resume starts or continues a suspended coroutine.
//
// On a yield, status is ThreadSuspended and results are the yielded values.
// On a final return, status is ThreadDead and results are the function's
// return values. An execution failure also leaves the coroutine dead and is
// returned as *Error. ExitError asks the embedding host to apply its own
// lifecycle policy and is never converted to an ordinary coroutine result.
// The returned slice and Values are owned by the caller.
func (thread *Thread) Resume(
	arguments ...Value,
) (results []Value, status ThreadStatus, err error) {
	object := thread.runtimeObject()
	if object == nil {
		return nil, ThreadClosed, ErrClosed
	}
	run, err := object.resumeExternal(resumeArguments{values: arguments})
	if err != nil {
		status := object.currentStatus()
		exposed := exposeLuaError(err)
		runtime.KeepAlive(thread)
		return nil, status, exposed
	}
	defer run.release()
	if run.failure != nil {
		failure := run.failure.exposeValue()
		runtime.KeepAlive(thread)
		return nil, run.status, failure
	}
	if run.count == 0 {
		runtime.KeepAlive(thread)
		return nil, run.status, nil
	}
	results = make([]Value, run.count)
	for index := range results {
		results[index] = run.thread.values[run.first+index].owningValue()
	}
	runtime.KeepAlive(thread)
	return results, run.status, nil
}

// ResumeInto starts or continues a suspended coroutine and writes its yielded
// or returned values into destination.
//
// Arguments are copied before execution, so arguments and destination may
// overlap. If destination is too short, count reports the required size and
// the coroutine has already yielded or returned, but destination is unchanged.
// The call may be retried only by resuming from the coroutine's new status,
// not by repeating the completed transition.
func (thread *Thread) ResumeInto(
	arguments []Value,
	destination []Value,
) (count int, status ThreadStatus, err error) {
	object := thread.runtimeObject()
	if object == nil {
		return 0, ThreadClosed, ErrClosed
	}
	run, err := object.resumeExternal(resumeArguments{values: arguments})
	if err != nil {
		status := object.currentStatus()
		exposed := exposeLuaError(err)
		runtime.KeepAlive(thread)
		return 0, status, exposed
	}
	defer run.release()
	if run.failure != nil {
		failure := run.failure.exposeValue()
		runtime.KeepAlive(thread)
		return 0, run.status, failure
	}
	if run.count > len(destination) {
		failure := newResultCapacityError(
			run.thread.values[run.first:run.first+run.count],
			len(destination),
		)
		runtime.KeepAlive(thread)
		return run.count, run.status, failure
	}
	for index := 0; index < run.count; index++ {
		destination[index] =
			run.thread.values[run.first+index].owningValue()
	}
	runtime.KeepAlive(thread)
	return run.count, run.status, nil
}

// Value returns the owning Lua value for thread.
func (thread *Thread) Value() Value {
	token := thread.token()
	if token == nil ||
		token.owner == nil ||
		token.object == nil ||
		token.kind != ThreadKind {
		return Value{}
	}
	value := Value{ref: unsafe.Pointer(token), bits: uint64(ThreadKind)}
	runtime.KeepAlive(thread)
	return value
}

// State returns the State that owns thread.
func (thread *Thread) State() *State {
	object := thread.runtimeObject()
	if object == nil {
		return nil
	}
	state := object.state
	runtime.KeepAlive(thread)
	return state
}

// Status returns thread's current status.
func (thread *Thread) Status() ThreadStatus {
	object := thread.runtimeObject()
	if object == nil {
		return ThreadClosed
	}
	status := object.currentStatus()
	runtime.KeepAlive(thread)
	return status
}

// IsMain reports whether thread is its State's main thread.
func (thread *Thread) IsMain() bool {
	object := thread.runtimeObject()
	if object == nil {
		return false
	}
	main := object.isMain()
	runtime.KeepAlive(thread)
	return main
}

func (state *State) newThreadObject(callable slot) (*threadObject, error) {
	if err := state.checkOpen(); err != nil {
		return nil, err
	}
	if err := state.runtime.acceptSlot(callable); err != nil {
		return nil, err
	}
	if err := state.validateThreadCallable(callable); err != nil {
		return nil, err
	}
	return state.constructThread(callable), nil
}

func (state *State) validateThreadCallable(callable slot) error {
	parent := state.currentThread()
	if _, direct := functionSlot(callable); !direct &&
		callMetamethodFunction(parent, callable) == nil {
		message := fmt.Sprintf(
			"attempt to call a %s value",
			callable.kind(),
		)
		return newCoroutineFailure(state, message)
	}
	return nil
}

func (state *State) constructThread(callable slot) *threadObject {
	parent := state.currentThread()
	capacity := 16
	if capacity > state.options.MaxValues {
		capacity = state.options.MaxValues
	}
	thread := &threadObject{
		state:   state,
		globals: parent.globals,
		values:  make([]slot, 1, capacity),
		top:     1,
		status:  ThreadSuspended,
	}
	writeSlot(&thread.values[0], callable)
	state.registerThread(thread)
	return thread
}

type resumeArguments struct {
	values  []Value
	compact []slot
}

func (arguments resumeArguments) count() int {
	if len(arguments.values) != 0 && len(arguments.compact) != 0 {
		panic("lua: mixed coroutine argument representations")
	}
	if arguments.compact != nil {
		return len(arguments.compact)
	}
	return len(arguments.values)
}

func (arguments resumeArguments) copyTo(
	owner *runtimeState,
	destination []slot,
	count int,
) {
	if count < 0 || count > arguments.count() || count > len(destination) {
		panic("lua: invalid coroutine argument copy")
	}
	if arguments.compact != nil {
		copy(destination[:count], arguments.compact[:count])
		return
	}
	for index := 0; index < count; index++ {
		writeSlot(
			&destination[index],
			owner.importAcceptedSlot(
				slotFromValue(arguments.values[index]),
			),
		)
	}
}

type threadResumeResult struct {
	thread  *threadObject
	failure *Error
	first   int
	count   int
	status  ThreadStatus
}

func (result *threadResumeResult) release() {
	if result == nil || result.thread == nil || result.failure != nil {
		return
	}
	thread := result.thread
	thread.clearInactive(result.first, result.first+result.count)
	switch result.status {
	case ThreadSuspended:
		frame := thread.frames[len(thread.frames)-1]
		thread.top = result.first
		thread.frameExtent = int(frame.callerExtent)
	case ThreadDead:
		thread.values = nil
		thread.frames = nil
		thread.continuations = nil
		thread.top = 0
		thread.frameExtent = 0
	default:
		panic("lua: invalid coroutine result status")
	}
	result.thread = nil
}

func (thread *threadObject) resumeExternal(
	arguments resumeArguments,
) (threadResumeResult, error) {
	if thread == nil ||
		thread.owner == nil ||
		thread.state == nil ||
		thread.owner.closed.Load() {
		return threadResumeResult{}, ErrClosed
	}
	if thread.isMain() {
		return threadResumeResult{}, ErrMainThread
	}
	state := thread.state
	if state.active != nil {
		return threadResumeResult{}, ErrRunning
	}
	if state.execution.failure != nil ||
		state.execution.pendingExit != nil ||
		thread.contextBudget != 0 {
		panic("lua: idle coroutine state retains execution context")
	}
	if arguments.compact != nil {
		panic("lua: compact arguments at public coroutine boundary")
	}
	for _, argument := range arguments.values {
		if err := thread.owner.accept(argument); err != nil {
			return threadResumeResult{}, err
		}
	}
	if failure := state.admitExecutionContext(); failure != nil {
		return threadResumeResult{
			thread:  thread,
			failure: failure,
			status:  thread.status,
		}, nil
	}
	// The installed context guards host-resumed threads too. The budget is
	// zeroed on exit unconditionally so a suspended thread never retains
	// one.
	if state.ambientDone != nil {
		thread.resetContextBudget()
	}
	defer func() {
		thread.contextBudget = 0
		state.endExecution()
	}()
	return resumeThread(nil, thread, arguments), nil
}

func resumeThread(
	caller *threadObject,
	thread *threadObject,
	arguments resumeArguments,
) threadResumeResult {
	if thread == nil ||
		thread.owner == nil ||
		thread.state == nil ||
		thread.owner.closed.Load() {
		panic("lua: invalid internal coroutine resume")
	}
	state := thread.state
	if caller == nil {
		if state.active != nil {
			panic("lua: external coroutine resume while state is active")
		}
	} else {
		if caller == thread {
			return threadResumeResult{
				thread: thread,
				failure: newCoroutineFailure(
					state,
					"cannot resume running coroutine",
				),
				status: thread.status,
			}
		}
		if caller.owner != thread.owner ||
			caller.state != state ||
			state.active != caller ||
			caller.status != ThreadRunning {
			panic("lua: invalid internal coroutine caller")
		}
	}
	if thread.status != ThreadSuspended {
		return threadResumeResult{
			thread: thread,
			failure: newCoroutineFailure(
				state,
				fmt.Sprintf(
					"cannot resume %s coroutine",
					coroutineStatusName(caller, thread),
				),
			),
			status: thread.status,
		}
	}
	if failure := thread.preflightResume(arguments.count()); failure != nil {
		return threadResumeResult{
			thread:  thread,
			failure: failure,
			status:  thread.status,
		}
	}
	previousActive := state.active
	previousLimits := state.limits
	if caller != nil {
		caller.status = ThreadNormal
	}
	state.active = thread
	state.limits = resourceLimits{
		values: state.options.MaxValues,
		frames: state.options.MaxFrames,
	}
	thread.status = ThreadRunning
	// A coroutine resumed from Lua inherits the State's guards, so the
	// context is armed on the child as well; without this a script could
	// escape one by looping inside a coroutine.
	guardedChild := caller != nil && state.ambientDone != nil
	if guardedChild {
		thread.resetContextBudget()
	}
	finished := false
	defer func() {
		if !finished {
			thread.discardCoroutineExecution()
			thread.status = ThreadDead
		}
		state.limits = previousLimits
		state.active = previousActive
		// Unconditional: an interrupt installed by a callback inside this
		// child armed its budget after guardedChild was computed, and a
		// suspended thread must never retain one — the external resume
		// paths treat a leftover budget as corrupted execution state.
		thread.contextBudget = 0
		if caller != nil {
			caller.status = ThreadRunning
		}
	}()

	var failure *Error
	if len(thread.frames) == 0 {
		failure = thread.startCoroutine(arguments)
	} else {
		failure = thread.continueCoroutine(arguments)
	}
	if failure != nil {
		positionExecutionFailure(thread, failure)
		finalizeExecutionFailure(thread, 0, failure)
		thread.discardCoroutineExecution()
		thread.status = ThreadDead
		finished = true
		return threadResumeResult{
			thread:  thread,
			failure: failure,
			status:  ThreadDead,
		}
	}

	execution := execute(thread, 0)
	switch execution.kind {
	case executionYielded:
		if thread.status != ThreadSuspended ||
			len(thread.frames) == 0 ||
			thread.frames[len(thread.frames)-1].function.prototype != nil ||
			len(thread.continuations) != 0 ||
			thread.activeNativeToken != 0 ||
			thread.nativeCallDepth != 0 {
			panic("lua: invalid suspended coroutine state")
		}
		first := int(thread.frames[len(thread.frames)-1].resultBase)
		if first < 0 || first > thread.top {
			panic("lua: invalid coroutine yield window")
		}
		finished = true
		return threadResumeResult{
			thread: thread,
			first:  first,
			count:  thread.top - first,
			status: ThreadSuspended,
		}
	case executionReturned:
		if len(thread.frames) != 0 ||
			len(thread.continuations) != 0 ||
			thread.openUpvalues != nil ||
			thread.frameExtent != 0 {
			panic("lua: returned coroutine retained execution state")
		}
		thread.status = ThreadDead
		finished = true
		return threadResumeResult{
			thread: thread,
			first:  0,
			count:  thread.top,
			status: ThreadDead,
		}
	case executionFailed:
		thread.discardCoroutineExecution()
		thread.status = ThreadDead
		finished = true
		return threadResumeResult{
			thread:  thread,
			failure: execution.err,
			status:  ThreadDead,
		}
	default:
		panic("lua: invalid coroutine execution result")
	}
}

func (thread *threadObject) preflightResume(argumentCount int) *Error {
	if argumentCount < 0 {
		panic("lua: negative coroutine argument count")
	}
	base := 1
	required := base + argumentCount
	if len(thread.frames) != 0 {
		frame := thread.frames[len(thread.frames)-1]
		if frame.function == nil || frame.function.prototype != nil {
			panic("lua: suspended coroutine has no native yield activation")
		}
		base = int(frame.resultBase)
		outputCount := argumentCount
		if wanted := int(frame.wantedResults); wanted != allResults {
			outputCount = wanted
		}
		required = base + outputCount
	}
	if base < 0 ||
		required < base ||
		required > thread.state.options.MaxValues ||
		uint64(required) > uint64(^uint32(0)) {
		return newResourceError("too many arguments to resume")
	}
	return nil
}

func (thread *threadObject) startCoroutine(arguments resumeArguments) *Error {
	if thread.top != 1 || thread.frameExtent != 0 {
		panic("lua: invalid initial coroutine stack")
	}
	argumentCount := arguments.count()
	required := 1 + argumentCount
	thread.reserveValues(required)
	arguments.copyTo(
		thread.owner,
		thread.values[1:required],
		argumentCount,
	)
	thread.top = required

	callable := thread.values[0]
	if function, direct := functionSlot(callable); direct {
		return thread.pushFunctionCall(
			function,
			0,
			argumentCount,
			allResults,
		)
	}
	if function := callMetamethodFunction(thread, callable); function != nil {
		return thread.pushFunctionMetamethodCall(
			function,
			0,
			argumentCount,
			allResults,
		)
	}
	message := fmt.Sprintf(
		"attempt to call a %s value",
		callable.kind(),
	)
	return newCoroutineFailure(thread.state, message)
}

func (thread *threadObject) continueCoroutine(arguments resumeArguments) *Error {
	frame := &thread.frames[len(thread.frames)-1]
	if frame.function == nil || frame.function.prototype != nil {
		panic("lua: coroutine did not suspend in a native activation")
	}
	resultBase := int(frame.resultBase)
	supplied := arguments.count()
	outputCount := supplied
	if wanted := int(frame.wantedResults); wanted != allResults {
		outputCount = wanted
	}
	required := resultBase + outputCount
	thread.reserveValues(required)
	copied := supplied
	if copied > outputCount {
		copied = outputCount
	}
	arguments.copyTo(
		thread.owner,
		thread.values[resultBase:resultBase+copied],
		copied,
	)
	thread.fillNil(resultBase+copied, resultBase+outputCount)
	thread.finishNativeCall(outputCount)
	return nil
}

func (thread *threadObject) discardCoroutineExecution() {
	previousExtent := thread.liveValueExtent()
	if len(thread.frames) != 0 {
		thread.unwindCalls(0)
	}
	thread.closeUpvalues(0)
	for index := range thread.frames {
		thread.frames[index] = activation{}
	}
	thread.frames = thread.frames[:0]
	for index := range thread.continuations {
		thread.continuations[index] = executionContinuation{}
	}
	thread.continuations = thread.continuations[:0]
	thread.top = 0
	thread.frameExtent = 0
	thread.activeNativeToken = 0
	thread.nativeCallDepth = 0
	thread.errorHandlerDepth = 0
	thread.clearInactive(0, previousExtent)
	thread.values = nil
	thread.frames = nil
	thread.continuations = nil
}

func coroutineStatusName(current, thread *threadObject) string {
	if thread == current || thread.status == ThreadRunning {
		return "running"
	}
	switch thread.status {
	case ThreadNormal:
		return "normal"
	case ThreadSuspended:
		return "suspended"
	case ThreadReady:
		if thread.isMain() {
			return "dead"
		}
		return "suspended"
	default:
		return "dead"
	}
}

func newCoroutineFailure(state *State, message string) *Error {
	return &Error{
		value:       state.String(message),
		description: message,
		category:    RuntimeError,
	}
}

type threadObject struct {
	objectHeader
	state             *State
	globals           *tableObject
	values            []slot
	frames            []activation
	continuations     []executionContinuation
	openUpvalues      *upvalue
	top               int
	frameExtent       int
	activeNativeToken uint64
	nativeCallDepth   uint16
	errorHandlerDepth uint16
	contextBudget     uint16
	status            ThreadStatus
	flags             threadFlags
}

func (thread *Thread) token() *hostToken {
	return (*hostToken)(thread)
}

func (thread *Thread) runtimeObject() *threadObject {
	token := thread.token()
	if token == nil ||
		token.kind != ThreadKind ||
		token.object == nil {
		return nil
	}
	return (*threadObject)(token.object)
}

func (thread *threadObject) owningHandle() *Thread {
	if thread == nil {
		return nil
	}
	token := thread.objectHeader.owningToken(
		ThreadKind,
		unsafe.Pointer(thread),
	)
	return (*Thread)(token)
}

func (thread *threadObject) owningValue() Value {
	handle := thread.owningHandle()
	return handle.Value()
}

func slotFromThreadObject(thread *threadObject) slot {
	if thread == nil || thread.owner == nil {
		panic("lua: invalid canonical thread")
	}
	return objectSlot(ThreadKind, unsafe.Pointer(thread))
}

func threadObjectFromSlot(value slot) *threadObject {
	if !value.isThread() {
		panic("lua: slot is not a thread")
	}
	return (*threadObject)(value.ref)
}

func threadHandleFromSlot(value slot) *Thread {
	return threadObjectFromSlot(value).owningHandle()
}

func (thread *threadObject) currentStatus() ThreadStatus {
	if thread == nil ||
		thread.owner == nil ||
		thread.owner.closed.Load() {
		return ThreadClosed
	}
	return thread.status
}
