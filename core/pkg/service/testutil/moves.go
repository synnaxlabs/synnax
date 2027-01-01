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
	"sync"
	"sync/atomic"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/testutil"
)

// MoveWriter writes the entries of a service whose entries sit in a project and can sit
// in a group of that project.
type MoveWriter[K gorp.Key, E gorp.Entry[K], A any] interface {
	// Create creates e and sets its key.
	Create(ctx context.Context, e E) error
	// Delete deletes the entries with the given keys.
	Delete(ctx context.Context, keys ...K) error
	// Apply applies acts to the entry with the given key and returns the actions that
	// the service added.
	Apply(ctx context.Context, key K, acts ...A) ([]A, error)
}

// Moves holds the parts of such a service that the move specs use.
type Moves[K gorp.Key, E gorp.Entry[K], A any, W MoveWriter[K, E, A]] struct {
	// DB is the database that the service stores its entries in.
	DB *gorp.DB
	// Groups creates the groups that the specs move entries into.
	Groups *group.Service
	// Projects creates the projects that the specs move entries into.
	Projects *project.Service
	// Project is the project that each new entry sits in.
	Project project.Key
	// NewWriter opens a writer of the service in tx.
	NewWriter func(gorp.Tx) W
	// New returns an entry with the given name in the project p.
	New func(name string, p project.Key) E
	// Retrieve reads the entry with the given key from snap.
	Retrieve func(ctx context.Context, snap gorp.Snapshot, key K) (E, error)
	// Location returns the group and the project of e.
	Location func(e E) (*group.Key, *project.Key)
	// SetGroup returns the action that moves an entry into the group with key g.
	SetGroup func(g group.Key) A
	// SetProject returns the action that moves an entry into the project with key p.
	SetProject func(p project.Key) A
	// SetName returns the action that renames an entry. The specs apply it beside
	// moves, so it must not move the entry.
	SetName func(name string) A
	// Resource is the resource type of an entry.
	Resource resource.Type
	// The fields below are read only by DescribeAppliedMoves and DescribeTieredMoves.
	//
	// HasGroup reads the entries with the given keys that sit in a group when grouped
	// is true, and the entries that do not when it is false.
	HasGroup func(
		ctx context.Context,
		snap gorp.Snapshot,
		keys []K,
		grouped bool,
	) ([]E, error)
	// OnAction calls handler with each action batch that the service broadcasts.
	OnAction func(
		handler func(context.Context, actions.Scoped[K, A]),
	) observe.Disconnect
	// MoveGroups moves the entries in groups into the project top in tx.
	MoveGroups func(
		ctx context.Context,
		tx gorp.Tx,
		groups []group.Key,
		top *resource.ID,
	) error
	// NewInGroup returns an entry with the given name in the group g and the project p,
	// where p is nil for a Core-wide entry. Only DescribeTieredMoves reads it.
	NewInGroup func(name string, g group.Key, p *project.Key) E
	// RemoveGroup is the action that moves an entry out of its group.
	RemoveGroup A
	// RemoveProject is the action that removes the project of an entry.
	RemoveProject A
}

// ItKeepsConcurrentMoves adds the specs of moves in concurrent transactions. noun names
// one entry in the spec text. moves runs in each spec, after the suite setup.
func ItKeepsConcurrentMoves[K gorp.Key, E gorp.Entry[K], A any, W MoveWriter[K, E, A]](
	noun string,
	moves func() Moves[K, E, A, W],
) {
	ginkgo.GinkgoHelper()
	ginkgo.It(
		"Should keep the group that a move writes during concurrent applies",
		func(ctx ginkgo.SpecContext) { moves().keepAppliedGroup(ctx) },
	)
	ginkgo.It(
		"Should keep a "+noun+" in the project of its group during concurrent moves",
		func(ctx ginkgo.SpecContext) { moves().keepProjectOfGroup(ctx) },
	)
}

// keepAppliedGroup checks that a set of the group survives concurrent applies.
func (m Moves[K, E, A, W]) keepAppliedGroup(ctx context.Context) {
	ginkgo.GinkgoHelper()
	groups := make([]group.Group, 50)
	for i := range groups {
		groups[i] = group.Group{
			Name:   fmt.Sprintf("Concurrent %d", i),
			Parent: new(project.ResourceID(m.Project)),
			Scope:  m.groupScope(),
		}
		m.createTempGroup(ctx, &groups[i])
	}
	created := m.createTemp(ctx, "concurrent")
	retrieveGroup := func() *group.Key {
		ginkgo.GinkgoHelper()
		g, _ := m.Location(m.retrieve(ctx, m.DB, created.GorpKey()))
		return g
	}
	var (
		wg    sync.WaitGroup
		moved atomic.Bool
	)
	for range 4 {
		wg.Go(func() {
			defer ginkgo.GinkgoRecover()
			for !moved.Load() {
				m.apply(ctx, created.GorpKey(), m.SetName("renamed"))
			}
		})
	}
	wg.Go(func() {
		defer ginkgo.GinkgoRecover()
		defer moved.Store(true)
		for _, g := range groups {
			m.apply(ctx, created.GorpKey(), m.SetGroup(g.Key))
			gomega.Expect(retrieveGroup()).To(gomega.Equal(&g.Key))
		}
	})
	wg.Wait()
	gomega.Expect(retrieveGroup()).
		To(gomega.Equal(&groups[len(groups)-1].Key))
}

// keepProjectOfGroup checks that an entry stays in the project of its group while
// concurrent applies move it between groups and projects.
func (m Moves[K, E, A, W]) keepProjectOfGroup(ctx context.Context) {
	ginkgo.GinkgoHelper()
	dest := project.Project{Name: uuid.New().String()}
	gomega.Expect(m.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return m.Projects.NewWriter(tx).Create(ctx, &dest)
	})).To(gomega.Succeed())
	ginkgo.DeferCleanup(func(ctx ginkgo.SpecContext) {
		gomega.Expect(m.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return m.Projects.NewWriter(tx).Delete(ctx, dest.Key)
		})).To(gomega.Succeed())
	})
	projects := []project.Key{m.Project, dest.Key}
	groups := make([]group.Group, len(projects))
	for i, p := range projects {
		groups[i] = group.Group{
			Name:   "destination",
			Parent: new(project.ResourceID(p)),
			Scope:  m.groupScope(),
		}
		m.createTempGroup(ctx, &groups[i])
	}
	key := m.createTemp(ctx, "moving").GorpKey()
	groupProject := map[group.Key]project.Key{
		groups[0].Key: m.Project,
		groups[1].Key: dest.Key,
	}
	var (
		wg   sync.WaitGroup
		done atomic.Bool
	)
	wg.Go(func() {
		defer ginkgo.GinkgoRecover()
		for i := 0; !done.Load(); i++ {
			m.apply(ctx, key, m.SetGroup(groups[i%len(groups)].Key))
		}
	})
	wg.Go(func() {
		defer ginkgo.GinkgoRecover()
		for i := 0; !done.Load(); i++ {
			m.apply(ctx, key, m.SetProject(projects[i%len(projects)]))
		}
	})
	wg.Go(func() {
		defer ginkgo.GinkgoRecover()
		defer done.Store(true)
		for range 200 {
			var res E
			gomega.Expect(m.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
				res, err = m.Retrieve(ctx, tx, key)
				return err
			})).To(gomega.Succeed())
			if g, p := m.Location(res); g != nil {
				gomega.Expect(p).To(gomega.Equal(new(groupProject[*g])))
			}
		}
	})
	wg.Wait()
}

// groupScope returns the scope of a group that can hold an entry.
func (m Moves[K, E, A, W]) groupScope() resource.Type {
	if group.Tiered(m.Resource) {
		return m.Resource
	}
	return resource.TypeProject
}

// createTempGroup creates g and deletes it when the spec ends.
func (m Moves[K, E, A, W]) createTempGroup(ctx context.Context, g *group.Group) {
	ginkgo.GinkgoHelper()
	gomega.Expect(m.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return m.Groups.NewWriter(tx).Create(ctx, g)
	})).To(gomega.Succeed())
	ginkgo.DeferCleanup(func(ctx ginkgo.SpecContext) {
		gomega.Expect(m.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return m.Groups.NewWriter(tx).Delete(ctx, g.Key)
		})).To(gomega.Succeed())
	})
}

// createTemp creates an entry with the given name in Project and deletes it when the
// spec ends.
func (m Moves[K, E, A, W]) createTemp(ctx context.Context, name string) E {
	ginkgo.GinkgoHelper()
	e := m.New(name, m.Project)
	gomega.Expect(m.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return m.NewWriter(tx).Create(ctx, e)
	})).To(gomega.Succeed())
	ginkgo.DeferCleanup(func(ctx ginkgo.SpecContext) {
		gomega.Expect(m.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return m.NewWriter(tx).Delete(ctx, e.GorpKey())
		})).To(gomega.Succeed())
	})
	return e
}

func (m Moves[K, E, A, W]) retrieve(ctx context.Context, snap gorp.Snapshot, key K) E {
	ginkgo.GinkgoHelper()
	return testutil.MustSucceed(m.Retrieve(ctx, snap, key))
}

func (m Moves[K, E, A, W]) apply(ctx context.Context, key K, acts ...A) {
	ginkgo.GinkgoHelper()
	gomega.Expect(m.DB.WithTx(ctx, func(tx gorp.Tx) error {
		_, err := m.NewWriter(tx).Apply(ctx, key, acts...)
		return err
	})).To(gomega.Succeed())
}
