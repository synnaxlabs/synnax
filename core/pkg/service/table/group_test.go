// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package table_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/defaults"
)

var _ = svctestutil.DescribeAppliedMoves("table", "tables", moves)

var _ = Describe("Writer in concurrent transactions", func() {
	svctestutil.ItKeepsConcurrentMoves("table", moves)
})

func moves() svctestutil.Moves[table.Key, *table.Table, table.Action, table.Writer] {
	return svctestutil.Moves[table.Key, *table.Table, table.Action, table.Writer]{
		DB:        db,
		Groups:    groupSvc,
		Projects:  projectSvc,
		Project:   proj.Key,
		NewWriter: svc.NewWriter,
		New: func(name string, p project.Key) *table.Table {
			return new(defaults.Fill(table.Table{Name: name, Project: &p}))
		},
		NewInGroup: func(name string, g group.Key, p *project.Key) *table.Table {
			return new(defaults.Fill(table.Table{Name: name, Group: &g, Project: p}))
		},
		Retrieve: func(
			ctx context.Context,
			snap gorp.Snapshot,
			key table.Key,
		) (*table.Table, error) {
			var e table.Table
			if err := svc.NewRetrieve().
				Where(table.MatchKeys(key)).
				Entry(&e).
				Exec(ctx, snap); err != nil {
				return nil, err
			}
			return &e, nil
		},
		Location: func(e *table.Table) (*group.Key, *project.Key) {
			return e.Group, e.Project
		},
		SetGroup:   setGroup,
		SetProject: setProject,
		SetName: func(name string) table.Action {
			return table.NewSetAction(
				table.SetPayload{Path: []string{"name"}, Value: name},
			)
		},
		Resource: resource.TypeTable,
		HasGroup: func(
			ctx context.Context,
			snap gorp.Snapshot,
			keys []table.Key,
			grouped bool,
		) ([]*table.Table, error) {
			var es []table.Table
			err := svc.NewRetrieve().
				Where(table.MatchKeys(keys...)).
				Where(table.MatchHasGroup(grouped)).
				Entries(&es).
				Exec(ctx, snap)
			return lo.ToSlicePtr(es), err
		},
		OnAction:      svc.OnAction,
		MoveGroups:    svc.MoveGroups,
		RemoveGroup:   removeGroup,
		RemoveProject: table.NewRemoveAction(table.RemovePayload{Key: "project"}),
	}
}

// setGroup returns the action that moves a table into the group with key g.
func setGroup(g group.Key) table.Action {
	return table.NewSetAction(table.SetPayload{Path: []string{"group"}, Value: g})
}

// setProject returns the action that moves a table into the project with key p.
func setProject(p project.Key) table.Action {
	return table.NewSetAction(
		table.SetPayload{Path: []string{"project"}, Value: p},
	)
}

// removeGroup is the action that moves a table out of its group.
var removeGroup = table.NewRemoveAction(table.RemovePayload{Key: "group"})
