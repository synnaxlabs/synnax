// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Streamed series", func() {
	var host testutil.Node
	BeforeEach(func(ctx SpecContext) { host = testutil.NewNode(ctx) })
	// stream opens a streamer on keys and returns its outlet after the open ack.
	stream := func(
		ctx SpecContext,
		keys channel.Keys,
	) confluence.Outlet[framer.StreamerResponse] {
		GinkgoHelper()
		streamer := MustSucceed(host.Framer.NewStreamer(framer.StreamerConfig{
			Keys:        keys,
			SendOpenAck: new(true),
		}))
		_, out := confluencetestutil.Attach(streamer, 10)
		sCtx, cancel := signal.WithCancel(ctx)
		DeferCleanup(func() {
			cancel()
			Expect(sCtx.Wait()).To(Or(Succeed(), MatchError(context.Canceled)))
		})
		streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		Eventually(ctx, out.Outlet()).Should(Receive())
		return out
	}
	// create creates a stored channel of dataType.
	create := func(
		ctx SpecContext,
		name string,
		dataType telem.DataType,
	) channel.Key {
		GinkgoHelper()
		return MustSucceed(host.CreateChannels(ctx, []channel.Channel{
			{Name: name, DataType: dataType},
		}))[0].Key()
	}
	It(
		"Should stamp streamed series with the time range of their clock",
		func(ctx SpecContext) {
			data := create(ctx, "germain", telem.Float32T)
			out := stream(ctx, channel.Keys{data})
			w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
				Keys:           channel.Keys{data},
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
				ControlSubject: testSubject,
			}))
			clock := w.Clocks[data]
			Expect(w.Write(frame.NewMulti(
				channel.Keys{clock, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11, 12),
					telem.NewSeriesV[float32](1, 2, 3),
				},
			))).To(BeTrue())
			var res framer.StreamerResponse
			Eventually(ctx, out.Outlet()).Should(Receive(&res))
			expected := (10 * telem.SecondTS).Range(12*telem.SecondTS + 1)
			Expect(res.Frame.Get(clock).Series[0].TimeRange).To(Equal(expected))
			Expect(res.Frame.Get(data).Series[0].TimeRange).To(Equal(expected))
			Expect(w.Close()).To(Succeed())
		},
	)
	Describe("Stamps of data that takes the time of another channel", func() {
		var source, data channel.Key
		BeforeEach(func(ctx SpecContext) {
			source = create(ctx, "curie", telem.Int64T)
			data = create(ctx, "hopper", telem.Int64T)
		})
		// openSource opens a writer of source from 10 seconds.
		openSource := func(ctx SpecContext) *writer.Writer {
			GinkgoHelper()
			return MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
				Keys:           channel.Keys{source},
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
				ControlSubject: control.Subject{Key: "source", Name: "source"},
			}))
		}
		// openData opens a writer of data at the stamps of source from 10 seconds.
		openData := func(ctx SpecContext) *writer.Writer {
			GinkgoHelper()
			return MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
				Keys:           channel.Keys{data},
				TimeOf:         source,
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
				ControlSubject: control.Subject{Key: "data", Name: "data"},
			}))
		}
		// sourceAt returns a frame of w with a sample of source at each of seconds,
		// whose value is the second.
		sourceAt := func(w *writer.Writer, seconds ...telem.TimeStamp) frame.Frame {
			values := make([]int64, len(seconds))
			for i, s := range seconds {
				values[i] = int64(s)
			}
			return frame.NewMulti(
				channel.Keys{w.Clocks[source], source},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(seconds...), telem.NewSeries(values),
				},
			)
		}
		values := func(v ...int64) frame.Frame {
			return frame.NewUnary(data, telem.NewSeriesV(v...))
		}
		receive := func(out confluence.Outlet[framer.StreamerResponse]) frame.Frame {
			GinkgoHelper()
			var res framer.StreamerResponse
			Eventually(out.Outlet()).Should(Receive(&res))
			return res.Frame
		}
		secondsAt := func(seconds ...telem.TimeStamp) types.GomegaMatcher {
			return MatchSeriesData(telem.NewSeriesSecondsTSV(seconds...))
		}

		It("Should stream the stored stamps that the write takes", func(
			ctx SpecContext,
		) {
			s := openSource(ctx)
			clock := s.Clocks[source]
			Expect(s.Write(sourceAt(s, 10, 11, 12))).To(BeTrue())
			MustCommit(s)
			Expect(s.Close()).To(Succeed())
			out := stream(ctx, channel.Keys{data})
			w := openData(ctx)
			Expect(w.Clocks[data]).To(Equal(clock))
			Expect(w.Write(values(1, 2, 3))).To(BeTrue())
			fr := receive(out)
			written := fr.Get(data).Series
			Expect(written).To(ConsistOf(MatchSeriesDataV[int64](1, 2, 3)))
			stamps := fr.Get(clock).Series
			Expect(stamps).To(ConsistOf(secondsAt(10, 11, 12)))
			Expect(stamps[0].Alignment).To(Equal(written[0].Alignment))
			Expect(w.Close()).To(Succeed())
		})

		It("Should stream only the stamped prefix of data ahead of a live writer of "+
			"the source, whose own frame streams the rest", func(ctx SpecContext) {
			out := stream(ctx, channel.Keys{source, data})
			s := openSource(ctx)
			clock := s.Clocks[source]
			Expect(s.Write(sourceAt(s, 10, 11, 12))).To(BeTrue())
			first := receive(out).Get(clock).Series
			Expect(first).To(ConsistOf(secondsAt(10, 11, 12)))
			w := openData(ctx)
			Expect(w.Write(values(1, 2, 3, 4, 5))).To(BeTrue())
			fr := receive(out)
			written := fr.Get(data).Series
			Expect(written).To(ConsistOf(MatchSeriesDataV[int64](1, 2, 3, 4, 5)))
			Expect(written[0].Alignment).To(Equal(first[0].Alignment))
			repeat := fr.Get(clock).Series
			Expect(repeat).To(ConsistOf(secondsAt(10, 11, 12)))
			Expect(repeat[0].Alignment).To(Equal(first[0].Alignment))
			Expect(s.Write(sourceAt(s, 13, 14))).To(BeTrue())
			rest := receive(out).Get(clock).Series
			Expect(rest).To(ConsistOf(secondsAt(13, 14)))
			Expect(rest[0].Alignment).To(Equal(first[0].Alignment.AddSamples(3)))
			Expect(w.Close()).To(Succeed())
			Expect(s.Close()).To(Succeed())
		})

		// write writes the source at 10, 11, and 12 seconds, then the data on its
		// stamps from another writer. It returns the clock.
		write := func(ctx SpecContext) channel.Key {
			GinkgoHelper()
			s := openSource(ctx)
			DeferCleanup(func() { Expect(s.Close()).To(Succeed()) })
			Expect(s.Write(sourceAt(s, 10, 11, 12))).To(BeTrue())
			w := openData(ctx)
			Expect(w.Write(values(1, 2, 3))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			return s.Clocks[source]
		}

		It("Should give a streamer of the source each stamp once", func(
			ctx SpecContext,
		) {
			out := stream(ctx, channel.Keys{source})
			clock := write(ctx)
			fr := receive(out)
			Expect(fr.Get(clock).Series).To(ConsistOf(secondsAt(10, 11, 12)))
			Expect(fr.Get(source).Series).
				To(ConsistOf(MatchSeriesDataV[int64](10, 11, 12)))
			Consistently(out.Outlet()).ShouldNot(Receive())
		})

		It("Should give a streamer of the data its stamps", func(ctx SpecContext) {
			out := stream(ctx, channel.Keys{data})
			clock := write(ctx)
			fr := receive(out)
			written := fr.Get(data).Series
			Expect(written).To(ConsistOf(MatchSeriesDataV[int64](1, 2, 3)))
			stamps := fr.Get(clock).Series
			Expect(stamps).To(ConsistOf(secondsAt(10, 11, 12)))
			Expect(stamps[0].Alignment).To(Equal(written[0].Alignment))
			Consistently(out.Outlet()).ShouldNot(Receive())
		})
	})
	It(
		"Should deliver writes of a virtual channel with its leading alignment",
		func(ctx SpecContext) {
			virtual := MustSucceed(host.CreateChannels(ctx, []channel.Channel{
				{Name: "heisenberg", DataType: telem.Int64T, Virtual: true},
			}))[0]
			Expect(virtual.Key().Free()).To(BeFalse())
			keys := channel.Keys{virtual.Key()}
			out := stream(ctx, keys)
			w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
				Keys:           keys,
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
				ControlSubject: testSubject,
			}))
			for i := range int64(2) {
				Expect(w.Write(frame.NewUnary(
					virtual.Key(),
					telem.NewSeriesV(3*i+1, 3*i+2, 3*i+3),
				))).To(BeTrue())
			}
			var first telem.Alignment
			for i := range int64(2) {
				var res framer.StreamerResponse
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				Expect(res.Frame.Count()).To(Equal(1))
				s := SeriesAt(res.Frame, 0)
				Expect(s).To(MatchSeriesDataV(3*i+1, 3*i+2, 3*i+3))
				if i == 0 {
					first = s.Alignment
				}
				Expect(s.Alignment).To(Equal(first.AddSamples(uint32(3 * i))))
			}
			Expect(first.DomainIndex()).To(BeNumerically(">", telem.LeadingDomain))
			Expect(first.SampleIndex()).To(BeZero())
			Consistently(out.Outlet()).ShouldNot(Receive())
			Expect(w.Close()).To(Succeed())
		},
	)
	It(
		"Should deliver the writes of two writers of a virtual channel at the same "+
			"authority",
		func(ctx SpecContext) {
			virtual := MustSucceed(host.CreateChannels(ctx, []channel.Channel{
				{Name: "pauli", DataType: telem.Int64T, Virtual: true},
			}))[0]
			keys := channel.Keys{virtual.Key()}
			out := stream(ctx, keys)
			open := func(key string) *writer.Writer {
				GinkgoHelper()
				return MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					ControlSubject: control.Subject{Key: key, Name: key},
					Authorities:    []control.Authority{5},
				}))
			}
			a, b := open("a"), open("b")
			for i, w := range []*writer.Writer{a, b} {
				Expect(w.Write(frame.NewUnary(
					virtual.Key(),
					telem.NewSeriesV(int64(i+1)),
				))).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				Expect(SeriesAt(res.Frame, 0)).To(MatchSeriesDataV(int64(i + 1)))
			}
			Expect(b.Close()).To(Succeed())
			Expect(a.Close()).To(Succeed())
		},
	)
	DescribeTable(
		"Should stream each sample at its own place on its clock across control "+
			"handoffs between a stream-only writer and a writer that stores",
		func(
			ctx SpecContext,
			frames int,
			handoffs func(
				open func(writer.Mode, control.Authority) *writer.Writer,
				write func(*writer.Writer),
			),
		) {
			data := create(ctx, "handoff_data", telem.Int64T)
			keys := channel.Keys{data}
			out := stream(ctx, keys)
			opened := 0
			open := func(mode writer.Mode, authority control.Authority) *writer.Writer {
				GinkgoHelper()
				opened++
				name := "handoff_writer_" + string(rune('a'+opened))
				return MustOpen(host.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					Mode:           mode,
					Authorities:    []control.Authority{authority},
					ControlSubject: control.Subject{Key: name, Name: name},
				}))
			}
			next := telem.TimeStamp(10)
			write := func(w *writer.Writer) {
				GinkgoHelper()
				Expect(w.Write(frame.NewMulti(
					channel.Keys{w.Clocks[data], data},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(next, next+1, next+2),
						telem.NewSeriesV(int64(next), int64(next+1), int64(next+2)),
					},
				))).To(BeTrue())
				next += 3
			}
			handoffs(open, write)
			type place struct {
				bounds telem.AlignmentBounds
				clock  uint32
			}
			streamed := make([]place, 0, frames)
			for i := range frames {
				var res framer.StreamerResponse
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				series := res.Frame.Get(data).Series[0]
				p := place{bounds: series.AlignmentBounds(), clock: series.Clock}
				stamps := res.Frame.Get(channel.Key(p.clock)).Series
				Expect(stamps).To(HaveLen(1))
				Expect(stamps[0].AlignmentBounds()).To(Equal(p.bounds))
				for j, q := range streamed {
					Expect(p.clock == q.clock && p.bounds.Lower < q.bounds.Upper &&
						q.bounds.Lower < p.bounds.Upper).To(
						BeFalse(),
						"frame %d at %v repeats the alignments of frame %d at %v",
						i, p, j, q,
					)
				}
				streamed = append(streamed, p)
			}
		},
		Entry(
			"stream-only, then a writer that stores, when the first closes",
			2,
			func(
				open func(writer.Mode, control.Authority) *writer.Writer,
				write func(*writer.Writer),
			) {
				streamOnly := open(writer.ModeStreamOnly, 200)
				persist := open(writer.ModePersistStream, 100)
				write(streamOnly)
				Expect(streamOnly.Close()).To(Succeed())
				write(persist)
			},
		),
		Entry(
			"stream-only, then a writer that stores, when the first lowers its authority",
			2,
			func(
				open func(writer.Mode, control.Authority) *writer.Writer,
				write func(*writer.Writer),
			) {
				streamOnly := open(writer.ModeStreamOnly, 200)
				persist := open(writer.ModePersistStream, 100)
				write(streamOnly)
				Expect(streamOnly.SetAuthority(writer.Config{
					Authorities: []control.Authority{50},
				})).To(Succeed())
				write(persist)
			},
		),
		Entry(
			"a writer that stores, then stream-only, when the first lowers its authority",
			2,
			func(
				open func(writer.Mode, control.Authority) *writer.Writer,
				write func(*writer.Writer),
			) {
				persist := open(writer.ModePersistStream, 200)
				streamOnly := open(writer.ModeStreamOnly, 100)
				write(persist)
				Expect(persist.SetAuthority(writer.Config{
					Authorities: []control.Authority{50},
				})).To(Succeed())
				write(streamOnly)
			},
		),
		Entry(
			"a writer that stores, then stream-only, then the first again",
			3,
			func(
				open func(writer.Mode, control.Authority) *writer.Writer,
				write func(*writer.Writer),
			) {
				persist := open(writer.ModePersistStream, 200)
				streamOnly := open(writer.ModeStreamOnly, 100)
				write(persist)
				Expect(persist.SetAuthority(writer.Config{
					Authorities: []control.Authority{50},
				})).To(Succeed())
				write(streamOnly)
				Expect(persist.SetAuthority(writer.Config{
					Authorities: []control.Authority{200},
				})).To(Succeed())
				write(persist)
			},
		),
	)
	It(
		"Should deliver every stored frame once and in order",
		func(ctx SpecContext) {
			data := create(ctx, "mixed_data", telem.Int64T)
			keys := channel.Keys{data}
			out := stream(ctx, keys)
			w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
				Keys:           keys,
				Start:          10 * telem.SecondTS,
				ControlSubject: testSubject,
			}))
			const n = 50
			for i := range telem.TimeStamp(n) {
				Expect(w.Write(frame.NewMulti(
					channel.Keys{w.Clocks[data], data},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10 + i), telem.NewSeriesV(int64(i)),
					},
				))).To(BeTrue())
			}
			for i := range int64(n) {
				var res framer.StreamerResponse
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				Expect(res.Frame.Get(data).Series[0]).To(
					MatchSeriesDataV(i),
				)
				Expect(res.Frame.Get(data).Series[0].Alignment).To(Equal(
					res.Frame.Get(w.Clocks[data]).Series[0].Alignment,
				))
				Expect(
					res.Frame.Get(data).Series[0].Alignment.SampleIndex(),
				).To(Equal(uint32(i)))
			}
			Consistently(out.Outlet()).ShouldNot(Receive())
			Expect(w.Close()).To(Succeed())
		},
	)
})
