// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"fmt"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	actionstestutil "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// DescribeAppliedMoves describes the moves that an apply of a set or a remove of the
// group or the project of an entry makes, for a service whose entries must each belong
// to a project. noun names one entry in the spec text, and nouns names more than one.
// moves runs before each spec, after the suite setup.
func DescribeAppliedMoves[K gorp.Key, E gorp.Entry[K], A any, W MoveWriter[K, E, A]](
	noun, nouns string,
	moves func() Moves[K, E, A, W],
) bool {
	ginkgo.GinkgoHelper()
	return describeMoves(noun, nouns, moves, func(s *appliedMoves[K, E, A, W]) {
		s.itNeedsProject()
	})
}

// DescribeTieredMoves describes the same moves as DescribeAppliedMoves for a service
// whose entries can be Core-wide, and the moves between a project and the Core-wide
// part.
func DescribeTieredMoves[K gorp.Key, E gorp.Entry[K], A any, W MoveWriter[K, E, A]](
	noun, nouns string,
	moves func() Moves[K, E, A, W],
) bool {
	ginkgo.GinkgoHelper()
	return describeMoves(noun, nouns, moves, func(s *appliedMoves[K, E, A, W]) {
		s.itMovesBetweenTiers()
		s.itRejectsMissingProjects()
		s.itMovesGroupsBetweenTiers()
		s.itCreatesInTierOfGroup()
		s.itDeletesWithProject()
	})
}

func describeMoves[K gorp.Key, E gorp.Entry[K], A any, W MoveWriter[K, E, A]](
	noun, nouns string,
	moves func() Moves[K, E, A, W],
	more func(*appliedMoves[K, E, A, W]),
) bool {
	ginkgo.GinkgoHelper()
	s := &appliedMoves[K, E, A, W]{noun: noun, nouns: nouns}
	return ginkgo.Describe("Apply of a move", func() {
		ginkgo.BeforeEach(func(ctx ginkgo.SpecContext) {
			s.m = moves()
			s.g = s.m.createGroupIn(ctx, s.m.Project)
			s.target = s.m.createEntry(ctx)
			s.other = s.m.createEntry(ctx)
		})
		s.itMovesIntoGroups()
		s.itMovesOutOfGroups()
		s.itRejectsGroups()
		s.itMovesWithGroups()
		more(s)
	})
}

// appliedMoves holds the entries that each spec of DescribeAppliedMoves starts from.
type appliedMoves[K gorp.Key, E gorp.Entry[K], A any, W MoveWriter[K, E, A]] struct {
	noun, nouns   string
	m             Moves[K, E, A, W]
	g             group.Group
	target, other K
}

func (s *appliedMoves[K, E, A, W]) groupOf(ctx context.Context, key K) *group.Key {
	ginkgo.GinkgoHelper()
	g, _ := s.m.Location(s.m.retrieve(ctx, s.m.DB, key))
	return g
}

func (s *appliedMoves[K, E, A, W]) projectOf(ctx context.Context, key K) *project.Key {
	ginkgo.GinkgoHelper()
	_, p := s.m.Location(s.m.retrieve(ctx, s.m.DB, key))
	return p
}

// record records the actions that the service broadcasts until the spec ends.
func (s *appliedMoves[K, E, A, W]) record() *actionstestutil.Recorder[K, A] {
	rec := &actionstestutil.Recorder[K, A]{}
	ginkgo.DeferCleanup(s.m.OnAction(rec.Record))
	return rec
}

// itMovesIntoGroups adds the specs of moves into a group.
func (s *appliedMoves[K, E, A, W]) itMovesIntoGroups() {
	ginkgo.GinkgoHelper()
	ginkgo.It(
		"Should move a "+s.noun+" into a group and broadcast the move after commit",
		func(ctx ginkgo.SpecContext) {
			rec := s.record()
			tx := testutil.DeferClose(s.m.DB.OpenTx())
			gomega.Expect(s.m.NewWriter(tx).Apply(ctx, s.target, s.m.SetGroup(s.g.Key))).
				To(gomega.BeEmpty())
			gomega.Expect(rec.Snapshot()).To(gomega.BeEmpty())
			gomega.Expect(tx.Commit(ctx)).To(gomega.Succeed())
			seen := rec.Snapshot()
			gomega.Expect(seen).To(gomega.HaveLen(1))
			gomega.Expect(seen[0].Key).To(gomega.Equal(s.target))
			gomega.Expect(seen[0].Actions).To(gomega.Equal([]A{s.m.SetGroup(s.g.Key)}))
			gomega.Expect(s.groupOf(ctx, s.target)).To(gomega.Equal(&s.g.Key))
		},
	)
	ginkgo.It(
		"Should retrieve "+s.nouns+" by whether they sit in a group",
		func(ctx ginkgo.SpecContext) {
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.SetGroup(s.g.Key))).
				To(gomega.BeEmpty())
			keys := []K{s.target, s.other}
			grouped := testutil.MustSucceed(s.m.HasGroup(ctx, s.m.DB, keys, true))
			gomega.Expect(grouped).To(gomega.HaveLen(1))
			gomega.Expect(grouped[0].GorpKey()).To(gomega.Equal(s.target))
			ungrouped := testutil.MustSucceed(s.m.HasGroup(ctx, s.m.DB, keys, false))
			gomega.Expect(ungrouped).To(gomega.HaveLen(1))
			gomega.Expect(ungrouped[0].GorpKey()).To(gomega.Equal(s.other))
		},
	)
	ginkgo.It(
		"Should move a "+s.noun+" into the project that holds the group",
		func(ctx ginkgo.SpecContext) {
			dest := s.m.createProject(ctx)
			inDest := s.m.createGroupIn(ctx, dest.Key)
			rec := s.record()
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.SetGroup(inDest.Key))).
				To(gomega.Equal([]A{s.m.SetProject(dest.Key)}))
			gomega.Expect(s.groupOf(ctx, s.target)).To(gomega.Equal(&inDest.Key))
			gomega.Expect(s.projectOf(ctx, s.target)).To(gomega.Equal(&dest.Key))
			gomega.Expect(rec.Snapshot()).To(gomega.HaveExactElements(
				gomega.HaveField(
					"Actions",
					[]A{s.m.SetGroup(inDest.Key), s.m.SetProject(dest.Key)},
				),
			))
		},
	)
}

// itMovesOutOfGroups adds the specs of moves out of a group.
func (s *appliedMoves[K, E, A, W]) itMovesOutOfGroups() {
	ginkgo.GinkgoHelper()
	ginkgo.It(
		"Should move a "+s.noun+" out of its group",
		func(ctx ginkgo.SpecContext) {
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.SetGroup(s.g.Key))).
				To(gomega.BeEmpty())
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.RemoveGroup)).
				To(gomega.BeEmpty())
			gomega.Expect(s.groupOf(ctx, s.target)).To(gomega.BeNil())
			gomega.Expect(s.projectOf(ctx, s.target)).To(gomega.Equal(&s.m.Project))
		},
	)
	ginkgo.It(
		"Should move a "+s.noun+" out of its group when it moves into a project",
		func(ctx ginkgo.SpecContext) {
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.SetGroup(s.g.Key))).
				To(gomega.BeEmpty())
			dest := s.m.createProject(ctx)
			rec := s.record()
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.SetProject(dest.Key))).
				To(gomega.Equal([]A{s.m.RemoveGroup}))
			gomega.Expect(s.groupOf(ctx, s.target)).To(gomega.BeNil())
			gomega.Expect(s.projectOf(ctx, s.target)).To(gomega.Equal(&dest.Key))
			gomega.Expect(rec.Snapshot()).To(gomega.HaveExactElements(
				gomega.HaveField(
					"Actions",
					[]A{s.m.SetProject(dest.Key), s.m.RemoveGroup},
				),
			))
		},
	)
}

// itRejectsGroups adds the specs of the groups that an entry cannot sit in.
func (s *appliedMoves[K, E, A, W]) itRejectsGroups() {
	ginkgo.GinkgoHelper()
	ginkgo.It(
		"Should reject a group that does not exist",
		func(ctx ginkgo.SpecContext) {
			missing := uuid.New()
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.SetGroup(missing))).Error().
				To(gomega.SatisfyAll(
					gomega.MatchError(validate.ErrValidation),
					gomega.MatchError(gomega.ContainSubstring(
						"group: group %s does not exist",
						missing,
					)),
				))
			gomega.Expect(s.groupOf(ctx, s.target)).To(gomega.BeNil())
		},
	)
	ginkgo.It(
		"Should reject a group of another scope",
		func(ctx ginkgo.SpecContext) {
			scope := resource.TypeChannel
			if s.m.Resource == scope {
				scope = resource.TypeColor
			}
			other := group.Group{Name: "other", Scope: scope}
			s.m.createTempGroup(ctx, &other)
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.SetGroup(other.Key))).
				Error().
				To(gomega.MatchError(fmt.Sprintf(
					"group: a %s cannot sit in a %s group: validation error",
					s.m.Resource,
					scope,
				)))
			gomega.Expect(s.groupOf(ctx, s.target)).To(gomega.BeNil())
		},
	)
}

// itMovesWithGroups adds the specs of moves of the group that an entry sits in.
func (s *appliedMoves[K, E, A, W]) itMovesWithGroups() {
	ginkgo.GinkgoHelper()
	ginkgo.It(
		"Should move the "+s.nouns+" in a group into the project the group moves under",
		func(ctx ginkgo.SpecContext) {
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.SetGroup(s.g.Key))).
				To(gomega.BeEmpty())
			dest := s.m.createProject(ctx)
			gomega.Expect(s.m.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return s.m.MoveGroups(
					ctx,
					tx,
					[]group.Key{s.g.Key},
					new(project.ResourceID(dest.Key)),
				)
			})).To(gomega.Succeed())
			gomega.Expect(s.groupOf(ctx, s.target)).To(gomega.Equal(&s.g.Key))
			gomega.Expect(s.projectOf(ctx, s.target)).To(gomega.Equal(&dest.Key))
		},
	)
	ginkgo.It(
		"Should let a group with no "+s.noun+" in it move under any record",
		func(ctx ginkgo.SpecContext) {
			rack := resource.ID{Type: resource.TypeRack, Key: "1"}
			gomega.Expect(s.m.MoveGroups(ctx, s.m.DB, []group.Key{s.g.Key}, &rack)).
				To(gomega.Succeed())
		},
	)
}

// itNeedsProject adds the specs of the moves that would leave an entry in no project.
func (s *appliedMoves[K, E, A, W]) itNeedsProject() {
	ginkgo.GinkgoHelper()
	ginkgo.It(
		"Should reject a remove of the project",
		func(ctx ginkgo.SpecContext) {
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.RemoveProject)).Error().
				To(gomega.MatchError(gomega.ContainSubstring(
					"project: must belong to a project",
				)))
			gomega.Expect(s.projectOf(ctx, s.target)).To(gomega.Equal(&s.m.Project))
		},
	)
	ginkgo.It(
		"Should reject a group under no project",
		func(ctx ginkgo.SpecContext) {
			// The writer refuses a project group with no parent, so the spec stores
			// one as a v0.62 Core did.
			top := group.Group{
				Key:   uuid.New(),
				Name:  "top",
				Scope: resource.TypeProject,
			}
			gomega.Expect(gorp.WrapWriter[group.Key, *group.Group](s.m.DB).
				Set(ctx, &top)).To(gomega.Succeed())
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.SetGroup(top.Key))).Error().
				To(gomega.MatchError(s.m.underNoProject()))
			gomega.Expect(s.groupOf(ctx, s.target)).To(gomega.BeNil())
		},
	)
	ginkgo.It(
		"Should reject a group move that leaves a "+s.noun+" under no project",
		func(ctx ginkgo.SpecContext) {
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.SetGroup(s.g.Key))).
				To(gomega.BeEmpty())
			gomega.Expect(s.m.MoveGroups(ctx, s.m.DB, []group.Key{s.g.Key}, nil)).
				To(gomega.MatchError(s.m.underNoProject()))
		},
	)
}

// itMovesBetweenTiers adds the specs of an entry that moves between a project and the
// Core-wide part.
func (s *appliedMoves[K, E, A, W]) itMovesBetweenTiers() {
	ginkgo.GinkgoHelper()
	ginkgo.It(
		"Should move a "+s.noun+" out of its project when it moves into a Core-wide "+
			"group",
		func(ctx ginkgo.SpecContext) {
			wide := s.m.createCoreWideGroup(ctx)
			rec := s.record()
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.SetGroup(wide.Key))).
				To(gomega.Equal([]A{s.m.RemoveProject}))
			gomega.Expect(s.groupOf(ctx, s.target)).To(gomega.Equal(&wide.Key))
			gomega.Expect(s.projectOf(ctx, s.target)).To(gomega.BeNil())
			gomega.Expect(rec.Snapshot()).To(gomega.HaveExactElements(
				gomega.HaveField(
					"Actions",
					[]A{s.m.SetGroup(wide.Key), s.m.RemoveProject},
				),
			))
		},
	)
	ginkgo.It(
		"Should move a Core-wide "+s.noun+" into the project of its new group",
		func(ctx ginkgo.SpecContext) {
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.RemoveProject)).
				To(gomega.BeEmpty())
			gomega.Expect(s.projectOf(ctx, s.target)).To(gomega.BeNil())
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.SetGroup(s.g.Key))).
				To(gomega.Equal([]A{s.m.SetProject(s.m.Project)}))
			gomega.Expect(s.groupOf(ctx, s.target)).To(gomega.Equal(&s.g.Key))
			gomega.Expect(s.projectOf(ctx, s.target)).To(gomega.Equal(&s.m.Project))
		},
	)
	ginkgo.It(
		"Should move a "+s.noun+" out of its group when it becomes Core-wide",
		func(ctx ginkgo.SpecContext) {
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.SetGroup(s.g.Key))).
				To(gomega.BeEmpty())
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.RemoveProject)).
				To(gomega.Equal([]A{s.m.RemoveGroup}))
			gomega.Expect(s.groupOf(ctx, s.target)).To(gomega.BeNil())
			gomega.Expect(s.projectOf(ctx, s.target)).To(gomega.BeNil())
		},
	)
}

// itRejectsMissingProjects adds the spec of a move into a project that does not exist.
func (s *appliedMoves[K, E, A, W]) itRejectsMissingProjects() {
	ginkgo.GinkgoHelper()
	ginkgo.It(
		"Should reject a project that does not exist",
		func(ctx ginkgo.SpecContext) {
			missing := uuid.New()
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.SetProject(missing))).Error().
				To(gomega.SatisfyAll(
					gomega.MatchError(validate.ErrValidation),
					gomega.MatchError(gomega.ContainSubstring(
						"%s does not exist",
						missing,
					)),
				))
			gomega.Expect(s.projectOf(ctx, s.target)).To(gomega.Equal(&s.m.Project))
		},
	)
}

// itMovesGroupsBetweenTiers adds the specs of a group that moves with its entries
// between a project and the Core-wide part.
func (s *appliedMoves[K, E, A, W]) itMovesGroupsBetweenTiers() {
	ginkgo.GinkgoHelper()
	ginkgo.It(
		"Should move the "+s.nouns+" in a group out of its project and back",
		func(ctx ginkgo.SpecContext) {
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.SetGroup(s.g.Key))).
				To(gomega.BeEmpty())
			move := func(top *resource.ID) error {
				return s.m.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return s.m.MoveGroups(ctx, tx, []group.Key{s.g.Key}, top)
				})
			}
			rec := s.record()
			gomega.Expect(move(nil)).To(gomega.Succeed())
			gomega.Expect(s.groupOf(ctx, s.target)).To(gomega.Equal(&s.g.Key))
			gomega.Expect(s.projectOf(ctx, s.target)).To(gomega.BeNil())
			gomega.Expect(s.projectOf(ctx, s.other)).To(gomega.Equal(&s.m.Project))
			gomega.Expect(move(new(project.ResourceID(s.m.Project)))).
				To(gomega.Succeed())
			gomega.Expect(s.groupOf(ctx, s.target)).To(gomega.Equal(&s.g.Key))
			gomega.Expect(s.projectOf(ctx, s.target)).To(gomega.Equal(&s.m.Project))
			gomega.Expect(rec.Snapshot()).To(gomega.HaveExactElements(
				gomega.HaveField("Actions", []A{s.m.RemoveProject}),
				gomega.HaveField("Actions", []A{s.m.SetProject(s.m.Project)}),
			))
		},
	)
	ginkgo.It(
		"Should reject a group move under a record that is not a project",
		func(ctx ginkgo.SpecContext) {
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.SetGroup(s.g.Key))).
				To(gomega.BeEmpty())
			rack := resource.ID{Type: resource.TypeRack, Key: "1"}
			gomega.Expect(s.m.MoveGroups(ctx, s.m.DB, []group.Key{s.g.Key}, &rack)).
				To(gomega.MatchError(s.m.underNoProject()))
		},
	)
}

// itDeletesWithProject adds the spec of a project delete.
func (s *appliedMoves[K, E, A, W]) itDeletesWithProject() {
	ginkgo.GinkgoHelper()
	ginkgo.It(
		"Should delete the "+s.nouns+" of a project with it, and keep a Core-wide one",
		func(ctx ginkgo.SpecContext) {
			dest := s.m.createProject(ctx)
			inDest := s.m.createGroupIn(ctx, dest.Key)
			grouped := s.m.NewInGroup("grouped", inDest.Key, nil)
			ungrouped := s.m.New("ungrouped", dest.Key)
			gomega.Expect(s.m.DB.WithTx(ctx, func(tx gorp.Tx) error {
				w := s.m.NewWriter(tx)
				if err := w.Create(ctx, grouped); err != nil {
					return err
				}
				return w.Create(ctx, ungrouped)
			})).To(gomega.Succeed())
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.RemoveProject)).
				To(gomega.BeEmpty())
			gomega.Expect(s.m.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return s.m.Projects.NewWriter(tx).Delete(ctx, dest.Key)
			})).To(gomega.Succeed())
			for _, deleted := range []K{grouped.GorpKey(), ungrouped.GorpKey()} {
				gomega.Expect(s.m.Retrieve(ctx, s.m.DB, deleted)).Error().
					To(gomega.MatchError(query.ErrNotFound))
			}
			gomega.Expect(s.projectOf(ctx, s.target)).To(gomega.BeNil())
			gomega.Expect(s.projectOf(ctx, s.other)).To(gomega.Equal(&s.m.Project))
		},
	)
}

// itCreatesInTierOfGroup adds the specs of the project that a create stores.
func (s *appliedMoves[K, E, A, W]) itCreatesInTierOfGroup() {
	ginkgo.GinkgoHelper()
	ginkgo.It(
		"Should create a "+s.noun+" in the project of its group",
		func(ctx ginkgo.SpecContext) {
			inGroup := s.m.NewInGroup("in_project", s.g.Key, nil)
			wide := s.m.createCoreWideGroup(ctx)
			inWide := s.m.NewInGroup("core_wide", wide.Key, &s.m.Project)
			gomega.Expect(s.m.DB.WithTx(ctx, func(tx gorp.Tx) error {
				w := s.m.NewWriter(tx)
				if err := w.Create(ctx, inGroup); err != nil {
					return err
				}
				return w.Create(ctx, inWide)
			})).To(gomega.Succeed())
			gomega.Expect(s.projectOf(ctx, inGroup.GorpKey())).
				To(gomega.Equal(&s.m.Project))
			gomega.Expect(s.projectOf(ctx, inWide.GorpKey())).To(gomega.BeNil())
		},
	)
}

func (m Moves[K, E, A, W]) createGroup(ctx context.Context, g *group.Group) {
	ginkgo.GinkgoHelper()
	gomega.Expect(m.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return m.Groups.NewWriter(tx).Create(ctx, g)
	})).To(gomega.Succeed())
}

func (m Moves[K, E, A, W]) createGroupIn(
	ctx context.Context,
	p project.Key,
) group.Group {
	ginkgo.GinkgoHelper()
	g := group.Group{
		Name:   uuid.New().String(),
		Parent: new(project.ResourceID(p)),
		Scope:  m.groupScope(),
	}
	m.createGroup(ctx, &g)
	return g
}

func (m Moves[K, E, A, W]) createCoreWideGroup(ctx context.Context) group.Group {
	ginkgo.GinkgoHelper()
	g := group.Group{Name: uuid.New().String(), Scope: m.groupScope()}
	m.createGroup(ctx, &g)
	return g
}

// createEntry creates an entry in Project and returns its key.
func (m Moves[K, E, A, W]) createEntry(ctx context.Context) K {
	ginkgo.GinkgoHelper()
	e := m.New(handle.From("entry "+uuid.New().String(), ""), m.Project)
	gomega.Expect(m.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return m.NewWriter(tx).Create(ctx, e)
	})).To(gomega.Succeed())
	return e.GorpKey()
}

func (m Moves[K, E, A, W]) createProject(ctx context.Context) project.Project {
	ginkgo.GinkgoHelper()
	p := project.Project{Name: uuid.New().String()}
	gomega.Expect(m.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return m.Projects.NewWriter(tx).Create(ctx, &p)
	})).To(gomega.Succeed())
	return p
}

func (m Moves[K, E, A, W]) tryApply(
	ctx context.Context,
	key K,
	acts ...A,
) ([]A, error) {
	var added []A
	err := m.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
		added, err = m.NewWriter(tx).Apply(ctx, key, acts...)
		return err
	})
	return added, err
}

func (m Moves[K, E, A, W]) underNoProject() string {
	return fmt.Sprintf(
		"group: a %s sits only in a group under a project: validation error",
		m.Resource,
	)
}
