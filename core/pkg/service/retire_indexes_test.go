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
	"fmt"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	svcarc "github.com/synnaxlabs/synnax/pkg/service/arc"
	arcv4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kafkav0 "github.com/synnaxlabs/synnax/pkg/service/kafka/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	logversions "github.com/synnaxlabs/synnax/pkg/service/log/versions"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	schematicversions "github.com/synnaxlabs/synnax/pkg/service/schematic/versions"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	taskv4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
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

	It("Should give a function that takes the index the data channel", func(
		ctx SpecContext,
	) {
		key := storeArcV062(ctx, n, "func log(c chan i64 ns) {\n\tstamp_in = c\n}\n"+
			"trig -> log(c=daq_time)")
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, key)).To(Equal("import time\n\n" +
			"func log(c chan f32) {\n\tstamp_in = time.of(c)\n}\n" +
			"trig -> log(c=ai_1)"))
		MustSucceed(l.Arc.CompileProgram(ctx, key))
		Expect(exists(ctx, l, "daq_time")).To(BeFalse())
		Expect(told(ctx, l, "text")).To(HaveExactElements(SatisfyAll(
			HaveField("Variant", status.VariantInfo),
			HaveField("Description", ContainSubstring(
				"It reads the time of `ai_1` in place of `daq_time`, which is gone.",
			)),
		)))
	})

	It("Should give no channel the name that a stopped text uses", func(
		ctx SpecContext,
	) {
		reader := storeArcV062(ctx, n, "func log(c chan i64 ns) {\n\tstamp_in = c\n}\n"+
			"trig -> log(c=daq_time)")
		writer := storeNamedArcV062(ctx, n, "fill", arcv4.Source{
			Variant: arcv4.TextSource{Text: text.Text{Doc: text.Create(
				"func log() {\n\tai_0 = trig\n\tdaq_time = stamp_in\n}\ntrig -> log()",
			)}},
		})
		passer := storeNamedArcV062(ctx, n, "pass", arcv4.Source{
			Variant: arcv4.TextSource{Text: text.Text{Doc: text.Create(
				"func log(c chan i64 ns) {\n\tstamp_in = c\n}\n" +
					"trig -> log(c=daq_time)\ntrig -> log(c=stamp_in)",
			)}},
		})
		markChainApplied(ctx, n.DB, "Log", append(
			slices.Clone(logversions.Migrations),
			gorp.DanglingMigration("v61_dangling_references"),
		))
		viewer := log.Log{
			Key:      uuid.New(),
			Name:     "Times",
			Channels: []log.ChannelEntry{{Channel: daqTime.Key()}},
		}
		Expect(gorp.WrapWriter[log.Key, *log.Log](n.DB).Set(ctx, &viewer)).To(Succeed())
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(exists(ctx, l, "daq_time")).To(BeFalse())
		var times channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchPaths("daq_time_2")).
			Entry(&times).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(l.Log.NewRetrieve().
			Where(log.MatchKeys(viewer.Key)).
			Entry(&viewer).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(viewer.Channels).
			To(HaveExactElements(HaveField("Channel", times.Key())))
		MustSucceed(l.Arc.CompileProgram(ctx, reader))
		for _, key := range []svcarc.Key{writer, passer} {
			Expect(l.Arc.CompileProgram(ctx, key)).Error().
				To(MatchError(ContainSubstring("undefined symbol: daq_time")))
		}
		Expect(told(ctx, l, "fill")).To(HaveExactElements(SatisfyAll(
			HaveField("Variant", status.VariantError),
			HaveField("Description", HavePrefix("`daq_time` is gone. Remove line 3")),
		)))
		Expect(told(ctx, l, "pass")).To(HaveExactElements(SatisfyAll(
			HaveField("Variant", status.VariantError),
			HaveField("Description", HavePrefix("`daq_time` is gone. On line 4, give")),
		)))
	})

	It("Should name a schematic that writes the index, not one that reads it", func(
		ctx SpecContext,
	) {
		// A v0.62 store issued its keys before the upgrade, so no link is cleared.
		markApplied(ctx, n.DB, "Composition", "v63_clear_unissued_channel_links")
		markChainApplied(ctx, n.DB, "Schematic", schematicversions.NewMigrations(
			schematicversions.MigrationsConfig{},
		))
		var (
			button   schematic.ButtonNodeConfig
			setpoint schematic.SetpointNodeConfig
		)
		button.SetDefaults()
		button.CommandChannel = daqTime.Key()
		setpoint.SetDefaults()
		setpoint.CommandChannel = daqTime.Key()
		writer := schematic.Schematic{
			Key:  uuid.New(),
			Name: "pid",
			Nodes: []schematic.Node{
				{Key: "button", Config: schematic.NodeConfig{Variant: button}},
				{Key: "setpoint", Config: schematic.NodeConfig{Variant: setpoint}},
			},
		}
		reader := schematic.Schematic{
			Key:   uuid.New(),
			Name:  "view",
			Nodes: []schematic.Node{readoutNode(daqTime.Key())},
		}
		Expect(gorp.WrapWriter[schematic.Key, *schematic.Schematic](n.DB).
			Set(ctx, &writer, &reader)).To(Succeed())
		first := MustSucceed(layer.Open(ctx, n))
		statuses := told(ctx, first, "Time channels")
		Expect(first.Close(ctx)).To(Succeed())
		Expect(statuses).To(ConsistOf(
			HaveField("Message", "Kept time channels as calculated channels"),
			SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", "Removed time channels that are still in use"),
				HaveField("Description", "Each channel now has timestamps of its own, "+
					"so these time channels are gone. What writes to one now shows a "+
					"deleted channel: `daq_time`, in schematic \"pid\". Choose another "+
					"channel there."),
			),
		))
		second := MustOpenContext(layer.Open(ctx, n))
		Expect(told(ctx, second, "Time channels")).To(ConsistOf(statuses))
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

	DescribeTable("Should keep the levels of a text", func(
		ctx SpecContext,
		raw, want string,
	) {
		const imports = "import control\n\n"
		key := storeArcV062(ctx, n, imports+raw)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, key)).To(Equal(imports + want))
		Expect(told(ctx, l, "text")).To(BeEmpty())
	},
		Entry("that names the time channel",
			"authority (daq_time 50)\n1.0 -> ai_0",
			"authority (ai_0 50)\n1.0 -> ai_0"),
		Entry("with an entry for the data alone",
			"authority (50 ai_0 200)\n1.0 -> ai_0",
			"authority (50 ai_0 50)\n1.0 -> ai_0"),
		Entry("with an entry for the data and a call for another channel",
			"authority (50 ai_0 200)\n1.0 -> ai_0\n"+
				"u8(trig) -> control.set_authority(value=1, channel=stamp_in)",
			"authority (50 ai_0 50)\n1.0 -> ai_0\n"+
				"u8(trig) -> control.set_authority(value=1, channel=stamp_in)\n"+
				"u8(trig) -> control.set_authority(value=200, channel=ai_0)"),
		Entry("with a call for every channel and one for the data on one trigger",
			"authority 50\n1.0 -> ai_0\n"+
				"u8(trig) -> control.set_authority(value=100)\n"+
				"u8(trig) -> control.set_authority(value=150, channel=ai_0)",
			"authority 50\n1.0 -> ai_0\n"+
				"u8(trig) -> control.set_authority(value=100)\n"+
				"u8(trig) -> control.set_authority(value=100, channel=ai_0)"),
		Entry("with one level for all", "authority 50\n1.0 -> ai_0",
			"authority 50\n1.0 -> ai_0"),
		Entry("whose data has no time channel",
			"authority (50 trig 200)\n1.0 -> trig",
			"authority (50 trig 200)\n1.0 -> trig"),
		Entry("with no level", "1.0 -> ai_0", "1.0 -> ai_0"),
	)

	Describe("a graph", func() {
		// inputs are those of a node of function for ch.
		inputs := func(function string, ch channelv1.Channel) msgpack.EncodedJSON {
			return msgpack.EncodedJSON{"type": function, "channel": float64(ch.Key())}
		}
		// level are the inputs of a node that sets value on ch.
		level := func(value float64, ch channelv1.Channel) msgpack.EncodedJSON {
			in := inputs("set_authority", ch)
			in["value"] = value
			return in
		}
		// upgrade stores a graph that writes ai_0 and gives each of levels on one
		// trigger, opens the Core, and returns the inputs of the nodes.
		upgrade := func(
			ctx SpecContext,
			levels ...msgpack.EncodedJSON,
		) (*service.Layer, map[string]msgpack.EncodedJSON) {
			GinkgoHelper()
			// The step takes the keys that n issued after its first open for unissued.
			markApplied(ctx, n.DB, "Composition", "v63_clear_unissued_channel_links")
			g := graph.Graph{
				Nodes: graph.Nodes{{Key: "on"}, {Key: "write"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"on": inputs("on", ai1), "write": inputs("write", ai0),
				},
			}
			connect := func(to, param string) {
				g.Edges = append(g.Edges, graph.Edge{
					Key:    to,
					Source: ir.Handle{Node: "on", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: to, Param: param},
				})
			}
			connect("write", ir.DefaultInputParam)
			for i, in := range levels {
				node := fmt.Sprintf("level_%d", i)
				g.Nodes = append(g.Nodes, graph.Node{Key: node})
				g.Inputs[node] = in
				connect(node, ir.DefaultOutputParam)
			}
			key := storeNamedArcV062(
				ctx, n, "text", arcv4.Source{Variant: arcv4.GraphSource{Graph: g}},
			)
			l := MustOpenContext(layer.Open(ctx, n))
			var a svcarc.Arc
			Expect(gorp.BindValue(gorp.NewRetrieve[svcarc.Key, *svcarc.Arc]().
				Where(gorp.MatchKeys[svcarc.Key, *svcarc.Arc](key)), &a).
				Exec(ctx, n.DB)).To(Succeed())
			src, ok := a.Base().Source.Variant.(svcarc.GraphSource)
			Expect(ok).To(BeTrue())
			return l, src.Graph.Inputs
		}

		It("Should give the data the level of a node for the time channel", func(
			ctx SpecContext,
		) {
			l, got := upgrade(ctx, level(100, daqTime))
			Expect(got["level_0"]).To(Equal(level(100, ai0)))
			Expect(told(ctx, l, "text")).To(BeEmpty())
		})

		It("Should keep the level of nodes that do not name the time channel", func(
			ctx SpecContext,
		) {
			l, got := upgrade(ctx, level(100, channelv1.Channel{}), level(150, ai0))
			Expect(got["level_0"]).To(Equal(level(100, channelv1.Channel{})))
			Expect(got["level_1"]).To(Equal(level(100, ai0)))
			Expect(told(ctx, l, "text")).To(BeEmpty())
		})

		It("Should change nothing with no level", func(ctx SpecContext) {
			l, got := upgrade(ctx)
			Expect(got).To(Equal(map[string]msgpack.EncodedJSON{
				"on": inputs("on", ai1), "write": inputs("write", ai0),
			}))
			Expect(told(ctx, l, "text")).To(BeEmpty())
		})
	})

	DescribeTable(
		"Should change nothing at the next start",
		func(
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
		Entry(
			"with a text that gives the time channel to a function",
			"func log(c chan i64 ns) {\n"+
				"\tstamp_in = c\n}\ntrig -> log(c=daq_time)",
		),
	)
})
