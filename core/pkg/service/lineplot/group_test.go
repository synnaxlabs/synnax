// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lineplot_test

import (
	"context"
	"sync"
	"sync/atomic"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/defaults"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = svctestutil.DescribeAppliedMoves("line plot", "line plots", moves)

var _ = Describe("Apply of a move", func() {
	It(
		"Should move a line plot out of its group with a set of null",
		func(ctx SpecContext) {
			g := group.Group{Name: "grouped", Parent: new(project.ResourceID(proj.Key))}
			target := defaults.Fill(
				lineplot.LinePlot{Name: "target", Project: &proj.Key},
			)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := groupSvc.NewWriter(tx).Create(ctx, &g); err != nil {
					return err
				}
				return svc.NewWriter(tx).Create(ctx, &target)
			})).To(Succeed())
			apply := func(act lineplot.Action) {
				GinkgoHelper()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					added, err := svc.NewWriter(tx).Apply(ctx, target.Key, act)
					Expect(added).To(BeEmpty())
					return err
				})).To(Succeed())
			}
			apply(setGroup(g.Key))
			apply(lineplot.NewSetAction(lineplot.SetPayload{Path: []string{"group"}}))
			var res lineplot.LinePlot
			Expect(svc.NewRetrieve().
				Where(lineplot.MatchKeys(target.Key)).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			Expect(res.Group).To(BeNil())
		},
	)
})

var _ = Describe("Writer in concurrent transactions", func() {
	svctestutil.ItKeepsConcurrentMoves("line plot", moves)

	It(
		"Should keep the line plots of a group in its project during concurrent moves",
		func(ctx SpecContext) {
			moveDB := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(moveDB.Run)
			var plots *lineplot.Service
			groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
				NameRules: channeltestutil.NameRules(),
				DB:        moveDB,
				MoveMembers: func(
					ctx context.Context,
					tx gorp.Tx,
					keys []group.Key,
					top *resource.ID,
				) error {
					return plots.MoveGroups(ctx, tx, keys, top)
				},
			}))
			projects := MustOpen(project.OpenService(ctx, project.ServiceConfig{
				DB: moveDB,
			}))
			colors := MustOpen(color.OpenService(ctx, color.ServiceConfig{
				DB:    moveDB,
				Group: groups,
			}))
			MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: moveDB}))
			plots = MustOpen(lineplot.OpenService(ctx, lineplot.ServiceConfig{
				DB:      moveDB,
				ImEx:    imex.NewService(),
				Color:   colors,
				Channel: channelSvc,
				Ranger: MustOpen(ranger.OpenService(ctx, ranger.ServiceConfig{
					DB:    moveDB,
					Group: groups,
				})),
			}))
			tops := make([]resource.ID, 2)
			for i := range tops {
				p := project.Project{Name: uuid.New().String()}
				Expect(moveDB.WithTx(ctx, func(tx gorp.Tx) error {
					return projects.NewWriter(tx).Create(ctx, &p)
				})).To(Succeed())
				tops[i] = project.ResourceID(p.Key)
			}
			g := group.Group{Name: "moving", Parent: &tops[0]}
			Expect(moveDB.WithTx(ctx, func(tx gorp.Tx) error {
				return groups.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			lp := defaults.Fill(lineplot.LinePlot{Name: "member", Group: &g.Key})
			Expect(moveDB.WithTx(ctx, func(tx gorp.Tx) error {
				return plots.NewWriter(tx).Create(ctx, &lp)
			})).To(Succeed())
			var (
				wg   sync.WaitGroup
				done atomic.Bool
			)
			wg.Go(func() {
				defer GinkgoRecover()
				for i := 0; !done.Load(); i++ {
					top := tops[i%len(tops)]
					if i%4 < 2 {
						Expect(moveDB.WithTx(ctx, func(tx gorp.Tx) error {
							return groups.NewWriter(tx).SetParent(ctx, &top, g.Key)
						})).
							To(Succeed())
						continue
					}
					Expect(moveDB.WithTx(ctx, func(tx gorp.Tx) error {
						return groups.NewWriter(tx).Rename(ctx, g.Key, "renamed")
					})).To(Succeed())
				}
			})
			wg.Go(func() {
				defer GinkgoRecover()
				defer done.Store(true)
				for range 200 {
					var (
						stored group.Group
						res    lineplot.LinePlot
					)
					Expect(moveDB.WithTx(ctx, func(tx gorp.Tx) error {
						if err := groups.NewRetrieve().
							Where(group.MatchKeys(g.Key)).
							Entry(&stored).
							Exec(ctx, tx); err != nil {
							return err
						}
						return plots.NewRetrieve().
							Where(lineplot.MatchKeys(lp.Key)).
							Entry(&res).
							Exec(ctx, tx)
					})).To(Succeed())
					Expect(project.ResourceID(*res.Project)).To(Equal(*stored.Parent))
				}
			})
			wg.Wait()
		},
	)
})

func moves() svctestutil.Moves[lineplot.Key, *lineplot.LinePlot, lineplot.Action, lineplot.Writer] {
	return svctestutil.Moves[lineplot.Key, *lineplot.LinePlot, lineplot.Action, lineplot.Writer]{
		DB:        db,
		Groups:    groupSvc,
		Projects:  projectSvc,
		Project:   proj.Key,
		NewWriter: svc.NewWriter,
		New: func(name string, p project.Key) *lineplot.LinePlot {
			return new(defaults.Fill(lineplot.LinePlot{Name: name, Project: &p}))
		},
		NewInGroup: func(name string, g group.Key, p *project.Key) *lineplot.LinePlot {
			return new(defaults.Fill(
				lineplot.LinePlot{Name: name, Group: &g, Project: p},
			))
		},
		Retrieve: func(
			ctx context.Context,
			snap gorp.Snapshot,
			key lineplot.Key,
		) (*lineplot.LinePlot, error) {
			var e lineplot.LinePlot
			if err := svc.NewRetrieve().
				Where(lineplot.MatchKeys(key)).
				Entry(&e).
				Exec(ctx, snap); err != nil {
				return nil, err
			}
			return &e, nil
		},
		Location: func(e *lineplot.LinePlot) (*group.Key, *project.Key) {
			return e.Group, e.Project
		},
		SetGroup:   setGroup,
		SetProject: setProject,
		SetName: func(name string) lineplot.Action {
			return lineplot.NewSetAction(
				lineplot.SetPayload{Path: []string{"name"}, Value: name},
			)
		},
		Resource: resource.TypeLineplot,
		HasGroup: func(
			ctx context.Context,
			snap gorp.Snapshot,
			keys []lineplot.Key,
			grouped bool,
		) ([]*lineplot.LinePlot, error) {
			var es []lineplot.LinePlot
			err := svc.NewRetrieve().
				Where(lineplot.MatchKeys(keys...)).
				Where(lineplot.MatchHasGroup(grouped)).
				Entries(&es).
				Exec(ctx, snap)
			return lo.ToSlicePtr(es), err
		},
		OnAction:      svc.OnAction,
		MoveGroups:    svc.MoveGroups,
		RemoveGroup:   removeGroup,
		RemoveProject: lineplot.NewRemoveAction(lineplot.RemovePayload{Key: "project"}),
	}
}

// setGroup returns the action that moves a line plot into the group with key g.
func setGroup(g group.Key) lineplot.Action {
	return lineplot.NewSetAction(lineplot.SetPayload{Path: []string{"group"}, Value: g})
}

// setProject returns the action that moves a line plot into the project with key p.
func setProject(p project.Key) lineplot.Action {
	return lineplot.NewSetAction(
		lineplot.SetPayload{Path: []string{"project"}, Value: p},
	)
}

// removeGroup is the action that moves a line plot out of its group.
var removeGroup = lineplot.NewRemoveAction(lineplot.RemovePayload{Key: "group"})
