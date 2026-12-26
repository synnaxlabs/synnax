// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package node

import (
	"context"

	"github.com/synnaxlabs/x/telem"
)

// RunReason indicates what triggered the current scheduler run.
type RunReason int

//go:generate go tool stringer -type=RunReason
const (
	// ReasonTimerTick indicates the scheduler ran due to timer expiration.
	ReasonTimerTick RunReason = iota
	// ReasonChannelInput indicates the scheduler ran due to input data arrival.
	ReasonChannelInput
)

// Cycle carries the timing shared by every producer in one scheduler pass. The
// runtime loop reads the clock once, builds a Cycle, and hands it to Scheduler.Next;
// nothing downstream reads a clock of its own.
type Cycle struct {
	// Now is the wall clock sampled once at the top of the pass. Producers that
	// have no upstream timestamp to carry forward stamp their output from it, so
	// everything one pass writes shares a single reference.
	Now telem.TimeStamp
	// Elapsed is the time elapsed since the runtime started.
	// Used by time-based nodes (interval, wait) to track timing.
	Elapsed telem.TimeSpan
	// Reason indicates what triggered this scheduler run (timer tick or channel input).
	// Time-based nodes should only fire when Reason is ReasonTimerTick.
	Reason RunReason
}

// Context carries runtime execution state and callbacks for node execution.
// It embeds context.Context for cancellation, deadlines, and values.
type Context struct {
	context.Context
	// Cycle is the timing of the scheduler pass the node runs in.
	Cycle
	// MarkChanged signals that an output has new data, identified by the
	// output's 0-based position in the owning ir.Node's Outputs slice.
	// This triggers dependent nodes to execute in the next scheduler pass.
	// Zero hash lookups on the hot path.
	MarkChanged func(outputIdx int)
	// MarkSelfChanged requests that this node be re-executed on the next
	// scheduler cycle without requiring upstream re-triggering. Used by
	// nodes like Wait that need multiple ticks to complete after activation.
	MarkSelfChanged func()
	// MarkDone records that the node performed its work this cycle. A step whose
	// node has no outputs completes on it.
	MarkDone func()
	// SetDeadline reports the absolute elapsed time at which this node next
	// needs a TimerTick. The scheduler tracks the minimum across all nodes
	// and uses it to wake the loop at the right time.
	SetDeadline func(telem.TimeSpan)
	// ReserveStamps takes n distinct timestamps from the cycle and returns the first;
	// the rest follow 1 ns apart. Reservations in one pass never overlap, and the
	// runtime's clock resumes above the last stamp reserved.
	ReserveStamps func(n int) telem.TimeStamp
	// ReportError reports a runtime error without stopping execution.
	// The node should continue where possible, using safe defaults.
	ReportError func(err error)
}

// Warning is an error that a node reports while it still runs correctly. The runtime
// shows it as a warning status with Message, and with Description as its reason.
type Warning struct {
	// Message is what happened, in one short line.
	Message string
	// Description is why, and what to do now, in full sentences.
	Description string
}

var _ error = Warning{}

// Error implements error.
func (w Warning) Error() string { return w.Message + ": " + w.Description }
