// Copyright 2026 Synnax Labs, Inc.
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

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// newGraphMigration returns the migration that writes each graph Arc as text
// (arc.Service.ConvertGraph). An Arc whose graph no text replaces stays as it is, and a
// warning says so. The migration runs after indexRetirement, which changes the nodes of
// a graph that names an index channel, so a graph that stops there stays a graph.
func newGraphMigration(arcs *arc.Service, statuses *status.Service) gorp.Migration {
	return migrate.New(
		"v63_graph_arcs_to_text",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			var all []arc.Arc
			if err := gorp.BindValues(gorp.NewRetrieve[arc.Key, *arc.Arc](), &all).
				Exec(ctx, tx); err != nil {
				return err
			}
			var changed []arc.Arc
			w := statuses.NewWriter(tx)
			for _, a := range all {
				if _, ok := a.Base().Source.Variant.(arc.GraphSource); !ok {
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
			}
			return gorp.WrapWriter[arc.Key, *arc.Arc](tx).
				Set(ctx, lo.ToSlicePtr(changed)...)
		},
	)
}

// keptGraphStatus returns the warning for the Arc with name, which stays a graph for
// reason.
func keptGraphStatus(name string, reason error) status.Status[any] {
	next := "The Arc does what it did before the upgrade, but the Console can no " +
		"longer edit it. To change it, create an Arc, write the program as text, then " +
		"stop this Arc and start the new one."
	if errors.Is(reason, arc.ErrGraphCompile) {
		next = "The Arc does not compile, so it does not start. To use it, create an " +
			"Arc and write the program as text."
	}
	return status.Status[any]{
		Name:    name,
		Variant: status.VariantWarning,
		Message: "Kept as a graph",
		Description: fmt.Sprintf(
			"The upgrade could not write this graph as text: %v. %s To see what the "+
				"graph does, export it: the file lists its nodes and connections.",
			reason, next,
		),
		Time: telem.Now(),
	}
}
