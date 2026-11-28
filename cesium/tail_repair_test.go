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
	"os"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Repair of damaged segment tails on the pointer log", func() {
	var (
		fs                   *xfs.MemFS
		db                   *cesium.DB
		idx, data, idx2, val cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		fs = xfs.NewMem()
		db = mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		idx2, val = GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key: idx, Name: "time", IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Name: "data", Index: idx, DataType: telem.Int64T},
			cesium.Channel{
				Key: idx2, Name: "time2", IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{Key: val, Name: "val", Index: idx2, DataType: telem.Int64T},
		)).To(Succeed())
	})
	stamp := func(i int) telem.TimeStamp {
		return telem.SecondTS + telem.TimeStamp(i)*telem.MillisecondTS
	}
	// commit writes samples first to first+n of idx and data through w, whose stamps
	// step from start, and makes them durable.
	commit := func(ctx context.Context, w *cesium.Writer, start telem.TimeStamp, first,
		n int,
	) {
		GinkgoHelper()
		stamps, values := make([]telem.TimeStamp, n), make([]int64, n)
		for i := range n {
			stamps[i], values[i] = start+telem.TimeStamp(i)*telem.MillisecondTS,
				int64(first+i)
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Sync()).To(Succeed())
	}
	open := func(ctx context.Context, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{idx, data},
			Clock:    idx,
			Start:    start,
		}))
	}
	// other writes three samples of the clock idx2 and closes.
	other := func(ctx context.Context) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{idx2, val},
			Clock:    idx2,
			Start:    500 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx2, val},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(500, 501, 502),
				telem.NewSeries([]int64{7, 8, 9}),
			},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
	}
	// crash returns a copy of the files as a crash at this point leaves them, with the
	// committed bytes of the 4 KiB disk block that holds the end of the segment of data
	// zeroed, as a crash during the next sync can.
	crash := func(length, trailers int64) *xfs.MemFS {
		GinkgoHelper()
		cp := xfs.NewMem()
		Expect(xfs.CopyDir(fs, cp, "")).To(Succeed())
		zeroEnd(cp, data, length+trailers)
		return cp
	}
	// values reads the int64 samples of key in order.
	values := func(ctx context.Context, d *cesium.DB, key cesium.ChannelKey) []int64 {
		GinkgoHelper()
		var out []int64
		for _, s := range MustSucceed(d.Read(ctx, telem.TimeRangeMax, key)).
			Get(key).Series {
			for i := range int(s.Len()) {
				out = append(out, s.ValueAt[int64](i))
			}
		}
		return out
	}
	stampCount := func(ctx context.Context, d *cesium.DB) int64 {
		GinkgoHelper()
		return MustSucceed(d.Read(ctx, telem.TimeRangeMax, idx)).Get(idx).Len()
	}
	ints := func(from, to int) []int64 {
		out := make([]int64, 0, to-from)
		for i := from; i < to; i++ {
			out = append(out, int64(i))
		}
		return out
	}

	It("Should keep the samples of a commit before the damage and drop the rest from "+
		"every key of the clock", func(ctx SpecContext) {
		w := open(ctx, stamp(0))
		for c := range 3 {
			commit(ctx, w, stamp(4000*c), 4000*c, 4000)
		}
		other(ctx)
		// The end of data is at 96,000 bytes, past one full block of 8,192 samples, so
		// the repair keeps that block and drops the damaged tail.
		restarted := mustOpenDBOnFS(ctx, crash(96_000, 4), cesium.WithPointerLog())
		Expect(w.Close()).To(Succeed())
		Expect(values(ctx, restarted, data)).To(Equal(ints(0, 8192)))
		Expect(stampCount(ctx, restarted)).To(Equal(int64(8192)))
		Expect(values(ctx, restarted, val)).To(Equal([]int64{7, 8, 9}))
	})

	It(
		"Should keep a pointer before the cut, the part of a pointer out of time "+
			"order before it, and none of a pointer after it",
		func(ctx SpecContext) {
			w := open(ctx, 100*telem.SecondTS)
			commit(ctx, w, 100*telem.SecondTS, 0, 1000)
			Expect(w.Close()).To(Succeed())
			w = open(ctx, telem.SecondTS)
			commit(ctx, w, telem.SecondTS, 1000, 8000)
			Expect(w.Close()).To(Succeed())
			w = open(ctx, 50*telem.SecondTS)
			commit(ctx, w, 50*telem.SecondTS, 9000, 10)
			// The end of data is at 72,080 bytes, so the repair cuts at the end of the
			// full block at 65,536: sample 7,192 of the second session, and before the
			// first sample of the third.
			restarted := mustOpenDBOnFS(ctx, crash(72_080, 4), cesium.WithPointerLog())
			Expect(w.Close()).To(Succeed())
			Expect(values(ctx, restarted, data)).
				To(Equal(append(ints(1000, 8192), ints(0, 1000)...)))
			Expect(stampCount(ctx, restarted)).To(Equal(int64(8192)))
		},
	)

	It("Should drop the last full block when the length is on a block edge and the "+
		"disk block of the end starts in it",
		func(ctx SpecContext) {
			w := open(ctx, stamp(0))
			commit(ctx, w, stamp(0), 0, 16_000)
			commit(ctx, w, stamp(16_000), 16_000, 384)
			// Two full blocks of 65,536 bytes, each with a 4-byte trailer. The disk
			// block of the end starts 4 bytes before the end of block 1's data.
			restarted := mustOpenDBOnFS(
				ctx,
				crash(131_072, 8),
				cesium.WithPointerLog(),
			)
			Expect(w.Close()).To(Succeed())
			Expect(values(ctx, restarted, data)).To(Equal(ints(0, 8192)))
			Expect(stampCount(ctx, restarted)).To(Equal(int64(8192)))
		})

	It("Should keep the samples of a string key before the cut, and none of a pointer "+
		"that starts after it", func(ctx SpecContext) {
		text := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key: text, Name: "text", Index: idx, DataType: telem.StringT,
		})).To(Succeed())
		keys := []cesium.ChannelKey{idx, text}
		session := func(start, n, size int) {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    stamp(start),
			}))
			stamps, values := make([]telem.TimeStamp, n), make([]string, n)
			for i := range n {
				stamps[i], values[i] = stamp(start+i), strings.Repeat("x", size)
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries(stamps),
				telem.NewSeriesV(values...),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync()).To(Succeed())
			Expect(w.Close()).To(Succeed())
		}
		// Ten samples of 8,004 stream bytes cross the full block, and the second
		// session appends a pointer at 80,040, past the cut at 65,536.
		session(0, 10, 8000)
		session(10, 2, 100)
		cp := xfs.NewMem()
		Expect(xfs.CopyDir(fs, cp, "")).To(Succeed())
		zeroEnd(cp, text, 80_248+16)
		restarted := mustOpenDBOnFS(ctx, cp, cesium.WithPointerLog())
		fr := MustSucceed(restarted.Read(ctx, telem.TimeRangeMax, text))
		Expect(fr.Get(text).Len()).To(Equal(int64(8)))
		Expect(stampCount(ctx, restarted)).To(Equal(int64(8)))
	})

	It(
		"Should drop every key of a clock from the lowest cut when the clock's tail and "+
			"a key's tail both tear",
		func(ctx SpecContext) {
			a, b := data, GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key: b, Name: "b", Index: idx, DataType: telem.Int64T,
			})).To(Succeed())
			session := func(start, n int, keys ...cesium.ChannelKey) {
				GinkgoHelper()
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    idx,
					Start:    stamp(start),
				}))
				series := make([]telem.Series, len(keys))
				stamps, values := make([]telem.TimeStamp, n), make([]int64, n)
				for i := range n {
					stamps[i], values[i] = stamp(start+i), int64(start+i)
				}
				series[0] = telem.NewSeries(stamps)
				for i := 1; i < len(keys); i++ {
					series[i] = telem.NewSeries(values)
				}
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Sync()).To(Succeed())
				Expect(w.Close()).To(Succeed())
			}
			// The clock holds 14,000 stamps with one full block of 8,192, and b holds
			// 9,000 samples from alignment 5,000, whose own cut is at alignment 13,192,
			// past the
			// cut of the clock.
			session(0, 5000, idx, a)
			session(5000, 9000, idx, a, b)
			cp := xfs.NewMem()
			Expect(xfs.CopyDir(fs, cp, "")).To(Succeed())
			zeroEnd(cp, idx, 112_000+4)
			zeroEnd(cp, b, 72_000+4)
			restarted := mustOpenDBOnFS(ctx, cp, cesium.WithPointerLog())
			Expect(stampCount(ctx, restarted)).To(Equal(int64(8192)))
			Expect(values(ctx, restarted, a)).To(Equal(ints(0, 8192)))
			Expect(values(ctx, restarted, b)).To(Equal(ints(5000, 8192)))
		},
	)

	It("Should drop at a takeover the same samples that an open after a crash drops",
		func(ctx SpecContext) {
			w := open(ctx, stamp(0))
			for c := range 3 {
				commit(ctx, w, stamp(4000*c), 4000*c, 4000)
			}
			Expect(w.Close()).To(Succeed())
			other(ctx)
			restarted := mustOpenDBOnFS(ctx, crash(96_000, 4), cesium.WithPointerLog())
			zeroEnd(fs, data, 96_004)
			Expect(open(ctx, 20*telem.SecondTS).Close()).To(Succeed())
			Expect(values(ctx, db, data)).To(Equal(values(ctx, restarted, data)))
			Expect(stampCount(ctx, db)).To(Equal(stampCount(ctx, restarted)))
			Expect(values(ctx, db, data)).To(Equal(ints(0, 8192)))
			Expect(values(ctx, db, val)).To(Equal([]int64{7, 8, 9}))
		})
})

// zeroEnd zeroes the bytes before file offset end of the 4 KiB disk block that holds
// it, in the one segment file of key in fs.
func zeroEnd(fs xfs.FS, key cesium.ChannelKey, end int64) {
	GinkgoHelper()
	dir := strconv.Itoa(int(key))
	var names []string
	for _, info := range MustSucceed(fs.List(dir)) {
		if strings.HasSuffix(info.Name(), ".seg") {
			names = append(names, info.Name())
		}
	}
	Expect(names).To(HaveLen(1))
	f := MustSucceed(fs.Open(dir+"/"+names[0], os.O_RDWR))
	MustSucceed(f.WriteAt(make([]byte, end-end&^4095), end&^4095))
	Expect(f.Close()).To(Succeed())
}
