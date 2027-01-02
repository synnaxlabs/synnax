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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("time.of", func() {
	// trig (100) and virtual (400) have no clock, pressure (200) is on clock 201, and
	// stamp_out (300) takes stamps.
	syms := channelSymbols(map[string]channelDef{
		"trig":           {types.U8(), 100},
		"pressure":       {types.F32(), 200},
		"pressure_index": {types.TimeStamp(), 201},
		"stamp_out":      {types.TimeStamp(), 300},
		"virtual":        {types.F32(), 400},
	})
	digests := []channels.Digest{
		{Key: 100, DataType: telem.Uint8T, Virtual: true},
		{Key: 200, DataType: telem.Float32T},
		{Key: 201, DataType: telem.TimestampT},
		{Key: 300, DataType: telem.TimestampT, Virtual: true},
		{Key: 400, DataType: telem.Float32T, Virtual: true},
	}
	compile := func(ctx SpecContext, source string) (arc.Program, error) {
		root := symbol.NewRoot(nil, stl.NewSymbols())
		for i := range syms {
			root.Parent.AddChild(&syms[i])
		}
		return arc.CompileText(ctx, arc.Text{Raw: source}, root)
	}

	It("Should fail on a local that is not a channel", func(
		ctx SpecContext,
	) {
		Expect(compile(ctx, `
		import time
		func stamp() {t u8} i64 ns {
			x := 1.0
			return time.of(x)
		}
		trig -> stamp() -> stamp_out`)).Error().To(MatchError(SatisfyAll(
			ContainSubstring("argument for parameter 'channel'"),
			ContainSubstring("must be a channel"),
		)))
	})

	It("Should record the read of the channel of a call", func(ctx SpecContext) {
		prog := MustSucceed(compile(ctx, `
		import time
		func stamp() {t u8} i64 ns {
			return time.of(pressure)
		}
		trig -> stamp() -> stamp_out`))
		fn := MustBeOK(prog.Functions.Find("stamp"))
		Expect(fn.Channels.Read).To(HaveKey(uint32(200)))
	})

	It("Should read a sample and its stamp in one call, inside an if", func(
		ctx SpecContext,
	) {
		h := newRuntimeHarness(ctx, `
		import time
		func stamp() {t u8} i64 ns {
			ts := time.of(trig)
			if pressure > 2.0 {
				ts = time.of(pressure)
			}
			return ts
		}
		trig -> stamp() -> stamp_out`, syms, digests...)
		defer h.Close(ctx)
		h.IngestIndexed(
			201,
			telem.NewSeriesSecondsTSV(5, 6, 7),
			200,
			telem.NewSeriesV[float32](1, 2, 3),
		)
		h.Step(ctx, 100, telem.NewSeriesV[uint8](1))
		out, _ := h.Flush()
		Expect(lastI64(out, 300)).To(Equal(int64(7 * telem.SecondTS)))
	})

	It("Should give a body the stamps that the on node of a channel with no clock "+
		"gives", func(ctx SpecContext) {
		h := newRuntimeHarness(ctx, `
		import time
		func stamp() {v f32} i64 ns {
			return time.of(virtual)
		}
		virtual -> stamp() -> stamp_out`, syms, digests...)
		defer h.Close(ctx)
		h.Step(ctx, 400, telem.NewSeriesV[float32](1, 2))
		read := h.Output("stamp_0", 0).ValueAt[telem.TimeStamp](-1)
		Expect(read).ToNot(BeZero())
		Expect(h.nodeState.Node("stamp_0").OutputTime(0).ValueAt[telem.TimeStamp](-1)).
			To(Equal(read))
	})

	It("Should give a body that a timer starts the stamp of the arrival", func(
		ctx SpecContext,
	) {
		h := newRuntimeHarness(ctx, `
		import time
		func stamp() i64 ns {
			return time.of(virtual)
		}
		time.interval(period=100ms) -> stamp() -> stamp_out`, syms, digests...)
		defer h.Close(ctx)
		h.Tick(ctx, telem.Millisecond)
		h.channelState.ClearReads()
		out, _ := h.Flush()
		Expect(lastI64(out, 300)).To(BeZero())

		h.Step(ctx, 400, telem.NewSeriesV[float32](1, 2))
		arrival := h.cycleNow
		_, changed := h.Flush()
		Expect(changed).To(BeFalse())

		for _, elapsed := range []telem.TimeSpan{101, 201} {
			h.Tick(ctx, elapsed*telem.Millisecond)
			h.channelState.ClearReads()
			out, _ = h.Flush()
			Expect(h.cycleNow).To(BeNumerically(">", arrival))
			Expect(lastI64(out, 300)).To(Equal(int64(arrival)))
		}
	})

	It("Should give a stage that starts later the stamp of the arrival", func(
		ctx SpecContext,
	) {
		h := newRuntimeHarness(ctx, `
		import time
		func stamp() i64 ns {
			return time.of(virtual)
		}
		sequence main() {
			stage check {
				time.interval(period=1ms) -> stamp() -> stamp_out
			}
		}
		trig => main()`, syms, digests...)
		defer h.Close(ctx)
		h.Step(ctx, 400, telem.NewSeriesV[float32](1))
		arrival := h.cycleNow
		_, changed := h.Flush()
		Expect(changed).To(BeFalse())

		h.Step(ctx, 100, telem.NewSeriesV[uint8](1))
		h.Flush()
		h.Tick(ctx, 10*telem.Millisecond)
		h.channelState.ClearReads()
		out, _ := h.Flush()
		Expect(lastI64(out, 300)).To(Equal(int64(arrival)))
	})

	It("Should emit the stamps of each new series as a flow source", func(
		ctx SpecContext,
	) {
		h := newRuntimeHarness(ctx, `
		import time
		time.of(pressure) -> stamp_out`, syms, digests...)
		defer h.Close(ctx)
		h.IngestIndexed(
			201,
			telem.NewSeriesSecondsTSV(5, 6),
			200,
			telem.NewSeriesV[float32](1, 2),
		)
		h.Tick(ctx, telem.Millisecond)
		h.channelState.ClearReads()
		out, _ := h.Flush()
		Expect(readAll[telem.TimeStamp](out, 300)).
			To(Equal([]telem.TimeStamp{5 * telem.SecondTS, 6 * telem.SecondTS}))
	})
})
