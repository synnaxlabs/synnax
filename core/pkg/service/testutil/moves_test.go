// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/testutil"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/defaults"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Moves", Ordered, func() {
	var (
		db    *gorp.DB
		layer *service.Layer
		proj  project.Project
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := disttestutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
	})
	BeforeEach(func(ctx SpecContext) {
		proj = project.Project{Name: uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
	})
	moves := func() testutil.Moves[log.Key, *log.Log, log.Action, log.Writer] {
		return testutil.Moves[log.Key, *log.Log, log.Action, log.Writer]{
			DB:        db,
			Groups:    layer.Group,
			Projects:  layer.Project,
			Project:   proj.Key,
			NewWriter: layer.Log.NewWriter,
			New: func(name string, p project.Key) *log.Log {
				return new(defaults.Fill(log.Log{Name: name, Project: &p}))
			},
			Retrieve: func(
				ctx context.Context,
				snap gorp.Snapshot,
				key log.Key,
			) (l *log.Log, err error) {
				l = new(log.Log)
				err = layer.Log.NewRetrieve().
					Where(log.MatchKeys(key)).
					Entry(l).
					Exec(ctx, snap)
				return l, err
			},
			Location: func(l *log.Log) (*group.Key, *project.Key) {
				return l.Group, l.Project
			},
			SetGroup: func(g group.Key) log.Action {
				return log.NewSetAction(
					log.SetPayload{Path: []string{"group"}, Value: g},
				)
			},
			SetProject: func(p project.Key) log.Action {
				return log.NewSetAction(
					log.SetPayload{Path: []string{"project"}, Value: p},
				)
			},
			SetName: func(name string) log.Action {
				return log.NewSetAction(
					log.SetPayload{Path: []string{"name"}, Value: name},
				)
			},
			Resource: resource.TypeLog,
			HasGroup: func(
				ctx context.Context,
				snap gorp.Snapshot,
				keys []log.Key,
				grouped bool,
			) ([]*log.Log, error) {
				var logs []log.Log
				err := layer.Log.NewRetrieve().
					Where(log.MatchKeys(keys...)).
					Where(log.MatchHasGroup(grouped)).
					Entries(&logs).
					Exec(ctx, snap)
				return lo.ToSlicePtr(logs), err
			},
			OnAction:    layer.Log.OnAction,
			MoveGroups:  layer.Log.MoveGroups,
			RemoveGroup: log.NewRemoveAction(log.RemovePayload{Key: "group"}),
			RemoveProject: log.NewRemoveAction(
				log.RemovePayload{Key: "project"},
			),
		}
	}
	set := func(path string, value any) color.Action {
		return color.NewSetAction(
			color.SetPayload{Path: []string{path}, Value: value},
		)
	}
	remove := func(key string) color.Action {
		return color.NewRemoveAction(color.RemovePayload{Key: key})
	}
	tieredMoves := func() testutil.Moves[
		color.Key, *color.Named, color.Action, color.Writer,
	] {
		return testutil.Moves[color.Key, *color.Named, color.Action, color.Writer]{
			DB:        db,
			Groups:    layer.Group,
			Projects:  layer.Project,
			Project:   proj.Key,
			NewWriter: layer.Color.NewWriter,
			New: func(name string, p project.Key) *color.Named {
				return &color.Named{
					Name:    name,
					Light:   xcolor.Color{A: 255},
					Project: &p,
				}
			},
			NewInGroup: func(name string, g group.Key, p *project.Key) *color.Named {
				return &color.Named{
					Name:    name,
					Light:   xcolor.Color{A: 255},
					Group:   &g,
					Project: p,
				}
			},
			Retrieve: func(
				ctx context.Context,
				snap gorp.Snapshot,
				key color.Key,
			) (*color.Named, error) {
				var n color.Named
				if err := layer.Color.NewRetrieve().
					Where(color.MatchKeys(key)).
					Entry(&n).
					Exec(ctx, snap); err != nil {
					return nil, err
				}
				return &n, nil
			},
			Location: func(n *color.Named) (*group.Key, *project.Key) {
				return n.Group, n.Project
			},
			SetGroup:   func(g group.Key) color.Action { return set("group", g) },
			SetProject: func(p project.Key) color.Action { return set("project", p) },
			SetName:    func(name string) color.Action { return set("name", name) },
			Resource:   resource.TypeColor,
			HasGroup: func(
				ctx context.Context,
				snap gorp.Snapshot,
				keys []color.Key,
				grouped bool,
			) ([]*color.Named, error) {
				var named []color.Named
				err := layer.Color.NewRetrieve().
					Where(color.MatchKeys(keys...)).
					Where(color.MatchHasGroup(grouped)).
					Entries(&named).
					Exec(ctx, snap)
				return lo.ToSlicePtr(named), err
			},
			OnAction:      layer.Color.Actions().OnChange,
			MoveGroups:    layer.Color.MoveGroups,
			RemoveGroup:   remove("group"),
			RemoveProject: remove("project"),
		}
	}

	Describe("ItKeepsConcurrentMoves", func() {
		testutil.ItKeepsConcurrentMoves("log", moves)
	})
	Describe("DescribeAppliedMoves", func() {
		testutil.DescribeAppliedMoves("log", "logs", moves)
	})
	Describe("DescribeTieredMoves", func() {
		testutil.DescribeTieredMoves("color", "colors", tieredMoves)
	})
})
