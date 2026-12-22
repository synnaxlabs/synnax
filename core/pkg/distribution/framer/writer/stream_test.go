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
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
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
	It(
		"Should stamp streamed series with the index series' time range",
		func(ctx SpecContext) {
			idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{
				{Name: "noether", IsIndex: true, DataType: telem.TimestampT},
			}))[0]
			data := MustSucceed(host.CreateChannels(ctx, []channel.Channel{
				{
					Name:       "germain",
					DataType:   telem.Float32T,
					LocalIndex: idx.LocalKey,
				},
			}))[0]
			keys := channel.Keys{idx.Key(), data.Key()}
			out := stream(ctx, keys)
			w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
				Keys:           keys,
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV[float32](1, 2, 3),
			}))).To(BeTrue())
			var res framer.StreamerResponse
			Eventually(ctx, out.Outlet()).Should(Receive(&res))
			expected := (10 * telem.SecondTS).Range(12*telem.SecondTS + 1)
			Expect(res.Frame.Get(idx.Key()).Series[0].TimeRange).To(Equal(expected))
			Expect(res.Frame.Get(data.Key()).Series[0].TimeRange).To(Equal(expected))
			Expect(w.Close()).To(Succeed())
		},
	)
	It(
		"Should leave series unstamped when the frame does not carry the index",
		func(ctx SpecContext) {
			idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{
				{Name: "franklin", IsIndex: true, DataType: telem.TimestampT},
			}))[0]
			data := MustSucceed(host.CreateChannels(ctx, []channel.Channel{
				{
					Name:       "meitner",
					DataType:   telem.Float32T,
					LocalIndex: idx.LocalKey,
				},
			}))[0]
			idxW := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
				Keys:           channel.Keys{idx.Key()},
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
				ControlSubject: testSubject,
			}))
			Expect(idxW.Write(frame.NewUnary(
				idx.Key(),
				telem.NewSeriesSecondsTSV(10, 11, 12),
			))).To(BeTrue())
			MustCommit(idxW)
			Expect(idxW.Close()).To(Succeed())
			out := stream(ctx, channel.Keys{data.Key()})
			w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
				Keys:           channel.Keys{data.Key()},
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewUnary(
				data.Key(),
				telem.NewSeriesV[float32](1, 2, 3),
			))).To(BeTrue())
			var res framer.StreamerResponse
			Eventually(ctx, out.Outlet()).Should(Receive(&res))
			Expect(res.Frame.Get(data.Key()).Series[0].TimeRange).To(
				Equal(telem.TimeRangeZero),
			)
			Expect(w.Close()).To(Succeed())
		},
	)
	Describe("Stamps of data written without its index", func() {
		var idx, data channel.Channel
		BeforeEach(func(ctx SpecContext) {
			st := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
				InMemory: new(true),
			}))
			DeferCleanup(
				func(ctx SpecContext) { Expect(st.Close(ctx)).To(Succeed()) },
			)
			DeferCleanup(StartRun(st.Run))
			host = testutil.NewNode(ctx, distribution.LayerConfig{Storage: st})
			idx = MustSucceed(host.CreateChannels(ctx, []channel.Channel{
				{Name: "curie", IsIndex: true, DataType: telem.TimestampT},
			}))[0]
			data = MustSucceed(host.CreateChannels(ctx, []channel.Channel{
				{Name: "hopper", DataType: telem.Int64T, LocalIndex: idx.LocalKey},
			}))[0]
		})
		// open opens a writer of name on keys from 10 seconds.
		open := func(ctx SpecContext, name string, keys ...channel.Key) *writer.Writer {
			GinkgoHelper()
			return MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
				Keys:           keys,
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
				ControlSubject: control.Subject{Key: name, Name: name},
			}))
		}
		clockAt := func(seconds ...telem.TimeStamp) frame.Frame {
			return frame.NewUnary(idx.Key(), telem.NewSeriesSecondsTSV(seconds...))
		}
		values := func(key channel.Key, v ...int64) frame.Frame {
			return frame.NewUnary(key, telem.NewSeriesV(v...))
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
			clock := open(ctx, "clock", idx.Key())
			Expect(clock.Write(clockAt(10, 11, 12))).To(BeTrue())
			MustCommit(clock)
			Expect(clock.Close()).To(Succeed())
			out := stream(ctx, channel.Keys{idx.Key(), data.Key()})
			w := open(ctx, "data", data.Key())
			Expect(w.Write(values(data.Key(), 1, 2, 3))).To(BeTrue())
			fr := receive(out)
			written := fr.Get(data.Key()).Series
			Expect(written).To(ConsistOf(MatchSeriesDataV[int64](1, 2, 3)))
			stamps := fr.Get(idx.Key()).Series
			Expect(stamps).To(ConsistOf(secondsAt(10, 11, 12)))
			Expect(stamps[0].Alignment).To(Equal(written[0].Alignment))
			Expect(w.Close()).To(Succeed())
		})

		It("Should stream only the stamped prefix of data ahead of a live writer of "+
			"the index, whose own frame streams the rest", func(ctx SpecContext) {
			out := stream(ctx, channel.Keys{idx.Key(), data.Key()})
			clock := open(ctx, "clock", idx.Key())
			Expect(clock.Write(clockAt(10, 11, 12))).To(BeTrue())
			first := receive(out).Get(idx.Key()).Series
			Expect(first).To(ConsistOf(secondsAt(10, 11, 12)))
			w := open(ctx, "data", data.Key())
			Expect(w.Write(values(data.Key(), 1, 2, 3, 4, 5))).To(BeTrue())
			fr := receive(out)
			written := fr.Get(data.Key()).Series
			Expect(written).To(ConsistOf(MatchSeriesDataV[int64](1, 2, 3, 4, 5)))
			Expect(written[0].Alignment).To(Equal(first[0].Alignment))
			repeat := fr.Get(idx.Key()).Series
			Expect(repeat).To(ConsistOf(secondsAt(10, 11, 12)))
			Expect(repeat[0].Alignment).To(Equal(first[0].Alignment))
			Expect(clock.Write(clockAt(13, 14))).To(BeTrue())
			rest := receive(out).Get(idx.Key()).Series
			Expect(rest).To(ConsistOf(secondsAt(13, 14)))
			Expect(rest[0].Alignment).To(Equal(first[0].Alignment.AddSamples(3)))
			Expect(w.Close()).To(Succeed())
			Expect(clock.Close()).To(Succeed())
		})

		Describe("A streamer of the index", func() {
			var sensor, derived channel.Channel
			BeforeEach(func(ctx SpecContext) {
				sensor = MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:       "lovelace",
					DataType:   telem.Int64T,
					LocalIndex: idx.LocalKey,
				}}))[0]
				derived = data
			})
			// write writes the stamps at 10, 11, and 12 seconds with the sensor, then
			// the derived values on them from another writer.
			write := func(ctx SpecContext) {
				GinkgoHelper()
				clock := open(ctx, "clock", idx.Key(), sensor.Key())
				DeferCleanup(func() { Expect(clock.Close()).To(Succeed()) })
				Expect(clock.Write(frame.NewMulti(
					channel.Keys{idx.Key(), sensor.Key()},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10, 11, 12),
						telem.NewSeriesV[int64](7, 8, 9),
					},
				))).To(BeTrue())
				w := open(ctx, "derived", derived.Key())
				Expect(w.Write(values(derived.Key(), 1, 2, 3))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
			}

			It("Should get each stamp once when it streams the index alone", func(
				ctx SpecContext,
			) {
				out := stream(ctx, channel.Keys{idx.Key()})
				write(ctx)
				fr := receive(out)
				Expect(fr.KeysSlice()).To(Equal([]channel.Key{idx.Key()}))
				Expect(fr.Get(idx.Key()).Series).To(ConsistOf(secondsAt(10, 11, 12)))
				Consistently(out.Outlet()).ShouldNot(Receive())
			})

			It("Should get each stamp once beside the data of the writer of the index",
				func(ctx SpecContext) {
					out := stream(ctx, channel.Keys{idx.Key(), sensor.Key()})
					write(ctx)
					fr := receive(out)
					Expect(fr.Get(idx.Key()).Series).
						To(ConsistOf(secondsAt(10, 11, 12)))
					Expect(fr.Get(sensor.Key()).Series).
						To(ConsistOf(MatchSeriesDataV[int64](7, 8, 9)))
					Consistently(out.Outlet()).ShouldNot(Receive())
				})

			It("Should get the stamps again beside the data written without the index",
				func(ctx SpecContext) {
					out := stream(ctx, channel.Keys{idx.Key(), derived.Key()})
					write(ctx)
					Expect(receive(out).Get(idx.Key()).Series).
						To(ConsistOf(secondsAt(10, 11, 12)))
					fr := receive(out)
					written := fr.Get(derived.Key()).Series
					Expect(written).To(ConsistOf(MatchSeriesDataV[int64](1, 2, 3)))
					repeat := fr.Get(idx.Key()).Series
					Expect(repeat).To(ConsistOf(secondsAt(10, 11, 12)))
					Expect(repeat[0].Alignment).To(Equal(written[0].Alignment))
				})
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
		"Should stream each sample of a clock at its own alignment across control "+
			"handoffs between a stream-only writer and a writer that stores",
		func(
			ctx SpecContext,
			frames int,
			handoffs func(
				open func(writer.Mode, control.Authority) *writer.Writer,
				write func(*writer.Writer),
			),
		) {
			idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{
				{Name: "handoff_time", IsIndex: true, DataType: telem.TimestampT},
			}))[0]
			data := MustSucceed(host.CreateChannels(ctx, []channel.Channel{
				{
					Name:       "handoff_data",
					DataType:   telem.Int64T,
					LocalIndex: idx.LocalKey,
				},
			}))[0]
			keys := channel.Keys{idx.Key(), data.Key()}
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
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(next, next+1, next+2),
					telem.NewSeriesV(int64(next), int64(next+1), int64(next+2)),
				}))).To(BeTrue())
				next += 3
			}
			handoffs(open, write)
			streamed := make([]telem.AlignmentBounds, 0, frames)
			for i := range frames {
				var res framer.StreamerResponse
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				b := res.Frame.Get(idx.Key()).Series[0].AlignmentBounds()
				Expect(res.Frame.Get(data.Key()).Series[0].Alignment).To(Equal(b.Lower))
				for j, p := range streamed {
					Expect(b.Lower < p.Upper && p.Lower < b.Upper).To(
						BeFalse(),
						"frame %d at %v repeats the alignments of frame %d at %v",
						i, b, j, p,
					)
				}
				streamed = append(streamed, b)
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
			idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{
				{Name: "mixed_time", IsIndex: true, DataType: telem.TimestampT},
			}))[0]
			data := MustSucceed(host.CreateChannels(ctx, []channel.Channel{
				{
					Name:       "mixed_data",
					DataType:   telem.Int64T,
					LocalIndex: idx.LocalKey,
				},
			}))[0]
			keys := channel.Keys{idx.Key(), data.Key()}
			out := stream(ctx, keys)
			w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
				Keys:           keys,
				Start:          10 * telem.SecondTS,
				ControlSubject: testSubject,
			}))
			const n = 50
			for i := range telem.TimeStamp(n) {
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(10 + i),
					telem.NewSeriesV(int64(i)),
				}))).To(BeTrue())
			}
			for i := range int64(n) {
				var res framer.StreamerResponse
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				Expect(res.Frame.Get(data.Key()).Series[0]).To(
					MatchSeriesDataV(i),
				)
				Expect(res.Frame.Get(data.Key()).Series[0].Alignment).To(Equal(
					res.Frame.Get(idx.Key()).Series[0].Alignment,
				))
				Expect(
					res.Frame.Get(data.Key()).Series[0].Alignment.SampleIndex(),
				).To(Equal(uint32(i)))
			}
			Consistently(out.Outlet()).ShouldNot(Receive())
			Expect(w.Close()).To(Succeed())
		},
	)
})
