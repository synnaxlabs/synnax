// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"slices"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Writes on a full disk", func() {
	var (
		db   *testDB
		keys channel.Keys
	)
	BeforeEach(func(ctx SpecContext) {
		db = openTestDB(ctx, fs.NewMem())
		keys = make(channel.Keys, 0, 2)
		for range 2 {
			key := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
				Key:      key,
				DataType: telem.Int64T,
			})).To(Succeed())
			keys = append(keys, channel.Key(key))
		}
	})
	open := func(
		ctx SpecContext,
		name string,
		auth control.Authority,
		autoCommit bool,
	) *writer.Writer {
		GinkgoHelper()
		cfg := controlConfig(name, auth, keys...)
		cfg.EnableAutoCommit = new(autoCommit)
		return MustOpen(db.svc.Open(ctx, cfg))
	}
	write := func(w *writer.Writer, second telem.TimeStamp) bool {
		GinkgoHelper()
		return MustSucceed(w.Write(timedFrame(
			w,
			[]telem.TimeStamp{second},
			keys,
			telem.NewSeriesV(int64(second)),
			telem.NewSeriesV(int64(second)),
		)))
	}
	// streamed returns the value and the alignment that the next frames of the relay
	// hold for each key, and checks that a frame holds the time of its data.
	streamed := func(ctx SpecContext) (values []int64, at []telem.Alignment) {
		GinkgoHelper()
		// A write that lacks control streams a frame with no series, and each group
		// streams its own frame.
		var fr frame.Frame
		for len(fr.Get(keys[0]).Series) == 0 || len(fr.Get(keys[1]).Series) == 0 {
			fr = fr.Extend(receive(ctx, db.writes.Outlet()).Frame)
		}
		for _, key := range keys {
			series := fr.Get(key).Series
			Expect(series).To(HaveLen(1))
			value := series[0].ValueAt[int64](0)
			var times []telem.TimeStamp
			for _, t := range fr.Entries() {
				if t.DataType == telem.TimestampT &&
					t.Alignment == series[0].Alignment {
					times = append(times, t.Unmarshal[telem.TimeStamp]()...)
				}
			}
			Expect(times).To(Equal([]telem.TimeStamp{
				telem.TimeStamp(value) * telem.SecondTS,
			}))
			values = append(values, value)
			at = append(at, series[0].Alignment)
		}
		return values, at
	}
	stored := func(ctx SpecContext) []int64 {
		GinkgoHelper()
		return db.values(ctx, telem.TimeRangeMax, cesium.ChannelKey(keys[0]))
	}
	createVirtual := func(ctx SpecContext) channel.Key {
		GinkgoHelper()
		key := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
			Key:      key,
			Virtual:  true,
			DataType: telem.Int64T,
		})).To(Succeed())
		return channel.Key(key)
	}
	// flow opens a writer of cfg, and returns a function that sends a request to it and
	// returns the response. The writer closes when the spec ends.
	flow := func(ctx SpecContext, cfg writer.Config) (
		func(writer.Request) writer.Response,
		writer.PickedClocks,
	) {
		GinkgoHelper()
		w, clocks := MustSucceed2(db.svc.NewTimedStream(ctx, cfg))
		sCtx, cancel := signal.Isolated()
		DeferCleanup(cancel)
		in, out := confluencetestutil.Attach(w, 1)
		w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		DeferCleanup(func() {
			in.Close()
			Expect(sCtx.Wait()).To(Succeed())
		})
		return func(req writer.Request) writer.Response {
			GinkgoHelper()
			in.Inlet() <- req
			res := receive(ctx, out.Outlet())
			Expect(res.Err).ToNot(HaveOccurred())
			return res
		}, clocks
	}

	DescribeTable(
		"Should keep streaming under control, and store again once the disk "+
			"has room",
		func(ctx SpecContext, configure func(*writer.Config)) {
			cfg := controlConfig("task", 200, keys...)
			configure(&cfg)
			w := MustOpen(db.svc.Open(ctx, cfg))
			waiting := open(ctx, "waiting", 100, true)
			var transfers atomic.Int64
			DeferCleanup(db.OnControlUpdate(func(u controlUpdate) {
				transfers.Add(int64(len(u.Transfers)))
			}))
			seen := make(set.Set[telem.Alignment])
			for second := telem.TimeStamp(10); second < 19; second++ {
				db.setFull(second >= 13 && second < 16)
				Expect(write(waiting, second)).To(BeFalse())
				Expect(write(w, second)).To(BeTrue())
				values, at := streamed(ctx)
				Expect(values).To(Equal([]int64{int64(second), int64(second)}))
				Expect(seen).ToNot(HaveKey(at[0]))
				seen.Add(at[0])
				if !*cfg.EnableAutoCommit {
					_, authorized := MustSucceed2(w.Commit())
					Expect(authorized).To(BeTrue())
				}
			}
			Expect(transfers.Load()).To(BeZero())
			Expect(stored(ctx)).To(Equal([]int64{10, 11, 12, 16, 17, 18}))
		},
		Entry("with auto commit", func(cfg *writer.Config) {
			cfg.EnableAutoCommit = new(true)
		}),
		Entry("with explicit commits", func(*writer.Config) {}),
		Entry(
			"with a time for each channel, a sync of each commit, and an error for a "+
				"lack of control",
			func(cfg *writer.Config) {
				cfg.EnableAutoCommit = new(true)
				cfg.ErrOnUnauthorized = new(true)
				cfg.AutoIndexPersistInterval = writer.AlwaysIndexPersistOnAutoCommit
				cfg.TimeGroups = []channel.Keys{{keys[0]}, {keys[1]}}
			},
		),
	)

	DescribeTable("Should let another writer take one channel and give it back",
		func(ctx SpecContext, full bool, expected []int64) {
			task := open(ctx, "task", 100, true)
			cfg := controlConfig("other", 50, keys[1])
			cfg.EnableAutoCommit = new(true)
			other := MustOpen(db.svc.Open(ctx, cfg))
			// writes checks that task writes both channels, or the first alone.
			writes := func(second telem.TimeStamp, both bool) {
				GinkgoHelper()
				Expect(write(task, second)).To(Equal(both))
				fr := receive(ctx, db.writes.Outlet()).Frame
				first := fr.Get(keys[0]).Series
				Expect(first).To(HaveLen(1))
				Expect(first[0].Unmarshal[int64]()).To(Equal([]int64{int64(second)}))
				Expect(fr.Get(keys[1]).Series).To(HaveLen(lo.Ternary(both, 1, 0)))
			}
			setAuthority := func(authority control.Authority) {
				GinkgoHelper()
				Expect(other.SetAuthority(writer.Config{
					Authorities: []control.Authority{authority},
				})).To(Succeed())
			}
			writes(10, true)
			db.setFull(full)
			writes(11, true)
			setAuthority(200)
			writes(12, false)
			setAuthority(50)
			writes(13, true)
			db.setFull(false)
			writes(14, true)
			Expect(stored(ctx)).To(Equal(expected))
		},
		Entry("on a disk with room", false, []int64{10, 11, 12, 13, 14}),
		Entry("on a full disk", true, []int64{10, 14}),
	)

	DescribeTable("Should keep the samples from before the disk fills through a crash",
		func(ctx SpecContext, autoCommit bool) {
			disk := MustSucceed(fault.New(fault.Config{}))
			db = openTestDB(ctx, disk)
			key := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
				Key:      key,
				DataType: telem.Int64T,
			})).To(Succeed())
			keys = channel.Keys{channel.Key(key)}
			cfg := controlConfig("task", 200, keys...)
			cfg.EnableAutoCommit = new(autoCommit)
			cfg.AutoIndexPersistInterval = 10 * telem.Millisecond
			w := MustOpen(db.svc.Open(ctx, cfg))
			for second := telem.TimeStamp(10); second < 13; second++ {
				db.setFull(second == 12)
				Expect(w.Write(timedFrame(
					w, []telem.TimeStamp{second}, keys, telem.NewSeriesV(int64(second)),
				))).To(BeTrue())
			}
			if !autoCommit {
				MustCommit(w)
			}
			Eventually(func() []int64 {
				image := MustSucceed(disk.Crash(fault.CrashConfig{}))
				return openTestDB(ctx, image).values(ctx, telem.TimeRangeMax, key)
			}).Should(Equal([]int64{10, 11}))
		},
		Entry("with auto commit", true),
		Entry("with explicit commits", false),
	)

	DescribeTable("Should say at the next commit alone that a write was not saved",
		func(ctx SpecContext, withVirtual bool) {
			cfg := controlConfig("task", 200, keys...)
			if withVirtual {
				cfg.Keys = append(slices.Clone(keys), createVirtual(ctx))
			}
			send, clocks := flow(ctx, cfg)
			exec := func(req writer.Request) writer.Response {
				GinkgoHelper()
				res := send(req)
				Expect(res.Authorized).To(BeTrue())
				return res
			}
			for second := telem.TimeStamp(10); second < 16; second++ {
				db.setFull(second == 12 || second == 13)
				Expect(exec(writer.Request{
					Command: writer.CommandWrite,
					Frame: frame.NewMulti(
						channel.Keys{clocks[keys[0]], keys[0], keys[1]},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(second),
							telem.NewSeriesV(int64(second)),
							telem.NewSeriesV(int64(second)),
						},
					),
				}).Unsaved).To(BeFalse())
				streamed(ctx)
				if second%2 == 0 {
					continue
				}
				Expect(exec(writer.Request{Command: writer.CommandCommit}).Unsaved).
					To(Equal(second == 13))
			}
			Expect(stored(ctx)).To(Equal([]int64{10, 11, 14, 15}))
		},
		Entry("of stored channels", false),
		Entry("of stored and virtual channels", true),
	)

	It("Should not say that a write was not saved when it lacked control", func(
		ctx SpecContext,
	) {
		open(ctx, "holder", 200, true)
		send, clocks := flow(ctx, controlConfig("task", 100, keys...))
		db.setFull(true)
		Expect(send(writer.Request{
			Command: writer.CommandWrite,
			Frame: frame.NewMulti(
				channel.Keys{clocks[keys[0]], keys[0], keys[1]},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10),
					telem.NewSeriesV[int64](10),
					telem.NewSeriesV[int64](10),
				},
			),
		}).Authorized).To(BeFalse())
		Expect(send(writer.Request{Command: writer.CommandCommit}).Unsaved).
			To(BeFalse())
	})

	It("Should not say that a write was not saved when it held only virtual channels",
		func(ctx SpecContext) {
			virtual := createVirtual(ctx)
			send, _ := flow(ctx, controlConfig(
				"task", 200, append(slices.Clone(keys), virtual)...,
			))
			db.setFull(true)
			Expect(send(writer.Request{
				Command: writer.CommandWrite,
				Frame:   frame.NewUnary(virtual, telem.NewSeriesV[int64](10)),
			}).Authorized).To(BeTrue())
			Expect(send(writer.Request{Command: writer.CommandCommit}).Unsaved).
				To(BeFalse())
		})

	It("Should store the samples that no commit covers when the disk fills", func(
		ctx SpecContext,
	) {
		w := open(ctx, "task", 200, false)
		Expect(write(w, 10)).To(BeTrue())
		db.setFull(true)
		Expect(write(w, 11)).To(BeTrue())
		MustSucceed2(w.Commit())
		db.setFull(false)
		Expect(stored(ctx)).To(Equal([]int64{10}))
	})

	It("Should hand control to another writer while the disk is full, which stores "+
		"once the disk has room", func(ctx SpecContext) {
		first := open(ctx, "first", 200, true)
		second := open(ctx, "second", 100, true)
		Expect(write(first, 10)).To(BeTrue())
		Expect(dataValues(streamed(ctx))).To(Equal([]int64{10, 10}))
		db.setFull(true)
		Expect(write(first, 11)).To(BeTrue())
		Expect(dataValues(streamed(ctx))).To(Equal([]int64{11, 11}))
		Expect(second.SetAuthority(writer.Config{
			Authorities: []control.Authority{250},
		})).To(Succeed())
		Expect(write(first, 12)).To(BeFalse())
		Expect(write(second, 12)).To(BeTrue())
		Expect(dataValues(streamed(ctx))).To(Equal([]int64{12, 12}))
		db.setFull(false)
		Expect(write(first, 13)).To(BeFalse())
		Expect(write(second, 13)).To(BeTrue())
		Expect(dataValues(streamed(ctx))).To(Equal([]int64{13, 13}))
		Expect(stored(ctx)).To(Equal([]int64{10, 13}))
	})

	It("Should stream through a writer that opens while the disk is full, and store "+
		"once the disk has room", func(ctx SpecContext) {
		db.setFull(true)
		w := open(ctx, "late", 200, true)
		Expect(write(w, 10)).To(BeTrue())
		Expect(dataValues(streamed(ctx))).To(Equal([]int64{10, 10}))
		Expect(stored(ctx)).To(BeEmpty())
		db.setFull(false)
		Expect(write(w, 11)).To(BeTrue())
		Expect(dataValues(streamed(ctx))).To(Equal([]int64{11, 11}))
		Expect(stored(ctx)).To(Equal([]int64{11}))
	})

	It("Should refuse the writes of a time_of writer that opens while the disk is full",
		func(ctx SpecContext) {
			derived := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
				Key:      derived,
				DataType: telem.Int64T,
			})).To(Succeed())
			Expect(write(open(ctx, "source", 200, true), 10)).To(BeTrue())
			db.setFull(true)
			cfg := controlConfig("derived", 200, channel.Key(derived))
			cfg.TimeOf = keys[0]
			w := MustSucceed(db.svc.Open(ctx, cfg))
			Expect(w.Write(frame.NewUnary(
				channel.Key(derived), telem.NewSeriesV[int64](10),
			))).Error().To(MatchError(storage.ErrDiskFull))
			Expect(w.Close()).To(MatchError(storage.ErrDiskFull))
		})

	It("Should refuse a write that only stores until the disk has room",
		func(ctx SpecContext) {
			cfg := controlConfig("spool", 200, keys...)
			cfg.Mode, cfg.EnableAutoCommit = writer.ModePersistOnly, new(true)
			refused := MustSucceed(db.svc.Open(ctx, cfg))
			db.setFull(true)
			Expect(refused.Write(timedFrame(
				refused,
				[]telem.TimeStamp{10},
				keys,
				telem.NewSeriesV[int64](10),
				telem.NewSeriesV[int64](10),
			))).Error().To(MatchError(storage.ErrDiskFull))
			Expect(refused.Close()).To(MatchError(storage.ErrDiskFull))
			db.setFull(false)
			Expect(write(MustOpen(db.svc.Open(ctx, cfg)), 10)).To(BeTrue())
			Expect(stored(ctx)).To(Equal([]int64{10}))
		})

	DescribeTable(
		"Should store no sample of a time_of writer at the time of another",
		func(ctx SpecContext, steps ...func(source, derive func(second telem.TimeStamp))) {
			derived := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
				Key:      derived,
				DataType: telem.Int64T,
			})).To(Succeed())
			w := open(ctx, "source", 200, true)
			source := func(second telem.TimeStamp) {
				GinkgoHelper()
				Expect(write(w, second)).To(BeTrue())
			}
			source(10)
			cfg := controlConfig("derived", 200, channel.Key(derived))
			cfg.TimeOf, cfg.EnableAutoCommit = keys[0], new(true)
			d := MustSucceed(db.svc.Open(ctx, cfg))
			var failed error
			derive := func(second telem.TimeStamp) {
				if failed == nil {
					_, failed = d.Write(frame.NewUnary(
						channel.Key(derived), telem.NewSeriesV(int64(second)),
					))
				}
			}
			derive(10)
			for i, step := range steps {
				db.setFull(i == 1)
				step(source, derive)
			}
			Expect(d.Close()).To(MatchError(storage.ErrDiskFull))
			values := db.values(ctx, telem.TimeRangeMax, derived)
			Expect(failed).To(MatchError(storage.ErrDiskFull))
			Expect(db.stamps(ctx, derived)).To(Equal(lo.Map(
				values,
				func(v int64, _ int) telem.TimeStamp {
					return telem.TimeStamp(v) * telem.SecondTS
				},
			)), "values %v", values)
			Expect(values).To(ContainElement(int64(10)))
		},
		Entry("that is behind its source when the disk fills",
			func(source, derive func(telem.TimeStamp)) {
				source(11)
				source(12)
				derive(11)
			},
			func(source, derive func(telem.TimeStamp)) {
				source(13)
				derive(12)
				derive(13)
			},
			func(source, derive func(telem.TimeStamp)) {
				source(14)
				derive(14)
				source(15)
				derive(15)
			},
		),
		Entry("that is ahead of its source when the disk fills",
			func(source, derive func(telem.TimeStamp)) {
				source(11)
				derive(11)
				derive(12)
			},
			func(source, derive func(telem.TimeStamp)) {
				source(12)
				source(13)
				derive(13)
			},
			func(source, derive func(telem.TimeStamp)) {
				source(14)
				derive(14)
				source(15)
				derive(15)
			},
		),
		Entry("that writes nothing while the disk is full",
			func(source, derive func(telem.TimeStamp)) {
				source(11)
				derive(11)
			},
			func(source, _ func(telem.TimeStamp)) {
				source(12)
				source(13)
			},
			func(source, derive func(telem.TimeStamp)) {
				source(14)
				source(15)
				source(16)
				for second := telem.TimeStamp(12); second < 17; second++ {
					derive(second)
				}
			},
		),
	)

	DescribeTable(
		"Should store no sample of a time_of writer at the time of another when "+
			"its source lost a channel",
		func(ctx SpecContext, autoCommit bool) {
			derived := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
				Key:      derived,
				DataType: telem.Int64T,
			})).To(Succeed())
			source := open(ctx, "source", 200, autoCommit)
			Expect(write(source, 10)).To(BeTrue())
			cfg := controlConfig("derived", 200, channel.Key(derived))
			cfg.TimeOf, cfg.EnableAutoCommit = keys[0], new(true)
			d := MustSucceed(db.svc.Open(ctx, cfg))
			for value := int64(10); value < 13; value++ {
				Expect(d.Write(frame.NewUnary(
					channel.Key(derived), telem.NewSeriesV(value),
				))).To(BeTrue())
			}
			Expect(write(source, 11)).To(BeTrue())
			MustOpen(db.svc.Open(ctx, controlConfig("other", 250, keys[1])))
			db.setFull(true)
			Expect(write(source, 12)).To(BeFalse())
			db.setFull(false)
			Expect(write(source, 13)).To(BeFalse())
			Expect(write(source, 14)).To(BeFalse())
			if !autoCommit {
				MustSucceed2(source.Commit())
			}
			Expect(d.Close()).To(
				MatchError(cesium.ErrSamplesDropped),
				"stored at %v", db.stamps(ctx, derived),
			)
			values := db.values(ctx, telem.TimeRangeMax, derived)
			Expect(db.stamps(ctx, derived)).To(Equal(lo.Map(
				values,
				func(v int64, _ int) telem.TimeStamp {
					return telem.TimeStamp(v) * telem.SecondTS
				},
			)), "values %v", values)
			Expect(values).To(Equal([]int64{10, 11}))
		},
		Entry("with auto commit", true),
		Entry("with explicit commits", false),
	)

	DescribeTable(
		"Should store the uncommitted samples of a session that lost control",
		func(ctx SpecContext, lost int) {
			w := open(ctx, "first", 200, false)
			Expect(write(w, 10)).To(BeTrue())
			MustSucceed2(w.Commit())
			Expect(write(w, 11)).To(BeTrue())
			other := MustSucceed(db.svc.Open(
				ctx, controlConfig("other", 250, keys[:lost]...),
			))
			db.setFull(true)
			Expect(write(w, 12)).To(BeFalse())
			MustSucceed2(w.Commit())
			Expect(other.Close()).To(Succeed())
			db.setFull(false)
			Expect(write(w, 13)).To(BeTrue())
			MustSucceed2(w.Commit())
			for _, ch := range keys {
				key := cesium.ChannelKey(ch)
				Expect(db.values(ctx, telem.TimeRangeMax, key)).
					To(Equal([]int64{10, 11, 13}))
				Expect(db.stamps(ctx, key)).To(Equal([]telem.TimeStamp{
					10 * telem.SecondTS, 11 * telem.SecondTS, 13 * telem.SecondTS,
				}))
			}
		},
		Entry("on one channel", 1),
		Entry("on every channel", 2),
	)
})

// dataValues returns the values of a streamed frame without its alignments.
func dataValues(values []int64, _ []telem.Alignment) []int64 { return values }
