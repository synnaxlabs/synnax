// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ir

import (
	"fmt"
	"strings"

	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/tree"
)

// IsEntryNode reports whether n is an entry node: it reads no channels and has no
// incoming edges, except the ones that name a channel that it writes. Entry nodes fire
// once per activation.
func (n Node) IsEntryNode(edges Edges) bool {
	if len(n.Channels.Read) > 0 {
		return false
	}
	for i := range edges {
		target := &edges[i].Target
		if target.Node == n.Key && !n.WritesThrough(target.Param) {
			return false
		}
	}
	return true
}

// WritesThrough reports whether the input param of n names a channel and n reads no
// channel. An edge into param then gives n the channel to write and never runs n.
func (n Node) WritesThrough(param string) bool {
	if len(n.Channels.Read) > 0 {
		return false
	}
	for i := range n.Inputs {
		if n.Inputs[i].Name == param {
			return n.Inputs[i].Type.Kind == types.KindChan
		}
	}
	return false
}

// HoldsChannel reports whether n is the variable node of a channel alias, which holds
// the key of the channel that the alias names now.
func (n Node) HoldsChannel() bool {
	return n.Type == "variable" && len(n.Outputs) > 0 &&
		n.Outputs[0].Type.Kind == types.KindChan
}

// IsOnceNode reports whether n is an entry node that initializes a stateful
// variable. A once node fires on the first activation of its scope only.
func (n Node) IsOnceNode(nodes Nodes, edges Edges) bool {
	if !n.IsEntryNode(edges) {
		return false
	}
	for _, e := range edges {
		if e.Source.Node != n.Key {
			continue
		}
		target, ok := nodes.Find(e.Target.Node)
		if ok && target.Type == "stateful_variable" && len(target.Inputs) > 0 &&
			e.Target.Param == target.Inputs[0].Name {
			return true
		}
	}
	return false
}

// String returns the string representation of the node.
func (n Node) String() string { return n.stringWithPrefix("") }

// stringWithPrefix returns the string representation with tree formatting.
func (n Node) stringWithPrefix(prefix string) string {
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "%s (type: %s)\n", n.Key, n.Type)

	hasInputs := len(n.Inputs) > 0
	hasOutputs := len(n.Outputs) > 0

	isLast := !hasInputs && !hasOutputs
	b.WriteString(prefix)
	b.WriteString(tree.Prefix(isLast))
	b.WriteString("channels: ")
	b.WriteString(n.Channels.String())
	b.WriteString("\n")

	if hasInputs {
		isLast = !hasOutputs
		b.WriteString(prefix)
		b.WriteString(tree.Prefix(isLast))
		b.WriteString("inputs: ")
		b.WriteString(n.Inputs.String())
		b.WriteString("\n")
	}

	if hasOutputs {
		b.WriteString(prefix)
		b.WriteString(tree.Prefix(true))
		b.WriteString("outputs: ")
		b.WriteString(n.Outputs.String())
		b.WriteString("\n")
	}

	return b.String()
}
