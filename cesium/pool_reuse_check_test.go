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
	"strconv"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: reads of keys after a read gives back its cursor", func() {
	const samples = 200
	var (
		db    *cesium.DB
		idx   cesium.ChannelKey
		data  []cesium.Channel
		empty cesium.ChannelKey
	)
	BeforeEach(func() {
		DeferCleanup(func() { db = nil })
	})
	// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
	BeforeEach(func() { DeferCleanup(func() { db = nil }) })
	// value is sample n of the key at position k of data, which holds no part of the
	// values of the other keys.
	value := func(k, n int) string {
		if data[k].DataType == telem.StringT {
			prefix := "s" + strconv.Itoa(k) + "-"
			return prefix + strings.Repeat("y", n%5) + strconv.Itoa(n)
		}
		return strconv.Itoa((k+1)*1_000_000 + n)
	}
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
		idx = GenerateChannelKey()
		data = make([]cesium.Channel, 0, 4)
		for _, dt := range []telem.DataType{
			telem.Int64T, telem.StringT, telem.Int64T, telem.StringT,
		} {
			data = append(data, cesium.Channel{
				Key: GenerateChannelKey(), Index: idx, DataType: dt,
			})
		}
		emptyIdx := GenerateChannelKey()
		empty = GenerateChannelKey()
		Expect(db.CreateChannel(ctx, append(
			[]cesium.Channel{
				{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				{Key: emptyIdx, IsIndex: true, DataType: telem.TimestampT},
				{Key: empty, Index: emptyIdx, DataType: telem.Int64T},
			},
			data...,
		)...)).To(Succeed())
		keys := make([]cesium.ChannelKey, 0, 1+len(data))
		keys = append(keys, idx)
		for _, ch := range data {
			keys = append(keys, ch.Key)
		}
		// Four writers of 50 samples each put the samples of each key in four segments.
		for from := 1; from <= samples; from += 50 {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    telem.TimeStamp(from) * telem.SecondTS,
			}))
			stamps := make([]telem.TimeStamp, 0, 50)
			for n := from; n < from+50; n++ {
				stamps = append(stamps, telem.TimeStamp(n))
			}
			series := []telem.Series{telem.NewSeriesSecondsTSV(stamps...)}
			for k, ch := range data {
				if ch.DataType == telem.StringT {
					strs := make([]string, 0, 50)
					for n := from; n < from+50; n++ {
						strs = append(strs, value(k, n))
					}
					series = append(series, telem.NewSeries(strs))
					continue
				}
				nums := make([]int64, 0, 50)
				for n := from; n < from+50; n++ {
					nums = append(nums, int64(MustSucceed(strconv.Atoi(value(k, n)))))
				}
				series = append(series, telem.NewSeries(nums))
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
	})
	// read reads key in bounds with an iterator of steps of seven samples, and returns
	// each value as text.
	read := func(
		ctx context.Context,
		key cesium.ChannelKey,
		bounds telem.TimeRange,
	) []string {
		GinkgoHelper()
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:        bounds,
			Channels:      []cesium.ChannelKey{key},
			AutoChunkSize: 7,
		}))
		var got []string
		for ok := iter.SeekFirst(ctx); ok; ok = iter.Next(ctx, cesium.AutoSpan) {
			for _, s := range iter.Value().Get(key).Series {
				if s.DataType == telem.StringT {
					for j := range int(s.Len()) {
						got = append(got, string(s.At(j)))
					}
					continue
				}
				for _, v := range s.Unmarshal[int64]() {
					got = append(got, strconv.FormatInt(v, 10))
				}
			}
		}
		Expect(iter.Close()).To(Succeed())
		return got
	}
	// want returns the values of the key at position k of data in seconds from lo to
	// below hi.
	want := func(k, lo, hi int) []string {
		var vs []string
		for n := max(lo, 1); n < min(hi, samples+1); n++ {
			vs = append(vs, value(k, n))
		}
		return vs
	}
	bounds := func(lo, hi int) telem.TimeRange {
		return (telem.TimeStamp(lo) * telem.SecondTS).Range(telem.TimeStamp(hi) *
			telem.SecondTS)
	}
	spans := [][2]int{{0, 1000}, {45, 60}, {98, 103}, {150, 151}, {120, 300}}

	It("Should read only the samples of each key in its bounds, and none of a key "+
		"with no samples, when each read follows a read of another key",
		func(ctx SpecContext) {
			for _, sp := range spans {
				for k := range data {
					Expect(read(ctx, data[k].Key, bounds(sp[0], sp[1]))).
						To(Equal(want(k, sp[0], sp[1])), "key %d in %v", k, sp)
					Expect(read(ctx, empty, bounds(sp[0], sp[1]))).To(BeEmpty())
				}
			}
		})

	It("Should read only the samples of each key in its bounds while reads of "+
		"other keys run at once", func(ctx SpecContext) {
		var readers sync.WaitGroup
		for r := range 8 {
			readers.Go(func() {
				defer GinkgoRecover()
				for i := range 30 {
					sp := spans[(r+i)%len(spans)]
					k := (r + 3*i) % (len(data) + 1)
					if k == len(data) {
						Expect(read(ctx, empty, bounds(sp[0], sp[1]))).To(BeEmpty())
						continue
					}
					Expect(read(ctx, data[k].Key, bounds(sp[0], sp[1]))).
						To(Equal(want(k, sp[0], sp[1])), "key %d in %v", k, sp)
				}
			})
		}
		readers.Wait()
	})
})
