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
	"fmt"
	"maps"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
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
	cmd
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
	channelSymbol("cmd", cmd, types.U8()),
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

var _ = Describe("Held", func() {
	DescribeTable("Should return the channels of a program that sets a level",
		func(ctx SpecContext, text string, want ...channel.Key) {
			f := facts()
			f.Channels = nil
			held := MustSucceed(
				retired.Held(ctx, program("import control\n\n"+text), f),
			)
			Expect(held.Slice()).To(ConsistOf(want))
		},
		Entry("a write and an entry of another channel",
			"authority (50 ai_0 200)\ntrig -> valve", ai0, valve),
		Entry("a write under a default", "authority 50\ntrig -> 'rig.ai 1'", ai1),
		Entry("a write by a call of write with no input names",
			"authority 50\ntrig -> write(ai_0)", ai0),
		Entry("a call for one channel",
			"cmd -> control.set_authority(value=5, channel=ai_0)", ai0),
		Entry("a call for every channel beside the write of a function",
			"func f() {\n    ai_0 = trig\n}\ntrig -> f()\n"+
				"cmd -> control.set_authority(value=5)", ai0),
		Entry("the time channel", "authority (daq_time 50)", daqTime),
		Entry("no level", "trig -> ai_0"),
		Entry("a text that does not parse", "authority (((\ntrig -> ai_0"),
	)

	It("Should return the channels of a graph that sets a level", func(
		ctx SpecContext,
	) {
		inputs := func(function string, key channel.Key) msgpack.EncodedJSON {
			return msgpack.EncodedJSON{"type": function, "channel": float64(key)}
		}
		p := retired.Program{Graph: &graph.Graph{
			Nodes: []graph.Node{{Key: "a"}, {Key: "b"}, {Key: "c"}},
			Inputs: map[string]msgpack.EncodedJSON{
				"a": inputs("write", ai0),
				"b": inputs("set_authority", ai1),
				"c": inputs("on", trig),
			},
		}}
		Expect(MustSucceed(retired.Held(ctx, p, facts())).Slice()).
			To(ConsistOf(ai0, ai1))
		p.Graph.Nodes = p.Graph.Nodes[:1]
		Expect(MustSucceed(retired.Held(ctx, p, facts()))).To(BeEmpty())
	})
})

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
		Entry("in a write of a function with an arrow",
			"func f() {\n    daq_time -> stamp_in\n    ai_0 -> guard\n}\n\ntrig -> f()",
			"import time\n\nfunc f() {\n    time.of(ai_0) -> stamp_in\n"+
				"    ai_0 -> guard\n}\n\ntrig -> f()", "ai_0"),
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

	// Both v0.62 engines stored a sample only for a writer that held the data channel
	// and its time channel, so the level of an Arc was the lower one of the two.
	DescribeTable(
		"Should give the authority of the time to its data and compile",
		func(ctx SpecContext, text, want string) {
			const (
				head = "import control\n\n"
				tail = "\ntrig -> ai_0"
			)
			f := facts()
			if !strings.Contains(text, "rig.daq time") {
				delete(f.Channels, spaced)
			}
			res := MustSucceed(retired.Convert(ctx, program(head+text+tail), f))
			Expect(res.Stops).To(BeEmpty())
			Expect(res.Extra).To(BeEmpty())
			Expect(res.Program.Sources[0].Text).To(Equal(head + want + tail))
			Expect(compile(ctx, head+want+tail)).To(Succeed())
		},
		Entry("an entry above the level of the data",
			"authority (\n    200\n    daq_time 210\n    ai_0 50\n)\n",
			"authority (\n    200\n    ai_0 50\n)\n"),
		Entry("an entry under the default level",
			"authority (200 daq_time 50)\n", "authority (200 ai_0 50)\n"),
		Entry("an entry on its own line under the default level",
			"authority (\n    200\n    daq_time 50\n)\ntrig -> 'rig.ai 1'",
			"authority (\n    200\n    ai_0 50\n    'rig.ai 1' 50\n)\n"+
				"trig -> 'rig.ai 1'"),
		Entry("an entry under the entry of the data",
			"authority (200 daq_time 50 ai_0 100)\n", "authority (200 ai_0 50)\n"),
		Entry("a call, for one data channel",
			"cmd -> control.set_authority(value=5, channel=daq_time)",
			"cmd -> control.set_authority(value=5, channel=ai_0)"),
		Entry("a call by position",
			"cmd -> control.set_authority(5, daq_time)",
			"cmd -> control.set_authority(5, ai_0)"),
		Entry("a call, for two data channels",
			"trig -> 'rig.ai 1'\nsequence {\n    stage {\n"+
				"        cmd -> control.set_authority(value=5, channel=daq_time)\n"+
				"    }\n}",
			"trig -> 'rig.ai 1'\nsequence {\n    stage {\n"+
				"        cmd -> control.set_authority(value=5, channel=ai_0)\n"+
				"        cmd -> control.set_authority(value=5, channel='rig.ai 1')\n"+
				"    }\n}"),
		Entry("a call above the level of the data",
			"authority (50 daq_time 20)\n"+
				"cmd -> control.set_authority(value=200, channel=daq_time)",
			"authority (50 ai_0 20)\n"+
				"cmd -> control.set_authority(value=50, channel=ai_0)"),
		Entry("a call down and a call back up",
			"authority 200\ncmd -> control.set_authority(value=50, channel=daq_time)\n"+
				"u8(guard) -> control.set_authority(value=250, channel=daq_time)",
			"authority 200\ncmd -> control.set_authority(value=50, channel=ai_0)\n"+
				"u8(guard) -> control.set_authority(value=200, channel=ai_0)"),
		Entry("a call beside the same call for the data",
			"cmd -> control.set_authority(value=5, channel=daq_time)\n"+
				"cmd -> control.set_authority(value=5, channel=ai_0)",
			"cmd -> control.set_authority(value=5, channel=ai_0)"),
		Entry("a call beside a higher one for the data",
			"cmd -> control.set_authority(value=100, channel=daq_time)\n"+
				"cmd -> control.set_authority(value=150, channel=ai_0)",
			"cmd -> control.set_authority(value=100, channel=ai_0)"),
		Entry("a call beside a lower one for the data",
			"cmd -> control.set_authority(value=150, channel=daq_time)\n"+
				"cmd -> control.set_authority(value=100, channel=ai_0)",
			"cmd -> control.set_authority(value=100, channel=ai_0)"),
		Entry("two pairs of calls whose levels cross",
			"cmd -> control.set_authority(value=100, channel=daq_time)\n"+
				"cmd -> control.set_authority(value=150, channel=ai_0)\n"+
				"u8(guard) -> control.set_authority(value=200, channel=daq_time)\n"+
				"u8(guard) -> control.set_authority(value=50, channel=ai_0)",
			"cmd -> control.set_authority(value=100, channel=ai_0)\n"+
				"u8(guard) -> control.set_authority(value=50, channel=ai_0)"),
		Entry("a call beside one for the first of two data channels",
			"trig -> 'rig.ai 1'\n"+
				"cmd -> control.set_authority(value=100, channel=daq_time)\n"+
				"cmd -> control.set_authority(value=150, channel=ai_0)",
			"trig -> 'rig.ai 1'\n"+
				"cmd -> control.set_authority(value=100, channel='rig.ai 1')\n"+
				"cmd -> control.set_authority(value=100, channel=ai_0)"),
		Entry("a call that never gives less than the data has",
			"authority (50 daq_time 100)\n"+
				"cmd -> control.set_authority(value=60, channel=daq_time)",
			"authority (50)"),
		Entry("a call for the data after a low level of the time",
			"authority (200 daq_time 50)\n"+
				"cmd -> control.set_authority(value=150, channel=ai_0)",
			"authority (200 ai_0 50)\n"+
				"cmd -> control.set_authority(value=150, channel=ai_0)"),
		Entry("a call for every channel",
			"authority (200 daq_time 50)\ncmd -> control.set_authority(value=150)",
			"authority (200 ai_0 50)\ncmd -> control.set_authority(value=150)"),
		Entry("a call in a stage, for one data channel",
			"stage hold() {\n    control.set_authority(value=5, channel=daq_time)\n}",
			"stage hold() {\n    control.set_authority(value=5, channel=ai_0)\n}"),
		Entry("a call in a stage, for two data channels",
			"trig -> 'rig.ai 1'\nstage hold() {\n"+
				"    control.set_authority(value=5, channel=daq_time)\n}",
			"trig -> 'rig.ai 1'\nstage hold() {\n"+
				"    control.set_authority(value=5, channel=ai_0)\n"+
				"    control.set_authority(value=5, channel='rig.ai 1')\n}"),
		Entry("a call in a sequence, for two data channels",
			"trig -> 'rig.ai 1'\nsequence hold() {\n"+
				"    control.set_authority(value=5, channel=daq_time)\n}",
			"trig -> 'rig.ai 1'\nsequence hold() {\n"+
				"    control.set_authority(value=5, channel=ai_0)\n"+
				"    control.set_authority(value=5, channel='rig.ai 1')\n}"),
		Entry("stages that raise and lower the time with its data",
			"authority 100\ntrig -> 'rig.ai 1'\nsequence {\n    stage {\n"+
				"        control.set_authority(value=220, channel=daq_time)\n"+
				"        control.set_authority(value=220, channel=ai_0)\n"+
				"        control.set_authority(value=220, channel='rig.ai 1')\n"+
				"        cmd => next\n    }\n    stage {\n"+
				"        control.set_authority(value=90, channel=daq_time)\n"+
				"        control.set_authority(value=90, channel=ai_0)\n"+
				"        control.set_authority(value=90, channel='rig.ai 1')\n"+
				"    }\n}",
			"authority 100\ntrig -> 'rig.ai 1'\nsequence {\n    stage {\n"+
				"        control.set_authority(value=220, channel=ai_0)\n"+
				"        control.set_authority(value=220, channel='rig.ai 1')\n"+
				"        cmd => next\n    }\n    stage {\n"+
				"        control.set_authority(value=90, channel=ai_0)\n"+
				"        control.set_authority(value=90, channel='rig.ai 1')\n"+
				"    }\n}"),
		Entry("a call in a stage beside a higher one for the data",
			"stage hold() {\n    control.set_authority(value=100, channel=daq_time)\n"+
				"    control.set_authority(value=150, channel=ai_0)\n}",
			"stage hold() {\n    control.set_authority(value=100, channel=ai_0)\n}"),
		Entry("a call in a stage that never gives less than the data has",
			"authority 50\nstage hold() {\n"+
				"    control.set_authority(value=60, channel=daq_time)\n}",
			"authority 50\nstage hold() {\n}"),
		Entry("a call that a comma ends and that never gives less than the data has",
			"authority 50\nstage hold() {\n"+
				"    control.set_authority(value=60, channel=daq_time),\n"+
				"    trig -> valve,\n}",
			"authority 50\nstage hold() {\n    trig -> valve,\n}"),
		Entry("an entry at the level of data that calls raise one at a time",
			"authority (100 daq_time 100)\ntrig -> 'rig.ai 1'\n"+
				"cmd -> control.set_authority(value=220, channel=ai_0)\n"+
				"u8(guard) -> control.set_authority(value=220, channel='rig.ai 1')",
			"authority (100)\ntrig -> 'rig.ai 1'\n"+
				"cmd -> control.set_authority(value=220, channel=ai_0)\n"+
				"u8(guard) -> control.set_authority(value=220, channel='rig.ai 1')"),
		Entry("a call in a step before a stage with one for the data",
			"sequence {\n"+
				"    control.set_authority(value=100, channel=daq_time)\n"+
				"    stage {\n"+
				"        control.set_authority(value=150, channel=ai_0)\n"+
				"    }\n"+
				"}",
			"sequence {\n"+
				"    stage {\n"+
				"        control.set_authority(value=100, channel=ai_0)\n"+
				"    }\n"+
				"}"),
		Entry("a call in the stage after a step with one for the data",
			"sequence {\n"+
				"    control.set_authority(value=150, channel=ai_0)\n"+
				"    stage {\n"+
				"        control.set_authority(value=100, channel=daq_time)\n"+
				"    }\n"+
				"}",
			"sequence {\n"+
				"    control.set_authority(value=100, channel=ai_0)\n"+
				"    stage {\n"+
				"    }\n"+
				"}"),
		Entry("a call two steps before a stage",
			"sequence {\n"+
				"    control.set_authority(value=100, channel=daq_time)\n"+
				"    control.set_authority(value=20, channel='rig.ai 1')\n"+
				"    stage {\n"+
				"        control.set_authority(value=150, channel=ai_0)\n"+
				"    }\n"+
				"}",
			"sequence {\n"+
				"    control.set_authority(value=20, channel='rig.ai 1')\n"+
				"    stage {\n"+
				"        control.set_authority(value=100, channel=ai_0)\n"+
				"    }\n"+
				"}"),
		Entry("a call in a step that waits before a stage",
			"sequence {\n"+
				"    u8(guard) -> control.set_authority(value=100, channel=daq_time)\n"+
				"    stage {\n"+
				"        control.set_authority(value=150, channel=ai_0)\n"+
				"    }\n"+
				"}",
			"sequence {\n"+
				"    u8(guard) -> control.set_authority(value=100, channel=ai_0)\n"+
				"    stage {\n"+
				"        control.set_authority(value=100, channel=ai_0)\n"+
				"    }\n"+
				"}"),
		Entry("a call before a stage that another stage starts at the same level",
			"sequence {\n"+
				"    control.set_authority(value=100, channel=daq_time)\n"+
				"    stage first {\n"+
				"        control.set_authority(value=100, channel=ai_0)\n"+
				"        cmd => next\n"+
				"    }\n"+
				"    stage second {\n"+
				"        u8(guard) => first\n"+
				"    }\n"+
				"}",
			"sequence {\n"+
				"    stage first {\n"+
				"        control.set_authority(value=100, channel=ai_0)\n"+
				"        cmd => next\n"+
				"    }\n"+
				"    stage second {\n"+
				"        u8(guard) => first\n"+
				"    }\n"+
				"}"),
		Entry("a call in a stage with one for the data in a stage inside it",
			"sequence {\n    stage {\n"+
				"        control.set_authority(value=100, channel=daq_time)\n"+
				"        sequence {\n            stage {\n"+
				"                control.set_authority(value=150, channel=ai_0)\n"+
				"            }\n        }\n    }\n}",
			"sequence {\n    stage {\n"+
				"        sequence {\n            stage {\n"+
				"                control.set_authority(value=100, channel=ai_0)\n"+
				"            }\n        }\n    }\n}"),
		Entry("calls that a channel and a number of it make",
			"cmd -> control.set_authority(value=50, channel=daq_time)\n"+
				"u8(cmd > 0) -> control.set_authority(value=200, channel=ai_0)",
			"u8(cmd > 0) -> control.set_authority(value=50, channel=ai_0)"),
		Entry("a pair at one level, with an expression that can fail for the data",
			"cmd -> control.set_authority(value=50, channel=daq_time)\n"+
				"u8(10 / cmd) -> control.set_authority(value=50, channel=ai_0)",
			"cmd -> control.set_authority(value=50, channel=ai_0)\n"+
				"u8(10 / cmd) -> control.set_authority(value=50, channel=ai_0)"),
		Entry("a pair on one channel, with an expression that can fail for the time",
			"cmd -> control.set_authority(value=200, channel=ai_0)\n"+
				"u8(10 % cmd) -> control.set_authority(value=50, channel=daq_time)",
			"cmd -> control.set_authority(value=200, channel=ai_0)\n"+
				"u8(10 % cmd) -> control.set_authority(value=50, channel=ai_0)"),
		Entry("a pair behind the same expression that can fail",
			"u8(10 / cmd) -> control.set_authority(value=50, channel=daq_time)\n"+
				"u8(10 / cmd) -> control.set_authority(value=200, channel=ai_0)",
			"u8(10 / cmd) -> control.set_authority(value=50, channel=ai_0)"),
		Entry("a pair on one channel, with a division by a number",
			"cmd -> control.set_authority(value=50, channel=daq_time)\n"+
				"u8(cmd / 10) -> control.set_authority(value=200, channel=ai_0)",
			"u8(cmd / 10) -> control.set_authority(value=50, channel=ai_0)"),
		Entry("a pair on one channel, with the expression first",
			"u8(cmd > 0) -> control.set_authority(value=200, channel=ai_0)\n"+
				"cmd -> control.set_authority(value=20, channel=ai_0)\n"+
				"cmd -> control.set_authority(value=100, channel=daq_time)",
			"u8(cmd > 0) -> control.set_authority(value=100, channel=ai_0)\n"+
				"cmd -> control.set_authority(value=20, channel=ai_0)"),
		Entry("the same call twice",
			"cmd -> control.set_authority(value=100, channel=daq_time)\n"+
				"cmd -> control.set_authority(value=100, channel=daq_time)",
			"cmd -> control.set_authority(value=100, channel=ai_0)"),
		Entry("two levels for the time at one moment",
			"cmd -> control.set_authority(value=100, channel=daq_time)\n"+
				"cmd -> control.set_authority(value=50, channel=daq_time)",
			"cmd -> control.set_authority(value=50, channel=ai_0)"),
		Entry("a pair of calls and one more for the data",
			"cmd -> control.set_authority(value=100, channel=daq_time)\n"+
				"cmd -> control.set_authority(value=150, channel=ai_0)\n"+
				"u8(guard) -> control.set_authority(value=20, channel=ai_0)",
			"cmd -> control.set_authority(value=100, channel=ai_0)\n"+
				"u8(guard) -> control.set_authority(value=20, channel=ai_0)"),
		Entry("a pair of calls and one more for the time",
			"cmd -> control.set_authority(value=100, channel=daq_time)\n"+
				"cmd -> control.set_authority(value=150, channel=ai_0)\n"+
				"u8(guard) -> control.set_authority(value=50, channel=daq_time)",
			"cmd -> control.set_authority(value=100, channel=ai_0)\n"+
				"u8(guard) -> control.set_authority(value=50, channel=ai_0)"),
		Entry("a call beside a higher one for every channel",
			"cmd -> control.set_authority(value=100)\n"+
				"cmd -> control.set_authority(value=50, channel=daq_time)",
			"cmd -> control.set_authority(value=100)\n"+
				"cmd -> control.set_authority(value=50, channel=ai_0)"),
		Entry("a call that lowers a data channel with an entry above the default level",
			"authority (100 ai_0 200)\n"+
				"cmd -> control.set_authority(value=50, channel=daq_time)",
			"authority (100 ai_0 100)\n"+
				"cmd -> control.set_authority(value=50, channel=ai_0)"),
		Entry("a call in a stage that a comma ends, for two data channels",
			"trig -> 'rig.ai 1'\n"+
				"stage hold() {\n"+
				"    control.set_authority(value=5, channel=daq_time),\n"+
				"    trig -> valve,\n"+
				"}",
			"trig -> 'rig.ai 1'\n"+
				"stage hold() {\n"+
				"    control.set_authority(value=5, channel=ai_0)\n"+
				"    control.set_authority(value=5, channel='rig.ai 1'),\n"+
				"    trig -> valve,\n"+
				"}"),
		Entry("steps of a sequence beside each other",
			"sequence hold() {\n"+
				"    control.set_authority(value=100, channel=daq_time)\n"+
				"    control.set_authority(value=150, channel=ai_0)\n"+
				"    trig -> valve\n"+
				"}",
			"sequence hold() {\n"+
				"    control.set_authority(value=100, channel=ai_0)\n"+
				"    trig -> valve\n"+
				"}"),
		Entry("a pair of calls in routing tables",
			"trig > 5.0 -> select() -> {\n"+
				"    true: 1 -> control.set_authority(value=100, channel=daq_time),\n"+
				"    false: 0.0 -> valve\n"+
				"}\n"+
				"trig > 5.0 -> select() -> {\n"+
				"    true: 1 -> control.set_authority(value=150, channel=ai_0),\n"+
				"    false: 0.0 -> valve\n"+
				"}",
			"trig > 5.0 -> select() -> {\n"+
				"    false: 0.0 -> valve\n"+
				"}\n"+
				"trig > 5.0 -> select() -> {\n"+
				"    true: 1 -> control.set_authority(value=100, channel=ai_0),\n"+
				"    false: 0.0 -> valve\n"+
				"}"),
		Entry("the calls of a routing table, for one data channel",
			"trig > 5.0 -> select() -> {\n"+
				"    true: 1 -> control.set_authority(value=100, channel=daq_time),\n"+
				"    false: 1 -> control.set_authority(value=50, channel=daq_time)\n"+
				"}",
			"trig > 5.0 -> select() -> {\n"+
				"    true: 1 -> control.set_authority(value=100, channel=ai_0),\n"+
				"    false: 1 -> control.set_authority(value=50, channel=ai_0)\n"+
				"}"),
		Entry(
			"the only entry of a routing table, which never gives less than the data has",
			"authority 50\n"+
				"trig > 5.0 -> select() -> {\n"+
				"    true: 1 -> control.set_authority(value=60, channel=daq_time)\n"+
				"}",
			"authority 50\n"+
				"trig > 5.0 -> select()",
		),
		Entry("a call and a flow of a stage that act together",
			"stage hold() {\n"+
				"    control.set_authority(value=100, channel=daq_time)\n"+
				"    1 -> control.set_authority(value=150, channel=ai_0)\n"+
				"}",
			"stage hold() {\n"+
				"    1 -> control.set_authority(value=100, channel=ai_0)\n"+
				"}"),
		Entry("steps of a sequence that wait for their own values",
			"sequence hold() {\n"+
				"    cmd -> control.set_authority(value=100, channel=daq_time)\n"+
				"    cmd -> control.set_authority(value=150, channel=ai_0)\n"+
				"}",
			"sequence hold() {\n"+
				"    cmd -> control.set_authority(value=100, channel=ai_0)\n"+
				"    cmd -> control.set_authority(value=150, channel=ai_0)\n"+
				"}"),
		Entry("a pair of calls at one level beside a call for another channel",
			"cmd -> control.set_authority(value=100, channel=daq_time)\n"+
				"cmd -> control.set_authority(value=100, channel=ai_0)\n"+
				"u8(guard) -> control.set_authority(value=150, channel=valve)",
			"cmd -> control.set_authority(value=100, channel=ai_0)\n"+
				"u8(guard) -> control.set_authority(value=150, channel=valve)"),
		Entry("a call for another channel in one cycle with one for the time",
			"cmd -> control.set_authority(value=50, channel=daq_time)\n"+
				"cmd -> control.set_authority(value=150, channel=valve)",
			"cmd -> control.set_authority(value=50, channel=ai_0)\n"+
				"cmd -> control.set_authority(value=150, channel=valve)"),
		Entry("a call for one of two data channels",
			"trig -> 'rig.ai 1'\n"+
				"cmd -> control.set_authority(value=5, channel=daq_time)\n"+
				"u8(trig) -> control.set_authority(value=255, channel=ai_0)",
			"trig -> 'rig.ai 1'\n"+
				"cmd -> control.set_authority(value=5, channel=ai_0)\n"+
				"cmd -> control.set_authority(value=5, channel='rig.ai 1')\n"+
				"u8(trig) -> control.set_authority(value=255, channel=ai_0)\n"+
				"u8(trig) -> control.set_authority(value=255, channel='rig.ai 1')"),
		Entry("an entry whose limit a call for other data ends",
			"authority (200 daq_time 50)\n"+
				"trig -> 'rig.ai 1'\n"+
				"cmd -> control.set_authority(value=150, channel=ai_0)",
			"authority (200 ai_0 50 'rig.ai 1' 50)\n"+
				"trig -> 'rig.ai 1'\n"+
				"cmd -> control.set_authority(value=150, channel=ai_0)\n"+
				"cmd -> control.set_authority(value=200, channel='rig.ai 1')"),
		Entry("a call whose limit a call for a channel with no index ends",
			"cmd -> control.set_authority(value=50, channel=daq_time)\n"+
				"u8(trig) -> control.set_authority(value=150, channel=valve)",
			"cmd -> control.set_authority(value=50, channel=ai_0)\n"+
				"u8(trig) -> control.set_authority(value=150, channel=valve)\n"+
				"u8(trig) -> control.set_authority(value=255, channel=ai_0)"),
		Entry("a call whose limit a call for another time channel ends",
			"cmd -> control.set_authority(value=50, channel=daq_time)\n"+
				"u8(trig) -> control.set_authority(value=150, channel=feed_time)",
			"cmd -> control.set_authority(value=50, channel=ai_0)\n"+
				"u8(trig) -> control.set_authority(value=150, channel=feed_time)\n"+
				"u8(trig) -> control.set_authority(value=255, channel=ai_0)"),
		Entry("an entry whose limit a call for data of another time channel ends",
			"authority (200 daq_time 50)\n"+
				"cmd -> control.set_authority(value=150, channel=feed_a)",
			"authority (200 ai_0 50)\n"+
				"cmd -> control.set_authority(value=150, channel=feed_a)\n"+
				"cmd -> control.set_authority(value=200, channel=ai_0)"),
		Entry("an entry of the data above the default of the time",
			"authority (50 ai_0 200)",
			"authority (50 ai_0 50)"),
		Entry(
			"an entry of the data above the default that a call for another channel frees",
			"authority (50 ai_0 200)\n"+
				"cmd -> control.set_authority(value=1, channel=valve)",
			"authority (50 ai_0 50)\n"+
				"cmd -> control.set_authority(value=1, channel=valve)\n"+
				"cmd -> control.set_authority(value=200, channel=ai_0)",
		),
		Entry("a call for every channel, then one for the data, on one trigger",
			"authority 50\n"+
				"cmd -> control.set_authority(value=100)\n"+
				"cmd -> control.set_authority(value=150, channel=ai_0)",
			"authority 50\n"+
				"cmd -> control.set_authority(value=100)\n"+
				"cmd -> control.set_authority(value=100, channel=ai_0)"),
		Entry("a call for the data, then one for every channel, on one trigger",
			"authority 50\n"+
				"cmd -> control.set_authority(value=150, channel=ai_0)\n"+
				"cmd -> control.set_authority(value=100)",
			"authority 50\n"+
				"cmd -> control.set_authority(value=150, channel=ai_0)\n"+
				"cmd -> control.set_authority(value=100)"),
		Entry("entries of two time channels and no call",
			"authority (20 daq_time 20 'rig.daq time' 20)",
			"authority (20)"),
		Entry("entries of two time channels alone",
			"authority (daq_time 255 'rig.daq time' 255)",
			"authority ()"),
		Entry("a call of a stage that acts before a flow above it",
			"stage hold() {\n"+
				"    1 -> control.set_authority(value=100, channel=ai_0)\n"+
				"    control.set_authority(value=50, channel=ai_0)\n"+
				"    control.set_authority(value=70, channel=daq_time)\n"+
				"}",
			"stage hold() {\n"+
				"    1 -> control.set_authority(value=70, channel=ai_0)\n"+
				"    control.set_authority(value=50, channel=ai_0)\n"+
				"}"),
		Entry("a step that waits and the call for the data after it",
			"sequence hold() {\n"+
				"    cmd -> control.set_authority(value=100, channel=daq_time)\n"+
				"    control.set_authority(value=150, channel=ai_0)\n"+
				"}",
			"sequence hold() {\n"+
				"    cmd -> control.set_authority(value=100, channel=ai_0)\n"+
				"    control.set_authority(value=100, channel=ai_0)\n"+
				"}"),
		Entry("a step that waits and a higher level for the time after it",
			"sequence hold() {\n"+
				"    cmd -> control.set_authority(value=50, channel=daq_time)\n"+
				"    control.set_authority(value=100, channel=daq_time)\n"+
				"}",
			"sequence hold() {\n"+
				"    cmd -> control.set_authority(value=100, channel=ai_0)\n"+
				"    control.set_authority(value=100, channel=ai_0)\n"+
				"}"),
		Entry("a decimal number that flows to a call of a stage",
			"stage hold() {\n"+
				"    control.set_authority(value=100, channel=daq_time)\n"+
				"    1.0 -> control.set_authority(value=150, channel=ai_0)\n"+
				"}",
			"stage hold() {\n"+
				"    1.0 -> control.set_authority(value=100, channel=ai_0)\n"+
				"}"),
		Entry("a step that waits, for two data channels",
			"trig -> 'rig.ai 1'\n"+
				"sequence hold() {\n"+
				"    cmd -> control.set_authority(value=100, channel=daq_time)\n"+
				"}",
			"trig -> 'rig.ai 1'\n"+
				"sequence hold() {\n"+
				"    cmd -> control.set_authority(value=100, channel=ai_0)\n"+
				"    control.set_authority(value=100, channel='rig.ai 1')\n"+
				"}"),
		Entry("a step that waits behind a function, for two data channels",
			"func f() {x u8} u8 {\n"+
				"    return x\n"+
				"}\n"+
				"trig -> 'rig.ai 1'\n"+
				"sequence hold() {\n"+
				"    cmd -> f() -> control.set_authority(value=100, channel=daq_time)\n"+
				"}",
			"func f() {x u8} u8 {\n"+
				"    return x\n"+
				"}\n"+
				"trig -> 'rig.ai 1'\n"+
				"sequence hold() {\n"+
				"    cmd -> f() -> control.set_authority(value=100, channel=ai_0)\n"+
				"    control.set_authority(value=100, channel='rig.ai 1')\n"+
				"}"),
		Entry("a step that waits and changes no level",
			"authority 50\n"+
				"sequence hold() {\n"+
				"    cmd -> control.set_authority(value=100, channel=daq_time)\n"+
				"    control.set_authority(value=20, channel=valve)\n"+
				"}",
			"authority 50\n"+
				"sequence hold() {\n"+
				"    cmd -> control.set_authority(value=50, channel=ai_0)\n"+
				"    control.set_authority(value=20, channel=valve)\n"+
				"}"),
		Entry("a call behind a function, for one data channel",
			"func f() {x u8} u8 {\n    return x\n}\n"+
				"cmd -> f() -> control.set_authority(value=5, channel=daq_time)",
			"func f() {x u8} u8 {\n    return x\n}\n"+
				"cmd -> f() -> control.set_authority(value=5, channel=ai_0)"),
	)

	DescribeTable("Should name the calls whose levels no text gives",
		func(ctx SpecContext, text string, line int, users ...string) {
			text = "import control\n\n" + text + "\ntrig -> ai_0"
			res := MustSucceed(retired.Convert(ctx, program(text), facts()))
			Expect(res.Program.Sources[0].Text).To(Equal(text))
			Expect(res.Stops).To(HaveLen(1))
			Expect(res.Stops[0].Line).To(Equal(line))
			Expect(res.Stops[0].Writes).To(BeEmpty())
			paths := lo.Map(res.Stops[0].Authority, func(u retired.User, _ int) string {
				return u.Path
			})
			Expect(paths).To(Equal(users))
			quoted := lo.Map(users, func(path string, _ int) string {
				return "`" + path + "`"
			})
			Expect(retired.Description(res)).To(Equal(fmt.Sprintf(
				"`daq_time` is gone. On line %d, set the authority of %s in its place.",
				line, strings.Join(quoted, " and "),
			)))
			Expect(compile(ctx, text)).To(MatchError(ContainSubstring("daq_time")))
		},
		Entry("a level that is not a number, under the level of the data",
			"authority 100\ncmd -> control.set_authority(value=cmd, channel=daq_time)",
			4, "ai_0"),
		Entry("levels that cross",
			"cmd -> control.set_authority(value=100, channel=daq_time)\n"+
				"u8(trig) -> control.set_authority(value=50, channel=ai_0)", 3, "ai_0"),
		Entry("a pair of calls whose limit a call for other data ends",
			"trig -> 'rig.ai 1'\n"+
				"cmd -> control.set_authority(value=100, channel=daq_time)\n"+
				"cmd -> control.set_authority(value=150, channel=ai_0)\n"+
				"u8(trig) -> control.set_authority(value=200, channel='rig.ai 1')",
			4, "ai_0", "rig.ai 1"),
		Entry("a level of its own before a call for another channel",
			"authority (200 daq_time 50)\n"+
				"cmd -> control.set_authority(value=100, channel=ai_0)\n"+
				"u8(trig) -> control.set_authority(value=1, channel=valve)",
			3, "ai_0"),
		Entry("a call in a stage before a step inside it that waits",
			"sequence {\n    stage {\n"+
				"        control.set_authority(value=100, channel=daq_time)\n"+
				"        sequence {\n"+
				"            u8(guard) -> control.set_authority(value=1, channel=valve)\n"+
				"            control.set_authority(value=50, channel=ai_0)\n"+
				"        }\n    }\n}",
			5, "ai_0"),
		Entry("a pair with a division that can fail",
			"cmd -> control.set_authority(value=50, channel=daq_time)\n"+
				"u8(10 / cmd) -> control.set_authority(value=200, channel=ai_0)",
			3, "ai_0"),
		Entry("a pair with a modulo that can fail",
			"cmd -> control.set_authority(value=50, channel=daq_time)\n"+
				"u8(10 % cmd) -> control.set_authority(value=200, channel=ai_0)",
			3, "ai_0"),
		Entry("a pair with a division by a negative number",
			"cmd -> control.set_authority(value=50, channel=daq_time)\n"+
				"u8(cmd / -1) -> control.set_authority(value=200, channel=ai_0)",
			3, "ai_0"),
		Entry("a pair with an index that can fail",
			"cmd -> control.set_authority(value=50, channel=daq_time)\n"+
				"[u8(1), 2][cmd] -> control.set_authority(value=200, channel=ai_0)",
			3, "ai_0"),
		Entry("a pair with a sum that can be of strings",
			"cmd -> control.set_authority(value=50, channel=daq_time)\n"+
				"u8(cmd + cmd) -> control.set_authority(value=200, channel=ai_0)",
			3, "ai_0"),
		Entry("two expressions of one channel that can fail apart",
			"u8(10 / cmd) -> control.set_authority(value=50, channel=daq_time)\n"+
				"u8(10 % cmd) -> control.set_authority(value=200, channel=ai_0)",
			3, "ai_0"),
		Entry("a call before a stage that another stage starts at another level",
			"sequence {\n    control.set_authority(value=100, channel=daq_time)\n"+
				"    stage first {\n"+
				"        control.set_authority(value=150, channel=ai_0)\n"+
				"        cmd => next\n    }\n"+
				"    stage second {\n        u8(guard) => first\n    }\n}",
			4, "ai_0"),
		Entry("a call for another channel behind a function",
			"authority (200 daq_time 50)\n"+
				"func f() {x u8} u8 {\n"+
				"    return x\n"+
				"}\n"+
				"cmd -> f() -> control.set_authority(value=1, channel=valve)",
			3, "ai_0"),
		Entry("a call behind a function, for two data channels",
			"func f() {x u8} u8 {\n    return x\n}\ntrig -> 'rig.ai 1'\n"+
				"cmd -> f() -> control.set_authority(value=5, channel=daq_time)",
			7, "ai_0", "rig.ai 1"),
	)

	DescribeTable(
		"Should tell the level of a program that does not name the time channel",
		func(ctx SpecContext, text, want string) {
			text = "import control\n\n" + text + "\ntrig -> ai_0"
			f := facts()
			delete(f.Channels, spaced)
			res := MustSucceed(retired.Convert(ctx, program(text), f))
			Expect(res.Program.Sources[0].Text).To(Equal(text))
			Expect(res.Stops).To(BeEmpty())
			Expect(res.Limits).To(HaveLen(1))
			Expect(retired.Description(res)).To(Equal(want))
			Expect(compile(ctx, text)).To(Succeed())
		},
		Entry("with an entry above the default and a call",
			"authority (50 ai_0 200)\n"+
				"cmd -> control.set_authority(value=100, channel=ai_0)\n"+
				"u8(trig) -> control.set_authority(value=20, channel=valve)",
			"The authority of `ai_0` on line 3 depended on its time channel, which is "+
				"gone. In v0.62, it was 50 until the first call of `set_authority`. Set "+
				"the authority that you want."),
		Entry("with an entry above the default and a call behind a function",
			"authority (50 ai_0 200)\nfunc f() {x u8} u8 {\n    return x\n}\n"+
				"cmd -> f() -> control.set_authority(value=1, channel=valve)",
			"The authority of `ai_0` on line 3 depended on its time channel, which is "+
				"gone. In v0.62, it was 50 until the first call of `set_authority`. Set "+
				"the authority that you want."),
		Entry("with a level that is not a number for every channel",
			"cmd -> control.set_authority(value=cmd)\n"+
				"cmd -> control.set_authority(value=100, channel=ai_0)",
			"The authority of `ai_0` on line 4 depended on its time channel, which is "+
				"gone. Set the authority that you want."),
	)

	It("Should replace the reads of a program with a level to check", func(
		ctx SpecContext,
	) {
		const (
			head = "import control\n"
			tail = "\nauthority (50 ai_0 200)\n" +
				"cmd -> control.set_authority(value=100, channel=ai_0)\n" +
				"u8(trig) -> control.set_authority(value=20, channel=valve)\n" +
				"trig -> ai_0\n"
		)
		f := facts()
		delete(f.Channels, spaced)
		res := MustSucceed(retired.Convert(
			ctx, program(head+tail+"daq_time -> stamp_in"), f,
		))
		Expect(res.Stops).To(BeEmpty())
		Expect(res.Reads).To(HaveLen(1))
		Expect(res.Limits).To(ConsistOf(retired.Limit{
			Line: 4, Column: 14, User: daq.Users[0], Level: 50,
		}))
		Expect(compile(ctx, res.Program.Sources[0].Text)).To(Succeed())
	})

	DescribeTable("Should warn of a call in a module that could raise a level",
		func(ctx SpecContext, text, converted, want string) {
			const imports = "import control\nimport rig.valves\n\n"
			f := facts()
			delete(f.Channels, spaced)
			res := MustSucceed(retired.Convert(ctx, program(imports+text), f))
			Expect(res.Program.Sources[0].Text).To(Equal(imports + converted))
			Expect(res.Stops).To(BeEmpty())
			Expect(retired.Description(res)).To(Equal(want))
		},
		Entry("with an entry for the data",
			"authority (50 ai_0 200)\ntrig -> ai_0\ntrig -> valves.open()",
			"authority (50 ai_0 50)\ntrig -> ai_0\ntrig -> valves.open()",
			"The authority of `ai_0` on line 4 depended on its time channel, which is "+
				"gone. In v0.62, it was 50 until the first call of `set_authority`. "+
				"That call can be in a module that this program imports. Set the "+
				"authority that you want."),
		Entry("with an entry for the time channel",
			"authority (daq_time 50)\ntrig -> ai_0\ntrig -> valves.open()",
			"authority (ai_0 50)\ntrig -> ai_0\ntrig -> valves.open()",
			"The authority of `ai_0` on line 4 depended on its time channel, which is "+
				"gone. In v0.62, it was 50 until the first call of `set_authority`. "+
				"That call can be in a module that this program imports. Set the "+
				"authority that you want."),
		Entry("but not with one level for all",
			"authority 50\ntrig -> ai_0\ntrig -> valves.open()",
			"authority 50\ntrig -> ai_0\ntrig -> valves.open()", ""),
		Entry("but not with no level",
			"trig -> ai_0\ntrig -> valves.open()",
			"trig -> ai_0\ntrig -> valves.open()", ""),
	)

	It("Should name the lines of levels that no text gives in their order", func(
		ctx SpecContext,
	) {
		const text = "import control\n\nauthority (100 daq_time 90)\n" +
			"cmd -> control.set_authority(value=cmd, channel=daq_time)\ntrig -> ai_0"
		res := MustSucceed(retired.Convert(ctx, program(text), facts()))
		Expect(res.Program.Sources[0].Text).To(Equal(text))
		Expect(retired.Description(res)).To(Equal(
			"`daq_time` is gone. On lines 3 and 4, set the authority of `ai_0` in its " +
				"place.",
		))
	})

	It("Should give the authority to the extra channel beside event marks", func(
		ctx SpecContext,
	) {
		const text = "import control\n\nauthority (200 daq_time 50)\nstamp_in -> daq_time\n" +
			"cmd -> control.set_authority(value=5, channel=daq_time)"
		res := MustSucceed(retired.Convert(ctx, program(text), facts()))
		Expect(res.Stops).To(BeEmpty())
		want := strings.ReplaceAll(text, "daq_time", "daq_time_extra")
		Expect(res.Program.Sources[0].Text).To(Equal(want))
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
		Entry(
			"in a function",
			"func f() {\n    daq_time = stamp_in\n}\n\ntrig -> f()\n\ntrig -> guard",
			"func f() {\n    daq_time_extra = stamp_in\n}\n\ntrig -> f()\n\ntrig -> guard",
			daqTime,
		),
		Entry("in a flow",
			"stamp_in -> daq_time\n\ntrig -> guard",
			"stamp_in -> daq_time_extra\n\ntrig -> guard", daqTime),
		Entry(
			"by the input of a function",
			"func f(c chan i64 ns) {\n    c = stamp_in\n}\n\ntrig -> f(c=daq_time)",
			"func f(c chan i64 ns) {\n    c = stamp_in\n}\n\ntrig -> f(c=daq_time_extra)",
			daqTime,
		),
		Entry("by a path in quotes",
			"stamp_in -> 'rig.daq time'", "stamp_in -> 'rig.daq extra'", spaced),
		Entry("by a call of write with no input names",
			"stamp_in -> write(daq_time)", "stamp_in -> write(daq_time_extra)",
			daqTime),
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
		Entry(
			"the time and the data in two functions",
			"func f() {\n    daq_time = stamp_in\n}\n\nfunc g() {\n    ai_0 = trig\n}\n\n"+
				"trig -> f()\ntrig -> g()",
			"`daq_time` is gone. Remove line 2, which writes it. Then `ai_0` gets the "+
				"time at which the Arc writes it.",
		),
		Entry(
			"marks in some cycles and data in others",
			"func f() {\n    if trig > 3.0 {\n        daq_time = stamp_in\n    }\n}\n\n"+
				"func g() {\n    if trig <= 3.0 {\n        ai_0 = trig\n    }\n}\n\n"+
				"trig -> f()\ntrig -> g()",
			"`daq_time` is gone. Remove line 3, which writes it. Then `ai_0` gets the "+
				"time at which the Arc writes it.",
		),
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
		Entry(
			"two lines that write the time",
			"func f() {\n    if trig > 3.0 {\n        daq_time = stamp_in\n    } else {\n"+
				"        daq_time = feed_time\n    }\n    ai_0 = trig\n}\n\ntrig -> f()",
			"`daq_time` is gone. Remove lines 3 and 5, which write it. Then `ai_0` gets "+
				"the time at which the Arc writes it.",
		),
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
			HaveField("Input", false),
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
		Expect(res.Stops).To(ConsistOf(HaveField("Line", 3)))
		Expect(res.Reads).To(ConsistOf(HaveField("Line", 5)))
		Expect(retired.Description(res)).
			To(HavePrefix("`daq_time` is gone. Remove line 3, which writes it."))
		Expect(compile(ctx, res.Program.Sources[0].Text)).
			To(MatchError(ContainSubstring("daq_time")))
	})

	It("Should name the lines of sites below a call that it splits", func(
		ctx SpecContext,
	) {
		const text = "import control\n\ntrig -> 'rig.ai 1'\nstage hold() {\n" +
			"    control.set_authority(value=5, channel=daq_time)\n}\n" +
			"stamp_in -> daq_time\ntrig -> ai_0\ndaq_time -> feed_time"
		res := MustSucceed(retired.Convert(ctx, program(text), facts()))
		Expect(res.Program.Sources[0].Text).To(Equal(
			"import time\nimport control\n\ntrig -> 'rig.ai 1'\nstage hold() {\n" +
				"    control.set_authority(value=5, channel=ai_0)\n" +
				"    control.set_authority(value=5, channel='rig.ai 1')\n}\n" +
				"stamp_in -> daq_time\ntrig -> ai_0\n" +
				"time.of('rig.ai 1') -> feed_time",
		))
		Expect(res.Stops).To(ConsistOf(HaveField("Line", 9)))
		Expect(res.Reads).To(ConsistOf(HaveField("Line", 11)))
		Expect(retired.Description(res)).
			To(HavePrefix("`daq_time` is gone. Remove line 9, which writes it."))
	})

	It("Should name the line of a site that stays below a line that it removes",
		func(ctx SpecContext) {
			const text = "import control\n\ntrig -> 'rig.ai 1'\nstage hold() {\n" +
				"    control.set_authority(value=5, channel='rig.daq time')\n}\n" +
				"'rig.daq time' -> feed_time\nfunc f(c chan i64 ns) {\n" +
				"    stamp_in = c\n}\ntrig -> f(c=daq_time)"
			f := facts()
			stays := daq
			stays.Stays, stays.Extra = true, "daq_time_2"
			f.Channels[daqTime] = stays
			res := MustSucceed(retired.Convert(ctx, program(text), f))
			Expect(res.Program.Sources[0].Text).To(Equal(
				"import time\nimport control\n\ntrig -> 'rig.ai 1'\nstage hold() {\n" +
					"    control.set_authority(value=5, channel='rig.ai 1')\n}\n" +
					"time.of('rig.ai 1') -> feed_time\nfunc f(c chan i64 ns) {\n" +
					"    stamp_in = c\n}\ntrig -> f(c=daq_time_2)",
			))
			Expect(res.Reads).To(ConsistOf(HaveField("Line", 8)))
			Expect(res.Stays).To(ConsistOf(HaveField("Line", 12)))
			Expect(retired.Description(res)).
				To(HaveSuffix("On line 12, it reads `daq_time_2`, the new name of " +
					"`daq_time`. That channel no longer gets the times of `ai_0` and " +
					"`rig.ai 1`, only those that a task or an Arc writes to it."))
		})

	It("Should name the entry of another text that a module can raise", func(
		ctx SpecContext,
	) {
		f := facts()
		delete(f.Channels, spaced)
		res := MustSucceed(retired.Convert(ctx, retired.Program{
			Sources: []channelv1.Source{
				{
					Text: "authority (50 ai_0 200)\ntrig -> ai_0",
					Form: channelv1.FormProgram,
				},
				{
					Text: "import rig.valves\n\ntrig -> valves.open()\n" +
						"daq_time -> stamp_in",
					Form: channelv1.FormProgram,
				},
			},
		}, f))
		Expect(res.Program.Sources[1].Text).To(HavePrefix("import time\n"))
		Expect(res.Limits).To(ConsistOf(retired.Limit{
			Source: 0, Line: 1, Column: 14,
			User: daq.Users[0], Level: 50, Imported: true,
		}))
	})

	It("Should name the moved entry of another text that a module can raise", func(
		ctx SpecContext,
	) {
		f := facts()
		delete(f.Channels, spaced)
		res := MustSucceed(retired.Convert(ctx, retired.Program{
			Sources: []channelv1.Source{
				{
					Text: "authority (50 ai_0 200)\ntrig -> ai_0\n" +
						"daq_time -> feed_time",
					Form: channelv1.FormProgram,
				},
				{
					Text: "import rig.valves\n\ntrig -> valves.open()\n" +
						"daq_time -> stamp_in",
					Form: channelv1.FormProgram,
				},
			},
		}, f))
		Expect(res.Program.Sources[0].Text).
			To(HavePrefix("import time\n\nauthority (50 ai_0 50)\n"))
		Expect(res.Limits).To(ConsistOf(retired.Limit{
			Source: 0, Line: 3, Column: 14,
			User: daq.Users[0], Level: 50, Imported: true,
		}))
	})

	It("Should name a function that takes the channel", func(ctx SpecContext) {
		res := MustSucceed(retired.Convert(ctx, program(
			"import valves\n\ntrig -> valves.open(c=daq_time)",
		), facts()))
		Expect(retired.Description(res)).To(Equal(
			"`daq_time` is gone. On line 3, give the function `rig.ai 1` in its place, " +
				"and change the function to read the time of that input with `time.of`.",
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
		Entry(
			"with a local name like the channel",
			"func f() {\n    daq_time := 5\n    guard = f64(daq_time)\n}\n\ntrig -> f()",
			true,
		),
		Entry("that does not parse", "daq_time -> -> {", false),
	)

	It("Should keep all levels when the new ones fit alone but not together", func(
		ctx SpecContext,
	) {
		// Two time channels of one data channel, which no cluster has.
		const text = "authority (200 daq_time 50 'rig.daq time' 60)\ntrig -> ai_0"
		res := MustSucceed(retired.Convert(ctx, program(text), facts()))
		Expect(res.Program.Sources[0].Text).To(Equal(text))
		Expect(retired.Description(res)).To(Equal(
			"`daq_time` is gone. On line 1, set the authority of `ai_0` in its place. " +
				"`rig.daq time` is gone. On line 1, set the authority of `ai_0` in its " +
				"place.",
		))
	})

	DescribeTable("Should give a function the data channel and read its time there",
		func(ctx SpecContext, text, want string) {
			res := MustSucceed(retired.Convert(ctx, program(text), facts()))
			Expect(res.Stops).To(BeEmpty())
			Expect(res.Program.Sources[0].Text).To(Equal("import time\n\n" + want))
			Expect(compile(ctx, res.Program.Sources[0].Text)).To(Succeed())
			Expect(retired.Description(res)).To(HavePrefix("It reads the time of `"))
		},
		Entry("on a trigger",
			"func f(c chan i64 ns) {\n    stamp_in = c\n}\n\ntrig -> f(c=daq_time)",
			"func f(c chan f64) {\n    stamp_in = time.of(c)\n}\n\n"+
				"trig -> f(c='rig.ai 1')"),
		Entry("on the sample itself, by position",
			"func f(c chan i64 ns) {\n    stamp_in = c\n}\n\nai_0 -> f(daq_time)",
			"func f(c chan f64) {\n    stamp_in = time.of(c)\n}\n\nai_0 -> f(ai_0)"),
		Entry("in two calls",
			"func f(c chan i64 ns) {\n    stamp_in = c\n}\n\n"+
				"trig -> f(c=daq_time)\nguard -> f(c=daq_time)",
			"func f(c chan f64) {\n    stamp_in = time.of(c)\n}\n\n"+
				"trig -> f(c='rig.ai 1')\nguard -> f(c='rig.ai 1')"),
		Entry("in two calls with two time channels",
			"func f(c chan i64 ns) {\n    stamp_in = c\n}\n\n"+
				"trig -> f(c=daq_time)\nguard -> f(c='rig.daq time')",
			"func f(c chan f64) {\n    stamp_in = time.of(c)\n}\n\n"+
				"trig -> f(c='rig.ai 1')\nguard -> f(c='rig.ai 1')"),
		Entry("that reads the input two times",
			"func f(c chan i64 ns, x i64 ns) {\n    if c > x {\n        stamp_in = c\n"+
				"    }\n}\n\ntrig -> f(c=daq_time, x=5ns)",
			"func f(c chan f64, x i64 ns) {\n    if time.of(c) > x {\n"+
				"        stamp_in = time.of(c)\n    }\n}\n\n"+
				"trig -> f(c='rig.ai 1', x=5ns)"),
		Entry("that does not read the input",
			"func f(c chan i64 ns) {\n    stamp_in = 5ns\n}\n\ntrig -> f(c=daq_time)",
			"func f(c chan f64) {\n    stamp_in = 5ns\n}\n\ntrig -> f(c='rig.ai 1')"),
		Entry("with another input of the same name in another function",
			"func f(c chan i64 ns) {\n    stamp_in = c\n}\n\n"+
				"func g(c chan i64 ns) {\n    feed_time = c\n}\n\n"+
				"trig -> f(c=daq_time)\ntrig -> g(c=stamp_in)",
			"func f(c chan f64) {\n    stamp_in = time.of(c)\n}\n\n"+
				"func g(c chan i64 ns) {\n    feed_time = c\n}\n\n"+
				"trig -> f(c='rig.ai 1')\ntrig -> g(c=stamp_in)"),
		Entry(
			"in a folder",
			"func f(c chan i64 ns) {\n    stamp_in = c\n}\n\ntrig -> f(c='rig.daq time')",
			"func f(c chan f64) {\n    stamp_in = time.of(c)\n}\n\n"+
				"trig -> f(c='rig.ai 1')",
		),
	)

	DescribeTable("Should convert a program that uses a channel that stays",
		func(ctx SpecContext, newPath, text, want, description string) {
			f := facts()
			stays := daq
			stays.Stays, stays.Extra = true, newPath
			f.Channels = map[channel.Key]retired.Channel{daqTime: stays}
			res := MustSucceed(retired.Convert(ctx, program(text), f))
			Expect(res.Program.Sources[0].Text).To(Equal(want))
			Expect(retired.Description(res)).To(Equal(description))
		},
		Entry("a read", "", "daq_time -> stamp_in", "daq_time -> stamp_in",
			"On line 1, it reads `daq_time`. That channel no longer gets the times of "+
				"`ai_0` and `rig.ai 1`, only those that a task or an Arc writes to it."),
		Entry(
			"a read under a new name",
			"daq_time_2",
			"daq_time -> stamp_in",
			"daq_time_2 -> stamp_in",
			"On line 1, it reads `daq_time_2`, the new name of `daq_time`. That channel "+
				"no longer gets the times of `ai_0` and `rig.ai 1`, only those that a "+
				"task or an Arc writes to it.",
		),
		Entry("a write with no data, and its level", "",
			"authority (200 daq_time 50)\nstamp_in -> daq_time",
			"authority (200 daq_time 50)\nstamp_in -> daq_time", ""),
		Entry("a write with no data under a new name", "daq_time_2",
			"authority (200 daq_time 50)\nstamp_in -> daq_time",
			"authority (200 daq_time_2 50)\nstamp_in -> daq_time_2",
			"It writes to `daq_time_2` in place of `daq_time`, which is gone."),
		Entry("a write beside its data", "",
			"stamp_in -> daq_time\ntrig -> ai_0", "stamp_in -> daq_time\ntrig -> ai_0",
			"`daq_time` is gone. Remove line 1, which writes it. Then `ai_0` has the "+
				"time of `trig`."),
		Entry("a write and a read in a folder, under a quoted name", "rig.daq time",
			"stamp_in -> daq_time\ndaq_time -> stamp_in",
			"stamp_in -> 'rig.daq time'\n'rig.daq time' -> stamp_in",
			"On line 2, it reads `rig.daq time`, the new name of `daq_time`. That "+
				"channel no longer gets the times of `ai_0` and `rig.ai 1`, only those "+
				"that a task or an Arc writes to it. It writes to `rig.daq time` in "+
				"place of `daq_time`, which is gone."),
		Entry("the calls of a level under a new name", "daq_time_2",
			"import control\nstamp_in -> daq_time\n"+
				"trig -> control.set_authority(value=20, channel=daq_time)",
			"import control\nstamp_in -> daq_time_2\n"+
				"trig -> control.set_authority(value=20, channel=daq_time_2)",
			"It writes to `daq_time_2` in place of `daq_time`, which is gone."),
		Entry("a level", "", "authority (200 daq_time 50)\ntrig -> ai_0",
			"authority (200 ai_0 50)\ntrig -> ai_0", ""),
		Entry("a function that takes it", "",
			"func f(c chan i64 ns) {\n    stamp_in = c\n}\n\ntrig -> f(c=daq_time)",
			"func f(c chan i64 ns) {\n    stamp_in = c\n}\n\ntrig -> f(c=daq_time)",
			"On line 5, it reads `daq_time`. That channel no longer gets the times of "+
				"`ai_0` and `rig.ai 1`, only those that a task or an Arc writes to it."),
		Entry(
			"a function that takes it under a new name",
			"daq_time_2",
			"func f(c chan i64 ns) {\n    stamp_in = c\n}\n\ntrig -> f(c=daq_time)",
			"func f(c chan i64 ns) {\n    stamp_in = c\n}\n\ntrig -> f(c=daq_time_2)",
			"On line 5, it reads `daq_time_2`, the new name of `daq_time`. That channel "+
				"no longer gets the times of `ai_0` and `rig.ai 1`, only those that a "+
				"task or an Arc writes to it.",
		),
	)

	It("Should stop only the call of a function that takes a channel that goes", func(
		ctx SpecContext,
	) {
		const text = "func f(c chan i64 ns) {\n    stamp_in = c\n}\n\n" +
			"trig -> f(c=%s)\nguard -> f(c='rig.daq time')"
		f := facts()
		stays := daq
		stays.Stays, stays.Extra = true, "daq_time_2"
		f.Channels[daqTime] = stays
		res := MustSucceed(retired.Convert(
			ctx, program(fmt.Sprintf(text, "daq_time")), f,
		))
		Expect(res.Program.Sources[0].Text).To(Equal(fmt.Sprintf(text, "daq_time_2")))
		Expect(res.Stays).To(ConsistOf(HaveField("Line", 5)))
		Expect(res.Stops).To(ConsistOf(HaveField("Line", 6)))
	})

	It("Should name no node of a graph that reads a channel that stays", func(
		ctx SpecContext,
	) {
		f := facts()
		stays := daq
		stays.Stays, stays.Extra = true, "daq_time_2"
		f.Channels = map[channel.Key]retired.Channel{daqTime: stays}
		res := MustSucceed(retired.Convert(ctx, retired.Program{Graph: &graph.Graph{
			Nodes: graph.Nodes{{Key: "a"}},
			Inputs: map[string]msgpack.EncodedJSON{
				"a": {"type": "on", "channel": float64(daqTime)},
			},
		}}, f))
		Expect(retired.Description(res)).To(Equal(
			"It reads `daq_time_2`, the new name of `daq_time`. That channel no longer " +
				"gets the times of `ai_0` and `rig.ai 1`, only those that a task or an " +
				"Arc writes to it.",
		))
	})

	DescribeTable("Should leave a time channel that a function takes",
		func(ctx SpecContext, text string, lines ...any) {
			res := MustSucceed(retired.Convert(ctx, program(text), facts()))
			Expect(res.Program.Sources[0].Text).To(Equal(text))
			Expect(res.Reads).To(BeEmpty())
			Expect(res.Stops).To(ConsistOf(lines...))
			Expect(res.Stops).To(HaveEach(HaveField("Input", true)))
		},
		Entry("when the function is in a module",
			"import valves\n\ntrig -> valves.open(c=daq_time)", HaveField("Line", 3)),
		Entry("when the function gives the input to another function",
			"func g(c chan i64 ns) i64 ns {\n    return c\n}\n\n"+
				"func f(c chan i64 ns) {\n    stamp_in = g(c)\n}\n\ntrig -> f(c=daq_time)",
			HaveField("Line", 9)),
		Entry("when an expression calls the function too",
			"func g(c chan i64 ns) i64 ns {\n    return c\n}\n\n"+
				"func f() {\n    stamp_in = g(feed_time)\n}\n\ntrig -> f()\n"+
				"trig -> g(c=daq_time) -> stamp_in",
			HaveField("Line", 10)),
		Entry("when another call gives the input a channel that does not go",
			"func f(c chan i64 ns) {\n    stamp_in = c\n}\n\n"+
				"trig -> f(c=daq_time)\nguard -> f(c=feed_time)",
			HaveField("Line", 5)),
	)

	It("Should leave the calls when the data channels have two data types", func(
		ctx SpecContext,
	) {
		const text = "func f(c chan i64 ns) {\n    stamp_in = c\n}\n\n" +
			"trig -> f(c=daq_time)\nguard -> f(c='rig.daq time')"
		f := facts()
		other := f.Channels[spaced]
		other.Users = []retired.User{{Key: cmd, Path: "cmd"}}
		f.Channels[spaced] = other
		res := MustSucceed(retired.Convert(ctx, program(text), f))
		Expect(res.Program.Sources[0].Text).To(Equal(text))
		Expect(res.Stops).To(HaveLen(2))
	})

	It("Should replace the other reads of a program that it leaves", func(
		ctx SpecContext,
	) {
		const text = "import valves\n\ntrig -> valves.open(c=daq_time)\n"
		res := MustSucceed(retired.Convert(
			ctx, program(text+"daq_time -> stamp_in"), facts(),
		))
		Expect(res.Program.Sources[0].Text).To(Equal(
			"import time\n" + text + "time.of('rig.ai 1') -> stamp_in",
		))
		Expect(res.Stops).To(HaveLen(1))
	})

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
			maps.Copy(out, inputs)
			return out
		}
		flow := func(from, to string) graph.Edge {
			return graph.Edge{
				Key:    from + to,
				Source: ir.Handle{Node: from, Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: to, Param: ir.DefaultInputParam},
			}
		}
		// trigger is an edge to a set_authority node.
		trigger := func(from, to string) graph.Edge {
			e := flow(from, to)
			e.Target.Param = ir.DefaultOutputParam
			return e
		}
		// copies is a graph that copies each channel of a pair to the other.
		copies := func(pairs ...[2]channel.Key) retired.Program {
			g := graph.Graph{Inputs: make(map[string]msgpack.EncodedJSON)}
			for i, p := range pairs {
				read, write := string(rune('a'+i))+"r", string(rune('a'+i))+"w"
				g.Nodes = append(g.Nodes, graph.Node{Key: read}, graph.Node{Key: write})
				g.Inputs[read] = node(
					"on",
					msgpack.EncodedJSON{"channel": float64(p[0])},
				)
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
				"It reads the time of `rig.ai 1` in place of `daq_time`, which is gone. " +
					"`daq_time` also had the times of other channels, such as `ai_0`. A " +
					"time at which `rig.ai 1` has no sample no longer counts.",
			))
		})

		It("Should name the node that writes the time beside its data", func(
			ctx SpecContext,
		) {
			before := copies(
				[2]channel.Key{stampIn, daqTime}, [2]channel.Key{feedA, ai0},
			)
			res := MustSucceed(retired.Convert(ctx, before, facts()))
			Expect(before.Graph.Inputs["aw"]).
				To(HaveKeyWithValue("channel", float64(daqTime)))
			before.Graph.Inputs["aw"] = node(
				"write",
				msgpack.EncodedJSON{"channel": float64(-1)},
			)
			Expect(res.Program).To(Equal(before))
			Expect(compileGraph(ctx, res.Program)).
				To(MatchError(ContainSubstring("node 'aw' parameter 'channel'")))
			Expect(retired.Description(res)).To(Equal(
				"`daq_time` is gone. Remove node `aw`, which writes it. Then `ai_0` " +
					"gets the time at which the Arc writes it. The Console can " +
					"no longer edit a graph, so make this change in a new Arc that " +
					"you write as text.",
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

		// withLevel is a program that writes ai_0 and sets the level of the time.
		withLevel := func(level float64) retired.Program {
			p := copies([2]channel.Key{trig, ai0}, [2]channel.Key{guard, ai1})
			p.Graph.Nodes = append(
				p.Graph.Nodes, graph.Node{Key: "cr"}, graph.Node{Key: "auth"},
			)
			p.Graph.Inputs["cr"] = node(
				"on",
				msgpack.EncodedJSON{"channel": float64(cmd)},
			)
			p.Graph.Inputs["auth"] = node("set_authority", msgpack.EncodedJSON{
				"value": level, "channel": float64(daqTime),
			})
			p.Graph.Edges = append(p.Graph.Edges, trigger("cr", "auth"))
			return p
		}
		level := func(value float64, key channel.Key) msgpack.EncodedJSON {
			return node("set_authority", msgpack.EncodedJSON{
				"value": value, "channel": float64(key),
			})
		}

		It("Should set the authority of each data channel with a node", func(
			ctx SpecContext,
		) {
			res := MustSucceed(retired.Convert(ctx, withLevel(5), facts()))
			Expect(res.Stops).To(BeEmpty())
			Expect(res.Program.Graph.Inputs["auth"]).To(Equal(level(5, ai0)))
			Expect(res.Program.Graph.Inputs["auth-9"]).To(Equal(level(5, ai1)))
			Expect(res.Program.Graph.Edges).To(ContainElements(
				trigger("cr", "auth"),
				graph.Edge{Key: "crauth-9", Edge: trigger("cr", "auth-9").Edge},
			))
			Expect(compileGraph(ctx, res.Program)).To(Succeed())
		})

		It("Should lower the node of the data that acts with a node of the time", func(
			ctx SpecContext,
		) {
			before := withLevel(100)
			before.Graph.Nodes = append(before.Graph.Nodes, graph.Node{Key: "own"})
			before.Graph.Inputs["own"] = level(150, ai0)
			before.Graph.Edges = append(before.Graph.Edges, trigger("cr", "own"))
			res := MustSucceed(retired.Convert(ctx, before, facts()))
			Expect(res.Stops).To(BeEmpty())
			Expect(res.Program.Graph.Inputs["own"]).To(Equal(level(100, ai0)))
			Expect(res.Program.Graph.Inputs["auth"]).To(Equal(level(100, ai1)))
			Expect(before.Graph.Inputs["own"]).To(Equal(level(150, ai0)))
			Expect(compileGraph(ctx, res.Program)).To(Succeed())
		})

		It(
			"Should put a node of each data channel beside one for another channel",
			func(
				ctx SpecContext,
			) {
				before := withLevel(100)
				before.Graph.Nodes = append(before.Graph.Nodes, graph.Node{Key: "own"})
				before.Graph.Inputs["own"] = level(1, valve)
				before.Graph.Nodes = append(
					before.Graph.Nodes, graph.Node{Key: "other"},
				)
				before.Graph.Inputs["other"] = maps.Clone(before.Graph.Inputs["cr"])
				before.Graph.Edges = append(before.Graph.Edges, trigger("other", "own"))
				res := MustSucceed(retired.Convert(ctx, before, facts()))
				Expect(res.Stops).To(BeEmpty())
				Expect(res.Program.Graph.Inputs["own"]).To(Equal(level(1, valve)))
				Expect(res.Program.Graph.Inputs[fmt.Sprintf("own-%d", ai0)]).
					To(Equal(level(255, ai0)))
				Expect(res.Program.Graph.Inputs[fmt.Sprintf("own-%d", ai1)]).
					To(Equal(level(255, ai1)))
				Expect(compileGraph(ctx, res.Program)).To(Succeed())
			},
		)

		It("Should name a node whose level crosses the one of the data", func(
			ctx SpecContext,
		) {
			before := withLevel(100)
			before.Graph.Nodes = append(before.Graph.Nodes, graph.Node{Key: "own"})
			before.Graph.Inputs["own"] = level(50, ai0)
			before.Graph.Edges = append(before.Graph.Edges, trigger("br", "own"))
			res := MustSucceed(retired.Convert(ctx, before, facts()))
			before.Graph.Inputs["auth"]["channel"] = float64(-1)
			Expect(res.Program).To(Equal(before))
			Expect(compileGraph(ctx, res.Program)).
				To(MatchError(ContainSubstring("node 'auth' parameter 'channel'")))
			Expect(retired.Description(res)).To(Equal(
				"`daq_time` is gone. On node `auth`, set the authority of `ai_0` and " +
					"`rig.ai 1` in its place. The Console can no longer edit a graph, " +
					"so make this change in a new Arc that you write as text.",
			))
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
					"gets the time at which the Arc writes it. The Console can " +
					"no longer edit a graph, so make this change in a new Arc that " +
					"you write as text.",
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

var _ = Describe("Read", func() {
	DescribeTable("Should tell of the times that a program no longer reads",
		func(source retired.User, apart bool, also string, users ...retired.User) {
			r := retired.Read{
				Channel: retired.Channel{Path: "daq_time", Users: users},
				Source:  source,
			}
			Expect(r.Apart()).To(Equal(apart))
			description := retired.Description(
				retired.Result{Parsed: true, Reads: []retired.Read{r}},
			)
			if also == "" {
				Expect(description).ToNot(ContainSubstring("also had"))
			} else {
				Expect(description).To(ContainSubstring("such as `%s`.", also))
			}
		},
		Entry("one user", retired.User{Key: 1, Path: "a", Last: 9}, false, "",
			retired.User{Key: 1, Path: "a", Last: 9}),
		Entry("the same last sample", retired.User{Key: 2, Path: "b", Last: 9}, false,
			"a", retired.User{Key: 1, Path: "a", Last: 9},
			retired.User{Key: 2, Path: "b", Last: 9}),
		Entry("another last sample", retired.User{Key: 1, Path: "a", Last: 9}, true,
			"c", retired.User{Key: 1, Path: "a", Last: 9},
			retired.User{Key: 2, Path: "b", Last: 9},
			retired.User{Key: 3, Path: "c", Last: 4}),
		Entry("no sample at all", retired.User{Key: 1, Path: "a"}, false, "b",
			retired.User{Key: 1, Path: "a"}, retired.User{Key: 2, Path: "b"}),
	)
})

var _ = Describe("Channel", func() {
	DescribeTable("Source",
		func(users []retired.User, reads []channel.Key, want channel.Key) {
			c := retired.Channel{Users: users}
			Expect(MustBeOK(c.Source(set.New(reads...))).Key).To(Equal(want))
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
		Expect(retired.Description(retired.Result{})).To(Equal(
			"The upgrade could not read this program. If it uses a time channel, " +
				"replace it with `time.of` and a data channel, such as `time.of(ai_0)`.",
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
