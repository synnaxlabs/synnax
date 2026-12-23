// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	svcarc "github.com/synnaxlabs/synnax/pkg/service/arc"
	arctestutil "github.com/synnaxlabs/synnax/pkg/service/arc/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kafkav0 "github.com/synnaxlabs/synnax/pkg/service/kafka/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	taskv4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Upgrade of the index channels of a v0.62 store", func() {
	var (
		n testutil.Node
		// daqTime timed ai0 at 1 to 3 s and ai1 at 1 to 4 s. No channel has a sample
		// at its other stamps.
		daqTime, ai0, ai1 channelv1.Channel
	)
	// write stores samples of channels at stamps on the clock of daqTime, as a v0.62
	// Core did.
	write := func(ctx SpecContext, stamps telem.Series, channels ...channelv1.Channel) {
		GinkgoHelper()
		clock := uint32(daqTime.Key())
		keys := append(make([]cesium.ChannelKey, 0, 1+len(channels)), clock)
		series := append(make([]telem.Series, 0, 1+len(channels)), stamps)
		dataTypes := map[cesium.ChannelKey]telem.DataType{clock: telem.TimestampT}
		for _, ch := range channels {
			key := uint32(ch.Key())
			keys = append(keys, key)
			series = append(
				series,
				telem.MakeSeries(telem.Float32T, int(stamps.Len())),
			)
			dataTypes[key] = telem.Float32T
		}
		w := MustSucceed(n.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Types:    dataTypes,
			Clock:    clock,
			Start:    stamps.ValueAt[telem.TimeStamp](0),
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) {
		n = testutil.NewNode(ctx)
		// The virtual channels that the texts use beside the stored ones.
		storeV062(ctx, n, []string{"trig", "stamp_in"}, func(cs []channelv1.Channel) {
			cs[1].DataType = telem.TimestampT
		})
		keys := MustSucceed(n.Channel.Allocate(ctx, []distchannel.Channel{
			{Name: "daq_time"}, {Name: "ai_0"}, {Name: "ai_1"},
		}))
		stored := lo.Map(keys, func(k distchannel.Channel, _ int) channelv1.Channel {
			return channelv1.Channel{
				Name:        k.Name,
				Leaseholder: k.Leaseholder,
				LocalKey:    k.LocalKey,
				LocalIndex:  keys[0].LocalKey,
				DataType:    telem.Float32T,
			}
		})
		stored[0].DataType, stored[0].IsIndex = telem.TimestampT, true
		Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
			Set(ctx, lo.ToSlicePtr(stored)...)).To(Succeed())
		daqTime, ai0, ai1 = stored[0], stored[1], stored[2]
		write(ctx, telem.NewSeriesSecondsTSV(1, 2, 3), ai0, ai1)
		write(ctx, telem.NewSeriesSecondsTSV(4), ai1)
	})

	exists := func(ctx SpecContext, l *service.Layer, name string) bool {
		GinkgoHelper()
		return MustSucceed(l.Channel.NewRetrieve().
			Where(channel.MatchPaths(name)).
			Exists(ctx, n.DB))
	}
	// stampsAt returns the samples of the timestamp channel at path.
	stampsAt := func(
		ctx SpecContext,
		l *service.Layer,
		path string,
	) (stamps []telem.TimeStamp) {
		GinkgoHelper()
		var ch channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchPaths(path)).
			Entry(&ch).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(ch.DataType).To(Equal(telem.TimestampT))
		it := MustSucceed(l.Framer.OpenIterator(ctx, framer.IteratorConfig{
			Keys:   channel.Keys{ch.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		defer func() { Expect(it.Close()).To(Succeed()) }()
		for ok := it.SeekFirst() && it.Next(telem.TimeSpanMax); ok; ok = it.Next(
			telem.TimeSpanMax,
		) {
			for _, s := range it.Value().Get(ch.Key()).Series {
				stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
			}
		}
		return stamps
	}
	channelsOf := func(ctx SpecContext, l *service.Layer) []channel.Channel {
		GinkgoHelper()
		var channels []channel.Channel
		Expect(l.Channel.NewRetrieve().Entries(&channels).Exec(ctx, n.DB)).To(Succeed())
		return channels
	}
	// told returns the statuses of the upgrade for name.
	told := func(
		ctx context.Context,
		l *service.Layer,
		name string,
	) []status.Status[any] {
		GinkgoHelper()
		var statuses []status.Status[any]
		Expect(l.Status.NewRetrieve[any]().Entries(&statuses).Exec(ctx, n.DB)).
			To(Succeed())
		return lo.Filter(statuses, func(s status.Status[any], _ int) bool {
			return s.Name == name
		})
	}

	It("Should remove the index and keep the samples with their times", func(
		ctx SpecContext,
	) {
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(exists(ctx, l, "daq_time")).To(BeFalse())
		it := MustSucceed(l.Framer.OpenIterator(ctx, framer.IteratorConfig{
			Keys:   channel.Keys{ai0.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		defer func() { Expect(it.Close()).To(Succeed()) }()
		Expect(it.SeekFirst() && it.Next(telem.TimeSpanMax)).To(BeTrue())
		times := it.Value().Times()
		Expect(times).ToNot(BeEmpty())
		Expect(times[0].Unmarshal[telem.TimeStamp]()).To(Equal([]telem.TimeStamp{
			telem.SecondTS, 2 * telem.SecondTS, 3 * telem.SecondTS,
		}))
		Expect(exists(ctx, l, "daq_time_extra")).To(BeFalse())
		Expect(told(ctx, l, "Time channels")).To(BeEmpty())
	})

	It("Should move a text that reads the index to the time of the data channel with "+
		"the newest sample", func(ctx SpecContext) {
		key := storeArcV062(ctx, n, "daq_time -> stamp_in")
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, key)).
			To(Equal("import time\n\ntime.of(ai_1) -> stamp_in"))
		Expect(told(ctx, l, "text")).To(HaveExactElements(SatisfyAll(
			HaveField("Variant", status.VariantInfo),
			HaveField("Description", ContainSubstring(
				"It reads the time of `ai_1` in place of `daq_time`, which is gone.",
			)),
		)))
		Expect(told(ctx, l, "Time channels")).To(BeEmpty())
	})

	It("Should copy the times that no channel uses, and send the marks of a text there",
		func(ctx SpecContext) {
			write(ctx, telem.NewSeriesSecondsTSV(5, 7))
			key := storeArcV062(ctx, n, "stamp_in -> daq_time")
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, key)).To(Equal("stamp_in -> daq_time_extra"))
			Expect(stampsAt(ctx, l, "daq_time_extra")).To(Equal(
				[]telem.TimeStamp{5 * telem.SecondTS, 7 * telem.SecondTS},
			))
			Expect(told(ctx, l, "Time channels")).To(HaveExactElements(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Description", ContainSubstring(
					"`daq_time_extra` has times of `daq_time`",
				)),
			)))
		},
	)

	It("Should create the channel for the marks of a text when the store has none yet",
		func(ctx SpecContext) {
			key := storeArcV062(ctx, n, "stamp_in -> daq_time")
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, key)).To(Equal("stamp_in -> daq_time_extra"))
			Expect(stampsAt(ctx, l, "daq_time_extra")).To(BeEmpty())
			Expect(told(ctx, l, "Time channels")).To(BeEmpty())
		},
	)

	It("Should keep a text that writes the index beside its data, and name the line",
		func(ctx SpecContext) {
			const raw = "func log() {\n\tai_0 = trig\n\tdaq_time = stamp_in\n}\n" +
				"trig -> log()"
			key := storeArcV062(ctx, n, raw)
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, key)).To(Equal(raw))
			Expect(exists(ctx, l, "daq_time_extra")).To(BeFalse())
			Expect(told(ctx, l, "text")).To(HaveExactElements(SatisfyAll(
				HaveField("Variant", status.VariantError),
				HaveField("Description", SatisfyAll(
					ContainSubstring("`daq_time` is gone."),
					ContainSubstring("line 3"),
				)),
			)))
		},
	)

	It("Should keep the time channel that a function takes as a channel", func(
		ctx SpecContext,
	) {
		const raw = "func log(c chan i64 ns) {\n\tstamp_in = c\n}\n" +
			"trig -> log(c=daq_time)\ndaq_time -> stamp_in"
		key := storeArcV062(ctx, n, raw)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, key)).To(Equal("import time\n\n" +
			"func log(c chan i64 ns) {\n\tstamp_in = c\n}\n" +
			"trig -> log(c=daq_time)\ntime.of(ai_1) -> stamp_in"))
		Expect(told(ctx, l, "text")).To(HaveExactElements(SatisfyAll(
			HaveField("Variant", status.VariantInfo),
			HaveField("Description", ContainSubstring(
				"It reads `daq_time`, which now only shows the time of `ai_1`.",
			)),
		)))
		Expect(stampsAt(ctx, l, "daq_time")).To(Equal([]telem.TimeStamp{
			telem.SecondTS, 2 * telem.SecondTS, 3 * telem.SecondTS, 4 * telem.SecondTS,
		}))
		var kept channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchPaths("daq_time")).
			Entry(&kept).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(expressionOf(ctx, n, kept.Key())).To(Equal("return time.of(ai_1)"))
		StartRun(l.Arc.Run)
		arctestutil.AwaitLists(
			ctx, l.Arc, n.DB, key, HaveField("Reads", ContainElement(kept.Key())),
		)
	})

	It("Should give no channel the name that a stopped text uses", func(
		ctx SpecContext,
	) {
		reader := storeArcV062(ctx, n, "func log(c chan i64 ns) {\n\tstamp_in = c\n}\n"+
			"trig -> log(c=daq_time)")
		writer := storeArcV062(ctx, n, "func log() {\n\tai_0 = trig\n"+
			"\tdaq_time = stamp_in\n}\ntrig -> log()")
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(exists(ctx, l, "daq_time")).To(BeFalse())
		for _, key := range []svcarc.Key{reader, writer} {
			Expect(l.Arc.CompileProgram(ctx, key)).Error().
				To(MatchError(ContainSubstring("undefined symbol: daq_time")))
		}
		Expect(told(ctx, l, "text")).To(HaveExactElements(
			HaveField("Variant", status.VariantError),
			HaveField("Variant", status.VariantError),
		))
	})

	It("Should keep an index that a task writes as data, with no warning", func(
		ctx SpecContext,
	) {
		markTaskChain(ctx, n.DB, "v62_task_drop_snapshot")
		key := uuid.New()
		Expect(gorp.WrapWriter[uuid.UUID, *kafkav0.ReadConfig](n.DB).Set(
			ctx,
			&kafkav0.ReadConfig{
				Key:   key,
				Topic: "plant.alive",
				Records: []kafkav0.ReadRecord{{
					Key:   "alive",
					Index: "sent",
					Fields: []kafkav0.ReadField{{
						Key:        "sent",
						Name:       "daq_time",
						Channel:    daqTime.Key(),
						Pointer:    "/sent",
						DataType:   telem.TimestampT,
						TimeFormat: new(payload.TimeFormatUnixSec),
					}},
				}},
			},
		)).To(Succeed())
		Expect(gorp.WrapWriter[taskv4.Key, *taskv4.Task](n.DB).Set(ctx, &taskv4.Task{
			Key:  key,
			Name: "Plant alive",
			Type: kafka.ReadTaskType,
		})).To(Succeed())
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(stampsAt(ctx, l, "daq_time")).To(Equal([]telem.TimeStamp{
			telem.SecondTS, 2 * telem.SecondTS, 3 * telem.SecondTS, 4 * telem.SecondTS,
		}))
		Expect(told(ctx, l, "Time channels")).To(BeEmpty())
		var cfg kafka.ReadConfig
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *kafka.ReadConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *kafka.ReadConfig](key)), &cfg).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(cfg.Topics[0].Records[0].Messages[0].Bindings).To(HaveExactElements(
			HaveField("Channel", daqTime.Key()),
		))
	})

	DescribeTable("Should change nothing at the next start", func(
		ctx SpecContext,
		raw string,
	) {
		write(ctx, telem.NewSeriesSecondsTSV(5, 7))
		key := storeArcV062(ctx, n, raw)
		first := MustSucceed(layer.Open(ctx, n))
		channels, text := channelsOf(ctx, first), sourceOf(ctx, n, key)
		statuses := told(ctx, first, "Time channels")
		Expect(first.Close(ctx)).To(Succeed())
		second := MustOpenContext(layer.Open(ctx, n))
		Expect(channelsOf(ctx, second)).To(Equal(channels))
		Expect(sourceOf(ctx, n, key)).To(Equal(text))
		Expect(told(ctx, second, "Time channels")).To(Equal(statuses))
	},
		Entry("with a text that takes the time of a channel", "daq_time -> stamp_in"),
		Entry("with a text that needs the time channel", "func log(c chan i64 ns) {\n"+
			"\tstamp_in = c\n}\ntrig -> log(c=daq_time)"),
	)
})
