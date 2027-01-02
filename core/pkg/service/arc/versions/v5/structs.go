// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5

import (
	"context"
	"slices"

	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/gorp/migrate"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/encoding/msgpack"
)

// HoldStructs returns a with channelv1.HeldStruct in place of each name struct in its
// text, or in its graph and the function bodies of it.
func HoldStructs(a Arc) Arc {
	b := a.Base()
	src, ok := b.Source.Variant.(GraphSource)
	if !ok {
		return rewriteText(a, channelv1.HoldStructs)
	}
	src.Graph = RenameInGraph(
		src.Graph, channelv1.StructWord, channelv1.HeldStruct,
	)
	for i, f := range src.Graph.Functions {
		src.Graph.Functions[i].Body.Raw = channelv1.HoldStructs(f.Body.Raw)
	}
	b.Source.Variant = src
	a.SetBase(b)
	return a
}

// HoldStructMigration runs HoldStructs on every stored Arc. It runs before every pass
// that parses the text of a v0.62 Core.
var HoldStructMigration = migrate.NewEntry(
	"v63_hold_structs",
	func(_ context.Context, a Arc) (Arc, error) { return HoldStructs(a), nil },
)

// RenameInGraph returns a copy of g with the name to in place of from in each function,
// each input and output of one, and each node and edge that uses them. It does not
// change the function bodies. A node keeps the type from when that is a built-in
// function that g does not declare.
func RenameInGraph(g graph.Graph, from, to string) graph.Graph {
	rename := func(name *string) {
		if *name == from {
			*name = to
		}
	}
	_, declared := g.Functions.Find(from)
	keepType := !declared && slices.Contains(channelv1.BuiltinNames(), from)
	g.Functions, g.Edges = slices.Clone(g.Functions), slices.Clone(g.Edges)
	for i := range g.Functions {
		f := &g.Functions[i]
		f.Inputs, f.Outputs = slices.Clone(f.Inputs), slices.Clone(f.Outputs)
		rename(&f.Key)
		for j := range f.Inputs {
			rename(&f.Inputs[j].Name)
		}
		for j := range f.Outputs {
			rename(&f.Outputs[j].Name)
		}
	}
	for i := range g.Edges {
		for _, h := range []*ir.Handle{&g.Edges[i].Source, &g.Edges[i].Target} {
			rename(&h.Param)
		}
	}
	inputs := make(map[string]msgpack.EncodedJSON, len(g.Inputs))
	for node, values := range g.Inputs {
		renamed := make(msgpack.EncodedJSON, len(values))
		for name, value := range values {
			if called, ok := value.(string); ok && name == "type" && !keepType {
				rename(&called)
				value = called
			}
			rename(&name)
			renamed[name] = value
		}
		inputs[node] = renamed
	}
	if g.Inputs != nil {
		g.Inputs = inputs
	}
	return g
}
