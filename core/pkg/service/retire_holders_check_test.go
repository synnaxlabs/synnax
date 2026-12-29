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
	"encoding/json"
	"fmt"
	"slices"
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
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	httpserver "github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kafkav0 "github.com/synnaxlabs/synnax/pkg/service/kafka/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskv4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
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
		daqTime = channel.Channel{Name: "daq_time", DataType: telem.TimestampT}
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
			if err := w.Create(ctx, &ai0); err != nil {
				return err
			}
			if err := w.Create(ctx, &ai1); err != nil {
				return err
			}
			channeltestutil.StageIndexFacts(
				ctx, tx, daqTime.Key(), ai0.Key(), ai1.Key(),
			)
			return nil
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
		tbl := defaults.Fill(table.Table{
			Name:    "table",
			Project: &proj.Key,
			Columns: []table.Column{{Key: "c0", Size: 80}},
			Rows: []table.Row{{Key: "r0", Size: 30, Cells: []table.Cell{{
				Key: "cell",
				Config: defaults.Fill(table.CellConfig{
					Variant: table.ReadoutCellConfig{Channel: daqTime.Key()},
				}),
			}}}},
		})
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
				ch.Virtual, ch.RawKey = true, channel.FreeKey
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

	It("Should give the function of an Arc a data channel beside a log", func(
		ctx SpecContext,
	) {
		const raw = "func log(c chan i64 ns) {\n\tstamp_in = c\n}\n" +
			"trig -> log(c=daq_time)"
		logKey := storeLog(ctx)
		key := storeArc(ctx, raw)
		l := upgrade(ctx)
		calc := outputOf(ctx, l, "daq_time")
		Expect(calc.Expression).To(Equal("return time.of(ai_1)"))
		Expect(sourceOf(ctx, n, key)).To(Equal(
			"import time\n\nfunc log(c chan f32) {\n\tstamp_in = time.of(c)\n}\n" +
				"trig -> log(c=ai_1)",
		))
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

	Describe("an index with samples whose data channels have none", func() {
		// No task holds mark_time. It stays, since only its own samples tell of it.
		var markTime, mark channel.Channel
		BeforeEach(func(ctx SpecContext) {
			markTime = channel.Channel{Name: "mark_time", DataType: telem.TimestampT}
			mark = channel.Channel{Name: "mark", DataType: telem.Float32T}
			store(ctx, func(tx gorp.Tx) error {
				w := old.Channel.NewWriter(tx)
				if err := w.Create(ctx, &markTime); err != nil {
					return err
				}
				if err := w.Create(ctx, &mark); err != nil {
					return err
				}
				channeltestutil.StageIndexFacts(ctx, tx, markTime.Key(), mark.Key())
				return nil
			})
			key := uint32(markTime.Key())
			w := MustSucceed(n.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{key},
				Types:    map[cesium.ChannelKey]telem.DataType{key: telem.TimestampT},
				Clock:    key,
				Start:    telem.SecondTS,
			}))
			MustSucceed2(w.Write(
				ctx, telem.UnaryFrame(key, telem.NewSeriesSecondsTSV(1, 2)), nil,
			))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		})
		DescribeTable("Should tell of each Arc that it changes", func(
			ctx SpecContext, raw string,
		) {
			key := storeArc(ctx, raw)
			expectUpgraded(ctx, n, start(ctx), key)
		},
			Entry("one that writes the time of its data",
				"func log() {\n\tmark = trig\n\tmark_time = stamp_in\n}\n"+
					"trig -> log()"),
			Entry("one that reads the times", "mark_time -> stamp_in"),
		)
		It("Should move the level of an Arc to its data", func(ctx SpecContext) {
			key := storeArc(ctx, "authority (200 mark_time 50)\ntrig -> mark")
			l := start(ctx)
			Expect(sourceOf(ctx, n, key)).To(SatisfyAll(
				ContainSubstring("mark 50"), Not(ContainSubstring("mark_time")),
			))
			expectSame(ctx, n, l, key)
		})
		It("Should keep the level of an Arc that writes only the index", func(
			ctx SpecContext,
		) {
			const raw = "authority (200 mark_time 50)\nstamp_in -> mark_time"
			key := storeArc(ctx, raw)
			start(ctx)
			Expect(sourceOf(ctx, n, key)).To(ContainSubstring("mark_time 50"))
		})
		It("Should not plot the data against the index", func(ctx SpecContext) {
			plot := defaults.Fill(lineplot.LinePlot{Name: "plot", Project: &proj.Key})
			plot.Channels.X1 = new(markTime.Key())
			plot.Channels.Y1 = []channel.Key{mark.Key()}
			store(ctx, func(tx gorp.Tx) error {
				return old.LinePlot.NewWriter(tx).Create(ctx, &plot)
			})
			l := start(ctx)
			var got lineplot.LinePlot
			Expect(l.LinePlot.NewRetrieve().
				Where(lineplot.MatchKeys(plot.Key)).
				Entry(&got).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(got.Channels.X1).To(BeNil())
		})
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
		expectTimes(ctx, l, daqTime.Key(), 1, 2, 3, 4)
		var got log.Log
		Expect(l.Log.NewRetrieve().
			Where(log.MatchKeys(logKey)).
			Entry(&got).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(got.Channels).To(ContainElement(HaveField("Channel", daqTime.Key())))
	})

	// storeDevice stores an HTTP server that binds the index, which no task names, and
	// returns a function that returns the reads of the server.
	storeDevice := func(ctx SpecContext) func(*service.Layer) []httpserver.Read {
		GinkgoHelper()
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
		return func(l *service.Layer) []httpserver.Read {
			GinkgoHelper()
			var got httpserver.Server
			Expect(l.HTTP.Servers.NewRetrieve().
				Where(httpserver.MatchKeys(dev.Key)).
				Entry(&got).
				Exec(ctx, n.DB)).To(Succeed())
			return got.Reads
		}
	}

	It("Should keep the times that no data has when only a device binds the index",
		func(ctx SpecContext) {
			write(ctx, telem.NewSeriesSecondsTSV(5))
			reads := storeDevice(ctx)
			l := upgrade(ctx)
			Expect(reads(l)).To(BeEmpty())
			extra := at(ctx, l, "daq_time_extra")
			Expect(extra).To(HaveLen(1))
			expectTimes(ctx, l, extra[0].Key(), 5)
		})

	It("Should keep an index with samples and no data that only a device binds",
		func(ctx SpecContext) {
			reads := storeDevice(ctx)
			store(ctx, func(tx gorp.Tx) error {
				w := old.Channel.NewWriter(tx)
				if err := w.Delete(ctx, ai0.Key(), false); err != nil {
					return err
				}
				return w.Delete(ctx, ai1.Key(), false)
			})
			l := start(ctx)
			expectTimes(ctx, l, daqTime.Key(), 1, 2, 3, 4)
			Expect(reads(l)).To(HaveExactElements(HaveField("Channel", daqTime.Key())))
		})
})

// writesBoth is an Arc that writes samples of ai_0 and ai_1 and their time. v0.62.1
// stores both at the time, and fails when an Arc writes one channel beside the time.
const writesBoth = "func log() {\n\tai_0 = trig\n\tai_1 = trig\n" +
	"\tdaq_time = stamp_in\n}\ntrig -> log()"

// statusesOf returns the variant and the description of each status of the Arc that is
// named text.
func statusesOf(ctx context.Context, n testutil.Node, l *service.Layer) []string {
	GinkgoHelper()
	var statuses []status.Status[any]
	Expect(l.Status.NewRetrieve[any]().Entries(&statuses).Exec(ctx, n.DB)).
		To(Succeed())
	return lo.FilterMap(statuses, func(s status.Status[any], _ int) (string, bool) {
		return string(s.Variant) + ": " + s.Description, s.Name == "text"
	})
}

// expectUpgraded asserts that a status tells what the upgrade did to the Arc with key,
// which is named text, and that the status is an error when the Arc does not compile.
func expectUpgraded(
	ctx context.Context,
	n testutil.Node,
	l *service.Layer,
	key arc.Key,
) {
	GinkgoHelper()
	told := statusesOf(ctx, n, l)
	Expect(told).To(HaveLen(1), "the Arc changed with no status")
	if _, err := l.Arc.CompileProgram(ctx, key); err != nil {
		Expect(told[0]).To(HavePrefix(string(status.VariantError)))
	}
}

// expectSame asserts that the Arc with key, which is named text, compiles and has no
// status, since it acts as it did before the upgrade.
func expectSame(
	ctx context.Context,
	n testutil.Node,
	l *service.Layer,
	key arc.Key,
) {
	GinkgoHelper()
	Expect(l.Arc.CompileProgram(ctx, key)).Error().ToNot(HaveOccurred())
	Expect(statusesOf(ctx, n, l)).To(BeEmpty())
}

// readV062 stores the v0.62 config of a read task with key that writes the index clock,
// and returns the type of the task.
type readV062 func(
	ctx context.Context,
	db *gorp.DB,
	key uuid.UUID,
	clock, data channel.Key,
) string

// kafkaRead reads clock from a record. With beside, the record also has the disabled
// field of data.
func kafkaRead(beside bool) readV062 {
	return func(
		ctx context.Context,
		db *gorp.DB,
		key uuid.UUID,
		clock, data channel.Key,
	) string {
		GinkgoHelper()
		fields := []kafkav0.ReadField{{
			Key:        "sent",
			Name:       "daq_time",
			Channel:    clock,
			Pointer:    "/sent",
			DataType:   telem.TimestampT,
			TimeFormat: new(payload.TimeFormatUnixSec),
		}}
		if beside {
			fields = append(fields, kafkav0.ReadField{
				Key:      "value",
				Name:     "ai_0",
				Channel:  data,
				Pointer:  "/value",
				DataType: telem.Float32T,
				Disabled: true,
			})
		}
		Expect(gorp.WrapWriter[uuid.UUID, *kafkav0.ReadConfig](db).Set(
			ctx,
			&kafkav0.ReadConfig{
				Key:   key,
				Topic: "plant.alive",
				Records: []kafkav0.ReadRecord{
					{Key: "alive", Index: "sent", Fields: fields},
				},
			},
		)).To(Succeed())
		return kafka.ReadTaskType
	}
}

// httpRead reads clock from an endpoint that also has the disabled field of data.
func httpRead(
	ctx context.Context,
	db *gorp.DB,
	key uuid.UUID,
	clock, data channel.Key,
) string {
	GinkgoHelper()
	Expect(storeReadConfigV4(ctx, db, key, map[string]any{
		"rate": 10,
		"endpoints": []map[string]any{{
			"key":    "alive",
			"method": "GET",
			"path":   "/alive",
			"index":  "sent",
			"fields": []map[string]any{
				{
					"key":         "sent",
					"name":        "daq_time",
					"channel":     clock,
					"pointer":     "/sent",
					"data_type":   "timestamp",
					"time_format": "unix_sec",
				},
				{
					"key":       "value",
					"name":      "ai_0",
					"channel":   data,
					"pointer":   "/value",
					"data_type": "float32",
					"disabled":  true,
				},
			},
		}},
	})).To(Succeed())
	return "http_read"
}

var _ = Describe("Check: the Arcs of an index that a read task still writes", func() {
	// v0.62.1 let a read task write an index with no data beside it, also when the
	// index timed data channels, such as those of its disabled fields. store makes n
	// hold such a store, with daq_time that timed ai_0 and ai_1 and has samples at 1 to
	// 3 s, and an Arc with the text raw. With empty, ai_0 and ai_1 have no samples.
	// store returns the key of the Arc, the keys of ai_0 and ai_1, and the keys of trig
	// and stamp_in.
	store := func(
		ctx SpecContext,
		n testutil.Node,
		read readV062,
		raw string,
		empty bool,
	) (key arc.Key, data, inputs []channel.Key) {
		GinkgoHelper()
		virtual := storeV062(ctx, n, []string{"trig", "stamp_in"}, func(
			cs []channelv1.Channel,
		) {
			cs[1].DataType = telem.TimestampT
		})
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
		clock := uint32(stored[0].Key())
		data = []channel.Key{stored[1].Key(), stored[2].Key()}
		chs := []cesium.ChannelKey{clock, uint32(data[0]), uint32(data[1])}
		series := []telem.Series{
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.MakeSeries(telem.Float32T, 3),
			telem.MakeSeries(telem.Float32T, 3),
		}
		if empty {
			chs, series = chs[:1], series[:1]
		}
		types := map[cesium.ChannelKey]telem.DataType{clock: telem.TimestampT}
		for _, ch := range chs[1:] {
			types[ch] = telem.Float32T
		}
		w := MustSucceed(n.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: chs,
			Types:    types,
			Clock:    clock,
			Start:    telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(chs, series), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())

		markTaskChain(ctx, n.DB, "v62_task_drop_snapshot")
		taskKey := uuid.New()
		Expect(gorp.WrapWriter[taskv4.Key, *taskv4.Task](n.DB).Set(ctx, &taskv4.Task{
			Key:  taskKey,
			Name: "Plant alive",
			Type: read(ctx, n.DB, taskKey, stored[0].Key(), data[0]),
		})).To(Succeed())
		return storeArcV062(ctx, n, raw), data,
			[]channel.Key{virtual[0].Key(), virtual[1].Key()}
	}

	DescribeTable("Should move a level to the data channel", func(
		ctx SpecContext, read readV062,
	) {
		n := testutil.NewNode(ctx)
		key, _, _ := store(
			ctx, n, read, "authority (200 daq_time 50)\ntrig -> ai_0", false,
		)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, key)).
			To(SatisfyAll(ContainSubstring("ai_0 50"), Not(ContainSubstring("daq_time"))))
		expectSame(ctx, n, l, key)
	},
		Entry("alone in a Kafka record", kafkaRead(false)),
		Entry("beside a disabled Kafka field", kafkaRead(true)),
		Entry("of an HTTP read", httpRead),
	)

	DescribeTable("Should stop an Arc that writes the time of its data", func(
		ctx SpecContext, read readV062,
	) {
		n := testutil.NewNode(ctx)
		key, _, _ := store(ctx, n, read, writesBoth, false)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(l.Arc.CompileProgram(ctx, key)).Error().
			To(MatchError(ContainSubstring("undefined symbol: daq_time")))
		expectUpgraded(ctx, n, l, key)
		var renamed channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchPaths("daq_time_2")).
			Entry(&renamed).
			Exec(ctx, n.DB)).To(Succeed())
		var cfgs []kafka.ReadConfig
		Expect(gorp.BindValues(
			gorp.NewRetrieve[uuid.UUID, *kafka.ReadConfig](), &cfgs,
		).Exec(ctx, n.DB)).To(Succeed())
		Expect(cfgs).To(HaveLen(1))
		Expect(cfgs[0].Topics[0].Records[0].Messages[0].Bindings).
			To(ContainElement(HaveField("Channel", renamed.Key())))
	},
		Entry("alone in a Kafka record", kafkaRead(false)),
		Entry("beside a disabled Kafka field", kafkaRead(true)),
	)

	It("Should warn of an Arc that reads the index", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		key, _, _ := store(ctx, n, kafkaRead(true), "daq_time -> stamp_in", false)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, key)).To(Equal("daq_time -> stamp_in"))
		Expect(l.Arc.CompileProgram(ctx, key)).Error().ToNot(HaveOccurred())
		expectUpgraded(ctx, n, l, key)
	})

	DescribeTable("Should keep the time of new data out of the index", func(
		ctx SpecContext, starts int,
	) {
		n := testutil.NewNode(ctx)
		_, data, _ := store(ctx, n, kafkaRead(true), "trig -> stamp_in", false)
		for range starts - 1 {
			Expect(MustSucceed(layer.Open(ctx, n)).Close(ctx)).To(Succeed())
		}
		l := MustOpenContext(layer.Open(ctx, n))
		var index channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchPaths("daq_time")).
			Entry(&index).
			Exec(ctx, n.DB)).To(Succeed())
		// The writer of a client or of a task that writes ai_0 alone.
		w := MustSucceed(l.Framer.OpenWriter(ctx, framer.WriterConfig{
			Keys:           channel.Keys{data[0]},
			Start:          10 * telem.SecondTS,
			ControlSubject: control.Subject{Name: "person"},
		}))
		clock := w.Clocks()[data[0]]
		Expect(w.Write(frame.NewMulti(
			channel.Keys{clock, data[0]},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(10, 11), telem.NewSeriesV[float32](1, 2),
			},
		))).To(BeTrue())
		MustSucceed2(w.Commit())
		Expect(w.Close()).To(Succeed())
		Expect(timesOf(ctx, l, data[0])).To(Equal([]telem.TimeStamp{
			telem.SecondTS, 2 * telem.SecondTS, 3 * telem.SecondTS,
			10 * telem.SecondTS, 11 * telem.SecondTS,
		}))
		Expect(readTimes(ctx, l, index.Key())).To(Equal([]telem.TimeStamp{
			telem.SecondTS, 2 * telem.SecondTS, 3 * telem.SecondTS,
		}))
		Expect(clock).ToNot(Equal(index.Key()))
	},
		Entry("at the first start", 1),
		Entry("at the second start", 2),
	)

	DescribeTable("Should refuse a write of the index beside its data", func(
		ctx SpecContext, starts int,
	) {
		n := testutil.NewNode(ctx)
		_, data, _ := store(ctx, n, kafkaRead(true), "trig -> stamp_in", false)
		for range starts - 1 {
			Expect(MustSucceed(layer.Open(ctx, n)).Close(ctx)).To(Succeed())
		}
		l := MustOpenContext(layer.Open(ctx, n))
		var index channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchPaths("daq_time")).
			Entry(&index).
			Exec(ctx, n.DB)).To(Succeed())
		// In v0.62 the samples of daq_time are the times of ai_0. This version would
		// give ai_0 other times, so the writer must not open.
		Expect(l.Framer.OpenWriter(ctx, framer.WriterConfig{
			Keys:           channel.Keys{index.Key(), data[0]},
			Start:          10 * telem.SecondTS,
			ControlSubject: control.Subject{Name: "person"},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("holds the stored times of another channel")),
		))
		stamps := []telem.TimeStamp{
			telem.SecondTS, 2 * telem.SecondTS, 3 * telem.SecondTS,
		}
		Expect(readTimes(ctx, l, index.Key())).To(Equal(stamps))
		Expect(timesOf(ctx, l, data[0])).To(Equal(stamps))
	},
		Entry("at the first start", 1),
		Entry("at the second start", 2),
	)

	// remove deletes a channel or its samples.
	type remove func(ctx SpecContext, db *gorp.DB, l *service.Layer, key channel.Key) error
	deleteChannel := func(
		ctx SpecContext, db *gorp.DB, l *service.Layer, key channel.Key,
	) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Channel.NewWriter(tx).Delete(ctx, key, false)
		})
	}
	deleteSamples := func(
		ctx SpecContext, _ *gorp.DB, l *service.Layer, key channel.Key,
	) error {
		return l.Framer.DeleteTimeRange(ctx, channel.Keys{key}, telem.TimeRangeMax)
	}
	// deleteReader deletes the task that writes daq_time, and then daq_time.
	deleteReader := func(
		ctx SpecContext, db *gorp.DB, l *service.Layer, key channel.Key,
	) error {
		GinkgoHelper()
		var reader task.Task
		Expect(l.Task.NewRetrieve().
			Where(task.MatchTypes(kafka.ReadTaskType)).
			Entry(&reader).
			Exec(ctx, db)).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Task.NewWriter(tx).Delete(ctx, reader.Key, false)
		})).To(Succeed())
		return deleteChannel(ctx, db, l, key)
	}
	heldByTask := WithTransform(func(err error) string {
		restricted, _ := errors.AsType[gorp.RestrictError](err)
		return restricted.Holder.Table + " " + restricted.Reference
	}, Equal("kafka_read_config topics.records.messages.bindings.channel"))

	// stays holds the channels that keep their samples. A delete that works must leave
	// no sample of name, and a refused one must take nothing.
	DescribeTable("Should keep the samples of the others through a delete", func(
		ctx SpecContext,
		starts int,
		name string,
		del remove,
		outcome OmegaMatcher,
		stays ...string,
	) {
		n := testutil.NewNode(ctx)
		store(ctx, n, kafkaRead(false), "trig -> stamp_in", false)
		for range starts - 1 {
			Expect(MustSucceed(layer.Open(ctx, n)).Close(ctx)).To(Succeed())
		}
		l := MustSucceed(layer.Open(ctx, n))
		keys := make(map[string]channel.Key)
		for _, path := range []string{"daq_time", "ai_0", "ai_1"} {
			var ch channel.Channel
			Expect(l.Channel.NewRetrieve().
				Where(channel.MatchPaths(path)).
				Entry(&ch).
				Exec(ctx, n.DB)).To(Succeed())
			keys[path] = ch.Key()
		}
		Expect(del(ctx, n.DB, l, keys[name])).To(outcome)
		stamps := []telem.TimeStamp{
			telem.SecondTS, 2 * telem.SecondTS, 3 * telem.SecondTS,
		}
		check := func(l *service.Layer) {
			GinkgoHelper()
			for _, path := range stays {
				Expect(timesOf(ctx, l, keys[path])).To(Equal(stamps), path)
			}
			if slices.Contains(stays, "daq_time") {
				Expect(readTimes(ctx, l, keys["daq_time"])).To(Equal(stamps))
			}
			// A deleted channel has no record to read by.
			if !slices.Contains(stays, name) && MustSucceed(l.Channel.NewRetrieve().
				Where(channel.MatchKeys(keys[name])).
				Exists(ctx, n.DB)) {
				Expect(timesOf(ctx, l, keys[name])).To(BeEmpty(), name)
			}
		}
		check(l)
		// The close waits for the storage delete, which has its own worker.
		Expect(l.Close(ctx)).To(Succeed())
		check(MustOpenContext(layer.Open(ctx, n)))
	},
		lo.FlatMap([]int{1, 2}, func(starts, _ int) []TableEntry {
			entry := func(
				what, name string, del remove, outcome OmegaMatcher, stays ...any,
			) TableEntry {
				return Entry(
					fmt.Sprintf("of %s after start %d", what, starts),
					append([]any{starts, name, del, outcome}, stays...)...,
				)
			}
			return []TableEntry{
				entry("ai_0", "ai_0", deleteChannel, Succeed(), "daq_time", "ai_1"),
				entry("the samples of ai_0", "ai_0", deleteSamples, Succeed(),
					"daq_time", "ai_1"),
				entry("daq_time, which a task writes", "daq_time", deleteChannel,
					heldByTask, "daq_time", "ai_0", "ai_1"),
				entry("daq_time once its task is gone", "daq_time", deleteReader,
					Succeed(), "ai_0", "ai_1"),
				entry("the samples of daq_time", "daq_time", deleteSamples,
					MatchError(ContainSubstring("needs these timestamps")),
					"daq_time", "ai_0", "ai_1"),
			}
		}),
	)

	DescribeTable("Should store no sample at another time than the Arc gave", func(
		ctx SpecContext, empty bool,
	) {
		n := testutil.NewNode(ctx)
		key, data, inputs := store(ctx, n, kafkaRead(true), writesBoth, empty)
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
		var stat task.Status
		Eventually(func(g Gomega) {
			g.Expect(l.Status.NewRetrieve[task.StatusDetails]().
				Where(status.MatchOwners[task.StatusDetails](tsk.ResourceID())).
				Entry(&stat).
				Exec(ctx, n.DB)).To(Succeed())
			g.Expect(stat.Message).
				To(Or(Equal("Started task"), Equal("Failed to start task")))
		}, 10*time.Second).Should(Succeed())
		if stat.Variant == status.VariantError {
			// The Core refuses the write, so the Arc says so and stores nothing.
			Expect(stat.Description).
				To(ContainSubstring("holds the stored times of another channel"))
			return
		}
		// A stamp some seconds ahead cannot be the time at which the Arc writes.
		given := telem.Now().Add(20 * telem.Second)
		Expect(open(inputs...).Write(frame.NewMulti(
			inputs,
			[]telem.Series{telem.NewSeriesV[float32](7), telem.NewSeriesV(given)},
		))).To(BeTrue())
		times := func(ch channel.Key) (stamps []telem.TimeStamp) {
			GinkgoHelper()
			it := MustSucceed(l.Framer.OpenIterator(ctx, framer.IteratorConfig{
				Keys:   channel.Keys{ch},
				Bounds: telem.TimeRangeMax,
			}))
			for ok := it.SeekFirst() && it.Next(telem.TimeSpanMax); ok; ok = it.Next(
				telem.TimeSpanMax,
			) {
				fr := it.Value()
				// The frame can hold the time series beside the data.
				for i, series := range fr.Times() {
					if fr.RawKeyAt(i) == ch {
						stamps = append(stamps, series.Unmarshal[telem.TimeStamp]()...)
					}
				}
			}
			Expect(it.Close()).To(Succeed())
			return stamps
		}
		for _, ch := range data {
			Eventually(times, 10*time.Second).WithArguments(ch).ShouldNot(BeEmpty())
		}
		send("stop")
		Expect([][]telem.TimeStamp{times(data[0]), times(data[1])}).
			To(Equal([][]telem.TimeStamp{{given}, {given}}))
	},
		Entry("to channels with samples", false),
		Entry("to channels with no samples", true),
	)
})
