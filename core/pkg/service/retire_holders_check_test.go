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
	"encoding/json"
	"fmt"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kafkav0 "github.com/synnaxlabs/synnax/pkg/service/kafka/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskv4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// Each spec stores the records that hold an index channel on a Core of this version,
// marks the step that retires the index channels as not applied, and starts the Core
// again.
var _ = Describe("Check: the records that hold a retired index channel", func() {
	const step = "v63_retire_indexes"
	var (
		n    testutil.Node
		old  *service.Layer
		proj project.Project
		// daqTime times ai0 at 1 to 3 s and ai1 at 1 to 4 s.
		daqTime, ai0, ai1 channel.Channel
	)
	store := func(ctx SpecContext, f func(gorp.Tx) error) {
		GinkgoHelper()
		Expect(n.DB.WithTx(ctx, f)).To(Succeed())
	}
	write := func(ctx SpecContext, stamps telem.Series, channels ...channel.Channel) {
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
		old = MustSucceed(layer.Open(ctx, n))
		proj = project.Project{Name: "Upgraded"}
		daqTime = channel.Channel{
			Name: "daq_time", DataType: telem.TimestampT, IsIndex: true,
		}
		ai0 = channel.Channel{Name: "ai_0", DataType: telem.Float32T}
		ai1 = channel.Channel{Name: "ai_1", DataType: telem.Float32T}
		store(ctx, func(tx gorp.Tx) error {
			if err := old.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
				return err
			}
			w := old.Channel.NewWriter(tx)
			if err := w.Create(ctx, &daqTime); err != nil {
				return err
			}
			ai0.LocalIndex, ai1.LocalIndex = daqTime.LocalKey, daqTime.LocalKey
			if err := w.Create(ctx, &ai0); err != nil {
				return err
			}
			return w.Create(ctx, &ai1)
		})
		write(ctx, telem.NewSeriesSecondsTSV(1, 2, 3), ai0, ai1)
		write(ctx, telem.NewSeriesSecondsTSV(4), ai1)
	})
	// start starts the Core again with the step as not applied.
	start := func(ctx SpecContext) *service.Layer {
		GinkgoHelper()
		Expect(old.Close(ctx)).To(Succeed())
		record := []byte("gorp.migration.Composition")
		b, closer := MustSucceed2(n.Storage.KV.Get(record))
		var applied []string
		Expect(json.Unmarshal(b, &applied)).To(Succeed())
		Expect(closer.Close()).To(Succeed())
		Expect(applied).To(ContainElement(step))
		Expect(n.Storage.KV.Set(
			ctx, record, MustSucceed(json.Marshal(lo.Without(applied, step))),
		)).To(Succeed())
		return MustOpenContext(layer.Open(ctx, n))
	}
	// upgrade starts the Core again, and asserts that the index is gone.
	upgrade := func(ctx SpecContext) *service.Layer {
		GinkgoHelper()
		l := start(ctx)
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchKeys(daqTime.Key())).
			Exists(ctx, n.DB)).To(BeFalse())
		return l
	}
	at := func(
		ctx SpecContext,
		l *service.Layer,
		path string,
	) (found []channel.Channel) {
		GinkgoHelper()
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchPaths(path)).
			Entries(&found).
			Exec(ctx, n.DB)).To(Succeed())
		return found
	}
	// expectTimes asserts that the channel with key reads as stamps, in seconds.
	expectTimes := func(
		ctx SpecContext,
		l *service.Layer,
		key channel.Key,
		stamps ...telem.TimeStamp,
	) {
		GinkgoHelper()
		it := MustSucceed(l.Framer.OpenIterator(ctx, framer.IteratorConfig{
			Keys:   channel.Keys{key},
			Bounds: telem.TimeRangeMax,
		}))
		var read []telem.TimeStamp
		for ok := it.SeekFirst() && it.Next(telem.TimeSpanMax); ok; ok = it.Next(
			telem.TimeSpanMax,
		) {
			for _, s := range it.Value().Get(key).Series {
				read = append(read, s.Unmarshal[telem.TimeStamp]()...)
			}
		}
		Expect(it.Close()).To(Succeed())
		Expect(read).To(Equal(lo.Map(stamps, func(
			s telem.TimeStamp, _ int,
		) telem.TimeStamp {
			return s * telem.SecondTS
		})))
	}
	messages := func(ctx SpecContext, l *service.Layer) map[string]string {
		GinkgoHelper()
		var statuses []status.Status[any]
		Expect(l.Status.NewRetrieve[any]().Entries(&statuses).Exec(ctx, n.DB)).
			To(Succeed())
		found := make(map[string]string)
		for _, s := range statuses {
			if s.Name == "Time channels" {
				Expect(s.Variant).To(Equal(status.VariantWarning))
				found[s.Message] = s.Description
			}
		}
		return found
	}
	storeLog := func(ctx SpecContext) log.Key {
		GinkgoHelper()
		lg := defaults.Fill(log.Log{
			Name:    "log",
			Project: &proj.Key,
			Channels: []log.ChannelEntry{
				{Channel: ai0.Key()},
				{Channel: daqTime.Key(), Alias: "time"},
			},
		})
		store(ctx, func(tx gorp.Tx) error {
			return old.Log.NewWriter(tx).Create(ctx, &lg)
		})
		return lg.Key
	}
	// outputOf returns the calculation that writes the channel at path.
	outputOf := func(
		ctx SpecContext,
		l *service.Layer,
		path string,
	) calculation.Calculation {
		GinkgoHelper()
		found := at(ctx, l, path)
		Expect(found).To(HaveLen(1))
		Expect(found[0].DataType).To(Equal(telem.TimestampT))
		return calculationOf(ctx, n, l.Calculation, found[0].Key())
	}

	It("Should move a log and a table to a calculated channel at the old path", func(
		ctx SpecContext,
	) {
		logKey := storeLog(ctx)
		tbl := table.Table{
			Name:    "table",
			Project: &proj.Key,
			Columns: []table.Column{{Key: "c0", Size: 80}},
			Rows: []table.Row{{Key: "r0", Size: 30, Cells: []table.Cell{{
				Key: "cell",
				Config: defaults.Fill(table.CellConfig{
					Variant: table.ValueCellConfig{Channel: daqTime.Key()},
				}),
			}}}},
		}
		store(ctx, func(tx gorp.Tx) error {
			return old.Table.NewWriter(tx).Create(ctx, &tbl)
		})
		l := upgrade(ctx)
		calc := outputOf(ctx, l, "daq_time")
		Expect(calc.Expression).To(Equal("return time.of(ai_1)"))
		expectTimes(ctx, l, calc.Output, 1, 2, 3, 4)
		var gotLog log.Log
		Expect(l.Log.NewRetrieve().
			Where(log.MatchKeys(logKey)).
			Entry(&gotLog).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(gotLog.Channels).To(HaveExactElements(
			HaveField("Channel", ai0.Key()),
			SatisfyAll(
				HaveField("Channel", calc.Output),
				HaveField("Alias", "time"),
			),
		))
		var gotTable table.Table
		Expect(l.Table.NewRetrieve().
			Where(table.MatchKeys(tbl.Key)).
			Entry(&gotTable).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(gotTable.Rows[0].Cells[0].Config.Variant).
			To(HaveField("Channel", calc.Output))
		told := messages(ctx, l)
		Expect(told).To(HaveLen(1))
		Expect(told).To(HaveKeyWithValue(
			"Kept time channels as calculated channels",
			ContainSubstring("`daq_time` has the times of `ai_1`"),
		))
	})

	// storeArc stores an Arc named text with the text raw, and the channels trig and
	// stamp_in.
	storeArc := func(ctx SpecContext, raw string) arc.Key {
		GinkgoHelper()
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: "text",
			Source: arc.Source{Variant: arc.TextSource{
				Text: text.Text{Doc: text.Create(raw)},
			}},
		}}}
		store(ctx, func(tx gorp.Tx) error {
			w := old.Channel.NewWriter(tx)
			for _, ch := range []channel.Channel{
				{Name: "trig", DataType: telem.Float32T},
				{Name: "stamp_in", DataType: telem.TimestampT},
			} {
				ch.Virtual, ch.Leaseholder = true, node.KeyFree
				if err := w.Create(ctx, &ch); err != nil {
					return err
				}
			}
			return old.Arc.NewWriter(tx).Create(ctx, &a)
		})
		return a.Base().Key
	}
	// told returns the statuses about the Arc named text.
	told := func(ctx SpecContext, l *service.Layer) []status.Status[any] {
		GinkgoHelper()
		var statuses []status.Status[any]
		Expect(l.Status.NewRetrieve[any]().Entries(&statuses).Exec(ctx, n.DB)).
			To(Succeed())
		return lo.Filter(statuses, func(s status.Status[any], _ int) bool {
			return s.Name == "text"
		})
	}

	It("Should give a log and the function of an Arc the same channel", func(
		ctx SpecContext,
	) {
		const raw = "func log(c chan i64 ns) {\n\tstamp_in = c\n}\n" +
			"trig -> log(c=daq_time)"
		logKey := storeLog(ctx)
		key := storeArc(ctx, raw)
		l := upgrade(ctx)
		calc := outputOf(ctx, l, "daq_time")
		Expect(calc.Expression).To(Equal("return time.of(ai_1)"))
		Expect(sourceOf(ctx, n, key)).To(Equal(raw))
		var gotLog log.Log
		Expect(l.Log.NewRetrieve().
			Where(log.MatchKeys(logKey)).
			Entry(&gotLog).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(gotLog.Channels).
			To(ContainElement(HaveField("Channel", calc.Output)))
		var calcs []calculation.Calculation
		Expect(l.Calculation.NewRetrieve().Entries(&calcs).Exec(ctx, n.DB)).
			To(Succeed())
		Expect(lo.CountBy(calcs, func(c calculation.Calculation) bool {
			return c.Expression == calc.Expression
		})).To(Equal(1))
	})

	It("Should show a log the times under a new name when an Arc must stop", func(
		ctx SpecContext,
	) {
		logKey := storeLog(ctx)
		key := storeArc(ctx, "func log() {\n\tai_0 = trig\n\tdaq_time = stamp_in\n}\n"+
			"trig -> log()")
		l := upgrade(ctx)
		Expect(at(ctx, l, "daq_time")).To(BeEmpty())
		calc := outputOf(ctx, l, "daq_time_2")
		expectTimes(ctx, l, calc.Output, 1, 2, 3, 4)
		var gotLog log.Log
		Expect(l.Log.NewRetrieve().
			Where(log.MatchKeys(logKey)).
			Entry(&gotLog).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(gotLog.Channels).
			To(ContainElement(HaveField("Channel", calc.Output)))
		Expect(l.Arc.CompileProgram(ctx, key)).Error().
			To(MatchError(ContainSubstring("undefined symbol: daq_time")))
		Expect(told(ctx, l)).To(HaveExactElements(SatisfyAll(
			HaveField("Variant", status.VariantError),
			HaveField("Description", ContainSubstring("`daq_time`")),
		)))
	})

	It("Should plot against time in place of the index", func(ctx SpecContext) {
		plot := defaults.Fill(lineplot.LinePlot{Name: "plot", Project: &proj.Key})
		plot.Channels.X1 = new(daqTime.Key())
		plot.Channels.Y1 = []channel.Key{ai0.Key(), ai1.Key()}
		store(ctx, func(tx gorp.Tx) error {
			return old.LinePlot.NewWriter(tx).Create(ctx, &plot)
		})
		l := upgrade(ctx)
		var got lineplot.LinePlot
		Expect(l.LinePlot.NewRetrieve().
			Where(lineplot.MatchKeys(plot.Key)).
			Entry(&got).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(got.Channels.X1).To(BeNil())
		Expect(got.Channels.Y1).To(Equal([]channel.Key{ai0.Key(), ai1.Key()}))
		Expect(at(ctx, l, "daq_time")).To(BeEmpty())
		Expect(messages(ctx, l)).To(BeEmpty())
	})

	Describe("access policies", func() {
		storePolicy := func(ctx SpecContext, objects ...resource.ID) policy.Key {
			GinkgoHelper()
			r := role.Role{Name: "Reader"}
			p := policy.Policy{
				Name:    "read",
				Objects: objects,
				Actions: []access.Action{access.ActionRetrieve},
			}
			store(ctx, func(tx gorp.Tx) error {
				if err := old.RBAC.Role.NewWriter(tx, false).Create(
					ctx, &r,
				); err != nil {
					return err
				}
				p.Role = r.Key
				return old.RBAC.Policy.NewWriter(tx, false).Create(ctx, &p)
			})
			return p.Key
		}
		objectsOf := func(
			ctx SpecContext,
			l *service.Layer,
			key policy.Key,
		) []resource.ID {
			GinkgoHelper()
			var got policy.Policy
			Expect(l.RBAC.Policy.NewRetrieve().
				Where(policy.MatchKeys(key)).
				Entry(&got).
				Exec(ctx, n.DB)).To(Succeed())
			return got.Objects
		}
		It("Should lose the index and keep each other object", func(ctx SpecContext) {
			key := storePolicy(
				ctx, channel.ResourceID(daqTime.Key()), channel.ResourceID(ai0.Key()),
			)
			l := upgrade(ctx)
			Expect(objectsOf(ctx, l, key)).
				To(Equal([]resource.ID{channel.ResourceID(ai0.Key())}))
		})
		It("Should hold nothing when it held only the index", func(ctx SpecContext) {
			key := storePolicy(ctx, channel.ResourceID(daqTime.Key()))
			Expect(objectsOf(ctx, upgrade(ctx), key)).To(BeEmpty())
		})
		It("Should get the channels that take its place", func(ctx SpecContext) {
			write(ctx, telem.NewSeriesSecondsTSV(5, 7))
			storeLog(ctx)
			key := storePolicy(
				ctx, channel.ResourceID(daqTime.Key()), channel.ResourceID(ai0.Key()),
			)
			l := upgrade(ctx)
			calc := outputOf(ctx, l, "daq_time")
			extra := at(ctx, l, "daq_time_extra")
			Expect(extra).To(HaveLen(1))
			expectTimes(ctx, l, extra[0].Key(), 5, 7)
			Expect(objectsOf(ctx, l, key)).To(ConsistOf(
				channel.ResourceID(calc.Output),
				calculation.ResourceID(calc.Key),
				channel.ResourceID(extra[0].Key()),
				channel.ResourceID(ai0.Key()),
			))
		})
	})

	It("Should take the index out of a Sift stream and keep the rest", func(
		ctx SpecContext,
	) {
		t := task.Task{
			Name: "stream",
			Type: sift.StreamTaskType,
			Config: msgpack.EncodedJSON{"asset": "rig", "channels": []any{
				float64(daqTime.Key()), float64(ai0.Key()),
			}},
		}
		store(ctx, func(tx gorp.Tx) error {
			return old.Task.NewWriter(tx).Create(ctx, &t)
		})
		l := upgrade(ctx)
		Expect(MustSucceed(l.Sift.Stream.Read(ctx, n.DB, t.Key))["channels"]).
			To(HaveExactElements(BeNumerically("==", ai0.Key())))
		Expect(at(ctx, l, "daq_time")).To(BeEmpty())
	})

	It("Should keep the samples of an index when all its channels are gone", func(
		ctx SpecContext,
	) {
		logKey := storeLog(ctx)
		store(ctx, func(tx gorp.Tx) error {
			w := old.Channel.NewWriter(tx)
			if err := w.Delete(ctx, ai0.Key(), false); err != nil {
				return err
			}
			return w.Delete(ctx, ai1.Key(), false)
		})
		l := start(ctx)
		found := at(ctx, l, "daq_time")
		Expect(found).To(HaveLen(1))
		Expect(found[0].Key()).To(Equal(daqTime.Key()))
		Expect(found[0].IsIndex).To(BeFalse())
		expectTimes(ctx, l, daqTime.Key(), 1, 2, 3, 4)
		var got log.Log
		Expect(l.Log.NewRetrieve().
			Where(log.MatchKeys(logKey)).
			Entry(&got).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(got.Channels).To(ContainElement(HaveField("Channel", daqTime.Key())))
	})
})

var _ = Describe("Check: the Arcs of an index that a Kafka task still writes", func() {
	// v0.62.1 let a record write an index with no data beside it, also when the index
	// timed data channels, such as those of the disabled fields of the record. store
	// makes n hold such a store, with daq_time that timed ai_0 at 1 to 3 s and an Arc
	// with the text raw. With beside, the record holds the disabled field of ai_0 too.
	// store returns the keys of the Arc, ai_0, and the channels trig and stamp_in.
	store := func(
		ctx SpecContext,
		n testutil.Node,
		beside bool,
		raw string,
	) (key arc.Key, ai0 channel.Key, inputs []channel.Key) {
		GinkgoHelper()
		virtual := storeV062(ctx, n, []string{"trig", "stamp_in"}, func(
			cs []channelv1.Channel,
		) {
			cs[1].DataType = telem.TimestampT
		})
		keys := MustSucceed(n.Channel.Allocate(ctx, []distchannel.Channel{
			{Name: "daq_time"}, {Name: "ai_0"},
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
		clock, data := uint32(stored[0].Key()), uint32(stored[1].Key())
		stamps := telem.NewSeriesSecondsTSV(1, 2, 3)
		w := MustSucceed(n.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{clock, data},
			Types: map[cesium.ChannelKey]telem.DataType{
				clock: telem.TimestampT, data: telem.Float32T,
			},
			Clock: clock,
			Start: telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{clock, data},
			[]telem.Series{stamps, telem.MakeSeries(telem.Float32T, 3)},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())

		markTaskChain(ctx, n.DB, "v62_task_drop_snapshot")
		fields := []kafkav0.ReadField{{
			Key:        "sent",
			Name:       "daq_time",
			Channel:    stored[0].Key(),
			Pointer:    "/sent",
			DataType:   telem.TimestampT,
			TimeFormat: new(payload.TimeFormatUnixSec),
		}}
		if beside {
			fields = append(fields, kafkav0.ReadField{
				Key:      "value",
				Name:     "ai_0",
				Channel:  stored[1].Key(),
				Pointer:  "/value",
				DataType: telem.Float32T,
				Disabled: true,
			})
		}
		taskKey := uuid.New()
		Expect(gorp.WrapWriter[uuid.UUID, *kafkav0.ReadConfig](n.DB).Set(
			ctx,
			&kafkav0.ReadConfig{
				Key:   taskKey,
				Topic: "plant.alive",
				Records: []kafkav0.ReadRecord{
					{Key: "alive", Index: "sent", Fields: fields},
				},
			},
		)).To(Succeed())
		Expect(gorp.WrapWriter[taskv4.Key, *taskv4.Task](n.DB).Set(ctx, &taskv4.Task{
			Key:  taskKey,
			Name: "Plant alive",
			Type: kafka.ReadTaskType,
		})).To(Succeed())
		return storeArcV062(ctx, n, raw), stored[1].Key(),
			[]channel.Key{virtual[0].Key(), virtual[1].Key()}
	}

	DescribeTable("Should convert or stop an Arc, or say that it changed", func(
		ctx SpecContext,
		beside bool,
		raw string,
	) {
		n := testutil.NewNode(ctx)
		key, _, _ := store(ctx, n, beside, raw)
		l := MustOpenContext(layer.Open(ctx, n))
		if sourceOf(ctx, n, key) != raw {
			return
		}
		if _, err := l.Arc.CompileProgram(ctx, key); err != nil {
			return
		}
		var statuses []status.Status[any]
		Expect(l.Status.NewRetrieve[any]().Entries(&statuses).Exec(ctx, n.DB)).
			To(Succeed())
		Expect(statuses).To(
			ContainElement(HaveField("Name", "text")),
			"the text is as it was and compiles, with no status",
		)
	},
		Entry("that sets a level, with the index alone",
			false, "authority (200 daq_time 50)\ntrig -> ai_0"),
		Entry("that sets a level, with the index beside a disabled field",
			true, "authority (200 daq_time 50)\ntrig -> ai_0"),
		Entry("that writes the time of its data, with the index alone",
			false, "func log() {\n\tai_0 = trig\n\tdaq_time = stamp_in\n}\n"+
				"trig -> log()"),
		Entry("that writes the time of its data, beside a disabled field",
			true, "func log() {\n\tai_0 = trig\n\tdaq_time = stamp_in\n}\n"+
				"trig -> log()"),
		Entry("that reads the times of the data, with the index alone",
			false, "daq_time -> stamp_in"),
	)

	It("Should store no sample of the data at another time than the Arc gave it", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		key, ai0, inputs := store(ctx, n, true, "func log() {\n\tai_0 = trig\n"+
			"\tdaq_time = stamp_in\n}\ntrig -> log()")
		l := layer.Start(ctx, n)
		if _, err := l.Arc.CompileProgram(ctx, key); err != nil {
			// The upgrade stopped the Arc, so it writes nothing.
			return
		}
		core := MustSucceed(l.Rack.RetrieveOrCreateEmbedded(
			ctx,
			fmt.Sprintf("Node %d", n.Identity.HostKey),
		))
		var tsk *task.Task
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
			tsk, err = l.Arc.NewWriter(tx).UpdateTask(
				ctx,
				key,
				arc.TaskUpdate{Rack: new(core.Key)},
			)
			return err
		})).To(Succeed())
		open := func(keys ...channel.Key) *framer.Writer {
			GinkgoHelper()
			return DeferClose(MustSucceed(l.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys:           keys,
				Start:          telem.Now(),
				ControlSubject: control.Subject{Name: "person"},
			})))
		}
		command := open(l.Task.CommandChannelKey())
		send := func(kind string) {
			GinkgoHelper()
			Expect(command.Write(frame.NewUnary(
				l.Task.CommandChannelKey(),
				MustSucceed(telem.NewJSONSeriesV(
					task.Command{Task: tsk.Key, Type: kind, Key: kind},
				)),
			))).To(BeTrue())
		}
		send("start")
		expectStarted(ctx, n, l, tsk)
		// A stamp some seconds ahead cannot be the time at which the Arc writes.
		given := telem.Now().Add(20 * telem.Second)
		Expect(open(inputs...).Write(frame.NewMulti(
			inputs,
			[]telem.Series{telem.NewSeriesV[float32](7), telem.NewSeriesV(given)},
		))).To(BeTrue())
		times := func() (stamps []telem.TimeStamp) {
			GinkgoHelper()
			it := MustSucceed(l.Framer.OpenIterator(ctx, framer.IteratorConfig{
				Keys:   channel.Keys{ai0},
				Bounds: telem.TimeRangeMax,
			}))
			for ok := it.SeekFirst() && it.Next(telem.TimeSpanMax); ok; ok = it.Next(
				telem.TimeSpanMax,
			) {
				for _, series := range it.Value().Times() {
					stamps = append(stamps, series.Unmarshal[telem.TimeStamp]()...)
				}
			}
			Expect(it.Close()).To(Succeed())
			return stamps
		}
		Eventually(times, 10*time.Second).Should(HaveLen(4))
		send("stop")
		Expect(times()[3]).To(Equal(given))
	})
})
