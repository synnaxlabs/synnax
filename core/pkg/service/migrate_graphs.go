// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/stl/op"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// newGraphMigration returns the migration that writes each graph Arc as text
// (arc.Service.ConvertGraph). An Arc whose graph no text replaces stays as it is, and a
// warning says so. The migration runs after indexRetirement, which changes the nodes of
// a graph that names an index channel, so a graph that stops there stays a graph. An
// Arc that the Driver could not start as a graph waits for a person (callStatus).
func newGraphMigration(
	arcs *arc.Service,
	racks *rack.Service,
	statuses *status.Service,
) gorp.Migration {
	return migrate.New(
		"v63_graph_arcs_to_text",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			all, err := storedArcs(ctx, tx)
			if err != nil {
				return err
			}
			var changed []arc.Arc
			w := statuses.NewWriter(tx)
			for _, a := range all {
				src, ok := a.Base().Source.Variant.(arc.GraphSource)
				if !ok {
					continue
				}
				err := arcs.ConvertGraph(ctx, tx, &a)
				if errors.Is(err, graph.ErrNoText) {
					st := keptGraphStatus(a.Base().Name, err)
					if err := w.Set(ctx, &st); err != nil {
						return err
					}
					continue
				}
				if err != nil {
					return err
				}
				changed = append(changed, a)
				if !compares(src.Graph) {
					continue
				}
				st, err := callStatus(
					ctx, tx, arcs, racks, a, arc.Calls{Compares: true},
				)
				if err != nil {
					return err
				}
				if st == nil {
					continue
				}
				if err := w.Set(ctx, st); err != nil {
					return err
				}
			}
			return gorp.WrapWriter[arc.Key, *arc.Arc](tx).
				Set(ctx, lo.ToSlicePtr(changed)...)
		},
	)
}

// compares reports whether a node of g compares samples with a function that g does not
// declare.
func compares(g graph.Graph) bool {
	return lo.SomeBy(g.Nodes, func(n graph.Node) bool {
		typ, _ := g.Inputs[n.Key]["type"].(string)
		_, declared := g.Functions.Find(typ)
		return op.IsComparison(typ) && !declared
	})
}

// newCallMigration returns the migration that writes each call in the text of an Arc of
// a function that only the compiler can call now as equal text
// (arc.Service.ConvertCalls). An Arc that the Driver could not start with such a call
// waits for a person. A call with no equal text becomes the closest form, and a warning
// says what the Arc does now (callStatus). The migration runs after each pass that
// renames a channel in a text.
func newCallMigration(
	arcs *arc.Service,
	racks *rack.Service,
	statuses *status.Service,
) gorp.Migration {
	return migrate.New(
		"v63_replace_compiler_calls",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			all, err := storedArcs(ctx, tx)
			if err != nil {
				return err
			}
			var converted []arc.Arc
			w := statuses.NewWriter(tx)
			for _, a := range all {
				calls, err := arcs.ConvertCalls(ctx, tx, &a)
				if err != nil {
					return err
				}
				if calls.Changed {
					converted = append(converted, a)
				}
				st, err := callStatus(ctx, tx, arcs, racks, a, calls)
				if err != nil {
					return err
				}
				if st == nil {
					continue
				}
				if err := w.Set(ctx, st); err != nil {
					return err
				}
			}
			// Each conversion reads the stored text of the modules that its Arc
			// imports, so the texts change together at the end.
			return gorp.WrapWriter[arc.Key, *arc.Arc](tx).
				Set(ctx, lo.ToSlicePtr(converted)...)
		},
	)
}

// heldReason tells a person why an Arc no longer starts by itself. heldDescription adds
// what to do when the Arc compiles, and heldBroken when it does not.
const (
	heldReason = "The Driver could not start this Arc before, because the Arc compares " +
		"values with a function that the Driver did not have. The upgrade turned off " +
		"its automatic start, so that nothing starts by itself. "
	heldDescription = heldReason +
		"The Arc works now. Check what the Arc does, then start it."
	heldBroken = heldReason + "After you change the Arc, start it by hand."
)

// callStatus returns the warning for a, in which calls were replaced, or nil when a
// does the same as before. It turns off the automatic start of a on a Driver when calls
// holds a comparison. The Driver had no node for one before v0.63, so such an Arc never
// ran there and must not start by itself after the upgrade.
func callStatus(
	ctx context.Context,
	tx gorp.Tx,
	arcs *arc.Service,
	racks *rack.Service,
	a arc.Arc,
	calls arc.Calls,
) (*status.Status[any], error) {
	message, description := calls.Warning()
	if calls.Compares {
		held, err := arcs.DisableAutoStart(ctx, tx, a.Base().Key, racks)
		if err != nil {
			return nil, err
		}
		switch {
		case held && calls.Broken():
			description += " " + heldBroken
		case held:
			message = "Start this Arc by hand"
			description = strings.TrimSpace(heldDescription + " " + description)
		}
	}
	if message == "" {
		return nil, nil
	}
	return &status.Status[any]{
		Name:        a.Base().Name,
		Variant:     status.VariantWarning,
		Message:     message,
		Description: description,
		Time:        telem.Now(),
	}, nil
}

// keptGraphStatus returns the warning for the Arc with name, which stays a graph for
// reason.
func keptGraphStatus(name string, reason error) status.Status[any] {
	next := "The Arc keeps working as it is, but the Console can no longer edit it. To " +
		"change it, create an Arc, write the program as text, then stop this Arc and " +
		"start the new one."
	if errors.Is(reason, arc.ErrGraphCompile) {
		next = "The Arc does not compile, so it does not start. To use it, create an " +
			"Arc and write the program as text."
	}
	return status.Status[any]{
		Name:    name,
		Variant: status.VariantWarning,
		Message: "Kept as a graph",
		Description: fmt.Sprintf(
			"The Core could not write this graph as text: %v. %s To see what the graph "+
				"does, export it: the file lists its nodes and connections.",
			reason,
			next,
		),
		Time: telem.Now(),
	}
}
