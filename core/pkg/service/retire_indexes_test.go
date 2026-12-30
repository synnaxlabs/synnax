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
	"encoding/json/v2"
	"fmt"
	"net"
	"slices"
	"strconv"
	"sync/atomic"
	"time"
	"uuid"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	svcarc "github.com/synnaxlabs/synnax/pkg/service/arc"
	arcv4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	groupv1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	httpserver "github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	kafkav0 "github.com/synnaxlabs/synnax/pkg/service/kafka/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	logversions "github.com/synnaxlabs/synnax/pkg/service/log/versions"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	schematicversions "github.com/synnaxlabs/synnax/pkg/service/schematic/versions"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskv4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	xnet "github.com/synnaxlabs/x/net"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/twmb/franz-go/pkg/kfake"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
	"github.com/twmb/franz-go/pkg/kversion"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// openKafka starts a Kafka cluster that lives until the spec ends.
func openKafka() *kfake.Cluster {
	GinkgoHelper()
	// With metrics requests, the client outlives its Close on a loaded host.
	versions := kversion.Stable()
	versions.SetMaxKeyVersion(int16(kmsg.GetTelemetrySubscriptions), -1)
	versions.SetMaxKeyVersion(int16(kmsg.PushTelemetry), -1)
	broker := MustSucceed(kfake.NewCluster(
		kfake.NumBrokers(1),
		kfake.AllowAutoTopicCreation(),
		kfake.MaxVersions(versions),
	))
	DeferCleanup(broker.Close)
	return broker
}

// receiveKafka executes the stored Kafka read task with key on l until the spec ends,
// with a cluster whose topics each hold one record of value.
func receiveKafka(
	ctx context.Context,
	n testutil.Node,
	l *service.Layer,
	key uuid.UUID,
	value string,
) {
	GinkgoHelper()
	broker := openKafka()
	var cfg kafka.ReadConfig
	Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *kafka.ReadConfig]().
		Where(gorp.MatchKeys[uuid.UUID, *kafka.ReadConfig](key)), &cfg).
		Exec(ctx, n.DB)).To(Succeed())
	producer := MustSucceed(kgo.NewClient(
		kgo.SeedBrokers(broker.ListenAddrs()...), kgo.AllowAutoTopicCreation(),
	))
	DeferCleanup(producer.Close)
	Expect(producer.ProduceSync(ctx, &kgo.Record{
		Topic: cfg.Topics[0].Name, Value: []byte(value),
	}).FirstErr()).To(Succeed())
	host, port := MustSucceed2(net.SplitHostPort(broker.ListenAddrs()[0]))
	c := cluster.Cluster{Rack: l.Rack.EmbeddedKey, Name: "Plant"}
	c.SetDefaults()
	c.Brokers = []xnet.Address{{
		Host: host, Port: new(uint16(MustSucceed(strconv.ParseUint(port, 10, 16)))),
	}}
	Expect(gorp.WrapWriter[cluster.Key, *cluster.Cluster](n.DB).Set(ctx, &c)).
		To(Succeed())
	cfg.Device, cfg.StartOffset = new(c.Key), kafka.StartOffsetEarliest
	f := MustSucceed(kafka.NewFactory(kafka.FactoryConfig{
		DB:           n.DB,
		Clusters:     l.Kafka.Clusters,
		Secret:       l.Secret,
		Certificate:  l.Certificate,
		Channel:      l.Channel,
		Framer:       l.Framer,
		Status:       l.Status,
		ICD:          l.ICD,
		FetchMaxWait: 100 * telem.Millisecond,
	}))
	var config msgpack.EncodedJSON
	Expect(json.Unmarshal(
		MustSucceed(json.Marshal(cfg, json.OmitZeroStructFields(true))), &config,
	)).To(Succeed())
	t := task.Task{
		Key: key, Rack: new(l.Rack.EmbeddedKey), Name: "Plant alive",
		Type: kafka.ReadTaskType, Config: config,
	}
	dt := MustSucceed(f.ConfigureTask(ctx, t, "configure"))
	DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
	StartRun(dt.Run)
	Expect(dt.Exec(ctx, task.Command{Task: key, Type: "start", Key: "start"})).
		To(Succeed())
}

// unreadFS is a file system whose reads at an offset fail while fails is true, in each
// of its directories.
type unreadFS struct {
	xfs.FS
	fails *atomic.Bool
}

func (f unreadFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return unreadFS{FS: sub, fails: f.fails}, nil
}

func (f unreadFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return unreadFile{File: file, fails: f.fails}, nil
}

type unreadFile struct {
	xfs.File
	fails *atomic.Bool
}

func (f unreadFile) ReadAt(p []byte, off int64) (int, error) {
	if f.fails.Load() {
		return 0, errors.New("unreadable block")
	}
	return f.File.ReadAt(p, off)
}

var _ = Describe("Upgrade of the index channels of a v0.62 store", func() {
	var (
		n testutil.Node
		// daqTime timed ai0 at 1 to 3 s and ai1 at 1 to 4 s. No channel has a sample
		// at its other stamps.
		daqTime, ai0, ai1 channelv1.Channel
		// stampIn is a virtual channel that the programs use beside the stored ones.
		stampIn channelv1.Channel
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
	// fill stores the channels and their samples in n.
	fill := func(ctx SpecContext) {
		GinkgoHelper()
		virtual := storeV062(
			ctx, n, []string{"trig", "stamp_in"}, func(cs []channelv1.Channel) {
				cs[1].DataType = telem.TimestampT
			},
		)
		stampIn = virtual[1]
		names := []string{"daq_time", "ai_0", "ai_1"}
		stored := lo.Map(names, func(name string, i int) channelv1.Channel {
			key := hostKeyV062(n, distchannel.LocalKey(i+1))
			return channelv1.Channel{
				Name:        name,
				Leaseholder: key.Lease(),
				LocalKey:    key.LocalKey(),
				LocalIndex:  1,
				DataType:    telem.Float32T,
			}
		})
		stored[0].DataType, stored[0].IsIndex = telem.TimestampT, true
		Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
			Set(ctx, lo.ToSlicePtr(stored)...)).To(Succeed())
		daqTime, ai0, ai1 = stored[0], stored[1], stored[2]
		write(ctx, telem.NewSeriesSecondsTSV(1, 2, 3), ai0, ai1)
		write(ctx, telem.NewSeriesSecondsTSV(4), ai1)
	}
	BeforeEach(func(ctx SpecContext) {
		n = testutil.NewNode(ctx)
		fill(ctx)
	})

	exists := func(ctx SpecContext, l *service.Layer, name string) bool {
		GinkgoHelper()
		return MustSucceed(l.Channel.NewRetrieve().
			Where(channel.MatchPaths(name)).
			Exists(ctx, n.DB))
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
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Check a time channel"),
			HaveField("Description", "It reads the time of `ai_1` in place of "+
				"`daq_time`, which is gone. `daq_time` also had the times of other "+
				"channels, such as `ai_0`. A time at which `ai_1` has no sample no "+
				"longer counts."),
		)))
		Expect(told(ctx, l, "Time channels")).To(BeEmpty())
	})

	It(
		"Should start and log the channel when storage cannot read its last sample",
		func(
			ctx SpecContext,
		) {
			disk := unreadFS{FS: xfs.NewMem(), fails: new(atomic.Bool)}
			kv := vfs.NewMem()
			openStorage := func() storagetestutil.Layer {
				return storagetestutil.OpenLayer(
					GinkgoT().Context(),
					storage.LayerConfig{
						KVFS: kv,
						TSFS: disk,
					},
				)
			}
			// The second open finds no block of the samples in memory.
			first := openStorage()
			n = testutil.OpenNode(ctx, distribution.LayerConfig{Storage: first.Layer})
			fill(ctx)
			key := storeArcV062(ctx, n, "daq_time -> stamp_in")
			Expect(n.Close()).To(Succeed())
			Expect(first.Close()).To(Succeed())
			n = testutil.NewNode(ctx, distribution.LayerConfig{
				Storage: DeferClose(openStorage()).Layer,
			})
			disk.fails.Store(true)
			ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
			MustOpenContext(
				layer.Open(ctx, n, service.LayerConfig{Instrumentation: ins}),
			)
			Expect(sourceOf(ctx, n, key)).
				To(Equal("import time\n\ntime.of(ai_0) -> stamp_in"))
			unread := lo.Uniq(lo.Map(
				logs.FilterMessage(
					"failed to read the last sample of a channel, so it counts as empty",
				).All(),
				func(e observer.LoggedEntry, _ int) any { return e.ContextMap()["channel"] },
			))
			Expect(unread).To(ConsistOf(ai0.Key().String(), ai1.Key().String()))
		},
	)

	It("Should copy the times that no channel uses, and send the marks of a text there",
		func(ctx SpecContext) {
			write(ctx, telem.NewSeriesSecondsTSV(5, 7))
			key := storeArcV062(ctx, n, "stamp_in -> daq_time")
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, key)).To(Equal("stamp_in -> daq_time_extra"))
			Expect(stampsAt(ctx, n, l, "daq_time_extra")).To(Equal(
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

	It("Should keep the times of two time channels with one name in their folders",
		func(ctx SpecContext) {
			stands := []groupv1.Group{folder("Stand A"), folder("Stand B")}
			storeV062(ctx, n, nil, func([]channelv1.Channel) {}, stands...)
			clocks := make([]channel.Key, len(stands))
			for i, stand := range stands {
				clocks[i] = hostKeyV062(n, distchannel.LocalKey(101+2*i))
				value := hostKeyV062(n, distchannel.LocalKey(102+2*i))
				Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).Set(
					ctx,
					&channelv1.Channel{
						Name:        "clock",
						Leaseholder: clocks[i].Lease(),
						LocalKey:    clocks[i].LocalKey(),
						LocalIndex:  clocks[i].LocalKey(),
						IsIndex:     true,
						DataType:    telem.TimestampT,
						Group:       &stand.Key,
					},
					&channelv1.Channel{
						Name: "pressure", Leaseholder: value.Lease(),
						LocalKey: value.LocalKey(), LocalIndex: clocks[i].LocalKey(),
						DataType: telem.Float32T, Group: &stand.Key,
					},
				)).To(Succeed())
				clock, stamp := uint32(clocks[i]), telem.TimeStamp(i+1)
				// An index whose data channels have no samples stays, so the second
				// sample has data.
				both := telem.MultiFrame(
					[]cesium.ChannelKey{clock, uint32(value)},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(stamp + 10),
						telem.NewSeriesV[float32](1),
					},
				)
				for _, fr := range []cesium.Frame{
					telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(stamp)), both,
				} {
					w := MustSucceed(n.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
						Channels: fr.KeysSlice(),
						Clock:    clock,
						Types: map[cesium.ChannelKey]telem.DataType{
							clock:         telem.TimestampT,
							uint32(value): telem.Float32T,
						},
						Start: fr.Get(clock).Series[0].ValueAt[telem.TimeStamp](0),
					}))
					MustSucceed2(w.Write(ctx, fr, nil))
					MustSucceed2(w.Commit(ctx, nil))
					Expect(w.Close(ctx)).To(Succeed())
				}
			}
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(stampsAt(ctx, n, l, "Stand A.clock_extra")).
				To(Equal([]telem.TimeStamp{1 * telem.SecondTS}))
			Expect(stampsAt(ctx, n, l, "Stand B.clock_extra")).
				To(Equal([]telem.TimeStamp{2 * telem.SecondTS}))
			retired := MustSucceed(channel.RetiredClocks(ctx, n.DB))
			for i, stand := range stands {
				var extra channel.Channel
				Expect(l.Channel.NewRetrieve().
					Where(channel.MatchPaths(stand.Name+".clock_extra")).
					Entry(&extra).
					Exec(ctx, n.DB)).To(Succeed())
				Expect(retired[clocks[i]].Extra).To(HaveValue(Equal(extra.Key())))
			}
		},
	)

	It("Should create the channel for the marks of a text when the store has none yet",
		func(ctx SpecContext) {
			key := storeArcV062(ctx, n, "stamp_in -> daq_time")
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, key)).To(Equal("stamp_in -> daq_time_extra"))
			Expect(stampsAt(ctx, n, l, "daq_time_extra")).To(BeEmpty())
			Expect(told(ctx, l, "Time channels")).To(BeEmpty())
			var extra channel.Channel
			Expect(l.Channel.NewRetrieve().Where(channel.MatchPaths("daq_time_extra")).
				Entry(&extra).Exec(ctx, n.DB)).To(Succeed())
			clocks := MustSucceed(channel.RetiredClocks(ctx, n.DB))
			Expect(clocks[daqTime.Key()]).To(SatisfyAll(
				HaveField("Extra", HaveValue(Equal(extra.Key()))),
				HaveField("Copied", BeTrue()),
			))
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
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Check a time channel"),
			HaveField("Description", "It reads the time of `ai_1` in place of "+
				"`daq_time`, which is gone. `daq_time` also had the times of other "+
				"channels, such as `ai_0`. A time at which `ai_1` has no sample no "+
				"longer counts."),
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
		viewer := defaults.Fill(log.Log{
			Key:      uuid.New(),
			Name:     "Times",
			Channels: []log.ChannelEntry{{Channel: daqTime.Key()}},
		})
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

	It("Should drop the index from a device that binds it, with no warning", func(
		ctx SpecContext,
	) {
		dev := httpserver.Server{
			Key:       uuid.New(),
			Rack:      rack.NewKey(1, 1),
			Name:      "daq",
			Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
			Auth:      auth.Auth{Variant: auth.NoneAuth{}},
			Reads: []httpserver.Read{{
				Key:     "time",
				Request: httpserver.ReadRequest{Path: "/time"},
				Channel: daqTime.Key(),
			}},
		}
		Expect(gorp.WrapWriter[httpserver.Key, *httpserver.Server](n.DB).
			Set(ctx, &dev)).To(Succeed())
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(told(ctx, l, "Time channels")).To(BeEmpty())
		var got httpserver.Server
		Expect(l.HTTP.Servers.NewRetrieve().
			Where(httpserver.MatchKeys(dev.Key)).
			Entry(&got).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(got.Reads).To(BeEmpty())
	})

	// storeKafkaRead stores a task that writes the field sent of each record to
	// daq_time.
	storeKafkaRead := func(ctx SpecContext) uuid.UUID {
		GinkgoHelper()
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
		return key
	}

	It("Should keep an index that a task writes as data, with no warning", func(
		ctx SpecContext,
	) {
		key := storeKafkaRead(ctx)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(stampsAt(ctx, n, l, "daq_time")).To(Equal([]telem.TimeStamp{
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
		// put stores a graph that writes ai_0 and has a node with each of nodes on one
		// trigger.
		put := func(
			ctx SpecContext,
			nodes ...msgpack.EncodedJSON,
		) svcarc.Key {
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
			for i, in := range nodes {
				node := fmt.Sprintf("node_%d", i)
				g.Nodes = append(g.Nodes, graph.Node{Key: node})
				g.Inputs[node] = in
				param := ir.DefaultOutputParam
				if in["type"] == "write" {
					param = ir.DefaultInputParam
				}
				connect(node, param)
			}
			return storeNamedArcV062(
				ctx, n, "text", arcv4.Source{Variant: arcv4.GraphSource{Graph: g}},
			)
		}
		// store is put, but also opens the Core.
		store := func(
			ctx SpecContext,
			nodes ...msgpack.EncodedJSON,
		) (*service.Layer, svcarc.Key) {
			GinkgoHelper()
			key := put(ctx, nodes...)
			return MustOpenContext(layer.Open(ctx, n)), key
		}
		// nodesOf returns the inputs of the nodes of the stored Arc with key.
		nodesOf := func(
			ctx SpecContext,
			key svcarc.Key,
		) map[string]msgpack.EncodedJSON {
			GinkgoHelper()
			var a svcarc.Arc
			Expect(gorp.BindValue(gorp.NewRetrieve[svcarc.Key, *svcarc.Arc]().
				Where(gorp.MatchKeys[svcarc.Key, *svcarc.Arc](key)), &a).
				Exec(ctx, n.DB)).To(Succeed())
			src, ok := a.Base().Source.Variant.(svcarc.GraphSource)
			Expect(ok).To(BeTrue())
			return src.Graph.Inputs
		}
		// upgrade is store, but returns the inputs of the nodes.
		upgrade := func(
			ctx SpecContext,
			levels ...msgpack.EncodedJSON,
		) (*service.Layer, map[string]msgpack.EncodedJSON) {
			GinkgoHelper()
			l, key := store(ctx, levels...)
			return l, nodesOf(ctx, key)
		}

		// kept is the status of a graph that no text replaces.
		kept := SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Kept as a graph"),
		)

		It("Should give the data the level of a node for the time channel", func(
			ctx SpecContext,
		) {
			l, got := upgrade(ctx, level(100, daqTime))
			Expect(got["node_0"]).To(Equal(level(100, ai0)))
			Expect(told(ctx, l, "text")).To(HaveExactElements(kept))
		})

		It("Should keep the level of nodes that do not name the time channel", func(
			ctx SpecContext,
		) {
			l, got := upgrade(ctx, level(100, channelv1.Channel{}), level(150, ai0))
			Expect(got["node_0"]).To(Equal(level(100, channelv1.Channel{})))
			Expect(got["node_1"]).To(Equal(level(100, ai0)))
			Expect(told(ctx, l, "text")).To(HaveExactElements(kept))
		})

		stopped := SatisfyAll(
			HaveField("Variant", status.VariantError),
			HaveField("Message", "Stopped until you change the Arc"),
			HaveField("Description", ContainSubstring("node `node_0`")),
		)

		It("Should not start when it writes the index beside its data", func(
			ctx SpecContext,
		) {
			l, key := store(ctx, inputs("write", daqTime))
			Expect(l.Arc.CompileProgram(ctx, key)).Error().
				To(MatchError(ContainSubstring("node 'node_0' parameter 'channel'")))
			Expect(told(ctx, l, "text")).To(ConsistOf(stopped, kept))
		})

		It("Should hold no channel at a node that stops it, also after a restart", func(
			ctx SpecContext,
		) {
			key := put(ctx, inputs("write", daqTime))
			first := MustSucceed(layer.Open(ctx, n))
			got := nodesOf(ctx, key)
			Expect(got["node_0"]).To(HaveKeyWithValue("channel", float64(-1)))
			var a svcarc.Arc
			Expect(first.Arc.NewRetrieve().Where(svcarc.MatchKeys(key)).Entry(&a).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(first.Arc.NodeInputs(a.Base().Source)).To(ConsistOf(
				HaveField("Channel", ai0.Key()), HaveField("Channel", ai1.Key()),
			))
			Expect(first.Close(ctx)).To(Succeed())
			again := MustOpenContext(layer.Open(ctx, n))
			Expect(nodesOf(ctx, key)).To(Equal(got))
			Expect(again.Arc.CompileProgram(ctx, key)).Error().
				To(MatchError(ContainSubstring("node 'node_0' parameter 'channel'")))
		})

		It(
			"Should not start when it writes an index beside its data that a task writes too",
			func(ctx SpecContext) {
				storeKafkaRead(ctx)
				l, key := store(ctx, inputs("write", daqTime))
				Expect(l.Arc.CompileProgram(ctx, key)).Error().
					To(MatchError(ContainSubstring("node 'node_0' parameter 'channel'")))
				Expect(told(ctx, l, "text")).To(ConsistOf(stopped, kept))
			},
		)

		It("Should send the marks that it writes to the channel for them", func(
			ctx SpecContext,
		) {
			markApplied(ctx, n.DB, "Composition", "v63_clear_unissued_channel_links")
			g := graph.Graph{
				Nodes: graph.Nodes{{Key: "write"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"write": inputs("write", daqTime),
				},
			}
			key := storeNamedArcV062(
				ctx, n, "text", arcv4.Source{Variant: arcv4.GraphSource{Graph: g}},
			)
			l := MustOpenContext(layer.Open(ctx, n))
			var extra channel.Channel
			Expect(l.Channel.NewRetrieve().
				Where(channel.MatchPaths("daq_time_extra")).
				Entry(&extra).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(nodesOf(ctx, key)).To(Equal(map[string]msgpack.EncodedJSON{
				"write": {"type": "write", "channel": float64(extra.Key())},
			}))
		})

		// passing returns a graph that writes from to to.
		passing := func(from, to channelv1.Channel) arcv4.Source {
			return arcv4.Source{Variant: arcv4.GraphSource{Graph: graph.Graph{
				Nodes: graph.Nodes{{Key: "on"}, {Key: "write"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"on": inputs("on", from), "write": inputs("write", to),
				},
				Edges: graph.Edges{{
					Key:    "e",
					Source: ir.Handle{Node: "on", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "write", Param: ir.DefaultInputParam},
				}},
			}}}
		}

		DescribeTable("Should become text that names the channels of the upgrade",
			func(
				ctx SpecContext,
				ends func() (from, to channelv1.Channel),
				want string,
				statuses ...any,
			) {
				markApplied(
					ctx, n.DB, "Composition", "v63_clear_unissued_channel_links",
				)
				key := storeNamedArcV062(ctx, n, "text", passing(ends()))
				l := MustOpenContext(layer.Open(ctx, n))
				Expect(sourceOf(ctx, n, key)).To(Equal(want))
				MustSucceed(l.Arc.CompileProgram(ctx, key))
				Expect(told(ctx, l, "text")).To(HaveExactElements(statuses...))
			},
			Entry("with no time channel",
				func() (from, to channelv1.Channel) { return ai1, ai0 },
				"ai_1 -> ai_0\n"),
			Entry("with a read of the time channel",
				func() (from, to channelv1.Channel) { return daqTime, stampIn },
				"import ( time )\n\ntime.of(channel=ai_1) -> stamp_in\n",
				HaveField("Message", "Check a time channel")),
			Entry("with a write of times that no data has",
				func() (from, to channelv1.Channel) { return stampIn, daqTime },
				"stamp_in -> daq_time_extra\n",
				HaveField("Message", "Moved to the time of a data channel")),
		)

		It("Should become text that names a time channel by its new name", func(
			ctx SpecContext,
		) {
			markApplied(ctx, n.DB, "Composition", "v63_clear_unissued_channel_links")
			storeKafkaRead(ctx)
			storeNamedArcV062(ctx, n, "fill", arcv4.Source{
				Variant: arcv4.TextSource{Text: text.Text{Doc: text.Create(
					"stamp_in -> daq_time\n1.0 -> ai_0\n1.0 -> ai_1",
				)}},
			})
			key := storeNamedArcV062(ctx, n, "text", passing(daqTime, stampIn))
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, key)).To(Equal("daq_time_2 -> stamp_in\n"))
			MustSucceed(l.Arc.CompileProgram(ctx, key))
			Expect(told(ctx, l, "text")).To(HaveExactElements(HaveField(
				"Description",
				HavePrefix("It reads `daq_time_2`, the new name of `daq_time`."),
			)))
		})

		It("Should become text once on a store whose index channels are gone", func(
			ctx SpecContext,
		) {
			markApplied(
				ctx, n.DB, "Composition",
				"v63_clear_unissued_channel_links", "v63_graph_arcs_to_text",
			)
			key := storeNamedArcV062(ctx, n, "text", passing(daqTime, stampIn))
			Expect(MustSucceed(layer.Open(ctx, n)).Close(ctx)).To(Succeed())
			Expect(nodesOf(ctx, key)["on"]).To(HaveKeyWithValue("type", "time.of"))
			forgetApplied(ctx, n.DB, "Composition", "v63_graph_arcs_to_text")
			const want = "import ( time )\n\ntime.of(channel=ai_1) -> stamp_in\n"
			for range 2 {
				l := MustSucceed(layer.Open(ctx, n))
				Expect(sourceOf(ctx, n, key)).To(Equal(want))
				Expect(told(ctx, l, "text")).To(HaveLen(1))
				Expect(l.Close(ctx)).To(Succeed())
			}
		})
	})

	DescribeTable(
		"Should convert an Arc that uses an index which a task writes",
		func(
			ctx SpecContext,
			raw, want string,
			statuses ...any,
		) {
			storeKafkaRead(ctx)
			key := storeArcV062(ctx, n, raw)
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, key)).To(Equal(want))
			MustSucceed(l.Arc.CompileProgram(ctx, key))
			Expect(exists(ctx, l, "daq_time")).To(BeTrue())
			Expect(told(ctx, l, "text")).To(HaveExactElements(statuses...))
		},
		Entry("a level", "authority (200 daq_time 50)\n1.0 -> ai_0\n1.0 -> ai_1",
			"authority (200 ai_0 50 ai_1 50)\n1.0 -> ai_0\n1.0 -> ai_1"),
		Entry(
			"a level of a program that writes only the index",
			"import control\nauthority (200 daq_time 50)\nstamp_in -> daq_time\n"+
				"u8(trig) -> control.set_authority(value=20, channel=daq_time)",
			"import control\nauthority (200 daq_time 50)\nstamp_in -> daq_time\n"+
				"u8(trig) -> control.set_authority(value=20, channel=daq_time)",
		),
		Entry(
			"a write with no data",
			"authority (200 daq_time 50)\nstamp_in -> daq_time",
			"authority (200 daq_time 50)\nstamp_in -> daq_time",
		),
		Entry("a read", "daq_time -> stamp_in", "daq_time -> stamp_in", SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Check a time channel"),
			HaveField("Description", "On line 1, it reads `daq_time`. That channel no "+
				"longer gets the times of `ai_0` and `ai_1`, only those that a task or an "+
				"Arc writes to it."),
		)),
	)

	It("Should move an index that a task writes from the name that a stopped text uses",
		func(ctx SpecContext) {
			readTask := storeKafkaRead(ctx)
			fill := storeNamedArcV062(ctx, n, "fill", arcv4.Source{
				Variant: arcv4.TextSource{Text: text.Text{Doc: text.Create(
					"stamp_in -> daq_time\n1.0 -> ai_0\n1.0 -> ai_1",
				)}},
			})
			reader := storeArcV062(ctx, n, "daq_time -> stamp_in")
			first := MustSucceed(layer.Open(ctx, n))
			Expect(first.Arc.CompileProgram(ctx, fill)).Error().
				To(MatchError(ContainSubstring("undefined symbol: daq_time")))
			Expect(sourceOf(ctx, n, reader)).To(Equal("daq_time_2 -> stamp_in"))
			MustSucceed(first.Arc.CompileProgram(ctx, reader))
			Expect(told(ctx, first, "fill")).To(HaveExactElements(
				HaveField("Variant", status.VariantError),
			))
			Expect(told(ctx, first, "text")).To(HaveExactElements(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Description", HavePrefix(
					"On line 1, it reads `daq_time_2`, the new name of `daq_time`.",
				)),
			)))
			channels := channelsOf(ctx, first)
			Expect(channels).To(ContainElement(SatisfyAll(
				HaveField("Name", "daq_time_2"),
				HaveField("RawKey", daqTime.Key()),
			)))
			Expect(first.Close(ctx)).To(Succeed())

			second := MustOpenContext(layer.Open(ctx, n))
			Expect(channelsOf(ctx, second)).To(Equal(channels))
			Expect(
				sourceOf(ctx, n, fill),
			).To(Equal("stamp_in -> daq_time\n1.0 -> ai_0\n1.0 -> ai_1"))
			Expect(sourceOf(ctx, n, reader)).To(Equal("daq_time_2 -> stamp_in"))
			Expect(told(ctx, second, "fill")).To(HaveLen(1))
			Expect(told(ctx, second, "text")).To(HaveLen(1))

			receiveKafka(ctx, n, second, readTask, `{"sent": 9}`)
			Eventually(func() []telem.TimeStamp {
				return stampsAt(ctx, n, second, "daq_time_2")
			}).WithTimeout(15 * time.Second).Should(Equal([]telem.TimeStamp{
				telem.SecondTS, 2 * telem.SecondTS, 3 * telem.SecondTS,
				4 * telem.SecondTS, 9 * telem.SecondTS,
			}))
		},
	)

	DescribeTable(
		"Should give an index that a task writes no name that the times of another take",
		func(ctx SpecContext, raw, want string) {
			write(ctx, telem.NewSeriesSecondsTSV(5, 7))
			marks := storeNamedArcV062(ctx, n, "marks", arcv4.Source{
				Variant: arcv4.TextSource{Text: text.Text{Doc: text.Create(raw)}},
			})
			clock, timed := hostKeyV062(n, 101), hostKeyV062(n, 102)
			// The task writes daqTime.
			daqTime = channelv1.Channel{
				Name: "daq_time_extra", Leaseholder: clock.Lease(),
				LocalKey: clock.LocalKey(), LocalIndex: clock.LocalKey(),
				DataType: telem.TimestampT, IsIndex: true,
			}
			Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
				Set(ctx, &daqTime, &channelv1.Channel{
					Name: "ai_2", Leaseholder: timed.Lease(),
					LocalKey: timed.LocalKey(), LocalIndex: clock.LocalKey(),
					DataType: telem.Float32T,
				})).To(Succeed())
			storeKafkaRead(ctx)
			storeNamedArcV062(ctx, n, "fill", arcv4.Source{
				Variant: arcv4.TextSource{Text: text.Text{Doc: text.Create(
					"stamp_in -> daq_time_extra\n1.0 -> ai_2",
				)}},
			})
			reader := storeArcV062(ctx, n, "daq_time_extra -> stamp_in")
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(channelsOf(ctx, l)).To(ContainElement(SatisfyAll(
				HaveField("Name", "daq_time_extra_3"),
				HaveField("RawKey", daqTime.Key()),
			)))
			Expect(sourceOf(ctx, n, reader)).To(Equal("daq_time_extra_3 -> stamp_in"))
			Expect(sourceOf(ctx, n, marks)).To(Equal(want))
			Expect(stampsAt(ctx, n, l, "daq_time_extra_2")).To(Equal(
				[]telem.TimeStamp{5 * telem.SecondTS, 7 * telem.SecondTS},
			))
		},
		Entry("that no Arc names", "1.0 -> trig", "1.0 -> trig"),
		Entry("that an Arc writes",
			"stamp_in -> daq_time", "stamp_in -> daq_time_extra_2"),
	)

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
