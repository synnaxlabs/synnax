// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package compiler_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	db         *gorp.DB
	channelSvc *channel.Service
	groups     *group.Service
	creator    calctestutil.Creator
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: node.DB,
	}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: node.DB,
	}))
	groups = MustOpen(group.OpenService(ctx, group.ServiceConfig{
		DB:        node.DB,
		NameRules: NameRules(),
	}))
	channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  statusSvc,
		Group:   groups,
	}))
	creator = calctestutil.Creator{
		DB:      db,
		Channel: channelSvc,
		Calculation: MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:      db,
			Channel: channelSvc,
			Framer:  node.Framer,
		})),
	}
})

var _ = Describe("Compile", func() {
	It("Should compile simple expression", func(ctx SpecContext) {
		base := channel.Channel{Name: "base", DataType: telem.Int64T, Virtual: true}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &base)
		})).To(Succeed())
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       "calc",
			DataType:   telem.Int64T,
			Expression: "return base * 2",
		}))
		mod := MustSucceed(compiler.Compile(ctx, db, compiler.Config{
			ChannelService: channelSvc,
			Channel:        calc,
			Calculation:    MustSucceed(creator.CalculationOf(ctx, calc.Key())),
		}))
		Expect(mod.Channel.Key()).To(Equal(calc.Key()))
		Expect(mod.Dependencies.Reads.Slice()).To(ContainElement(base.Key()))
		Expect(mod.Dependencies.Writes.Slice()).To(ContainElement(calc.Key()))
	})

	It("Should compile an expression whose last line ends in a comment", func(
		ctx SpecContext,
	) {
		base := channel.Channel{
			Name:     "comment_base",
			DataType: telem.Int64T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &base)
		})).To(Succeed())
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       "comment_calc",
			DataType:   telem.Int64T,
			Expression: "return comment_base * 2 // doubled",
		}))
		mod := MustSucceed(compiler.Compile(ctx, db, compiler.Config{
			ChannelService: channelSvc,
			Channel:        calc,
			Calculation:    MustSucceed(creator.CalculationOf(ctx, calc.Key())),
		}))
		Expect(mod.Dependencies.Reads.Slice()).To(ContainElement(base.Key()))
	})

	It("Should compile expression with operations", func(ctx SpecContext) {
		base := channel.Channel{Name: "base2", DataType: telem.Int64T, Virtual: true}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &base)
		})).To(Succeed())
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       "calc2",
			DataType:   telem.Int64T,
			Expression: "return base2 + 1",
			Operations: []calculation.Operation{{Variant: calculation.AvgOperation{
				Window: calculation.Window{Duration: 5 * telem.Second},
			}}},
		}))
		mod := MustSucceed(compiler.Compile(ctx, db, compiler.Config{
			ChannelService: channelSvc,
			Channel:        calc,
			Calculation:    MustSucceed(creator.CalculationOf(ctx, calc.Key())),
		}))
		Expect(mod.Channel.Key()).To(Equal(calc.Key()))
		Expect(mod.Dependencies.Reads.Slice()).To(ContainElement(base.Key()))
	})

	It("Should compile with multiple dependencies", func(ctx SpecContext) {
		channels := []channel.Channel{
			{Name: "base3", DataType: telem.Int64T, Virtual: true},
			{Name: "base4", DataType: telem.Int64T, Virtual: true},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).CreateMany(ctx, &channels)
		})).To(Succeed())
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       "calc3",
			DataType:   telem.Int64T,
			Expression: "return base3 + base4",
		}))
		mod := MustSucceed(compiler.Compile(ctx, db, compiler.Config{
			ChannelService: channelSvc,
			Channel:        calc,
			Calculation:    MustSucceed(creator.CalculationOf(ctx, calc.Key())),
		}))
		Expect(
			mod.Dependencies.Reads.Slice(),
		).To(ContainElements(channel.KeysFromChannels(channels)))
		Expect(mod.Dependencies.Writes.Slice()).To(ContainElement(calc.Key()))
	})

	It("Should compile expression with derivative operation", func(ctx SpecContext) {
		base := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &base)
		})).To(Succeed())
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Float64T,
			Expression: "return " + base.Name,
			Operations: []calculation.Operation{
				{Variant: calculation.DerivativeOperation{}},
			},
		}))
		mod := MustSucceed(compiler.Compile(ctx, db, compiler.Config{
			ChannelService: channelSvc,
			Channel:        calc,
			Calculation:    MustSucceed(creator.CalculationOf(ctx, calc.Key())),
		}))
		Expect(mod.Channel.Key()).To(Equal(calc.Key()))
		Expect(mod.Dependencies.Reads.Slice()).To(ContainElement(base.Key()))
	})

	It("Should compile when channels have the names of its node types", func(
		ctx SpecContext,
	) {
		channels := []channel.Channel{
			{Name: "on", DataType: telem.Int64T, Virtual: true},
			{Name: "write", DataType: telem.Int64T, Virtual: true},
			{Name: UniqueChannelName(), DataType: telem.Int64T, Virtual: true},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).CreateMany(ctx, &channels)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).DeleteManyByNames(
					ctx, []string{"on", "write"}, false,
				)
			})).To(Succeed())
		})
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Int64T,
			Expression: "return write + " + channels[2].Name + " * 2",
		}))
		mod := MustSucceed(compiler.Compile(ctx, db, compiler.Config{
			ChannelService: channelSvc,
			Channel:        calc,
			Calculation:    MustSucceed(creator.CalculationOf(ctx, calc.Key())),
		}))
		Expect(mod.Dependencies.Reads.Slice()).To(ContainElements(
			channels[1].Key(), channels[2].Key(),
		))
		Expect(mod.Dependencies.Writes.Slice()).To(ContainElement(calc.Key()))
	})

	It("Should compile when a channel it reads has the key of a node", func(
		ctx SpecContext,
	) {
		base := channel.Channel{Name: "op_0", DataType: telem.Int64T, Virtual: true}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &base)
		})).To(Succeed())
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Int64T,
			Expression: "return op_0 * 2",
			Operations: []calculation.Operation{{Variant: calculation.AvgOperation{
				Window: calculation.Window{Duration: 5 * telem.Second},
			}}},
		}))
		mod := MustSucceed(compiler.Compile(ctx, db, compiler.Config{
			ChannelService: channelSvc,
			Channel:        calc,
			Calculation:    MustSucceed(creator.CalculationOf(ctx, calc.Key())),
		}))
		Expect(mod.Dependencies.Reads.Slice()).To(ContainElement(base.Key()))
		Expect(mod.Dependencies.Writes.Slice()).To(ContainElement(calc.Key()))
	})

	It("Should fail with invalid expression", func(ctx SpecContext) {
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       "calc4",
			DataType:   telem.Int64T,
			Expression: "return 1",
		}))
		c := MustSucceed(creator.CalculationOf(ctx, calc.Key()))
		c.Expression = "return invalid_syntax {{"
		Expect(compiler.Compile(ctx, db, compiler.Config{
			ChannelService: channelSvc,
			Channel:        calc,
			Calculation:    c,
		})).Error().To(ContainSubstring("extraneous input '{'"))
	})
})

var _ = Describe("Check", func() {
	// check analyzes c as the calculation that writes out over the channels in the
	// database, gives out the type of the analysis, and checks the compile of c, as a
	// save does.
	check := func(
		ctx SpecContext,
		out channel.Channel,
		c calculation.Calculation,
	) error {
		GinkgoHelper()
		a := compiler.NewAnalyzer(resolver.New(channelSvc, db), db)
		result := MustSucceed(a.AnalyzeExpression(
			ctx,
			out,
			c.Expression,
			compiler.HasDerivative(c.Operations),
		))
		out.DataType = result.ChanDataType
		c.Output = out.Key()
		return compiler.Check(ctx, db, result, compiler.Config{
			ChannelService: channelSvc,
			Channel:        out,
			Calculation:    c,
		})
	}

	It("Should accept a calculation whose program compiles", func(ctx SpecContext) {
		base := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &base)
		})).To(Succeed())
		out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Float64T,
			Expression: "return 1.0",
		}))
		Expect(check(ctx, out, calculation.Calculation{
			Expression: "return " + base.Name + " * 2.0",
			Operations: []calculation.Operation{{Variant: calculation.AvgOperation{
				Window: calculation.Window{Duration: 5 * telem.Second},
			}}},
		})).To(Succeed())
	})

	It("Should return the compile error of an operation that the type of the "+
		"expression does not take", func(ctx SpecContext) {
		out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Int64T,
			Expression: "return 1",
		}))
		Expect(check(ctx, out, calculation.Calculation{
			Expression: `return "a"`,
			Operations: []calculation.Operation{{Variant: calculation.AvgOperation{
				Window: calculation.Window{Duration: 5 * telem.Second},
			}}},
		})).To(MatchError(ContainSubstring(
			"type mismatch: str is not compatible with numeric in edge from " +
				"'calculation' output 'output' to 'avg' input 'input'",
		)))
	})

	It("Should name no channel in the hint when a channel that the expression "+
		"writes is renamed after the analysis", func(ctx SpecContext) {
		target := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &target)
		})).To(Succeed())
		out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Float64T,
			Expression: "return 1.0",
		}))
		c := calculation.Calculation{
			Expression: target.Name + " = 1.0\nreturn 2.0",
			Output:     out.Key(),
		}
		result := MustSucceed(compiler.NewAnalyzer(resolver.New(channelSvc, db), db).
			AnalyzeExpression(ctx, out, c.Expression, false))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).
				Rename(ctx, target.Key(), target.Name+"x", false)
		})).To(Succeed())
		Expect(compiler.Check(ctx, db, result, compiler.Config{
			ChannelService: channelSvc,
			Channel:        out,
			Calculation:    c,
		})).To(MatchError(SatisfyAll(
			ContainSubstring("undefined symbol: "+target.Name),
			Not(ContainSubstring(target.Name+"x")),
		)))
	})
})

var _ = Describe("HasDerivative", func() {
	window := calculation.Window{Duration: telem.Second}
	DescribeTable("Should report whether the operations hold a derivative", func(
		ops []calculation.Operation,
		expected bool,
	) {
		Expect(compiler.HasDerivative(ops)).To(Equal(expected))
	},
		Entry("no operations", nil, false),
		Entry("a window operation", []calculation.Operation{
			{Variant: calculation.AvgOperation{Window: window}},
		}, false),
		Entry("a derivative", []calculation.Operation{
			{Variant: calculation.DerivativeOperation{}},
		}, true),
		Entry("a derivative after a window operation", []calculation.Operation{
			{Variant: calculation.MaxOperation{Window: window}},
			{Variant: calculation.DerivativeOperation{}},
		}, true),
	)
})

var _ = Describe("PreProcess", func() {
	It("Should read the channels of an expression whose last line ends in a comment",
		func(ctx SpecContext) {
			base := channel.Channel{
				Name:     "pre_comment_base",
				DataType: telem.Int64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &base)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: "return pre_comment_base * 2 // doubled",
			}))
			prog := MustSucceed(compiler.PreProcess(ctx, db, compiler.Config{
				ChannelService: channelSvc,
				Channel:        calc,
				Calculation:    MustSucceed(creator.CalculationOf(ctx, calc.Key())),
			}))
			Expect(prog.Functions).To(HaveLen(1))
			Expect(prog.Functions[0].Channels.Read).To(HaveKey(uint32(base.Key())))
		},
	)
})
