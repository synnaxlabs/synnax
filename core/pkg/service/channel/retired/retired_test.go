// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retired_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	symtestutil "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/retired"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	trig channel.Key = iota + 1
	guard
	stampIn
	feedTime
	feedA
	valve
	daqTime
	ai0
	ai1
	spaced
	alone
	extra
)

func channelSymbol(name string, key channel.Key, t types.Type) symbol.Symbol {
	return symbol.Symbol{
		Name: name, Kind: symbol.KindChannel, Type: types.Chan(t), ID: int(key),
	}
}

// kept are the channels before and after the upgrade.
var kept = symtestutil.StaticResolver{
	channelSymbol("trig", trig, types.F64()),
	channelSymbol("guard", guard, types.F64()),
	channelSymbol("stamp_in", stampIn, types.TimeStamp()),
	channelSymbol("feed_time", feedTime, types.TimeStamp()),
	channelSymbol("feed_a", feedA, types.F64()),
	channelSymbol("valve", valve, types.F64()),
	channelSymbol("ai_0", ai0, types.F64()),
	channelSymbol("rig.ai 1", ai1, types.F64()),
}

var daq = retired.Channel{
	Key:  daqTime,
	Path: "daq_time",
	Users: []retired.User{
		{Key: ai0, Path: "ai_0", Last: 5}, {Key: ai1, Path: "rig.ai 1", Last: 9},
	},
	Extra: "daq_time_extra",
}

// facts are those of a cluster where daq_time and the path rig.daq time, one per spec,
// time ai_0 and rig.ai 1, and lone_time times nothing.
func facts() retired.Facts {
	inFolder := daq
	inFolder.Key, inFolder.Path, inFolder.Extra = spaced, "rig.daq time", "rig.daq extra"
	return retired.Facts{
		Channels: map[channel.Key]retired.Channel{
			daqTime: daq,
			spaced:  inFolder,
			alone:   {Key: alone, Path: "lone_time", Extra: "lone_time_extra"},
		},
		Names: append(symtestutil.StaticResolver{
			channelSymbol("daq_time", daqTime, types.TimeStamp()),
			channelSymbol("rig.daq time", spaced, types.TimeStamp()),
			channelSymbol("lone_time", alone, types.TimeStamp()),
		}, kept...),
		Ambient: stl.NewSymbols(),
	}
}

func program(text string) retired.Program {
	return retired.Program{Sources: []channelv1.Source{
		{Text: text, Form: channelv1.FormProgram},
	}}
}

// after is the root of the cluster after the upgrade, with the channel for marks.
func after() *symbol.Symbol {
	return symtestutil.NewRoot(append(symtestutil.StaticResolver{
		channelSymbol("daq_time_extra", extra, types.TimeStamp()),
		channelSymbol("rig.daq extra", extra, types.TimeStamp()),
	}, kept...))
}

func compile(ctx context.Context, text string) error {
	_, err := arc.CompileText(ctx, arc.Text{Raw: text}, after())
	return err
}

var _ = Describe("Convert", func() {
	DescribeTable("Should replace a read and compile",
		func(ctx SpecContext, text, want, source string) {
			res := MustSucceed(retired.Convert(ctx, program(text), facts()))
			Expect(res.Parsed).To(BeTrue())
			Expect(res.Stops).To(BeEmpty())
			Expect(res.Extra).To(BeEmpty())
			Expect(res.Program.Sources[0].Text).To(Equal(want))
			Expect(res.Reads).ToNot(BeEmpty())
			for _, r := range res.Reads {
				Expect(r.Source.Path).To(Equal(source))
			}
			Expect(compile(ctx, want)).To(Succeed())
		},
		Entry("in a flow, by the latest user",
			"daq_time -> stamp_in",
			"import time\n\ntime.of('rig.ai 1') -> stamp_in", "rig.ai 1"),
		Entry("in a flow, by the user that the program reads",
			"daq_time -> stamp_in\nai_0 -> guard",
			"import time\n\ntime.of(ai_0) -> stamp_in\nai_0 -> guard", "ai_0"),
		Entry("in a function",
			"func f() {\n    stamp_in = daq_time\n    guard = ai_0\n}\n\ntrig -> f()",
			"import time\n\nfunc f() {\n    stamp_in = time.of(ai_0)\n"+
				"    guard = ai_0\n}\n\ntrig -> f()", "ai_0"),
		Entry("by a path in quotes",
			"'rig.daq time' -> stamp_in",
			"import time\n\ntime.of('rig.ai 1') -> stamp_in", "rig.ai 1"),
		Entry("beside another import",
			"import math\n\ndaq_time -> stamp_in",
			"import time\nimport math\n\ntime.of('rig.ai 1') -> stamp_in", "rig.ai 1"),
		Entry("with the time module under another name",
			"import time as t\n\ndaq_time -> stamp_in",
			"import time as t\n\nt.of('rig.ai 1') -> stamp_in", "rig.ai 1"),
		Entry("in a format string",
			"func f() {\n    s := f\"{daq_time} {ai_0}\"\n}\n\ntrig -> f()",
			"import time\n\nfunc f() {\n    s := f\"{time.of(ai_0)} {ai_0}\"\n}\n\n"+
				"trig -> f()", "ai_0"),
		Entry("inside time.of",
			"import time\n\ntime.of(daq_time) -> stamp_in",
			"import time\n\ntime.of('rig.ai 1') -> stamp_in", "rig.ai 1"),
	)

	It("Should drop the authority entry of the channel", func(ctx SpecContext) {
		const text = "authority (\n    200\n    daq_time 100\n    ai_0 50\n)\n\ntrig -> ai_0"
		res := MustSucceed(retired.Convert(ctx, program(text), facts()))
		want := "authority (\n    200\n    ai_0 50\n)\n\ntrig -> ai_0"
		Expect(res.Program.Sources[0].Text).To(Equal(want))
		Expect(res.Reads).To(BeEmpty())
		Expect(res.Stops).To(BeEmpty())
		Expect(compile(ctx, want)).To(Succeed())
	})

	DescribeTable("Should send event marks to the extra channel and compile",
		func(ctx SpecContext, text, want string, key channel.Key) {
			res := MustSucceed(retired.Convert(ctx, program(text), facts()))
			Expect(res.Parsed).To(BeTrue())
			Expect(res.Stops).To(BeEmpty())
			Expect(res.Extra).To(ConsistOf(HaveField("Key", key)))
			Expect(res.Program.Sources[0].Text).To(Equal(want))
			Expect(compile(ctx, want)).To(Succeed())
		},
		Entry("in a function",
			"func f() {\n    daq_time = stamp_in\n}\n\ntrig -> f()\n\ntrig -> guard",
			"func f() {\n    daq_time_extra = stamp_in\n}\n\ntrig -> f()\n\ntrig -> guard",
			daqTime),
		Entry("in a flow",
			"stamp_in -> daq_time\n\ntrig -> guard",
			"stamp_in -> daq_time_extra\n\ntrig -> guard", daqTime),
		Entry("by the input of a function",
			"func f(c chan i64 ns) {\n    c = stamp_in\n}\n\ntrig -> f(c=daq_time)",
			"func f(c chan i64 ns) {\n    c = stamp_in\n}\n\ntrig -> f(c=daq_time_extra)",
			daqTime),
		Entry("by a path in quotes",
			"stamp_in -> 'rig.daq time'", "stamp_in -> 'rig.daq extra'", spaced),
		Entry("in a stage that commands a valve",
			"func f() {\n    daq_time = stamp_in\n}\n\nsequence {\n    stage {\n"+
				"        trig -> f()\n        trig -> valve\n    }\n}",
			"func f() {\n    daq_time_extra = stamp_in\n}\n\nsequence {\n    stage {\n"+
				"        trig -> f()\n        trig -> valve\n    }\n}", daqTime),
	)

	DescribeTable("Should leave a program that writes the time beside its data",
		func(ctx SpecContext, text, description string) {
			res := MustSucceed(retired.Convert(ctx, program(text), facts()))
			Expect(res.Parsed).To(BeTrue())
			Expect(res.Extra).To(BeEmpty())
			Expect(res.Program.Sources[0].Text).To(Equal(text))
			Expect(compile(ctx, text)).To(MatchError(ContainSubstring("daq_time")))
			Expect(retired.Description(res)).To(Equal(description))
		},
		Entry("one data channel in a function",
			"func f() {\n    daq_time = stamp_in\n    ai_0 = trig\n}\n\ntrig -> f()",
			"`daq_time` is gone. Remove line 2, which writes it. Then `ai_0` gets the "+
				"time at which the Arc writes it."),
		Entry("two data channels in a function",
			"func f() {\n    daq_time = stamp_in\n    ai_0 = trig\n"+
				"    'rig.ai 1' = trig * 10.0\n}\n\ntrig -> f()",
			"`daq_time` is gone. Remove line 2, which writes it. Then `ai_0` and "+
				"`rig.ai 1` get the time at which the Arc writes them."),
		Entry("the time and the data in two functions",
			"func f() {\n    daq_time = stamp_in\n}\n\nfunc g() {\n    ai_0 = trig\n}\n\n"+
				"trig -> f()\ntrig -> g()",
			"`daq_time` is gone. Remove line 2, which writes it. Then `ai_0` gets the "+
				"time at which the Arc writes it."),
		Entry("marks in some cycles and data in others",
			"func f() {\n    if trig > 3.0 {\n        daq_time = stamp_in\n    }\n}\n\n"+
				"func g() {\n    if trig <= 3.0 {\n        ai_0 = trig\n    }\n}\n\n"+
				"trig -> f()\ntrig -> g()",
			"`daq_time` is gone. Remove line 3, which writes it. Then `ai_0` gets the "+
				"time at which the Arc writes it."),
		Entry("a stage that commands a valve",
			"func f() {\n    daq_time = stamp_in\n    ai_0 = trig\n"+
				"    'rig.ai 1' = trig * 10.0\n}\n\nsequence {\n    stage {\n"+
				"        trig -> f()\n        trig -> valve\n    }\n}",
			"`daq_time` is gone. Remove line 2, which writes it. Then `ai_0` and "+
				"`rig.ai 1` get the time at which the Arc writes them."),
		Entry("a plain copy of a sensor and its time",
			"feed_time -> daq_time\nfeed_a -> ai_0",
			"`daq_time` is gone. Remove line 1, which writes it. Then `ai_0` has the "+
				"time of `feed_a`."),
		Entry("two lines that write the time",
			"func f() {\n    if trig > 3.0 {\n        daq_time = stamp_in\n    } else {\n"+
				"        daq_time = feed_time\n    }\n    ai_0 = trig\n}\n\ntrig -> f()",
			"`daq_time` is gone. Remove lines 3 and 5, which write it. Then `ai_0` gets "+
				"the time at which the Arc writes it."),
	)

	It("Should name each use when a function writes the channel by an input", func(
		ctx SpecContext,
	) {
		const text = "func f(c chan i64 ns) {\n    c = stamp_in\n    ai_0 = trig\n}\n\n" +
			"trig -> f(c=daq_time)"
		res := MustSucceed(retired.Convert(ctx, program(text), facts()))
		Expect(res.Program.Sources[0].Text).To(Equal(text))
		Expect(res.Extra).To(BeEmpty())
		Expect(res.Stops).To(ConsistOf(SatisfyAll(
			HaveField("Line", 6),
			HaveField("Writes", ConsistOf(HaveField("Path", "ai_0"))),
		)))
	})

	It("Should still replace the reads of a program that it leaves", func(
		ctx SpecContext,
	) {
		const text = "stamp_in -> daq_time\ntrig -> ai_0\ndaq_time -> feed_time"
		res := MustSucceed(retired.Convert(ctx, program(text), facts()))
		Expect(res.Program.Sources[0].Text).To(Equal(
			"import time\n\nstamp_in -> daq_time\ntrig -> ai_0\n" +
				"time.of('rig.ai 1') -> feed_time",
		))
		Expect(res.Stops).To(HaveLen(1))
		Expect(res.Reads).To(HaveLen(1))
	})

	It("Should name a use that no replacement fits", func(ctx SpecContext) {
		const text = "import control\n\n" +
			"trig -> control.set_authority(value=5, channel=daq_time)\ntrig -> ai_0"
		res := MustSucceed(retired.Convert(ctx, program(text), facts()))
		Expect(res.Program.Sources[0].Text).To(Equal(text))
		Expect(res.Extra).To(BeEmpty())
		Expect(retired.Description(res)).To(Equal(
			"`daq_time` is gone. Change line 3, for example to `time.of('rig.ai 1')`.",
		))
	})

	DescribeTable("Should leave a program unchanged",
		func(ctx SpecContext, text string, parsed bool) {
			res := MustSucceed(retired.Convert(ctx, program(text), facts()))
			Expect(res.Parsed).To(Equal(parsed))
			Expect(res.Program).To(Equal(program(text)))
			Expect(res.Reads).To(BeEmpty())
			Expect(res.Stops).To(BeEmpty())
			Expect(res.Extra).To(BeEmpty())
		},
		Entry("with no retired channel", "ai_0 -> guard", true),
		Entry("with a channel that timed nothing", "lone_time -> stamp_in", true),
		Entry("with a local name like the channel",
			"func f() {\n    daq_time := 5\n    guard = f64(daq_time)\n}\n\ntrig -> f()",
			true),
		Entry("that does not parse", "daq_time -> -> {", false),
	)

	It("Should replace a read in a calculation with no import", func(ctx SpecContext) {
		calc := retired.Program{Sources: []channelv1.Source{
			{Text: "return daq_time", Form: channelv1.FormCalculation},
		}}
		res := MustSucceed(retired.Convert(ctx, calc, facts()))
		Expect(res.Parsed).To(BeTrue())
		Expect(res.Stops).To(BeEmpty())
		Expect(res.Program.Sources[0].Text).To(Equal("return time.of('rig.ai 1')"))
	})

	Describe("a graph", func() {
		node := func(typ string, inputs msgpack.EncodedJSON) msgpack.EncodedJSON {
			out := msgpack.EncodedJSON{"type": typ}
			for k, v := range inputs {
				out[k] = v
			}
			return out
		}
		flow := func(from, to string) graph.Edge {
			return graph.Edge{Key: from + to, Edge: ir.Edge{
				Source: ir.Handle{Node: from, Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: to, Param: ir.DefaultInputParam},
			}}
		}
		// copies is a graph that copies each channel of a pair to the other.
		copies := func(pairs ...[2]channel.Key) retired.Program {
			g := graph.Graph{Inputs: make(map[string]msgpack.EncodedJSON)}
			for i, p := range pairs {
				read, write := string(rune('a'+i))+"r", string(rune('a'+i))+"w"
				g.Nodes = append(g.Nodes, graph.Node{Key: read}, graph.Node{Key: write})
				g.Inputs[read] = node("on", msgpack.EncodedJSON{"channel": float64(p[0])})
				g.Inputs[write] = node(
					"write", msgpack.EncodedJSON{"channel": float64(p[1])},
				)
				g.Edges = append(g.Edges, flow(read, write))
			}
			return retired.Program{Graph: &g}
		}
		compileGraph := func(ctx context.Context, p retired.Program) error {
			_, err := arc.CompileGraph(ctx, *p.Graph, after())
			return err
		}

		It("Should make a node that reads the channel a time.of node", func(
			ctx SpecContext,
		) {
			before := copies([2]channel.Key{daqTime, stampIn})
			res := MustSucceed(retired.Convert(ctx, before, facts()))
			Expect(res.Program.Graph.Inputs["ar"]).To(Equal(
				msgpack.EncodedJSON{"type": "time.of", "channel": float64(ai1)},
			))
			Expect(before).To(Equal(copies([2]channel.Key{daqTime, stampIn})))
			Expect(compileGraph(ctx, res.Program)).To(Succeed())
			Expect(retired.Description(res)).To(Equal(
				"It reads the time of `rig.ai 1` in place of `daq_time`, which is gone.",
			))
		})

		It("Should name the node that writes the time beside its data", func(
			ctx SpecContext,
		) {
			before := copies(
				[2]channel.Key{stampIn, daqTime}, [2]channel.Key{feedA, ai0},
			)
			res := MustSucceed(retired.Convert(ctx, before, facts()))
			Expect(res.Program).To(Equal(before))
			Expect(retired.Description(res)).To(Equal(
				"`daq_time` is gone. Remove node `aw`, which writes it. Then `ai_0` " +
					"gets the time at which the Arc writes it.",
			))
		})

		It("Should move a node that writes event marks with Retarget", func(
			ctx SpecContext,
		) {
			before := copies([2]channel.Key{stampIn, daqTime})
			res := MustSucceed(retired.Convert(ctx, before, facts()))
			Expect(res.Stops).To(BeEmpty())
			Expect(res.Extra).To(ConsistOf(HaveField("Key", daqTime)))
			moved := retired.Retarget(
				res.Program, facts(), map[channel.Key]channel.Key{daqTime: extra},
			)
			Expect(moved).To(Equal(copies([2]channel.Key{stampIn, extra})))
			Expect(compileGraph(ctx, moved)).To(Succeed())
		})

		It("Should drop a node that sets the authority of the channel", func(
			ctx SpecContext,
		) {
			before := copies([2]channel.Key{trig, guard})
			want := copies([2]channel.Key{trig, guard})
			before.Graph.Nodes = append(before.Graph.Nodes, graph.Node{Key: "auth"})
			before.Graph.Inputs["auth"] = node("set_authority", msgpack.EncodedJSON{
				"value": float64(5), "channel": float64(daqTime),
			})
			before.Graph.Edges = append(before.Graph.Edges, flow("ar", "auth"))
			res := MustSucceed(retired.Convert(ctx, before, facts()))
			Expect(res.Program).To(Equal(want))
		})

		It("Should replace a read in the body of a function", func(ctx SpecContext) {
			const body = "{\n    stamp_in = daq_time\n}"
			p := copies([2]channel.Key{ai0, guard})
			p.Graph.Functions = ir.Functions{{Key: "f", Body: ir.Body{Raw: body}}}
			p.Sources = []channelv1.Source{
				{Text: body, Form: channelv1.FormBody, Function: "f"},
			}
			res := MustSucceed(retired.Convert(ctx, p, facts()))
			Expect(res.Stops).To(BeEmpty())
			Expect(res.Program.Graph.Functions[0].Body.Raw).To(Equal(
				"{\n    stamp_in = time.of(ai_0)\n}",
			))
		})

		It("Should convert the body of a function with the nodes in view", func(
			ctx SpecContext,
		) {
			p := copies([2]channel.Key{trig, ai0})
			const body = "{\n    daq_time = stamp_in\n}"
			p.Graph.Functions = ir.Functions{{Key: "f", Body: ir.Body{Raw: body}}}
			p.Sources = []channelv1.Source{
				{Text: body, Form: channelv1.FormBody, Function: "f"},
			}
			res := MustSucceed(retired.Convert(ctx, p, facts()))
			Expect(res.Parsed).To(BeTrue())
			Expect(retired.Description(res)).To(Equal(
				"`daq_time` is gone. Remove line 2 of `f`, which writes it. Then `ai_0` " +
					"gets the time at which the Arc writes it.",
			))
			p = copies([2]channel.Key{trig, guard})
			p.Graph.Functions = ir.Functions{{Key: "f", Body: ir.Body{Raw: body}}}
			p.Sources = []channelv1.Source{
				{Text: body, Form: channelv1.FormBody, Function: "f"},
			}
			res = MustSucceed(retired.Convert(ctx, p, facts()))
			const want = "{\n    daq_time_extra = stamp_in\n}"
			Expect(res.Program.Sources[0].Text).To(Equal(want))
			Expect(res.Program.Graph.Functions[0].Body.Raw).To(Equal(want))
		})
	})
})

var _ = Describe("Channel", func() {
	DescribeTable("Source",
		func(users []retired.User, reads []channel.Key, want channel.Key) {
			c := retired.Channel{Users: users}
			Expect(MustBeOk(c.Source(set.New(reads...))).Key).To(Equal(want))
		},
		Entry("the lowest key that the program reads",
			[]retired.User{{Key: 3}, {Key: 2}, {Key: 1, Last: 9}},
			[]channel.Key{3, 2}, channel.Key(2)),
		Entry("else the latest sample",
			[]retired.User{{Key: 1, Last: 4}, {Key: 2, Last: 9}},
			nil, channel.Key(2)),
		Entry("else the lowest key",
			[]retired.User{{Key: 2}, {Key: 1}}, nil, channel.Key(1)),
	)
	It("Should have no source with no user", func() {
		_, ok := retired.Channel{}.Source(nil)
		Expect(ok).To(BeFalse())
	})
})

var _ = Describe("Description", func() {
	It("Should tell that a program does not parse", func() {
		Expect(retired.Description(retired.Result{})).To(HavePrefix(
			"The upgrade could not read this program",
		))
	})
	It("Should be empty for a program with no change", func() {
		Expect(retired.Description(retired.Result{Parsed: true})).To(BeEmpty())
	})
	It("Should name the channel of event marks", func() {
		Expect(retired.Description(retired.Result{
			Parsed: true, Extra: []retired.Channel{daq},
		})).To(Equal(
			"It writes to `daq_time_extra` in place of `daq_time`, which is gone.",
		))
	})
})
