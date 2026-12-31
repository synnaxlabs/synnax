// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	callClockKey = 10
	callXKey     = 11
	callYKey     = 12
	callKKey     = 13
)

var (
	callChannels = StaticResolver{
		{
			Name: "x",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   callXKey,
		},
		{
			Name: "y",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   callYKey,
		},
		{
			Name: "k",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.Bool()),
			ID:   callKKey,
		},
	}
	callDigests = []channels.Digest{
		{Key: callClockKey, DataType: telem.TimestampT},
		{Key: callXKey, DataType: telem.Float64T},
		{Key: callYKey, DataType: telem.Float64T},
		{Key: callKKey, DataType: telem.BooleanT},
	}
)

// written is what a program writes to one channel in one step.
type written struct {
	Key         uint32
	Data, Times []byte
}

// runCalls runs prog on two batches of x, and returns what it writes after each one.
func runCalls(ctx context.Context, prog arc.Program) [][]written {
	GinkgoHelper()
	h := newProgramHarness(ctx, prog, callDigests...)
	defer h.Close(ctx)
	var out [][]written
	at := telem.TimeStamp(0)
	for _, batch := range [][]float64{{1, 3, 5}, {4, 2, 3, 9}} {
		stamps := make([]telem.TimeStamp, len(batch))
		for i := range stamps {
			at += telem.TimeStamp(telem.Second)
			stamps[i] = at
		}
		h.IngestIndexed(
			callClockKey, telem.NewSeries(stamps), callXKey, telem.NewSeries(batch),
		)
		h.Tick(ctx, telem.Millisecond)
		h.channelState.ClearReads()
		fr, _ := h.Flush()
		times := fr.Times()
		var step []written
		i := 0
		for key, s := range fr.Entries() {
			step = append(step, written{Key: key, Data: s.Data, Times: times[i].Data})
			i++
		}
		out = append(out, step)
	}
	return out
}

var _ = Describe("Stored calls", func() {
	DescribeTable("Should write what the calls wrote, with the same times",
		func(ctx SpecContext, stored string) {
			raw := text.ReplaceStoredCalls(
				ctx,
				MustSucceed(text.Parse(text.Text{Raw: stored})),
				NewStoredRoot(callChannels),
				false,
				parser.Config{},
			).Raw
			Expect(raw).ToNot(Equal(stored))
			want := runCalls(ctx, MustSucceed(arc.CompileText(
				ctx, arc.Text{Raw: stored}, NewStoredRoot(callChannels),
			)))
			Expect(want).To(HaveEach(Not(BeEmpty())))
			Expect(runCalls(ctx, MustSucceed(arc.CompileText(
				ctx, arc.Text{Raw: raw}, NewRoot(callChannels),
			)))).To(Equal(want))
		},
		Entry("on", "on(channel=x) -> y"),
		Entry("on with a channel by position", "on(x) -> y"),
		Entry("write", "x -> write(channel=y)"),
		Entry("write with a channel by position", "x -> write(y)"),
		Entry("gt", "x -> gt(b=3.0) -> k"),
		Entry("ge", "x -> ge(b=3.0) -> k"),
		Entry("lt", "x -> lt(b=3.0) -> k"),
		Entry("le", "x -> le(b=3.0) -> k"),
		Entry("eq", "x -> eq(b=3.0) -> k"),
		Entry("ne", "x -> ne(b=3.0) -> k"),
	)
})
