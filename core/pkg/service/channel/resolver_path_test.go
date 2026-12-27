// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Arc paths", Ordered, func() {
	var (
		db       *gorp.DB
		svc      *channel.Service
		stand    group.Key
		standID  resource.ID
		standDir string
	)
	create := func(ctx SpecContext, name string) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &stand,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	deleteChannel := func(ctx SpecContext, key channel.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, key, false)
		})).To(Succeed())
	}

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		cfg, groups := serviceConfig(ctx, node, node.DB)
		svc = MustOpen(channel.OpenService(ctx, cfg))
		standDir = UniqueChannelName()
		g := group.Group{Name: standDir, Scope: resource.TypeChannel}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groups.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		stand, standID = g.Key, g.ResourceID()
	})

	It("Should bind a channel made again under a path at the next lookup", func(
		ctx SpecContext,
	) {
		first := create(ctx, "pt_01")
		path := standDir + ".pt_01"
		Expect(resolver.New(svc, db, nil).Resolve(ctx, path)).
			To(HaveField("ID", int(first.Key())))
		deleteChannel(ctx, first.Key())
		Expect(resolver.New(svc, db, nil).Resolve(ctx, path)).Error().
			To(MatchError(ContainSubstring(`no channel at "` + path + `"`)))
		second := create(ctx, "pt_01")
		DeferCleanup(func(ctx SpecContext) { deleteChannel(ctx, second.Key()) })
		Expect(second.Key()).ToNot(Equal(first.Key()))
		Expect(resolver.New(svc, db, nil).Resolve(ctx, path)).
			To(HaveField("ID", int(second.Key())))
	})

	It("Should name the symbol of a path by the path", func(ctx SpecContext) {
		ch := create(ctx, "pt_21")
		DeferCleanup(func(ctx SpecContext) { deleteChannel(ctx, ch.Key()) })
		path := standDir + ".pt_21"
		Expect(resolver.New(svc, db, nil).Resolve(ctx, path)).To(SatisfyAll(
			HaveField("ID", int(ch.Key())),
			HaveField("Name", path),
		))
	})

	It("Should find nothing at a path through a folder that the subject cannot see",
		func(ctx SpecContext) {
			ch := create(ctx, "pt_31")
			DeferCleanup(func(ctx SpecContext) { deleteChannel(ctx, ch.Key()) })
			hidden := resolver.NewSubject(
				svc,
				db,
				nil,
				func(context.Context) (func(resource.ID) bool, error) {
					return func(id resource.ID) bool { return id != standID }, nil
				},
			)
			Expect(hidden.Resolve(ctx, standDir+".pt_31")).Error().
				To(MatchError(query.ErrNotFound))
		})

	It("Should read a channel by its bare path in a calculation", func(
		ctx SpecContext,
	) {
		read := create(ctx, "tc_01")
		DeferCleanup(func(ctx SpecContext) { deleteChannel(ctx, read.Key()) })
		result := MustSucceed(
			compiler.NewAnalyzer(resolver.ByReader(svc, db), db).AnalyzeExpression(
				ctx,
				channel.Channel{Name: UniqueChannelName(), Virtual: true},
				"return "+standDir+".tc_01 * 2",
				false,
			),
		)
		Expect(result.Deps).To(ConsistOf(read.Key()))
	})

	analyze := func(
		ctx SpecContext,
		r arc.SymbolResolver,
		expression string,
	) error {
		GinkgoHelper()
		_, err := compiler.NewAnalyzer(resolver.ForEvery(r), db).AnalyzeExpression(
			ctx,
			channel.Channel{Name: UniqueChannelName(), Virtual: true},
			expression,
			false,
		)
		return err
	}

	It("Should name no channel in a folder that is similar to a missing name", func(
		ctx SpecContext,
	) {
		near := create(ctx, "flow_01")
		DeferCleanup(func(ctx SpecContext) { deleteChannel(ctx, near.Key()) })
		Eventually(func(g Gomega) {
			g.Expect(analyze(ctx, resolver.New(svc, db, nil), "return flow_02 * 2")).
				To(MatchError(SatisfyAll(
					ContainSubstring(`no channel has the name "flow_02". open it in `+
						`the editor to see similar names`),
					Not(ContainSubstring("flow_01")),
				)))
		}).Should(Succeed())
	})

	It("Should name no path of a channel in a folder for its name", func(
		ctx SpecContext,
	) {
		ch := create(ctx, "flow_21")
		DeferCleanup(func(ctx SpecContext) { deleteChannel(ctx, ch.Key()) })
		Eventually(func(g Gomega) {
			g.Expect(analyze(ctx, resolver.New(svc, db, nil), "return flow_21 * 2")).
				To(MatchError(SatisfyAll(
					ContainSubstring("undefined symbol: flow_21"),
					ContainSubstring(`channels in folders have the name "flow_21". `+
						`read one by its path`),
					Not(ContainSubstring(standDir)),
				)))
		}).Should(Succeed())
	})

	It("Should suggest no channel in a folder that the subject cannot see", func(
		ctx SpecContext,
	) {
		near := create(ctx, "flow_11")
		DeferCleanup(func(ctx SpecContext) { deleteChannel(ctx, near.Key()) })
		Eventually(func(g Gomega) {
			g.Expect(resolver.New(svc, db, nil).Search(ctx, "flow_11")).
				To(ContainElement(HaveField("ID", int(near.Key()))))
		}).Should(Succeed())
		hidden := resolver.NewSubject(
			svc,
			db,
			nil,
			func(context.Context) (func(resource.ID) bool, error) {
				return func(id resource.ID) bool { return id != standID }, nil
			},
		)
		Expect(analyze(ctx, hidden, "return flow_12 * 2")).To(SatisfyAll(
			MatchError(ContainSubstring("undefined symbol: flow_12")),
			Not(MatchError(ContainSubstring("flow_11"))),
		))
	})

	Describe("Calculated channels analyzed before they are stored", func() {
		createMany := func(ctx SpecContext, reads func(first string) string) error {
			GinkgoHelper()
			analyzer := compiler.NewAnalyzer(resolver.ByReader(svc, db), db)
			first := channel.Channel{
				Name:    UniqueChannelName(),
				Virtual: true,
				Group:   &stand,
			}
			if _, err := analyzer.AnalyzeExpression(
				ctx,
				first,
				"return 1.0",
				false,
			); err != nil {
				return err
			}
			_, err := analyzer.AnalyzeExpression(
				ctx,
				channel.Channel{
					Name:    UniqueChannelName(),
					Virtual: true,
					Group:   &stand,
				},
				"return "+reads(first.Name)+" * 2",
				false,
			)
			return err
		}

		It("Should resolve a channel in a folder at its path", func(ctx SpecContext) {
			Expect(createMany(ctx, func(first string) string {
				return standDir + "." + first
			})).To(Succeed())
		})

		It("Should not resolve a channel in a folder by its name", func(
			ctx SpecContext,
		) {
			var first string
			Expect(createMany(ctx, func(name string) string {
				first = name
				return name
			})).To(MatchError(ContainSubstring("undefined symbol: " + first)))
		})
	})

	It("Should name a bare path that matches nothing", func(ctx SpecContext) {
		missing := standDir + ".missing"
		analyzer := compiler.NewAnalyzer(resolver.ByReader(svc, db), db)
		res, err := analyzer.AnalyzeExpression(
			ctx,
			channel.Channel{Name: UniqueChannelName(), Virtual: true},
			"return "+missing+" * 2",
			false,
		)
		Expect(err).
			To(MatchError(ContainSubstring(missing + " does not exist")))
		Expect(res.Unresolved).To(ConsistOf(missing))
	})
})
