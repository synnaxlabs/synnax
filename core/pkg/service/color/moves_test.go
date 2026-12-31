// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package color_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	xcolor "github.com/synnaxlabs/x/color"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Moves", func() {
	var (
		db       *gorp.DB
		groups   *group.Service
		projects *project.Service
		svc      *color.Service
		proj     project.Project
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		groups = channeltestutil.OpenGroups(ctx, db)
		projects = MustOpen(
			project.OpenService(ctx, project.ServiceConfig{DB: db}),
		)
		svc = MustOpen(
			color.OpenService(ctx, color.ServiceConfig{DB: db, Group: groups}),
		)
		proj = project.Project{Name: uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return projects.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
	})
	set := func(path string, value any) color.Action {
		return color.NewSetAction(
			color.SetPayload{Path: []string{path}, Value: value},
		)
	}
	remove := func(key string) color.Action {
		return color.NewRemoveAction(color.RemovePayload{Key: key})
	}
	moves := func() svctestutil.Moves[
		color.Key, *color.Named, color.Action, color.Writer,
	] {
		return svctestutil.Moves[color.Key, *color.Named, color.Action, color.Writer]{
			DB:        db,
			Groups:    groups,
			Projects:  projects,
			Project:   proj.Key,
			NewWriter: svc.NewWriter,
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
				if err := svc.NewRetrieve().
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
				err := svc.NewRetrieve().
					Where(color.MatchKeys(keys...)).
					Where(color.MatchHasGroup(grouped)).
					Entries(&named).
					Exec(ctx, snap)
				return lo.ToSlicePtr(named), err
			},
			OnAction:      svc.Actions().OnChange,
			MoveGroups:    svc.MoveGroups,
			RemoveGroup:   remove("group"),
			RemoveProject: remove("project"),
		}
	}

	svctestutil.DescribeAppliedMoves("color", "colors", moves)
	svctestutil.ItKeepsConcurrentMoves("color", moves)
})
