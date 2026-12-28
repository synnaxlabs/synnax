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
	"encoding/binary"
	"fmt"
	"slices"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	alamostestutil "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

const (
	// lostFirst is the second of the first sample of a lostRoot, and lostCount the
	// number of its samples.
	lostFirst = 1000
	lostCount = 2600
	// lostRoll is the number of stamps in the first file of the clock: three blocks of
	// 4,096 bytes.
	lostRoll = 1536
)

// lostStart is how the second data pointer of a lostRoot starts.
type lostStart int

const (
	// lostOpened is a start by a writer, at the stamp of its first sample.
	lostOpened lostStart = iota
	// lostRolled is a start in a new file, 1 ns after the sample before it.
	lostRolled
	// lostDeleted is a start after a delete of the three samples before it.
	lostDeleted
	// lostEarly is a roll from a pointer that a delete of v0.62.0 left with a start one
	// stamp before its first sample, so each of its samples reads a second early.
	lostEarly
	// lostEarlyCut is as lostEarly, and a delete then took the end of the new pointer.
	// No stamp lies 1 ns before the end that the delete set.
	lostEarlyCut
)

// lostRoot is an old root of index key 1, int64 key 2, and string key 3, with a sample
// of each key at each second. Each data sample holds its second. The clock has two
// files. A pointer of each data key starts at sample start. The stamps from position
// from up to to read as zeros, as those of a lost block do.
type lostRoot struct {
	kind            lostStart
	start, from, to int
}

func (r lostRoot) String() string {
	return fmt.Sprintf(
		"lost %d to %d, data from %d, %s",
		r.from,
		r.to,
		r.start,
		[]string{
			"opened",
			"rolled",
			"after a delete",
			"rolled from an early start",
			"rolled from an early start, and cut at its end",
		}[r.kind],
	)
}

func (r lostRoot) lost(i int) bool { return r.from <= i && i < r.to }

// early is the first sample of the pointer with the early start.
func (r lostRoot) early() int { return r.from - 100 }

// cut is the first of the three samples that the delete of a lostEarlyCut took.
func (r lostRoot) cut() int { return r.to + 50 }

// valid reports whether the samples of r are enough for its kind.
func (r lostRoot) valid() bool {
	GinkgoHelper()
	switch r.kind {
	case lostOpened, lostRolled:
	case lostDeleted:
		return r.start >= 4 && r.start < lostCount
	case lostEarly:
		return r.early() >= 4 && r.start >= r.from && r.start < lostCount
	case lostEarlyCut:
		return r.early() >= 4 && r.start >= r.from && r.cut() < lostCount-4
	default:
		Fail(fmt.Sprintf("unknown start kind %d", r.kind))
	}
	return r.start >= 1 && r.start < lostCount
}

// stored reports whether a data key stores sample i.
func (r lostRoot) stored(i int) bool {
	GinkgoHelper()
	gone := func(first int) bool { return first <= i && i < first+3 }
	switch r.kind {
	case lostOpened, lostRolled:
	case lostDeleted:
		return !gone(r.start - 3)
	case lostEarly:
		return !gone(r.early() - 3)
	case lostEarlyCut:
		return !gone(r.early()-3) && !gone(r.cut())
	default:
		Fail(fmt.Sprintf("unknown start kind %d", r.kind))
	}
	return true
}

// stamp returns the position of the stamp that sample i of key reads at when no stamp
// is lost. The pointer with the early start holds one stamp more than samples, as an
// old delete leaves it. The conversion starts it one stamp later for the fixed type of
// key 2 when its count is proven: its own last stamp is good, and no other stamp of its
// range is lost, past the last stamp of an index file, which the end of its index
// pointer gives. Else its samples read as v0.62.0 reads them, one stamp early, as the
// text of key 3 always does.
func (r lostRoot) stamp(key cesium.ChannelKey, i int) int {
	if r.kind < lostEarly || i < r.early() || i >= r.start {
		return i
	}
	if key == 3 || r.lost(r.start-1) {
		return i - 1
	}
	for j := r.early() - 1; j < r.start; j++ {
		if r.lost(j) && j != lostRoll-1 && j != lostCount-1 {
			return i - 1
		}
	}
	return i
}

// placed reports whether the files tell which stamp times sample i for sure. The first
// pointer starts where the clock does. Nothing tells how many lost stamps come before
// another pointer that starts at one. A pointer that a roll started goes on from the
// one before it, which can have an early start, so that count is no proof alone.
func (r lostRoot) placed(i int) bool {
	before, at := r.lost(r.start-1), r.lost(r.start)
	switch {
	case i < r.start || r.kind == lostEarlyCut && i >= r.cut():
		return true
	case r.kind == lostRolled:
		return !before || !at
	case r.kind >= lostEarly:
		return !before
	default:
		return !at
	}
}

// lostTime returns the stamp of sample i.
func lostTime(i int) telem.TimeStamp {
	return telem.TimeStamp(lostFirst+i) * telem.SecondTS
}

// lostPointer returns the pointer of the samples from up to to, whose bytes offset
// places in file.
func lostPointer(
	start telem.TimeStamp,
	file uint16,
	from, to int,
	offset func(int) int,
) oldlayout.Pointer {
	return oldlayout.Pointer{
		Start:  start,
		End:    lostTime(to-1) + 1,
		File:   file,
		Offset: uint32(offset(from)),
		Size:   uint32(offset(to) - offset(from)),
	}
}

// pointers returns the pointers of a data key whose bytes offset places.
func (r lostRoot) pointers(offset func(int) int) []oldlayout.Pointer {
	GinkgoHelper()
	// cut is a pointer whose next samples a delete took: v0.62.0 ends it at the first
	// stamp that the delete took.
	cut := func(start telem.TimeStamp, from, to int) oldlayout.Pointer {
		p := lostPointer(start, 1, from, to, offset)
		p.End = lostTime(to)
		return p
	}
	last := func(start telem.TimeStamp, from int) oldlayout.Pointer {
		return lostPointer(start, 1, from, lostCount, offset)
	}
	rolled := lostTime(r.start-1) + 1
	switch r.kind {
	case lostOpened:
	case lostRolled:
		return []oldlayout.Pointer{
			lostPointer(lostTime(0), 1, 0, r.start, offset),
			last(rolled, r.start),
		}
	case lostDeleted:
		return []oldlayout.Pointer{
			cut(lostTime(0), 0, r.start-3),
			last(lostTime(r.start), r.start),
		}
	case lostEarly:
		return []oldlayout.Pointer{
			cut(lostTime(0), 0, r.early()-3),
			lostPointer(lostTime(r.early()-1), 1, r.early(), r.start, offset),
			last(rolled, r.start),
		}
	case lostEarlyCut:
		return []oldlayout.Pointer{
			cut(lostTime(0), 0, r.early()-3),
			lostPointer(lostTime(r.early()-1), 1, r.early(), r.start, offset),
			cut(rolled, r.start, r.cut()),
			last(lostTime(r.cut()+3), r.cut()+3),
		}
	default:
		Fail(fmt.Sprintf("unknown start kind %d", r.kind))
	}
	return []oldlayout.Pointer{
		lostPointer(lostTime(0), 1, 0, r.start, offset),
		last(lostTime(r.start), r.start),
	}
}

func (r lostRoot) keys() []oldlayout.Key {
	var (
		clock, fixed, str []byte
		ends              = make([]int, 1, lostCount+1)
	)
	for i := range lostCount {
		stamp := uint64(lostTime(i))
		fixed = binary.LittleEndian.AppendUint64(fixed, stamp)
		if r.lost(i) {
			stamp = 0
		}
		clock = binary.LittleEndian.AppendUint64(clock, stamp)
		s := strconv.Itoa(lostFirst+i) + strings.Repeat("x", i%5)
		str = binary.LittleEndian.AppendUint32(str, uint32(len(s)))
		str = append(str, s...)
		ends = append(ends, len(str))
	}
	eight := func(i int) int { return 8 * i }
	second := lostPointer(lostTime(lostRoll-1)+1, 2, lostRoll, lostCount, eight)
	second.Offset = 0
	channel := func(key cesium.ChannelKey, dataType telem.DataType) oldlayout.Channel {
		return oldlayout.Channel{Key: key, DataType: dataType, Index: 1, Version: 3}
	}
	return []oldlayout.Key{
		{
			Channel: oldlayout.Channel{
				Key: 1, DataType: telem.TimestampT, IsIndex: true, Version: 3,
			},
			Counter: 2,
			Pointers: []oldlayout.Pointer{
				lostPointer(lostTime(0), 1, 0, lostRoll, eight), second,
			},
			Files: map[uint16][]byte{
				1: clock[:eight(lostRoll)], 2: clock[eight(lostRoll):],
			},
		},
		{
			Channel:  channel(2, telem.Int64T),
			Counter:  1,
			Pointers: r.pointers(eight),
			Files:    map[uint16][]byte{1: fixed},
		},
		{
			Channel:  channel(3, telem.StringT),
			Counter:  1,
			Pointers: r.pointers(func(i int) int { return ends[i] }),
			Files:    map[uint16][]byte{1: str},
		},
	}
}

// secondsOf returns the second of each sample of s, a series of a data key, or 0 for
// text that holds none.
func secondsOf(s telem.Series) []int {
	var out []int
	if s.DataType == telem.Int64T {
		for _, v := range s.Unmarshal[int64]() {
			out = append(out, int(v/int64(telem.Second)))
		}
		return out
	}
	for _, v := range s.Unmarshal[string]() {
		second, err := strconv.Atoi(strings.TrimRight(v, "x"))
		if err != nil {
			second = 0
		}
		out = append(out, second)
	}
	return out
}

// read returns the samples of each data key that db reads in tr. It expects each one to
// lie on the stamp in tr that it reads at when no stamp is lost.
func (r lostRoot) read(
	ctx SpecContext,
	db *cesium.DB,
	tr telem.TimeRange,
	when string,
) map[cesium.ChannelKey][]int {
	GinkgoHelper()
	fr := MustSucceed(db.Read(ctx, tr, 1, 2, 3))
	stamps := make(map[telem.Alignment]telem.TimeStamp)
	for _, s := range fr.Get(1).Series {
		for i, stamp := range s.Unmarshal[telem.TimeStamp]() {
			stamps[s.Alignment.AddSamples(uint32(i))] = stamp
		}
	}
	var (
		found = make(map[cesium.ChannelKey][]int)
		// One assertion for each sample is too slow with the race detector.
		wrong []string
	)
	for _, key := range []cesium.ChannelKey{2, 3} {
		for _, s := range fr.Get(key).Series {
			for i, second := range secondsOf(s) {
				at, ok := stamps[s.Alignment.AddSamples(uint32(i))]
				sample := second - lostFirst
				stamp := telem.TimeStamp(
					lostFirst+r.stamp(key, sample),
				) * telem.SecondTS
				if !ok || at != stamp || !tr.ContainsStamp(stamp) {
					wrong = append(wrong, fmt.Sprintf(
						"sample %d of key %d reads at %s, not at %s",
						sample, key, at, stamp,
					))
				}
				found[key] = append(found[key], sample)
			}
		}
	}
	Expect(wrong).To(BeEmpty(), "%s: %s", r, when)
	return found
}

// lostStartLog is the log message of the conversion for a pointer that it cuts whole,
// since nothing places its samples.
const lostStartLog = "cut a data pointer whose first stamp is lost, since nothing " +
	"tells which stamps time its samples"

var _ = Describe("Check: the conversion of a clock that lost stamps at a file end",
	func() {
		// check expects db to read each sample of r with a good stamp where a root that
		// lost no stamp reads it, in one read and in a read of its second alone. A
		// sample that nothing places can go, with all of its pointer and a log line.
		check := func(
			ctx SpecContext,
			r lostRoot,
			db *cesium.DB,
			cuts *observer.ObservedLogs,
			when string,
		) {
			GinkgoHelper()
			all := r.read(ctx, db, telem.TimeRangeMax, when)
			want := func(key cesium.ChannelKey, i int, placedOnly bool) bool {
				return r.stored(i) && !r.lost(r.stamp(key, i)) &&
					(!placedOnly || r.placed(i))
			}
			for _, key := range []cesium.ChannelKey{2, 3} {
				var every, sure []int
				for i := range lostCount {
					if want(key, i, false) {
						every = append(every, i)
					}
					if want(key, i, true) {
						sure = append(sure, i)
					}
				}
				if !slices.Equal(all[key], every) {
					Expect(all[key]).To(Equal(sure), "%s: key %d, %s", r, key, when)
					Expect(cuts.FilterField(zap.Uint32("key", key)).All()).
						ToNot(BeEmpty(), "%s: key %d, %s", r, key, when)
				}
			}
			edges := []int{0, r.start, r.from, r.to, lostRoll, lostCount}
			if r.kind >= lostEarly {
				edges = append(edges, r.early(), r.cut())
			}
			for _, edge := range edges {
				for i := edge - 2; i <= edge+2; i++ {
					second := telem.TimeStamp(lostFirst+i) * telem.SecondTS
					one := r.read(ctx, db, second.SpanRange(telem.Second), when)
					for _, key := range []cesium.ChannelKey{2, 3} {
						var here []int
						for _, sample := range []int{i, i + 1} {
							if r.stamp(key, sample) == i &&
								slices.Contains(all[key], sample) {
								here = append(here, sample)
							}
						}
						Expect(one[key]).To(
							Equal(here), "%s: key %d, second %d, %s", r, key, i, when,
						)
					}
				}
			}
		}

		entries := make([]TableEntry, 0, 8)
		for _, at := range []struct {
			name     string
			from, to int
		}{
			{"the first block of the first file", 0, 512},
			{"the last block of the first file", 1024, 1536},
			{"the first block of the second file", 1536, 2048},
			{"the last block of the second file", 2560, 2600},
			{"the first stamp of the first file", 0, 1},
			{"the last stamp of the first file", 1535, 1536},
			{"the first stamp of the second file", 1536, 1537},
			{"the last stamp of the second file", 2599, 2600},
		} {
			entries = append(entries, Entry(at.name, at.from, at.to))
		}
		DescribeTable(
			"Should move no sample to another stamp, and cut one only with a log line",
			func(ctx SpecContext, from, to int) {
				starts := []int{
					from - 1, from, from + 1, (from + to) / 2, to - 1, to, to + 1,
				}
				slices.Sort(starts)
				for _, start := range slices.Compact(starts) {
					for _, kind := range []lostStart{
						lostOpened, lostRolled, lostDeleted, lostEarly, lostEarlyCut,
					} {
						r := lostRoot{kind: kind, start: start, from: from, to: to}
						if !r.valid() {
							continue
						}
						fs := xfs.NewMem()
						Expect(oldlayout.Write(fs, r.keys()...)).To(Succeed())
						ins, logs := alamostestutil.ObservedInstrumentation(
							zapcore.WarnLevel,
						)
						open := func() *cesium.DB {
							GinkgoHelper()
							return openDBOnFS(
								ctx,
								fs,
								cesium.WithInstrumentation(ins),
							)
						}
						db := open()
						cuts := logs.FilterMessage(lostStartLog)
						check(ctx, r, db, cuts, "after the conversion")
						Expect(db.Close(ctx)).To(Succeed())
						db = open()
						check(ctx, r, db, cuts, "after the next open")
						Expect(db.Close(ctx)).To(Succeed())
					}
				}
			},
			entries,
		)
	})
