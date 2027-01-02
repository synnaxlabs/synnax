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
	"slices"
	"strings"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/program"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// Config provides dependencies and context for creating node instances.
type Config struct {
	alamos.Instrumentation
	// Node is the IR definition for this node.
	Node ir.Node
	// State holds the inputs and outputs of the node.
	State *State
	// Program contains the Arc program for accessing global state and functions.
	Program program.Program
}

// Factory creates node instances from IR definitions. Implementations check the node
// type and return query.ErrNotFound if they cannot handle the given type.
type Factory interface {
	// Create constructs a node from the given configuration. Returns query.ErrNotFound
	// if this factory cannot handle cfg.Node.Type.
	Create(cfg Config) (Node, error)
}

// moduleNamer is an optional interface for a factory that belongs to a module (e.g.
// "time"). The CompoundFactory gives such a factory only the node types that the module
// qualifies, such as "time.interval", with the module prefix removed.
type moduleNamer interface{ ModuleName() string }

// bareNamer is an optional interface for a module factory that also creates nodes of
// some bare types, such as the deprecated "interval" for "time.interval".
type bareNamer interface{ BareNames() []string }

// CompoundFactory creates a node with the factories that own its type:
//   - A type with a module prefix goes to the factories of that module, with the
//     prefix removed. Factories without a module see the full type first, since a
//     program function is keyed by its qualified name.
//   - A bare type goes to the factories without a module, then to the module
//     factories that list it as a bare name.
//
// Within each group, the factories are tried in order. A factory that returns
// query.ErrNotFound is skipped; any other error is returned immediately.
//
// The node does not run in a cycle where one of its computed arguments has no value.
type CompoundFactory []Factory

func (f CompoundFactory) Create(cfg Config) (Node, error) {
	n, err := f.createUnguarded(cfg)
	if err != nil || cfg.State == nil {
		return n, err
	}
	arguments := cfg.State.computedArguments()
	if len(arguments) == 0 {
		return n, nil
	}
	return &guardedNode{Node: n, arguments: arguments}, nil
}

// guardedNode runs its node only when each computed argument has a value. Without it, a
// node of the standard library takes the zero of the argument after a runtime error.
type guardedNode struct {
	Node
	// arguments are the outputs of the nodes that compute the arguments. One is empty
	// after a runtime error in its node.
	arguments []*value
}

func (g *guardedNode) Next(ctx Context) {
	for _, argument := range g.arguments {
		if len(argument.data.Data) == 0 {
			return
		}
	}
	g.Node.Next(ctx)
}

func (f CompoundFactory) createUnguarded(cfg Config) (Node, error) {
	n, err := f.create(cfg, func(factory Factory) bool {
		return moduleOf(factory) == ""
	})
	if !errors.Is(err, query.ErrNotFound) {
		return n, err
	}
	if modulePrefix, bare, ok := strings.CutLast(cfg.Node.Type, "."); ok {
		cfg.Node.Type = bare
		return f.create(cfg, func(factory Factory) bool {
			return moduleOf(factory) == modulePrefix
		})
	}
	return f.create(cfg, func(factory Factory) bool {
		namer, ok := factory.(bareNamer)
		return ok && slices.Contains(namer.BareNames(), cfg.Node.Type)
	})
}

func moduleOf(factory Factory) string {
	if namer, ok := factory.(moduleNamer); ok {
		return namer.ModuleName()
	}
	return ""
}

func (f CompoundFactory) create(cfg Config, owns func(Factory) bool) (Node, error) {
	for _, factory := range f {
		if !owns(factory) {
			continue
		}
		n, err := factory.Create(cfg)
		if err == nil {
			return n, nil
		}
		if errors.Is(err, query.ErrNotFound) {
			continue
		}
		return nil, err
	}
	return nil, query.ErrNotFound
}
