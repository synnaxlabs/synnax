// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package analyzer

import (
	"fmt"

	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/constraints"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/literal"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// ResolveNodeTypes checks type compatibility across edges, unifies the constraint
// system, applies substitutions to resolve concrete types in node inputs and outputs,
// and verifies that every required input is satisfied by an incoming edge. A required
// input is one whose parameter has no default Value; leaving it unconnected would force
// the runtime to materialize a series from a nil value, so it is rejected here as a
// diagnostic instead. It also clears the default Value of any input fed by an edge,
// leaving a nil Value as the sole marker of an edge-fed input. It gives each other
// Value the Go type of a literal of the input's type, and reports one that the type
// cannot hold.
func ResolveNodeTypes(
	nodes ir.Nodes,
	edges ir.Edges,
	cs *constraints.System,
	diag *diagnostics.Diagnostics,
) bool {
	for _, edge := range edges {
		if !checkEdgeType(nodes, edge, cs, diag) {
			return false
		}
	}
	if err := cs.Unify(); err != nil {
		addUnificationError(diag, err, nil)
		return false
	}
	for idx, n := range nodes {
		for j, p := range n.Outputs {
			nodes[idx].Outputs[j].Type = cs.ApplySubstitutions(p.Type)
		}
		for j, p := range n.Inputs {
			nodes[idx].Inputs[j].Type = cs.ApplySubstitutions(p.Type)
		}
	}
	inputsSatisfied := checkRequiredInputs(nodes, edges, diag)
	valuesFit := coerceInputs(nodes, diag)
	return checkStableInputs(nodes, diag) && valuesFit && inputsSatisfied
}

// checkEdgeType checks that the edge's source output fits its target input. It returns
// false when an endpoint is missing or the types do not match.
func checkEdgeType(
	nodes ir.Nodes,
	edge ir.Edge,
	cs *constraints.System,
	diag *diagnostics.Diagnostics,
) bool {
	sourceNode, ok := nodes.Find(edge.Source.Node)
	if !ok {
		diag.Add(diagnostics.Errorf(nil,
			"edge source node '%s' not found", edge.Source.Node))
		return false
	}
	sourceParam, ok := sourceNode.Outputs.Get(edge.Source.Param)
	if !ok {
		diag.Add(diagnostics.Errorf(nil,
			"output '%s' not found in node '%s' (%s)",
			edge.Source.Param, edge.Source.Node, symbol.FunctionName(sourceNode.Type)))
		return false
	}
	targetNode, ok := nodes.Find(edge.Target.Node)
	if !ok {
		diag.Add(diagnostics.Errorf(nil,
			"edge target node '%s' not found", edge.Target.Node))
		return false
	}
	targetParam, ok := targetNode.Inputs.Get(edge.Target.Param)
	if !ok {
		return true
	}
	edgeDesc := fmt.Sprintf(
		"edge from '%s' output '%s' to '%s' input '%s'",
		symbol.FunctionName(sourceNode.Type),
		edge.Source.Param,
		symbol.FunctionName(targetNode.Type),
		edge.Target.Param,
	)
	if err := atypes.Check(
		cs,
		targetParam.Type,
		sourceParam.Type,
		nil,
		edgeDesc,
	); err != nil {
		diag.Add(diagnostics.Error(err, nil))
		return false
	}
	return true
}

// checkRequiredInputs reports each input that has no edge and no default value, and
// clears the default value of each edge-fed input.
func checkRequiredInputs(
	nodes ir.Nodes,
	edges ir.Edges,
	diag *diagnostics.Diagnostics,
) bool {
	connected := set.New[ir.Handle]()
	for _, edge := range edges {
		connected.Add(edge.Target)
	}
	satisfied := true
	for ni := range nodes {
		for pi := range nodes[ni].Inputs {
			p := nodes[ni].Inputs[pi]
			if connected.Contains(ir.Handle{Node: nodes[ni].Key, Param: p.Name}) {
				// An edge supplies this input's value, so drop any default; a nil
				// Value then marks the input as edge-fed.
				nodes[ni].Inputs[pi].Value = nil
				continue
			}
			// A var ref input is bound to its variable's node at runtime.
			if p.Type.Kind == types.KindVarRef {
				continue
			}
			if p.Value != nil {
				continue
			}
			diag.Add(codes.FlowConnection.Atf(
				nil,
				"node '%s' (%s) missing required input '%s'",
				nodes[ni].Key,
				symbol.FunctionName(nodes[ni].Type),
				p.Name,
			))
			satisfied = false
		}
	}
	return satisfied
}

// coerceInputs replaces the value of each input with literal.Coerce of it, and reports
// each value that the type of its input cannot hold.
func coerceInputs(nodes ir.Nodes, diag *diagnostics.Diagnostics) bool {
	fit := true
	for _, n := range nodes {
		for i, p := range n.Inputs {
			// The value of a var ref input is that of its variable, in the type of the
			// variable.
			if p.Value == nil || p.Type.Kind == types.KindVarRef {
				continue
			}
			value, err := literal.Coerce(p.Value, p.Type)
			if err != nil {
				diag.Add(diagnostics.Error(
					errors.Wrapf(err, "input '%s' of node '%s'", p.Name, n.Key), nil,
				))
				fit = false
				continue
			}
			n.Inputs[i].Value = value
		}
	}
	return fit
}

// checkStableInputs rejects stable.for nodes whose resolved input is not a fixed-size
// type: the runtimes compare and copy raw fixed-density samples.
func checkStableInputs(nodes ir.Nodes, diag *diagnostics.Diagnostics) bool {
	ok := true
	for _, n := range nodes {
		if n.Type != "stable_for" && n.Type != "stable.for" {
			continue
		}
		p, found := n.Inputs.Get(ir.DefaultInputParam)
		if !found {
			continue
		}
		if t := p.Type.Unwrap(); !t.IsNumeric() && !t.IsBool() {
			diag.Add(codes.TypeMismatch.Atf(
				nil,
				"stable.for input must be a numeric or bool type, got %s",
				t,
			))
			ok = false
		}
	}
	return ok
}
