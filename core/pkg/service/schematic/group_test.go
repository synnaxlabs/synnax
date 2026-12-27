// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package schematic_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/query"
)

var _ = svctestutil.DescribeAppliedMoves("schematic", "schematics", moves)

var _ = Describe("Apply of a move", func() {
	var (
		g      group.Group
		target schematic.Schematic
	)
	BeforeEach(func(ctx SpecContext) {
		g = group.Group{Name: "grouped", Parent: new(project.ResourceID(proj.Key))}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		target = schematic.Schematic{Name: "target", Project: &proj.Key}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &target)
		})).To(Succeed())
	})
	retrieve := func(ctx SpecContext, key schematic.Key) schematic.Schematic {
		GinkgoHelper()
		var res schematic.Schematic
		Expect(svc.NewRetrieve().
			Where(schematic.MatchKeys(key)).
			Entry(&res).
			Exec(ctx, db)).To(Succeed())
		return res
	}
	retrieveGroup := func(ctx SpecContext, key schematic.Key) *group.Key {
		GinkgoHelper()
		return retrieve(ctx, key).Group
	}
	createProject := func(ctx SpecContext) project.Project {
		GinkgoHelper()
		p := project.Project{Name: uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return projectSvc.NewWriter(tx).Create(ctx, &p)
		})).To(Succeed())
		return p
	}
	apply := func(
		ctx SpecContext,
		key schematic.Key,
		acts ...schematic.Action,
	) ([]schematic.Action, error) {
		var added []schematic.Action
		err := db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			added, err = svc.NewWriter(tx).Apply(ctx, key, acts...)
			return err
		})
		return added, err
	}

	It(
		"Should send no create for a grouped schematic of a deleted project",
		func(ctx SpecContext) {
			dest := createProject(ctx)
			inDest := group.Group{
				Name:   "in destination",
				Parent: new(project.ResourceID(dest.Key)),
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Create(ctx, &inDest)
			})).To(Succeed())
			Expect(apply(ctx, target.Key, setGroup(inDest.Key))).
				To(Equal([]schematic.Action{setProject(dest.Key)}))
			rec := &Recorder[schematic.Key, schematic.Action]{}
			DeferCleanup(svc.OnAction(rec.Record))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return projectSvc.NewWriter(tx).Delete(ctx, dest.Key)
			})).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(schematic.MatchKeys(target.Key)).
				Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			Expect(rec.Snapshot()).To(BeEmpty())
		},
	)

	It(
		"Should send no create for a schematic whose group delete is refused",
		func(ctx SpecContext) {
			Expect(apply(ctx, target.Key, setGroup(g.Key))).To(BeEmpty())
			rec := &Recorder[schematic.Key, schematic.Action]{}
			DeferCleanup(svc.OnAction(rec.Record))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Delete(ctx, g.Key)
			})).To(MatchError(ContainSubstring(
				"cannot delete group grouped because it is not empty",
			)))
			Expect(retrieveGroup(ctx, target.Key)).To(Equal(&g.Key))
			Expect(rec.Snapshot()).To(BeEmpty())
		},
	)
})

var _ = Describe("Writer in concurrent transactions", func() {
	svctestutil.ItKeepsConcurrentMoves("schematic", moves)
})

func moves() svctestutil.Moves[schematic.Key, *schematic.Schematic, schematic.Action, schematic.Writer] {
	return svctestutil.Moves[schematic.Key, *schematic.Schematic, schematic.Action, schematic.Writer]{
		DB:        db,
		Groups:    groupSvc,
		Projects:  projectSvc,
		Project:   proj.Key,
		NewWriter: svc.NewWriter,
		New: func(name string, p project.Key) *schematic.Schematic {
			return &schematic.Schematic{Name: name, Project: &p}
		},
		NewInGroup: func(name string, g group.Key, p *project.Key) *schematic.Schematic {
			return &schematic.Schematic{Name: name, Group: &g, Project: p}
		},
		Retrieve: func(
			ctx context.Context,
			snap gorp.Snapshot,
			key schematic.Key,
		) (*schematic.Schematic, error) {
			var e schematic.Schematic
			if err := svc.NewRetrieve().
				Where(schematic.MatchKeys(key)).
				Entry(&e).
				Exec(ctx, snap); err != nil {
				return nil, err
			}
			return &e, nil
		},
		Location: func(e *schematic.Schematic) (*group.Key, *project.Key) {
			return e.Group, e.Project
		},
		SetGroup:   setGroup,
		SetProject: setProject,
		SetName: func(name string) schematic.Action {
			return schematic.NewSetAction(
				schematic.SetPayload{Path: []string{"name"}, Value: name},
			)
		},
		Resource: resource.TypeSchematic,
		HasGroup: func(
			ctx context.Context,
			snap gorp.Snapshot,
			keys []schematic.Key,
			grouped bool,
		) ([]*schematic.Schematic, error) {
			var es []schematic.Schematic
			err := svc.NewRetrieve().
				Where(schematic.MatchKeys(keys...)).
				Where(schematic.MatchHasGroup(grouped)).
				Entries(&es).
				Exec(ctx, snap)
			return lo.ToSlicePtr(es), err
		},
		OnAction:    svc.OnAction,
		MoveGroups:  svc.MoveGroups,
		RemoveGroup: removeGroup,
		RemoveProject: schematic.NewRemoveAction(
			schematic.RemovePayload{Key: "project"},
		),
	}
}

// setGroup returns the action that moves a schematic into the group with key g.
func setGroup(g group.Key) schematic.Action {
	return schematic.NewSetAction(
		schematic.SetPayload{Path: []string{"group"}, Value: g},
	)
}

// setProject returns the action that moves a schematic into the project with key p.
func setProject(p project.Key) schematic.Action {
	return schematic.NewSetAction(
		schematic.SetPayload{Path: []string{"project"}, Value: p},
	)
}

// removeGroup is the action that moves a schematic out of its group.
var removeGroup = schematic.NewRemoveAction(schematic.RemovePayload{Key: "group"})
