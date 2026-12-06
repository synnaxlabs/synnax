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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Apply of a move", func() {
	var (
		g      group.Group
		target table.Table
		other  table.Table
	)
	BeforeEach(func(ctx SpecContext) {
		g = group.Group{Name: "grouped", Parent: new(project.ResourceID(proj.Key))}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		target = table.Table{Name: "target", Project: &proj.Key}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &target)
		})).To(Succeed())
		other = table.Table{Name: "other", Project: &proj.Key}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &other)
		})).To(Succeed())
	})
	retrieve := func(ctx SpecContext, key table.Key) table.Table {
		GinkgoHelper()
		var res table.Table
		Expect(svc.NewRetrieve().
			Where(table.MatchKeys(key)).
			Entry(&res).
			Exec(ctx, db)).To(Succeed())
		return res
	}
	retrieveGroup := func(ctx SpecContext, key table.Key) *group.Key {
		GinkgoHelper()
		return retrieve(ctx, key).Group
	}
	createProject := func(ctx SpecContext) project.Project {
		GinkgoHelper()
		p := project.Project{Name: "destination"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return projectSvc.NewWriter(tx).Create(ctx, &p)
		})).To(Succeed())
		return p
	}
	apply := func(
		ctx SpecContext,
		key table.Key,
		acts ...table.Action,
	) ([]table.Action, error) {
		var added []table.Action
		err := db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			added, err = svc.NewWriter(tx).Apply(ctx, key, acts...)
			return err
		})
		return added, err
	}

	It(
		"Should move a table into a group and broadcast the move after commit",
		func(ctx SpecContext) {
			rec := &Recorder[table.Key, table.Action]{}
			DeferCleanup(svc.OnAction(rec.Record))
			tx := DeferClose(db.OpenTx())
			Expect(svc.NewWriter(tx).Apply(ctx, target.Key, setGroup(g.Key))).
				To(BeEmpty())
			Expect(rec.Snapshot()).To(BeEmpty())
			Expect(tx.Commit(ctx)).To(Succeed())
			seen := rec.Snapshot()
			Expect(seen).To(HaveLen(1))
			Expect(seen[0].Key).To(Equal(target.Key))
			Expect(seen[0].Actions).To(Equal([]table.Action{setGroup(g.Key)}))
			Expect(retrieveGroup(ctx, target.Key)).To(Equal(&g.Key))
		},
	)

	It(
		"Should retrieve tables by whether they sit in a group",
		func(ctx SpecContext) {
			Expect(apply(ctx, target.Key, setGroup(g.Key))).To(BeEmpty())
			var grouped, ungrouped []table.Table
			Expect(svc.NewRetrieve().
				Where(table.MatchKeys(target.Key, other.Key)).
				Where(table.MatchHasGroup(true)).
				Entries(&grouped).
				Exec(ctx, db)).To(Succeed())
			Expect(grouped).To(HaveLen(1))
			Expect(grouped[0].Key).To(Equal(target.Key))
			Expect(svc.NewRetrieve().
				Where(table.MatchKeys(target.Key, other.Key)).
				Where(table.MatchHasGroup(false)).
				Entries(&ungrouped).
				Exec(ctx, db)).To(Succeed())
			Expect(ungrouped).To(HaveLen(1))
			Expect(ungrouped[0].Key).To(Equal(other.Key))
		},
	)

	It(
		"Should move a table into the project that holds the group",
		func(ctx SpecContext) {
			dest := createProject(ctx)
			inDest := group.Group{
				Name:   "in destination",
				Parent: new(project.ResourceID(dest.Key)),
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Create(ctx, &inDest)
			})).To(Succeed())
			rec := &Recorder[table.Key, table.Action]{}
			DeferCleanup(svc.OnAction(rec.Record))
			Expect(apply(ctx, target.Key, setGroup(inDest.Key))).
				To(Equal([]table.Action{setProject(dest.Key)}))
			res := retrieve(ctx, target.Key)
			Expect(res.Group).To(Equal(&inDest.Key))
			Expect(res.Project).To(Equal(&dest.Key))
			Expect(rec.Snapshot()).To(HaveExactElements(HaveField(
				"Actions",
				[]table.Action{setGroup(inDest.Key), setProject(dest.Key)},
			)))
		},
	)

	It("Should move a table out of its group", func(ctx SpecContext) {
		Expect(apply(ctx, target.Key, setGroup(g.Key))).To(BeEmpty())
		Expect(apply(ctx, target.Key, removeGroup)).To(BeEmpty())
		res := retrieve(ctx, target.Key)
		Expect(res.Group).To(BeNil())
		Expect(res.Project).To(Equal(&proj.Key))
	})

	It("Should reject a group under no project", func(ctx SpecContext) {
		top := group.Group{Name: "top", Scope: resource.TypeProject}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &top)
		})).To(Succeed())
		Expect(apply(ctx, target.Key, setGroup(top.Key))).Error().To(MatchError(
			"group: a table sits only in a group under a project: validation error",
		))
		Expect(retrieveGroup(ctx, target.Key)).To(BeNil())
	})

	It("Should reject a group that does not exist", func(ctx SpecContext) {
		missing := uuid.New()
		Expect(apply(ctx, target.Key, setGroup(missing))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("group: group %s does not exist", missing)),
		))
		Expect(retrieveGroup(ctx, target.Key)).To(BeNil())
	})

	It(
		"Should move a table out of its group when it moves into a project",
		func(ctx SpecContext) {
			Expect(apply(ctx, target.Key, setGroup(g.Key))).To(BeEmpty())
			dest := createProject(ctx)
			rec := &Recorder[table.Key, table.Action]{}
			DeferCleanup(svc.OnAction(rec.Record))
			Expect(apply(ctx, target.Key, setProject(dest.Key))).
				To(Equal([]table.Action{removeGroup}))
			res := retrieve(ctx, target.Key)
			Expect(res.Group).To(BeNil())
			Expect(res.Project).To(Equal(&dest.Key))
			Expect(rec.Snapshot()).To(HaveExactElements(HaveField(
				"Actions",
				[]table.Action{setProject(dest.Key), removeGroup},
			)))
		},
	)

	It("Should reject a remove of the project", func(ctx SpecContext) {
		Expect(apply(
			ctx,
			target.Key,
			table.NewRemoveAction(table.RemovePayload{Key: "project"}),
		)).Error().To(MatchError(ContainSubstring(
			"project: must belong to a project",
		)))
		Expect(retrieve(ctx, target.Key).Project).To(Equal(&proj.Key))
	})

	It(
		"Should move the tables in a group into the project the group moves under",
		func(ctx SpecContext) {
			Expect(apply(ctx, target.Key, setGroup(g.Key))).To(BeEmpty())
			dest := createProject(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.MoveGroups(
					ctx,
					tx,
					[]group.Key{g.Key},
					new(project.ResourceID(dest.Key)),
				)
			})).To(Succeed())
			res := retrieve(ctx, target.Key)
			Expect(res.Group).To(Equal(&g.Key))
			Expect(res.Project).To(Equal(&dest.Key))
		},
	)

	It(
		"Should reject a group move that leaves a table under no project",
		func(ctx SpecContext) {
			Expect(apply(ctx, target.Key, setGroup(g.Key))).To(BeEmpty())
			Expect(svc.MoveGroups(ctx, db, []group.Key{g.Key}, nil)).To(MatchError(
				"group: a table sits only in a group under a project: validation error",
			))
		},
	)

	It("Should reject a group of another scope", func(ctx SpecContext) {
		channels := group.Group{Name: "channels", Scope: resource.TypeChannel}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &channels)
		})).To(Succeed())
		Expect(apply(ctx, target.Key, setGroup(channels.Key))).Error().To(MatchError(
			"group: a table cannot sit in a channel group: validation error",
		))
		Expect(retrieveGroup(ctx, target.Key)).To(BeNil())
	})
})

var _ = Describe("Writer in concurrent transactions", func() {
	svctestutil.ItKeepsConcurrentMoves("table", moves)
})

// moves returns the parts of svc that the shared move specs use.
func moves() svctestutil.Moves[table.Key, table.Table, table.Action, table.Writer] {
	return svctestutil.Moves[table.Key, table.Table, table.Action, table.Writer]{
		DB:        db,
		Groups:    groupSvc,
		Projects:  projectSvc,
		Project:   proj.Key,
		NewWriter: svc.NewWriter,
		New: func(name string, p project.Key) table.Table {
			return table.Table{Name: name, Project: &p}
		},
		Retrieve: func(
			ctx context.Context,
			snap gorp.Snapshot,
			key table.Key,
		) (e table.Table, err error) {
			err = svc.NewRetrieve().
				Where(table.MatchKeys(key)).
				Entry(&e).
				Exec(ctx, snap)
			return e, err
		},
		Location: func(e table.Table) (*group.Key, *project.Key) {
			return e.Group, e.Project
		},
		SetGroup:   setGroup,
		SetProject: setProject,
		SetName: func(name string) table.Action {
			return table.NewSetAction(
				table.SetPayload{Path: []string{"name"}, Value: name},
			)
		},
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
