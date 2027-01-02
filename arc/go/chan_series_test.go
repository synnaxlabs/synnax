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
	"fmt"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
)

var _ = Describe("Chan series", func() {
	const (
		inKey    uint32 = 100
		outKey   uint32 = 200
		goKey    uint32 = 300
		outIndex uint32 = 201
	)

	// open runs source with the input in, the output out, and the trigger go.
	open := func(
		ctx SpecContext,
		source string,
		in, out telem.DataType,
	) *runtimeHarness {
		GinkgoHelper()
		h := newRuntimeHarness(ctx, source, channelSymbols(map[string]channelDef{
			"in":  {types.FromTelem(in), int(inKey)},
			"out": {types.FromTelem(out), int(outKey)},
			"go":  {types.U8(), int(goKey)},
		}),
			channels.Digest{Key: inKey, DataType: in},
			channels.Digest{Key: outKey, DataType: out},
			channels.Digest{Key: goKey, DataType: telem.Uint8T},
		)
		DeferCleanup(h.Close)
		return h
	}

	// cycle runs one cycle with each of data as a series of in, and the trigger when
	// trigger is true. It returns what the program wrote to out.
	cycle := func(
		ctx SpecContext, h *runtimeHarness, trigger bool, data ...telem.Series,
	) telem.Series {
		GinkgoHelper()
		for _, ser := range data {
			h.Ingest(inKey, ser)
		}
		if trigger {
			h.Ingest(goKey, telem.NewSeriesV[uint8](1))
		}
		h.Tick(ctx, telem.Millisecond)
		h.channelState.ClearReads()
		fr, _ := h.Flush()
		out := fr.Get(outKey).Series
		if len(out) == 0 {
			return telem.Series{}
		}
		Expect(out).To(HaveLen(1))
		return out[0]
	}

	const copySource = `
		func copy(from chan series f64, to chan series f64) { to = from }
		go -> copy(in, out)`

	It("Should read each new sample in order", func(ctx SpecContext) {
		h := open(ctx, copySource, telem.Float64T, telem.Float64T)
		Expect(cycle(ctx, h, true, telem.NewSeriesV(1.0, 2.0))).
			To(MatchSeriesDataV(1.0, 2.0))
		Expect(cycle(
			ctx, h, true, telem.NewSeriesV(3.0), telem.NewSeriesV(4.0, 5.0),
		)).To(MatchSeriesDataV(3.0, 4.0, 5.0))
	})

	Describe("Runs", func() {
		// count writes how many samples each run gets, or the samples of all runs.
		const countSource = `
			func count(from chan series f64, to chan f64) { to = f64(len(from)) }
			`

		It("Should give a slow function each sample since its last run", func(
			ctx SpecContext,
		) {
			h := open(ctx, copySource, telem.Float64T, telem.Float64T)
			cycle(ctx, h, true)
			for i := range 25 {
				at := float64(2 * i)
				Expect(cycle(ctx, h, false, telem.NewSeriesV(at, at+1)).Data).
					To(BeEmpty())
			}
			got := cycle(ctx, h, true).Unmarshal[float64]()
			Expect(got).To(HaveLen(50))
			for i, v := range got {
				Expect(v).To(Equal(float64(i)))
			}
			Expect(cycle(ctx, h, true).Data).To(BeEmpty())
		})

		It("Should give an interval function the samples between its runs", func(
			ctx SpecContext,
		) {
			h := open(ctx, `
				import time
				func copy(from chan series f64, to chan series f64) { to = from }
				time.interval(10ms) -> copy(in, out)`, telem.Float64T, telem.Float64T)
			run := func(at telem.TimeSpan, data ...float64) telem.Series {
				if len(data) > 0 {
					h.Ingest(inKey, telem.NewSeriesV(data...))
				}
				h.Tick(ctx, at)
				h.channelState.ClearReads()
				fr, _ := h.Flush()
				return telem.Series{
					DataType: telem.Float64T,
					Data:     telem.NewSeriesV(readAll[float64](fr, outKey)...).Data,
				}
			}
			run(0)
			run(3*telem.Millisecond, 1, 2)
			run(6*telem.Millisecond, 3)
			Expect(run(10 * telem.Millisecond)).To(MatchSeriesDataV(1.0, 2.0, 3.0))
			run(15*telem.Millisecond, 4)
			Expect(run(20*telem.Millisecond, 5)).To(MatchSeriesDataV(4.0, 5.0))
		})

		It("Should give the first run the samples of its cycle", func(ctx SpecContext) {
			h := open(ctx, copySource, telem.Float64T, telem.Float64T)
			cycle(ctx, h, false, telem.NewSeriesV(1.0))
			Expect(cycle(ctx, h, true, telem.NewSeriesV(2.0), telem.NewSeriesV(3.0))).
				To(MatchSeriesDataV(2.0, 3.0))
		})

		It("Should give each of two functions every sample", func(ctx SpecContext) {
			h := open(ctx, countSource+`
				go -> count(in, out)
				in -> count(in, out)`, telem.Float64T, telem.Float64T)
			cycle(ctx, h, true, telem.NewSeriesV(1.0))
			Expect(cycle(ctx, h, false, telem.NewSeriesV(1.0, 2.0))).
				To(MatchSeriesDataV(2.0))
			Expect(cycle(ctx, h, false, telem.NewSeriesV(3.0))).
				To(MatchSeriesDataV(1.0))
			Expect(cycle(ctx, h, true, telem.NewSeriesV(4.0)).Unmarshal[float64]()).
				To(ConsistOf(4.0, 1.0))
		})

		It("Should keep the samples of a run that does not read them", func(
			ctx SpecContext,
		) {
			h := open(ctx, `
				func f(from chan series f64, to chan series f64) {
					n $= 0
					n = n + 1
					if n != 2 { to = from }
				}
				go -> f(in, out)`, telem.Float64T, telem.Float64T)
			Expect(cycle(ctx, h, true, telem.NewSeriesV(1.0))).To(MatchSeriesDataV(1.0))
			Expect(cycle(ctx, h, true, telem.NewSeriesV(2.0)).Data).To(BeEmpty())
			Expect(cycle(ctx, h, true, telem.NewSeriesV(3.0))).
				To(MatchSeriesDataV(2.0, 3.0))
		})

		Describe("Triggers", func() {
			const addSource = `
				func count(from chan series f64) f64 { return f64(len(from)) }
				func nested() f64 { return count(in) }
				func add() {v f64} f64 { return v * 10.0 + nested() }
				in -> add() -> out`
			// An expression that reads two channels, and all the samples of the first
			// one.
			const bothSource = `
				func both(from chan series f64) {a f64, b u8} f64 {
					return a * 100.0 + f64(b) * 10.0 + f64(len(from))
				}
				both(in, in, go) -> out`

			DescribeTable("Should run once for a batch, with its last sample",
				func(ctx SpecContext, source string) {
					h := open(ctx, source, telem.Float64T, telem.Float64T)
					Expect(cycle(ctx, h, false, telem.NewSeriesV(1.0, 2.0, 3.0))).
						To(MatchSeriesDataV(33.0))
					Expect(cycle(ctx, h, false, telem.NewSeriesV(4.0, 5.0))).
						To(MatchSeriesDataV(52.0))
				},
				Entry("a parameter", `
					func f(from chan series f64, to chan f64) {v f64} {
						to = v * 10.0 + f64(len(from))
					}
					in -> f(in, out)`),
				Entry("a field of a struct", `
					struct pair { from chan series f64, to chan f64 }
					func f(p pair) {v f64} { p.to = v * 10.0 + f64(len(p.from)) }
					p := pair{from = in, to = out}
					in -> f(p)`),
				Entry("a variable", `
					func f() {v f64} f64 {
						from chan series f64 := in
						return v * 10.0 + f64(len(from))
					}
					in -> f() -> out`),
				Entry("a call", addSource),
				Entry("an expression of a flow", `
					func count(from chan series f64) f64 { return f64(len(from)) }
					in * 10.0 + count(in) -> out`),
			)

			It("Should give the last string of a batch", func(ctx SpecContext) {
				h := open(ctx, `
					func f(from chan series str) {v str} str { return v + from[0] }
					in -> f(in) -> out`, telem.StringT, telem.StringT)
				Expect(cycle(ctx, h, false, telem.NewSeriesV("a", "b", "cd"))).
					To(MatchSeriesDataV("cda"))
			})

			It(
				"Should run an expression once for the batches of two channels",
				func(ctx SpecContext) {
					h := open(ctx, bothSource, telem.Float64T, telem.Float64T)
					h.Ingest(goKey, telem.NewSeriesV[uint8](7, 8))
					Expect(cycle(ctx, h, false, telem.NewSeriesV(1.0, 2.0, 3.0))).
						To(MatchSeriesDataV(383.0))
					By(
						"Running for a batch of one channel, with the last value of the other",
					)
					Expect(cycle(ctx, h, true)).To(MatchSeriesDataV(310.0))
					Expect(cycle(ctx, h, false, telem.NewSeriesV(4.0, 5.0))).
						To(MatchSeriesDataV(512.0))
				},
			)

			It("Should stamp an output with the last sample of the batch", func(
				ctx SpecContext,
			) {
				h := open(ctx, addSource, telem.Float64T, telem.Float64T)
				h.IngestIndexed(
					inKey+1, telem.NewSeriesSecondsTSV(10, 20, 30),
					inKey, telem.NewSeriesV(1.0, 2.0, 3.0),
				)
				h.Tick(ctx, telem.Millisecond)
				Expect(h.OutputTime("add_0", 0)).
					To(MatchSeriesData(telem.NewSeriesSecondsTSV(30)))
			})

			It("Should run a function that reads no chan series for each sample", func(
				ctx SpecContext,
			) {
				h := open(ctx, `
					func copy(from chan series f64) { all := from }
					func writer(to chan series f64) {v f64} { to = [v, v * 2.0] }
					go -> copy(in)
					in -> writer(out)`, telem.Float64T, telem.Float64T)
				Expect(cycle(ctx, h, true, telem.NewSeriesV(1.0, 2.0, 3.0))).
					To(MatchSeriesDataV(1.0, 2.0, 2.0, 4.0, 3.0, 6.0))
			})
		})

		It("Should start again when its stage starts again", func(ctx SpecContext) {
			h := open(ctx, countSource+`
				sequence main() {
					stage reading {
						go -> count(in, out)
						go == 2 => idle
					}
					stage idle { go == 3 => reading }
				}
				go == 1 => main()`, telem.Float64T, telem.Float64T)
			step := func(command uint8, data ...float64) []float64 {
				GinkgoHelper()
				if len(data) > 0 {
					h.Ingest(inKey, telem.NewSeriesV(data...))
				}
				if command > 0 {
					h.Ingest(goKey, telem.NewSeriesV(command))
				}
				h.Tick(ctx, telem.Millisecond)
				h.channelState.ClearReads()
				fr, _ := h.Flush()
				return readAll[float64](fr, outKey)
			}
			step(1)
			step(4)
			step(0, 1, 2)
			Expect(step(4)).To(Equal([]float64{2}))
			step(2)
			step(0, 3, 4, 5)
			step(3)
			step(0, 6)
			Expect(step(4, 7, 8)).To(Equal([]float64{2}))
			step(0, 9)
			Expect(step(4, 10)).To(Equal([]float64{2}))
		})

		It("Should drop the oldest samples past the limit and report it", func(
			ctx SpecContext,
		) {
			h := open(ctx, copySource, telem.Float64T, telem.Float64T)
			cycle(ctx, h, true)
			for i := range 1024 {
				cycle(ctx, h, false, telem.NewSeriesV(float64(i)))
			}
			Expect(h.channelState.TakeSkips()).To(BeEmpty())
			for i := range 2 {
				cycle(ctx, h, false, telem.NewSeriesV(float64(1024+i)))
			}
			Expect(h.channelState.TakeSkips()).
				To(Equal([]channels.Skip{{Key: inKey, Unread: true}}))
			got := cycle(ctx, h, true).Unmarshal[float64]()
			Expect(got).To(HaveLen(1024))
			Expect(got[0]).To(Equal(2.0))
		})
	})

	DescribeTable("Should read and write through a struct or a variable",
		func(ctx SpecContext, flow string) {
			h := open(ctx, `
				struct pair { from chan series f64, to chan series f64 }
				func copy(from chan series f64, to chan series f64) { to = from }
				func copy_pair(p pair) { p.to = p.from }
				p := pair{from = in, to = out}
				`+flow, telem.Float64T, telem.Float64T)
			By("Running the function once, after its stage starts")
			cycle(ctx, h, true)
			cycle(ctx, h, true)
			Expect(cycle(ctx, h, false, telem.NewSeriesV(1.0, 2.0)).Data).To(BeEmpty())
			Expect(cycle(ctx, h, true, telem.NewSeriesV(3.0))).
				To(MatchSeriesDataV(1.0, 2.0, 3.0))
		},
		Entry("a struct variable", `go -> copy_pair(p)`),
		Entry("a struct value", `go -> copy_pair(pair{from = in, to = out})`),
		Entry("the fields of a struct variable", `go -> copy(p.from, p.to)`),
		Entry("a struct parameter of a stage", `
			stage run(s pair) { go -> copy(s.from, s.to) }
			go > 0 => run(p)`),
		Entry("a variable", `
			c chan series f64 := in
			go -> copy(c, out)`),
	)

	It("Should read an empty series in a run with no new sample", func(
		ctx SpecContext,
	) {
		h := open(ctx, `
			func count(from chan series f64, to chan f64) { to = f64(len(from)) }
			go -> count(in, out)`, telem.Float64T, telem.Float64T)
		Expect(cycle(ctx, h, true)).To(MatchSeriesDataV(0.0))
		Expect(cycle(ctx, h, true, telem.NewSeriesV(1.0, 2.0))).
			To(MatchSeriesDataV(2.0))
		Expect(cycle(ctx, h, true)).To(MatchSeriesDataV(0.0))
	})

	It("Should run only on the trigger of the function", func(ctx SpecContext) {
		h := open(ctx, copySource, telem.Float64T, telem.Float64T)
		Expect(cycle(ctx, h, false, telem.NewSeriesV(1.0)).Data).To(BeEmpty())
		Expect(cycle(ctx, h, true, telem.NewSeriesV(2.0))).
			To(MatchSeriesDataV(2.0))
	})

	It("Should run on the channel that it reads when a flow starts with it", func(
		ctx SpecContext,
	) {
		h := open(ctx, `
			func double(from chan series f64, to chan series f64) { to = from * 2.0 }
			in -> double(in, out)`, telem.Float64T, telem.Float64T)
		Expect(cycle(ctx, h, false, telem.NewSeriesV(1.0, 2.0, 3.0))).
			To(MatchSeriesDataV(2.0, 4.0, 6.0))
	})

	It("Should give each read of a cycle the same samples", func(ctx SpecContext) {
		h := open(ctx, `
			func twice(from chan series f64, to chan series f64) {
				to = from
				first series f64 := from
				first[0] = 9.0
				to = from
			}
			go -> twice(in, out)`, telem.Float64T, telem.Float64T)
		Expect(cycle(
			ctx, h, true, telem.NewSeriesV(1.0, 2.0),
		)).To(MatchSeriesDataV(1.0, 2.0, 1.0, 2.0))
		Expect(cycle(
			ctx, h, true, telem.NewSeriesV(3.0), telem.NewSeriesV(4.0),
		)).To(MatchSeriesDataV(3.0, 4.0, 3.0, 4.0))
	})

	DescribeTable(
		"Should copy a channel of each element type",
		func(ctx SpecContext, elem string, first, second telem.Series) {
			h := open(ctx, fmt.Sprintf(`
				func copy(from chan series %[1]s, to chan series %[1]s) { to = from }
				go -> copy(in, out)`, elem), first.DataType, first.DataType)
			Expect(cycle(ctx, h, true, first)).To(MatchSeriesData(first))
			whole := first.DeepCopy()
			whole.Data = append(whole.Data, second.Data...)
			Expect(cycle(ctx, h, true, first, second)).To(MatchSeriesData(whole))
		},
		Entry(nil, "u8", telem.NewSeriesV[uint8](1, 255), telem.NewSeriesV[uint8](3)),
		Entry(nil, "u16", telem.NewSeriesV[uint16](1, 2), telem.NewSeriesV[uint16](3)),
		Entry(nil, "u32", telem.NewSeriesV[uint32](1, 2), telem.NewSeriesV[uint32](3)),
		Entry(nil, "u64", telem.NewSeriesV[uint64](1, 2), telem.NewSeriesV[uint64](3)),
		Entry(nil, "i8", telem.NewSeriesV[int8](1, -2), telem.NewSeriesV[int8](3)),
		Entry(nil, "i16", telem.NewSeriesV[int16](1, -2), telem.NewSeriesV[int16](3)),
		Entry(nil, "i32", telem.NewSeriesV[int32](1, -2), telem.NewSeriesV[int32](3)),
		Entry(nil, "i64", telem.NewSeriesV[int64](1, -2), telem.NewSeriesV[int64](3)),
		Entry(
			nil,
			"f32",
			telem.NewSeriesV[float32](1, 2),
			telem.NewSeriesV[float32](3),
		),
		Entry(nil, "f64", telem.NewSeriesV(1.0, 2.0), telem.NewSeriesV(3.0)),
		Entry(nil, "bool", telem.NewSeriesV(true, false), telem.NewSeriesV(true)),
		Entry(nil, "str", telem.NewSeriesV("a", ""), telem.NewSeriesV("日本")),
	)

	DescribeTable("Should run each operation on a read",
		func(ctx SpecContext, body string, expected ...float64) {
			h := open(ctx, `
				func f(from chan series f64, to chan f64) {
					`+body+`
				}
				go -> f(in, out)`, telem.Float64T, telem.Float64T)
			Expect(cycle(ctx, h, true, telem.NewSeriesV(5.0, 6.0))).
				To(MatchSeriesDataV(expected...))
		},
		Entry("an index", `to = from[0] + from[-1]`, 11.0),
		Entry("a slice", `to = from[1:][0]`, 6.0),
		Entry("a loop", `for v := from { to = v }`, 5.0, 6.0),
		Entry("a loop with an index", `for i, v := from { to = v + f64(i) }`, 5.0, 7.0),
		Entry("a declaration with a type", `s series f64 := from
			to = s[1]`, 6.0),
		Entry("a second name", `s := from
			to = s[1]`, 6.0),
		Entry("a stateful variable", `s series f64 $= []
			s = from
			to = s[1]`, 6.0),
		Entry("arithmetic", `s := 1.0 + from * 2.0
			to = s[1]`, 13.0),
		Entry("a negation", `to = (-from)[0]`, -5.0),
		Entry("a comparison", `s := 5.0 < from
			if s[1] and not s[0] { to = 1.0 }`, 1.0),
	)

	It("Should pass a chan series to a function that takes a series", func(
		ctx SpecContext,
	) {
		h := open(ctx, `
			func sum(s series f64) f64 {
				total := 0.0
				for v := s { total = total + v }
				return total
			}
			func inner(from chan series f64, to chan f64) { to = sum(from) }
			func f(from chan series f64) { inner(from, out) }
			go -> f(in)`, telem.Float64T, telem.Float64T)
		Expect(cycle(ctx, h, true, telem.NewSeriesV(5.0, 6.0))).
			To(MatchSeriesDataV(11.0))
	})

	It("Should average the samples between two runs", func(ctx SpecContext) {
		h := open(ctx, `
			func average(sensor chan series f64, out chan f64) {
				if len(sensor) == 0 {
					return
				}
				total := 0.0
				for v := sensor {
					total = total + v
				}
				out = total / f64(len(sensor))
			}
			go -> average(sensor=in, out=out)`, telem.Float64T, telem.Float64T)
		Expect(cycle(ctx, h, true).Data).To(BeEmpty())
		cycle(ctx, h, false, telem.NewSeriesV(1.0, 2.0))
		Expect(cycle(ctx, h, true, telem.NewSeriesV(6.0))).To(MatchSeriesDataV(3.0))
	})

	It("Should convert the samples of a channel that changed its data type", func(
		ctx SpecContext,
	) {
		h := open(ctx, copySource, telem.Float64T, telem.Float64T)
		Expect(cycle(
			ctx, h, true, telem.NewSeriesV[int32](1, 2), telem.NewSeriesV(3.0),
		)).To(MatchSeriesDataV(1.0, 2.0, 3.0))
	})

	It("Should end the run when a sample does not convert", func(ctx SpecContext) {
		h := open(ctx, copySource, telem.Float64T, telem.Float64T)
		Expect(cycle(
			ctx, h, true, telem.NewSeriesV(1.0), telem.NewSeriesV("a"),
		).Data).To(BeEmpty())
	})

	It("Should write nothing for an empty series", func(ctx SpecContext) {
		h := open(ctx, `
			func f(to chan series f64) {
				to = []
				empty series f64 := []
				to = empty
			}
			go -> f(out)`, telem.Float64T, telem.Float64T)
		h.channelState.SetClock(outKey, outIndex)
		h.Step(ctx, goKey, telem.NewSeriesV[uint8](1))
		fr, changed := h.Flush()
		Expect(changed).To(BeFalse())
		Expect(fr.Empty()).To(BeTrue())
	})

	It("Should not read back a write of the same cycle, as a chan does", func(
		ctx SpecContext,
	) {
		h := open(ctx, `
			func f(one chan f64, all chan series f64) {
				all = [7.0, 8.0]
				one = one
				all = all
			}
			go -> f(in, in)`, telem.Float64T, telem.Float64T)
		h.Ingest(inKey, telem.NewSeriesV(1.0, 2.0))
		h.Step(ctx, goKey, telem.NewSeriesV[uint8](1))
		fr, _ := h.Flush()
		Expect(readAll[float64](fr, inKey)).To(Equal([]float64{7, 8, 2, 1, 2}))
	})

	Describe("Timestamps", func() {
		// write runs one cycle at now of a function that writes a series, a value, and
		// a series, and returns the data and the stamps of out.
		var (
			h     *runtimeHarness
			write func(ctx SpecContext, now telem.TimeStamp) ([]float64, []telem.TimeStamp)
		)
		BeforeEach(func(ctx SpecContext) {
			h = open(ctx, `
				func f(all chan series f64, one chan f64) {
					all = [1.0, 2.0, 3.0]
					one = 4.0
					all = [5.0, 6.0]
				}
				go -> f(out, out)`, telem.Float64T, telem.Float64T)
			h.channelState.SetClock(outKey, outIndex)
			write = func(
				ctx SpecContext, now telem.TimeStamp,
			) ([]float64, []telem.TimeStamp) {
				GinkgoHelper()
				h.Step(ctx, goKey, telem.NewSeriesV[uint8](1))
				h.channelState.SetReserved(0)
				fr, highest, _ := h.channelState.Flush(telem.Frame[uint32]{}, now)
				stamps := readAll[telem.TimeStamp](fr, outIndex)
				Expect(highest).To(Equal(stamps[len(stamps)-1]))
				return readAll[float64](fr, outKey), stamps
			}
		})

		It("Should put the samples 1 ns apart in the order of the writes", func(
			ctx SpecContext,
		) {
			data, stamps := write(ctx, 100)
			Expect(data).To(Equal([]float64{1, 2, 3, 4, 5, 6}))
			Expect(stamps).To(Equal([]telem.TimeStamp{100, 101, 102, 103, 104, 105}))
		})

		It("Should go on after a write that passes the start of the next cycle", func(
			ctx SpecContext,
		) {
			write(ctx, 100)
			_, second := write(ctx, 103)
			Expect(second).To(Equal([]telem.TimeStamp{106, 107, 108, 109, 110, 111}))
			_, third := write(ctx, 200)
			Expect(third).To(Equal([]telem.TimeStamp{200, 201, 202, 203, 204, 205}))
		})
	})

	DescribeTable("Should bind a channel in each place that takes one",
		func(ctx SpecContext, source string) {
			h := open(ctx, `
				func double(from chan series f64, to chan series f64) { to = from * 2.0 }
				`+source, telem.Float64T, telem.Float64T)
			written := make([]float64, 0, 6)
			for range 3 {
				written = append(written, telem.Series{
					DataType: telem.Float64T,
					Data:     cycle(ctx, h, true, telem.NewSeriesV(1.0, 2.0)).Data,
				}.Unmarshal[float64]()...)
			}
			Expect(written).ToNot(BeEmpty())
			for pair := range slices.Chunk(written, 2) {
				Expect(pair).To(Equal([]float64{2, 4}))
			}
		},
		Entry("a named argument", `go -> double(to=out, from=in)`),
		Entry("a call in a function", `func f() { double(in, out) }
			go -> f()`),
		Entry("a top-level second name", `other := in
			go -> double(other, out)`),
		Entry("a chan series parameter of a stage", `
			stage s(from chan series f64, to chan series f64) { go -> double(from, to) }
			go > 0 => s(in, out)`),
		Entry("a chan parameter of a stage", `
			stage s(from chan f64, to chan f64) { go -> double(from, to) }
			go > 0 => s(in, out)`),
		Entry("a chan series parameter of a sequence", `
			sequence s(from chan series f64, to chan series f64) {
				stage a { go -> double(from, to) }
			}
			go > 0 => s(in, out)`),
	)

	It("Should bind a channel to an exported function of a module", func(
		ctx SpecContext,
	) {
		h := newModuleRuntimeHarness(ctx, `
			import scale
			go -> scale.double(in, out)`, map[string]string{"scale": `
			export func double(from chan series f64, to chan series f64) {
				to = from * 2.0
			}`},
			channelSymbols(map[string]channelDef{
				"in":  {types.F64(), int(inKey)},
				"out": {types.F64(), int(outKey)},
				"go":  {types.U8(), int(goKey)},
			}),
			channels.Digest{Key: inKey, DataType: telem.Float64T},
			channels.Digest{Key: outKey, DataType: telem.Float64T},
			channels.Digest{Key: goKey, DataType: telem.Uint8T},
		)
		DeferCleanup(h.Close)
		Expect(cycle(ctx, h, true, telem.NewSeriesV(1.0, 2.0))).
			To(MatchSeriesDataV(2.0, 4.0))
	})

	DescribeTable("Should convert the unit of a series",
		func(ctx SpecContext, source string) {
			h := open(ctx, source+"\ngo -> f(in, out)", telem.Float64T, telem.Float64T)
			Expect(cycle(ctx, h, true, telem.NewSeriesV(1.0, 2.0))).
				To(MatchSeriesDataV(1000.0, 2000.0))
		},
		Entry("that a write takes from a variable", `
			func f(from chan series f64, to chan series f64 ms) {
				s := [1.0s, 2.0s]
				to = s
			}`),
		Entry("that a write takes from a literal", `
			func f(from chan series f64, to chan series f64 ms) { to = [1.0s, 2.0s] }`),
		Entry("that a write takes from a read", `
			func f(from chan series f64 s, to chan series f64 ms) { to = from }`),
		Entry("that a variable takes from a read", `
			func f(from chan series f64 s, to chan series f64 ms) {
				s series f64 ms := from
				to = s
			}`),
		Entry("that an argument takes from a read", `
			func same(s series f64 ms) series f64 ms { return s }
			func f(from chan series f64 s, to chan series f64 ms) { to = same(from) }`),
		Entry("for a variable that takes the unit of its channel", `
			func f(from chan series f64, to chan f64 ms) {
				x chan series f64 := to
				s := [1.0s, 2.0s]
				x = s
			}`),
	)

	DescribeTable("Should reject a use that does not fit",
		func(ctx SpecContext, source, message string) {
			ambient := stl.NewSymbols()
			syms := channelSymbols(map[string]channelDef{
				"in": {types.F64(), int(inKey)},
				"go": {types.U8(), int(goKey)},
			})
			for i := range syms {
				ambient = append(ambient, &syms[i])
			}
			Expect(arc.CompileText(
				ctx, arc.Text{Raw: source}, symbol.NewRoot(nil, ambient),
			)).Error().To(MatchError(ContainSubstring(message)))
		},
		Entry("another element type in a flow", `
			func f(c chan series i32) { }
			go -> f(in)`, "expected i32, got f64 in argument 'c' of 'f'"),
		Entry("another element type in a call", `
			func g(c chan series str) { }
			func f() { g(in) }
			go -> f()`, "expected str, got f64 in argument 'c' of 'g'"),
		Entry("another element type in a stage", `
			stage s(c chan series i32) { }
			go > 0 => s(in)`, "expected i32, got f64 in argument 'c' of 's'"),
		Entry("another unit", `
			func g(c chan series f64 bar) { }
			func f(c chan f64 psi) { g(c) }
			go -> f(in)`, "expected f64 bar, got f64 psi in argument 'c' of 'g'"),
		Entry("another unit in a variable", `
			func f(c chan f64 psi) { x chan series f64 bar := c }
			go -> f(in)`, "cannot assign chan f64 psi to 'x' (type chan series f64 bar)"),
		Entry("another unit in a variable of a chan series", `
			func f(c chan series f64 psi) { x chan series f64 bar := c }
			go -> f(in)`, "to 'x' (type chan series f64 bar)"),
		Entry("another dimension", `
			func g(c chan series f64 kg) { }
			func f(c chan series f64 psi) { g(c) }
			go -> f(in)`, "cannot write psi to parameter 'c' of 'g' (kg)"),
		Entry("another dimension of a plain channel", `
			func g(c chan f64 kg) { }
			func f(c chan f64 psi) { g(c) }
			go -> f(in)`, "cannot write psi to parameter 'c' of 'g' (kg)"),
		Entry("a chan series for a chan", `
			func g(c chan f64) { }
			func f(c chan series f64) { g(c) }
			go -> f(in)`, "expected f64, got series f64 in argument 'c' of 'g'"),
		Entry("a value for a channel", `
			func f(c chan series f64) { }
			go -> f(1.0)`, "argument for parameter 'c' of func 'f' must be a channel"),
		Entry("a series for a channel", `
			func g(c chan series f64) { }
			func f() { g([1.0]) }
			go -> f()`, "argument for parameter 'c' of func 'g' must be a channel"),
		Entry("a key for a chan parameter of a call in a function", `
			func add(from chan f64) { }
			func f() { add(100) }
			go -> f()`, "argument for parameter 'from' of func 'add' must be a channel"),
		Entry("a write of a value", `
			func f(c chan series f64) { c = 1.0 }
			go -> f(in)`, "cannot write exact integer float to channel 'c' (type series f64)"),
		Entry("a write of a series to a chan", `
			func f(c chan series f64) { in = c }
			go -> f(in)`, "cannot write series f64 to channel 'in' (type f64)"),
		Entry("a condition", `
			func f(c chan series f64) { if c > 1.0 { } }
			go -> f(in)`, "a condition must be a bool, got series bool"),
		Entry("a flow that reads it", `
			stage s(c chan series f64) { c -> in }
			go > 0 => s(in)`, "a flow cannot use 'c' of type chan series f64"),
		Entry("a flow that writes it", `
			stage s(c chan series f64) { 1.0 -> c }
			go > 0 => s(in)`, "a flow cannot use 'c' of type chan series f64"),
		Entry("an expression of a flow", `
			stage s(c chan series f64) { c[0] -> in }
			go > 0 => s(in)`, "a flow cannot use 'c' of type chan series f64"),
		Entry("a flow that reads a struct field", `
			struct pair { from chan series f64 }
			p := pair{from = in}
			p.from -> in`, "a flow cannot use 'p.from' of type chan series f64"),
		Entry("a flow that writes a variable", `
			c chan series f64 := in
			1.0 -> c`, "a flow cannot use 'c' of type chan series f64"),
		Entry("a stateful variable of a channel", `
			func f() { s chan series f64 $= in }
			go -> f()`, "cannot assign chan f64 to 's' (type chan series f64)"),
		Entry("a struct field with a channel of another type", `
			struct pair { from chan series i64 }
			p := pair{from = in}`,
			"cannot assign chan f64 to 'p.from' (type chan series i64)"),
	)
})
