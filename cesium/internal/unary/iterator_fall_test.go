// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unary_test

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// fall is a clock whose stamps fall, and an int32 channel on it whose sample i is i+1.
type fall struct {
	// stamps are the seconds of the stamps of the clock, in one pointer.
	stamps []int64
	// pointers bound the samples of each pointer of the channel, from the first number
	// up to the second.
	pointers [][2]int
}

// oldPointer returns the pointer of the old layout that holds samples [from, to) of
// f in file 1, at density bytes a sample. It ends past the stamp of its last sample.
func (f fall) oldPointer(from, to, density int) oldlayout.Pointer {
	return oldlayout.Pointer{
		Start:  telem.TimeStamp(f.stamps[from]) * telem.SecondTS,
		End:    telem.TimeStamp(f.stamps[to-1])*telem.SecondTS + 1,
		File:   1,
		Offset: uint32(from * density),
		Size:   uint32((to - from) * density),
	}
}

// clockBytes returns the stamps of f.
func (f fall) clockBytes() []byte {
	b := make([]byte, 0, len(f.stamps)*8)
	for _, s := range f.stamps {
		b = binary.LittleEndian.AppendUint64(
			b,
			uint64(telem.TimeStamp(s)*telem.SecondTS),
		)
	}
	return b
}

// valueBytes returns the samples [from, to) of the channel of f.
func (f fall) valueBytes(from, to int) []byte {
	b := make([]byte, 0, (to-from)*4)
	for i := from; i < to; i++ {
		b = binary.LittleEndian.AppendUint32(b, uint32(i+1))
	}
	return b
}

var (
	fallClock = channel.Channel{
		Key:      1,
		DataType: telem.TimestampT,
		IsIndex:  true,
		Index:    1,
	}
	fallData = channel.Channel{Key: 2, DataType: telem.Int32T, Index: 1}
)

// openOld opens an iterator of cfg over ch of f, stored on the old layout as v0.62
// writes it.
func openOld(
	ctx SpecContext,
	f fall,
	ch channel.Channel,
	cfg unary.IteratorConfig,
) *unary.Iterator {
	GinkgoHelper()
	disk := fs.NewMem()
	clock := oldlayout.Key{
		Channel: oldlayout.Channel{
			DataType: telem.TimestampT,
			Key:      fallClock.Key,
			Index:    fallClock.Key,
			IsIndex:  true,
			Version:  3,
		},
		Counter:  1,
		Pointers: []oldlayout.Pointer{f.oldPointer(0, len(f.stamps), 8)},
		Files:    map[uint16][]byte{1: f.clockBytes()},
	}
	data := oldlayout.Key{
		Channel: oldlayout.Channel{
			DataType: telem.Int32T,
			Key:      fallData.Key,
			Index:    fallClock.Key,
			Version:  3,
		},
		Counter: 1,
		Files:   map[uint16][]byte{1: f.valueBytes(0, len(f.stamps))},
	}
	for _, p := range f.pointers {
		data.Pointers = append(data.Pointers, f.oldPointer(p[0], p[1], 4))
	}
	Expect(oldlayout.Write(disk, clock, data)).To(Succeed())
	open := func(ch channel.Channel) *unary.DB {
		GinkgoHelper()
		return MustOpen(unary.Open(ctx, unary.Config{
			FS:              MustSucceed(disk.Sub(strconv.Itoa(int(ch.Key)))),
			Channel:         ch,
			Instrumentation: PanicLogger(),
		}))
	}
	clockDB := open(fallClock)
	if ch.IsIndex {
		return MustSucceed(clockDB.OpenIterator(cfg))
	}
	dataDB := open(fallData)
	dataDB.SetIndex(clockDB.Index())
	return MustSucceed(dataDB.OpenIterator(cfg))
}

// openLog opens an iterator of cfg over ch of f, stored as the pointer log holds a
// converted old layout before its check pass. A pointer spans from its first stamp to
// past its last, or from past the last stamp of the pointer it goes on with.
func openLog(
	ctx SpecContext,
	f fall,
	ch channel.Channel,
	cfg unary.IteratorConfig,
) *unary.Iterator {
	GinkgoHelper()
	open := func(pointers [][2]int, samples func(from, to int) []byte) *domain.DB {
		GinkgoHelper()
		db := MustOpen(domain.Open(domain.Config{
			FS:              fs.NewMem(),
			Instrumentation: PanicLogger(),
		}))
		start := telem.TimeStamp(f.stamps[0]) * telem.SecondTS
		for _, p := range pointers {
			end := telem.TimeStamp(f.stamps[p[1]-1])*telem.SecondTS + 1
			Expect(
				WriteDomain(ctx, db, start.Range(end), samples(p[0], p[1])),
			).To(Succeed())
			start = end
		}
		return db
	}
	clockDB := open([][2]int{{0, len(f.stamps)}}, func(from, to int) []byte {
		return f.clockBytes()[from*8 : to*8]
	})
	idx := &index.Domain{
		DB:              &locatedSource{db: clockDB},
		Channel:         fallClock,
		Instrumentation: PanicLogger(),
	}
	var src domain.Source = &locatedSource{db: clockDB}
	if !ch.IsIndex {
		src = &locatedSource{db: open(f.pointers, f.valueBytes)}
	}
	return MustSucceed(unary.NewReads(PanicLogger(), ch).OpenIterator(src, idx, cfg))
}

// readChunks reads it in chunks to its end, forward or backward, and returns the
// values it gave, with stamps in seconds, and the error that stopped it.
func readChunks(ctx SpecContext, it *unary.Iterator, forward bool) ([]int64, error) {
	GinkgoHelper()
	var values []int64
	seek, move := it.SeekFirst, it.Next
	if !forward {
		seek, move = it.SeekLast, it.Prev
	}
	Expect(seek(ctx)).To(BeTrue())
	for move(ctx, unary.AutoSpan) {
		for s := range it.Value().Series() {
			for i := range int(s.Len()) {
				if s.DataType == telem.TimestampT {
					v := s.ValueAt[telem.TimeStamp](i) / telem.SecondTS
					values = append(values, int64(v))
				} else {
					values = append(values, int64(s.ValueAt[int32](i)))
				}
			}
		}
	}
	return values, it.Close()
}

// beOnce matches values that hold no value twice.
func beOnce() OmegaMatcher {
	return WithTransform(
		func(values []int64) int { return len(values) - len(set.New(values...)) },
		BeZero(),
	)
}

type fallOpener func(
	SpecContext,
	fall,
	channel.Channel,
	unary.IteratorConfig,
) *unary.Iterator

var _ = Describe("Chunked reads of a clock whose stamps fall", func() {
	var (
		falls = map[string]fall{
			// A forward read of the clock in chunks of 1 hung on its second chunk.
			"hang": {stamps: []int64{1, 3, 2, 4}, pointers: [][2]int{{0, 3}, {3, 4}}},
			// A forward read of the clock in chunks asked for a slice of negative
			// length.
			"slice": {
				stamps:   []int64{2, 4, 6, 8, 10, 12, 5, 16},
				pointers: [][2]int{{0, 2}, {2, 7}, {7, 8}},
			},
			// A backward read in chunks of 2 gave samples again and again, and a
			// forward read stopped after its first sample.
			"smallest": {stamps: []int64{1, 3, 2}, pointers: [][2]int{{0, 3}}},
		}
		layouts = map[string]fallOpener{"old layout": openOld, "pointer log": openLog}
		entries []TableEntry
	)
	for _, name := range []string{"hang", "slice", "smallest"} {
		for _, lay := range []string{"old layout", "pointer log"} {
			for _, ch := range []channel.Channel{fallClock, fallData} {
				for _, forward := range []bool{true, false} {
					for chunk := int64(1); chunk <= 3; chunk++ {
						entries = append(entries, Entry(
							fmt.Sprintf(
								"%s, %s, channel %d, forward %t, chunks of %d",
								name, lay, ch.Key, forward, chunk,
							),
							layouts[lay], falls[name], ch, forward, chunk,
							SpecTimeout(10*time.Second),
						))
					}
				}
			}
		}
	}
	DescribeTable(
		"Should end, and give each sample of a whole read once or fail",
		func(
			ctx SpecContext,
			open fallOpener,
			f fall,
			ch channel.Channel,
			forward bool,
			chunk int64,
		) {
			whole := MustSucceed(readChunks(
				ctx,
				open(ctx, f, ch, unary.IterRange(telem.TimeRangeMax)),
				true,
			))
			values, err := readChunks(
				ctx,
				open(ctx, f, ch, unary.IteratorConfig{
					Bounds:        telem.TimeRangeMax,
					AutoChunkSize: chunk,
				}),
				forward,
			)
			Expect(values).To(beOnce())
			if err != nil {
				Expect(err).To(MatchError(index.ErrDiscontinuous))
			} else {
				Expect(values).To(ConsistOf(whole))
			}
		},
		entries,
	)
})
