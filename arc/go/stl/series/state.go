// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package series

import (
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

const (
	// MaxBytes is the most bytes of series a ProgramState holds at once. Clear and
	// Release free them. Each handle also counts HandleBytes. At each sample of a
	// cycle, the series outputs of a node so far may also pass the series inputs it
	// loaded so far by at most MaxBytes, or the cycle fails with ErrLimit.
	MaxBytes = 64 << 20
	// HandleBytes is the cost that each handle adds to MaxBytes.
	HandleBytes = 64
)

// ErrLimit is the panic value of Store, StoreView, Mutable, and SetString when a series
// would pass MaxBytes. A host function that panics traps the guest call that made it. A
// WASM node also fails a cycle with ErrLimit when its series outputs pass their bound.
var ErrLimit = errors.New("program made too many series in one cycle")

// ProgramState manages transient series handles.
// Handles are short-lived references used within a single execution cycle
// and cleared on each flush.
type ProgramState struct {
	series map[uint32]telem.Series
	// views holds the handles that StoreView made and no write has copied yet.
	views   set.Set[uint32]
	counter uint32
	bytes   int64
	// overflowed is set when a unit conversion stopped at the bounds of its type, and
	// reported after TakeUnitOverflow returned true.
	overflowed, reported bool
}

// NewProgramState creates a new ProgramState.
func NewProgramState() *ProgramState {
	return &ProgramState{
		series:  make(map[uint32]telem.Series),
		views:   make(set.Set[uint32]),
		counter: 1,
	}
}

// Store stores a series that the caller allocated for it and returns a handle for
// later retrieval. It panics with ErrLimit when the series would pass MaxBytes.
func (s *ProgramState) Store(series telem.Series) uint32 {
	return s.store(series, HandleBytes+int64(series.Size()))
}

// StoreView stores a series that shares its data with memory held elsewhere, such as
// a stateful variable. Only its handle counts toward MaxBytes. A write through
// Mutable copies the series first, so the write does not reach that memory.
func (s *ProgramState) StoreView(series telem.Series) uint32 {
	handle := s.store(series, HandleBytes)
	s.views.Add(handle)
	return handle
}

// SetUnitOverflow records that a unit conversion stopped at the bounds of its type.
func (s *ProgramState) SetUnitOverflow() { s.overflowed = true }

// TakeUnitOverflow returns true one time after a unit conversion stopped at the bounds
// of its type, however many conversions do.
func (s *ProgramState) TakeUnitOverflow() bool {
	if s.reported || !s.overflowed {
		return false
	}
	s.reported = true
	return true
}

func (s *ProgramState) store(series telem.Series, cost int64) uint32 {
	s.charge(cost)
	handle := s.counter
	s.counter++
	s.series[handle] = series
	return handle
}

func (s *ProgramState) charge(cost int64) {
	s.checkRoom(cost)
	s.bytes += cost
}

// checkRoom panics with ErrLimit when cost more bytes would pass MaxBytes.
func (s *ProgramState) checkRoom(cost int64) {
	if s.bytes+cost > MaxBytes {
		panic(ErrLimit)
	}
}

// Get retrieves a series by its handle.
func (s *ProgramState) Get(handle uint32) (telem.Series, bool) {
	series, ok := s.series[handle]
	return series, ok
}

// Mutable retrieves a series by its handle for a write in place. The series of a view
// becomes a copy, which counts toward MaxBytes.
func (s *ProgramState) Mutable(handle uint32) (telem.Series, bool) {
	series, ok := s.series[handle]
	if ok && s.views.Contains(handle) {
		s.charge(int64(series.Size()))
		series = series.DeepCopy()
		s.series[handle] = series
		s.views.Remove(handle)
	}
	return series, ok
}

// SetString sets the sample at index of a str series, where a negative index counts
// from the end. It does nothing for an unknown handle, and panics when index is outside
// the series. The bytes that the series grows by count toward MaxBytes. The write does
// not reach the memory that a view shares.
func (s *ProgramState) SetString(handle, index uint32, value string) {
	series, ok := s.series[handle]
	if !ok {
		return
	}
	replaced := ReplaceString(series, MustIndex(series, index), value)
	cost := int64(replaced.Size())
	if !s.views.Contains(handle) {
		cost = max(cost-int64(series.Size()), 0)
	}
	s.charge(cost)
	s.series[handle] = replaced
	s.views.Remove(handle)
}

// Clear removes all stored series and resets the counter.
func (s *ProgramState) Clear() {
	clear(s.series)
	clear(s.views)
	s.counter = 1
	s.bytes = 0
}

// Mark is a point in the handles of a ProgramState. Release frees the handles made
// after it.
type Mark struct {
	counter uint32
	bytes   int64
}

// Mark returns the current point in the handles, for a later Release.
func (s *ProgramState) Mark() Mark { return Mark{counter: s.counter, bytes: s.bytes} }

// Release deletes each handle made since m and returns its bytes to MaxBytes. Handles
// made before m stay. m must come from a Mark after the last Clear, with no write to a
// handle made before m since then.
func (s *ProgramState) Release(m Mark) {
	for handle := m.counter; handle < s.counter; handle++ {
		delete(s.series, handle)
		s.views.Remove(handle)
	}
	s.counter, s.bytes = m.counter, m.bytes
}
