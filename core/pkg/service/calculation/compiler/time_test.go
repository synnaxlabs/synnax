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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/ir"
	stljoin "github.com/synnaxlabs/arc/stl/join"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("CallsTimeOf", func() {
	DescribeTable("Should report whether an expression calls time.of",
		func(expression string, want bool) {
			Expect(compiler.CallsTimeOf(expression)).To(Equal(want))
		},
		Entry("in its code", "return time.of(ai_0)", true),
		Entry("with spaces", "return time . of ( ai_0 )", true),
		Entry("in a placeholder", "return f\"at {time.of(ai_0)}\"", true),
		Entry("in a comment only", "// time.of(ai_0)\nreturn ai_0", false),
		Entry("in the text of a string only", "return \"time.of(ai_0)\"", false),
		Entry("of another module", "return uptime.of(ai_0)", false),
		Entry("with no call", "return ai_0", false),
	)
})

var _ = Describe("time.of", func() {
	create := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		channeltestutil.Create(ctx, db, channelSvc, &ch)
		return ch
	}
	// timed creates a stored channel.
	timed := func(ctx SpecContext, name string) channel.Channel {
		GinkgoHelper()
		return create(ctx, channel.Channel{Handle: name, DataType: telem.Float32T})
	}
	// compileCalc creates the calculation name of expression, applies change to it, and
	// compiles it.
	compileCalc := func(
		ctx SpecContext,
		name, expression string,
		change ...func(*calculation.Calculation),
	) (compiler.Module, error) {
		GinkgoHelper()
		out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     name,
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
		})
	}
	// compileInvalid compiles expression in place of that of a calculation that reads
	// read, since a calculation that fails to compile cannot be created.
	compileInvalid := func(
		ctx SpecContext,
		name string,
		read channel.Channel,
		expression string,
	) (compiler.Module, error) {
		GinkgoHelper()
		return compileCalc(
			ctx,
			name,
			"return "+read.Handle,
			func(c *calculation.Calculation) { c.Expression = expression },
		)
	}
	nodesOf := func(mod compiler.Module, typ string) []ir.Node {
		return lo.Filter(
			mod.Nodes,
			func(n ir.Node, _ int) bool { return n.Type == typ },
		)
	}
	body := func(mod compiler.Module) string {
		GinkgoHelper()
		fn := MustBeOK(mod.Functions.Find("calculation"))
		return fn.Body.Raw
	}

	It("Should feed the stamps of a channel to an input from a time.of node", func(
		ctx SpecContext,
	) {
		a := timed(ctx, "time_of_only_a")
		mod := MustSucceed(
			compileCalc(ctx, "time_of_only", "return time.of(time_of_only_a)"),
		)
		of := nodesOf(mod, "time.of")
		Expect(of).To(HaveLen(1))
		Expect(of[0].Key).To(Equal(fmt.Sprintf("time_of_%d", a.Key())))
		Expect(nodesOf(mod, "on")).To(BeEmpty())
		Expect(nodesOf(mod, stljoin.Type)).To(BeEmpty())
		Expect(body(mod)).ToNot(ContainSubstring("time.of"))
		Expect(mod.Dependencies.Reads.Contains(a.Key())).To(BeTrue())
	})

	It("Should rewrite a call in a placeholder of a format string", func(
		ctx SpecContext,
	) {
		a := timed(ctx, "time_of_fmt_a")
		mod := MustSucceed(compileCalc(
			ctx,
			"time_of_fmt",
			`return f"at {time.of(time_of_fmt_a)}"`,
		))
		Expect(nodesOf(mod, "time.of")).To(HaveLen(1))
		Expect(body(mod)).To(ContainSubstring(fmt.Sprintf("{time_of_%d}", a.Key())))
	})

	DescribeTable("Should compile a call that names its channel in quotes", func(
		ctx SpecContext,
		folder, name, expression string,
		on int,
		lowered string,
	) {
		ch := channel.Channel{Handle: "named_later", DataType: telem.Float32T}
		if folder != "" {
			g := MustSucceed(groups.CreateOrRetrieve(ctx, folder, resource.TypeChannel))
			ch.Group = &g.Key
		}
		ch = create(ctx, ch)
		// A create refuses a keyword, which a channel of an upgraded store can hold.
		ch.Handle = name
		Expect(gorp.WrapWriter[channel.Key, *channel.Channel](db).Set(ctx, &ch)).
			To(Succeed())
		mod := MustSucceed(compileCalc(ctx, name+"_stamps", expression))
		Expect(nodesOf(mod, "time.of")).To(HaveLen(1))
		Expect(nodesOf(mod, "on")).To(HaveLen(on))
		Expect(body(mod)).To(ContainSubstring(fmt.Sprintf(lowered, ch.Key())))
		Expect(mod.Dependencies.Reads.Contains(ch.Key())).To(BeTrue())
	},
		Entry("when a keyword is the name",
			"", "stage", "return time.of('stage')", 0, "return time_of_%d"),
		Entry("when the channel is in a folder",
			"Hot side", "hot_1", "return time.of('hot_side.hot_1')", 0,
			"return time_of_%d"),
		Entry("in a format string",
			"", "oil_in", `return f"at {time.of('oil_in')}"`, 0, "{time_of_%d}"),
		Entry("in a raw format string",
			"", "oil_raw", `return rf"at\d {time.of('oil_raw')}"`, 0, "{time_of_%d}"),
		Entry("beside a quoted read of the channel",
			"", "oil_out",
			"if 'oil_out' > 1.0 {\n\treturn time.of('oil_out')\n}\n"+
				"return time.of('oil_out')",
			1, "if 'oil_out' > 1.0 {\n\treturn time_of_%d"),
	)

	It("Should read a channel and its stamps with no join", func(ctx SpecContext) {
		a := timed(ctx, "time_of_both_a")
		mod := MustSucceed(compileCalc(
			ctx,
			"time_of_both",
			"t := time.of(time_of_both_a)\n"+
				"if time_of_both_a > 1.0 {\n"+
				"\tt = time.of(time_of_both_a)\n"+
				"}\n"+
				"return t",
		))
		of, on := nodesOf(mod, "time.of"), nodesOf(mod, "on")
		Expect(of).To(HaveLen(1))
		Expect(on).To(HaveLen(1))
		Expect(nodesOf(mod, stljoin.Type)).To(BeEmpty())
		Expect(mod.JoinInputs).To(BeEmpty())
		Expect(mod.Primary).To(Equal(a.Key()))
		Expect(mod.Clock).To(BeZero())
		// The C++ scheduler runs a source only from the first stratum.
		Expect(mod.Root.Strata).ToNot(BeEmpty())
		first := lo.FilterMap(
			mod.Root.Strata[0],
			func(m ir.Member, _ int) (string, bool) {
				if m.NodeKey == nil {
					return "", false
				}
				return *m.NodeKey, true
			},
		)
		Expect(first).To(ContainElements(of[0].Key, on[0].Key))
	})

	It("Should join the stamps of one channel with the samples of another", func(
		ctx SpecContext,
	) {
		a := timed(ctx, "time_of_join_a")
		b := timed(ctx, "time_of_join_b")
		mod := MustSucceed(compileCalc(
			ctx,
			"time_of_join",
			"if time_of_join_a > 1.0 {\n"+
				"\treturn time.of(time_of_join_b)\n"+
				"}\n"+
				"return time.of(time_of_join_a)",
			func(c *calculation.Calculation) { c.Primary = new(a.Key()) },
		))
		Expect(lo.Map(mod.JoinInputs, func(ch channel.Channel, _ int) channel.Key {
			return ch.Key()
		})).To(Equal([]channel.Key{a.Key(), b.Key(), a.Key()}))
		Expect(mod.JoinTimes).To(Equal(set.New(1, 2)))
		n := MustBeOK(lo.Find(mod.Nodes, func(n ir.Node) bool {
			return n.Type == stljoin.Type
		}))
		Expect(n.Inputs.ValueMap()["primary"]).To(BeEquivalentTo(0))
	})

	It("Should keep a channel that only time.of reads at its place in the text", func(
		ctx SpecContext,
	) {
		a := timed(ctx, "time_of_place_a")
		b := timed(ctx, "time_of_place_b")
		mod := MustSucceed(compileCalc(
			ctx,
			"time_of_place",
			"if time.of(time_of_place_a) < time.of(time_of_place_b) {\n"+
				"\treturn time_of_place_b\n"+
				"}\n"+
				"return time_of_place_b * 2.0",
		))
		Expect(lo.Map(mod.JoinInputs, func(ch channel.Channel, _ int) channel.Key {
			return ch.Key()
		})).To(Equal([]channel.Key{a.Key(), b.Key(), b.Key()}))
		Expect(mod.JoinTimes).To(Equal(set.New(0, 2)))
		Expect(mod.Clock).To(Equal(compiler.OwnClock(mod.Channel.Key())))
	})

	It("Should rewrite a call inside parentheses with a comment in its argument", func(
		ctx SpecContext,
	) {
		a := timed(ctx, "time_of_nest_a")
		mod := MustSucceed(compileCalc(
			ctx,
			"time_of_nest",
			"x := ((time.of(\n\ttime_of_nest_a // the stamps\n)))\nreturn x",
		))
		Expect(nodesOf(mod, "time.of")).To(HaveLen(1))
		Expect(body(mod)).ToNot(ContainSubstring("time.of"))
		Expect(body(mod)).To(ContainSubstring(fmt.Sprintf("((time_of_%d))", a.Key())))
	})

	It("Should fail on a local that is not a channel", func(
		ctx SpecContext,
	) {
		a := timed(ctx, "time_of_local_a")
		Expect(compileInvalid(
			ctx,
			"time_of_local",
			a,
			"x := 1.0\nreturn time.of(x)",
		)).Error().To(MatchError(ContainSubstring("must be a channel")))
	})

	DescribeTable("Should fail when a local takes the name of the input of a call",
		func(ctx SpecContext, name, arg string) {
			a := timed(ctx, name)
			Expect(compileInvalid(
				ctx,
				name+"_stamps",
				a,
				fmt.Sprintf("time_of_%d := 1.0\nreturn time.of(%s)", a.Key(), arg),
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					fmt.Sprintf("declares time_of_%d", a.Key()),
				)),
			))
		},
		Entry("with a bare argument", "time_of_clash_a", "time_of_clash_a"),
		Entry("with a quoted argument", "time_of_clash_b", "'time_of_clash_b'"),
	)

	It("Should fail when a channel read as a value takes the name of an input", func(
		ctx SpecContext,
	) {
		a := timed(ctx, "time_of_named_a")
		named := create(ctx, channel.Channel{
			Handle:   fmt.Sprintf("time_of_%d", a.Key()),
			DataType: telem.Float32T,
			Virtual:  true,
		})
		Expect(compileInvalid(
			ctx,
			"time_of_named",
			a,
			fmt.Sprintf("x := %s\nreturn time.of(time_of_named_a)", named.Handle),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("needs that name")),
		))
	})

	It("Should resolve no other member of the time module", func(ctx SpecContext) {
		a := timed(ctx, "time_of_now_a")
		Expect(
			compileInvalid(ctx, "time_of_now", a, "return time.now()"),
		).Error().
			To(MatchError(ContainSubstring("now")))
	})

	It("Should read a channel named time", func(ctx SpecContext) {
		ch := create(ctx, channel.Channel{
			Handle:   "time_stored",
			DataType: telem.Float32T,
			Virtual:  true,
		})
		// A store of v0.62 can hold the name, and a new channel cannot take it.
		ch.Handle = "time"
		Expect(gorp.WrapWriter[channel.Key, *channel.Channel](db).Set(ctx, &ch)).
			To(Succeed())
		mod := MustSucceed(compileCalc(ctx, "time_doubled", "return time * 2"))
		Expect(mod.Dependencies.Reads.Contains(ch.Key())).To(BeTrue())
	})
})
