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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/unsafe"
)

var _ = Describe("Writers behind a source that changed hands and came back", func() {
	var (
		db           *cesium.DB
		idx, src, a  cesium.ChannelKey
		types        map[cesium.ChannelKey]telem.DataType
		first, later []telem.TimeStamp
	)
	// store writes the times ts as the samples of key, whose times go under clock.
	store := func(
		ctx context.Context,
		w *cesium.Writer,
		clock, key cesium.ChannelKey,
		ts ...telem.TimeStamp,
	) {
		GinkgoHelper()
		v := make([]int64, len(ts))
		for i, t := range ts {
			v[i] = int64(t)
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{clock, key},
			[]telem.Series{telem.NewSeriesV(ts...), telem.NewSeriesV(v...)},
		), nil))
	}
	openTimeOf := func(
		ctx context.Context,
		at telem.TimeStamp,
		autoCommit bool,
	) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types: types,
			Groups: []cesium.Group{
				{TimeOf: src, Keys: []cesium.ChannelKey{a}},
			},
			Start:            at,
			EnableAutoCommit: new(autoCommit),
		}))
	}
	// expectStored expects key to hold each of ts at its own time.
	expectStored := func(
		ctx context.Context,
		key cesium.ChannelKey,
		ts ...telem.TimeStamp,
	) {
		GinkgoHelper()
		for _, t := range ts {
			fr := MustSucceed(db.Read(ctx, t.Range(t+1), key))
			var got []int64
			for _, s := range fr.Get(key).Series {
				got = append(got, unsafe.CastSlice[byte, int64](s.Data)...)
			}
			Expect(got).To(Equal([]int64{int64(t)}))
		}
	}

	// BeforeEach stores first, 20, and later as src: a writer on idx, one on another
	// clock that takes src over, and the first writer again in the same stretch. The
	// segment of first is at the size cap, and that of 20 is not.
	BeforeEach(func(ctx SpecContext) {
		idx, src = GenerateChannelKey(), GenerateChannelKey()
		a = GenerateChannelKey()
		types = testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: src, DataType: telem.Int64T},
			testutil.Channel{Key: a, DataType: telem.Int64T},
		)
		first = []telem.TimeStamp{10, 11, 12, 13, 14, 15, 16, 17}
		later = []telem.TimeStamp{30, 31}
		db = mustOpenDBOnFS(
			ctx, xfs.NewMem(), cesium.WithClockKeys((&clockLease{}).take),
			cesium.WithFileSizeCap(64),
		)
		db.SetRecordedClocks([]cesium.ChannelKey{idx})
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx, src},
			Start:    10,
		}))
		store(ctx, w, idx, src, first...)
		MustSucceed2(w.Commit(ctx, nil))
		other := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:      types,
			Groups:     []cesium.Group{{Keys: []cesium.ChannelKey{src}}},
			Start:      20,
			Inheriting: true,
		}))
		Expect(db.Takeover(ctx, w, other, src)).To(Succeed())
		store(ctx, other, other.Clocks()[0], src, 20)
		MustSucceed2(other.Commit(ctx, nil))
		Expect(other.Close(ctx)).To(Succeed())
		store(ctx, w, idx, src, later...)
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		expectStored(ctx, src, slices.Concat(first, []telem.TimeStamp{20}, later)...)
	})

	DescribeTable("Should store the samples of a later writer after those of an "+
		"earlier one on both clocks", func(ctx SpecContext, autoCommit bool) {
		w := openTimeOf(ctx, 10, false)
		clock := w.Clocks()[0]
		store(ctx, w, clock, a, first[7], 20)
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		w = openTimeOf(ctx, 30, autoCommit)
		store(ctx, w, w.Clocks()[0], a, later...)
		if !autoCommit {
			MustSucceed2(w.Commit(ctx, nil))
		}
		Expect(w.Close(ctx)).To(Succeed())
		expectStored(ctx, a, first[7], 20, 30, 31)
	},
		Entry("at the write", true),
		Entry("at the commit", false),
	)

	It("Should store the samples of two writers in turn on one channel, each on its "+
		"own clock", func(ctx SpecContext) {
		clocks := []cesium.ChannelKey{idx, GenerateChannelKey()}
		types[clocks[1]] = telem.TimestampT
		db.SetRecordedClocks(clocks)
		turn := func(clock cesium.ChannelKey, ts ...telem.TimeStamp) {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    types,
				Clock:    clock,
				Channels: []cesium.ChannelKey{clock, a},
				Start:    ts[0],
			}))
			store(ctx, w, clock, a, ts...)
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
		// The step of the first clock goes on over the turn of the second one.
		turn(clocks[0], 100, 110, 120)
		turn(clocks[1], 125)
		turn(clocks[0], 130, 140)
		expectStored(ctx, a, 100, 110, 120, 125, 130, 140)
	})

	It("Should store on the first clock again in one session, after the commit that "+
		"filled a segment on it", func(ctx SpecContext) {
		w := openTimeOf(ctx, 10, false)
		clock := w.Clocks()[0]
		store(ctx, w, clock, a, first...)
		MustSucceed2(w.Commit(ctx, nil))
		store(ctx, w, clock, a, 20)
		MustSucceed2(w.Commit(ctx, nil))
		store(ctx, w, clock, a, later...)
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		expectStored(ctx, a, slices.Concat(first, []telem.TimeStamp{20}, later)...)
	})
})
