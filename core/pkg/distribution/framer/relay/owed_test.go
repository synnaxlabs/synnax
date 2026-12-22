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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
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

var (
	owedClock = channel.NewKey(node.KeyFree, 3)
	owedData  = channel.NewKey(node.KeyFree, 4)
	owedOther = channel.NewKey(node.KeyFree, 5)
)

var _ = Describe("Owed clocks", func() {
	var (
		writes *confluence.Stream[relay.Response]
		r      *relay.Relay
	)
	BeforeEach(func() {
		writes = confluence.NewStream[relay.Response](10)
		r = MustSucceed(relay.Open(relay.Config{Writes: writes}))
		StartRun(r.Run)
	})

	// stream opens a streamer of keys on the relay of the spec and waits for its open
	// ack.
	stream := func(
		keys, untimed channel.Keys,
	) (confluence.Inlet[relay.Request], confluence.Outlet[relay.Response]) {
		GinkgoHelper()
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
		return req, res
	}

	// values returns n samples of the data channel on the clock from alignment a.
	values := func(a telem.Alignment, n int) telem.Series {
		s := telem.NewSeriesV(make([]float32, n)...)
		s.Clock, s.Alignment = uint32(owedClock), a
		return s
	}
	// stamps returns the stamps of the clock at the seconds, from alignment a.
	stamps := func(a telem.Alignment, seconds ...telem.TimeStamp) telem.Series {
		s := telem.NewSeriesSecondsTSV(seconds...)
		s.Clock, s.Alignment = uint32(owedClock), a
		return s
	}
	// write writes the series of the data channel, when it has samples, and the stamps
	// of the clock, when they have samples, as one frame.
	write := func(data, clock telem.Series) {
		GinkgoHelper()
		var (
			keys   channel.Keys
			series []telem.Series
		)
		if data.Len() > 0 {
			keys, series = append(keys, owedData), append(series, data)
		}
		if clock.Len() > 0 {
			keys, series = append(keys, owedClock), append(series, clock)
		}
		writes.Inlet() <- relay.Response{Frame: frame.NewMulti(keys, series)}
	}
	// repeat writes the series of the data channel and the series of the clock as one
	// frame of a writer of the data alone, which streams stamps that the writer of the
	// clock streamed already.
	repeat := func(data telem.Series, clock ...telem.Series) {
		GinkgoHelper()
		fr := frame.NewUnary(owedData, data)
		for _, s := range clock {
			fr = fr.Append(owedClock, s)
		}
		writes.Inlet() <- relay.Response{Frame: fr, Repeats: channel.Keys{owedClock}}
	}
	// receive returns the next frame that res sends.
	receive := func(res confluence.Outlet[relay.Response]) frame.Frame {
		GinkgoHelper()
		var got relay.Response
		Eventually(res.Outlet()).Should(Receive(&got))
		return got.Frame
	}
	// expectMarker writes a frame of data with its stamps at 30 seconds, and expects it
	// to be the next frame that res sends, which shows that res sent nothing between.
	expectMarker := func(res confluence.Outlet[relay.Response], a telem.Alignment) {
		GinkgoHelper()
		write(values(a, 1), stamps(a, 30))
		fr := receive(res)
		Expect(fr.KeysSlice()).To(ConsistOf(owedData, owedClock))
		Expect(fr.Get(owedClock).Series).
			To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(30))))
	}
	at := telem.NewAlignment

	It("Should send the later stamps of a clock that a kept series went past", func() {
		_, res := stream(channel.Keys{owedData}, nil)
		write(values(at(1, 0), 4), stamps(at(1, 0), 10, 11))
		Expect(receive(res).KeysSlice()).To(ConsistOf(owedData, owedClock))
		write(telem.Series{}, stamps(at(1, 2), 12, 13))
		fr := receive(res)
		Expect(fr.KeysSlice()).To(Equal([]channel.Key{owedClock}))
		later := fr.Get(owedClock).Series
		Expect(later).To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(12, 13))))
		Expect(later[0].Alignment).To(Equal(at(1, 2)))
	})

	It("Should send the stamps of data that streamed with none", func() {
		_, res := stream(channel.Keys{owedData}, nil)
		write(values(at(1, 0), 2), telem.Series{})
		Expect(receive(res).KeysSlice()).To(Equal([]channel.Key{owedData}))
		write(telem.Series{}, stamps(at(1, 0), 10, 11))
		Expect(receive(res).Get(owedClock).Series).
			To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11))))
	})

	It("Should drop the stamps of a clock once they reach the owed end", func() {
		_, res := stream(channel.Keys{owedData}, nil)
		write(values(at(1, 0), 4), stamps(at(1, 0), 10, 11))
		receive(res)
		write(telem.Series{}, stamps(at(1, 2), 12, 13))
		Expect(receive(res).KeysSlice()).To(Equal([]channel.Key{owedClock}))
		write(telem.Series{}, stamps(at(1, 4), 14, 15))
		expectMarker(res, at(1, 6))
	})

	It("Should drop the stamps of a clock once they start a later domain", func() {
		_, res := stream(channel.Keys{owedData}, nil)
		write(values(at(1, 0), 4), telem.Series{})
		receive(res)
		write(telem.Series{}, stamps(at(1, 0), 10))
		Expect(receive(res).KeysSlice()).To(Equal([]channel.Key{owedClock}))
		write(telem.Series{}, stamps(at(2, 0), 20))
		write(telem.Series{}, stamps(at(1, 1), 11))
		expectMarker(res, at(2, 1))
	})

	It(
		"Should drop the stamps of a clock once the keys of the streamer change",
		func() {
			req, res := stream(channel.Keys{owedData}, nil)
			write(values(at(1, 0), 4), telem.Series{})
			receive(res)
			write(telem.Series{}, stamps(at(1, 0), 10))
			Expect(receive(res).KeysSlice()).To(Equal([]channel.Key{owedClock}))
			req.Inlet() <- relay.Request{Keys: channel.Keys{owedData}, AckRequested: true}
			Eventually(res.Outlet()).Should(Receive(HaveField("Ack", BeTrue())))
			write(telem.Series{}, stamps(at(1, 1), 11))
			expectMarker(res, at(1, 4))
		},
	)

	It("Should owe no stamps to a streamer that wants the data untimed", func() {
		_, res := stream(channel.Keys{owedData}, channel.Keys{owedData})
		write(values(at(1, 0), 4), telem.Series{})
		receive(res)
		write(telem.Series{}, stamps(at(1, 0), 10, 11, 12, 13))
		write(values(at(1, 4), 1), stamps(at(1, 4), 30))
		Expect(receive(res).KeysSlice()).To(Equal([]channel.Key{owedData}))
	})

	It("Should keep the owed stamps at the write tap when another streamer changes "+
		"its keys", func() {
		_, res := stream(channel.Keys{owedData}, nil)
		write(values(at(1, 0), 2), telem.Series{})
		receive(res)
		stream(channel.Keys{owedOther}, nil)
		write(telem.Series{}, stamps(at(1, 0), 10, 11))
		Expect(receive(res).KeysSlice()).To(Equal([]channel.Key{owedClock}))
	})

	It("Should keep the owed stamps of one streamer at the write tap when another "+
		"streamer that is owed more of the clock leaves", func() {
		_, res := stream(channel.Keys{owedData}, nil)
		req, other := stream(channel.Keys{owedOther}, nil)
		writes.Inlet() <- relay.Response{Frame: frame.NewMulti(
			channel.Keys{owedData, owedOther},
			[]telem.Series{values(at(1, 0), 2), values(at(1, 0), 4)},
		)}
		receive(res)
		receive(other)
		req.Inlet() <- relay.Request{
			Keys:         channel.Keys{channel.NewKey(node.KeyFree, 6)},
			AckRequested: true,
		}
		Eventually(other.Outlet()).Should(Receive(HaveField("Ack", BeTrue())))
		write(telem.Series{}, stamps(at(1, 0), 10, 11))
		Expect(receive(res).KeysSlice()).To(Equal([]channel.Key{owedClock}))
	})

	It("Should mark the frames of a calculation", func() {
		_, res := stream(channel.Keys{owedOther}, nil)
		writes.Inlet() <- relay.Response{
			Frame:   frame.NewUnary(owedOther, values(at(1, 0), 1)),
			Aligned: true,
		}
		Eventually(res.Outlet()).Should(Receive(HaveField("Aligned", BeTrue())))
		writes.Inlet() <- relay.Response{
			Frame: frame.NewUnary(owedOther, values(at(1, 1), 1)),
		}
		Eventually(res.Outlet()).Should(Receive(HaveField("Aligned", BeFalse())))
	})

	Describe("Repeats of owed stamps", func() {
		It("Should drop the stamps that a streamer got because it was owed them from "+
			"a repeat that comes after the clock reached the owed end", func() {
			_, res := stream(channel.Keys{owedData}, nil)
			repeat(values(at(1, 0), 5), stamps(at(1, 0), 10, 11, 12))
			Expect(receive(res).Get(owedClock).Series).
				To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12))))
			write(telem.Series{}, stamps(at(1, 3), 13, 14))
			Expect(receive(res).Get(owedClock).Series).
				To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(13, 14))))
			repeat(values(at(1, 5), 1), stamps(at(1, 3), 13, 14))
			Expect(receive(res).KeysSlice()).To(Equal([]channel.Key{owedData}))
		})

		It(
			"Should keep the stamps that a streamer got because it was owed them in the "+
				"frame of a calculation",
			func() {
				_, res := stream(channel.Keys{owedData, owedOther}, nil)
				write(values(at(1, 0), 2), telem.Series{})
				Expect(receive(res).KeysSlice()).To(Equal([]channel.Key{owedData}))
				write(telem.Series{}, stamps(at(1, 0), 10, 11))
				Expect(receive(res).KeysSlice()).To(Equal([]channel.Key{owedClock}))
				writes.Inlet() <- relay.Response{
					Frame: frame.NewMulti(
						channel.Keys{owedOther, owedClock},
						[]telem.Series{values(at(1, 0), 2), stamps(at(1, 0), 10, 11)},
					),
					Repeats: channel.Keys{owedClock},
					Aligned: true,
				}
				calculated := receive(res)
				Expect(calculated.KeysSlice()).To(ConsistOf(owedOther, owedClock))
				Expect(calculated.Get(owedClock).Series).
					To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11))))
				// A writer of data alone still repeats no stamp that the streamer got.
				repeat(values(at(1, 2), 1), stamps(at(1, 0), 10, 11))
				Expect(receive(res).KeysSlice()).To(Equal([]channel.Key{owedData}))
			},
		)

		It("Should keep the stamps of a repeat that the streamer did not get", func() {
			_, res := stream(channel.Keys{owedData}, nil)
			write(telem.Series{}, stamps(at(1, 0), 4))
			write(values(at(1, 0), 2), telem.Series{})
			Expect(receive(res).KeysSlice()).To(Equal([]channel.Key{owedData}))
			write(telem.Series{}, stamps(at(1, 1), 5))
			Expect(receive(res).Get(owedClock).Series).
				To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(5))))
			repeat(values(at(1, 2), 1), stamps(at(1, 0), 4, 5))
			got := receive(res).Get(owedClock).Series
			Expect(got).To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(4))))
			Expect(got[0].Alignment).To(Equal(at(1, 0)))
			Expect(got[0].TimeRange).To(Equal(telem.TimeRange{
				Start: 4 * telem.SecondTS,
				End:   4*telem.SecondTS + 1,
			}))
		})

		It("Should send each stamp once when a repeat holds stamps that the streamer "+
			"got because it was owed them beside stamps that it did not get", func() {
			_, res := stream(channel.Keys{owedData}, nil)
			var got []telem.TimeStamp
			collect := func(fr frame.Frame) {
				for _, s := range fr.Get(owedClock).Series {
					got = append(got, s.Unmarshal[telem.TimeStamp]()...)
				}
			}
			repeat(values(at(1, 0), 5), stamps(at(1, 0), 10))
			collect(receive(res))
			write(telem.Series{}, stamps(at(1, 1), 11, 12))
			collect(receive(res))
			write(telem.Series{}, stamps(at(1, 3), 13))
			collect(receive(res))
			write(telem.Series{}, stamps(at(1, 4), 14))
			collect(receive(res))
			write(telem.Series{}, stamps(at(1, 5), 15))
			repeat(
				values(at(1, 5), 1),
				stamps(at(1, 1), 11, 12),
				stamps(at(1, 3), 13, 14),
				stamps(at(1, 5), 15),
			)
			last := receive(res)
			Expect(last.Get(owedData).Series).To(HaveLen(1))
			collect(last)
			Expect(got).To(Equal(telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15).
				Unmarshal[telem.TimeStamp]()))
		})

		It("Should keep the stamps of a repeat before and after the stamps that the "+
			"streamer got", func() {
			_, res := stream(channel.Keys{owedData}, nil)
			write(values(at(1, 0), 5), telem.Series{})
			receive(res)
			write(telem.Series{}, stamps(at(1, 2), 12))
			Expect(receive(res).Get(owedClock).Series).
				To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(12))))
			repeat(values(at(1, 5), 1), stamps(at(1, 0), 10, 11, 12, 13, 14))
			got := receive(res).Get(owedClock).Series
			Expect(got).To(HaveLen(2))
			Expect(got[0]).To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11)))
			Expect(got[0].Alignment).To(Equal(at(1, 0)))
			Expect(got[1]).To(MatchSeriesData(telem.NewSeriesSecondsTSV(13, 14)))
			Expect(got[1].Alignment).To(Equal(at(1, 3)))
		})

		It("Should keep the stamps of a repeat once the relay drops the frame that "+
			"sent them to the streamer", func() {
			writes = confluence.NewStream[relay.Response](10)
			r = MustSucceed(relay.Open(relay.Config{
				Writes:             writes,
				StreamerBufferSize: 1,
			}))
			StartRun(r.Run)
			s := MustSucceed(r.NewStreamer(relay.StreamerConfig{
				Keys:        channel.Keys{owedData},
				SendOpenAck: new(true),
			}))
			sCtx, cancel := signal.Isolated()
			req, res := confluencetestutil.Attach(s, 1)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			DeferCleanup(func() {
				req.Close()
				cancel()
				confluence.Drain(res)
			})
			// The open ack fills the outlet, so the streamer takes at most one frame
			// from its buffer of one, and the relay drops the frames after them.
			Eventually(func() int { return len(res.Outlet()) }).Should(Equal(1))
			write(values(at(1, 0), 2), telem.Series{})
			for range 8 {
				write(values(at(1, 0), 1), telem.Series{})
			}
			write(telem.Series{}, stamps(at(1, 0), 10, 11))
			Eventually(res.Outlet()).Should(Receive())
			// A full buffer can drop a repeat too, so each poll writes it again.
			var got []telem.TimeStamp
			Eventually(func(g Gomega) {
				repeat(values(at(1, 2), 1), stamps(at(1, 0), 10, 11))
				var next relay.Response
				g.Expect(res.Outlet()).To(Receive(&next))
				for _, st := range next.Frame.Get(owedClock).Series {
					got = append(got, st.Unmarshal[telem.TimeStamp]()...)
				}
				g.Expect(next.Frame.Get(owedData).Series).
					To(ContainElement(HaveField("Alignment", at(1, 2))))
			}).Should(Succeed())
			Expect(got).To(ContainElements(10*telem.SecondTS, 11*telem.SecondTS))
		})

		It("Should keep the stamps of a repeat once the keys of the streamer change",
			func() {
				req, res := stream(channel.Keys{owedData}, nil)
				write(values(at(1, 0), 2), telem.Series{})
				receive(res)
				write(telem.Series{}, stamps(at(1, 0), 10, 11))
				Expect(receive(res).KeysSlice()).To(Equal([]channel.Key{owedClock}))
				req.Inlet() <- relay.Request{
					Keys:         channel.Keys{owedData},
					AckRequested: true,
				}
				Eventually(res.Outlet()).Should(Receive(HaveField("Ack", BeTrue())))
				repeat(values(at(1, 2), 1), stamps(at(1, 0), 10, 11))
				Expect(receive(res).Get(owedClock).Series).
					To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11))))
			},
		)
	})

	Describe("End to end", func() {
		var (
			host       testutil.Node
			idx, data  channel.Channel
			openWriter func(
				ctx SpecContext,
				name string,
				key channel.Key,
				autoCommit bool,
			) *writer.Writer
		)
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
				{Name: "owed_time", IsIndex: true, DataType: telem.TimestampT},
			}))[0]
			data = MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
				Name:       "owed_value",
				DataType:   telem.Int64T,
				LocalIndex: idx.LocalKey,
			}}))[0]
			openWriter = func(
				ctx SpecContext,
				name string,
				key channel.Key,
				autoCommit bool,
			) *writer.Writer {
				GinkgoHelper()
				return MustOpen(host.Framer.OpenWriter(ctx, writer.Config{
					Keys:             channel.Keys{key},
					Start:            10 * telem.SecondTS,
					Sync:             new(true),
					EnableAutoCommit: new(autoCommit),
					ControlSubject:   control.Subject{Key: name, Name: name},
				}))
			}
		})
		// client opens a streamer of keys, and returns a function that encodes the next
		// frame that the streamer sends, as the Core does for a client, and returns the
		// frame that the client decodes.
		client := func(ctx SpecContext, keys channel.Keys) func() frame.Frame {
			GinkgoHelper()
			s := MustSucceed(host.Framer.NewStreamer(relay.StreamerConfig{
				Keys:        keys,
				SendOpenAck: new(true),
			}))
			sCtx, cancel := signal.WithCancel(ctx)
			_, res := confluencetestutil.Attach(s, 10)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			DeferCleanup(func() {
				cancel()
				Expect(sCtx.Wait()).To(Or(Succeed(), MatchError(context.Canceled)))
			})
			Eventually(res.Outlet()).Should(Receive())
			dataTypes := make([]telem.DataType, len(keys))
			for i, k := range keys {
				dataTypes[i] = telem.Int64T
				if k == idx.Key() {
					dataTypes[i] = telem.TimestampT
				}
			}
			enc, dec := codec.NewStatic(
				keys,
				dataTypes,
			), codec.NewStatic(
				keys,
				dataTypes,
			)
			return func() frame.Frame {
				GinkgoHelper()
				var got relay.Response
				Eventually(res.Outlet()).Should(Receive(&got))
				return MustSucceed(dec.Decode(MustSucceed(enc.Encode(ctx, got.Frame))))
			}
		}
		// clockAt and values set the clock of each series as the service writer does
		// before a write reaches the relay.
		clockAt := func(seconds ...telem.TimeStamp) frame.Frame {
			s := telem.NewSeriesSecondsTSV(seconds...)
			s.Clock = uint32(idx.Key())
			return frame.NewUnary(idx.Key(), s)
		}
		values := func(v ...int64) frame.Frame {
			s := telem.NewSeriesV(v...)
			s.Clock = uint32(idx.Key())
			return frame.NewUnary(data.Key(), s)
		}
		secondsAt := func(seconds ...telem.TimeStamp) types.GomegaMatcher {
			return MatchSeriesData(telem.NewSeriesSecondsTSV(seconds...))
		}

		It("Should encode the later stamps of data ahead of its clock for a client "+
			"that streams the data alone", func(ctx SpecContext) {
			next := client(ctx, channel.Keys{data.Key()})
			clock := openWriter(ctx, "clock", idx.Key(), true)
			Expect(clock.Write(clockAt(10, 11, 12))).To(BeTrue())
			w := openWriter(ctx, "data", data.Key(), true)
			Expect(w.Write(values(1, 2, 3, 4, 5))).To(BeTrue())
			first := next()
			Expect(first.Get(data.Key()).Series).
				To(ConsistOf(MatchSeriesDataV[int64](1, 2, 3, 4, 5)))
			Expect(first.Get(idx.Key()).Series).To(ConsistOf(secondsAt(10, 11, 12)))
			Expect(clock.Write(clockAt(13, 14))).To(BeTrue())
			rest := next()
			Expect(rest.KeysSlice()).To(Equal([]channel.Key{idx.Key()}))
			stamps := rest.Get(idx.Key()).Series
			Expect(stamps).To(ConsistOf(secondsAt(13, 14)))
			Expect(stamps[0].Alignment).
				To(Equal(first.Get(data.Key()).Series[0].Alignment.AddSamples(3)))
		})

		It("Should encode each later stamp of data ahead of its clock once for a "+
			"client that streams the data alone", func(ctx SpecContext) {
			next := client(ctx, channel.Keys{data.Key()})
			clock := openWriter(ctx, "clock", idx.Key(), true)
			Expect(clock.Write(clockAt(10, 11, 12))).To(BeTrue())
			w := openWriter(ctx, "data", data.Key(), true)
			Expect(w.Write(values(1, 2, 3, 4, 5))).To(BeTrue())
			Expect(next().Get(idx.Key()).Series).To(ConsistOf(secondsAt(10, 11, 12)))
			Expect(clock.Write(clockAt(13, 14))).To(BeTrue())
			Expect(next().Get(idx.Key()).Series).To(ConsistOf(secondsAt(13, 14)))
			Expect(w.Write(values(6))).To(BeTrue())
			fr := next()
			Expect(fr.KeysSlice()).To(Equal([]channel.Key{data.Key()}))
			Expect(fr.Get(data.Key()).Series).To(ConsistOf(MatchSeriesDataV[int64](6)))
			Expect(clock.Write(clockAt(15))).To(BeTrue())
			fr = next()
			Expect(fr.KeysSlice()).To(Equal([]channel.Key{idx.Key()}))
			Expect(fr.Get(idx.Key()).Series).To(ConsistOf(secondsAt(15)))
		})

		It("Should send the stamps of a write of data ahead of its clock at the next "+
			"write of the data, once the clock commits them", func(ctx SpecContext) {
			next := client(ctx, channel.Keys{data.Key()})
			clock := openWriter(ctx, "clock", idx.Key(), false)
			Expect(clock.Write(clockAt(10, 11, 12))).To(BeTrue())
			w := openWriter(ctx, "data", data.Key(), true)
			Expect(w.Write(values(1, 2))).To(BeTrue())
			first := next()
			Expect(first.KeysSlice()).To(Equal([]channel.Key{data.Key()}))
			Expect(first.Get(data.Key()).Series).
				To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
			MustCommit(clock)
			Expect(w.Write(values(3))).To(BeTrue())
			second := next()
			Expect(second.Get(data.Key()).Series).
				To(ConsistOf(MatchSeriesDataV[int64](3)))
			stamps := second.Get(idx.Key()).Series
			Expect(stamps).To(ConsistOf(secondsAt(10, 11, 12)))
			Expect(stamps[0].Alignment).
				To(Equal(first.Get(data.Key()).Series[0].Alignment))
		})

		It("Should send a client of the clock no repeat of the stamps that a write of "+
			"data sends once the clock commits them", func(ctx SpecContext) {
			next := client(ctx, channel.Keys{idx.Key()})
			clock := openWriter(ctx, "clock", idx.Key(), false)
			Expect(clock.Write(clockAt(10, 11, 12))).To(BeTrue())
			Expect(next().Get(idx.Key()).Series).To(ConsistOf(secondsAt(10, 11, 12)))
			w := openWriter(ctx, "data", data.Key(), true)
			Expect(w.Write(values(1, 2))).To(BeTrue())
			MustCommit(clock)
			Expect(w.Write(values(3))).To(BeTrue())
			Expect(clock.Write(clockAt(13))).To(BeTrue())
			fr := next()
			Expect(fr.KeysSlice()).To(Equal([]channel.Key{idx.Key()}))
			Expect(fr.Get(idx.Key()).Series).To(ConsistOf(secondsAt(13)))
		})

		It("Should send the stamps of data that is three writes of its clock behind",
			func(ctx SpecContext) {
				next := client(ctx, channel.Keys{data.Key()})
				clock := openWriter(ctx, "clock", idx.Key(), false)
				Expect(clock.Write(clockAt(10))).To(BeTrue())
				Expect(clock.Write(clockAt(11))).To(BeTrue())
				Expect(clock.Write(clockAt(12))).To(BeTrue())
				w := openWriter(ctx, "data", data.Key(), true)
				Expect(w.Write(values(1, 2, 3))).To(BeTrue())
				first := next()
				Expect(first.KeysSlice()).To(Equal([]channel.Key{data.Key()}))
				aligned := first.Get(data.Key()).Series[0].Alignment
				MustCommit(clock)
				Expect(w.Write(values(4))).To(BeTrue())
				second := next()
				Expect(second.Get(data.Key()).Series).
					To(ConsistOf(MatchSeriesDataV[int64](4)))
				stamps := second.Get(idx.Key()).Series
				Expect(stamps).To(ConsistOf(secondsAt(10, 11, 12)))
				Expect(stamps[0].Alignment).To(Equal(aligned))
				Expect(clock.Write(clockAt(13))).To(BeTrue())
				third := next()
				Expect(third.KeysSlice()).To(Equal([]channel.Key{idx.Key()}))
				later := third.Get(idx.Key()).Series
				Expect(later).To(ConsistOf(secondsAt(13)))
				Expect(later[0].Alignment).To(Equal(aligned.AddSamples(3)))
				// The cleanup closes the data writer first, so stamp 13 of value 4 must
				// be stored before it.
				MustCommit(clock)
			},
		)
	})
})
