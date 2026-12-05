package lua

import (
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mmcdole/lunar/internal/hostos"
)

func TestOpenOSInstallsFreshCanonicalLibrary(t *testing.T) {
	state, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()

	before, err := state.RawGlobal("os")
	if err != nil {
		t.Fatal(err)
	}
	if !before.IsNil() {
		t.Fatalf("new state os = %v; want nil", before)
	}
	loadedBeforeOpen := mustLoadString(
		t,
		state,
		"@open-os.lua",
		`return os.difftime(9, 4)`,
	)
	if err := state.OpenOS(); err != nil {
		t.Fatal(err)
	}

	libraryValue, err := state.RawGlobal("os")
	if err != nil {
		t.Fatal(err)
	}
	library, ok := libraryValue.AsTable()
	if !ok {
		t.Fatalf("os = %v; want table", libraryValue)
	}
	want := make(map[string]Kind, len(osLibraryFunctions))
	previous := make(map[string]Value, len(osLibraryFunctions))
	for _, definition := range osLibraryFunctions {
		want[definition.name] = FunctionKind
		previous[definition.name] = rawStr(library, definition.name)
	}
	assertTableSurface(t, library, want)

	results, err := state.Call(loadedBeforeOpen.Value())
	if err != nil {
		t.Fatal(err)
	}
	assertTestValues(t, results, Number(5))

	if err := state.RawSetGlobal("os", Number(1)); err != nil {
		t.Fatal(err)
	}
	if err := state.OpenOS(); err != nil {
		t.Fatal(err)
	}
	reopenedValue, err := state.RawGlobal("os")
	if err != nil {
		t.Fatal(err)
	}
	reopened, ok := reopenedValue.AsTable()
	if !ok {
		t.Fatalf("reopened os = %v; want table", reopenedValue)
	}
	if same, applicable := libraryValue.SameObject(
		reopenedValue,
	); !applicable || same {
		t.Fatal("reopening did not replace the os table")
	}
	for name, old := range previous {
		current := rawStr(reopened, name)
		if same, applicable := old.SameObject(
			current,
		); !applicable || same {
			t.Fatalf("reopened os.%s is not a fresh Function", name)
		}
	}

	if err := state.Close(); err != nil {
		t.Fatal(err)
	}
	if err := state.OpenOS(); !errors.Is(err, ErrClosed) {
		t.Fatalf("OpenOS after Close = %v; want ErrClosed", err)
	}
}

func TestOSLibraryEnvironmentAndFilesystemOperations(t *testing.T) {
	const environmentName = "LUNAR_LUA_OS_TEST_VALUE"
	t.Setenv(environmentName, "")

	state := newStateWithOS(t)
	defer state.Close()
	chunk := mustLoadString(t, state, "@environment.lua", `
local empty = os.getenv("LUNAR_LUA_OS_TEST_VALUE")
local missing = os.getenv("LUNAR_LUA_OS_TEST_MISSING")
local truncated = os.getenv("LUNAR_LUA_OS_TEST_VALUE\000ignored")
return empty, missing, truncated
`)
	results, err := state.Call(chunk.Value())
	if err != nil {
		t.Fatal(err)
	}
	assertTestValues(t, results, state.String(""), Nil(), state.String(""))

	directory := t.TempDir()
	from := filepath.Join(directory, "from")
	to := filepath.Join(directory, "to")
	if err := os.WriteFile(from, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	source := "return os.rename(" + strconv.Quote(from) +
		", " + strconv.Quote(to) + "), os.remove(" +
		strconv.Quote(to) + ")"
	chunk = mustLoadString(t, state, "@filesystem.lua", source)
	results, err = state.Call(chunk.Value())
	if err != nil {
		t.Fatal(err)
	}
	assertTestValues(t, results, Bool(true), Bool(true))
	if _, err := os.Stat(to); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removed file stat = %v; want not exist", err)
	}

	missing := filepath.Join(directory, "missing")
	source = "return os.rename(" + strconv.Quote(missing) +
		", " + strconv.Quote(to) + ")"
	chunk = mustLoadString(t, state, "@rename-failure.lua", source)
	results, err = state.Call(chunk.Value())
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 3 || !results[0].IsNil() {
		t.Fatalf("rename failure = %v; want nil, message, errno", results)
	}
	message, ok := results[1].AsString()
	if !ok || !strings.HasPrefix(message, missing+": ") ||
		strings.Contains(message, "rename ") {
		t.Fatalf("rename failure message = %q", message)
	}
	code, ok := results[2].AsNumber()
	if !ok || code == 0 {
		t.Fatalf("rename failure errno = %v", results[2])
	}
}

func TestOSLibraryTemporaryNameCreatesClosedFile(t *testing.T) {
	state := newStateWithOS(t)
	defer state.Close()
	chunk := mustLoadString(
		t,
		state,
		"@tmpname.lua",
		`return os.tmpname()`,
	)
	results, err := state.Call(chunk.Value())
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Fatalf("tmpname results = %v", results)
	}
	name, ok := results[0].AsString()
	if !ok {
		t.Fatalf("tmpname = %v; want string", results[0])
	}
	defer os.Remove(name)
	file, err := os.OpenFile(name, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("temporary file is not closed and reopenable: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestOSExecuteQueryAndArgumentContract(t *testing.T) {
	state := newStateWithOS(t)
	defer state.Close()
	chunk := mustLoadString(t, state, "@execute-contract.lua", `
local queryCount = select("#", os.execute())
local query = os.execute()
local nilQuery = os.execute(nil)
local ok, message = pcall(function() os.execute({}) end)
return queryCount, query, nilQuery, ok, message
`)
	results, err := state.Call(chunk.Value())
	if err != nil {
		t.Fatal(err)
	}
	available := Number(0)
	if hostos.ShellAvailable() {
		available = Number(1)
	}
	if len(results) != 5 {
		t.Fatalf("execute contract results = %v", results)
	}
	assertTestValues(
		t,
		results[:4],
		Number(1),
		available,
		available,
		Bool(false),
	)
	message, ok := results[4].AsString()
	if !ok || !strings.Contains(
		message,
		"bad argument #1 to 'execute' (string expected, got table)",
	) {
		t.Fatalf("execute argument failure = %q", message)
	}

	missing := exec.Command(
		filepath.Join(t.TempDir(), "missing-command-processor"),
	)
	if process, startErr := hostos.StartChildProcess(missing); startErr == nil ||
		process != nil {
		t.Fatalf("unstartable process = (%v, %v)", process, startErr)
	}
}

func TestOSExitReturnsInspectableRequestAndLeavesStateReusable(
	t *testing.T,
) {
	state := newStateWithOS(t)
	chunk := mustLoadString(t, state, "@exit.lua", `
before_exit = true
os.exit(23)
after_exit = true
`)
	destination := []Value{Number(80), Number(81)}
	count, err := state.CallInto(chunk.Value(), nil, destination)
	failure, request := requireExitRequest(t, err, 23)
	if count != 0 {
		t.Fatalf("exit result count = %d; want 0", count)
	}
	assertTestValues(t, destination, Number(80), Number(81))
	if !strings.Contains(
		failure.Error(),
		"exit.lua:3: exit requested with status 23",
	) {
		t.Fatalf("exit description = %q", failure.Error())
	}
	errorText, ok := failure.Value().AsString()
	if !ok || errorText != failure.Error() {
		t.Fatalf(
			"exit value = (%q, %v); want positioned description",
			errorText,
			ok,
		)
	}
	trace := failure.Traceback()
	foundSource := false
	for _, entry := range trace {
		if entry.Source == "@exit.lua" {
			foundSource = true
			break
		}
	}
	if !foundSource {
		t.Fatalf("exit traceback = %+v; want @exit.lua", trace)
	}
	if request.Error() != "lua: exit requested with status 23" {
		t.Fatalf("request description = %q", request.Error())
	}

	before, err := state.RawGlobal("before_exit")
	if err != nil {
		t.Fatal(err)
	}
	after, err := state.RawGlobal("after_exit")
	if err != nil {
		t.Fatal(err)
	}
	assertTestValue(t, before, Bool(true))
	assertTestValue(t, after, Nil())

	recovery := mustLoadString(t, state, "@after-exit.lua", `return 42`)
	results, err := state.Call(recovery.Value())
	if err != nil {
		t.Fatalf("call after exit request: %v", err)
	}
	assertTestValues(t, results, Number(42))
	assertRootThreadReady(t, state.main)

	description := failure.Error()
	value := failure.Value()
	trace = failure.Traceback()
	if err := state.Close(); err != nil {
		t.Fatal(err)
	}
	if failure.Error() != description ||
		request.ExitCode() != 23 ||
		!value.Valid() ||
		len(failure.Traceback()) != len(trace) {
		t.Fatal("exit request changed after State.Close")
	}
}

func TestOSExitStatusConversionAndArgumentFailure(t *testing.T) {
	state := newStateWithOS(t)
	defer state.Close()

	tests := []struct {
		name   string
		source string
		want   int
	}{
		{name: "omitted", source: `os.exit()`, want: 0},
		{name: "nil", source: `os.exit(nil)`, want: 0},
		{name: "numeric string", source: `os.exit("7.9")`, want: 7},
		{name: "fraction", source: `os.exit(-7.9)`, want: -7},
		{name: "ordinary status", source: `os.exit(300)`, want: 300},
		{
			name:   "positive saturation",
			source: `os.exit(1e100)`,
			want:   2147483647,
		},
		{
			name:   "negative saturation",
			source: `os.exit(-1e100)`,
			want:   -2147483648,
		},
		{name: "defined NaN", source: `os.exit(0/0)`, want: 0},
		{name: "extra arguments", source: `os.exit(12, 99)`, want: 12},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			chunk := mustLoadString(
				t,
				state,
				"@exit-status.lua",
				test.source,
			)
			_, err := state.Call(chunk.Value())
			requireExitRequest(t, err, test.want)
			assertRootThreadReady(t, state.main)
		})
	}

	chunk := mustLoadString(t, state, "@exit-argument.lua", `
local function invoke()
	os.exit({})
end
local ok, message = pcall(invoke)
return ok, message
`)
	results, err := state.Call(chunk.Value())
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 {
		t.Fatalf("argument failure results = %v", results)
	}
	assertTestValue(t, results[0], Bool(false))
	message, ok := results[1].AsString()
	if !ok || !strings.Contains(
		message,
		"bad argument #1 to 'exit' (number expected, got table)",
	) {
		t.Fatalf("exit argument failure = %q", message)
	}
}

func TestOSExitBypassesLuaProtectionAndCoroutines(t *testing.T) {
	state := newStateWithOS(t)
	defer state.Close()

	tests := []struct {
		name      string
		source    string
		code      int
		untouched string
	}{
		{
			name: "pcall",
			source: `
pcall_continued = false
pcall(function() os.exit(31) end)
pcall_continued = true
`,
			code:      31,
			untouched: "pcall_continued",
		},
		{
			name: "xpcall target",
			source: `
xpcall_handler_calls = 0
xpcall_continued = false
xpcall(
	function() os.exit(32) end,
	function() xpcall_handler_calls = xpcall_handler_calls + 1 end
)
xpcall_continued = true
`,
			code:      32,
			untouched: "xpcall_continued",
		},
		{
			name: "xpcall handler",
			source: `
xpcall_handler_continued = false
xpcall(
	function() error("ordinary") end,
	function() os.exit(33) end
)
xpcall_handler_continued = true
`,
			code:      33,
			untouched: "xpcall_handler_continued",
		},
		{
			name: "coroutine resume",
			source: `
exit_coroutine = coroutine.create(function() os.exit(34) end)
resume_continued = false
coroutine.resume(exit_coroutine)
resume_continued = true
`,
			code:      34,
			untouched: "resume_continued",
		},
		{
			name: "coroutine wrap",
			source: `
wrap_continued = false
coroutine.wrap(function() os.exit(35) end)()
wrap_continued = true
`,
			code:      35,
			untouched: "wrap_continued",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			chunk := mustLoadString(
				t,
				state,
				"@protected-exit.lua",
				test.source,
			)
			_, err := state.Call(chunk.Value())
			requireExitRequest(t, err, test.code)
			value, globalErr := state.RawGlobal(test.untouched)
			if globalErr != nil {
				t.Fatal(globalErr)
			}
			assertTestValue(t, value, Bool(false))
			assertRootThreadReady(t, state.main)
		})
	}

	handlerCalls, err := state.RawGlobal("xpcall_handler_calls")
	if err != nil {
		t.Fatal(err)
	}
	assertTestValue(t, handlerCalls, Number(0))
	coroutineValue, err := state.RawGlobal("exit_coroutine")
	if err != nil {
		t.Fatal(err)
	}
	coroutine, ok := coroutineValue.AsThread()
	if !ok || coroutine.Status() != ThreadDead {
		t.Fatalf("exit coroutine = (%v, %v); want dead", coroutine, ok)
	}
}

func TestOSExitPropagatesAcrossLoadAndNativeCallBoundaries(t *testing.T) {
	state := newStateWithOS(t)
	defer state.Close()

	load := mustLoadString(t, state, "@load-exit.lua", `
load(function() os.exit(41) end)
load_continued = true
`)
	_, err := state.Call(load.Value())
	requireExitRequest(t, err, 41)
	continued, err := state.RawGlobal("load_continued")
	if err != nil {
		t.Fatal(err)
	}
	assertTestValue(t, continued, Nil())

	exit := mustLoadString(t, state, "@nested-exit.lua", `os.exit(42)`)
	followup := mustLoadString(t, state, "@nested-followup.lua", `
native_followup_ran = true
`)
	var nestedFailure error
	var followupFailure error
	var invalidFailure error
	var callNFailure error
	native, err := state.NewNativeFunction(func(frame Frame) Outcome {
		_, nestedFailure = frame.Call(exit.Value())
		_, followupFailure = frame.Call(followup.Value())
		_, invalidFailure = frame.Call(Value{})
		_, callNFailure = frame.CallN(Value{}, -1)
		return frame.ReturnString("ignored")
	})
	if err != nil {
		t.Fatal(err)
	}
	results, err := state.Call(native.Value())
	if results != nil {
		t.Fatalf("native exit results = %v; want nil", results)
	}
	failure, _ := requireExitRequest(t, err, 42)
	if nestedFailure != failure ||
		followupFailure != failure ||
		invalidFailure != failure ||
		callNFailure != failure {
		t.Fatalf(
			"nested failures = (%p, %p, %p, %p); want first request %p",
			nestedFailure,
			followupFailure,
			invalidFailure,
			callNFailure,
			failure,
		)
	}
	followupRan, err := state.RawGlobal("native_followup_ran")
	if err != nil {
		t.Fatal(err)
	}
	assertTestValue(t, followupRan, Nil())

	invalid, err := state.NewNativeFunction(func(frame Frame) Outcome {
		_, _ = frame.Call(exit.Value())
		return Outcome{}
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = state.Call(invalid.Value())
	requireExitRequest(t, err, 42)
	assertRootThreadReady(t, state.main)
}

func TestOSExitAtExternalCoroutineAndContextBoundaries(t *testing.T) {
	state := newStateWithOS(t)
	defer state.Close()

	entry := mustLoadString(t, state, "@resume-exit.lua", `os.exit(51)`)
	thread, err := state.NewThread(entry.Value())
	if err != nil {
		t.Fatal(err)
	}
	destination := []Value{Number(90)}
	count, status, err := thread.ResumeInto(nil, destination)
	requireExitRequest(t, err, 51)
	if count != 0 || status != ThreadDead {
		t.Fatalf(
			"exit resume = (count=%d, status=%v); want (0, dead)",
			count,
			status,
		)
	}
	assertTestValues(t, destination, Number(90))

	contextExit := mustLoadString(
		t,
		state,
		"@context-exit.lua",
		`os.exit(52)`,
	)
	count, err = callIntoCtx(
		t,
		state,
		context.Background(),
		contextExit.Value(),
		nil,
		destination,
	)
	requireExitRequest(t, err, 52)
	if count != 0 {
		t.Fatalf("context exit count = %d; want 0", count)
	}
	assertTestValues(t, destination, Number(90))

	recovery := mustLoadString(t, state, "@exit-recovery.lua", `return 53`)
	results, err := state.Call(recovery.Value())
	if err != nil {
		t.Fatal(err)
	}
	assertTestValues(t, results, Number(53))
}

func TestOSExitAndCancellationUseFirstObservedHostControl(t *testing.T) {
	t.Run("cancellation before exit", func(t *testing.T) {
		state := newStateWithOS(t)
		defer state.Close()
		exit := mustLoadString(
			t,
			state,
			"@cancel-before-exit.lua",
			`os.exit(61)`,
		)
		ctx, cancel := context.WithCancel(context.Background())
		native, err := state.NewNativeFunction(func(frame Frame) Outcome {
			cancel()
			_, nestedErr := frame.Call(exit.Value())
			var failure *Error
			if !errors.As(nestedErr, &failure) {
				panic("nested cancellation did not return *Error")
			}
			return frame.reraise(failure)
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = callCtx(t, state, ctx, native.Value())
		var failure *Error
		if !errors.As(err, &failure) ||
			failure.Category() != ContextError ||
			!errors.Is(err, context.Canceled) {
			t.Fatalf("cancel-before-exit error = %#v", err)
		}
		var request *ExitRequest
		if errors.As(err, &request) {
			t.Fatalf("cancel-before-exit exposed request %+v", request)
		}
	})

	t.Run("exit before cancellation poll", func(t *testing.T) {
		state := newStateWithOS(t)
		defer state.Close()
		exit := mustLoadString(
			t,
			state,
			"@exit-before-cancel.lua",
			`os.exit(62)`,
		)
		ctx, cancel := context.WithCancel(context.Background())
		native, err := state.NewNativeFunction(func(frame Frame) Outcome {
			_, _ = frame.Call(exit.Value())
			cancel()
			return frame.Return()
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = callCtx(t, state, ctx, native.Value())
		requireExitRequest(t, err, 62)
		if errors.Is(err, context.Canceled) {
			t.Fatalf("exit-before-cancel error = %#v; cancellation won", err)
		}
	})
}

func TestOSLibraryCoreMatchesLua51(t *testing.T) {
	runLua51Cases(t, osLibraryLua51Cases)
}

func requireExitRequest(
	t testing.TB,
	err error,
	wantCode int,
) (*Error, *ExitRequest) {
	t.Helper()
	if err == nil {
		t.Fatal("call succeeded; want exit request")
	}
	var failure *Error
	if !errors.As(err, &failure) || failure.Category() != ExitError {
		t.Fatalf("exit error = %#v; want categorized *Error", err)
	}
	var request *ExitRequest
	if !errors.As(err, &request) {
		t.Fatalf("exit error = %#v; want *ExitRequest cause", err)
	}
	if request.ExitCode() != wantCode {
		t.Fatalf(
			"exit status = %d; want %d",
			request.ExitCode(),
			wantCode,
		)
	}
	return failure, request
}

func newStateWithOS(t *testing.T) *State {
	t.Helper()
	state, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := state.OpenBase(); err != nil {
		state.Close()
		t.Fatal(err)
	}
	if err := state.OpenOS(); err != nil {
		state.Close()
		t.Fatal(err)
	}
	return state
}

var osLibraryLua51Cases = []lua51Case{
	{
		name: "date formats the ISO C locale surface",
		source: `return os.date(` +
			`"!%a|%A|%b|%B|%c|%d|%H|%I|%j|%m|%M|%p|` +
			`%S|%U|%w|%W|%x|%X|%y|%Y|%%", 0)`,
		want: "ok 'Thu|Thursday|Jan|January|" +
			"Thu Jan  1 00:00:00 1970|01|00|12|001|01|00|" +
			"AM|00|00|4|00|01/01/70|00:00:00|70|1970|%'",
	},
	{
		name: "date returns the UTC calendar table",
		source: `
local t = os.date("!*t", 0)
return t.sec, t.min, t.hour, t.day, t.month, t.year,
  t.wday, t.yday, t.isdst
`,
		want: "ok 0 0 0 1 1 1970 5 1 false",
	},
	{
		name:   "date strips only one UTC prefix",
		source: `return os.date("!!%Y", 0)`,
		want:   "ok '!1970'",
	},
	{
		name:   "date requires an exact table format",
		source: `return os.date("!*tX", 0)`,
		want:   "ok '*tX'",
	},
	{
		name:   "date retains a trailing percent",
		source: `return os.date("!abc%", 0)`,
		want:   "ok 'abc%'",
	},
	{
		name:   "date format stops at an embedded NUL",
		source: `return os.date("!abc\000%Y", 0)`,
		want:   "ok 'abc'",
	},
	{
		name:   "time requires a table",
		source: `return os.time("table")`,
		want: "error 'case:1: bad argument #1 to 'time' " +
			"(table expected, got string)'",
	},
	{
		name:   "time reports a missing required field",
		source: `return os.time({})`,
		want:   "error 'case:1: field 'day' missing in date table'",
	},
	{
		name:   "setlocale rejects an unknown category",
		source: `return os.setlocale(nil, "lunar")`,
		want: "error 'case:1: bad argument #2 to 'setlocale' " +
			"(invalid option 'lunar')'",
	},
	{
		name:   "setlocale exposes the C locale",
		source: `return os.setlocale("C", "numeric")`,
		want:   "ok 'C'",
	},
	{
		name:   "difftime truncates both operands to time_t",
		source: `return os.difftime(12.9, 2.9)`,
		want:   "ok 10",
	},
	{
		name:   "difftime defaults its second operand",
		source: `return os.difftime("12")`,
		want:   "ok 12",
	},
	{
		name:   "difftime reports its first argument",
		source: `return os.difftime()`,
		want: "error 'case:1: bad argument #1 to 'difftime' " +
			"(number expected, got no value)'",
	},
	{
		name: "execute queries the command processor",
		source: `
local count = select("#", os.execute())
return os.execute() ~= 0, os.execute(nil, "ignored") ~= 0, count
`,
		want: "ok true true 1",
	},
	{
		name:   "execute requires a string command",
		source: `return os.execute({})`,
		want: "error 'case:1: bad argument #1 to 'execute' " +
			"(string expected, got table)'",
	},
	{
		name:   "getenv requires a string",
		source: `return os.getenv({})`,
		want: "error 'case:1: bad argument #1 to 'getenv' " +
			"(string expected, got table)'",
	},
	{
		name:   "remove requires a string",
		source: `return os.remove()`,
		want: "error 'case:1: bad argument #1 to 'remove' " +
			"(string expected, got no value)'",
	},
	{
		name:   "rename requires its destination",
		source: `return os.rename("from")`,
		want: "error 'case:1: bad argument #2 to 'rename' " +
			"(string expected, got no value)'",
	},
}

func TestOSDateUsesDeterministicCLocale(t *testing.T) {
	state := newStateWithLocation(t, time.FixedZone("TEST", -6*60*60))
	defer state.Close()
	chunk := mustLoadString(t, state, "@date.lua", `
local utc = os.date(
  "!%a|%A|%b|%B|%c|%C|%d|%D|%e|%F|%g|%G|%h|" ..
  "%H|%I|%j|%k|%l|%m|%M|%p|%r|%R|%S|%T|%u|%U|" ..
  "%V|%w|%W|%x|%X|%y|%Y|%Z|%%|%Q",
  0
)
local localTime = os.date("%Y-%m-%d %H:%M:%S %z %Z", 0)
return utc, localTime, os.date("!!%Y", 0),
  os.date("!*tX", 0), os.date("abc%", 0),
  os.date("abc\000%Y", 0)
`)
	results, err := state.Call(chunk.Value())
	if err != nil {
		t.Fatal(err)
	}
	assertTestValues(
		t,
		results,
		state.String(
			"Thu|Thursday|Jan|January|Thu Jan  1 00:00:00 1970|"+
				"19|01|01/01/70| 1|1970-01-01|70|1970|Jan|"+
				"00|12|001| 0|12|01|00|AM|12:00:00 AM|00:00|"+
				"00|00:00:00|4|00|01|4|00|01/01/70|00:00:00|"+
				"70|1970|UTC|%|Q",
		),
		state.String("1969-12-31 18:00:00 -0600 TEST"),
		state.String("!1970"),
		state.String("*tX"),
		state.String("abc%"),
		state.String("abc"),
	)
}

func TestOSDateTableUsesCompactCalendarFields(t *testing.T) {
	state := newStateWithLocation(t, time.FixedZone("TEST", -6*60*60))
	defer state.Close()
	chunk := mustLoadString(t, state, "@date-table.lua", `
local utc = os.date("!*t", 0)
local localTime = os.date("*t", 0)
return
  utc.sec, utc.min, utc.hour, utc.day, utc.month, utc.year,
  utc.wday, utc.yday, utc.isdst,
  localTime.hour, localTime.day, localTime.month, localTime.year,
  localTime.wday, localTime.yday, localTime.isdst
`)
	results, err := state.Call(chunk.Value())
	if err != nil {
		t.Fatal(err)
	}
	assertTestValues(
		t,
		results,
		Number(0), Number(0), Number(0),
		Number(1), Number(1), Number(1970),
		Number(5), Number(1), Bool(false),
		Number(18), Number(31), Number(12), Number(1969),
		Number(4), Number(365), Bool(false),
	)
}

func TestOSDateUsesStateClockAndLocation(t *testing.T) {
	now := func() time.Time {
		return time.Unix(0, 0)
	}
	first := newStateWithOSOptions(t, Options{
		Location: time.FixedZone("WEST", -6*60*60),
		Now:      now,
	})
	defer first.Close()
	second := newStateWithOSOptions(t, Options{
		Location: time.FixedZone("EAST", 5*60*60+30*60),
		Now:      now,
	})
	defer second.Close()

	source := `return os.time(), os.date("%Y-%m-%d %H:%M %z %Z")`
	for _, test := range []struct {
		name  string
		state *State
		text  string
	}{
		{
			name:  "west",
			state: first,
			text:  "1969-12-31 18:00 -0600 WEST",
		},
		{
			name:  "east",
			state: second,
			text:  "1970-01-01 05:30 +0530 EAST",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			chunk := mustLoadString(
				t,
				test.state,
				"@state-time.lua",
				source,
			)
			results, err := test.state.Call(chunk.Value())
			if err != nil {
				t.Fatal(err)
			}
			assertTestValues(
				t,
				results,
				Number(0),
				test.state.String(test.text),
			)
		})
	}
}

func TestOSTimeReadsThroughIndexInLua51Order(t *testing.T) {
	state := newStateWithLocation(t, time.UTC)
	defer state.Close()
	chunk := mustLoadString(t, state, "@time-index.lua", `
local fields = {
  day = 1,
  month = 1,
  year = 1970,
}
local order = {}
local source = setmetatable({}, {
  __index = function(_, key)
    order[#order + 1] = key
    return fields[key]
  end,
})
local stamp = os.time(source, "ignored")
return stamp, table.concat(order, ","),
  source.sec, source.min, source.hour
`)
	results, err := state.Call(chunk.Value())
	if err != nil {
		t.Fatal(err)
	}
	assertTestValues(
		t,
		results,
		Number(12*60*60),
		state.String("sec,min,hour,day,month,year,isdst"),
		Nil(), Nil(), Nil(),
	)
}

func TestOSTimeResolvesDaylightTransitionsLikeMktime(t *testing.T) {
	testCases := []struct {
		name     string
		location string
		source   string
		want     []Value
	}{
		{
			name:     "New York one-hour transitions",
			location: "America/New_York",
			source: `
local function stamp(month, day, hour, min, isdst)
  return os.time {
    year = 2024, month = month, day = day,
    hour = hour, min = min, isdst = isdst,
  }
end
return
  stamp(3, 10, 2, 30, nil),
  stamp(3, 10, 2, 30, false),
  stamp(3, 10, 2, 30, true),
  stamp(11, 3, 1, 30, nil),
  stamp(11, 3, 1, 30, false),
  stamp(11, 3, 1, 30, true)
`,
			want: []Value{
				Number(1710055800),
				Number(1710055800),
				Number(1710052200),
				Number(1730611800),
				Number(1730615400),
				Number(1730611800),
			},
		},
		{
			name:     "Lord Howe half-hour transitions",
			location: "Australia/Lord_Howe",
			source: `
local function stamp(month, day, hour, min, isdst)
  return os.time {
    year = 2024, month = month, day = day,
    hour = hour, min = min, isdst = isdst,
  }
end
return
  stamp(4, 7, 1, 45, nil),
  stamp(4, 7, 1, 45, false),
  stamp(4, 7, 1, 45, true),
  stamp(10, 6, 2, 15, nil),
  stamp(10, 6, 2, 15, false),
  stamp(10, 6, 2, 15, true)
`,
			want: []Value{
				Number(1712414700),
				Number(1712416500),
				Number(1712414700),
				Number(1728143100),
				Number(1728143100),
				Number(1728141300),
			},
		},
	}

	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			location, err := time.LoadLocation(test.location)
			if err != nil {
				t.Skipf("timezone database unavailable: %v", err)
			}
			state := newStateWithLocation(t, location)
			defer state.Close()
			chunk := mustLoadString(
				t,
				state,
				"@time-transition.lua",
				test.source,
			)
			results, err := state.Call(chunk.Value())
			if err != nil {
				t.Fatal(err)
			}
			assertTestValues(t, results, test.want...)
		})
	}

	zone := strings.Repeat("Z", 256)
	date := time.Date(
		2020,
		1,
		2,
		3,
		4,
		5,
		0,
		time.FixedZone(zone, 0),
	)
	formatted, tooLarge := hostos.FormatDate(
		"%+",
		date,
		maximumConstructedStringBytes,
	)
	if tooLarge {
		t.Fatal("long timezone name exceeded construction limit")
	}
	if !strings.Contains(string(formatted), zone) {
		t.Fatalf("%%+ length/content = %d, %q", len(formatted), formatted)
	}
}

func TestOSTimeNormalizesFieldsAndHonorsDaylightHint(t *testing.T) {
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("timezone database unavailable: %v", err)
	}
	state := newStateWithLocation(t, newYork)
	defer state.Close()
	chunk := mustLoadString(t, state, "@time-normalize.lua", `
local normalized = os.time {
  year = 2023, month = 13, day = 32,
  hour = 25, min = 61, sec = 61,
}
local winterAuto = os.time {
  year = 2024, month = 1, day = 15, hour = 12,
}
local winterDST = os.time {
  year = 2024, month = 1, day = 15, hour = 12, isdst = true,
}
local summerAuto = os.time {
  year = 2024, month = 7, day = 15, hour = 12,
}
local summerStandard = os.time {
  year = 2024, month = 7, day = 15, hour = 12, isdst = false,
}
return os.date("!%Y-%m-%d %H:%M:%S", normalized),
  winterAuto - winterDST,
  summerStandard - summerAuto
`)
	results, err := state.Call(chunk.Value())
	if err != nil {
		t.Fatal(err)
	}
	assertTestValues(
		t,
		results,
		state.String("2024-02-02 07:02:01"),
		Number(60*60),
		Number(60*60),
	)
}

func TestOSTimeUsesMinusOneAsTheLua51FailureSentinel(t *testing.T) {
	state := newStateWithLocation(t, time.UTC)
	defer state.Close()
	chunk := mustLoadString(t, state, "@time-minus-one.lua", `
return os.time {
  year = 1969, month = 12, day = 31,
  hour = 23, min = 59, sec = 59,
}
`)
	results, err := state.Call(chunk.Value())
	if err != nil {
		t.Fatal(err)
	}
	assertTestValues(t, results, Nil())
}

func TestOSSetLocaleKeepsStateSemanticsDeterministic(t *testing.T) {
	state := newStateWithOS(t)
	defer state.Close()
	chunk := mustLoadString(t, state, "@locale.lua", `
return os.setlocale(), os.setlocale(nil, "time"),
  os.setlocale("C", "numeric"), os.setlocale("POSIX"),
  os.setlocale("", "all"), os.setlocale("not-a-locale"),
  os.setlocale("C\000ignored", "time\000ignored")
`)
	results, err := state.Call(chunk.Value())
	if err != nil {
		t.Fatal(err)
	}
	assertTestValues(
		t,
		results,
		state.String("C"),
		state.String("C"),
		state.String("C"),
		state.String("C"),
		state.String("C"),
		Nil(),
		state.String("C"),
	)
}

func TestOSClockMeasuresProcessCPU(t *testing.T) {
	state := newStateWithOS(t)
	defer state.Close()
	chunk := mustLoadString(t, state, "@clock.lua", `return os.clock()`)
	readClock := func() float64 {
		results, err := state.Call(chunk.Value())
		if err != nil {
			t.Fatal(err)
		}
		value, ok := results[0].AsNumber()
		if !ok || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			t.Fatalf("os.clock = %v", results[0])
		}
		return value
	}

	beforeSleep := readClock()
	time.Sleep(40 * time.Millisecond)
	afterSleep := readClock()
	if afterSleep < beforeSleep {
		t.Fatalf("clock moved backward: %v then %v", beforeSleep, afterSleep)
	}

	beforeWork := afterSleep
	deadline := time.Now().Add(25 * time.Millisecond)
	var value uint64
	for time.Now().Before(deadline) {
		value = value*1664525 + 1013904223
	}
	if value == 0 {
		t.Log("CPU loop wrapped to zero")
	}
	afterWork := readClock()
	if afterWork < beforeWork {
		t.Fatalf(
			"clock moved backward after CPU work: %v then %v",
			beforeWork,
			afterWork,
		)
	}
}

func TestDateFormatterCalendarBoundaries(t *testing.T) {
	testCases := []struct {
		name   string
		date   time.Time
		format string
		want   string
	}{
		{
			name:   "ISO year before calendar year",
			date:   time.Date(2016, 1, 1, 0, 0, 0, 0, time.UTC),
			format: "%g|%G|%V|%U|%W",
			want:   "15|2015|53|00|00",
		},
		{
			name:   "Sunday starts week U",
			date:   time.Date(2017, 1, 1, 0, 0, 0, 0, time.UTC),
			format: "%g|%G|%V|%U|%W",
			want:   "16|2016|52|01|00",
		},
		{
			name:   "Monday reaches week W 53",
			date:   time.Date(2018, 12, 31, 0, 0, 0, 0, time.UTC),
			format: "%g|%G|%V|%U|%W",
			want:   "19|2019|01|52|53",
		},
		{
			name: "leap day and non-hour offset",
			date: time.Date(
				2000,
				2,
				29,
				0,
				0,
				0,
				0,
				time.FixedZone("NEPAL", 5*60*60+45*60),
			),
			format: "%F|%j|%z|%Z",
			want:   "2000-02-29|060|+0545|NEPAL",
		},
		{
			name:   "negative year padding",
			date:   time.Date(-1, 1, 1, 0, 0, 0, 0, time.UTC),
			format: "%Y|%C|%y",
			want:   "-001|-1|99",
		},
	}
	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			got, tooLarge := hostos.FormatDate(
				test.format,
				test.date,
				maximumConstructedStringBytes,
			)
			if tooLarge {
				t.Fatal("small date format exceeded construction limit")
			}
			if string(got) != test.want {
				t.Fatalf(
					"formatDate(%q) = %q; want %q",
					test.format,
					got,
					test.want,
				)
			}
		})
	}
}

func TestDateTimeHelpersCoverSignedLimits(t *testing.T) {
	testCases := []struct {
		name       string
		seconds    int64
		offset     int
		ok         bool
		wantSecond int64
	}{
		{
			name:    "minimum underflow",
			seconds: mathMinInt64,
			offset:  1,
		},
		{
			name:       "minimum plus one",
			seconds:    mathMinInt64,
			offset:     -1,
			ok:         true,
			wantSecond: mathMinInt64 + 1,
		},
		{
			name:    "maximum overflow",
			seconds: mathMaxInt64,
			offset:  -1,
		},
		{
			name:       "maximum minus one",
			seconds:    mathMaxInt64,
			offset:     1,
			ok:         true,
			wantSecond: mathMaxInt64 - 1,
		},
	}
	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			got, ok := dateWithZoneOffset(
				time.Unix(test.seconds, 0).UTC(),
				test.offset,
				time.UTC,
			)
			if ok != test.ok {
				t.Fatalf("dateWithZoneOffset ok = %v; want %v", ok, test.ok)
			}
			if ok && got.Unix() != test.wantSecond {
				t.Fatalf(
					"dateWithZoneOffset = %d; want %d",
					got.Unix(),
					test.wantSecond,
				)
			}
		})
	}
}

// Go's Windows environment lookup allocates while converting the name and
// value between UTF-8 and UTF-16. Keep its zero-allocation regression on other
// platforms while measuring every other scalar operation on Windows too.
func TestWarmOSScalarOperationsDoNotAllocate(t *testing.T) {
	requireStableAllocationAccounting(t)
	t.Setenv("LUNAR_LUA_OS_ALLOC", "value")
	state := newStateWithOS(t)
	defer state.Close()
	loader := mustLoadString(t, state, "@os-alloc.lua", `
local clock = os.clock
local difftime = os.difftime
local getenv = os.getenv
local setlocale = os.setlocale
local ostime = os.time
local date = { year = 1970, month = 1, day = 2 }
local checkEnvironment = `+strconv.FormatBool(runtime.GOOS != "windows")+`
return function()
  local total = 0
  for index = 1, 20 do
    total = total + clock() + difftime(index, 1) + ostime(date)
    if checkEnvironment and getenv("LUNAR_LUA_OS_ALLOC") ~= "value" then
      error("environment")
    end
    if setlocale() ~= "C" then error("locale") end
  end
  return total
end
`)
	results, err := state.Call(loader.Value())
	if err != nil {
		t.Fatal(err)
	}
	body := results[0]
	var destination [1]Value
	for range 32 {
		if _, err := state.CallInto(
			body,
			nil,
			destination[:],
		); err != nil {
			t.Fatal(err)
		}
	}
	allocations := testing.AllocsPerRun(64, func() {
		if _, err := state.CallInto(
			body,
			nil,
			destination[:],
		); err != nil {
			t.Fatal(err)
		}
	})
	if allocations != 0 {
		t.Fatalf("warm OS scalar calls allocated %v times per run", allocations)
	}
}

func newStateWithLocation(
	t *testing.T,
	location *time.Location,
) *State {
	t.Helper()
	state, err := New(Options{Location: location})
	if err != nil {
		t.Fatal(err)
	}
	if err := state.OpenBase(); err != nil {
		state.Close()
		t.Fatal(err)
	}
	if err := state.OpenTable(); err != nil {
		state.Close()
		t.Fatal(err)
	}
	if err := state.OpenOS(); err != nil {
		state.Close()
		t.Fatal(err)
	}
	return state
}

func newStateWithOSOptions(t *testing.T, options Options) *State {
	t.Helper()
	state, err := New(options)
	if err != nil {
		t.Fatal(err)
	}
	if err := state.OpenBase(); err != nil {
		state.Close()
		t.Fatal(err)
	}
	if err := state.OpenOS(); err != nil {
		state.Close()
		t.Fatal(err)
	}
	return state
}
