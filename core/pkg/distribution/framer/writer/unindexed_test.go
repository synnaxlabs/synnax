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
	"context"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Channels with no index", func() {
	var (
		fsys fs.FS
		db   *testDB
		// clockKeys counts the clock keys that storage leased.
		clockKeys atomic.Uint32
	)
	// take leases n clock keys that name no channel.
	take := func(_ context.Context, n int) ([]cesium.ChannelKey, error) {
		keys := make([]cesium.ChannelKey, n)
		for i := range keys {
			keys[i] = uint32(
				channel.NewKey(1, channel.LocalKey(1_000_000+clockKeys.Add(1))),
			)
		}
		return keys, nil
	}
	openDB := func(ctx SpecContext) {
		GinkgoHelper()
		db = openTestDB(ctx, fsys, true, cesium.WithClockKeys(take))
		db.SetRecordedClocks(nil)
	}
	BeforeEach(func(ctx SpecContext) {
		fsys = fs.NewMem()
		openDB(ctx)
	})
	data := func(ctx SpecContext) channel.Key {
		GinkgoHelper()
		key := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
			Key:      key,
			DataType: telem.Int64T,
		})).To(Succeed())
		return channel.Key(key)
	}
	open := func(ctx SpecContext, cfg writer.Config) (*writer.Writer, error) {
		if cfg.ControlSubject.Key == "" {
			cfg.ControlSubject = testSubject
		}
		cfg.EnableAutoCommit = new(false)
		cfg.Sync = new(true)
		return db.svc.Open(context.WithoutCancel(ctx), cfg)
	}
	mustOpen := func(ctx SpecContext, cfg writer.Config) *writer.Writer {
		GinkgoHelper()
		w := MustSucceed(open(ctx, cfg))
		DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
		return w
	}
	// timed returns the frame of the samples of key, at the seconds of stamps, with the
	// stamps under clock.
	timed := func(
		clock, key channel.Key,
		stamps []telem.TimeStamp,
		samples ...int64,
	) frame.Frame {
		return frame.NewMulti(
			channel.Keys{clock, key},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(stamps...),
				telem.NewSeries(samples),
			},
		)
	}
	seconds := func(s ...telem.TimeStamp) []telem.TimeStamp { return s }
	// read returns the samples of key, and the clock of each of its series.
	read := func(ctx SpecContext, key channel.Key) ([]int64, []uint32) {
		GinkgoHelper()
		series := MustSucceed(db.Read(ctx, telem.TimeRangeMax, uint32(key))).
			Get(uint32(key)).Series
		var (
			samples []int64
			clocks  []uint32
		)
		for _, s := range series {
			samples = append(samples, s.Unmarshal[int64]()...)
			clocks = append(clocks, s.Clock)
		}
		return samples, clocks
	}
	commit := func(w *writer.Writer) {
		GinkgoHelper()
		_, authorized := MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
	}

	It("Should write a channel with no index on the clock that storage picks", func(
		ctx SpecContext,
	) {
		k := data(ctx)
		w := mustOpen(ctx, writer.Config{Keys: channel.Keys{k}, Start: telem.SecondTS})
		clock := MustBeOk(w.Clocks()[k])
		Expect(clock).ToNot(BeZero())
		Expect(w.Write(timed(clock, k, seconds(1, 2), 10, 20))).To(BeTrue())
		commit(w)
		samples, clocks := read(ctx, k)
		Expect(samples).To(Equal([]int64{10, 20}))
		Expect(clocks).To(Equal([]uint32{uint32(clock)}))
	})

	It("Should keep the samples of a channel with no index across a reopen", func(
		ctx SpecContext,
	) {
		k := data(ctx)
		w := MustSucceed(open(ctx, writer.Config{
			Keys:  channel.Keys{k},
			Start: telem.SecondTS,
		}))
		clock := w.Clocks()[k]
		Expect(w.Write(timed(clock, k, seconds(1, 2), 10, 20))).To(BeTrue())
		commit(w)
		Expect(w.Close()).To(Succeed())
		Expect(db.Close(ctx)).To(Succeed())
		openDB(ctx)
		samples, clocks := read(ctx, k)
		Expect(samples).To(Equal([]int64{10, 20}))
		Expect(clocks).To(Equal([]uint32{uint32(clock)}))
	})

	It("Should refuse a write of a channel with no index that holds no time", func(
		ctx SpecContext,
	) {
		k := data(ctx)
		w := MustSucceed(open(ctx, writer.Config{
			Keys:  channel.Keys{k},
			Start: telem.SecondTS,
		}))
		Expect(w.Write(frame.NewUnary(k, telem.NewSeriesV[int64](1)))).Error().
			To(MatchError(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("has no index channel")),
			)))
		Expect(w.Close()).To(MatchError(validate.ErrValidation))
	})

	It("Should give each time group of channels with no index its own clock", func(
		ctx SpecContext,
	) {
		a, b, c := data(ctx), data(ctx), data(ctx)
		w := mustOpen(ctx, writer.Config{
			Keys:       channel.Keys{a, b, c},
			Start:      telem.SecondTS,
			TimeGroups: []channel.Keys{{a, b}, {c}},
		})
		clocks := w.Clocks()
		Expect(clocks[a]).To(Equal(clocks[b]))
		Expect(clocks[c]).ToNot(Equal(clocks[a]))
		Expect(w.Write(frame.NewMulti(
			channel.Keys{clocks[a], a, b},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(1),
				telem.NewSeriesV[int64](1),
				telem.NewSeriesV[int64](2),
			},
		))).To(BeTrue())
		Expect(w.Write(timed(clocks[c], c, seconds(3), 3))).To(BeTrue())
		commit(w)
		Expect(read(ctx, b)).To(Equal([]int64{2}))
		samples, cClocks := read(ctx, c)
		Expect(samples).To(Equal([]int64{3}))
		Expect(cClocks).To(Equal([]uint32{uint32(clocks[c])}))
	})

	It("Should refuse a writer of lower authority on a channel with no index", func(
		ctx SpecContext,
	) {
		k := data(ctx)
		high := mustOpen(ctx, writer.Config{
			Keys:           channel.Keys{k},
			Start:          telem.SecondTS,
			Authorities:    []control.Authority{control.AuthorityAbsolute},
			ControlSubject: control.Subject{Key: "high"},
		})
		low := mustOpen(ctx, writer.Config{
			Keys:           channel.Keys{k},
			Start:          telem.SecondTS,
			Authorities:    []control.Authority{10},
			ControlSubject: control.Subject{Key: "low"},
		})
		Expect(low.Write(timed(low.Clocks()[k], k, seconds(5), 50))).To(BeFalse())
		Expect(high.Write(timed(high.Clocks()[k], k, seconds(1), 10))).To(BeTrue())
		commit(high)
		samples, _ := read(ctx, k)
		Expect(samples).To(Equal([]int64{10}))
	})

	It("Should fail, not skip, a write of a channel with no index that another "+
		"session holds on another clock", func(ctx SpecContext) {
		k := data(ctx)
		first := mustOpen(ctx, writer.Config{
			Keys:           channel.Keys{k},
			Start:          telem.SecondTS,
			Authorities:    []control.Authority{10},
			ControlSubject: control.Subject{Key: "first"},
		})
		Expect(first.Write(timed(first.Clocks()[k], k, seconds(1), 10))).To(BeTrue())
		commit(first)
		second := MustSucceed(open(ctx, writer.Config{
			Keys:           channel.Keys{k},
			Start:          5 * telem.SecondTS,
			Authorities:    []control.Authority{control.AuthorityAbsolute},
			ControlSubject: control.Subject{Key: "second"},
		}))
		Expect(second.Clocks()[k]).ToNot(Equal(first.Clocks()[k]))
		Expect(second.Write(timed(second.Clocks()[k], k, seconds(5), 50))).Error().
			To(MatchError(ContainSubstring("held by another writer")))
		Expect(
			second.Close(),
		).To(MatchError(ContainSubstring("held by another writer")))
		samples, _ := read(ctx, k)
		Expect(samples).To(Equal([]int64{10}))
	})
})
