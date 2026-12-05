package lua

import (
	"math"
	"unsafe"
)

const (
	allResults      = -1
	maxFixedResults = int(^uint32(0) >> 1)
)

// activation is the complete persistent state of one call. The executor
// keeps its hot program counter, base, code, and constants in local variables
// and publishes them here only at call, return, yield, and error seams.
type activation struct {
	function      *functionObject
	base          uint32
	resultBase    uint32
	pc            uint32
	tailCalls     uint32
	callerExtent  uint32
	wantedResults int32
}

func (frame activation) varargCount() int {
	return int(frame.base) -
		int(frame.resultBase) -
		1 -
		int(frame.function.prototype.parameters)
}

type callLayout struct {
	base          int
	resultBase    int
	frameEnd      int
	required      int
	argumentCount int
	wantedResults int
}

func (thread *threadObject) pushFunctionCall(
	function *functionObject,
	resultBase int,
	argumentCount int,
	wantedResults int,
) *Error {
	if len(thread.frames) >= thread.frameLimit() {
		return newResourceError("stack overflow")
	}
	layout, resourceError := thread.planFunctionCall(
		function,
		resultBase,
		resultBase,
		argumentCount,
		wantedResults,
	)
	if resourceError != nil {
		return resourceError
	}

	thread.reserveValues(layout.required)
	thread.reserveFrames(len(thread.frames) + 1)
	oldExtent := thread.liveValueExtent()
	thread.commitFunctionCall(function, layout, oldExtent)
	return nil
}

func (thread *threadObject) pushFunctionMetamethodCall(
	function *functionObject,
	callBase int,
	argumentCount int,
	wantedResults int,
) *Error {
	if len(thread.frames) >= thread.frameLimit() {
		return newResourceError("stack overflow")
	}
	thread.checkFunctionCallWindow(
		function,
		callBase,
		argumentCount,
		wantedResults,
	)
	if argumentCount == int(^uint(0)>>1) {
		return newResourceError("value stack index overflow")
	}
	layout, resourceError := thread.planFunctionCallLayout(
		function,
		callBase,
		argumentCount+1,
		wantedResults,
	)
	if resourceError != nil {
		return resourceError
	}

	thread.reserveValues(layout.required)
	thread.reserveFrames(len(thread.frames) + 1)
	oldExtent := thread.liveValueExtent()
	thread.insertCallMetamethod(function, callBase, argumentCount)
	thread.commitFunctionCall(function, layout, oldExtent)
	return nil
}

func (thread *threadObject) commitFunctionCall(
	function *functionObject,
	layout callLayout,
	oldExtent int,
) {
	thread.setupFunctionCall(function, layout)
	thread.publishFunctionCall(
		function,
		layout.base,
		layout.resultBase,
		layout.frameEnd,
		layout.wantedResults,
	)
	thread.clearDeadSuffix(oldExtent)
}

func (thread *threadObject) publishFunctionCall(
	function *functionObject,
	base int,
	resultBase int,
	frameEnd int,
	wantedResults int,
) {
	frameIndex := len(thread.frames)
	thread.frames = thread.frames[:frameIndex+1]
	// Field stores avoid building the record in a temporary and copying it
	// with wide loads that cannot forward from the narrower pending stores.
	frame := &thread.frames[frameIndex]
	frame.function = function
	frame.base = uint32(base)
	frame.resultBase = uint32(resultBase)
	frame.pc = 0
	frame.tailCalls = 0
	frame.callerExtent = uint32(thread.frameExtent)
	frame.wantedResults = int32(wantedResults)
	thread.top = frameEnd
	if frameEnd > thread.frameExtent {
		thread.frameExtent = frameEnd
	}
}

func (thread *threadObject) replaceFunctionCall(
	function *functionObject,
	callBase int,
	argumentCount int,
) *Error {
	if len(thread.frames) == 0 {
		panic("lua: tail call without an activation")
	}
	index := len(thread.frames) - 1
	current := thread.frames[index]
	layout, resourceError := thread.planFunctionCall(
		function,
		callBase,
		int(current.resultBase),
		argumentCount,
		int(current.wantedResults),
	)
	if resourceError != nil {
		return resourceError
	}

	thread.reserveValues(layout.required)
	oldExtent := thread.liveValueExtent()
	thread.commitTailCall(
		function,
		callBase,
		argumentCount,
		layout,
		oldExtent,
	)
	return nil
}

func (thread *threadObject) replaceFunctionMetamethodCall(
	function *functionObject,
	callBase int,
	argumentCount int,
) *Error {
	if len(thread.frames) == 0 {
		panic("lua: tail call without an activation")
	}
	current := thread.frames[len(thread.frames)-1]
	thread.checkFunctionCallWindow(
		function,
		callBase,
		argumentCount,
		int(current.wantedResults),
	)
	if argumentCount == int(^uint(0)>>1) {
		return newResourceError("value stack index overflow")
	}
	layout, resourceError := thread.planFunctionCallLayout(
		function,
		int(current.resultBase),
		argumentCount+1,
		int(current.wantedResults),
	)
	if resourceError != nil {
		return resourceError
	}

	thread.reserveValues(layout.required)
	oldExtent := thread.liveValueExtent()
	// The source window may fill the stack even though the replacement fits.
	// Close captured locals before moving the receiver and arguments directly
	// into the reserved tail window, without growing the source window.
	thread.closeUpvalues(int(current.base))
	copy(
		thread.values[layout.resultBase+1:layout.resultBase+argumentCount+2],
		thread.values[callBase:callBase+argumentCount+1],
	)
	writeSlot(&thread.values[layout.resultBase], slotFromFunctionObject(function))
	thread.commitTailCall(
		function,
		layout.resultBase,
		argumentCount+1,
		layout,
		oldExtent,
	)
	return nil
}

func (thread *threadObject) commitTailCall(
	function *functionObject,
	callBase int,
	argumentCount int,
	layout callLayout,
	oldExtent int,
) {
	index := len(thread.frames) - 1
	current := thread.frames[index]
	thread.closeUpvalues(int(current.base))

	valueCount := argumentCount + 1
	copy(
		thread.values[layout.resultBase:layout.resultBase+valueCount],
		thread.values[callBase:callBase+valueCount],
	)
	thread.setupFunctionCall(function, layout)

	thread.frames[index] = activation{
		function:      function,
		base:          uint32(layout.base),
		resultBase:    current.resultBase,
		tailCalls:     saturatedIncrement(current.tailCalls),
		callerExtent:  current.callerExtent,
		wantedResults: current.wantedResults,
	}
	thread.top = layout.frameEnd
	thread.frameExtent = int(current.callerExtent)
	if layout.frameEnd > thread.frameExtent {
		thread.frameExtent = layout.frameEnd
	}
	thread.clearDeadSuffix(oldExtent)
}

func (thread *threadObject) finishLuaCall(firstResult, resultCount int) {
	if len(thread.frames) == 0 {
		panic("lua: return without an activation")
	}
	if firstResult < 0 ||
		resultCount < 0 ||
		firstResult > len(thread.values) ||
		resultCount > len(thread.values)-firstResult {
		panic("lua: return result range is outside the value stack")
	}

	frameIndex := len(thread.frames) - 1
	frame := thread.frames[frameIndex]
	resultBase := int(frame.resultBase)
	wanted := int(frame.wantedResults)
	outputCount := resultCount
	if wanted != allResults {
		outputCount = wanted
	}
	if outputCount < 0 ||
		resultBase > len(thread.values) ||
		outputCount > len(thread.values)-resultBase {
		panic("lua: adjusted result range is outside the value stack")
	}

	newTop := resultBase + outputCount
	if wanted != allResults && frameIndex != 0 {
		caller := thread.frames[frameIndex-1]
		if prototype := caller.function.prototype; prototype != nil {
			newTop = int(caller.base) + int(prototype.registers)
		}
	}
	thread.completeLuaReturn(
		firstResult,
		resultCount,
		outputCount,
		newTop,
	)
}

// finishNativeCall publishes results already written at resultBase by a
// terminal Frame method and removes the native activation.
func (thread *threadObject) finishNativeCall(outputCount int) {
	if len(thread.frames) == 0 {
		panic("lua: native return without an activation")
	}
	frameIndex := len(thread.frames) - 1
	frame := thread.frames[frameIndex]
	if frame.function == nil ||
		frame.function.prototype != nil ||
		outputCount < 0 {
		panic("lua: invalid native return")
	}
	wanted := int(frame.wantedResults)
	if wanted != allResults && outputCount != wanted {
		panic("lua: native return count was not adjusted")
	}
	resultBase := int(frame.resultBase)
	if resultBase < 0 ||
		resultBase > len(thread.values) ||
		outputCount > len(thread.values)-resultBase {
		panic("lua: native return range is outside the value stack")
	}

	oldExtent := thread.liveValueExtent()
	thread.frames[frameIndex] = activation{}
	thread.frames = thread.frames[:frameIndex]
	thread.frameExtent = int(frame.callerExtent)

	newTop := resultBase + outputCount
	if wanted != allResults && frameIndex != 0 {
		caller := thread.frames[frameIndex-1]
		if prototype := caller.function.prototype; prototype != nil {
			newTop = int(caller.base) + int(prototype.registers)
		}
	}
	thread.top = newTop
	thread.clearDeadSuffix(oldExtent)
}

func (thread *threadObject) unwindCalls(stopDepth int) {
	if stopDepth < 0 || stopDepth > len(thread.frames) {
		panic("lua: invalid call unwind depth")
	}
	if stopDepth == len(thread.frames) {
		return
	}

	oldExtent := thread.liveValueExtent()
	frameExtent := int(thread.frames[stopDepth].callerExtent)
	top := frameExtent
	for index := len(thread.frames) - 1; index >= stopDepth; index-- {
		thread.closeUpvalues(int(thread.frames[index].base))
		thread.frames[index] = activation{}
	}
	thread.frames = thread.frames[:stopDepth]
	for len(thread.continuations) != 0 {
		last := len(thread.continuations) - 1
		if int(thread.continuations[last].frameDepth) < stopDepth {
			break
		}
		if int(thread.continuations[last].frameDepth) == stopDepth {
			frameExtent = int(thread.continuations[last].savedExtent)
			top = int(thread.continuations[last].savedTop)
		}
		thread.continuations[last] = executionContinuation{}
		thread.continuations = thread.continuations[:last]
	}
	thread.frameExtent = frameExtent
	thread.top = top
	thread.clearDeadSuffix(oldExtent)
}

func (thread *threadObject) planFunctionCall(
	function *functionObject,
	callBase int,
	resultBase int,
	argumentCount int,
	wantedResults int,
) (callLayout, *Error) {
	thread.checkFunctionCall(function, callBase, argumentCount, wantedResults)
	return thread.planFunctionCallLayout(
		function,
		resultBase,
		argumentCount,
		wantedResults,
	)
}

func (thread *threadObject) planFunctionCallLayout(
	function *functionObject,
	resultBase int,
	argumentCount int,
	wantedResults int,
) (callLayout, *Error) {
	if resultBase < 0 {
		panic("lua: negative result base")
	}
	maxInt := int(^uint(0) >> 1)
	if resultBase == maxInt || argumentCount > maxInt-resultBase-1 {
		return callLayout{}, newResourceError("value stack index overflow")
	}

	argumentEnd := resultBase + 1 + argumentCount
	base := resultBase + 1
	frameEnd := argumentEnd
	if prototype := function.prototype; prototype != nil {
		if prototype.varargFlags&varargIsVararg != 0 {
			padded := argumentCount
			if parameters := int(prototype.parameters); padded < parameters {
				padded = parameters
			}
			argumentEnd = resultBase + 1 + padded
			base = argumentEnd
		}
		registers := int(prototype.registers)
		if registers > maxInt-base {
			return callLayout{}, newResourceError("value stack index overflow")
		}
		frameEnd = base + registers
	}
	required := argumentEnd
	if frameEnd > required {
		required = frameEnd
	}
	if wantedResults != allResults {
		if wantedResults > maxInt-resultBase {
			return callLayout{}, newResourceError("value stack index overflow")
		}
		if resultEnd := resultBase + wantedResults; resultEnd > required {
			required = resultEnd
		}
	}
	if required > thread.valueLimit() ||
		uint64(required) > uint64(^uint32(0)) {
		return callLayout{}, newResourceError(
			"value stack limit of %d exceeded",
			thread.state.options.MaxValues,
		)
	}
	return callLayout{
		base:          base,
		resultBase:    resultBase,
		frameEnd:      frameEnd,
		required:      required,
		argumentCount: argumentCount,
		wantedResults: wantedResults,
	}, nil
}

func (thread *threadObject) checkFunctionCall(
	function *functionObject,
	callBase int,
	argumentCount int,
	wantedResults int,
) {
	thread.checkFunctionCallWindow(
		function,
		callBase,
		argumentCount,
		wantedResults,
	)
	stackFunction := thread.values[callBase]
	if !stackFunction.isFunction() ||
		functionObjectFromSlot(stackFunction) != function {
		panic("lua: call slot does not contain the requested function")
	}
}

func (thread *threadObject) checkFunctionCallWindow(
	function *functionObject,
	callBase int,
	argumentCount int,
	wantedResults int,
) {
	if thread == nil || thread.state == nil || thread.state.runtime == nil {
		panic("lua: call on an invalid thread")
	}
	if function == nil ||
		function.owner != thread.owner ||
		(function.prototype != nil && !function.prototype.isSealed()) ||
		(function.prototype == nil &&
			(function.body == nil ||
				function.nativeBodyUnchecked().entry == nil)) {
		panic("lua: call to an invalid function")
	}
	if callBase < 0 ||
		argumentCount < 0 ||
		callBase >= thread.top ||
		argumentCount > thread.top-callBase-1 {
		panic("lua: call range is outside the active value stack")
	}
	if wantedResults < allResults || wantedResults > maxFixedResults {
		panic("lua: invalid requested result count")
	}
}

func (thread *threadObject) insertCallMetamethod(
	function *functionObject,
	callBase int,
	argumentCount int,
) {
	copy(
		thread.values[callBase+1:callBase+argumentCount+2],
		thread.values[callBase:callBase+argumentCount+1],
	)
	writeSlot(
		&thread.values[callBase],
		slotFromFunctionObject(function),
	)
}

func (thread *threadObject) setupFunctionCall(
	function *functionObject,
	layout callLayout,
) {
	if function.prototype == nil {
		return
	}
	prototype := function.prototype
	parameters := int(prototype.parameters)
	if prototype.varargFlags&varargIsVararg != 0 {
		arguments := layout.argumentCount
		if arguments < parameters {
			thread.fillNil(
				layout.resultBase+1+arguments,
				layout.resultBase+1+parameters,
			)
		}
		thread.fillNil(layout.base, layout.frameEnd)
		copy(
			thread.values[layout.base:layout.base+parameters],
			thread.values[layout.resultBase+1:layout.resultBase+1+parameters],
		)
		thread.fillNil(
			layout.resultBase+1,
			layout.resultBase+1+parameters,
		)
		if prototype.varargFlags&varargNeedsArg != 0 {
			writeSlot(
				&thread.values[layout.base+parameters],
				thread.makeLegacyArgTable(prototype, layout),
			)
		}
		return
	}

	thread.setupFixedLuaCall(
		prototype,
		layout.base,
		layout.frameEnd,
		layout.argumentCount,
	)
}

func (thread *threadObject) setupFixedLuaCall(
	prototype *Prototype,
	base int,
	frameEnd int,
	argumentCount int,
) {
	parameters := int(prototype.parameters)
	preserved := parameters
	if preserved > argumentCount {
		preserved = argumentCount
	}
	thread.fillNil(base+preserved, frameEnd)
}

func (thread *threadObject) makeLegacyArgTable(
	prototype *Prototype,
	layout callLayout,
) slot {
	extraCount := layout.argumentCount - int(prototype.parameters)
	if extraCount < 0 {
		extraCount = 0
	}
	table := newTable(thread.state, extraCount, 1)
	first := layout.resultBase + 1 + int(prototype.parameters)
	for index := 0; index < extraCount; index++ {
		table.setInteger(index+1, thread.values[first+index])
	}
	name := thread.owner.strings.make("n")
	table.rawSetNormalizedSlot(
		stringSlot(name),
		0,
		false,
		uint32(name.hash()),
		slot{bits: math.Float64bits(float64(extraCount))},
	)
	return slotFromTableObject(table)
}

func (thread *threadObject) reserveValues(required int) {
	limit := thread.valueLimit()
	if required < 0 || required > limit {
		panic("lua: invalid value stack reservation")
	}
	if required <= len(thread.values) {
		return
	}
	if required <= cap(thread.values) {
		thread.values = thread.values[:required]
		return
	}

	capacity := cap(thread.values)
	if capacity < 16 {
		capacity = 16
	}
	if capacity > limit {
		capacity = limit
	}
	for capacity < required {
		growth := capacity / 2
		if growth == 0 {
			growth = 1
		}
		if capacity > limit-growth {
			capacity = limit
			break
		}
		capacity += growth
	}
	if capacity < required {
		capacity = required
	}
	previousCapacity := cap(thread.values)
	grown := make([]slot, required, capacity)
	copy(grown, thread.values)
	thread.values = grown
	thread.owner.collection.chargeCapacityGrowth(
		previousCapacity,
		cap(thread.values),
		uint64(unsafe.Sizeof(slot{})),
	)
	for upvalue := thread.openUpvalues; upvalue != nil; upvalue = upvalue.next {
		upvalue.cell = &thread.values[upvalue.stackIndex()]
	}
}

func (thread *threadObject) reserveFrames(required int) {
	limit := thread.frameLimit()
	if required < 0 || required > limit {
		panic("lua: invalid call frame reservation")
	}
	if required <= cap(thread.frames) {
		return
	}

	capacity := cap(thread.frames)
	if capacity < 8 {
		capacity = 8
	}
	if capacity > limit {
		capacity = limit
	}
	for capacity < required {
		growth := capacity / 2
		if growth == 0 {
			growth = 1
		}
		if capacity > limit-growth {
			capacity = limit
			break
		}
		capacity += growth
	}
	if capacity < required {
		capacity = required
	}
	previousCapacity := cap(thread.frames)
	grown := make([]activation, len(thread.frames), capacity)
	copy(grown, thread.frames)
	thread.frames = grown
	thread.owner.collection.chargeCapacityGrowth(
		previousCapacity,
		cap(thread.frames),
		uint64(unsafe.Sizeof(activation{})),
	)
}

// fillNil stores nil into a register range. Frames are short and their slots
// usually hold scalars already, so plain stores beat testing each old value;
// a write barrier runs only while the Go collector is marking.
func (thread *threadObject) fillNil(from, to int) {
	for index := from; index < to; index++ {
		thread.values[index] = slot{bits: nilSlotBits}
	}
}

func (thread *threadObject) clearInactive(from, to int) {
	if from < 0 {
		from = 0
	}
	if to > len(thread.values) {
		to = len(thread.values)
	}
	for index := from; index < to; index++ {
		thread.values[index] = slot{}
	}
}

func (thread *threadObject) liveValueExtent() int {
	if thread.frameExtent > thread.top {
		return thread.frameExtent
	}
	return thread.top
}

func (thread *threadObject) clearDeadSuffix(previousExtent int) {
	liveExtent := thread.liveValueExtent()
	if liveExtent < previousExtent {
		thread.clearInactive(liveExtent, previousExtent)
	}
}

func saturatedIncrement(value uint32) uint32 {
	if value != ^uint32(0) {
		value++
	}
	return value
}

type logicalFrameStatus uint8

const (
	logicalFrameMissing logicalFrameStatus = iota
	logicalFramePhysical
	logicalFrameTail
)

// logicalFrame resolves a Lua 5.1 stack level without materializing debug
// records. Level zero is the current activation. Replaced Lua tail calls
// occupy logical levels between their surviving activation and the next
// physical frame.
func (thread *threadObject) logicalFrame(
	level int,
) (*activation, logicalFrameStatus) {
	index, status := thread.logicalFrameIndex(level)
	if status != logicalFramePhysical {
		return nil, status
	}
	return &thread.frames[index], status
}

// logicalFrameIndex is the cold stack-walking primitive shared by the
// Lua-facing debug library and runtime diagnostics. For a replaced tail call
// it returns the surviving physical frame's index together with
// logicalFrameTail; callers must not treat that activation as the replaced
// function.
func (thread *threadObject) logicalFrameCount() uint64 {
	var total uint64
	for index := len(thread.frames) - 1; index >= 0; index-- {
		total++
		frame := &thread.frames[index]
		if frame.function != nil && frame.function.prototype != nil {
			total += uint64(frame.tailCalls)
		}
	}
	return total
}

func (thread *threadObject) logicalFrameIndex(
	level int,
) (int, logicalFrameStatus) {
	if level < 0 {
		return -1, logicalFrameMissing
	}
	return thread.logicalFrameIndexUint64(uint64(level))
}

func (thread *threadObject) logicalFrameIndexUint64(
	level uint64,
) (int, logicalFrameStatus) {
	remaining := level
	for index := len(thread.frames) - 1; index >= 0; index-- {
		if remaining == 0 {
			return index, logicalFramePhysical
		}
		remaining--
		frame := &thread.frames[index]
		if frame.function == nil || frame.function.prototype == nil {
			continue
		}
		tailCalls := uint64(frame.tailCalls)
		if remaining < tailCalls {
			return index, logicalFrameTail
		}
		remaining -= tailCalls
	}
	return -1, logicalFrameMissing
}
