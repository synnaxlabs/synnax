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
		db = mustOpenDBOnFS(ctx, fs.NewMem())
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
			for second := telem.TimeStamp(10); second < 22; second++ {
				db.full.Store(
					second >= 13 && second < 16 || second >= 18 && second < 20,
				)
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
			Expect(stored(ctx)).To(Equal([]int64{10, 11, 12, 16, 17, 20, 21}))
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

	It("Should count as recorded only what it stores", func(ctx SpecContext) {
		// Each write holds a sample of both channels and a stamp.
		const size = 3 * telem.Size(8)
		refused := open(ctx, "refused", 100, true)
		w := open(ctx, "task", 200, true)
		Expect(db.svc.Recorded()).To(BeZero())
		Expect(write(w, 10)).To(BeTrue())
		Expect(db.svc.Recorded()).To(Equal(size))
		db.full.Store(true)
		Expect(write(w, 11)).To(BeTrue())
		Expect(db.svc.Recorded()).To(Equal(size))
		db.full.Store(false)
		Expect(write(w, 12)).To(BeTrue())
		Expect(db.svc.Recorded()).To(Equal(2 * size))
		Expect(write(refused, 13)).To(BeFalse())
		Expect(db.svc.Recorded()).To(Equal(2 * size))
	})

	It("Should count a write as recorded once, before its commit", func(
		ctx SpecContext,
	) {
		w := open(ctx, "task", 200, false)
		Expect(write(w, 10)).To(BeTrue())
		Expect(db.svc.Recorded()).To(Equal(telem.Size(24)))
		_, authorized := MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
		Expect(db.svc.Recorded()).To(Equal(telem.Size(24)))
	})

	DescribeTable("Should count the samples of each mode that stores",
		func(ctx SpecContext, mode writer.Mode, expected telem.Size) {
			cfg := controlConfig("task", 200, keys...)
			cfg.EnableAutoCommit = new(true)
			cfg.Mode = mode
			w := MustOpen(db.svc.Open(ctx, cfg))
			Expect(write(w, 10)).To(BeTrue())
			Expect(db.svc.Recorded()).To(Equal(expected))
		},
		Entry("persist and stream", writer.ModePersistStream, telem.Size(24)),
		Entry("persist only", writer.ModePersistOnly, telem.Size(24)),
		Entry("stream only", writer.ModeStreamOnly, telem.Size(0)),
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
			db.full.Store(full)
			writes(11, true)
			setAuthority(200)
			writes(12, false)
			setAuthority(50)
			writes(13, true)
			db.full.Store(false)
			writes(14, true)
			Expect(stored(ctx)).To(Equal(expected))
		},
		Entry("on a disk with room", false, []int64{10, 11, 12, 13, 14}),
		Entry("on a full disk", true, []int64{10, 14}),
	)

	DescribeTable("Should keep the samples from before the disk fills through a crash",
		func(ctx SpecContext, autoCommit bool) {
			disk := MustSucceed(fault.New(fault.Config{}))
			db = mustOpenDBOnFS(ctx, disk)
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
				db.full.Store(second == 12)
				Expect(w.Write(timedFrame(
					w, []telem.TimeStamp{second}, keys, telem.NewSeriesV(int64(second)),
				))).To(BeTrue())
			}
			if !autoCommit {
				MustCommit(w)
			}
			Eventually(func() []int64 {
				image := MustSucceed(disk.Crash(fault.CrashConfig{}))
				return mustOpenDBOnFS(ctx, image).values(ctx, telem.TimeRangeMax, key)
			}).Should(Equal([]int64{10, 11}))
		},
		Entry("with auto commit", true),
		Entry("with explicit commits", false),
	)

	DescribeTable(
		"Should say only at the write and at the next commit that it was not saved",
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
				db.full.Store(second == 12 || second == 13)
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
				}).Unsaved).To(Equal(second == 12 || second == 13))
				streamed(ctx)
				Expect(exec(writer.Request{
					Command: writer.CommandSetAuthority,
					Config:  writer.Config{Authorities: []control.Authority{200}},
				}).Unsaved).To(BeFalse())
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

	DescribeTable("Should say on the writer whether the last write was not saved",
		func(ctx SpecContext, sync bool) {
			cfg := controlConfig("task", 200, keys...)
			cfg.EnableAutoCommit, cfg.Sync = new(true), new(sync)
			w := MustOpen(db.svc.Open(ctx, cfg))
			Expect(w.Unsaved()).To(BeFalse())
			for second := telem.TimeStamp(10); second < 15; second++ {
				full := second == 11 || second == 12
				db.full.Store(full)
				Expect(write(w, second)).To(BeTrue())
				streamed(ctx)
				Expect(w.Unsaved()).To(Equal(full && sync))
			}
		},
		Entry("with sync", true),
		Entry("without sync", false),
	)

	It("Should not say that a write was not saved when it lacked control", func(
		ctx SpecContext,
	) {
		open(ctx, "holder", 200, true)
		send, clocks := flow(ctx, controlConfig("task", 100, keys...))
		db.full.Store(true)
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
		})).To(And(
			HaveField("Authorized", false),
			HaveField("Unsaved", false),
		))
		Expect(send(writer.Request{Command: writer.CommandCommit}).Unsaved).
			To(BeFalse())
	})

	It("Should not say that a write was not saved when it held only virtual channels",
		func(ctx SpecContext) {
			virtual := createVirtual(ctx)
			send, _ := flow(ctx, controlConfig(
				"task", 200, append(slices.Clone(keys), virtual)...,
			))
			db.full.Store(true)
			Expect(send(writer.Request{
				Command: writer.CommandWrite,
				Frame:   frame.NewUnary(virtual, telem.NewSeriesV[int64](10)),
			})).To(And(
				HaveField("Authorized", true),
				HaveField("Unsaved", false),
			))
			Expect(send(writer.Request{Command: writer.CommandCommit}).Unsaved).
				To(BeFalse())
		})

	It("Should store the samples that no commit covers when the disk fills", func(
		ctx SpecContext,
	) {
		w := open(ctx, "task", 200, false)
		Expect(write(w, 10)).To(BeTrue())
		db.full.Store(true)
		Expect(write(w, 11)).To(BeTrue())
		MustSucceed2(w.Commit())
		db.full.Store(false)
		Expect(stored(ctx)).To(Equal([]int64{10}))
	})

	It("Should leave the time that was not saved free for a later write", func(
		ctx SpecContext,
	) {
		w := open(ctx, "task", 200, true)
		for second := telem.TimeStamp(10); second < 16; second++ {
			db.full.Store(second == 12 || second == 13)
			Expect(write(w, second)).To(BeTrue())
		}
		cfg := controlConfig("fill", 100, keys...)
		cfg.Mode, cfg.EnableAutoCommit = writer.ModePersistOnly, new(true)
		cfg.Start = 12 * telem.SecondTS
		fill := MustOpen(db.svc.Open(ctx, cfg))
		Expect(fill.Write(timedFrame(
			fill,
			[]telem.TimeStamp{12, 13},
			keys,
			telem.NewSeriesV[int64](12, 13),
			telem.NewSeriesV[int64](12, 13),
		))).To(BeTrue())
		Expect(stored(ctx)).To(Equal([]int64{10, 11, 12, 13, 14, 15}))
	})

	It("Should hand control to another writer while the disk is full, which stores "+
		"once the disk has room", func(ctx SpecContext) {
		first := open(ctx, "first", 200, true)
		second := open(ctx, "second", 100, true)
		Expect(write(first, 10)).To(BeTrue())
		Expect(dataValues(streamed(ctx))).To(Equal([]int64{10, 10}))
		db.full.Store(true)
		Expect(write(first, 11)).To(BeTrue())
		Expect(dataValues(streamed(ctx))).To(Equal([]int64{11, 11}))
		Expect(second.SetAuthority(writer.Config{
			Authorities: []control.Authority{250},
		})).To(Succeed())
		Expect(write(first, 12)).To(BeFalse())
		Expect(write(second, 12)).To(BeTrue())
		Expect(dataValues(streamed(ctx))).To(Equal([]int64{12, 12}))
		db.full.Store(false)
		Expect(write(first, 13)).To(BeFalse())
		Expect(write(second, 13)).To(BeTrue())
		Expect(dataValues(streamed(ctx))).To(Equal([]int64{13, 13}))
		Expect(stored(ctx)).To(Equal([]int64{10, 13}))
	})

	It("Should stream through a writer that opens while the disk is full, and store "+
		"once the disk has room", func(ctx SpecContext) {
		db.full.Store(true)
		w := open(ctx, "late", 200, true)
		Expect(write(w, 10)).To(BeTrue())
		Expect(dataValues(streamed(ctx))).To(Equal([]int64{10, 10}))
		Expect(stored(ctx)).To(BeEmpty())
		db.full.Store(false)
		Expect(write(w, 11)).To(BeTrue())
		Expect(dataValues(streamed(ctx))).To(Equal([]int64{11, 11}))
		Expect(stored(ctx)).To(Equal([]int64{11}))
	})

	DescribeTable("Should store again once a delete of most of the open file of the "+
		"writer gave its space back", func(ctx SpecContext, writes bool) {
		mem := fs.NewMem()
		db = mustOpenDBOnFS(ctx, mem)
		key := db.createStored(ctx, telem.Int64T)
		keys = channel.Keys{channel.Key(key)}
		cfg := controlConfig("task", 200, keys...)
		cfg.EnableAutoCommit = new(true)
		// The delete takes only samples that are durable.
		cfg.AutoIndexPersistInterval = writer.AlwaysIndexPersistOnAutoCommit
		w := MustOpen(db.svc.Open(ctx, cfg))
		put := func(first, n int) {
			GinkgoHelper()
			seconds, values := make([]telem.TimeStamp, n), make([]int64, n)
			for i := range n {
				seconds[i], values[i] = telem.TimeStamp(first+i), int64(first+i)
			}
			Expect(w.Write(
				timedFrame(w, seconds, keys, telem.NewSeries(values)),
			)).To(BeTrue())
		}
		// checkDisk sets the disk full while the files of key take more than room.
		const room = 1 << 18
		checkDisk := func() bool {
			GinkgoHelper()
			var size int64
			for _, info := range MustSucceed(mem.List(keys[0].String())) {
				size += info.Size()
			}
			db.full.Store(size > room)
			return size > room
		}
		const n = 1 << 16
		put(1, n)
		Expect(checkDisk()).To(BeTrue())
		if writes {
			put(n+1, 1)
		}
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{key},
			nil,
			telem.SecondTS.Range((n-9)*telem.SecondTS),
		)).To(Succeed())
		Eventually(checkDisk).Should(BeFalse())
		put(n+2, 1)
		Expect(stored(ctx)).To(Equal([]int64{
			n - 9, n - 8, n - 7, n - 6, n - 5, n - 4, n - 3, n - 2, n - 1, n, n + 2,
		}))
	},
		Entry("with no write while the disk is full", false),
		Entry("with a write that only streams while the disk is full", true),
	)

	DescribeTable("Should refuse the writes of a time_of writer while the disk is full",
		func(ctx SpecContext, fullAtOpen bool) {
			derived := channel.Key(db.createStored(ctx, telem.Int64T))
			Expect(write(open(ctx, "source", 200, true), 10)).To(BeTrue())
			db.full.Store(fullAtOpen)
			cfg := controlConfig("derived", 200, derived)
			cfg.TimeOf = keys[0]
			w := MustSucceed(db.svc.Open(ctx, cfg))
			db.full.Store(true)
			Expect(w.Write(timedFrame(
				w,
				[]telem.TimeStamp{10},
				channel.Keys{derived},
				telem.NewSeriesV[int64](10),
			))).Error().To(MatchError(storage.ErrDiskFull))
			Expect(w.Close()).To(MatchError(storage.ErrDiskFull))
			Expect(db.stamps(ctx, cesium.ChannelKey(derived))).To(BeEmpty())
		},
		Entry("that opens before the disk fills", false),
		Entry("that opens on the full disk", true),
	)

	It("Should store each sample of a time_of writer at its time when the disk was "+
		"full between two writes", func(ctx SpecContext) {
		derived := channel.Key(db.createStored(ctx, telem.Int64T))
		source := open(ctx, "source", 200, true)
		Expect(write(source, 10)).To(BeTrue())
		Expect(write(source, 11)).To(BeTrue())
		cfg := controlConfig("derived", 200, derived)
		cfg.TimeOf, cfg.EnableAutoCommit = keys[0], new(true)
		w := MustOpen(db.svc.Open(ctx, cfg))
		derive := func(second telem.TimeStamp) {
			GinkgoHelper()
			Expect(w.Write(timedFrame(
				w,
				[]telem.TimeStamp{second},
				channel.Keys{derived},
				telem.NewSeriesV(int64(second)),
			))).To(BeTrue())
		}
		derive(10)
		db.full.Store(true)
		Expect(write(source, 12)).To(BeTrue())
		db.full.Store(false)
		Expect(write(source, 13)).To(BeTrue())
		derive(11)
		derive(13)
		key := cesium.ChannelKey(derived)
		Expect(db.values(ctx, telem.TimeRangeMax, key)).To(Equal([]int64{10, 11, 13}))
		Expect(db.stamps(ctx, key)).To(Equal([]telem.TimeStamp{
			10 * telem.SecondTS, 11 * telem.SecondTS, 13 * telem.SecondTS,
		}))
	})

	It("Should refuse a write that only stores until the disk has room",
		func(ctx SpecContext) {
			cfg := controlConfig("spool", 200, keys...)
			cfg.Mode, cfg.EnableAutoCommit = writer.ModePersistOnly, new(true)
			refused := MustSucceed(db.svc.Open(ctx, cfg))
			db.full.Store(true)
			Expect(refused.Write(timedFrame(
				refused,
				[]telem.TimeStamp{10},
				keys,
				telem.NewSeriesV[int64](10),
				telem.NewSeriesV[int64](10),
			))).Error().To(MatchError(storage.ErrDiskFull))
			Expect(refused.Close()).To(MatchError(storage.ErrDiskFull))
			db.full.Store(false)
			Expect(write(MustOpen(db.svc.Open(ctx, cfg)), 10)).To(BeTrue())
			Expect(stored(ctx)).To(Equal([]int64{10}))
		})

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
			db.full.Store(true)
			Expect(write(w, 12)).To(BeFalse())
			MustSucceed2(w.Commit())
			Expect(other.Close()).To(Succeed())
			db.full.Store(false)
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
