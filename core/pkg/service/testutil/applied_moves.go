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
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// DescribeAppliedMoves describes the moves that an apply of a set or a remove of the
// group or the project of an entry makes. noun names one entry in the spec text, and
// nouns names more than one. moves runs before each spec, after the suite setup.
func DescribeAppliedMoves[K gorp.Key, E gorp.Entry[K], A any, W MoveWriter[K, E, A]](
	noun, nouns string,
	moves func() Moves[K, E, A, W],
) bool {
	ginkgo.GinkgoHelper()
	s := &appliedMoves[K, E, A, W]{noun: noun, nouns: nouns}
	return ginkgo.Describe("Apply of a move", func() {
		ginkgo.BeforeEach(func(ctx ginkgo.SpecContext) {
			s.m = moves()
			s.g = s.m.createGroupIn(ctx, "grouped", s.m.Project)
			s.target = s.m.createEntry(ctx, "target")
			s.other = s.m.createEntry(ctx, "other")
		})
		s.itMovesIntoGroups()
		s.itMovesOutOfGroups()
		s.itRejectsGroups()
		s.itMovesWithGroups()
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
			inDest := s.m.createGroupIn(ctx, "in destination", dest.Key)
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
}

// itRejectsGroups adds the specs of the groups that an entry cannot sit in.
func (s *appliedMoves[K, E, A, W]) itRejectsGroups() {
	ginkgo.GinkgoHelper()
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
			channels := group.Group{Name: "channels", Scope: resource.TypeChannel}
			s.m.createGroup(ctx, &channels)
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.SetGroup(channels.Key))).
				Error().
				To(gomega.MatchError(fmt.Sprintf(
					"group: a %s cannot sit in a channel group: validation error",
					s.m.Resource,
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
		"Should reject a group move that leaves a "+s.noun+" under no project",
		func(ctx ginkgo.SpecContext) {
			gomega.Expect(s.m.tryApply(ctx, s.target, s.m.SetGroup(s.g.Key))).
				To(gomega.BeEmpty())
			gomega.Expect(s.m.MoveGroups(ctx, s.m.DB, []group.Key{s.g.Key}, nil)).
				To(gomega.MatchError(s.m.underNoProject()))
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
	name string,
	p project.Key,
) group.Group {
	ginkgo.GinkgoHelper()
	g := group.Group{Name: name, Parent: new(project.ResourceID(p))}
	m.createGroup(ctx, &g)
	return g
}

// createEntry creates an entry with the given name in Project and returns its key.
func (m Moves[K, E, A, W]) createEntry(ctx context.Context, name string) K {
	ginkgo.GinkgoHelper()
	e := m.New(name, m.Project)
	gomega.Expect(m.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return m.NewWriter(tx).Create(ctx, e)
	})).To(gomega.Succeed())
	return e.GorpKey()
}

func (m Moves[K, E, A, W]) createProject(ctx context.Context) project.Project {
	ginkgo.GinkgoHelper()
	p := project.Project{Name: "destination"}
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
