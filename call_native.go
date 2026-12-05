package lua

import "errors"

// Call invokes callable synchronously and in protected mode on the Thread
// executing frame.
//
// Callable may be a Function or a value with a Function-valued __call
// metamethod. Results are owning Values and remain valid after this callback
// returns. Invalid or foreign inputs are rejected before Lua executes.
// Execution failures are returned as *Error, and Lua-visible side effects are
// not rolled back. ExitError is terminal for the enclosing public execution:
// after a nested call observes one, later Call, Index, or SetIndex operations
// return that first request and a callback's ordinary Outcome cannot suppress
// it.
//
// A Go panic from the nested call propagates after the outer Frame is
// restored. A yield on this same Thread returns Lua 5.1's illegal-yield error;
// a separate child coroutine resumed by the call may yield normally.
//
// The borrowed Frame remains valid after Call returns. It must not be used
// concurrently or from a callback entered by this call.
func (frame Frame) Call(
	callable Value,
	arguments ...Value,
) ([]Value, error) {
	results, _, err := frame.callNested(
		callable,
		arguments,
		nil,
		true,
		allResults,
	)
	return results, err
}

// CallN invokes callable like Call and applies Lua's fixed-result adjustment.
//
// Exactly resultCount owning Values are returned. Missing results are padded
// with Nil and extra results are discarded. A zero resultCount executes the
// call and returns a nil slice. An unsupported resultCount returns
// ErrInvalidResultCount before Lua executes. The borrowed Frame remains valid
// after return.
func (frame Frame) CallN(
	callable Value,
	resultCount int,
	arguments ...Value,
) ([]Value, error) {
	thread, err := frame.prepareNestedCall(callable, arguments)
	if err != nil {
		return nil, err
	}
	if err := validateFixedResultCount(resultCount); err != nil {
		return nil, err
	}
	results, _, err := frame.runNestedCall(
		thread,
		callable,
		arguments,
		nil,
		true,
		resultCount,
	)
	return results, err
}

// CallOne invokes callable like Call and applies Lua's one-result adjustment.
// A call with no results returns Nil; extra results are discarded.
func (frame Frame) CallOne(
	callable Value,
	arguments ...Value,
) (Value, error) {
	var destination [1]Value
	_, _, err := frame.callNested(
		callable,
		arguments,
		destination[:],
		false,
		1,
	)
	if err != nil {
		return Value{}, err
	}
	return destination[0], nil
}

// CallDiscard invokes callable like Call and discards all results.
func (frame Frame) CallDiscard(
	callable Value,
	arguments ...Value,
) error {
	_, _, err := frame.callNested(
		callable,
		arguments,
		nil,
		false,
		0,
	)
	return err
}

// CallInto invokes callable synchronously and in protected mode, writing its
// results into destination.
//
// Arguments are staged before execution, so arguments and destination may
// overlap. On success, count entries are written and the destination tail is
// unchanged. On an execution failure or input error, destination is unchanged
// and count is zero. If Lua produces more than len(destination) results, count
// is the required size and a *ResultCapacityError is returned; destination is
// unchanged, but Lua side effects have already occurred.
//
// CallInto otherwise follows Call. When the target itself does not allocate, a
// warm call with sufficient internal capacity and caller-provided result
// storage adds no boundary allocation. The borrowed Frame remains valid after
// return.
func (frame Frame) CallInto(
	callable Value,
	arguments []Value,
	destination []Value,
) (count int, err error) {
	_, count, err = frame.callNested(
		callable,
		arguments,
		destination,
		false,
		allResults,
	)
	return count, err
}

// callCompactOne invokes callable with compact arguments and keeps exactly one
// compact result. It is the shared internal seam for library callbacks and
// comparisons; neither arguments nor the result materialize owning Values.
func (frame Frame) callCompactOne(
	callable slot,
	arguments []slot,
) (slot, *Error) {
	return frame.callCompactFixed(callable, arguments, 1, 0)
}

func (frame Frame) callBoundaryCompactOne(
	callable slot,
	arguments []slot,
	admission uint64,
) (slot, *Error) {
	return frame.callCompactFixed(callable, arguments, 1, admission)
}

// callCompactNone invokes callable with compact arguments and discards every
// result. It is the internal lua_call(..., 0) seam for library callbacks and
// metamethods.
func (frame Frame) callCompactNone(
	callable slot,
	arguments []slot,
) *Error {
	_, failure := frame.callCompactFixed(callable, arguments, 0, 0)
	return failure
}

func (frame Frame) callBoundaryCompactNone(
	callable slot,
	arguments []slot,
	admission uint64,
) *Error {
	_, failure := frame.callCompactFixed(
		callable,
		arguments,
		0,
		admission,
	)
	return failure
}

func (frame Frame) callCompactFixed(
	callable slot,
	arguments []slot,
	wantedResults int,
	admission uint64,
) (slot, *Error) {
	if wantedResults < 0 || wantedResults > 1 {
		panic("lua: compact fixed call requires zero or one result")
	}
	thread := frame.thread
	checkpoint := captureExecutionCheckpoint(frame)
	restored := false
	defer func() {
		if !restored {
			checkpoint.restore(thread, true)
		}
	}()

	resultBase, failure := startStagedCall(
		thread,
		callable,
		callArguments{
			compact:   arguments,
			admission: admission,
		},
		wantedResults,
	)
	if failure == nil {
		var count int
		count, failure = checkpoint.drive(thread, resultBase)
		if failure == nil {
			if count != wantedResults {
				panic("lua: compact call returned an invalid result count")
			}
			value := nilSlot
			if count == 1 {
				value = thread.values[resultBase]
			}
			checkpoint.restore(thread, true)
			restored = true
			return value, nil
		}
		snapshotExecutionFailure(thread, checkpoint.frameDepth, failure)
	}

	checkpoint.restore(thread, true)
	restored = true
	return nilSlot, failure
}

// callCompactAllAndReturn invokes callable with compact arguments and returns
// every result directly from the current native activation. It is the
// allocation-free lua_call(..., LUA_MULTRET) seam used by library functions
// such as dofile.
func (frame Frame) callCompactAllAndReturn(
	callable slot,
	arguments []slot,
) Outcome {
	thread := frame.thread
	checkpoint := captureExecutionCheckpoint(frame)
	restored := false
	defer func() {
		if !restored {
			checkpoint.restore(thread, true)
		}
	}()

	resultBase, failure := startStagedCall(
		thread,
		callable,
		callArguments{compact: arguments},
		allResults,
	)
	if failure == nil {
		var count int
		count, failure = checkpoint.drive(thread, resultBase)
		if failure == nil {
			previousExtent := checkpoint.restore(thread, false)
			restored = true
			return frame.returnScratchValues(resultBase, count, checkpoint.liveExtent, previousExtent)
		}
		snapshotExecutionFailure(thread, checkpoint.frameDepth, failure)
	}

	checkpoint.restore(thread, true)
	restored = true
	return frame.sealError(failure)
}

func (frame Frame) returnScratchValues(
	firstResult int,
	resultCount int,
	scratchBase int,
	previousExtent int,
) Outcome {
	call := frame.activation()
	if resultCount < 0 {
		frame.thread.clearInactive(scratchBase, previousExtent)
		return frame.sealError(newResourceError("value stack index overflow"))
	}
	outputCount, failure := frame.prepareResults(call, resultCount)
	if failure != nil {
		frame.thread.clearInactive(scratchBase, previousExtent)
		return frame.sealError(failure)
	}

	resultBase := int(call.resultBase)
	copied := resultCount
	if copied > outputCount {
		copied = outputCount
	}
	copy(
		frame.thread.values[resultBase:resultBase+copied],
		frame.thread.values[firstResult:firstResult+copied],
	)
	frame.thread.fillNil(
		resultBase+copied,
		resultBase+outputCount,
	)

	clearFrom := scratchBase
	if resultEnd := resultBase + outputCount; resultEnd > clearFrom {
		clearFrom = resultEnd
	}
	frame.thread.clearInactive(clearFrom, previousExtent)
	return frame.sealReturn(outputCount)
}

func (frame Frame) callNested(
	callable Value,
	arguments []Value,
	destination []Value,
	allocateResults bool,
	wantedResults int,
) (owned []Value, count int, err error) {
	thread, err := frame.prepareNestedCall(callable, arguments)
	if err != nil {
		return nil, 0, err
	}
	return frame.runNestedCall(
		thread,
		callable,
		arguments,
		destination,
		allocateResults,
		wantedResults,
	)
}

func (frame Frame) prepareNestedCall(
	callable Value,
	arguments []Value,
) (*threadObject, error) {
	frame.activation()
	thread := frame.thread
	if failure := thread.state.execution.pendingExit; failure != nil {
		return nil, failure
	}
	if err := thread.owner.accept(callable); err != nil {
		return nil, err
	}
	for _, argument := range arguments {
		if err := thread.owner.accept(argument); err != nil {
			return nil, err
		}
	}
	return thread, nil
}

func (frame Frame) runNestedCall(
	thread *threadObject,
	callable Value,
	arguments []Value,
	destination []Value,
	allocateResults bool,
	wantedResults int,
) (owned []Value, count int, err error) {
	checkpoint := captureExecutionCheckpoint(frame)
	restored := false
	defer func() {
		if !restored {
			checkpoint.restore(thread, true)
		}
	}()

	resultBase, failure := startStagedCall(
		thread,
		slotFromValue(callable),
		callArguments{
			owning:    arguments,
			admission: callCallableAdmission,
		},
		wantedResults,
	)
	if failure == nil {
		count, failure = checkpoint.drive(thread, resultBase)
		if failure != nil {
			snapshotExecutionFailure(thread, checkpoint.frameDepth, failure)
		}
	}

	if failure != nil {
		checkpoint.restore(thread, true)
		restored = true
		return nil, 0, failure.exposeValue()
	}

	if allocateResults {
		if count != 0 {
			owned = make([]Value, count)
			for index := range owned {
				owned[index] =
					thread.values[resultBase+index].owningValue()
			}
		}
	} else {
		if count > len(destination) {
			capacityError := newResultCapacityError(
				thread.values[resultBase:resultBase+count],
				len(destination),
			)
			checkpoint.restore(thread, true)
			restored = true
			return nil, count, capacityError
		}
		for index := 0; index < count; index++ {
			destination[index] =
				thread.values[resultBase+index].owningValue()
		}
	}

	checkpoint.restore(thread, true)
	restored = true
	return owned, count, nil
}

func (frame Frame) raiseError(err error) Outcome {
	frame.activation()
	if err == nil {
		panic("lua: nil Go error")
	}
	var failure *Error
	if errors.As(err, &failure) {
		return frame.reraise(failure)
	}
	message := err.Error()
	return frame.sealError(&Error{
		value:       frame.thread.state.String(message),
		description: message,
		category:    RuntimeError,
		cause:       err,
	})
}

func (frame Frame) reraise(failure *Error) Outcome {
	frame.activation()
	value, valid := failure.valueSlot()
	if !valid {
		panic("lua: invalid Lua error")
	}
	if err := frame.thread.owner.acceptSlot(value); err != nil {
		panic(err)
	}

	propagated := *failure
	propagated.traceback = append([]TraceFrame(nil), failure.traceback...)
	return frame.sealError(&propagated)
}
