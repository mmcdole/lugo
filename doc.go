// Package lua implements the Lua 5.1 language (plus Lua 5.2-style goto and
// labels) and a compact, typed Go embedding interface.
//
// Construct an isolated runtime with [New] and close it with [State.Close].
// Standard libraries are opt-in via [Options.Libraries] ([CoreLibraries] and
// [FullLibraries] provide common profiles), and file-backed script loading is
// denied by default until a [ScriptLoader] is configured.
//
// Values crossing the Go boundary are represented as owning [Value]s or typed
// handles ([Table], [Function], [Thread], [UserData]) bound to their owning
// [State]. Native Go callbacks registered with [State.NewNativeFunction]
// receive a borrowed [Frame] with zero-based argument accessors and terminate
// by returning an [Outcome] or calling a Throw method.
//
// Unqualified methods on [State] and [Frame] follow ordinary Lua semantics
// including metamethods; Raw-prefixed methods and [Table] methods operate on
// stored data directly without invoking Lua.
package lua
