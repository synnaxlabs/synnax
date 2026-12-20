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
	"cmp"
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/testutil"
)

const (
	// encodedBytes is the file size of a clock that its progressions store in one
	// block, with the trailer of the block.
	encodedBytes = 65_540
	// heldRate is a background read rate that stops each encoding after its first job.
	heldRate telem.Size = 1
	// fastRate is a background read rate that no encoding reaches.
	fastRate telem.Size = 1 << 50
)

// clockRun is a database of the pointer log on the OS file system that runs.
type clockRun struct {
	b    *testing.B
	root xfs.FS
	db   *cesium.DB
	stop func() error
	// opened is the time that the open took.
	opened time.Duration
}

func tempRoot(b *testing.B) xfs.FS {
	b.Helper()
	root, err := xfs.Default.Sub(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	return root
}

// openClockRun opens and runs the database in root with the background read rate rate,
// or the default rate when rate is zero. The caller closes it.
func openClockRun(
	b *testing.B,
	root xfs.FS,
	rate telem.Size,
	opts ...cesium.Option,
) *clockRun {
	b.Helper()
	r := &clockRun{b: b, root: root}
	began := time.Now()
	db, err := cesium.Open(b.Context(), "", append([]cesium.Option{
		cesium.WithFS(root),
		cesium.WithPointerLog(),
		cesium.WithInstrumentation(alamos.New("bench")),
		cesium.WithGCConfig(cesium.GCConfig{Rate: rate}),
	}, opts...)...)
	if err != nil {
		b.Fatal(err)
	}
	r.opened = time.Since(began)
	r.db, r.stop = db, testutil.GoRun(b.Context(), db.Run)
	return r
}

func (r *clockRun) close() {
	r.b.Helper()
	if err := errors.Join(r.stop(), r.db.Close(context.Background())); err != nil {
		r.b.Fatal(err)
	}
}

// clockBytes returns the size of the largest segment file of key in root.
func clockBytes(b *testing.B, root xfs.FS, key cesium.ChannelKey) int64 {
	b.Helper()
	infos, err := root.List(strconv.Itoa(int(key)))
	if err != nil {
		b.Fatal(err)
	}
	var most int64
	for _, i := range infos {
		if strings.HasSuffix(i.Name(), ".seg") {
			most = max(most, i.Size())
		}
	}
	return most
}

// awaitEncoded returns once the largest segment file of each of keys in root holds one
// block, which only an encoding gives the clocks of these benchmarks.
func awaitEncoded(b *testing.B, root xfs.FS, keys ...cesium.ChannelKey) {
	b.Helper()
	for _, key := range keys {
		for clockBytes(b, root, key) > encodedBytes {
			time.Sleep(time.Millisecond)
		}
	}
}

// clockFrames returns the stamps of frames of per stamps step apart, with a gap of a
// varied length before each.
func clockFrames(frames, per int, step telem.TimeStamp) []telem.TimeStamp {
	all := make([]telem.TimeStamp, 0, frames*per)
	x := telem.SecondTS
	for f := range frames {
		x += step + telem.TimeStamp(1+f%7)
		for range per {
			all = append(all, x)
			x += step
		}
	}
	return all
}

// writeClock writes stamps to the index keys[0], and zeros to each float32 channel of
// the rest of keys, in commits of per stamps.
func writeClock(
	b *testing.B,
	db *cesium.DB,
	keys []cesium.ChannelKey,
	stamps []telem.TimeStamp,
	per int,
) {
	b.Helper()
	w, err := db.OpenWriter(b.Context(), cesium.WriterConfig{
		Channels: keys,
		Clock:    keys[0],
		Start:    stamps[0],
	})
	if err != nil {
		b.Fatal(err)
	}
	serveSyncDue(b, w)
	for s := range slices.Chunk(stamps, per) {
		series := make([]telem.Series, len(keys))
		series[0] = telem.NewSeries(s)
		for i := 1; i < len(series); i++ {
			series[i] = telem.NewSeries(make([]float32, len(s)))
		}
		writeAndCommit(b, w, telem.MultiFrame(keys, series))
	}
	if err = w.Close(b.Context()); err != nil {
		b.Fatal(err)
	}
}

// sealAfter writes one stamp past the span bound of the segments that end at last,
// which seals them.
func sealAfter(
	b *testing.B,
	db *cesium.DB,
	keys []cesium.ChannelKey,
	last telem.TimeStamp,
) {
	b.Helper()
	writeClock(b, db, keys, []telem.TimeStamp{last + sealGap}, 1)
}

// BenchmarkProgressionSize scans the clock of a Driver card, 400 writes of 125 stamps
// 40 µs apart, that the compactor stored as progressions. It reports the bytes of the
// segment file of the clock before and after the encoding.
func BenchmarkProgressionSize(b *testing.B) {
	root := tempRoot(b)
	r := openClockRun(b, root, heldRate)
	keys := createIndexedChannels(b, r.db, 1, 0)
	stamps := clockFrames(400, 125, 40*telem.MicrosecondTS)
	writeClock(b, r.db, keys, stamps, 125)
	sealAfter(b, r.db, keys, stamps[len(stamps)-1])
	before := clockBytes(b, root, keys[0])
	r.close()
	r = openClockRun(b, root, fastRate)
	awaitEncoded(b, root, keys...)
	b.ReportAllocs()
	for b.Loop() {
		if read := readAll(b, r.db, keys); read != len(stamps)+1 {
			b.Fatalf("read %d stamps, want %d", read, len(stamps)+1)
		}
	}
	b.ReportMetric(float64(before), "v1-bytes")
	b.ReportMetric(float64(clockBytes(b, root, keys[0])), "v2-bytes")
	r.close()
}

// BenchmarkReadProgressions reads a sealed clock of 1M stamps 1 ms apart and a data
// channel, with the clock at version 1 with read checks off and on, and as
// progressions, whose reads are always checked. It scans the clock, scans both
// channels, seeks an iterator of the data to random stamps, and reads one sample of the
// data at random stamps.
func BenchmarkReadProgressions(b *testing.B) {
	for _, layout := range []struct {
		name string
		rate telem.Size
		opts []cesium.Option
	}{
		{name: "1", rate: heldRate},
		{
			name: "1-checked",
			rate: heldRate,
			opts: []cesium.Option{cesium.WithReadsChecked()},
		},
		{name: "2", rate: fastRate},
	} {
		b.Run("version="+layout.name, func(b *testing.B) {
			root := tempRoot(b)
			r := openClockRun(b, root, layout.rate, layout.opts...)
			keys := createIndexedChannels(b, r.db, 1, 1)
			stamps := clockFrames(1, 1_000_000, telem.MillisecondTS)
			writeClock(b, r.db, keys, stamps, len(stamps))
			sealAfter(b, r.db, keys, stamps[len(stamps)-1])
			if layout.rate != heldRate {
				awaitEncoded(b, root, keys[0])
			}
			readClockCases(b, r.db, keys, stamps)
			r.close()
		})
	}
}

func readClockCases(
	b *testing.B,
	db *cesium.DB,
	keys []cesium.ChannelKey,
	stamps []telem.TimeStamp,
) {
	b.Helper()
	for _, scan := range []struct {
		name string
		keys []cesium.ChannelKey
	}{{name: "clock", keys: keys[:1]}, {name: "both", keys: keys}} {
		b.Run("read="+scan.name, func(b *testing.B) {
			b.ReportAllocs()
			want := len(scan.keys) * (len(stamps) + 1)
			for b.Loop() {
				if read := readAll(b, db, scan.keys); read != want {
					b.Fatalf("read %d samples, want %d", read, want)
				}
			}
		})
	}
	b.Run("read=seek", func(b *testing.B) {
		iter, err := db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: keys[1:],
		})
		if err != nil {
			b.Fatal(err)
		}
		r := rand.New(rand.NewPCG(1, 2))
		b.ReportAllocs()
		for b.Loop() {
			if !iter.SeekGE(b.Context(), stamps[r.IntN(len(stamps))]) {
				b.Fatal("seek found no sample")
			}
		}
		if err = iter.Close(); err != nil {
			b.Fatal(err)
		}
	})
	b.Run("read=point", func(b *testing.B) {
		r := rand.New(rand.NewPCG(1, 2))
		b.ReportAllocs()
		for b.Loop() {
			s := stamps[r.IntN(len(stamps))]
			fr, err := db.Read(b.Context(), s.Range(s+1), keys[1])
			if err != nil {
				b.Fatal(err)
			}
			if read := fr.Get(keys[1]).Len(); read != 1 {
				b.Fatalf("read %d samples at %d, want 1", read, s)
			}
		}
	})
}

// BenchmarkEncodeLatency measures each auto-commit Write of a live writer on the OS
// file system while the compactor encodes a clock of 64 MiB at the default rate, two
// passes of 4 s each. With encode=false, the rate holds the encoding at its first job,
// and the window lasts as long. The clock is durable before the window starts. It
// reports the p50, p99, and max of the times of the Writes in the windows, and their
// count.
func BenchmarkEncodeLatency(b *testing.B) {
	for _, shape := range []latencyShape{
		{name: "1ch-1kHz", channels: 1, samples: 1},
		{name: "32ch-25kHz", channels: 32, samples: 25},
	} {
		for _, encode := range []bool{false, true} {
			b.Run(
				fmt.Sprintf("shape=%s/encode=%t", shape.name, encode),
				func(b *testing.B) { benchmarkEncodeLatency(b, shape, encode) },
			)
		}
	}
}

func benchmarkEncodeLatency(b *testing.B, shape latencyShape, encode bool) {
	b.Helper()
	gc := cesium.GCConfig{Rate: heldRate}
	if encode {
		gc = cesium.GCConfig{}
	}
	c := openCompactBench(b, gc)
	l := c.openLive(shape)
	const per = 1 << 17
	stamps := clockFrames(64, per, telem.MillisecondTS)
	windows := make([][]time.Duration, 0, b.N)
	b.ResetTimer()
	for i := range b.N {
		b.StopTimer()
		clock := []cesium.ChannelKey{cesium.ChannelKey(1_000 + i)}
		if err := c.db.CreateChannel(b.Context(), cesium.Channel{
			Key:      clock[0],
			IsIndex:  true,
			DataType: telem.TimestampT,
		}); err != nil {
			b.Fatal(err)
		}
		writeClock(b, c.db, clock, stamps, per)
		stop := l.run()
		b.StartTimer()
		sealAfter(b, c.db, clock, stamps[len(stamps)-1])
		// The limiter keeps the encoding past this sleep. A poll during it would add
		// load that encode=false does not have.
		time.Sleep(8 * time.Second)
		if encode {
			awaitEncoded(b, c.root, clock...)
		}
		b.StopTimer()
		windows = append(windows, stop())
		b.StartTimer()
	}
	b.StopTimer()
	if err := l.w.Close(b.Context()); err != nil {
		b.Fatal(err)
	}
	reportLatency(b, slices.Concat(windows...))
}

// BenchmarkProgressionBacklog writes 1,000 sealed clocks of 16,400 stamps 1 ms apart,
// past 2 blocks each, whose encoding the rate holds. Then it opens the database again,
// as a restart does. It reports the time of that open, the time from its start until
// every clock is encoded at the default rate, the time per clock of the same backlog at
// no rate limit, the time of an open of the cleared database, and the bytes of the head
// before and after the encodings. The default log holds the whole backlog, so no head
// does. The smallest log switches often, so the heads hold the backlog.
func BenchmarkProgressionBacklog(b *testing.B) {
	b.Run("log=default", func(b *testing.B) { progressionBacklog(b) })
	b.Run("log=smallest", func(b *testing.B) {
		progressionBacklog(
			b,
			cesium.WithLogDeleteReserve(log.MinDeleteReserve),
			cesium.WithLogFileSize(telem.Size(log.MinFileSizeAt(log.MinDeleteReserve))),
		)
	})
}

func progressionBacklog(b *testing.B, opts ...cesium.Option) {
	b.Helper()
	const clocks = 1_000
	stamps := clockFrames(1, 16_400, telem.MillisecondTS)
	// backlog writes the clocks to a new root and encodes them at rate after a restart.
	// It returns the root, the open time, the time until the encodings end, and the
	// bytes of the head that the restart read.
	backlog := func(rate telem.Size) (
		root xfs.FS,
		opened, cleared time.Duration,
		head int64,
	) {
		root = tempRoot(b)
		r := openClockRun(b, root, heldRate, opts...)
		keys := createIndexedChannels(b, r.db, clocks, 0)
		for _, key := range keys {
			clock := []cesium.ChannelKey{key}
			writeClock(b, r.db, clock, stamps, len(stamps))
			sealAfter(b, r.db, clock, stamps[len(stamps)-1])
		}
		r.close()
		head = newestHead(b, root)
		began := time.Now()
		r = openClockRun(b, root, rate, opts...)
		awaitEncoded(b, root, keys...)
		cleared = time.Since(began)
		r.close()
		return root, r.opened, cleared, head
	}
	for range b.N {
		root, opened, cleared, head := backlog(0)
		_, _, unlimited, _ := backlog(fastRate)
		headClear := newestHead(b, root)
		r := openClockRun(b, root, 0, opts...)
		r.close()
		b.ReportMetric(float64(opened.Nanoseconds()), "open-ns")
		b.ReportMetric(float64(cleared.Nanoseconds()), "backlog-ns")
		b.ReportMetric(float64(unlimited.Nanoseconds())/clocks, "clock-ns")
		b.ReportMetric(float64(r.opened.Nanoseconds()), "open-clear-ns")
		b.ReportMetric(float64(head), "head-bytes")
		b.ReportMetric(float64(headClear), "head-clear-bytes")
	}
}

// newestHead returns the bytes of the head file of the highest generation in root.
func newestHead(b *testing.B, root xfs.FS) int64 {
	b.Helper()
	infos, err := root.List("")
	if err != nil {
		b.Fatal(err)
	}
	infos = slices.DeleteFunc(infos, func(i os.FileInfo) bool {
		return !strings.HasSuffix(i.Name(), ".head")
	})
	if len(infos) == 0 {
		b.Fatal("no head")
	}
	return slices.MaxFunc(infos, func(x, y os.FileInfo) int {
		return cmp.Compare(x.Name(), y.Name())
	}).Size()
}
