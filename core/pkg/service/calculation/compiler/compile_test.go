// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package compiler_test

import (
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/ir"
	arcjoin "github.com/synnaxlabs/arc/join"
	stlchannels "github.com/synnaxlabs/arc/stl/channels"
	stljoin "github.com/synnaxlabs/arc/stl/join"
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
	"github.com/tetratelabs/wazero"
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
	channelSvc = OpenService(ctx, node, statusSvc, groups)
	creator = calctestutil.Creator{
		DB:      db,
		Channel: channelSvc,
		Calculation: MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:      db,
			Channel: channelSvc,
		})),
	}
})

// inputValue returns the configured value of the input of n with the given name.
func inputValue(n ir.Node, name string) any {
	GinkgoHelper()
	return MustBeOK(n.Inputs.Get(name)).Value
}

var _ = Describe("Compile", func() {
	It("Should compile simple expression", func(ctx SpecContext) {
		base := channel.Channel{Name: "base", DataType: telem.Int64T, Virtual: true}
		Create(ctx, db, channelSvc, &base)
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

	DescribeTable("Should compile a valid module for a body that returns on some paths",
		func(ctx SpecContext, name, expression string) {
			base := channel.Channel{
				Name:     name + "_base",
				DataType: telem.Int64T,
				Virtual:  true,
			}
			Create(ctx, db, channelSvc, &base)
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       name,
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf(expression, base.Name),
			}))
			mod := MustSucceed(compiler.Compile(ctx, db, compiler.Config{
				ChannelService: channelSvc,
				Channel:        calc,
				Calculation:    MustSucceed(creator.CalculationOf(ctx, calc.Key())),
			}))
			r := wazero.NewRuntime(ctx)
			defer func() { Expect(r.Close(ctx)).To(Succeed()) }()
			Expect(r.CompileModule(ctx, mod.WASM)).Error().ToNot(HaveOccurred())
		},
		Entry("a return in an if", "partial_if", "if %s > 0 { return %[1]s }"),
		Entry("a return in a loop", "partial_loop", "for %s > 0 { return %[1]s }"),
	)

	derivative := calculation.Operation{Variant: calculation.DerivativeOperation{}}
	DescribeTable("Should give the result in the unit of the output channel",
		func(
			ctx SpecContext,
			expression, unit string,
			ignored bool,
			expected string,
			dt telem.DataType,
			ops ...calculation.Operation,
		) {
			base := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
				Units:    map[channel.UnitKey]string{0: "psi"},
			}
			Create(ctx, db, channelSvc, &base)
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				Expression: strings.ReplaceAll(expression, "%s", base.Name),
				Operations: ops,
			}))
			calc.DataType = dt
			if unit != "" {
				calc.Units = map[channel.UnitKey]string{0: unit}
			}
			record := MustSucceed(creator.CalculationOf(ctx, calc.Key()))
			if ignored {
				record.Units = []channel.UnitUse{
					{Channel: calc.Key(), Unit: channel.UnitKey(telem.UnknownUnit)},
				}
			}
			mod := MustSucceed(compiler.Compile(ctx, db, compiler.Config{
				ChannelService: channelSvc,
				Channel:        calc,
				Calculation:    record,
			}))
			result := mod.Functions[len(mod.Functions)-1].Outputs[0].Type
			if expected == "" {
				Expect(result.Unit).To(BeNil())
			} else {
				Expect(result.Unit).To(HaveValue(HaveField("Name", expected)))
			}
		},
		Entry("a unit that converts", "return %s", "bar", false, "bar", telem.Float32T),
		Entry("a unit that the calculation ignores",
			"return %s", "bar", true, "psi", telem.Float32T),
		Entry("an output with no unit",
			"return %s", "", false, "psi", telem.Float32T),
		Entry("an expression with no unit",
			"return %s / %s", "bar", false, "", telem.Float32T),
		Entry("a derivative, which divides by a second",
			"return %s", "bar/s", false, "bar/s", telem.Float64T, derivative),
		Entry(
			"a derivative of a derivative",
			"return %s",
			"bar/s²",
			false,
			"bar/s²",
			telem.Float64T,
			derivative,
			derivative,
		),
		Entry("a derivative with a listed unit",
			"return %s * 1L", "kW", false, "kW", telem.Float64T, derivative),
		Entry("a derivative that is in the unit of the output already",
			"return %s", "psi/s", false, "psi", telem.Float64T, derivative),
		Entry("a derivative into an output with no unit",
			"return %s", "", false, "psi", telem.Float64T, derivative),
	)

	It("Should read a relabeled channel in its new unit", func(ctx SpecContext) {
		base := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
			Units:    map[channel.UnitKey]string{0: "psi"},
		}
		Create(ctx, db, channelSvc, &base)
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			Expression: "return " + base.Name + " + 50psi",
		}))
		cfg := compiler.Config{
			ChannelService: channelSvc,
			Channel:        calc,
			Calculation:    MustSucceed(creator.CalculationOf(ctx, calc.Key())),
		}
		before := MustSucceed(compiler.CompileIn(ctx, db, cfg))
		cfg.Changes = channel.Changes{
			{Prev: base, Next: MustSucceed(channel.LabelUnit(base, 0, "bar"))},
		}
		after := MustSucceed(compiler.CompileIn(ctx, db, cfg))
		Expect(after.SameCode(before)).To(BeFalse())
		Expect(after.Functions[0].Inputs[0].Type.Unit).
			To(HaveValue(HaveField("Name", "bar")))
	})

	It("Should compile an expression whose last line ends in a comment", func(
		ctx SpecContext,
	) {
		base := channel.Channel{
			Name:     "comment_base",
			DataType: telem.Int64T,
			Virtual:  true,
		}
		Create(ctx, db, channelSvc, &base)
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
		Create(ctx, db, channelSvc, &base)
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       "calc2",
			DataType:   telem.Int64T,
			Expression: "return base2 + 1",
			Operations: []calculation.Operation{{Variant: calculation.AvgOperation{
				Window: calculation.Window{Duration: new(5 * telem.Second)},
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

	It("Should compile an operation with no window duration that a channel resets",
		func(ctx SpecContext) {
			channels := []channel.Channel{
				{Name: UniqueChannelName(), DataType: telem.Int64T, Virtual: true},
				{Name: UniqueChannelName(), DataType: telem.BooleanT, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &channels)
			})).To(Succeed())
			base, reset := channels[0], channels[1]
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: "return " + base.Name,
				Operations: []calculation.Operation{{
					Variant: calculation.MaxOperation{
						Window: calculation.Window{Reset: new(reset.Key())},
					},
				}},
			}))
			mod := MustSucceed(compiler.Compile(ctx, db, compiler.Config{
				ChannelService: channelSvc,
				Channel:        calc,
				Calculation:    MustSucceed(creator.CalculationOf(ctx, calc.Key())),
			}))
			Expect(mod.Dependencies.Reads.Slice()).
				To(ContainElements(base.Key(), reset.Key()))
			Expect(mod.Nodes).To(ContainElement(HaveField(
				"Key",
				"on_reset_"+reset.Key().String(),
			)))
		},
	)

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
		Create(ctx, db, channelSvc, &base)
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
		Create(ctx, db, channelSvc, &base)
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Int64T,
			Expression: "return op_0 * 2",
			Operations: []calculation.Operation{{Variant: calculation.AvgOperation{
				Window: calculation.Window{Duration: new(5 * telem.Second)},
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
		})).Error().To(ContainSubstring("space before '{'"))
	})
})

var _ = Describe("Join", func() {
	create := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		Create(ctx, db, channelSvc, &ch)
		return ch
	}
	// timed creates a stored channel.
	timed := func(ctx SpecContext, name string) channel.Channel {
		GinkgoHelper()
		return create(ctx, channel.Channel{Name: name, DataType: telem.Float32T})
	}
	virtual := func(ctx SpecContext, name string) channel.Channel {
		GinkgoHelper()
		return create(ctx, channel.Channel{
			Name:     name,
			DataType: telem.Float32T,
			Virtual:  true,
		})
	}
	// compileCalc creates the calculation name of expression, applies change to its
	// stored record, and compiles it with the clocks of its reads, as a save does.
	compileCalc := func(
		ctx SpecContext,
		name, expression string,
		change ...func(*calculation.Calculation),
	) (compiler.Module, error) {
		GinkgoHelper()
		out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       name,
			Expression: expression,
		}))
		c := MustSucceed(creator.CalculationOf(ctx, out.Key()))
		for _, f := range change {
			f(&c)
		}
		return compiler.Compile(ctx, db, compiler.Config{
			ChannelService: channelSvc,
			Channel:        out,
			Calculation:    c,
			Clocks:         MustSucceed(creator.Calculation.Clocks(ctx, db, c.Reads)),
		})
	}
	// unclocked creates the calculation name that reads only a channel with no index.
	unclocked := func(ctx SpecContext, name string) channel.Channel {
		GinkgoHelper()
		virtual(ctx, name+"_v")
		return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       name,
			Expression: "return " + name + "_v * 2",
		}))
	}
	joinNode := func(mod compiler.Module) (ir.Node, bool) {
		return lo.Find(
			mod.Nodes,
			func(n ir.Node) bool { return n.Type == stljoin.Type },
		)
	}
	keys := func(chs []channel.Channel) []channel.Key {
		return lo.Map(
			chs,
			func(ch channel.Channel, _ int) channel.Key { return ch.Key() },
		)
	}

	It("Should pair the inputs in a join node in the order of the text", func(
		ctx SpecContext,
	) {
		a := timed(ctx, "join_order_a")
		b := timed(ctx, "join_order_b")
		mod := MustSucceed(
			compileCalc(ctx, "join_order", "return join_order_b + join_order_a"),
		)
		Expect(keys(mod.JoinInputs)).To(Equal([]channel.Key{b.Key(), a.Key()}))
		n := MustBeOK(joinNode(mod))
		Expect(inputValue(n, "primary")).To(BeEquivalentTo(arcjoin.Automatic))
		Expect(inputValue(n, "arrival_0")).To(BeEquivalentTo(0))
		Expect(inputValue(n, "arrival_1")).To(BeEquivalentTo(0))
	})

	It("Should time the join by the primary input", func(ctx SpecContext) {
		a := timed(ctx, "join_primary_a")
		timed(ctx, "join_primary_b")
		mod := MustSucceed(compileCalc(
			ctx,
			"join_primary",
			"return join_primary_b + join_primary_a",
			func(c *calculation.Calculation) { c.Primary = new(a.Key()) },
		))
		n := MustBeOK(joinNode(mod))
		Expect(inputValue(n, "primary")).To(BeEquivalentTo(1))
	})

	It("Should pair an input with no index by arrival", func(ctx SpecContext) {
		timed(ctx, "join_arrival_a")
		v := virtual(ctx, "join_arrival_v")
		mod := MustSucceed(compileCalc(
			ctx,
			"join_arrival",
			"return join_arrival_a + join_arrival_v",
		))
		Expect(keys(mod.JoinInputs)).To(ContainElement(v.Key()))
		n := MustBeOK(joinNode(mod))
		Expect(inputValue(n, "arrival_0")).To(BeEquivalentTo(0))
		Expect(inputValue(n, "arrival_1")).To(BeEquivalentTo(1))
	})

	It("Should pair a stored input with no index by its stamps", func(ctx SpecContext) {
		timed(ctx, "join_no_index_a")
		create(ctx, channel.Channel{Name: "join_no_index_s", DataType: telem.Float32T})
		mod := MustSucceed(compileCalc(
			ctx,
			"join_no_index",
			"return join_no_index_a + join_no_index_s",
		))
		n := MustBeOK(joinNode(mod))
		Expect(inputValue(n, "arrival_0")).To(BeEquivalentTo(0))
		Expect(inputValue(n, "arrival_1")).To(BeEquivalentTo(0))
	})

	It("Should pair a calculation of a stored input with no index by its stamps", func(
		ctx SpecContext,
	) {
		timed(ctx, "join_picked_a")
		create(ctx, channel.Channel{Name: "join_picked_s", DataType: telem.Float32T})
		scaled := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       "join_picked_scaled",
			Expression: "return join_picked_s * 2",
		}))
		mod := MustSucceed(compileCalc(
			ctx,
			"join_picked",
			"return join_picked_a + join_picked_scaled",
			func(c *calculation.Calculation) { c.Primary = new(scaled.Key()) },
		))
		n := MustBeOK(joinNode(mod))
		Expect(inputValue(n, "arrival_0")).To(BeEquivalentTo(0))
		Expect(inputValue(n, "arrival_1")).To(BeEquivalentTo(0))
		Expect(mod.Primary).To(Equal(scaled.Key()))
		Expect(mod.Clock).To(BeZero())
	})

	It("Should pair a calculation with no clock by arrival", func(ctx SpecContext) {
		timed(ctx, "join_unclocked_a")
		u := unclocked(ctx, "join_unclocked_u")
		mod := MustSucceed(compileCalc(
			ctx,
			"join_unclocked",
			"return join_unclocked_a + join_unclocked_u",
		))
		Expect(keys(mod.JoinInputs)).To(ContainElement(u.Key()))
		n := MustBeOK(joinNode(mod))
		Expect(inputValue(n, "arrival_0")).To(BeEquivalentTo(0))
		Expect(inputValue(n, "arrival_1")).To(BeEquivalentTo(1))
	})

	It("Should pair a calculation by the clock of its primary chain", func(
		ctx SpecContext,
	) {
		timed(ctx, "join_chain_a")
		timed(ctx, "join_chain_b")
		chained := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       "join_chain_c",
			Expression: "return join_chain_b * 2",
		}))
		mod := MustSucceed(compileCalc(
			ctx,
			"join_chain",
			"return join_chain_a + join_chain_c",
		))
		Expect(keys(mod.JoinInputs)).To(ContainElement(chained.Key()))
		n := MustBeOK(joinNode(mod))
		Expect(inputValue(n, "arrival_0")).To(BeEquivalentTo(0))
		Expect(inputValue(n, "arrival_1")).To(BeEquivalentTo(0))
	})

	DescribeTable("Should compile with no join node", func(
		ctx SpecContext,
		name string,
		makeInputs func(SpecContext, string) string,
	) {
		mod := MustSucceed(compileCalc(ctx, name, makeInputs(ctx, name)))
		Expect(mod.JoinInputs).To(BeEmpty())
		_, joined := joinNode(mod)
		Expect(joined).To(BeFalse())
	},
		Entry("one input", "join_one", func(ctx SpecContext, name string) string {
			timed(ctx, name+"_a")
			return "return " + name + "_a * 2"
		}),
		Entry("inputs with no index", "join_virtual", func(
			ctx SpecContext,
			name string,
		) string {
			virtual(ctx, name+"_a")
			virtual(ctx, name+"_b")
			return "return " + name + "_a + " + name + "_b"
		}),
		Entry("a calculation with no clock beside an input with no index",
			"join_no_clock", func(ctx SpecContext, name string) string {
				virtual(ctx, name+"_a")
				unclocked(ctx, name+"_u")
				return "return " + name + "_a + " + name + "_u"
			}),
	)

	DescribeTable("Should time the output by the input that times it", func(
		ctx SpecContext,
		name string,
		makeInputs func(SpecContext, string) (string, channel.Channel, channel.Key),
	) {
		expression, primary, clock := makeInputs(ctx, name)
		mod := MustSucceed(compileCalc(ctx, name, expression))
		Expect(mod.Primary).To(Equal(primary.Key()))
		Expect(mod.Clock).To(Equal(clock))
		if primary.Key() == 0 {
			Expect(mod.Dependencies.Groups).To(BeEmpty())
			return
		}
		Expect(mod.Dependencies.Groups).To(Equal([]stlchannels.Group{{
			Channels: []uint32{uint32(mod.Channel.Key())},
			Clock:    uint32(clock),
		}}))
	},
		Entry("a stored input that a v0.62 index times", "time_index", func(
			ctx SpecContext,
			name string,
		) (string, channel.Channel, channel.Key) {
			a := timed(ctx, name+"_a")
			return "return " + name + "_a * 2", a, 0
		}),
		Entry("a stored input with no index", "time_no_index", func(
			ctx SpecContext,
			name string,
		) (string, channel.Channel, channel.Key) {
			s := create(
				ctx,
				channel.Channel{Name: name + "_s", DataType: telem.Float32T},
			)
			return "return " + name + "_s * 2", s, 0
		}),
		Entry("inputs that pair by arrival", "time_arrival", func(
			ctx SpecContext,
			name string,
		) (string, channel.Channel, channel.Key) {
			virtual(ctx, name+"_a")
			virtual(ctx, name+"_b")
			return "return " + name + "_a + " + name + "_b", channel.Channel{}, 0
		}),
	)

	It("Should time the output by a named primary of joined inputs", func(
		ctx SpecContext,
	) {
		a := timed(ctx, "time_joined_a")
		create(ctx, channel.Channel{Name: "time_joined_s", DataType: telem.Float32T})
		mod := MustSucceed(compileCalc(
			ctx,
			"time_joined",
			"return time_joined_s + time_joined_a",
			func(c *calculation.Calculation) { c.Primary = new(a.Key()) },
		))
		Expect(mod.Primary).To(Equal(a.Key()))
		Expect(mod.Clock).To(BeZero())
		Expect(mod.Dependencies.Groups).To(Equal([]stlchannels.Group{{
			Channels: []uint32{uint32(mod.Channel.Key())},
		}}))
	})

	DescribeTable(
		"Should give a calculation that names none of its inputs as its primary "+
			"a clock of its own",
		func(
			ctx SpecContext,
			name string,
			primary func(SpecContext) *channel.Key,
		) {
			timed(ctx, name+"_a")
			timed(ctx, name+"_b")
			p := primary(ctx)
			mod := MustSucceed(compileCalc(
				ctx,
				name,
				"return "+name+"_a + "+name+"_b",
				func(c *calculation.Calculation) { c.Primary = p },
			))
			Expect(mod.Primary).To(BeZero())
			Expect(mod.Clock).To(Equal(compiler.OwnClock(mod.Channel.Key())))
			Expect(compiler.IsOwnClock(mod.Clock)).To(BeTrue())
			Expect(mod.JoinInputs).To(HaveLen(2))
			Expect(mod.Dependencies.Groups).To(Equal([]stlchannels.Group{{
				Channels: []uint32{uint32(mod.Channel.Key())},
				Clock:    uint32(mod.Clock),
			}}))
		},
		Entry("no primary", "join_none", func(SpecContext) *channel.Key { return nil }),
		Entry("a primary it does not read", "join_other", func(
			ctx SpecContext,
		) *channel.Key {
			return new(timed(ctx, "join_other_c").Key())
		}),
	)

	It("Should tell a clock of a calculation from the key of a channel", func(
		ctx SpecContext,
	) {
		Expect(compiler.IsOwnClock(0)).To(BeFalse())
		Expect(compiler.IsOwnClock(timed(ctx, "own_clock_a").Key())).To(BeFalse())
		Expect(compiler.IsOwnClock(compiler.PickedClock)).To(BeFalse())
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
		a := compiler.NewAnalyzer(resolver.ByReader(channelSvc, db), db)
		result := MustSucceed(a.AnalyzeExpression(
			ctx,
			out,
			c.Expression,
			compiler.HasDerivative(c.Operations),
			nil,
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
		Create(ctx, db, channelSvc, &base)
		out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Float64T,
			Expression: "return 1.0",
		}))
		Expect(check(ctx, out, calculation.Calculation{
			Expression: "return " + base.Name + " * 2.0",
			Operations: []calculation.Operation{{Variant: calculation.AvgOperation{
				Window: calculation.Window{Duration: new(5 * telem.Second)},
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
				Window: calculation.Window{Duration: new(5 * telem.Second)},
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
		Create(ctx, db, channelSvc, &target)
		out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Float64T,
			Expression: "return 1.0",
		}))
		c := calculation.Calculation{
			Expression: target.Name + " = 1.0\nreturn 2.0",
			Output:     out.Key(),
		}
		result := MustSucceed(
			compiler.NewAnalyzer(resolver.ByReader(channelSvc, db), db).
				AnalyzeExpression(ctx, out, c.Expression, false, nil),
		)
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
	window := calculation.Window{Duration: new(telem.Second)}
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

var _ = Describe("CompileIn", func() {
	// compile compiles expression over in and other, which name their units with uses,
	// and gives its result to a channel with no unit.
	var in, other, out channel.Channel
	BeforeEach(func(ctx SpecContext) {
		in, other = channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
			Units:    map[channel.UnitKey]string{0: "bar"},
		}, channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
		}
		Create(ctx, db, channelSvc, &in)
		Create(ctx, db, channelSvc, &other)
		out = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Float64T,
			Expression: "return 1.0",
		}))
	})
	compile := func(
		ctx SpecContext,
		expression string,
		uses ...channel.UnitUse,
	) (compiler.Module, error) {
		return compiler.CompileIn(ctx, db, compiler.Config{
			ChannelService: channelSvc,
			Channel:        out,
			Calculation: calculation.Calculation{
				Output:     out.Key(),
				Expression: expression,
				Units:      uses,
			},
		})
	}

	It("Should refuse an expression that does not compile", func(ctx SpecContext) {
		Expect(compile(ctx, "return "+in.Name+" + 5K")).Error().
			To(MatchError(ContainSubstring("incompatible dimensions")))
	})

	DescribeTable("Should tell whether a unit changes the code of",
		func(ctx SpecContext, format string, same bool) {
			expression := strings.NewReplacer("in", in.Name, "other", other.Name).
				Replace(format)
			before := MustSucceed(compile(ctx, expression, channel.UnitUse{
				Channel: in.Key(),
				Unit:    channel.UnitKey(telem.UnknownUnit),
			}))
			after := MustSucceed(compile(ctx, expression))
			Expect(before.SameCode(after)).To(Equal(same))
			Expect(after.SameCode(after)).To(BeTrue())
		},
		Entry("a product with a plain number", "return in * 2.0", true),
		Entry("a sum with a channel with no unit", "return in + other", true),
		Entry("a sum with a number with a unit", "return in + 50psi", false),
	)
})

var _ = Describe("Compile with a comment", func() {
	It("Should read the channels of an expression whose last line ends in a comment",
		func(ctx SpecContext) {
			base := channel.Channel{
				Name:     "compile_comment_base",
				DataType: telem.Int64T,
				Virtual:  true,
			}
			Create(ctx, db, channelSvc, &base)
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: "return compile_comment_base * 2 // doubled",
			}))
			mod := MustSucceed(compiler.Compile(ctx, db, compiler.Config{
				ChannelService: channelSvc,
				Channel:        calc,
				Calculation:    MustSucceed(creator.CalculationOf(ctx, calc.Key())),
			}))
			Expect(mod.Dependencies.Reads.Contains(base.Key())).To(BeTrue())
		},
	)
})
