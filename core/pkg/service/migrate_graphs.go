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

	"github.com/google/uuid"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// newGraphMigration returns the migration that writes each graph Arc as text
// (arc.Service.ConvertGraph). Each task of an Arc whose graph has no text form stops
// starting on its own, and its status says why.
func newGraphMigration(
	arcs *arc.Service,
	tasks *task.Service,
	statuses *status.Service,
) gorp.Migration {
	return migrate.New(
		"v63_graph_arcs_to_text",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			var all []arc.Arc
			if err := gorp.BindValues(gorp.NewRetrieve[arc.Key, *arc.Arc](), &all).
				Exec(ctx, tx); err != nil {
				return err
			}
			var changed []arc.Arc
			unconverted := make(map[arc.Key]error)
			for _, a := range all {
				if _, ok := a.Base().Source.Variant.(arc.GraphSource); !ok {
					continue
				}
				err := arcs.ConvertGraph(ctx, tx, &a)
				if errors.Is(err, graph.ErrNoText) {
					unconverted[a.Base().Key] = err
				} else if err != nil {
					return err
				}
				changed = append(changed, a)
			}
			if err := gorp.WrapWriter[arc.Key, *arc.Arc](tx).
				Set(ctx, lo.ToSlicePtr(changed)...); err != nil || len(unconverted) == 0 {
				return err
			}
			return stopGraphTasks(ctx, tx, tasks, statuses, unconverted)
		},
	)
}

// stopGraphTasks turns off the auto start of each Arc task whose Arc is in
// unconverted, and writes a status that says why the Arc did not convert.
func stopGraphTasks(
	ctx context.Context,
	tx gorp.Tx,
	tasks *task.Service,
	statuses *status.Service,
	unconverted map[arc.Key]error,
) error {
	var cfgs []arctask.Config
	if err := gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *arctask.Config](), &cfgs).
		Exec(ctx, tx); err != nil {
		return err
	}
	cfgs = lo.Filter(cfgs, func(c arctask.Config, _ int) bool {
		_, ok := unconverted[c.ArcKey]
		return ok
	})
	if len(cfgs) == 0 {
		return nil
	}
	keys := make([]task.Key, len(cfgs))
	for i := range cfgs {
		cfgs[i].AutoStart = false
		keys[i] = cfgs[i].Key
	}
	if err := gorp.WrapWriter[uuid.UUID, *arctask.Config](tx).
		Set(ctx, lo.ToSlicePtr(cfgs)...); err != nil {
		return err
	}
	var stopped []task.Task
	if err := tasks.NewRetrieve().
		Where(task.MatchKeys(keys...)).
		Entries(&stopped).
		Exec(ctx, tx); err != nil {
		return err
	}
	arcKeys := make(map[task.Key]arc.Key, len(cfgs))
	for _, c := range cfgs {
		arcKeys[c.Key] = c.ArcKey
	}
	w := statuses.NewWriter(tx)
	for _, t := range stopped {
		s := task.Status{
			Owner:   new(t.ResourceID()),
			Name:    t.Name,
			Variant: status.VariantError,
			Message: "Graph Arc not converted",
			Description: fmt.Sprintf(
				"The upgrade could not write the graph of this task's Arc as text "+
					"(%v). The Arc now holds the graph as a comment. Rewrite the Arc "+
					"in text, then start the task.",
				unconverted[arcKeys[t.Key]],
			),
			Details: task.StatusDetails{Rack: t.Rack},
			Time:    telem.Now(),
		}
		if err := w.Set(ctx, &s); err != nil {
			return err
		}
	}
	return nil
}
