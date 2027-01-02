// Copyright 2027 Synnax Labs, Inc.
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
	"io"
	"maps"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/reduce"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/writer"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/slot"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	clock  uint32 = 900
	clock2 uint32 = 901
)

// firstPSI is the key that a channel gives to psi as its first unit.
const firstPSI = 7483

// copyTo returns the copy with key of an int64 channel that keeps one sample of each
// slot of seconds, or every sample for zero.
func copyTo(key channel.Key, seconds int64) writer.Copy {
	return writer.Copy{
		Key:      key,
		DataType: telem.Int64T,
		Slot:     slot.Slot(seconds * int64(telem.Second)),
	}
}

var _ = Describe("Writer", func() {
	var (
		here             = channel.Keys{1, 2}
		copies           channel.Keys
		cfg              writer.Config
		skipped, storedF []late.Fill
		refused          []late.Fill
		answers          []writer.Response
		held             map[channel.Key]writer.Hold
		// asked holds what GiveUnits got.
		asked []map[channel.Key]uint16
	)
	BeforeEach(func(ctx SpecContext) {
		copies = other.CreateChannels(ctx, len(here))
		skipped, storedF, refused, answers = nil, nil, nil, nil
		held = make(map[channel.Key]writer.Hold)
		asked = nil
		cfg = writer.Config{
			Stream: func(
				ctx context.Context,
				path string,
				codec xhttp.Codec,
			) (freighter.ClientStream[writer.Request, writer.Response], error) {
				return other.Client.Stream[writer.Request, writer.Response](
					ctx, path, "", codec,
				)
			},
			Copies: map[channel.Key]writer.Copy{
				1: copyTo(copies[0], 0), 2: copyTo(copies[1], 0),
			},
			Groups: []channel.Keys{here},
			GiveUnits: func(_ context.Context, units map[channel.Key]uint16) error {
				asked = append(asked, maps.Clone(units))
				return nil
			},
			Name:    "Copy of Core A",
			Mode:    framer.WriterModePersistStream,
			OnSkip:  func(fills []late.Fill) { skipped = append(skipped, fills...) },
			OnStore: func(fills []late.Fill) { storedF = append(storedF, fills...) },
			OnRefuse: func(res writer.Response, fills []late.Fill) {
				refused = append(refused, fills...)
				answers = append(answers, res)
			},
			OnHold: func(keys channel.Keys, h writer.Hold) {
				for _, key := range keys {
					held[key] = h
				}
			},
		}
	})
	open := func(ctx context.Context, from telem.TimeStamp) *writer.Writer {
		GinkgoHelper()
		at := from * telem.SecondTS
		return MustSucceed(writer.Open(
			ctx, cfg, map[channel.Key]telem.TimeStamp{1: at, 2: at},
		))
	}
	// frame returns the samples of keys here from alignment first of a domain on, one
	// at each of seconds, whose number is its value.
	frame := func(
		clock, domain, first uint32,
		keys channel.Keys,
		seconds ...telem.TimeStamp,
	) framer.Frame {
		place := func(s telem.Series) telem.Series {
			s.Clock, s.Alignment = clock, telem.NewAlignment(domain, first)
			return s
		}
		fr := framer.Frame{}.Append(
			channel.Key(clock), place(telem.NewSeriesSecondsTSV(seconds...)),
		)
		for _, key := range keys {
			fr = fr.Append(key, place(telem.NewSeries(lo.Map(
				seconds, func(s telem.TimeStamp, _ int) int64 { return int64(s) },
			))))
		}
		return fr
	}
	span := func(key channel.Key, start, last telem.TimeStamp) late.Fill {
		return late.Fill{Channel: key, TimeRange: telem.TimeRange{
			Start: start * telem.SecondTS, End: last*telem.SecondTS + 1,
		}}
	}
	seconds := func(start, last telem.TimeStamp) telem.TimeRange {
		return span(1, start, last).TimeRange
	}
	// commit commits w and gives it answers up to the one of the commit.
	commit := func(w *writer.Writer) {
		GinkgoHelper()
		Expect(w.Commit()).To(Succeed())
		for {
			var res writer.Response
			Eventually(w.Answers()).Should(Receive(&res))
			w.Answer(res)
			if res.Command == framer.WriterCommandCommit {
				return
			}
		}
	}

	holds := func(from, next telem.TimeStamp) {
		GinkgoHelper()
		h := writer.Hold{From: from, Next: next}
		Expect(held).To(Equal(map[channel.Key]writer.Hold{1: h, 2: h}))
	}

	It("Should store the samples of a live writer, and say which it stored", func(
		ctx SpecContext,
	) {
		w := open(ctx, 10)
		Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11))).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 4, 2, here, 12))).To(Succeed())
		Expect(w.Unanswered()).To(Equal([]late.Fill{span(1, 10, 12), span(2, 10, 12)}))
		commit(w)
		Expect(storedF).To(Equal([]late.Fill{span(1, 10, 12), span(2, 10, 12)}))
		Expect(w.Unanswered()).To(BeEmpty())
		Expect(w.Close()).To(Succeed())
		for _, key := range copies {
			Expect(other.Stored(ctx, key)).To(Equal([]int64{10, 11, 12}))
			Expect(other.Held(ctx, key)).To(Equal([]telem.TimeRange{
				seconds(10, 12),
			}))
		}
		Expect(skipped).To(BeEmpty())
		Expect(refused).To(BeEmpty())
	})

	DescribeTable("Should leave the time between two domains here free there",
		func(ctx SpecContext, mode framer.WriterMode) {
			cfg.Mode = mode
			w := open(ctx, 10)
			Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11, 12))).To(Succeed())
			Expect(w.Write(ctx, frame(clock, 5, 0, here, 16, 17))).To(Succeed())
			commit(w)
			Expect(other.Held(ctx, copies[0])).To(Equal([]telem.TimeRange{
				seconds(10, 12),
				seconds(16, 17),
			}))
			cfg.Mode = framer.WriterModePersistOnly
			behind := open(ctx, 13)
			Expect(behind.Write(ctx, frame(clock, 6, 0, here, 13, 14, 15))).
				To(Succeed())
			Expect(behind.Close()).To(Succeed())
			Expect(w.Write(ctx, frame(clock, 5, 2, here, 18))).To(Succeed())
			Expect(w.Close()).To(Succeed())
			for _, key := range copies {
				Expect(other.Stored(ctx, key)).To(Equal(
					[]int64{10, 11, 12, 13, 14, 15, 16, 17, 18},
				))
			}
			Expect(refused).To(BeEmpty())
		},
		Entry("for live samples", framer.WriterModePersistStream),
		Entry("for a late span", framer.WriterModePersistOnly),
	)

	It("Should begin a domain there after a break", func(ctx SpecContext) {
		cfg.Mode = framer.WriterModePersistOnly
		w := open(ctx, 10)
		Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11))).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 4, 2, here, 12))).To(Succeed())
		w.Break()
		Expect(w.Write(ctx, frame(clock, 4, 3, here, 16))).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 4, 4, here, 17))).To(Succeed())
		Expect(w.Close()).To(Succeed())
		for _, key := range copies {
			Expect(other.Held(ctx, key)).To(Equal([]telem.TimeRange{
				seconds(10, 12), seconds(16, 17),
			}))
		}
	})

	It("Should end more domains in one write than a link has room for answers", func(
		ctx SpecContext,
	) {
		// A Writer that takes no answers while it writes stops after about 4000 ends.
		const clocks, domains = 20, 300
		coreA, coreB := testutil.Serve(ctx, "Core A"), testutil.Serve(ctx, "Core B")
		session := MustSucceed(coreA.Link.Session(
			ctx, coreA.LinkTo(ctx, coreB, "Core B"),
		))
		DeferCleanup(session.Close)
		cfg.Stream = session.Stream[writer.Request, writer.Response]
		copies = coreB.CreateChannels(ctx, clocks)
		cfg.Copies, cfg.Groups = make(map[channel.Key]writer.Copy), nil
		from := make(map[channel.Key]telem.TimeStamp)
		for i := range clocks {
			key := channel.Key(i + 1)
			cfg.Copies[key] = copyTo(copies[i], 1)
			cfg.Groups = append(cfg.Groups, channel.Keys{key})
			from[key] = 0
		}
		var (
			fr     framer.Frame
			values = make([]int64, 0, domains)
		)
		for d := range uint32(domains) {
			second := telem.TimeStamp(d + 1)
			values = append(values, int64(second))
			for i := range uint32(clocks) {
				one := frame(clock+i, d, 0, channel.Keys{channel.Key(i + 1)}, second)
				for j, key := range one.RawKeys() {
					fr = fr.Append(key, one.RawSeriesAt(j))
				}
			}
		}
		w := MustSucceed(writer.Open(ctx, cfg, from))
		Expect(w.Write(ctx, fr)).To(Succeed())
		Expect(w.Close()).To(Succeed())
		for _, key := range copies {
			Expect(coreB.Stored(ctx, key)).To(Equal(values))
		}
	}, SpecTimeout(time.Minute))

	It("Should give the span of samples that never came, and leave it free there",
		func(ctx SpecContext) {
			w := open(ctx, 5)
			Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11))).To(Succeed())
			Expect(skipped).To(ConsistOf(
				late.Fill{Channel: 1, TimeRange: (5 * telem.SecondTS).
					Range(10 * telem.SecondTS)},
				late.Fill{Channel: 2, TimeRange: (5 * telem.SecondTS).
					Range(10 * telem.SecondTS)},
			))
			skipped = nil
			Expect(w.Write(ctx, frame(clock, 4, 5, here, 15))).To(Succeed())
			Expect(skipped).To(ConsistOf(
				late.Fill{Channel: 1, TimeRange: (11*telem.SecondTS + 1).
					Range(15 * telem.SecondTS)},
				late.Fill{Channel: 2, TimeRange: (11*telem.SecondTS + 1).
					Range(15 * telem.SecondTS)},
			))
			Expect(w.Close()).To(Succeed())
			Expect(other.Held(ctx, copies[0])).To(Equal([]telem.TimeRange{
				seconds(10, 11),
				seconds(15, 15),
			}))
		})

	It("Should give the span of samples older than the ones it wrote", func(
		ctx SpecContext,
	) {
		w := open(ctx, 10)
		Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11))).To(Succeed())
		Expect(w.Write(ctx, frame(clock2, 5, 0, here, 8, 9))).To(Succeed())
		Expect(skipped).To(ConsistOf(span(1, 8, 9), span(2, 8, 9)))
		Expect(w.Close()).To(Succeed())
		Expect(other.Stored(ctx, copies[0])).To(Equal([]int64{10, 11}))
	})

	It("Should give each time once when one channel handled more than the other", func(
		ctx SpecContext,
	) {
		w := open(ctx, 10)
		w.Skip(map[channel.Key]telem.TimeStamp{2: 11*telem.SecondTS + 1})
		skipped = nil
		Expect(w.Write(ctx, frame(clock, 4, 0, here, 11))).To(Succeed())
		Expect(skipped).To(ConsistOf(span(1, 10, 11), span(2, 11, 11)))
		skipped = nil
		Expect(w.Write(ctx, frame(clock, 4, 1, here, 12))).To(Succeed())
		after := (11*telem.SecondTS + 1).Range(12 * telem.SecondTS)
		Expect(skipped).To(ConsistOf(
			late.Fill{Channel: 1, TimeRange: after},
			late.Fill{Channel: 2, TimeRange: after},
		))
		Expect(w.Close()).To(Succeed())
	})

	It("Should keep the first sample of each slot", func(ctx SpecContext) {
		cfg.Copies[1], cfg.Copies[2] = copyTo(copies[0], 3), copyTo(copies[1], 3)
		w := open(ctx, 10)
		Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11))).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 4, 2, here, 12, 13))).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 4, 4, here, 14))).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 4, 5, here, 16, 17, 18, 19, 22))).To(Succeed())
		// A new domain does not begin a new slot.
		Expect(w.Write(ctx, frame(clock, 5, 0, here, 23, 24))).To(Succeed())
		commit(w)
		Expect(storedF).To(Equal([]late.Fill{span(1, 10, 24), span(2, 10, 24)}))
		Expect(w.Close()).To(Succeed())
		Expect(other.Stored(ctx, copies[0])).
			To(Equal([]int64{10, 12, 16, 18, 22, 24}))
	})

	It("Should send every sample of a channel that is slower than its slots", func(
		ctx SpecContext,
	) {
		cfg.Copies[1], cfg.Copies[2] = copyTo(copies[0], 3), copyTo(copies[1], 3)
		w := open(ctx, 10)
		Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 14, 19, 22))).To(Succeed())
		Expect(w.Close()).To(Succeed())
		Expect(other.Stored(ctx, copies[0])).To(Equal([]int64{10, 14, 19, 22}))
	})

	It("Should send no second sample of a slot that the copy has one of", func(
		ctx SpecContext,
	) {
		served := copyTo(copies[0], 3)
		served.Served = 15 * telem.SecondTS
		cfg.Copies[1], cfg.Copies[2] = served, copyTo(copies[1], 3)
		cfg.Groups = []channel.Keys{{1}, {2}}
		w := open(ctx, 13)
		Expect(w.Write(ctx, frame(clock, 4, 0, here, 13, 14, 15, 16))).To(Succeed())
		By("Keeping that after it opens again for another data type")
		text := frame(clock, 4, 4, here, 17, 18)
		for i, key := range text.RawKeys() {
			if key == 2 {
				s := text.RawSeriesAt(i)
				s.DataType, s.Data = telem.StringT, telem.NewSeriesV("a", "b").Data
				text.SetRawSeriesAt(i, s)
			}
		}
		Expect(w.Write(ctx, text)).To(Succeed())
		Expect(w.Close()).To(Succeed())
		Expect(other.Stored(ctx, copies[0])).To(Equal([]int64{15, 18}))
		Expect(other.Held(ctx, copies[1])).To(HaveLen(2))
	})

	It("Should keep other samples for each channel of a clock", func(ctx SpecContext) {
		cfg.Copies[2] = copyTo(copies[1], 3)
		w := open(ctx, 10)
		Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11))).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 4, 2, here, 12))).To(Succeed())
		// No sample of the second channel stays in this frame.
		Expect(w.Write(ctx, frame(clock, 4, 3, here, 13, 14))).To(Succeed())
		By("Ending the domain of both copies, also when the next frame keeps no sample")
		Expect(w.Write(ctx, frame(clock, 5, 0, here, 21))).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 6, 0, here, 22))).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 6, 1, here, 23, 24))).To(Succeed())
		commit(w)
		Expect(w.Close()).To(Succeed())
		Expect(other.Stored(ctx, copies[0])).
			To(Equal([]int64{10, 11, 12, 13, 14, 21, 22, 23, 24}))
		Expect(other.Stored(ctx, copies[1])).To(Equal([]int64{10, 12, 21, 24}))
		Expect(other.Held(ctx, copies[0])).To(HaveLen(3))
		Expect(other.Held(ctx, copies[1])).To(HaveLen(3))
	})

	It("Should take a frame with some of the channels of a clock", func(
		ctx SpecContext,
	) {
		w := open(ctx, 10)
		Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11))).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 4, 2, channel.Keys{1}, 12))).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 4, 3, here, 13))).To(Succeed())
		Expect(w.Close()).To(Succeed())
		Expect(other.Stored(ctx, copies[0])).To(Equal([]int64{10, 11, 12, 13}))
		Expect(other.Stored(ctx, copies[1])).To(Equal([]int64{10, 11, 13}))
		Expect(refused).To(BeEmpty())
	})

	It("Should leave out a channel that a frame excludes", func(ctx SpecContext) {
		w := open(ctx, 10)
		Expect(w.Write(
			ctx, frame(clock, 4, 0, here, 10, 11).ExcludeKeys(channel.Keys{2}),
		)).To(Succeed())
		Expect(w.Close()).To(Succeed())
		Expect(storedF).To(Equal([]late.Fill{span(1, 10, 11)}))
		Expect(other.Stored(ctx, copies[0])).To(Equal([]int64{10, 11}))
		Expect(other.Stored(ctx, copies[1])).To(BeEmpty())
	})

	It("Should open one writer for many channels that share a clock", func(
		ctx SpecContext,
	) {
		const n = 1_000
		var (
			many   = make(channel.Keys, n)
			from   = make(map[channel.Key]telem.TimeStamp, n)
			opens  int
			stream = cfg.Stream
		)
		copies = other.CreateChannels(ctx, n)
		for i := range many {
			many[i] = channel.Key(i + 1_001)
			cfg.Copies[many[i]] = copyTo(copies[i], 1)
			from[many[i]] = 10 * telem.SecondTS
		}
		cfg.Groups = []channel.Keys{many}
		cfg.Stream = func(
			ctx context.Context,
			path string,
			codec xhttp.Codec,
		) (freighter.ClientStream[writer.Request, writer.Response], error) {
			opens++
			return stream(ctx, path, codec)
		}
		w := MustSucceed(writer.Open(ctx, cfg, from))
		Expect(w.Write(ctx, frame(clock, 4, 0, many, 10, 11))).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 4, 2, many, 12))).To(Succeed())
		Expect(opens).To(Equal(1))
		By("Splitting the group once for a frame with half of the channels")
		Expect(w.Write(ctx, frame(clock, 4, 3, many[:n/2], 13))).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 4, 4, many, 14))).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 4, 5, many[:n/2], 15))).To(Succeed())
		Expect(w.Close()).To(Succeed())
		Expect(opens).To(Equal(2))
		Expect(other.Stored(ctx, copies[0])).To(Equal([]int64{10, 11, 12, 13, 14, 15}))
		Expect(other.Stored(ctx, copies[n-1])).To(Equal([]int64{10, 11, 12, 14}))
		Expect(skipped).To(BeEmpty())
		Expect(refused).To(BeEmpty())
	})

	It("Should take samples of another data type", func(ctx SpecContext) {
		w := open(ctx, 10)
		Expect(w.Write(ctx, frame(clock, 4, 0, channel.Keys{1}, 10))).To(Succeed())
		fr := framer.Frame{}
		stamps := telem.NewSeriesSecondsTSV(20)
		stamps.Clock, stamps.Alignment = clock, telem.NewAlignment(5, 0)
		value := telem.NewSeriesV[float32](1.5)
		value.Clock, value.Alignment = clock, telem.NewAlignment(5, 0)
		fr = fr.Append(channel.Key(clock), stamps).Append(1, value)
		Expect(w.Write(ctx, fr)).To(Succeed())
		Expect(w.Close()).To(Succeed())
		Expect(MustSucceed(other.Channel.DataTypes(
			ctx, copies[0], telem.TimeRangeMax,
		))).To(Equal([]telem.DataType{telem.Int64T, telem.Float32T}))
	})

	It("Should store each sample in the unit that it has here", func(ctx SpecContext) {
		// Only a channel with an origin can have samples whose unit is lost.
		copied := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Int64T,
			Origin:   &channel.Origin{Core: uuid.New(), Channel: 1},
			Unit:     1,
			Units:    map[channel.UnitKey]string{1: "psi"},
		}
		Expect(other.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return other.Channel.NewWriter(tx).Create(ctx, &copied)
		})).To(Succeed())
		cfg.Copies[1] = copyTo(copied.Key(), 1)
		w := open(ctx, 10)
		for i, unit := range []uint16{0, 1, telem.UnknownUnit} {
			at := telem.NewAlignment(4, uint32(i))
			stamps := telem.NewSeriesSecondsTSV(telem.TimeStamp(10 + i))
			stamps.Clock, stamps.Alignment = clock, at
			value := telem.NewSeriesV(int64(i))
			value.Clock, value.Alignment, value.Unit = clock, at, unit
			Expect(w.Write(ctx, framer.Frame{}.
				Append(channel.Key(clock), stamps).Append(1, value))).To(Succeed())
		}
		Expect(w.Close()).To(Succeed())
		Expect(other.Stored(ctx, copied.Key())).To(HaveLen(3))
		Expect(other.Channel.StoredUnits(ctx, copied.Key(), telem.TimeRangeMax)).
			To(Equal([]channel.UnitKey{0, 1, channel.UnitKey(telem.UnknownUnit)}))
	})

	It("Should give samples from after a lost unit the unknown one", func(
		ctx SpecContext,
	) {
		copied := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Int64T,
			Origin:   &channel.Origin{Core: uuid.New(), Channel: 1},
			Unit:     1,
			Units:    map[channel.UnitKey]string{0: "bar", 1: "psi"},
		}
		Expect(other.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return other.Channel.NewWriter(tx).Create(ctx, &copied)
		})).To(Succeed())
		c := copyTo(copied.Key(), 1)
		c.Unit, c.LostUnit = telem.UnknownUnit, true
		cfg.Copies[1] = c
		w := open(ctx, 10)
		Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11))).To(Succeed())
		Expect(w.Close()).To(Succeed())
		Expect(other.Channel.StoredUnits(ctx, copied.Key(), telem.TimeRangeMax)).
			To(Equal([]channel.UnitKey{channel.UnitKey(telem.UnknownUnit)}))
		Expect(other.Channel.StoredUnits(ctx, copies[1], telem.TimeRangeMax)).
			To(Equal([]channel.UnitKey{channel.UnlabeledUnit}))
	})

	It("Should open again once for the older unit of channels with other clocks", func(
		ctx SpecContext,
	) {
		var (
			opens  int
			stream = cfg.Stream
			fr     framer.Frame
		)
		cfg.Stream = func(
			ctx context.Context,
			path string,
			codec xhttp.Codec,
		) (freighter.ClientStream[writer.Request, writer.Response], error) {
			opens++
			return stream(ctx, path, codec)
		}
		cfg.Groups = []channel.Keys{{1}, {2}}
		for i, key := range here {
			other.ApplyTo(ctx, copies[i], channel.NewSetUnitAction(
				channel.SetUnitPayload{Unit: "psi"},
			))
			c := copyTo(copies[i], 1)
			c.Unit = firstPSI
			cfg.Copies[key] = c
			own := frame(clock+uint32(i), 4, 0, channel.Keys{key}, 10, 11)
			for j, held := range own.RawKeys() {
				fr = fr.Append(held, own.RawSeriesAt(j))
			}
		}
		w := open(ctx, 10)
		Expect(w.Write(ctx, fr)).To(Succeed())
		Expect(w.Close()).To(Succeed())
		Expect(opens).To(Equal(2))
		for _, key := range copies {
			Expect(other.Stored(ctx, key)).To(Equal([]int64{10, 11}))
			Expect(other.Channel.StoredUnits(ctx, key, telem.TimeRangeMax)).
				To(Equal([]channel.UnitKey{channel.UnlabeledUnit}))
		}
	})

	It("Should give a copy the unit of new samples before it opens again", func(
		ctx SpecContext,
	) {
		give := cfg.GiveUnits
		cfg.GiveUnits = func(
			ctx context.Context,
			units map[channel.Key]uint16,
		) error {
			if units[1] == firstPSI {
				other.ApplyTo(ctx, copies[0], channel.NewSetUnitAction(
					channel.SetUnitPayload{Unit: "psi"},
				))
			}
			return give(ctx, units)
		}
		w := open(ctx, 10)
		Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11))).To(Succeed())
		var later framer.Frame
		fr := frame(clock, 4, 2, here, 12, 13)
		for i, key := range fr.RawKeys() {
			s := fr.RawSeriesAt(i)
			if key == 1 {
				s.Unit = firstPSI
			}
			later = later.Append(key, s)
		}
		Expect(w.Write(ctx, later)).To(Succeed())
		Expect(w.Close()).To(Succeed())
		Expect(asked).To(Equal([]map[channel.Key]uint16{
			{1: 0, 2: 0}, {1: firstPSI, 2: 0},
		}))
		Expect(other.Stored(ctx, copies[0])).To(Equal([]int64{10, 11, 12, 13}))
		Expect(other.Stored(ctx, copies[1])).To(Equal([]int64{10, 11, 12, 13}))
		Expect(other.Channel.StoredUnits(ctx, copies[0], telem.TimeRangeMax)).
			To(Equal([]channel.UnitKey{0, firstPSI}))
	})

	It("Should not open when a copy does not get its unit", func(ctx SpecContext) {
		errGive := errors.New("no unit")
		cfg.GiveUnits = func(context.Context, map[channel.Key]uint16) error {
			return errGive
		}
		Expect(writer.Open(ctx, cfg, map[channel.Key]telem.TimeStamp{1: 0, 2: 0})).
			Error().To(MatchError(errGive))
	})

	It("Should let the other Core give a channel a unit while it is open", func(
		ctx SpecContext,
	) {
		w := open(ctx, 10)
		other.ApplyTo(ctx, copies[0], channel.NewSetUnitAction(
			channel.SetUnitPayload{Unit: "psi"},
		))
		Expect(w.Close()).To(Succeed())
	})

	It("Should give the spans that another writer kept out, and leave them free", func(
		ctx SpecContext,
	) {
		operator := MustSucceed(other.Framer.OpenWriter(
			context.WithoutCancel(ctx),
			framer.WriterConfig{
				Keys:           copies,
				ControlSubject: control.Subject{Name: "Operator"},
				Authorities:    []control.Authority{0},
			},
		))
		w := open(ctx, 10)
		Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11))).To(Succeed())
		commit(w)
		// Of two writers with one authority, the one that opened first has control.
		Expect(operator.SetAuthority(framer.WriterConfig{
			Authorities: []control.Authority{control.AuthorityAbsolute},
		})).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 4, 2, here, 12, 13))).To(Succeed())
		commit(w)
		Expect(refused).To(Equal([]late.Fill{span(1, 12, 13), span(2, 12, 13)}))
		Expect(answers).To(HaveLen(1))
		Expect(operator.Close()).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 4, 4, here, 14))).To(Succeed())
		Expect(w.Close()).To(Succeed())
		cfg.Mode = framer.WriterModePersistOnly
		behind := open(ctx, 12)
		Expect(behind.Write(ctx, frame(clock, 4, 2, here, 12, 13))).To(Succeed())
		Expect(behind.Close()).To(Succeed())
		Expect(other.Stored(ctx, copies[0])).To(Equal([]int64{10, 11, 12, 13, 14}))
	})

	It("Should return the refusal of samples that are stored there already", func(
		ctx SpecContext,
	) {
		w := open(ctx, 10)
		Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11, 12))).To(Succeed())
		Expect(w.Close()).To(Succeed())
		cfg.Mode = framer.WriterModePersistOnly
		again := open(ctx, 11)
		Expect(again.Write(ctx, frame(clock, 4, 1, here, 11, 12))).To(Succeed())
		Expect(again.Close()).To(MatchError(cesium.ErrWriteConflict))
		Expect(again.Unanswered()).To(ContainElement(span(1, 11, 12)))
	})

	Describe("Dialed", func() {
		var (
			dialed *writer.Dialed
			opened int
		)
		BeforeEach(func() {
			stream := cfg.Stream
			opened = 0
			dialed = writer.NewDialed(func(
				ctx context.Context,
				path string,
				codec xhttp.Codec,
			) (freighter.ClientStream[writer.Request, writer.Response], error) {
				opened++
				return stream(ctx, path, codec)
			})
			DeferCleanup(dialed.Close)
			cfg.Stream = dialed.Stream
		})
		write := func(ctx context.Context, w *writer.Writer, second telem.TimeStamp) {
			GinkgoHelper()
			Expect(w.Write(ctx, frame(clock, 1, 0, here, second))).To(Succeed())
			Expect(w.Close()).To(Succeed())
		}

		It("Should give a Writer the stream that it dialed, then open others", func(
			ctx SpecContext,
		) {
			dCtx, cancel := context.WithCancel(ctx)
			Expect(dialed.Dial(dCtx)).To(Succeed())
			cancel()
			w := open(ctx, 5)
			Expect(opened).To(Equal(1))
			write(ctx, w, 5)
			w = open(ctx, 10)
			Expect(opened).To(Equal(2))
			write(ctx, w, 10)
			Expect(other.Stored(ctx, copies[0])).To(Equal([]int64{5, 10}))
		})

		It("Should end a dialed stream with the context of its Writer", func(
			ctx SpecContext,
		) {
			Expect(dialed.Dial(ctx)).To(Succeed())
			wCtx, cancel := context.WithCancel(ctx)
			w := open(wCtx, 5)
			cancel()
			Eventually(w.Answers()).Should(BeClosed())
			Expect(w.Err()).To(MatchError(context.Canceled))
		})

		It("Should return the error of a Dial that fails", func(ctx SpecContext) {
			dCtx, cancel := context.WithCancel(ctx)
			cancel()
			Expect(dialed.Dial(dCtx)).To(MatchError(context.Canceled))
		})

		It("Should end the streams that no Writer took", func(ctx SpecContext) {
			Expect(dialed.Dial(ctx)).To(Succeed())
			dialed.Close()
			Expect(opened).To(Equal(1))
			write(ctx, open(ctx, 5), 5)
			Expect(opened).To(Equal(2))
		})
	})

	Describe("Over a real link", func() {
		// linkTo makes cfg write late samples to new channels of to, over a link.
		linkTo := func(ctx context.Context, to testutil.Core) {
			GinkgoHelper()
			from := testutil.Serve(ctx, "Core A")
			session := MustSucceed(from.Link.Session(
				ctx, from.LinkTo(ctx, to, "Core B"),
			))
			DeferCleanup(session.Close)
			cfg.Stream = session.Stream[writer.Request, writer.Response]
			copies = to.CreateChannels(ctx, len(here))
			cfg.Copies = map[channel.Key]writer.Copy{
				1: copyTo(copies[0], 0), 2: copyTo(copies[1], 0),
			}
			cfg.Mode = framer.WriterModePersistOnly
		}
		// store stores a late sample at 10 s, and returns what ended its writer.
		store := func(ctx context.Context) error {
			GinkgoHelper()
			at := 10 * telem.SecondTS
			w, err := writer.Open(
				ctx, cfg, map[channel.Key]telem.TimeStamp{1: at, 2: at},
			)
			if err != nil {
				return err
			}
			err = errors.Skip(w.Write(ctx, frame(clock, 4, 0, here, 10)), io.EOF)
			return errors.Combine(err, w.Close())
		}

		It("Should tell that samples are stored there already", func(ctx SpecContext) {
			linkTo(ctx, testutil.Serve(ctx, "Core B"))
			Expect(store(ctx)).To(Succeed())
			Expect(store(ctx)).To(MatchError(cesium.ErrWriteConflict))
		})

		It("Should tell that another writer there holds the time", func(
			ctx SpecContext,
		) {
			linkTo(ctx, testutil.Serve(ctx, "Core B"))
			cfg.Mode = framer.WriterModePersistStream
			live := open(ctx, 5)
			Expect(live.Write(ctx, frame(clock2, 1, 0, here, 5))).To(Succeed())
			commit(live)
			cfg.Mode = framer.WriterModePersistOnly
			Expect(store(ctx)).To(MatchError(control.ErrHeld))
			Expect(live.Close()).To(Succeed())
		})

		It("Should tell that the disk there is full", func(ctx SpecContext) {
			to, setFree := testutil.ServeOnDisk(ctx, "Core B")
			linkTo(ctx, to)
			setFree(0)
			Expect(store(ctx)).To(MatchError(storage.ErrDiskFull))
		})
	})

	Describe("Local", func() {
		BeforeEach(func() { cfg.Stream = writer.Local(other.Framer) })

		It("Should store samples, and say which it stored", func(ctx SpecContext) {
			w := open(ctx, 0)
			Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11))).To(Succeed())
			Expect(w.Write(ctx, frame(clock, 5, 0, here, 20))).To(Succeed())
			Expect(w.TakeAnswers()).To(Succeed())
			Expect(w.Close()).To(Succeed())
			for _, key := range copies {
				Expect(other.Stored(ctx, key)).To(HaveExactElements(
					int64(10), int64(11), int64(20),
				))
				Expect(other.Held(ctx, key)).To(HaveLen(2))
			}
			Expect(w.Unanswered()).To(BeEmpty())
			Expect(refused).To(BeEmpty())
		})

		It("Should return the refusal of samples that are stored already", func(
			ctx SpecContext,
		) {
			w := open(ctx, 10)
			Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11, 12))).To(Succeed())
			Expect(w.Close()).To(Succeed())
			again := open(ctx, 11)
			Expect(errors.Skip(
				again.Write(ctx, frame(clock, 4, 1, here, 11, 12)), io.EOF,
			)).To(Succeed())
			Expect(again.Close()).To(MatchError(cesium.ErrWriteConflict))
		})

		It("Should return the refusal of a time that another writer holds", func(
			ctx SpecContext,
		) {
			live := open(ctx, 5)
			Expect(live.Write(ctx, frame(clock2, 1, 0, here, 5))).To(Succeed())
			cfg.Mode = framer.WriterModePersistOnly
			late, err := writer.Open(
				ctx, cfg, map[channel.Key]telem.TimeStamp{1: 0, 2: 0},
			)
			if err == nil {
				err = errors.Combine(
					errors.Skip(
						late.Write(ctx, frame(clock, 4, 0, here, 4, 5, 6)),
						io.EOF,
					),
					late.Close(),
				)
			}
			Expect(errors.Is(err, control.ErrHeld)).To(BeTrue())
			Expect(live.Close()).To(Succeed())
		})

		It("Should discard only what it wrote since the last commit", func(
			ctx SpecContext,
		) {
			w := open(ctx, 0)
			Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11))).To(Succeed())
			Expect(w.Commit()).To(Succeed())
			Expect(w.Write(ctx, frame(clock, 4, 2, here, 12))).To(Succeed())
			Expect(w.Discard()).To(Succeed())
			for _, key := range copies {
				Expect(other.Stored(ctx, key)).To(HaveExactElements(
					int64(10), int64(11),
				))
			}
			Expect(w.Unanswered()).To(BeEmpty())
		})

		It("Should return the error of a writer that does not open", func(
			ctx SpecContext,
		) {
			cfg.Copies = map[channel.Key]writer.Copy{1: copyTo(1<<31, 1)}
			cfg.Groups = []channel.Keys{here[:1]}
			Expect(writer.Open(
				ctx, cfg, map[channel.Key]telem.TimeStamp{1: 0},
			)).Error().To(MatchError(query.ErrNotFound))
		})
	})

	It("Should give the time up to a skip, and leave out what comes before it", func(
		ctx SpecContext,
	) {
		w := open(ctx, 5)
		w.Skip(map[channel.Key]telem.TimeStamp{1: 11 * telem.SecondTS, 2: 0})
		Expect(skipped).To(Equal([]late.Fill{{
			Channel:   1,
			TimeRange: (5 * telem.SecondTS).Range(11 * telem.SecondTS),
		}}))
		Expect(w.Positions()).To(Equal(map[channel.Key]telem.TimeStamp{
			1: 11 * telem.SecondTS, 2: 5 * telem.SecondTS,
		}))
		Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11))).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 4, 2, here, 12))).To(Succeed())
		Expect(w.Close()).To(Succeed())
		Expect(other.Stored(ctx, copies[0])).To(Equal([]int64{12}))
	})

	It("Should tell from which time on it keeps other writers off", func(
		ctx SpecContext,
	) {
		// store stores a sample at second with a writer of its own.
		store := func(second telem.TimeStamp) error {
			GinkgoHelper()
			behindCfg := cfg
			behindCfg.Mode = framer.WriterModePersistOnly
			behindCfg.OnHold = func(channel.Keys, writer.Hold) {}
			at := second * telem.SecondTS
			behind := MustSucceed(writer.Open(
				ctx, behindCfg, map[channel.Key]telem.TimeStamp{1: at, 2: at},
			))
			Expect(behind.Write(
				ctx, frame(clock2, uint32(second), 0, here, second),
			)).To(Succeed())
			return behind.Close()
		}
		w := open(ctx, 10)
		holds(telem.TimeStampMax, telem.TimeStampMax)
		Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11))).To(Succeed())
		holds(10*telem.SecondTS, 10*telem.SecondTS)
		commit(w)
		Expect(store(13)).To(MatchError(control.ErrHeld))
		Expect(w.Write(ctx, frame(clock, 5, 0, here, 16))).To(Succeed())
		holds(10*telem.SecondTS, 16*telem.SecondTS)
		commit(w)
		holds(16*telem.SecondTS, 16*telem.SecondTS)
		Expect(store(13)).To(Succeed())
		Expect(w.Close()).To(Succeed())
		Expect(other.Stored(ctx, copies[0])).To(Equal([]int64{10, 11, 13, 16}))
	})

	It("Should hold the same time after an end that the other Core refused", func(
		ctx SpecContext,
	) {
		operator := MustSucceed(other.Framer.OpenWriter(
			context.WithoutCancel(ctx),
			framer.WriterConfig{
				Keys:           copies,
				ControlSubject: control.Subject{Name: "Operator"},
				Authorities:    []control.Authority{0},
			},
		))
		w := open(ctx, 10)
		Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11))).To(Succeed())
		commit(w)
		Expect(operator.SetAuthority(framer.WriterConfig{
			Authorities: []control.Authority{control.AuthorityAbsolute},
		})).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 5, 0, here, 16))).To(Succeed())
		holds(10*telem.SecondTS, 16*telem.SecondTS)
		commit(w)
		holds(10*telem.SecondTS, 10*telem.SecondTS)
		Expect(operator.Close()).To(Succeed())
		Expect(w.Write(ctx, frame(clock, 5, 1, here, 17))).To(Succeed())
		commit(w)
		holds(17*telem.SecondTS, 17*telem.SecondTS)
		Expect(w.Close()).To(Succeed())
	})

	DescribeTable("Should not handle samples whose new writer does not open",
		func(ctx SpecContext, next func() framer.Frame) {
			var (
				down   = errors.New("the link is down")
				isDown bool
				stream = cfg.Stream
			)
			cfg.Stream = func(
				ctx context.Context,
				path string,
				codec xhttp.Codec,
			) (freighter.ClientStream[writer.Request, writer.Response], error) {
				if isDown {
					return nil, down
				}
				return stream(ctx, path, codec)
			}
			w := open(ctx, 10)
			Expect(w.Write(ctx, frame(clock, 4, 0, here, 10, 11))).To(Succeed())
			isDown = true
			Expect(w.Write(ctx, next())).To(MatchError(down))
			isDown = false
			Expect(storedF).To(Equal([]late.Fill{span(1, 10, 11), span(2, 10, 11)}))
			Expect(w.Unanswered()).To(BeEmpty())
			Expect(skipped).To(BeEmpty())
			again := MustSucceed(writer.Open(ctx, cfg, w.Positions()))
			end := 12*telem.SecondTS + 1
			again.Skip(map[channel.Key]telem.TimeStamp{1: end, 2: end})
			rest := (11*telem.SecondTS + 1).Range(end)
			Expect(skipped).To(Equal([]late.Fill{
				{Channel: 1, TimeRange: rest}, {Channel: 2, TimeRange: rest},
			}))
			Expect(again.Close()).To(Succeed())
		},
		Entry("for some of the channels of a clock", func() framer.Frame {
			return frame(clock, 4, 2, here[:1], 12)
		}),
		Entry("for another data type", func() framer.Frame {
			fr := frame(clock, 4, 2, nil, 12)
			for _, key := range here {
				value := telem.NewSeriesV[float32](1.5)
				value.Clock, value.Alignment = clock, telem.NewAlignment(4, 2)
				fr = fr.Append(key, value)
			}
			return fr
		}),
	)

	It("Should return the error of a stream that does not open", func(ctx SpecContext) {
		refusal := errors.New("the link is down")
		cfg.Stream = func(
			context.Context, string, xhttp.Codec,
		) (freighter.ClientStream[writer.Request, writer.Response], error) {
			return nil, refusal
		}
		Expect(writer.Open(ctx, cfg, map[channel.Key]telem.TimeStamp{1: 0, 2: 0})).
			Error().To(MatchError(refusal))
	})

	It("Should return an error for a frame without the time of its samples", func(
		ctx SpecContext,
	) {
		w := open(ctx, 10)
		s := telem.NewSeriesV[int64](1)
		s.Clock = clock
		Expect(w.Write(ctx, framer.Frame{}.Append(1, s))).
			To(MatchError(reduce.ErrNoTimes))
		Expect(w.Close()).To(Succeed())
	})
})
