// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resolver_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Readers in projects", Ordered, func() {
	var (
		db             *gorp.DB
		svc            *channel.Service
		groups         *group.Service
		stand3, stand4 *project.Key
		// at3 and at4 share one path in two projects, and wide is Core-wide.
		at3, at4, wide channel.Channel
		path, widePath string
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		svc, groups = openService(ctx, node)
		MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
		createProject := func(name string) *project.Key {
			GinkgoHelper()
			p := project.Project{Key: uuid.New(), Name: name}
			Expect(gorp.WrapWriter[project.Key, *project.Project](db).Set(ctx, &p)).
				To(Succeed())
			return &p.Key
		}
		stand3, stand4 = createProject("stand_3"), createProject("stand_4")
		create := func(p *project.Key, folder, name string) channel.Channel {
			GinkgoHelper()
			g := group.Group{Name: folder, Scope: resource.TypeChannel}
			if p != nil {
				g.Parent = new(project.ResourceID(*p))
			}
			ch := channel.Channel{Name: name, DataType: telem.Float32T, Virtual: true}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := groups.NewWriter(tx).Create(ctx, &g); err != nil {
					return err
				}
				ch.Group = &g.Key
				return svc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		folder, name := UniqueChannelName(), UniqueChannelName()
		at3, at4 = create(stand3, folder, name), create(stand4, folder, name)
		path = folder + "." + name
		folder = UniqueChannelName()
		wide = create(nil, folder, name)
		widePath = folder + "." + name
	})
	id := func(ch channel.Channel) types.GomegaMatcher {
		return HaveField("ID", int(ch.Key()))
	}

	It("Should resolve one path to the channel of each project", func(ctx SpecContext) {
		Expect(resolver.New(svc, db, stand3).Resolve(ctx, path)).To(id(at3))
		Expect(resolver.New(svc, db, stand4).Resolve(ctx, path)).To(id(at4))
	})

	It("Should resolve a Core-wide path for every reader", func(ctx SpecContext) {
		for _, reader := range []*project.Key{nil, stand3, stand4} {
			Expect(resolver.New(svc, db, reader).Resolve(ctx, widePath)).To(id(wide))
		}
	})

	It("Should not resolve the path of a project for a Core-wide reader", func(
		ctx SpecContext,
	) {
		Expect(resolver.New(svc, db, nil).Resolve(ctx, path)).Error().
			To(MatchError(query.ErrNotFound))
	})

	It("Should resolve a channel at the top of a project by its name", func(
		ctx SpecContext,
	) {
		top := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
			Project:  stand3,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &top)
		})).To(Succeed())
		Expect(resolver.New(svc, db, stand3).Resolve(ctx, top.Name)).To(id(top))
		for _, reader := range []*project.Key{nil, stand4} {
			Expect(resolver.New(svc, db, reader).Resolve(ctx, top.Name)).Error().
				To(MatchError(query.ErrNotFound))
		}
	})

	It("Should resolve a channel of any project by key", func(ctx SpecContext) {
		for _, reader := range []*project.Key{nil, stand4} {
			Expect(resolver.New(svc, db, reader).ResolveKey(ctx, uint32(at3.Key()))).
				To(id(at3))
		}
	})

	It("Should find only the channels that the reader can name in a search", func(
		ctx SpecContext,
	) {
		search := func(
			g Gomega,
			reader *project.Key,
			want, not types.GomegaMatcher,
		) {
			GinkgoHelper()
			found := MustSucceed(resolver.New(svc, db, reader).Search(ctx, at3.Name))
			g.Expect(found).To(want)
			g.Expect(found).ToNot(not)
		}
		at := func(ch channel.Channel, name string) types.GomegaMatcher {
			return SatisfyAll(id(ch), HaveField("Name", name))
		}
		Eventually(func(g Gomega) {
			search(g, stand3, ContainElements(at(at3, path), at(wide, widePath)),
				ContainElement(id(at4)))
			search(g, stand4, ContainElements(at(at4, path), at(wide, widePath)),
				ContainElement(id(at3)))
			search(g, nil, ContainElement(at(wide, widePath)),
				ContainElement(BeElementOf(id(at3), id(at4))))
		}).Should(Succeed())
	})

	Describe("NewSubject", func() {
		It("Should resolve in the project of the reader", func(ctx SpecContext) {
			r := resolver.NewSubject(svc, db, stand4, func(
				context.Context,
			) (func(resource.ID) bool, error) {
				return func(id resource.ID) bool { return id != at3.ResourceID() }, nil
			})
			Expect(r.Resolve(ctx, path)).To(id(at4))
		})
	})

	Describe("NewChecked", func() {
		It("Should look up again in the project of the reader", func(ctx SpecContext) {
			var lookups resolver.Lookups
			r := resolver.NewChecked(svc, db, stand3, &lookups)
			Expect(r.Resolve(ctx, path)).To(id(at3))
			Expect(lookups.Unchanged(ctx, db)).To(BeTrue())
		})
	})

	Describe("ByReader", func() {
		It("Should return the resolver of each reader", func(ctx SpecContext) {
			by := resolver.ByReader(svc, db)
			Expect(by(stand3).Resolve(ctx, path)).To(id(at3))
			Expect(by(stand4).Resolve(ctx, path)).To(id(at4))
			Expect(by(nil).Resolve(ctx, path)).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("ForEvery", func() {
		It("Should return one resolver for every reader", func(ctx SpecContext) {
			r := resolver.New(svc, db, stand3)
			for _, reader := range []*project.Key{nil, stand3, stand4} {
				Expect(resolver.ForEvery(r)(reader)).To(BeIdenticalTo(r))
			}
		})
	})
})
