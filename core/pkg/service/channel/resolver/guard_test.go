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
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("BareGuard", Ordered, func() {
	var (
		db     *gorp.DB
		svc    *channel.Service
		groups *group.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		svc, groups = openService(ctx, node)
	})
	folder := func(ctx context.Context, name string) *group.Key {
		GinkgoHelper()
		g := MustSucceed(groups.CreateOrRetrieve(ctx, name, resource.TypeChannel))
		return &g.Key
	}
	create := func(ctx context.Context, name string, g *group.Key) channel.Key {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     name,
			DataType: telem.Float64T,
			Virtual:  true,
			Group:    g,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch.Key()
	}
	// guarded returns a root whose channel resolver is a BareGuard for the kept
	// channels with keys, and that guard.
	guarded := func(
		ctx context.Context,
		keys ...channel.Key,
	) (*symbol.Symbol, *resolver.BareGuard) {
		GinkgoHelper()
		lookups := &resolver.Lookups{}
		guard := MustSucceed(resolver.NewBareGuard(
			ctx,
			svc,
			db,
			lookups,
			resolver.NewChecked(svc, db, lookups),
			keys,
		))
		root := symbol.NewRoot(guard, stl.NewSymbols())
		guard.Bind(root)
		return root, guard
	}
	// compile compiles raw against a root that guards the kept channels with keys, and
	// returns the error of the compile or of the check of the guard.
	compile := func(ctx context.Context, raw string, keys ...channel.Key) error {
		GinkgoHelper()
		root, guard := guarded(ctx, keys...)
		program, err := arc.CompileText(ctx, arc.Text{Raw: raw}, root)
		if err != nil {
			return err
		}
		held := make([]types.Channels, 0, len(program.Functions))
		for _, f := range program.Functions {
			held = append(held, f.Channels)
		}
		return guard.Check(ctx, held)
	}

	Describe("Resolve", func() {
		It(
			"Should read a bare name as the kept channel whose path Arc cannot read",
			func(
				ctx SpecContext,
			) {
				name := UniqueChannelName()
				create(ctx, name, nil)
				kept := create(ctx, name, folder(ctx, "Stand A"))
				root, _ := guarded(ctx, kept)
				Expect(root.Resolve(ctx, name)).To(HaveField("ID", int(kept)))
			},
		)

		It("Should read a bare name as the top-level channel when Arc can read the "+
			"path of the kept channel", func(ctx SpecContext) {
			name := UniqueChannelName()
			top := create(ctx, name, nil)
			kept := create(ctx, name, folder(ctx, "plant"))
			root, _ := guarded(ctx, kept)
			Expect(root.Resolve(ctx, name)).To(HaveField("ID", int(top)))
		})

		It("Should leave out a key that no channel holds", func(ctx SpecContext) {
			name := UniqueChannelName()
			top := create(ctx, name, nil)
			root, _ := guarded(ctx, channel.Key(1<<31))
			Expect(root.Resolve(ctx, name)).To(HaveField("ID", int(top)))
		})
	})

	Describe("Check", func() {
		DescribeTable(
			"Should refuse a text that reads a kept channel by a bare name where Arc "+
				"cannot read its path",
			func(ctx SpecContext, place, name string, top bool, raw, hint string) {
				if top {
					create(ctx, name, nil)
				}
				kept := create(ctx, name, folder(ctx, place))
				Expect(compile(ctx, raw, kept)).To(MatchError(SatisfyAll(
					ContainSubstring(`"`+name+`" reads channel "`+place+"."+name+`"`),
					ContainSubstring(hint+", then write the path of the channel"),
				)))
			},
			Entry(
				"a folder that Arc cannot read, beside a top-level channel of the name",
				"Stand A",
				"pt_guard_a",
				true,
				"func f() f64 { return pt_guard_a }",
				`folder "Stand A" cannot be read in Arc yet. rename the folder`,
			),
			Entry(
				"a folder that Arc cannot read, with no top-level channel of the name",
				"Stand A",
				"pt_guard_b",
				false,
				"func f() f64 { return pt_guard_b }",
				`folder "Stand A" cannot be read in Arc yet. rename the folder`,
			),
			Entry(
				"a write of a channel in a folder that Arc cannot read",
				"Stand A",
				"pt_guard_c",
				true,
				"func f() { pt_guard_c = 1.0 }",
				`folder "Stand A" cannot be read in Arc yet. rename the folder`,
			),
			Entry(
				"a path that an imported module names as a member",
				"math",
				"inf",
				true,
				"import math\nfunc f() f64 { return inf }",
				"an imported module holds a member at the path. rename the folder "+
					`"math"`,
			),
		)

		DescribeTable(
			"Should refuse a text that reads the channel of a bare name in place of a "+
				"kept channel of the name that it no longer reads",
			func(ctx SpecContext, raw func(name string) string) {
				name := UniqueChannelName()
				create(ctx, name, nil)
				kept := create(ctx, name, folder(ctx, "plant"))
				Expect(compile(ctx, raw(name), kept)).To(MatchError(SatisfyAll(
					ContainSubstring(`"`+name+`" now reads a channel that is not in `+
						`a folder, but it read channel "plant.`+name+`" before`),
					ContainSubstring(`write the path "plant.`+name+`" to read that `+
						`channel. to read the channel that is not in a folder, remove `+
						`"`+name+`" and save a text that builds with no errors. then `+
						`add "`+name+`" again`),
				)))
			},
			Entry("a read", func(name string) string {
				return "func f() f64 { return " + name + " }"
			}),
			Entry("a write", func(name string) string {
				return "func f() { " + name + " = 1.0 }"
			}),
			Entry("a write through a variable", func(name string) string {
				return "func f() {\n\tx := " + name + "\n\tx = 1.0\n}"
			}),
		)

		It("Should pass a text that reads the channel of a bare name that is kept "+
			"beside a kept channel of the name in a folder", func(ctx SpecContext) {
			name := UniqueChannelName()
			top := create(ctx, name, nil)
			kept := create(ctx, name, folder(ctx, "plant"))
			Expect(compile(ctx, "func f() f64 { return "+name+" }", kept, top)).
				To(Succeed())
		})

		It("Should pass a text that reads the kept channel by its path and the "+
			"channel of its bare name", func(ctx SpecContext) {
			name := UniqueChannelName()
			create(ctx, name, nil)
			kept := create(ctx, name, folder(ctx, "plant"))
			Expect(compile(
				ctx,
				"func f() f64 { return plant."+name+" + "+name+" }",
				kept,
			)).To(Succeed())
		})

		It("Should pass a text that reads the kept channel by its path", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			kept := create(ctx, name, folder(ctx, "plant"))
			Expect(compile(ctx, "func f() f64 { return plant."+name+" }", kept)).
				To(Succeed())
		})

		It("Should pass a text that reads the kept channel by its path where a "+
			"variable that it declares holds the name of the folder", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			kept := create(ctx, name, folder(ctx, "plant"))
			Expect(compile(
				ctx,
				"func f() f64 {\n\tplant := 2.0\n\treturn plant."+name+" + plant\n}",
				kept,
			)).To(Succeed())
		})

		It("Should pass a text where a variable that it declares takes the bare name",
			func(ctx SpecContext) {
				name := UniqueChannelName()
				kept := create(ctx, name, folder(ctx, "Stand A"))
				Expect(compile(
					ctx,
					"func f() f64 {\n\t"+name+" := 2.0\n\treturn "+name+"\n}",
					kept,
				)).To(Succeed())
			})
	})

	Describe("NewBareGuard", func() {
		It("Should record the paths of the kept channels as lookups", func(
			ctx SpecContext,
		) {
			g := folder(ctx, "Stand B")
			kept := create(ctx, UniqueChannelName(), g)
			lookups := &resolver.Lookups{}
			MustSucceed(resolver.NewBareGuard(
				ctx,
				svc,
				db,
				lookups,
				resolver.NewChecked(svc, db, lookups),
				[]channel.Key{kept},
			))
			Expect(lookups.Unchanged(ctx, db)).To(BeTrue())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groups.NewWriter(tx).Rename(ctx, *g, "Stand C")
			})).To(Succeed())
			Expect(lookups.Unchanged(ctx, db)).To(BeFalse())
		})
	})
})
