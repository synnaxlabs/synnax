// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package convert_test

import (
	"encoding/binary"
	"fmt"
	"maps"
	"math/rand/v2"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/convert"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// fall is an old root of index key 1, whose clock falls back, and int64 key 2, which
// key 1 times. Sample i of the stream of key 2 holds i.
type fall struct {
	stamps []telem.TimeStamp
	// records holds the first position and the end of each pointer of key 2.
	records [][2]int
}

// falls returns the root of n falls that rng drives. The clock rises by 1 to 10 s, and
// falls by 1 to 40 s to a stamp past its first one. A record starts at any stamp past
// the end of the record before it, so before, at, or after a fall, and ends at any
// stamp from its start on, as v0.62 stores them.
func falls(rng *rand.Rand, n int) fall {
	var f fall
	size := 4 + rng.IntN(60)
	t := 100 * telem.SecondTS
	at := set.Set[int]{}
	for range n {
		at.Add(2 + rng.IntN(size-2))
	}
	for i := range size {
		if i > 0 {
			t += telem.TimeStamp(1+rng.IntN(10)) * telem.SecondTS
		}
		if at.Contains(i) {
			t = max(
				f.stamps[i-1]-telem.TimeStamp(1+rng.IntN(40))*telem.SecondTS,
				f.stamps[0]+telem.SecondTS,
			)
		}
		f.stamps = append(f.stamps, t)
	}
	end := telem.TimeStamp(0)
	for i := rng.IntN(2); i < size; {
		stop := i + 1 + rng.IntN(size-i)
		if f.stamps[i] < end || f.stamps[stop-1] < f.stamps[i] {
			i++
			continue
		}
		f.records = append(f.records, [2]int{i, stop})
		i, end = stop, f.stamps[stop-1]+1
	}
	return f
}

// keys returns the old keys of f.
func (f fall) keys() []oldlayout.Key {
	stamps, values := []byte{}, []byte{}
	for i, t := range f.stamps {
		stamps = binary.LittleEndian.AppendUint64(stamps, uint64(t))
		values = binary.LittleEndian.AppendUint64(values, uint64(i))
	}
	pointers := func(records [][2]int) (ptrs []oldlayout.Pointer) {
		for _, r := range records {
			p := oldlayout.Pointer{
				File:   1,
				Offset: uint32(8 * r[0]),
				Size:   uint32(8 * (r[1] - r[0])),
			}
			p.Start, p.End = f.stamps[r[0]], f.stamps[r[1]-1]+1
			ptrs = append(ptrs, p)
		}
		return ptrs
	}
	idx := oldlayout.Key{
		Channel: oldlayout.Channel{
			Name:     "idx",
			Key:      1,
			DataType: telem.TimestampT,
			IsIndex:  true,
			Version:  3,
		},
		Counter:  1,
		Pointers: pointers([][2]int{{0, len(f.stamps)}}),
		Files:    map[uint16][]byte{1: stamps},
	}
	data := oldlayout.Key{
		Channel: oldlayout.Channel{
			Name:     "data",
			Key:      2,
			DataType: telem.Int64T,
			Index:    1,
			Version:  3,
		},
		Counter:  1,
		Pointers: pointers(f.records),
		Files:    map[uint16][]byte{1: values},
	}
	return []oldlayout.Key{idx, data}
}

// oldPosition returns where v0.62.1 starts data from t in stamps: the search of
// cesium/internal/index/domain.go at that release.
func oldPosition(stamps []telem.TimeStamp, t telem.TimeStamp) int {
	start, end := 0, len(stamps)-1
	for start <= end {
		mid := (start + end) / 2
		if stamps[mid] < t {
			start = mid + 1
		} else {
			end = mid - 1
		}
	}
	return start
}

// oldStamps returns the stamp that v0.62.1 gives each sample of f that it times.
func (f fall) oldStamps() map[int]telem.TimeStamp {
	out := make(map[int]telem.TimeStamp)
	for _, r := range f.records {
		pos := oldPosition(f.stamps, f.stamps[r[0]])
		for i := 0; i < r[1]-r[0] && pos+i < len(f.stamps); i++ {
			out[r[0]+i] = f.stamps[pos+i]
		}
	}
	return out
}

// fallEntries returns an entry for each of n seeds, with one fall and with two.
func fallEntries(n int) []TableEntry {
	entries := make([]TableEntry, 0, 2*n)
	for seed := range uint64(n) {
		name := "seed " + strconv.FormatUint(seed, 10)
		entries = append(entries,
			Entry("one fall, "+name, seed, 1),
			Entry("two falls, "+name, seed, 2),
		)
	}
	return entries
}

var _ = Describe("Check: the conversion of a clock that fell back", func() {
	DescribeTable(
		"Should give each sample that it keeps the stamp that v0.62.1 gives it",
		func(seed uint64, n int) {
			f := falls(rand.New(rand.NewPCG(seed, uint64(n))), n)
			fs := xfs.NewMem()
			keys := f.keys()
			Expect(oldlayout.Write(fs, keys...)).To(Succeed())
			p := MustSucceed(convert.Read(convert.Config{
				FS:       fs,
				Codec:    rollCodec,
				Pointers: 4096,
			}))
			idxAligns, stamps := samplesOf(p.Snapshot.Channels[0], keys[0].Files)
			at := make(map[telem.Alignment]telem.TimeStamp, len(stamps))
			for i, a := range idxAligns {
				at[a] = stamps[i]
			}
			got, want := make(map[int]telem.TimeStamp), f.oldStamps()
			if len(p.Snapshot.Channels) > 1 {
				aligns, values := samplesOf(p.Snapshot.Channels[1], keys[1].Files)
				for i, v := range values {
					got[int(v)] = at[aligns[i]]
				}
			}
			AddReportEntry("kept", fmt.Sprintf("%d of %d", len(got), len(want)),
				ReportEntryVisibilityNever)
			// The conversion cuts a sample whose position another one holds, or whose
			// stamp is past the end of its record.
			maps.DeleteFunc(want, func(i int, _ telem.TimeStamp) bool {
				_, ok := got[i]
				return !ok
			})
			Expect(got).To(Equal(want), "stamps %v, records %v", f.stamps, f.records)
		},
		fallEntries(200),
	)
})
