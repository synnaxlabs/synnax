// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"runtime"
	"slices"
	"sync"

	"github.com/synnaxlabs/x/fault"
)

type hardwareFault struct{}

var _ runtime.Error = hardwareFault{}

func (hardwareFault) RuntimeError() {}

func (hardwareFault) Error() string {
	return "runtime error: invalid memory address or nil pointer dereference"
}

// HardwareFault is a panic value that a fault.Guard reads as the fault of a nil pointer
// dereference. A spec panics with it to reach the path of that fault with no real
// memory fault, which is not safe to recover on Windows.
var HardwareFault runtime.Error = hardwareFault{}

// ExitRecorder records the codes that a fault.Guard exits with, in place of ending the
// process. Safe for concurrent use.
type ExitRecorder struct {
	mu    sync.Mutex
	codes []int
}

// Guard returns a fault.Guard that checks as on os and records its exits in r.
func (r *ExitRecorder) Guard(os string) fault.Guard {
	return fault.Guard{OS: os, Exit: r.exit}
}

// Codes returns the exit codes recorded so far, in order.
func (r *ExitRecorder) Codes() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.codes)
}

func (r *ExitRecorder) exit(code int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.codes = append(r.codes, code)
}
