// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/defaults"
)

var _ = svctestutil.DescribeAppliedMoves("log", "logs", moves)

var _ = Describe("Writer in concurrent transactions", func() {
	svctestutil.ItKeepsConcurrentMoves("log", moves)
})

func moves() svctestutil.Moves[log.Key, *log.Log, log.Action, log.Writer] {
	return svctestutil.Moves[log.Key, *log.Log, log.Action, log.Writer]{
		DB:        db,
		Groups:    groupSvc,
		Projects:  projectSvc,
		Project:   proj.Key,
		NewWriter: svc.NewWriter,
		New: func(name string, p project.Key) *log.Log {
			return new(defaults.Fill(log.Log{Name: name, Project: &p}))
		},
		NewInGroup: func(name string, g group.Key, p *project.Key) *log.Log {
			return new(defaults.Fill(log.Log{Name: name, Group: &g, Project: p}))
		},
		Retrieve: func(
			ctx context.Context,
			snap gorp.Snapshot,
			key log.Key,
		) (*log.Log, error) {
			var e log.Log
			if err := svc.NewRetrieve().
				Where(log.MatchKeys(key)).
				Entry(&e).
				Exec(ctx, snap); err != nil {
				return nil, err
			}
			return &e, nil
		},
		Location: func(e *log.Log) (*group.Key, *project.Key) {
			return e.Group, e.Project
		},
		SetGroup:   setGroup,
		SetProject: setProject,
		SetName: func(name string) log.Action {
			return log.NewSetAction(log.SetPayload{Path: []string{"name"}, Value: name})
		},
		Resource: resource.TypeLog,
		HasGroup: func(
			ctx context.Context,
			snap gorp.Snapshot,
			keys []log.Key,
			grouped bool,
		) ([]*log.Log, error) {
			var es []log.Log
			err := svc.NewRetrieve().
				Where(log.MatchKeys(keys...)).
				Where(log.MatchHasGroup(grouped)).
				Entries(&es).
				Exec(ctx, snap)
			return lo.ToSlicePtr(es), err
		},
		OnAction:      svc.OnAction,
		MoveGroups:    svc.MoveGroups,
		RemoveGroup:   removeGroup,
		RemoveProject: log.NewRemoveAction(log.RemovePayload{Key: "project"}),
	}
}

// setGroup returns the action that moves a log into the group with key g.
func setGroup(g group.Key) log.Action {
	return log.NewSetAction(log.SetPayload{Path: []string{"group"}, Value: g})
}

// setProject returns the action that moves a log into the project with key p.
func setProject(p project.Key) log.Action {
	return log.NewSetAction(
		log.SetPayload{Path: []string{"project"}, Value: p},
	)
}

// removeGroup is the action that moves a log out of its group.
var removeGroup = log.NewRemoveAction(log.RemovePayload{Key: "group"})
