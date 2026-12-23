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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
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
		keys = nil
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
	// streamed returns the value and the alignment that the next frame of the relay
	// holds for each key, and checks that the frame holds the time of each.
	streamed := func(ctx SpecContext) (values []int64, at []telem.Alignment) {
		GinkgoHelper()
		// A write that lacks control streams a frame with no series.
		var res relay.Response
		for res.Frame.Empty() {
			res = receive(ctx, db.writes.Outlet())
		}
		for _, key := range keys {
			series := res.Frame.Get(key).Series
			Expect(series).To(HaveLen(1))
			times := res.Frame.Get(channel.Key(series[0].Clock)).Series
			Expect(times).To(HaveLen(1))
			Expect(times[0].Alignment).To(Equal(series[0].Alignment))
			values = append(values, series[0].Unmarshal[int64]()...)
			at = append(at, series[0].Alignment)
		}
		return values, at
	}
	stored := func(ctx SpecContext) []int64 {
		GinkgoHelper()
		return db.values(ctx, telem.TimeRangeMax, cesium.ChannelKey(keys[0]))
	}

	DescribeTable("Should keep streaming under control, and store again once the disk "+
		"has room",
		func(ctx SpecContext, autoCommit bool) {
			w := open(ctx, "task", 200, autoCommit)
			waiting := open(ctx, "waiting", 100, autoCommit)
			var transfers int
			DeferCleanup(db.OnControlUpdate(func(u controlUpdate) {
				transfers += len(u.Transfers)
			}))
			seen := make(map[telem.Alignment]bool)
			for second := telem.TimeStamp(10); second < 19; second++ {
				db.setFull(second >= 13 && second < 16)
				Expect(write(waiting, second)).To(BeFalse())
				Expect(write(w, second)).To(BeTrue())
				values, at := streamed(ctx)
				Expect(values).To(Equal([]int64{int64(second), int64(second)}))
				Expect(seen).ToNot(HaveKey(at[0]))
				seen[at[0]] = true
				if !autoCommit {
					_, authorized := MustSucceed2(w.Commit())
					Expect(authorized).To(BeTrue())
				}
			}
			Expect(transfers).To(BeZero())
			Expect(stored(ctx)).To(Equal([]int64{10, 11, 12, 16, 17, 18}))
		},
		Entry("with auto commit", true),
		Entry("with explicit commits", false),
	)

	DescribeTable("Should say at the next commit alone that a write was not saved",
		func(ctx SpecContext, withVirtual bool) {
			cfg := controlConfig("task", 200, keys...)
			if withVirtual {
				virtual := GenerateChannelKey()
				Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
					Key:      virtual,
					Virtual:  true,
					DataType: telem.Int64T,
				})).To(Succeed())
				cfg.Keys = append(slices.Clone(keys), channel.Key(virtual))
			}
			w, clocks := MustSucceed2(db.svc.NewTimedStream(ctx, cfg))
			sCtx, cancel := signal.Isolated()
			DeferCleanup(cancel)
			in, out := confluencetestutil.Attach(w, 1)
			w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			exec := func(req writer.Request) writer.Response {
				GinkgoHelper()
				in.Inlet() <- req
				res := receive(ctx, out.Outlet())
				Expect(res.Err).ToNot(HaveOccurred())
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
			in.Close()
			Expect(sCtx.Wait()).To(Succeed())
			Expect(stored(ctx)).To(Equal([]int64{10, 11, 14, 15}))
		},
		Entry("of stored channels", false),
		Entry("of stored and virtual channels", true),
	)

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
			closed := d.Close()
			values := db.values(ctx, telem.TimeRangeMax, derived)
			Expect(failed).To(MatchError(storage.ErrDiskFull))
			Expect(closed).To(MatchError(storage.ErrDiskFull))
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
})

// dataValues returns the values of a streamed frame without its alignments.
func dataValues(values []int64, _ []telem.Alignment) []int64 { return values }
