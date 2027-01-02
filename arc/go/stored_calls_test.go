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
	"github.com/samber/lo"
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
	callZKey     = 14
	callUKey     = 15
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
		{
			Name: "z",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   callZKey,
		},
		{
			Name: "u",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.U8()),
			ID:   callUKey,
		},
	}
	callDigests = []channels.Digest{
		{Key: callClockKey, DataType: telem.TimestampT},
		{Key: callXKey, DataType: telem.Float64T},
		{Key: callYKey, DataType: telem.Float64T},
		{Key: callKKey, DataType: telem.BooleanT},
		{Key: callZKey, DataType: telem.Float64T},
		{Key: callUKey, DataType: telem.Uint8T},
	}
)

// written is what a program writes to one channel in one step.
type written struct {
	Key         uint32
	Data, Times []byte
}

// arrival is a batch of the channel with key that arrives in one step.
type arrival struct {
	key   uint32
	batch []float64
}

// runCalls runs prog on arrivals, or on two batches of x with none, and returns what it
// writes after each one.
func runCalls(
	ctx context.Context,
	prog arc.Program,
	arrivals ...arrival,
) [][]written {
	GinkgoHelper()
	h := newProgramHarness(ctx, prog, callDigests...)
	defer h.Close(ctx)
	// An output has times only under a clock.
	clocks := map[uint32]uint32{callYKey: 101, callKKey: 102, callUKey: 103}
	for key, clock := range clocks {
		h.channelState.SetClock(key, clock)
	}
	if len(arrivals) == 0 {
		arrivals = []arrival{
			{callXKey, []float64{1, 3, 5}},
			{callXKey, []float64{4, 2, 3, 9}},
		}
	}
	out := make([][]written, 0, len(arrivals))
	at := telem.TimeStamp(0)
	for _, a := range arrivals {
		stamps := make([]telem.TimeStamp, len(a.batch))
		for i := range stamps {
			at += telem.TimeStamp(telem.Second)
			stamps[i] = at
		}
		h.IngestIndexed(
			callClockKey, telem.NewSeries(stamps), a.key, telem.NewSeries(a.batch),
		)
		h.Tick(ctx, telem.Millisecond)
		h.channelState.ClearReads()
		fr, _ := h.Flush()
		var step []written
		for key, s := range fr.Entries() {
			if clock, ok := clocks[key]; ok {
				times := fr.Get(clock).Series
				Expect(times).To(HaveLen(1))
				step = append(
					step,
					written{Key: key, Data: s.Data, Times: times[0].Data},
				)
			}
		}
		out = append(out, step)
	}
	return out
}

// writtenTo returns what steps write to the channel with key, in each step.
func writtenTo(steps [][]written, key uint32) [][]written {
	return lo.Map(steps, func(step []written, _ int) []written {
		return lo.Filter(step, func(w written, _ int) bool { return w.Key == key })
	})
}

// upgraded returns the text that replaces stored.
func upgraded(ctx context.Context, stored string) string {
	GinkgoHelper()
	raw := text.ReplaceStoredCalls(
		ctx,
		MustSucceed(text.Parse(text.Text{Raw: stored})),
		NewStoredRoot(callChannels),
		false,
		parser.Config{},
	).Raw
	Expect(raw).ToNot(Equal(stored))
	return raw
}

// compileStored compiles text that a release before v0.63 stored.
func compileStored(ctx context.Context, stored string) arc.Program {
	GinkgoHelper()
	return MustSucceed(arc.CompileText(
		ctx, arc.Text{Raw: stored}, NewStoredRoot(callChannels),
	))
}

// compileNew compiles text that this release accepts.
func compileNew(ctx context.Context, raw string) arc.Program {
	GinkgoHelper()
	return MustSucceed(arc.CompileText(ctx, arc.Text{Raw: raw}, NewRoot(callChannels)))
}

var _ = Describe("Stored calls", func() {
	DescribeTable("Should write what the calls wrote, with the same times",
		func(ctx SpecContext, stored string) {
			want := runCalls(ctx, compileStored(ctx, stored))
			Expect(want).To(HaveEach(Not(BeEmpty())))
			Expect(runCalls(ctx, compileNew(ctx, upgraded(ctx, stored)))).
				To(Equal(want))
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

	DescribeTable("Should write what a write that feeds a node wrote, with one 1 for "+
		"each sample after it",
		func(ctx SpecContext, stored string) {
			var (
				old = runCalls(ctx, compileStored(ctx, stored))
				got = runCalls(ctx, compileNew(ctx, upgraded(ctx, stored)))
			)
			Expect(writtenTo(old, callYKey)).To(HaveEach(HaveLen(1)))
			Expect(writtenTo(got, callYKey)).To(Equal(writtenTo(old, callYKey)))
			ones := func(steps [][]written) [][]byte {
				return lo.Map(
					writtenTo(steps, callUKey),
					func(step []written, _ int) []byte { return step[0].Data },
				)
			}
			Expect(ones(old)).To(Equal([][]byte{{1}, {1}}))
			Expect(ones(got)).To(Equal([][]byte{{1, 1, 1}, {1, 1, 1, 1}}))
		},
		Entry("after a channel", "x -> write(channel=y) -> u"),
		Entry("after a function",
			"func half() {v f64} f64 {\n\treturn v / 2.0\n}\n"+
				"x -> half() -> write(channel=y) -> u"),
	)

	It("Should write the newest value of a read that another node starts", func(
		ctx SpecContext,
	) {
		var (
			stored   = "z -> on(channel=x) -> y"
			arrivals = []arrival{
				{callZKey, []float64{1}},
				{callXKey, []float64{5, 1, 4}},
				{callZKey, []float64{2}},
			}
			old = runCalls(ctx, compileStored(ctx, stored), arrivals...)
			got = runCalls(ctx, compileNew(ctx, upgraded(ctx, stored)), arrivals...)
		)
		Expect(old[:2]).To(HaveEach(BeEmpty()))
		at := func(seconds ...telem.TimeSpan) []byte {
			stamps := make([]telem.TimeStamp, len(seconds))
			for i, n := range seconds {
				stamps[i] = telem.TimeStamp(n * telem.Second)
			}
			return telem.NewSeries(stamps).Data
		}
		Expect(writtenTo(old, callYKey)[2]).To(HaveExactElements(SatisfyAll(
			HaveField("Data", telem.NewSeriesV(5.0, 1.0, 4.0).Data),
			HaveField("Times", at(2, 3, 4)),
		)))
		Expect(got[:2]).To(HaveEach(BeEmpty()))
		// The value gets the time of the cycle, not that of its sample.
		Expect(writtenTo(got, callYKey)[2]).To(HaveExactElements(SatisfyAll(
			HaveField("Data", telem.NewSeriesV(4.0).Data),
			HaveField("Times", Not(Equal(at(4)))),
		)))
	})
})
