// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/codes"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	xdiagnostics "github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("CheckChannel", func() {
	check := func(ctx SpecContext, kind symbol.Kind, t types.Type) (
		bool,
		acontext.Context[parser.IExpressionContext],
	) {
		GinkgoHelper()
		aCtx := acontext.NewRoot(ctx, MustSucceed(parser.ParseExpression("frame")), nil)
		sym := &symbol.Symbol{Name: "frame", Kind: kind, Type: t}
		return atypes.CheckChannel(aCtx, sym), aCtx
	}

	It("Should report a channel that Arc has no type for", func(ctx SpecContext) {
		ok, aCtx := check(
			ctx,
			symbol.KindChannel,
			types.Chan(types.FromTelem(telem.BytesT)),
		)
		Expect(ok).To(BeFalse())
		Expect(*aCtx.Diagnostics).To(HaveLen(1))
		d := (*aCtx.Diagnostics)[0]
		Expect(d.Code).To(Equal(codes.UnsupportedChannel.Code))
		Expect(d.Message).To(Equal(
			"unsupported channel: Arc has no type for the data type of channel 'frame'",
		))
	})

	DescribeTable("Should name the channel that a variable holds",
		func(
			ctx SpecContext,
			sourceID int,
			code xdiagnostics.ErrorCode,
			message string,
		) {
			root := NewRoot(nil, symbol.Symbol{
				Name: "frame",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.FromTelem(telem.BytesT)),
				ID:   8,
			})
			aCtx := acontext.NewRoot(
				ctx,
				MustSucceed(parser.ParseExpression("x")),
				root,
			)
			sym := &symbol.Symbol{
				Name:     "x",
				Kind:     symbol.KindVariable,
				Type:     types.Chan(types.FromTelem(telem.BytesT)),
				SourceID: &sourceID,
			}
			Expect(atypes.CheckChannel(aCtx, sym)).To(BeFalse())
			Expect(*aCtx.Diagnostics).To(HaveLen(1))
			Expect((*aCtx.Diagnostics)[0].Code).To(Equal(code))
			Expect((*aCtx.Diagnostics)[0].Message).To(ContainSubstring(message))
		},
		Entry("a variable of a channel",
			8, codes.UnsupportedChannel.Code, "channel 'frame'"),
		Entry("a variable of a channel that does not exist",
			9, codes.ChannelUndefined.Code, "9 does not exist"),
	)

	DescribeTable("Should accept a symbol that is not such a channel",
		func(ctx SpecContext, kind symbol.Kind, t types.Type) {
			ok, aCtx := check(ctx, kind, t)
			Expect(ok).To(BeTrue())
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
		},
		Entry("a numeric channel", symbol.KindChannel, types.Chan(types.F32())),
		Entry("a value of no type", symbol.KindVariable, types.Type{}),
	)
})

var _ = Describe("CheckWritable", func() {
	check := func(ctx SpecContext, t types.Type, alias bool) (
		bool,
		acontext.Context[parser.IExpressionContext],
	) {
		GinkgoHelper()
		channel := symbol.Symbol{
			Name: "clock", Kind: symbol.KindChannel, Type: t, ID: 8,
		}
		aCtx := acontext.NewRoot(
			ctx,
			MustSucceed(parser.ParseExpression("x")),
			NewRoot(nil, channel),
		)
		sym := &channel
		if alias {
			sym = &symbol.Symbol{
				Name:     "x",
				Kind:     symbol.KindVariable,
				Type:     types.Chan(types.TimeStamp()),
				SourceID: new(channel.ID),
			}
		}
		return atypes.CheckWritable(aCtx, sym), aCtx
	}

	DescribeTable("Should refuse a channel that Arc can only read",
		func(ctx SpecContext, alias bool) {
			ok, aCtx := check(ctx, types.ReadChan(types.TimeStamp()), alias)
			Expect(ok).To(BeFalse())
			Expect(*aCtx.Diagnostics).To(HaveLen(1))
			d := (*aCtx.Diagnostics)[0]
			Expect(d.Code).To(Equal(codes.ReadOnlyWrite.Code))
			Expect(d.Message).To(ContainSubstring(
				"cannot write to channel 'clock': it is read-only",
			))
		},
		Entry("by its name", false),
		Entry("by a variable that holds it", true),
	)

	It("Should accept a variable that holds an input", func(ctx SpecContext) {
		_, aCtx := check(ctx, types.ReadChan(types.TimeStamp()), false)
		*aCtx.Diagnostics = nil
		sym := &symbol.Symbol{
			Name:     "x",
			Kind:     symbol.KindVariable,
			Type:     types.Chan(types.TimeStamp()),
			SourceID: new(0),
		}
		Expect(atypes.CheckWritable(aCtx, sym)).To(BeTrue())
		Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
	})

	It("Should accept any other channel", func(ctx SpecContext) {
		ok, aCtx := check(ctx, types.Chan(types.TimeStamp()), false)
		Expect(ok).To(BeTrue())
		Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
	})
})

var _ = Describe("KeyOnly", func() {
	t := types.Variable("T", nil)
	channel := types.Param{Name: "channel", Type: types.WriteChan(t)}
	DescribeTable("Should report whether a function uses a channel only by key",
		func(fn types.FunctionProperties, name string, keyOnly bool) {
			Expect(atypes.KeyOnly(types.Function(fn), name)).To(Equal(keyOnly))
		},
		Entry("a channel whose type no other parameter uses",
			types.FunctionProperties{Inputs: types.Params{
				{Name: "value", Type: types.U8()},
				channel,
			}},
			"channel",
			true,
		),
		Entry("a channel whose type an input uses",
			types.FunctionProperties{Inputs: types.Params{
				{Name: "input", Type: t},
				channel,
			}},
			"channel",
			false,
		),
		Entry("a channel whose type an output uses",
			types.FunctionProperties{
				Inputs:  types.Params{channel},
				Outputs: types.Params{{Name: "output", Type: t}},
			},
			"channel",
			false,
		),
		Entry("a channel whose type a series output uses",
			types.FunctionProperties{
				Inputs:  types.Params{channel},
				Outputs: types.Params{{Name: "output", Type: types.Series(t)}},
			},
			"channel",
			false,
		),
		Entry("a channel whose type a function input uses",
			types.FunctionProperties{Inputs: types.Params{
				channel,
				{
					Name: "f",
					Type: types.Function(types.FunctionProperties{
						Inputs: types.Params{{Name: "v", Type: t}},
					}),
				},
			}},
			"channel",
			false,
		),
		Entry("a channel whose type a function output uses",
			types.FunctionProperties{Inputs: types.Params{
				channel,
				{
					Name: "f",
					Type: types.Function(types.FunctionProperties{
						Outputs: types.Params{{Name: "v", Type: t}},
					}),
				},
			}},
			"channel",
			false,
		),
		Entry("a channel whose type a constraint uses",
			types.FunctionProperties{Inputs: types.Params{
				channel,
				{Name: "v", Type: types.Variable("U", &t)},
			}},
			"channel",
			false,
		),
		Entry("a channel of a concrete type",
			types.FunctionProperties{Inputs: types.Params{
				{Name: "v", Type: types.Chan(types.F32())},
			}},
			"v",
			false,
		),
		Entry("a name that no input has",
			types.FunctionProperties{Inputs: types.Params{channel}},
			"missing",
			false,
		),
		Entry("a parameter that is not a channel",
			types.FunctionProperties{Inputs: types.Params{{Name: "v", Type: t}}},
			"v",
			false,
		),
	)
})
