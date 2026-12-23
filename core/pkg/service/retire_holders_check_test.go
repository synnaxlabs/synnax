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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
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

	It("Should give a log and the function of an Arc the same channel", func(
		ctx SpecContext,
	) {
		const raw = "func log(c chan i64 ns) {\n\tstamp_in = c\n}\n" +
			"trig -> log(c=daq_time)"
		logKey := storeLog(ctx)
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: "text",
			Source: arc.Source{Variant: arc.TextSource{
				Text: text.Text{Doc: text.Create(raw)},
			}},
		}}}
		store(ctx, func(tx gorp.Tx) error {
			w := old.Channel.NewWriter(tx)
			for _, ch := range []channel.Channel{
				{Name: "trig", DataType: telem.Uint8T},
				{Name: "stamp_in", DataType: telem.TimestampT},
			} {
				ch.Virtual, ch.Leaseholder = true, node.KeyFree
				if err := w.Create(ctx, &ch); err != nil {
					return err
				}
			}
			return old.Arc.NewWriter(tx).Create(ctx, &a)
		})
		l := upgrade(ctx)
		calc := outputOf(ctx, l, "daq_time")
		Expect(calc.Expression).To(Equal("return time.of(ai_1)"))
		Expect(sourceOf(ctx, n, a.Base().Key)).To(Equal(raw))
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
		Expect(calcs).To(HaveLen(1))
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
