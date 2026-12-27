// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package fault ends the process when code recovers a hardware fault on an OS where the
// runtime can corrupt the heap while it raises the fault.
//
// On Windows hosts with Intel AMX CPUs, the exception frame that Windows writes for a
// hardware fault is larger than the space the Go runtime keeps for it, so it overwrites
// heap memory next to the goroutine stack (golang/go#81238). A process that recovers
// the fault and keeps running then runs on a heap that can be corrupt. Remove the
// package when the Go version includes the fix.
package fault

import (
	"fmt"
	"net/http"
	"os"
	"runtime"
	"runtime/debug"

	"github.com/synnaxlabs/x/errors"
)

// exitCode is the code that the runtime exits with on a panic that nothing recovers.
const exitCode = 2

// nilDereference is the message of the runtime.Error that the runtime panics with on a
// fault at an address below the first page, such as a nil pointer dereference.
const nilDereference = "runtime error: invalid memory address or nil pointer dereference"

// Guard ends the process when a site that recovers a panic finds a hardware fault. The
// zero value checks the OS that the process runs on and ends the process with os.Exit.
type Guard struct {
	// OS is the GOOS that the guard checks as. A hardware fault ends the process only
	// when it is "windows".
	//
	// [OPTIONAL] - Defaults to runtime.GOOS.
	OS string
	// Exit ends the process with a code. It must not return, except in specs.
	//
	// [OPTIONAL] - Defaults to os.Exit.
	Exit func(code int)
}

// Check writes recovered and the stack to stderr and ends the process with code 2 when
// recovered is a hardware fault and the guard checks as Windows. It skips the stack
// when the write of recovered fails. Otherwise, it does nothing. recovered is a value
// from recover, or an error that wraps one. Call Check in the deferred function that
// recovered the value, so the stack still holds the frames of the fault.
func (g Guard) Check(recovered any) {
	if g.os() != "windows" || !isHardware(recovered) {
		return
	}
	if _, err := fmt.Fprintln(
		os.Stderr,
		"fatal error: recovered a hardware fault on Windows, where the heap can be "+
			"corrupt:",
		fmt.Sprint(recovered),
	); err == nil {
		debug.PrintStack()
	}
	g.exit()
}

// Handler returns a handler that serves with handler and calls Check on each panic of
// handler, then panics again with the same value.
func (g Guard) Handler(handler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if p := recover(); p != nil {
				g.Check(p)
				panic(p)
			}
		}()
		handler.ServeHTTP(w, r)
	})
}

func (g Guard) os() string {
	if g.OS == "" {
		return runtime.GOOS
	}
	return g.OS
}

func (g Guard) exit() {
	exit := g.Exit
	if exit == nil {
		exit = os.Exit
	}
	exit(exitCode)
}

// isHardware reports whether recovered is, or wraps, a runtime.Error that the runtime
// raises for a hardware memory fault. A fault at a high address carries the address
// when debug.SetPanicOnFault is on. A fault below the first page has only its message.
func isHardware(recovered any) bool {
	err, ok := recovered.(error)
	if !ok {
		return false
	}
	var rErr runtime.Error
	if !errors.As(err, &rErr) {
		return false
	}
	if _, ok := rErr.(interface{ Addr() uintptr }); ok {
		return true
	}
	return rErr.Error() == nilDereference
}
