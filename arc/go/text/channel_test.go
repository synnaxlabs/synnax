// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	xdiagnostics "github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Channel", func() {
	resolver := []symbol.Symbol{
		{
			Name: "frame",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.FromTelem(telem.BytesT)),
			ID:   951,
		},
		{
			Name: "frame_out",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.FromTelem(telem.BytesT)),
			ID:   952,
		},
		{
			Name: "level",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F32()),
			ID:   953,
		},
		{
			Name: "alarm",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F32()),
			ID:   954,
		},
		{
			Name: "trig",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.U8()),
			ID:   955,
		},
	}
	analyze := func(ctx SpecContext, source string) (ir.IR, *xdiagnostics.Diagnostics) {
		GinkgoHelper()
		return text.Analyze(
			ctx,
			MustSucceed(text.Parse(text.Text{Raw: source})),
			NewRoot(nil, resolver...),
		)
	}

	DescribeTable(
		"Should name a channel that Arc has no type for at its use",
		func(ctx SpecContext, source, name string, line, column int) {
			_, diagnostics := analyze(ctx, source)
			Expect(*diagnostics).To(HaveLen(1), diagnostics.String())
			d := (*diagnostics)[0]
			Expect(d.Code).To(Equal(codes.UnsupportedChannel.Code))
			Expect(d.Message).To(ContainSubstring("channel '" + name + "'"))
			Expect(d.Range.Start.Line).To(BeEquivalentTo(line-1), diagnostics.String())
			Expect(
				d.Range.Start.Character,
			).To(BeEquivalentTo(column), diagnostics.String())
		},
		Entry("a flow from the channel", "frame -> level", "frame", 1, 0),
		Entry("a flow from an expression", "1 + frame -> level", "frame", 1, 4),
		Entry("a flow through an alias", "f := frame\nf -> level", "frame", 2, 0),
		Entry("an alias in an expression", "f := frame\nf + 1 -> level", "frame", 2, 0),
		Entry("an alias in a function",
			"func h() f32 {\n    x := frame\n    return x\n}", "frame", 3, 11),
		Entry("an alias with a type in a function",
			"func h() {\n    x chan f32 := frame\n}", "frame", 2, 18),
		Entry("an alias of an alias in a function",
			"func h() {\n    x := frame\n    y := x\n}", "frame", 3, 9),
		Entry("a variable that reads the channel", "x := frame * 2", "frame", 1, 5),
		Entry(
			"a reassigned variable that reads the channel",
			"sequence main() {\n    r := level + 1\n    r = frame + 2\n}",
			"frame",
			3,
			8,
		),
		Entry("a flow in a stage", inStage("frame -> level"), "frame", 3, 8),
		Entry(
			"a read in a function",
			"func h() f32 {\n    return frame\n}",
			"frame",
			2,
			11,
		),
		Entry(
			"a channel argument",
			program(clampFunc, "level -> clamp(frame)"),
			"frame",
			8,
			15,
		),
		Entry("a function argument",
			program(addFunc, "level -> add(k=frame) -> alarm"), "frame", 4, 15),
		Entry("a flow to the channel", "level -> frame_out", "frame_out", 1, 9),
		Entry("a flow to an alias", "f := frame_out\nlevel -> f", "frame_out", 2, 9),
		Entry("a write to an alias in a function",
			"func h() {\n    x := frame_out\n    x = 1.0\n}", "frame_out", 3, 4),
		Entry(
			"a write in a function",
			"func h() {\n    frame_out = 1.0\n}",
			"frame_out",
			2,
			4,
		),
	)

	DescribeTable(
		"Should accept a channel that Arc has no type for where code uses its key",
		func(ctx SpecContext, source string) {
			inter, diagnostics := analyze(ctx, "import control\n"+source)
			Expect(diagnostics).To(HaveNoDiagnostics())
			Expect(inter.Nodes).To(ContainElement(SatisfyAll(
				HaveField("Type", "control.set_authority"),
				HaveField("Channels.Write", HaveKey(uint32(952))),
			)))
			Expect(inter.Nodes).ToNot(ContainElement(
				HaveField("Channels.Read", HaveKey(uint32(952))),
			))
		},
		Entry("a named argument",
			"trig -> control.set_authority(value=255, channel=frame_out)"),
		Entry("a positional argument", "trig -> control.set_authority(255, frame_out)"),
		Entry("an alias argument",
			"f := frame_out\ntrig -> control.set_authority(value=255, channel=f)"),
		Entry("an argument in a stage",
			inStage("control.set_authority(value=255, channel=frame_out)")),
	)

	It(
		"Should report only one error for each use of the channel",
		func(ctx SpecContext) {
			_, diagnostics := analyze(ctx, "frame + frame -> level")
			Expect(*diagnostics).To(HaveLen(2), diagnostics.String())
			Expect((*diagnostics)[0].Range.Start.Character).To(BeEquivalentTo(0))
			Expect((*diagnostics)[1].Range.Start.Character).To(BeEquivalentTo(8))
		},
	)
})
