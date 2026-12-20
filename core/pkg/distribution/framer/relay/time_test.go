// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package relay_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Time", func() {
	var (
		node  testutil.Node
		index channel.Channel
		data  channel.Channel
		both  channel.Keys
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		index = MustSucceed(node.CreateChannels(ctx, []channel.Channel{{
			Name:     "time_index",
			IsIndex:  true,
			DataType: telem.TimestampT,
		}}))[0]
		data = MustSucceed(node.CreateChannels(ctx, []channel.Channel{{
			Name:       "time_data",
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		}}))[0]
		both = channel.Keys{index.Key(), data.Key()}
	})

	// stream opens a streamer on cfg and waits for its open ack.
	stream := func(
		cfg relay.StreamerConfig,
	) (confluence.Inlet[relay.Request], confluence.Outlet[relay.Response]) {
		GinkgoHelper()
		cfg.SendOpenAck = new(true)
		s := MustSucceed(node.Framer.NewStreamer(cfg))
		sCtx, cancel := signal.Isolated()
		req, res := confluencetestutil.Attach(s, 10)
		s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		DeferCleanup(func() {
			req.Close()
			cancel()
			confluence.Drain(res)
		})
		var ack relay.Response
		Eventually(res.Outlet()).Should(Receive(&ack))
		Expect(ack.Frame.Empty()).To(BeTrue())
		return req, res
	}

	// write writes the stamps and the values to index and data through w, each on the
	// clock of index, as the service writer stamps them.
	write := func(w *writer.Writer, stamps telem.Series) {
		GinkgoHelper()
		values := telem.NewSeriesV[float32](make([]float32, stamps.Len())...)
		stamps.Clock, values.Clock = uint32(index.Key()), uint32(index.Key())
		Expect(w.Write(frame.NewMulti(both, []telem.Series{stamps, values}))).
			To(BeTrue())
	}

	// receive returns the next frame that res sends.
	receive := func(res confluence.Outlet[relay.Response]) frame.Frame {
		GinkgoHelper()
		var r relay.Response
		Eventually(res.Outlet()).Should(Receive(&r))
		return r.Frame
	}

	It("Should send the time of a data channel that the streamer requests alone", func(
		ctx SpecContext,
	) {
		_, res := stream(relay.StreamerConfig{Keys: channel.Keys{data.Key()}})
		w := MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
			Keys:           both,
			Start:          10 * telem.SecondTS,
			ControlSubject: testSubject,
		}))
		write(w, telem.NewSeriesSecondsTSV(10, 11, 12))
		fr := receive(res)
		Expect(fr.KeysSlice()).To(ConsistOf(index.Key(), data.Key()))
		stamps := fr.Get(index.Key()).Series[0]
		values := fr.Get(data.Key()).Series[0]
		Expect(stamps.Data).To(Equal(telem.NewSeriesSecondsTSV(10, 11, 12).Data))
		Expect(stamps.Clock).To(Equal(uint32(index.Key())))
		Expect(values.Clock).To(Equal(uint32(index.Key())))
		Expect(stamps.AlignmentBounds()).To(Equal(values.AlignmentBounds()))
	})

	It("Should send no time for an untimed channel", func(ctx SpecContext) {
		_, res := stream(relay.StreamerConfig{
			Keys:        channel.Keys{data.Key()},
			UntimedKeys: channel.Keys{data.Key()},
		})
		w := MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
			Keys:           both,
			Start:          10 * telem.SecondTS,
			ControlSubject: testSubject,
		}))
		write(w, telem.NewSeriesSecondsTSV(10, 11))
		Expect(receive(res).KeysSlice()).To(Equal([]channel.Key{data.Key()}))
	})

	It("Should send the time once when the streamer also requests the index", func(
		ctx SpecContext,
	) {
		_, res := stream(relay.StreamerConfig{Keys: both})
		w := MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
			Keys:           both,
			Start:          10 * telem.SecondTS,
			ControlSubject: testSubject,
		}))
		write(w, telem.NewSeriesSecondsTSV(10, 11))
		Expect(receive(res).KeysSlice()).To(ConsistOf(index.Key(), data.Key()))
	})

	It("Should send time once a request clears the untimed keys", func(
		ctx SpecContext,
	) {
		req, res := stream(relay.StreamerConfig{
			Keys:        channel.Keys{data.Key()},
			UntimedKeys: channel.Keys{data.Key()},
		})
		req.Inlet() <- relay.Request{Keys: channel.Keys{data.Key()}, AckRequested: true}
		var ack relay.Response
		Eventually(res.Outlet()).Should(Receive(&ack))
		Expect(ack.Ack).To(BeTrue())
		w := MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
			Keys:           both,
			Start:          10 * telem.SecondTS,
			ControlSubject: testSubject,
		}))
		write(w, telem.NewSeriesSecondsTSV(10, 11))
		Expect(receive(res).KeysSlice()).To(ConsistOf(index.Key(), data.Key()))
	})

	It("Should send no time once a request marks the channel untimed", func(
		ctx SpecContext,
	) {
		req, res := stream(relay.StreamerConfig{Keys: channel.Keys{data.Key()}})
		req.Inlet() <- relay.Request{
			Keys:         channel.Keys{data.Key()},
			UntimedKeys:  channel.Keys{data.Key()},
			AckRequested: true,
		}
		var ack relay.Response
		Eventually(res.Outlet()).Should(Receive(&ack))
		Expect(ack.Ack).To(BeTrue())
		w := MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
			Keys:           both,
			Start:          10 * telem.SecondTS,
			ControlSubject: testSubject,
		}))
		write(w, telem.NewSeriesSecondsTSV(10, 11))
		Expect(receive(res).KeysSlice()).To(Equal([]channel.Key{data.Key()}))
	})

	It("Should never send time with no data beside it", func(ctx SpecContext) {
		_, res := stream(relay.StreamerConfig{Keys: channel.Keys{data.Key()}})
		indexOnly := MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
			Keys:           channel.Keys{index.Key()},
			Start:          10 * telem.SecondTS,
			ControlSubject: testSubject,
		}))
		stamps := telem.NewSeriesSecondsTSV(10, 11)
		stamps.Clock = uint32(index.Key())
		Expect(indexOnly.Write(frame.NewUnary(index.Key(), stamps))).To(BeTrue())
		Expect(indexOnly.Close()).To(Succeed())
		w := MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
			Keys:           both,
			Start:          20 * telem.SecondTS,
			ControlSubject: testSubject,
		}))
		write(w, telem.NewSeriesSecondsTSV(20, 21))
		fr := receive(res)
		Expect(fr.KeysSlice()).To(ConsistOf(index.Key(), data.Key()))
		Expect(fr.Get(index.Key()).Series[0].Data).
			To(Equal(telem.NewSeriesSecondsTSV(20, 21).Data))
	})

	It("Should send the time of a data channel after a control handoff", func(
		ctx SpecContext,
	) {
		_, res := stream(relay.StreamerConfig{Keys: channel.Keys{data.Key()}})
		first := MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
			Keys:           both,
			Start:          10 * telem.SecondTS,
			Authorities:    []control.Authority{100},
			ControlSubject: control.Subject{Name: "first", Key: "first"},
		}))
		write(first, telem.NewSeriesSecondsTSV(10, 11))
		Expect(receive(res).KeysSlice()).To(ConsistOf(index.Key(), data.Key()))
		second := MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
			Keys:           both,
			Start:          20 * telem.SecondTS,
			Authorities:    []control.Authority{200},
			ControlSubject: control.Subject{Name: "second", Key: "second"},
		}))
		write(second, telem.NewSeriesSecondsTSV(20, 21))
		fr := receive(res)
		Expect(fr.KeysSlice()).To(ConsistOf(index.Key(), data.Key()))
		Expect(fr.Get(index.Key()).Series[0].Data).
			To(Equal(telem.NewSeriesSecondsTSV(20, 21).Data))
	})

	It("Should send the time of a data channel beside a key that storage does not hold",
		func(ctx SpecContext) {
			unknown := channel.NewKey(data.Key().Lease(), 0xFFFFD)
			_, res := stream(relay.StreamerConfig{
				Keys: channel.Keys{unknown, data.Key()},
			})
			w := MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
				Keys:           both,
				Start:          10 * telem.SecondTS,
				ControlSubject: testSubject,
			}))
			write(w, telem.NewSeriesSecondsTSV(10, 11))
			Expect(receive(res).KeysSlice()).To(ConsistOf(index.Key(), data.Key()))
		},
	)

	Describe("Values written before their stamps", func() {
		// open opens a writer of keys that does not close itself. Its writes are
		// synchronous, so each one reaches storage before the spec goes on.
		open := func(ctx SpecContext, keys ...channel.Key) *writer.Writer {
			GinkgoHelper()
			return MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
				Keys:           keys,
				Start:          10 * telem.SecondTS,
				ControlSubject: testSubject,
				Sync:           new(true),
			}))
		}
		// writeValues writes values to data through w with no stamps.
		writeValues := func(w *writer.Writer, values ...float32) {
			GinkgoHelper()
			s := telem.NewSeriesV(values...)
			s.Clock = uint32(index.Key())
			Expect(w.Write(frame.NewUnary(data.Key(), s))).To(BeTrue())
		}
		// writeStamps writes stamps to index through w.
		writeStamps := func(w *writer.Writer, stamps ...telem.TimeStamp) {
			GinkgoHelper()
			s := telem.NewSeriesSecondsTSV(stamps...)
			s.Clock = uint32(index.Key())
			Expect(w.Write(frame.NewUnary(index.Key(), s))).To(BeTrue())
		}
		// read returns the values of data that storage holds in bounds, and their
		// stamps.
		read := func(
			ctx SpecContext,
			bounds telem.TimeRange,
		) (values []float32, stamps []telem.TimeStamp) {
			GinkgoHelper()
			it := MustSucceed(node.Framer.OpenIterator(ctx, iterator.Config{
				Keys:   channel.Keys{data.Key()},
				Bounds: bounds,
			}))
			for ok := it.SeekFirst() && it.Next(iterator.AutoSpan); ok; ok = it.Next(
				iterator.AutoSpan,
			) {
				fr := it.Value()
				for _, s := range fr.Get(data.Key()).Series {
					for i := range s.Len() {
						values = append(values, s.ValueAt[float32](int(i)))
					}
				}
				for _, s := range fr.Get(index.Key()).Series {
					for i := range s.Len() {
						stamps = append(stamps, s.ValueAt[telem.TimeStamp](int(i)))
					}
				}
			}
			Expect(it.Close()).To(Succeed())
			return values, stamps
		}

		// mark writes a value at 20s, after every value that a spec writes before it.
		mark := func(ctx SpecContext) {
			GinkgoHelper()
			w := MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
				Keys:           both,
				Start:          20 * telem.SecondTS,
				ControlSubject: testSubject,
			}))
			stamps := telem.NewSeriesSecondsTSV(20)
			stamps.Clock = uint32(index.Key())
			marker := telem.NewSeriesV[float32](markValue)
			marker.Clock = uint32(index.Key())
			Expect(w.Write(frame.NewMulti(both, []telem.Series{stamps, marker}))).
				To(BeTrue())
		}
		// sentUntilMark returns the values of data that res sends before the value of
		// mark. Each series of them must name the index as its clock, have an
		// alignment of the leading domain, and get no stamps from res.
		sentUntilMark := func(res confluence.Outlet[relay.Response]) []float32 {
			GinkgoHelper()
			var (
				sent    []float32
				early   []telem.AlignmentBounds
				stamped []telem.AlignmentBounds
				marked  bool
			)
			for !marked {
				fr := receive(res)
				for _, s := range fr.Get(index.Key()).Series {
					stamped = append(stamped, s.AlignmentBounds())
				}
				for _, s := range fr.Get(data.Key()).Series {
					Expect(s.Clock).To(Equal(uint32(index.Key())))
					if s.Len() == 1 && s.ValueAt[float32](0) == markValue {
						marked = true
						continue
					}
					Expect(s.Alignment.DomainIndex()).
						To(BeNumerically(">=", telem.LeadingDomain))
					early = append(early, s.AlignmentBounds())
					for i := range s.Len() {
						sent = append(sent, s.ValueAt[float32](int(i)))
					}
				}
			}
			for _, e := range early {
				for _, st := range stamped {
					Expect(st.Lower < e.Upper && st.Upper > e.Lower).To(
						BeFalse(),
						"stamps at %v cover values at %v",
						st,
						e,
					)
				}
			}
			return sent
		}

		It("Should send each value once, and store each value at its stamp", func(
			ctx SpecContext,
		) {
			_, res := stream(relay.StreamerConfig{Keys: channel.Keys{data.Key()}})
			dw := open(ctx, data.Key())
			writeValues(dw, 1, 2, 3, 4, 5)
			iw := open(ctx, index.Key())
			writeStamps(iw, 10, 11, 12, 13, 14)
			_, authorized := MustSucceed2(iw.Commit())
			Expect(authorized).To(BeTrue())
			_, authorized = MustSucceed2(dw.Commit())
			Expect(authorized).To(BeTrue())
			Expect(dw.Close()).To(Succeed())
			Expect(iw.Close()).To(Succeed())
			mark(ctx)
			Expect(sentUntilMark(res)).To(Equal([]float32{1, 2, 3, 4, 5}))
			values, stored := read(ctx, telem.TimeRange{
				Start: 10 * telem.SecondTS,
				End:   15 * telem.SecondTS,
			})
			Expect(values).To(Equal([]float32{1, 2, 3, 4, 5}))
			Expect(stored).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS,
				11 * telem.SecondTS,
				12 * telem.SecondTS,
				13 * telem.SecondTS,
				14 * telem.SecondTS,
			}))
		})

		It("Should return the count of the values on Close when the data writer "+
			"closes before their stamps", func(ctx SpecContext) {
			_, res := stream(relay.StreamerConfig{Keys: channel.Keys{data.Key()}})
			dw := open(ctx, data.Key())
			writeValues(dw, 1, 2, 3, 4, 5)
			Expect(dw.Close()).To(SatisfyAll(
				MatchError(cesium.ErrSamplesDropped),
				MatchError(ContainSubstring("count 5")),
			))
			iw := open(ctx, index.Key())
			writeStamps(iw, 10, 11, 12, 13, 14)
			Expect(iw.Close()).To(Succeed())
			mark(ctx)
			sentUntilMark(res)
			Expect(read(ctx, telem.TimeRange{
				Start: 10 * telem.SecondTS,
				End:   15 * telem.SecondTS,
			})).To(BeEmpty())
		})
	})

	DescribeTable(
		"Should keep a repeated clock only beside a kept series that names it",
		func(keys, untimed channel.Keys, want []channel.Key) {
			writes := confluence.NewStream[relay.Response](10)
			r := MustSucceed(relay.Open(relay.Config{Writes: writes}))
			StartRun(r.Run)
			s := MustSucceed(r.NewStreamer(relay.StreamerConfig{
				Keys:        keys,
				UntimedKeys: untimed,
				SendOpenAck: new(true),
			}))
			sCtx, cancel := signal.Isolated()
			req, res := confluencetestutil.Attach(s, 10)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			DeferCleanup(func() {
				req.Close()
				cancel()
				confluence.Drain(res)
			})
			Eventually(res.Outlet()).Should(Receive())
			written := func(stamps ...telem.TimeStamp) frame.Frame {
				values := telem.NewSeriesV(make([]int64, len(stamps))...)
				values.Clock = uint32(repeatClock)
				return frame.NewMulti(
					channel.Keys{repeatData, repeatClock},
					[]telem.Series{values, telem.NewSeriesSecondsTSV(stamps...)},
				)
			}
			writes.Inlet() <- relay.Response{
				Frame:   written(10, 11),
				Repeats: channel.Keys{repeatClock},
			}
			// A frame after the repeat shows that the streamer sent all it kept.
			writes.Inlet() <- relay.Response{Frame: written(12)}
			if len(want) > 0 {
				Expect(receive(res).KeysSlice()).To(Equal(want))
			}
			Expect(receive(res).Get(repeatClock).Series).
				To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(12))))
		},
		Entry("not for the clock alone", channel.Keys{repeatClock}, nil, nil),
		Entry(
			"beside the data",
			channel.Keys{repeatClock, repeatData},
			nil,
			[]channel.Key{repeatData, repeatClock},
		),
		Entry(
			"for the data alone",
			channel.Keys{repeatData},
			nil,
			[]channel.Key{repeatData, repeatClock},
		),
		Entry(
			"not beside untimed data",
			channel.Keys{repeatClock, repeatData},
			channel.Keys{repeatData},
			[]channel.Key{repeatData},
		),
	)
})

var (
	repeatClock = channel.NewKey(node.KeyFree, 1)
	repeatData  = channel.NewKey(node.KeyFree, 2)
)

// markValue is the value of the frame that ends the values that a spec collects.
const markValue float32 = 99
