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
		node        testutil.Node
		data, other channel.Key
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		chs := MustSucceed(node.CreateChannels(ctx, []channel.Channel{
			{Name: "time_data", DataType: telem.Float32T},
			{Name: "time_other", DataType: telem.Float32T},
		}))
		data, other = chs[0].Key(), chs[1].Key()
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

	// open opens a writer of keys that starts at 10 seconds.
	open := func(ctx SpecContext, keys ...channel.Key) *writer.Writer {
		GinkgoHelper()
		return MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
			Keys:           keys,
			Start:          10 * telem.SecondTS,
			ControlSubject: testSubject,
		}))
	}

	// write writes a zero to each of keys at each of stamps through w.
	write := func(w *writer.Writer, stamps telem.Series, keys ...channel.Key) {
		GinkgoHelper()
		fr := frame.NewUnary(w.Clocks[keys[0]], stamps)
		for _, key := range keys {
			fr = fr.Append(key, telem.MakeSeries(telem.Float32T, int(stamps.Len())))
		}
		Expect(w.Write(fr)).To(BeTrue())
	}

	// receive returns the next frame that res sends.
	receive := func(res confluence.Outlet[relay.Response]) frame.Frame {
		GinkgoHelper()
		var r relay.Response
		Eventually(res.Outlet()).Should(Receive(&r))
		return r.Frame
	}

	It("Should send the time of a channel that the streamer requests", func(
		ctx SpecContext,
	) {
		_, res := stream(relay.StreamerConfig{Keys: channel.Keys{data}})
		w := open(ctx, data)
		clock := w.Clocks[data]
		write(w, telem.NewSeriesSecondsTSV(10, 11, 12), data)
		fr := receive(res)
		Expect(fr.KeysSlice()).To(ConsistOf(clock, data))
		stamps := fr.Get(clock).Series[0]
		values := fr.Get(data).Series[0]
		Expect(stamps.Data).To(Equal(telem.NewSeriesSecondsTSV(10, 11, 12).Data))
		Expect(stamps.Clock).To(Equal(uint32(clock)))
		Expect(values.Clock).To(Equal(uint32(clock)))
		Expect(stamps.AlignmentBounds()).To(Equal(values.AlignmentBounds()))
	})

	It("Should send no time for an untimed channel", func(ctx SpecContext) {
		_, res := stream(relay.StreamerConfig{
			Keys:        channel.Keys{data},
			UntimedKeys: channel.Keys{data},
		})
		w := open(ctx, data)
		write(w, telem.NewSeriesSecondsTSV(10, 11), data)
		Expect(receive(res).KeysSlice()).To(Equal([]channel.Key{data}))
	})

	It("Should send the time once beside two channels on one clock", func(
		ctx SpecContext,
	) {
		_, res := stream(relay.StreamerConfig{Keys: channel.Keys{data, other}})
		w := open(ctx, data, other)
		write(w, telem.NewSeriesSecondsTSV(10, 11), data, other)
		Expect(receive(res).KeysSlice()).To(ConsistOf(w.Clocks[data], data, other))
	})

	It("Should send time once a request clears the untimed keys", func(
		ctx SpecContext,
	) {
		req, res := stream(relay.StreamerConfig{
			Keys:        channel.Keys{data},
			UntimedKeys: channel.Keys{data},
		})
		req.Inlet() <- relay.Request{Keys: channel.Keys{data}, AckRequested: true}
		var ack relay.Response
		Eventually(res.Outlet()).Should(Receive(&ack))
		Expect(ack.Ack).To(BeTrue())
		w := open(ctx, data)
		write(w, telem.NewSeriesSecondsTSV(10, 11), data)
		Expect(receive(res).KeysSlice()).To(ConsistOf(w.Clocks[data], data))
	})

	It("Should send no time once a request marks the channel untimed", func(
		ctx SpecContext,
	) {
		req, res := stream(relay.StreamerConfig{Keys: channel.Keys{data}})
		req.Inlet() <- relay.Request{
			Keys:         channel.Keys{data},
			UntimedKeys:  channel.Keys{data},
			AckRequested: true,
		}
		var ack relay.Response
		Eventually(res.Outlet()).Should(Receive(&ack))
		Expect(ack.Ack).To(BeTrue())
		w := open(ctx, data)
		write(w, telem.NewSeriesSecondsTSV(10, 11), data)
		Expect(receive(res).KeysSlice()).To(Equal([]channel.Key{data}))
	})

	It("Should never send time with no data beside it", func(ctx SpecContext) {
		_, res := stream(relay.StreamerConfig{Keys: channel.Keys{data}})
		w := open(ctx, data, other)
		write(w, telem.NewSeriesSecondsTSV(10, 11), other)
		write(w, telem.NewSeriesSecondsTSV(20, 21), data)
		fr := receive(res)
		Expect(fr.KeysSlice()).To(ConsistOf(w.Clocks[data], data))
		Expect(fr.Get(w.Clocks[data]).Series).To(ConsistOf(
			MatchSeriesData(telem.NewSeriesSecondsTSV(20, 21)),
		))
	})

	It("Should send the time of a channel after a control handoff", func(
		ctx SpecContext,
	) {
		_, res := stream(relay.StreamerConfig{Keys: channel.Keys{data}})
		openAs := func(
			name string,
			start telem.TimeStamp,
			authority control.Authority,
		) *writer.Writer {
			GinkgoHelper()
			return MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
				Keys:           channel.Keys{data},
				Start:          start,
				Authorities:    []control.Authority{authority},
				ControlSubject: control.Subject{Name: name, Key: name},
			}))
		}
		first := openAs("first", 10*telem.SecondTS, 100)
		write(first, telem.NewSeriesSecondsTSV(10, 11), data)
		Expect(receive(res).KeysSlice()).To(ConsistOf(first.Clocks[data], data))
		second := openAs("second", 20*telem.SecondTS, 200)
		Expect(second.Clocks[data]).ToNot(Equal(first.Clocks[data]))
		write(second, telem.NewSeriesSecondsTSV(20, 21), data)
		fr := receive(res)
		Expect(fr.KeysSlice()).To(ConsistOf(second.Clocks[data], data))
		Expect(fr.Get(second.Clocks[data]).Series[0].Data).
			To(Equal(telem.NewSeriesSecondsTSV(20, 21).Data))
	})

	It("Should send the time of a channel beside a key that storage does not hold",
		func(ctx SpecContext) {
			unknown := channel.NewKey(data.Lease(), 0xFFFFD)
			_, res := stream(relay.StreamerConfig{Keys: channel.Keys{unknown, data}})
			w := open(ctx, data)
			write(w, telem.NewSeriesSecondsTSV(10, 11), data)
			Expect(receive(res).KeysSlice()).To(ConsistOf(w.Clocks[data], data))
		},
	)

	Describe("Values written before their stamps", func() {
		var (
			// source is the channel whose stamps the values of data take, and sw its
			// writer, which holds a sample at 9 seconds.
			source channel.Key
			sw, dw *writer.Writer
		)
		// openSync opens a writer that does not close itself. Its writes are
		// synchronous, so each one reaches storage before the spec goes on.
		openSync := func(ctx SpecContext, cfg writer.Config) *writer.Writer {
			GinkgoHelper()
			cfg.ControlSubject, cfg.Sync = testSubject, new(true)
			return MustSucceed(node.Framer.OpenWriter(ctx, cfg))
		}
		// open opens the writer of source, then a writer of data at its stamps from 10
		// seconds on.
		open := func(ctx SpecContext) {
			GinkgoHelper()
			source = other
			sw = openSync(ctx, writer.Config{
				Keys:  channel.Keys{source},
				Start: 9 * telem.SecondTS,
			})
			write(sw, telem.NewSeriesSecondsTSV(9), source)
			MustCommit(sw)
			dw = openSync(ctx, writer.Config{
				Keys:   channel.Keys{data},
				TimeOf: source,
				Start:  10 * telem.SecondTS,
			})
		}
		// writeValues writes values to data, which have no stamps yet.
		writeValues := func(values ...float32) {
			GinkgoHelper()
			Expect(dw.Write(frame.NewUnary(data, telem.NewSeriesV(values...)))).
				To(BeTrue())
		}
		// read returns the values of data that storage holds from 10 to 15 seconds, and
		// their stamps.
		read := func(ctx SpecContext) (values []float32, stamps []telem.TimeStamp) {
			GinkgoHelper()
			it := MustSucceed(node.Framer.OpenIterator(ctx, iterator.Config{
				Keys: channel.Keys{data},
				Bounds: telem.TimeRange{
					Start: 10 * telem.SecondTS,
					End:   15 * telem.SecondTS,
				},
			}))
			for ok := it.SeekFirst() && it.Next(iterator.AutoSpan); ok; ok = it.Next(
				iterator.AutoSpan,
			) {
				fr := it.Value()
				for _, s := range fr.Get(data).Series {
					values = append(values, s.Unmarshal[float32]()...)
				}
				for _, s := range fr.Get(sw.Clocks[source]).Series {
					stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
				}
			}
			Expect(it.Close()).To(Succeed())
			return values, stamps
		}

		// mark writes a value at 20s, after every value that a spec writes before it.
		mark := func(ctx SpecContext) {
			GinkgoHelper()
			w := MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
				Keys:           channel.Keys{data},
				Start:          20 * telem.SecondTS,
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(
				channel.Keys{w.Clocks[data], data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(20),
					telem.NewSeriesV(markValue),
				},
			))).To(BeTrue())
		}
		// sentUntilMark returns the series of data and of the clock of source that res
		// sends before the value of mark. Each series of data must name that clock.
		sentUntilMark := func(
			res confluence.Outlet[relay.Response],
		) (sent, stamps []telem.Series) {
			GinkgoHelper()
			clock := sw.Clocks[source]
			for {
				fr := receive(res)
				values := fr.Get(data).Series
				if len(values) == 1 && values[0].Len() == 1 &&
					values[0].ValueAt[float32](0) == markValue {
					return sent, stamps
				}
				for _, s := range values {
					Expect(s.Clock).To(Equal(uint32(clock)))
				}
				sent = append(sent, values...)
				stamps = append(stamps, fr.Get(clock).Series...)
			}
		}
		later := telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14)

		It("Should send each value and each later stamp once, and store each value at "+
			"its stamp", func(ctx SpecContext) {
			_, res := stream(relay.StreamerConfig{Keys: channel.Keys{data}})
			open(ctx)
			writeValues(1, 2, 3, 4, 5)
			write(sw, later.DeepCopy(), source)
			MustCommit(sw)
			MustCommit(dw)
			Expect(dw.Close()).To(Succeed())
			Expect(sw.Close()).To(Succeed())
			mark(ctx)
			sent, stamps := sentUntilMark(res)
			Expect(sent).To(ConsistOf(MatchSeriesDataV[float32](1, 2, 3, 4, 5)))
			Expect(stamps).To(ConsistOf(MatchSeriesData(later)))
			Expect(stamps[0].AlignmentBounds()).To(Equal(sent[0].AlignmentBounds()))
			values, stored := read(ctx)
			Expect(values).To(Equal([]float32{1, 2, 3, 4, 5}))
			Expect(stored).To(Equal(later.Unmarshal[telem.TimeStamp]()))
		})

		It("Should return the count of the values on Close when their writer closes "+
			"before their stamps", func(ctx SpecContext) {
			_, res := stream(relay.StreamerConfig{Keys: channel.Keys{data}})
			open(ctx)
			writeValues(1, 2, 3, 4, 5)
			Expect(dw.Close()).To(SatisfyAll(
				MatchError(cesium.ErrSamplesDropped),
				MatchError(ContainSubstring("count 5")),
			))
			write(sw, later.DeepCopy(), source)
			Expect(sw.Close()).To(Succeed())
			mark(ctx)
			sent, _ := sentUntilMark(res)
			Expect(sent).To(ConsistOf(MatchSeriesDataV[float32](1, 2, 3, 4, 5)))
			Expect(read(ctx)).To(BeEmpty())
		})

		DescribeTable(
			"Should send no time of another channel for a value that waited for source",
			func(ctx SpecContext, turn string) {
				third := MustSucceed(node.CreateChannels(ctx, []channel.Channel{
					{Name: "time_third", DataType: telem.Float32T},
				}))[0].Key()
				source = other
				_, res := stream(relay.StreamerConfig{Keys: channel.Keys{source, data}})
				sw = openSync(ctx, writer.Config{
					Keys:             channel.Keys{source, third},
					Start:            10 * telem.SecondTS,
					Authorities:      []control.Authority{200},
					EnableAutoCommit: new(true),
				})
				write(sw, telem.NewSeriesSecondsTSV(10), source, third)
				if turn == "before" {
					write(sw, telem.NewSeriesSecondsTSV(11), third)
				}
				dw = openSync(ctx, writer.Config{
					Keys:             channel.Keys{data},
					TimeOf:           source,
					Start:            10 * telem.SecondTS,
					EnableAutoCommit: new(true),
				})
				writeValues(10, 13)
				if turn == "lacks" {
					holder := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
						Keys:           channel.Keys{source},
						Start:          11 * telem.SecondTS,
						ControlSubject: control.Subject{Key: "holder", Name: "holder"},
					}))
					Expect(sw.Write(frame.NewMulti(
						channel.Keys{sw.Clocks[source], source, third},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(11),
							telem.NewSeriesV[float32](11),
							telem.NewSeriesV[float32](11),
						},
					))).To(BeFalse())
					Expect(holder.Close()).To(Succeed())
				}
				write(sw, telem.NewSeriesSecondsTSV(13), source, third)
				Expect(dw.Close()).To(MatchError(cesium.ErrSamplesDropped))
				Expect(sw.Close()).To(Succeed())
				mark(ctx)
				sent, stamps := sentUntilMark(res)
				times := make(map[telem.Alignment]telem.TimeStamp)
				for _, s := range stamps {
					for i, v := range s.Unmarshal[telem.TimeStamp]() {
						times[s.Alignment.AddSamples(uint32(i))] = v
					}
				}
				for _, s := range sent {
					for i, v := range s.Unmarshal[float32]() {
						if at, ok := times[s.Alignment.AddSamples(uint32(i))]; ok {
							Expect(at).To(Equal(telem.TimeStamp(v) * telem.SecondTS))
						}
					}
				}
			},
			Entry("after a write that lacks source", "lacks"),
			Entry("after a write of only another channel before the open", "before"),
		)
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
