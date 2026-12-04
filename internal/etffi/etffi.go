// Package etffi binds EasyTier's C library (easytier-ffi, built from the
// pinned tag with its c-abi feature), which runs EasyTier networks inside
// the app's process on Android. See doc/en-us/easytier-upstream.md,
// "Android library".
//
// The library is loaded once per process with dlopen; every call is
// safe from any goroutine (the library locks its own state).
package etffi

import "errors"

// LibName is the library's file name in the app's native library folder.
const LibName = "libeasytier_ffi.so"

// ErrNotLoaded is returned before Open succeeded.
var ErrNotLoaded = errors.New("EasyTier library not loaded")

// Lib is the loaded library. Its methods implement supervisor.EasyTierLib.
type Lib struct{ l *lib }
