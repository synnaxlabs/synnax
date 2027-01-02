// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package ir provides the intermediate representation (IR) for Arc programs.
//
// The IR represents a compiled Arc program as a dataflow graph consisting of:
//
//   - Functions: Template definitions for reusable computations (STL and user
//     functions)
//   - Nodes: Instantiated functions in the dataflow graph
//   - Edges: Dataflow connections between node parameters (Handle-to-Handle mappings)
//   - Strata: Execution stratification for deterministic, glitch-free reactive
//     execution
//
// # Compilation Pipeline
//
// The IR fits into the Arc compilation pipeline as follows:
//
//	Parser → AST → Analyzer → Symbol Table + Types → IR Builder → IR → Compiler → WASM
//
// # Core Concepts
//
// Functions are templates that define reusable computations with typed inputs and
// outputs. They are analogous to function signatures in traditional languages but can
// represent both pure functions and stateful reactive functions.
//
// Nodes are concrete instantiations of Functions in the dataflow graph. Each node has a
// unique key, references its function type, and declares its input/output parameter
// types and the channels it reads and writes. Nodes are the executable units of Arc
// programs.
//
// Edges represent dataflow connections. Each edge connects a source Handle (node +
// parameter) to a target Handle (node + parameter), forming the dependency graph that
// determines execution order and data routing.
//
// Root is a Scope (the unified Layer 2 execution primitive) whose strata organize
// module-scope reactive flow and whose nested Scope members capture top-level stages
// and sequences.
package ir

import (
	"fmt"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/tree"
)

// AnonymousPrefix names the synthetic scopes lowered from anonymous stage/sequence flow
// targets, so the analyzer can detect and resolve them by key.
const AnonymousPrefix = "__inline_"

const (
	// DefaultOutputParam is the parameter name for single-output functions.
	DefaultOutputParam = "output"
	// DefaultInputParam is the parameter name for single-input functions.
	DefaultInputParam = "input"
	// LHSInputParam is the left-hand side parameter name for binary operators.
	LHSInputParam = "a"
	// RHSInputParam is the right-hand side parameter name for binary operators.
	RHSInputParam = "b"
	// DoneParam names the pseudo-output a node marks after its body runs, so a
	// transition on it can complete a step whose node has no outputs.
	DoneParam = "$done"
)

// WithRuntimeUnits returns a copy of i with only the units that a runtime reads, as
// types.ParamsWithRuntimeUnits does. Two programs that differ only in the other units
// do the same.
func (i IR) WithRuntimeUnits() IR {
	i.Functions = lo.Map(i.Functions, func(f Function, _ int) Function {
		f.Inputs = types.ParamsWithRuntimeUnits(f.Inputs)
		f.Outputs = types.ParamsWithRuntimeUnits(f.Outputs)
		return f
	})
	i.Nodes = lo.Map(i.Nodes, func(n Node, _ int) Node {
		n.Inputs = types.ParamsWithRuntimeUnits(n.Inputs)
		n.Outputs = types.ParamsWithRuntimeUnits(n.Outputs)
		return n
	})
	return i
}

func (i *IR) IsZero() bool {
	return len(i.Functions) == 0 &&
		len(i.Nodes) == 0 &&
		len(i.Edges) == 0 &&
		i.Root.IsZero() &&
		i.Symbols == nil &&
		i.TypeMap == nil &&
		i.FmtStrings == nil
}

// String returns the string representation of the IR.
func (i *IR) String() string { return i.stringWithPrefix("") }

// stringWithPrefix returns the string representation with tree formatting.
func (i *IR) stringWithPrefix(prefix string) string {
	var b strings.Builder

	hasFunctions := len(i.Functions) > 0
	hasNodes := len(i.Nodes) > 0
	hasEdges := len(i.Edges) > 0
	hasRoot := !i.Root.IsZero()

	if hasFunctions {
		isLast := !hasNodes && !hasEdges && !hasRoot
		i.writeFunctions(&b, prefix, isLast)
	}

	if hasNodes {
		isLast := !hasEdges && !hasRoot
		i.writeNodes(&b, prefix, isLast)
	}

	if hasEdges {
		isLast := !hasRoot
		i.writeEdges(&b, prefix, isLast)
	}

	if hasRoot {
		i.writeRoot(&b, prefix)
	}

	return b.String()
}

func (i *IR) writeFunctions(b *strings.Builder, prefix string, last bool) {
	b.WriteString(prefix)
	b.WriteString(tree.Prefix(last))
	lo.Must(fmt.Fprintf(b, "Functions (%d)\n", len(i.Functions)))
	childPrefix := prefix + tree.Indent(last)
	for j, f := range i.Functions {
		isLast := j == len(i.Functions)-1
		b.WriteString(childPrefix)
		b.WriteString(tree.Prefix(isLast))
		b.WriteString(f.StringWithPrefix(childPrefix + tree.Indent(isLast)))
	}
}

func (i *IR) writeNodes(b *strings.Builder, prefix string, last bool) {
	b.WriteString(prefix)
	b.WriteString(tree.Prefix(last))
	lo.Must(fmt.Fprintf(b, "Nodes (%d)\n", len(i.Nodes)))
	childPrefix := prefix + tree.Indent(last)
	for j, n := range i.Nodes {
		isLast := j == len(i.Nodes)-1
		b.WriteString(childPrefix)
		b.WriteString(tree.Prefix(isLast))
		b.WriteString(n.stringWithPrefix(childPrefix + tree.Indent(isLast)))
	}
}

func (i *IR) writeEdges(b *strings.Builder, prefix string, last bool) {
	b.WriteString(prefix)
	b.WriteString(tree.Prefix(last))
	lo.Must(fmt.Fprintf(b, "Edges (%d)\n", len(i.Edges)))
	childPrefix := prefix + tree.Indent(last)
	for j, e := range i.Edges {
		isLast := j == len(i.Edges)-1
		b.WriteString(childPrefix)
		b.WriteString(tree.Prefix(isLast))
		b.WriteString(e.String())
		b.WriteString("\n")
	}
}

func (i *IR) writeRoot(b *strings.Builder, prefix string) {
	b.WriteString(prefix)
	b.WriteString(tree.Prefix(true))
	b.WriteString("Root\n")
	childPrefix := prefix + tree.Indent(true)
	b.WriteString(i.Root.stringWithPrefix(childPrefix))
}
