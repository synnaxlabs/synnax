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
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// bodyStart and chunkSize place the chunks of a part file.
const (
	bodyStart = 4096
	chunkSize = 64 << 10
)

var _ = Describe("Repair of a bad part", func() {
	const idx = cesium.ChannelKey(1)
	var (
		fs    xfs.FS
		clock *timetestutil.Clock
		// keys are the data channels. The records of their index come first in the
		// part.
		keys []cesium.ChannelKey
		// segs and ptrs are the offsets of the segment and pointer records of the part,
		// and length the length of its file.
		segs, ptrs, length uint64
	)
	opts := func() []cesium.Option {
		return []cesium.Option{
			cesium.WithFS(fs),
			heldIdentity(fs),
			cesium.WithClock(clock),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithPartSize(telem.Byte),
		}
	}
	// create makes a root whose one part holds the records of channels data channels in
	// chunks chunks.
	create := func(ctx context.Context, channels, chunks int) {
		GinkgoHelper()
		fs = xfs.NewMem()
		clock = timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		watch, taken := watchHeads()
		db := MustSucceed(cesium.Open(ctx, "", append(opts(), watch)...))
		stop := StartRun(db.Run)
		chs := make([]testutil.Channel, 0, 1+channels)
		chs = append(
			chs,
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
		)
		series := make([]telem.Series, 0, 1+channels)
		series = append(series, telem.NewSeriesSecondsTSV(10, 11, 12))
		keys = make([]cesium.ChannelKey, channels)
		for i := range keys {
			keys[i] = cesium.ChannelKey(i + 2)
			chs = append(chs, testutil.Channel{
				Key: keys[i], Index: idx, DataType: telem.Int64T,
			})
			series = append(series, telem.NewSeries([]int64{10, 11, 12}))
		}
		Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
			append([]cesium.ChannelKey{idx}, keys...),
			series,
		), chs...)).To(Succeed())
		switchTwice(clock, taken)
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		b := MustSucceed(xfs.ReadFile(fs, partFile))
		table := binary.LittleEndian.Uint64(b[72:])
		segs = binary.LittleEndian.Uint64(b[table+24+8:])
		ptrs = binary.LittleEndian.Uint64(b[table+48+8:])
		Expect(
			binary.LittleEndian.Uint64(b[table+24+16:]),
		).To(Equal(uint64(channels + 1)))
		Expect(
			binary.LittleEndian.Uint64(b[table+48+16:]),
		).To(Equal(uint64(channels + 1)))
		end := int(binary.LittleEndian.Uint64(b[88:]))
		Expect((end - bodyStart + chunkSize - 1) / chunkSize).To(Equal(chunks))
		length = uint64(len(b))
	}
	BeforeEach(func(ctx SpecContext) { create(ctx, 3000, 4) })

	damage := func(fn func(b []byte)) {
		GinkgoHelper()
		b := MustSucceed(xfs.ReadFile(fs, partFile))
		fn(b)
		Expect(xfs.WriteFile(fs, partFile, b)).To(Succeed())
	}
	repair := func(ctx context.Context) cesium.Report {
		GinkgoHelper()
		rep := MustSucceed(cesium.Repair(
			ctx, "", func(cesium.Report) bool { return true }, opts()...,
		))
		Expect(rep.Repaired).To(BeTrue())
		Expect(rep.BadParts).To(HaveLen(1))
		return rep
	}
	// reads reports whether segment record j reads when the chunks bad fail: its bytes,
	// the bytes of the record after it, and the bytes of its one pointer.
	reads := func(j uint64, bad []uint64) bool {
		touches := func(lo, hi uint64) bool {
			for _, c := range bad {
				if (lo-bodyStart)/chunkSize <= c && c <= (hi-1-bodyStart)/chunkSize {
					return true
				}
			}
			return false
		}
		end := segs + 32*(j+1)
		if j < uint64(len(keys)) {
			end += 32
		}
		return !touches(segs+32*j, end) && !touches(ptrs+36*j, ptrs+36*(j+1))
	}
	// expected returns the data keys whose samples read after a repair when the chunks
	// bad fail, and the keys whose files the repair sets aside.
	expected := func(bad ...uint64) (kept, lost []cesium.ChannelKey) {
		for j, key := range keys {
			if reads(uint64(j+1), bad) {
				kept = append(kept, key)
			} else {
				lost = append(lost, key)
			}
		}
		return kept, lost
	}
	// stored returns the data keys that read the samples at 10 to 12 s. Every other
	// data key reads no sample.
	stored := func(ctx context.Context) (kept []cesium.ChannelKey) {
		GinkgoHelper()
		db := MustSucceed(cesium.Open(ctx, "", opts()...))
		stop := StartRun(db.Run)
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		for _, key := range keys {
			var values []int64
			for _, s := range fr.Get(key).Series {
				values = append(values, s.Unmarshal[int64]()...)
			}
			if len(values) > 0 {
				Expect(values).To(Equal([]int64{10, 11, 12}))
				kept = append(kept, key)
			}
		}
		return kept
	}
	fileKeys := func(files []cesium.RepairFile) []cesium.ChannelKey {
		out := make([]cesium.ChannelKey, 0, len(files))
		for _, f := range files {
			out = append(out, f.Key)
		}
		return out
	}

	// unread returns the line of Unread for each of keys in the bad part of rep, with
	// segments records that do not read.
	unread := func(
		rep cesium.Report,
		segments int,
		keys ...cesium.ChannelKey,
	) []cesium.Unread {
		if len(keys) == 0 {
			return nil
		}
		out := make([]cesium.Unread, 0, len(keys))
		for _, key := range keys {
			out = append(out, cesium.Unread{
				Key:       key,
				Part:      rep.BadParts[0].ID,
				Segments:  segments,
				TimeRange: rep.BadParts[0].TimeRange,
			})
		}
		return out
	}

	// remove deletes the samples of keys from 10 s to end in a new session.
	remove := func(ctx context.Context, end telem.TimeStamp, keys []cesium.ChannelKey) {
		GinkgoHelper()
		db := MustSucceed(cesium.Open(ctx, "", opts()...))
		stop := StartRun(db.Run)
		tr := (10 * telem.SecondTS).Range(end * telem.SecondTS)
		Expect(db.DeleteTimeRange(ctx, keys, nil, tr)).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	}

	DescribeTable("Should read each record outside the damage and set aside the rest",
		func(ctx SpecContext, fn func(b []byte), bad ...uint64) {
			damage(fn)
			rep := repair(ctx)
			kept, lost := expected(bad...)
			Expect(stored(ctx)).To(Equal(kept))
			Expect(fileKeys(rep.Unrecovered)).To(ConsistOf(lost))
			Expect(rep.Unread).To(Equal(unread(rep, 1, lost...)))
		},
		Entry("a flip in a chunk of pointer records", func(b []byte) {
			b[bodyStart+2*chunkSize+100] ^= 0xFF
		}, uint64(2)),
		Entry("zeros over the first 4 KiB", func(b []byte) { clear(b[:bodyStart]) }),
		Entry("zeros over both tables", func(b []byte) {
			clear(b[binary.LittleEndian.Uint64(b[72:]):])
		}),
		Entry("zeros over the last 4 KiB", func(b []byte) {
			clear(b[len(b)-4096:])
		}, uint64(3)),
	)

	Context("When a chunk fails after a scan of the part gave records", func() {
		// The part has nine chunks. A scan reads 4,096 records at a time, and the last
		// chunk holds the tables.
		const late = 7
		BeforeEach(func(ctx SpecContext) {
			create(ctx, 7000, 9)
			Expect(ptrs + 36*4096).To(BeNumerically("<", bodyStart+late*chunkSize))
			damage(func(b []byte) { b[bodyStart+late*chunkSize+100] ^= 0xFF })
		})

		It("Should salvage the part", func(ctx SpecContext) {
			rep := repair(ctx)
			kept, lost := expected(late)
			Expect(lost).ToNot(BeEmpty())
			Expect(stored(ctx)).To(Equal(kept))
			Expect(fileKeys(rep.Unrecovered)).To(ConsistOf(lost))
			Expect(rep.Unread).To(Equal(unread(rep, 1, lost...)))
		})

		It("Should keep every segment file at a start", func(ctx SpecContext) {
			files := func() (names []string) {
				GinkgoHelper()
				for _, key := range append([]cesium.ChannelKey{idx}, keys...) {
					dir := strconv.Itoa(int(key))
					for _, info := range MustSucceed(fs.List(dir)) {
						names = append(names, dir+"/"+info.Name())
					}
				}
				return names
			}
			before := files()
			var errs errorLog
			db := MustSucceed(cesium.Open(ctx, "", append(opts(), errs.handler())...))
			stop := StartRun(db.Run)
			Eventually(errs.sent).Should(ContainElement(
				MatchError(cesium.ErrPartReadFailed),
			))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			Expect(files()).To(Equal(before))
		})
	})

	It(
		"Should read no sample that a delete after the repair covers",
		func(ctx SpecContext) {
			damage(func(b []byte) { b[bodyStart+2*chunkSize+100] ^= 0xFF })
			repair(ctx)
			kept, _ := expected(2)
			Expect(kept).ToNot(BeEmpty())
			remove(ctx, 13, append([]cesium.ChannelKey{idx}, keys...))
			Expect(stored(ctx)).To(BeEmpty())
		},
	)

	It("Should list a lost record that a later delete covers only in part",
		func(ctx SpecContext) {
			_, lost := expected(2)
			Expect(lost).ToNot(BeEmpty())
			remove(ctx, 11, lost)
			damage(func(b []byte) { b[bodyStart+2*chunkSize+100] ^= 0xFF })
			rep := repair(ctx)
			Expect(rep.Unread).To(Equal(unread(rep, 1, lost...)))
		})

	It("Should bring back no sample that a delete before the damage covers, and list "+
		"no record of one", func(ctx SpecContext) {
		// Every second channel goes, on both sides of the damage.
		var deleted, live []cesium.ChannelKey
		for i, key := range keys {
			if i%2 == 0 {
				deleted = append(deleted, key)
			} else {
				live = append(live, key)
			}
		}
		remove(ctx, 13, deleted)
		damage(func(b []byte) { b[bodyStart+2*chunkSize+100] ^= 0xFF })
		rep := repair(ctx)
		kept, lost := expected(2)
		Expect(lost).To(ContainElement(BeElementOf(deleted)))
		Expect(lost).To(ContainElement(BeElementOf(live)))
		Expect(stored(ctx)).To(Equal(lo.Intersect(live, kept)))
		Expect(rep.Unread).To(Equal(unread(rep, 1, lo.Intersect(live, lost)...)))
	})

	It("Should read the part that an earlier repair set aside before its commit",
		func(ctx SpecContext) {
			damage(func(b []byte) { b[bodyStart+2*chunkSize+100] ^= 0xFF })
			aside := partFile + ".damaged"
			Expect(fs.Rename(partFile, aside)).To(Succeed())
			rep := repair(ctx)
			Expect(rep.BadParts[0].Name).To(Equal(aside))
			kept, lost := expected(2)
			Expect(stored(ctx)).To(Equal(kept))
			Expect(fileKeys(rep.Unrecovered)).To(ConsistOf(lost))
			Expect(rep.Unread).To(Equal(unread(rep, 1, lost...)))
		})

	It("Should read no record when both copies of the tables are lost",
		func(ctx SpecContext) {
			damage(func(b []byte) {
				clear(b[:512])
				clear(b[length-4096:])
			})
			rep := repair(ctx)
			Expect(stored(ctx)).To(BeEmpty())
			all := append([]cesium.ChannelKey{idx}, keys...)
			Expect(fileKeys(rep.Unrecovered)).To(ConsistOf(all))
			Expect(rep.Unread).To(Equal(unread(rep, 0, all...)))
		})

	It("Should list the samples of a salvaged record whose clock record is lost as "+
		"untimed", func(ctx SpecContext) {
		damage(func(b []byte) { b[segs+8] ^= 0xFF })
		rep := repair(ctx)
		kept, _ := expected(0)
		Expect(kept).ToNot(BeEmpty())
		Expect(fileKeys(rep.Unrecovered)).To(ContainElement(idx))
		untimed := make([]cesium.ChannelKey, 0, len(rep.Untimed))
		for _, e := range rep.Untimed {
			untimed = append(untimed, e.Key)
		}
		Expect(untimed).To(ContainElements(kept))
		Expect(stored(ctx)).To(BeEmpty())
	})

	It("Should lose a record whose channel record is lost when two channel "+
		"directories hold its file", func(ctx SpecContext) {
		last, other := keys[len(keys)-1], keys[len(keys)-2]
		dir := strconv.Itoa(int(last))
		var name string
		for _, info := range MustSucceed(fs.List(dir)) {
			if strings.HasSuffix(info.Name(), ".seg") {
				name = info.Name()
			}
		}
		Expect(name).ToNot(BeEmpty())
		data := MustSucceed(xfs.ReadFile(fs, dir+"/"+name))
		copied := strconv.Itoa(int(keys[0])) + "/" + name
		Expect(xfs.WriteFile(fs, copied, data)).To(Succeed())
		damage(func(b []byte) { b[segs+8] ^= 0xFF })
		rep := repair(ctx)
		kept, _ := expected(0)
		Expect(kept).To(ContainElements(last, other))
		untimed := make([]cesium.ChannelKey, 0, len(rep.Untimed))
		for _, e := range rep.Untimed {
			untimed = append(untimed, e.Key)
		}
		Expect(untimed).To(ContainElement(other))
		Expect(untimed).ToNot(ContainElement(last))
		Expect(fileKeys(rep.Unrecovered)).To(ContainElement(last))
	})
})

var _ = Describe("Repair of a bad part of a converted root", func() {
	It("Should list the channel of a lost version 0 record, and keep the old file "+
		"that other records name", func(ctx SpecContext) {
		// 4,097 old pointers in one file convert to records that fill three chunks of
		// the part, so a flip in chunk 1 loses some of them.
		const n = 4097
		fs := xfs.NewMem()
		clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		stamps := make([]telem.TimeStamp, n)
		ptrs := make([]oldlayout.Pointer, n)
		for i := range n {
			stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
			ptrs[i] = oldlayout.Pointer{
				Start: stamps[i], End: stamps[i] + 1,
				File: 1, Offset: uint32(i * 8), Size: 8,
			}
		}
		Expect(oldlayout.Write(fs, oldlayout.Key{
			Channel: oldlayout.Channel{
				Name:     "time",
				Key:      1,
				IsIndex:  true,
				DataType: telem.TimestampT,
				Version:  3,
			},
			Counter:  1,
			Pointers: ptrs,
			Files:    map[uint16][]byte{1: telem.NewSeries(stamps).Data},
		})).To(Succeed())
		opts := func() []cesium.Option {
			return []cesium.Option{
				cesium.WithFS(fs),
				heldIdentity(fs),
				cesium.WithClock(clock),
				cesium.WithPartSize(telem.Byte),
			}
		}
		samples := func() int {
			GinkgoHelper()
			db := MustSucceed(cesium.Open(ctx, "", opts()...))
			stop := StartRun(db.Run)
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, 1))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			return int(fr.Get(1).Len())
		}
		// The conversion cuts the old pointers into records of 4,096 and 1 samples,
		// both in the file 1/1.domain. After the switches, part 2 holds them, and a
		// flip in its chunk 1 loses the first record.
		db := MustSucceed(cesium.Open(ctx, "", opts()...))
		stop := StartRun(db.Run)
		awaitSwitchArmed(clock)
		clock.Advance(25 * time.Hour)
		Eventually(func() (bool, error) {
			return fs.Exists("0000000000000003.head")
		}).Should(BeTrue())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		const part = "0000000000000002.part"
		b := MustSucceed(xfs.ReadFile(fs, part))
		b[bodyStart+chunkSize+100] ^= 0xFF
		Expect(xfs.WriteFile(fs, part, b)).To(Succeed())
		rep := MustSucceed(cesium.Repair(
			ctx, "", func(cesium.Report) bool { return true }, opts()...,
		))
		Expect(rep.BadParts).To(HaveLen(1))
		Expect(rep.Unread).To(Equal([]cesium.Unread{{
			Key:       1,
			Part:      2,
			Segments:  1,
			TimeRange: rep.BadParts[0].TimeRange,
		}}))
		Expect(rep.Unrecovered).To(BeEmpty())
		Expect(fs.Exists("1/1.domain")).To(BeTrue())
		Expect(samples()).To(Equal(1))
	})
})
