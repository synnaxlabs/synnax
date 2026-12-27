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
	"github.com/synnaxlabs/synnax/pkg/service/project"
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
	analyze := func(
		ctx SpecContext,
		symbols func(reader *project.Key) arc.SymbolResolver,
		expression string,
	) (compiler.AnalysisResult, error) {
		return compiler.NewAnalyzer(symbols, db).AnalyzeExpression(
			ctx,
			channel.Channel{Name: UniqueChannelName(), Virtual: true},
			expression,
			false,
		)
	}
	// analyzeError returns only the error, since a refused analysis has a result too.
	analyzeError := func(
		ctx SpecContext,
		r arc.SymbolResolver,
		expression string,
	) error {
		_, err := analyze(ctx, resolver.ForEvery(r), expression)
		return err
	}
	// newHidden returns the resolver of a subject that cannot see the folder.
	newHidden := func() arc.SymbolResolver {
		return resolver.NewSubject(
			svc,
			db,
			nil,
			func(context.Context) (func(resource.ID) bool, error) {
				return func(id resource.ID) bool {
					return id != group.ResourceID(stand)
				}, nil
			},
		)
	}

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		var groups *group.Service
		svc, groups = openService(ctx, node)
		g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groups.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		stand, standDir = g.Key, g.Name
	})

	It("Should bind a channel made again under a path at the next lookup", func(
		ctx SpecContext,
	) {
		first := create(ctx, "pt_01")
		path := standDir + ".pt_01"
		Expect(resolver.New(svc, db, nil).Resolve(ctx, path)).
			To(HaveField("ID", int(first.Key())))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, first.Key(), false)
		})).To(Succeed())
		Expect(resolver.New(svc, db, nil).Resolve(ctx, path)).Error().
			To(MatchError(ContainSubstring(`no channel at "` + path + `"`)))
		second := create(ctx, "pt_01")
		Expect(second.Key()).ToNot(Equal(first.Key()))
		Expect(resolver.New(svc, db, nil).Resolve(ctx, path)).
			To(HaveField("ID", int(second.Key())))
	})

	It("Should name the symbol of a path by the path", func(ctx SpecContext) {
		ch := create(ctx, "pt_21")
		path := standDir + ".pt_21"
		Expect(resolver.New(svc, db, nil).Resolve(ctx, path)).To(SatisfyAll(
			HaveField("ID", int(ch.Key())),
			HaveField("Name", path),
		))
	})

	It("Should find nothing at a path through a folder that the subject cannot see",
		func(ctx SpecContext) {
			create(ctx, "pt_31")
			Expect(newHidden().Resolve(ctx, standDir+".pt_31")).Error().
				To(MatchError(query.ErrNotFound))
		})

	It("Should read a channel by its bare path in a calculation", func(
		ctx SpecContext,
	) {
		read := create(ctx, "tc_01")
		result := MustSucceed(analyze(
			ctx, resolver.ByReader(svc, db), "return "+standDir+".tc_01 * 2",
		))
		Expect(result.Deps).To(ConsistOf(read.Key()))
	})

	It("Should name no channel in a folder that is similar to a missing name", func(
		ctx SpecContext,
	) {
		create(ctx, "flow_01")
		Eventually(func(g Gomega) {
			g.Expect(analyzeError(ctx, resolver.New(svc, db, nil), "return flow_02 * 2")).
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
		create(ctx, "flow_21")
		Eventually(func(g Gomega) {
			g.Expect(analyzeError(ctx, resolver.New(svc, db, nil), "return flow_21 * 2")).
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
		Eventually(func(g Gomega) {
			g.Expect(resolver.New(svc, db, nil).Search(ctx, "flow_11")).
				To(ContainElement(HaveField("ID", int(near.Key()))))
		}).Should(Succeed())
		Expect(newHidden().Search(ctx, "flow_11")).To(BeEmpty())
		Expect(analyzeError(ctx, newHidden(), "return flow_12 * 2")).To(SatisfyAll(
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
		res, err := analyze(ctx, resolver.ByReader(svc, db), "return "+missing+" * 2")
		Expect(err).
			To(MatchError(ContainSubstring(missing + " does not exist")))
		Expect(res.Unresolved).To(ConsistOf(missing))
	})
})
