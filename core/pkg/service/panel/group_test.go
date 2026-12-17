// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package panel_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
)

var _ = svctestutil.DescribeAppliedMoves("panel", "panels", moves)

var _ = Describe("Writer in concurrent transactions", func() {
	svctestutil.ItKeepsConcurrentMoves("panel", moves)
})

func moves() svctestutil.Moves[panel.Key, *panel.Panel, panel.Action, panel.Writer] {
	return svctestutil.Moves[panel.Key, *panel.Panel, panel.Action, panel.Writer]{
		DB:        db,
		Groups:    groupSvc,
		Projects:  projectSvc,
		Project:   proj.Key,
		NewWriter: svc.NewWriter,
		New: func(name string, p project.Key) *panel.Panel {
			return &panel.Panel{Name: name, Project: &p}
		},
		Retrieve: func(
			ctx context.Context,
			snap gorp.Snapshot,
			key panel.Key,
		) (e *panel.Panel, err error) {
			e = new(panel.Panel)
			err = svc.NewRetrieve().
				Where(panel.MatchKeys(key)).
				Entry(e).
				Exec(ctx, snap)
			return e, err
		},
		Location: func(e *panel.Panel) (*group.Key, *project.Key) {
			return e.Group, e.Project
		},
		SetGroup:   setGroup,
		SetProject: setProject,
		SetName: func(name string) panel.Action {
			return panel.NewSetAction(
				panel.SetPayload{Path: []string{"name"}, Value: name},
			)
		},
		Resource: resource.TypePanel,
		HasGroup: func(
			ctx context.Context,
			snap gorp.Snapshot,
			keys []panel.Key,
			grouped bool,
		) ([]*panel.Panel, error) {
			var es []panel.Panel
			err := svc.NewRetrieve().
				Where(panel.MatchKeys(keys...)).
				Where(panel.MatchHasGroup(grouped)).
				Entries(&es).
				Exec(ctx, snap)
			return lo.ToSlicePtr(es), err
		},
		OnAction:      svc.OnAction,
		MoveGroups:    svc.MoveGroups,
		RemoveGroup:   removeGroup,
		RemoveProject: panel.NewRemoveAction(panel.RemovePayload{Key: "project"}),
	}
}

// setGroup returns the action that moves a panel into the group with key g.
func setGroup(g group.Key) panel.Action {
	return panel.NewSetAction(panel.SetPayload{Path: []string{"group"}, Value: g})
}

// setProject returns the action that moves a panel into the project with key p.
func setProject(p project.Key) panel.Action {
	return panel.NewSetAction(
		panel.SetPayload{Path: []string{"project"}, Value: p},
	)
}

// removeGroup is the action that moves a panel out of its group.
var removeGroup = panel.NewRemoveAction(panel.RemovePayload{Key: "group"})
