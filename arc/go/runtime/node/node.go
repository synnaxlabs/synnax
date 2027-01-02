// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package node defines the core execution interface for Arc runtime nodes.
//
// Nodes are the fundamental building blocks of Arc programs. Each node represents
// a computational unit that transforms input data into output data. Nodes are
// organized into strata (layers) based on their dependencies and executed by the
// scheduler in topological order.
//
// The Node interface defines two lifecycle methods:
//   - Init: Called once when the scheduler initializes, only for stratum-0 nodes
//   - Next: Called each execution cycle when the node or its inputs change
//
// Factories create node instances from IR (intermediate representation) definitions.
package node

// Node executes computational operations within the arc runtime.
// Implementations transform input data into output data and signal changes
// to downstream nodes via the Context.MarkChanged callback.
type Node interface {
	// Next executes the node's computational logic.
	// Called each cycle when the node is in stratum-0 or when marked as changed.
	Next(ctx Context)
	// Reset is called when a stage containing this node is activated. It resets
	// internal state (e.g., timers) and one-shot edge tracking. Activation happens
	// inside a cycle, so ctx carries that cycle's timing; a node that stamps an
	// output on reset uses ctx.Now like it would in Next.
	// Nodes that embed *State get a default implementation that clears
	// one-shot state. Nodes with custom state should override and call the
	// embedded Reset() first.
	Reset(ctx Context)
	// IsOutputTruthy reports whether the output at the given 0-based
	// ordinal is truthy. Used by the scheduler to evaluate one-shot edges
	// and sequential-scope transitions — edges only fire when the source
	// output is truthy (non-zero for numeric types). Nodes that embed
	// *State automatically inherit this implementation, which indexes
	// into the output cache without any string lookup.
	IsOutputTruthy(outputIdx int) bool
}

// Deactivator is a Node that releases what it holds when its stage stops.
type Deactivator interface {
	Node
	// Deactivate is called when a stage containing this node stops. The next Reset
	// starts the node again.
	Deactivate()
}
