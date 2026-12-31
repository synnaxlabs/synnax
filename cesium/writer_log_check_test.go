// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"context"
	"encoding/binary"
	"math/rand/v2"
	"sync/atomic"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Pointer log writer check", func() {
	var (
		fs        xfs.FS
		failing   *atomic.Bool
		db        *cesium.DB
		stop      func()
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
	)
	// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
	BeforeEach(
		func() { DeferCleanup(func() { fs, db, stop, failing = nil, nil, nil, nil }) },
	)
	open := func(ctx context.Context, opts ...cesium.Option) {
		GinkgoHelper()
		db = MustOpenContext(cesium.Open(ctx, "", append([]cesium.Option{
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithRandom(rand.NewPCG(1, 2)),
			cesium.WithLogFileSize(minLogFileSize),
		}, opts...)...))
		stop = StartRun(db.Run)
	}
	reopen := func(ctx context.Context, opts ...cesium.Option) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx, opts...)
	}
	start := func(ctx context.Context, opts ...cesium.Option) {
		GinkgoHelper()
		failing = &atomic.Bool{}
		fs = failWhile(xfs.NewMem(), segmentSync, failing, syscall.EIO)
		open(ctx, opts...)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, data}
	}
	// frame holds the stamps of seconds on the clock, and each second as an int64 on
	// the data channel.
	frame := func(seconds ...telem.TimeStamp) cesium.Frame {
		values := make([]int64, len(seconds))
		for i, s := range seconds {
			values[i] = int64(s)
		}
		return telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(seconds...),
			telem.NewSeries(values),
		})
	}
	types := func() map[cesium.ChannelKey]telem.DataType {
		return testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)
	}
	// openWriter opens a writer of keys that starts at second start.
	openWriter := func(ctx context.Context, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    start * telem.SecondTS,
			Types:    types(),
		}))
	}
	// commit writes and commits the frame of seconds, and returns its values.
	commit := func(
		ctx context.Context,
		w *cesium.Writer,
		seconds ...telem.TimeStamp,
	) []int64 {
		GinkgoHelper()
		MustSucceed2(w.Write(ctx, frame(seconds...), nil))
		MustSucceed2(w.Commit(ctx, nil))
		return lo.Map(seconds, func(s telem.TimeStamp, _ int) int64 {
			return int64(s)
		})
	}
	// values reads the data channel and returns each value.
	values := func(ctx context.Context) []int64 {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
		var out []int64
		for _, s := range fr.Get(data).Series {
			for i := 0; i+8 <= len(s.Data); i += 8 {
				out = append(out, int64(binary.LittleEndian.Uint64(s.Data[i:])))
			}
		}
		return out
	}

	DescribeTable("Should keep only the synced samples after a failed segment sync, "+
		"also across a reopen", func(ctx SpecContext, synced, next []telem.TimeStamp) {
		start(ctx)
		w := openWriter(ctx, 10)
		want, series := make([]int64, 0, len(synced)+len(next)), 0
		if len(synced) > 0 {
			want = append(want, commit(ctx, w, synced...)...)
			series++
			Expect(w.Sync(ctx)).To(Succeed())
		}
		commit(ctx, w, 12, 13)
		failing.Store(true)
		Expect(w.Sync(ctx)).To(MatchError(syscall.EIO))
		failing.Store(false)
		Expect(w.Close(ctx)).To(MatchError(syscall.EIO))
		Expect(values(ctx)).To(HaveExactElements(want))
		if len(next) > 0 {
			w = openWriter(ctx, next[0])
			want = append(want, commit(ctx, w, next...)...)
			series++
			Expect(w.Close(ctx)).To(Succeed())
		}
		reopen(ctx)
		Expect(values(ctx)).To(HaveExactElements(want))
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
		Expect(fr.Get(data).Series).To(HaveLen(series), "one for each writer")
	},
		Entry("of the first commit of a writer", nil, nil),
		Entry("of a later commit", []telem.TimeStamp{10, 11}, nil),
		Entry(
			"of a later commit, with a next writer before the reopen",
			[]telem.TimeStamp{10, 11},
			[]telem.TimeStamp{20},
		),
	)

	DescribeTable("Should refuse a frame that leaves out a data channel of its clock",
		func(ctx SpecContext, opts []cesium.Option) {
			start(ctx, opts...)
			w := openWriter(ctx, 10)
			MustSucceed2(w.Write(ctx, frame(10, 11), nil))
			Expect(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{idx},
				[]telem.Series{telem.NewSeriesSecondsTSV(12, 13, 14)},
			), nil)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("frame has no series for the channel")),
			))
			Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
		},
		Entry("pointer log", nil),
	)

	DescribeTable("Should delete a clock with the key that it times, across a reopen",
		func(ctx SpecContext, removed bool) {
			start(ctx)
			w := openWriter(ctx, 10)
			commit(ctx, w, 10, 11)
			Expect(w.Close(ctx)).To(Succeed())
			Expect(db.Delete(keys)).To(Succeed())
			live := ContainElement(HaveField("Deleted", false))
			Expect(db.Keys()).ToNot(live)
			if removed {
				// The clock waits for its data channel, so one pass that skips it at
				// first leaves its files.
				Eventually(db.Keys).Should(BeEmpty())
			}
			reopen(ctx)
			Expect(db.Keys()).ToNot(live)
			if removed {
				Expect(db.Keys()).To(BeEmpty())
			}
			Expect(db.WaitRemoved(ctx, keys)).To(Succeed())
			// The directory of a key can outlast the wait.
			Eventually(db.Keys).Should(BeEmpty())
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
			for _, k := range keys {
				Expect(fr.Get(k).Series).To(BeEmpty(), "key %d", k)
			}
		},
		Entry("at once", false),
		Entry("after the removal of their files", true),
	)

	DescribeTable(
		"Should refuse a writer of a clock that a delete keeps for a key that it times",
		func(ctx SpecContext, opts []cesium.Option) {
			start(ctx, opts...)
			w := openWriter(ctx, 10)
			MustSucceed2(w.Write(ctx, frame(10, 11), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(db.Delete([]cesium.ChannelKey{idx})).To(Succeed())
			Expect(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{idx},
				Clock:    idx,
				Start:    20 * telem.SecondTS,
				Types:    types(),
			})).Error().To(MatchError(cesium.ErrChannelNotFound))
		},
		Entry("pointer log", nil),
	)
})
