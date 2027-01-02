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
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

const (
	// heldRate is a background read rate that stops each encoding after its first job.
	heldRate telem.Size = 1
	// fastRate is a background read rate that no encoding or rewrite reaches.
	fastRate telem.Size = 1 << 50
	// encodedBytes is the file size of a clock that its progressions store in one
	// block, with the trailer of the block.
	encodedBytes = 65_540
	// sealGap is past the span bound, so a write that starts it after a segment seals
	// the segment.
	sealGap = 8 * telem.TimeStamp(telem.Day)
)

// atRate returns the option of a background read rate, the default one for zero.
func atRate(rate telem.Size) cesium.Option {
	return cesium.WithGCConfig(rewrite.GCConfig{Rate: rate})
}

// noRoom leaves no space for encodings, so the background work only frees space.
func noRoom() cesium.Option {
	return cesium.WithRewriteRoom(func() telem.Size { return 0 })
}

// sealAfter writes one sample past the span bound of the segments of keys that end at
// last, which seals them.
func sealAfter(
	b *testing.B,
	db *cesium.DB,
	keys []cesium.ChannelKey,
	last telem.TimeStamp,
) {
	b.Helper()
	storeBench(b, db, keys, benchStamps(1, last+sealGap, 0), floats(1))
}

// largest returns the largest file of key in root, and its size.
func largest(b *testing.B, root xfs.FS, key cesium.ChannelKey) (string, int64) {
	b.Helper()
	dir := strconv.Itoa(int(key))
	infos, err := root.List(dir)
	if err != nil {
		b.Fatal(err)
	}
	if len(infos) == 0 {
		b.Fatalf("no file in %s", dir)
	}
	top := slices.MaxFunc(infos, func(x, y os.FileInfo) int {
		return cmp.Compare(x.Size(), y.Size())
	})
	return dir + "/" + top.Name(), top.Size()
}

// awaitEncoded returns once the largest file of each of keys in root holds one block,
// which only an encoding gives the clocks of these benchmarks.
func awaitEncoded(b *testing.B, root xfs.FS, keys ...cesium.ChannelKey) {
	b.Helper()
	for _, key := range keys {
		waitUntil(b, "encoding of a clock", func() (bool, error) {
			_, size := largest(b, root, key)
			return size <= encodedBytes, nil
		})
	}
}

// unlinkFS signals unlinked when it removes the file that watch named.
type unlinkFS struct {
	xfs.FS
	unlinked chan struct{}
	mu       sync.Mutex
	target   string
}

func (f *unlinkFS) watch(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.target = name
}

func (f *unlinkFS) Sub(name string) (xfs.FS, error) {
	if name != "" {
		return f.FS.Sub(name)
	}
	return f, nil
}

func (f *unlinkFS) Remove(name string) error {
	err := f.FS.Remove(name)
	f.mu.Lock()
	watched := name == f.target
	f.mu.Unlock()
	if err == nil && watched {
		f.unlinked <- struct{}{}
	}
	return err
}

// compactBench is a database on disk with a clock and an int64 channel, whose sealed
// segments a benchmark deletes in part.
type compactBench struct {
	b  *testing.B
	db *cesium.DB
	fs *unlinkFS
}

func openCompactBench(b *testing.B, opts ...cesium.Option) *compactBench {
	b.Helper()
	fs := &unlinkFS{FS: benchRoot(b, false), unlinked: make(chan struct{}, 1)}
	db, end := openBench(b, fs, opts...)
	b.Cleanup(end)
	return &compactBench{b: b, db: db, fs: fs}
}

// prepare stores a sealed segment of size bytes of int64 samples at stretch i, and
// returns the middle half of its stamps and its whole stretch. It watches the file of
// the data. Open the database with noRoom, so that a rewrite of the data is the only
// one in progress.
func (c *compactBench) prepare(i, size int) (middle, whole telem.TimeRange) {
	c.b.Helper()
	n := size / 8
	stamps := benchStamps(n, telem.TimeStamp(i+1)*2*sealGap, telem.MillisecondTS)
	storeBench(c.b, c.db, benchKeys, stamps, telem.MakeSeries(telem.Int64T, n))
	last := stamps[0] + sealGap
	storeBench(
		c.b,
		c.db,
		benchKeys,
		benchStamps(1, last, 0),
		telem.MakeSeries(telem.Int64T, 1),
	)
	name, _ := largest(c.b, c.fs, benchKeys[1])
	c.fs.watch(name)
	return stamps[n/4].Range(stamps[3*n/4]), stamps[0].Range(last + 1)
}

func (c *compactBench) delete(keys []cesium.ChannelKey, tr telem.TimeRange) {
	c.b.Helper()
	if err := c.db.DeleteTimeRange(c.b.Context(), keys, nil, tr); err != nil {
		c.b.Fatal(err)
	}
}

// BenchmarkCompact rewrites one sealed segment of int64 samples whose middle half a
// delete took out, per iteration, on disk with no rate limit. The time of an iteration
// runs from the return of the delete to the unlink of the old file, and its bytes are
// the live bytes of the copy.
func BenchmarkCompact(b *testing.B) {
	for _, size := range []int{1 << 20, 64 << 20} {
		b.Run(fmt.Sprintf("size=%dMiB", size>>20), func(b *testing.B) {
			c := openCompactBench(b, atRate(fastRate), noRoom())
			b.SetBytes(int64(size / 2))
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				b.StopTimer()
				middle, whole := c.prepare(i, size)
				c.delete(benchKeys[1:], middle)
				b.StartTimer()
				<-c.fs.unlinked
				b.StopTimer()
				// The delete of the whole stretch unlinks the segments of both keys,
				// which keeps the disk use flat.
				c.delete(benchKeys, whole)
				b.StartTimer()
			}
		})
	}
}

// BenchmarkEncode scans the clock of a Driver card, 400 writes of 125 stamps 40 µs
// apart, that the compactor stored as progressions. It reports the bytes of the segment
// file of the clock before and after the encoding.
func BenchmarkEncode(b *testing.B) {
	const frames, samples = 400, 125
	root, keys := benchRoot(b, false), benchKeys[:1]
	db, end := openBench(b, root, atRate(heldRate))
	w := openBenchWriter(b, db, benchConfig(keys, telem.Float32T))
	start := telem.SecondTS
	for i := range frames {
		stamps := benchStamps(samples, start, 40*telem.MicrosecondTS)
		writeAndCommit(b, w, benchFrame(keys, stamps, telem.Series{}))
		// The gap between two frames varies.
		start = stamps[samples-1] + 40*telem.MicrosecondTS + telem.TimeStamp(1+i%7)
	}
	closeWriters(b, w)
	sealAfter(b, db, keys, start)
	_, before := largest(b, root, keys[0])
	end()
	db, end = openBench(b, root, atRate(fastRate))
	defer end()
	awaitEncoded(b, root, keys...)
	b.ReportAllocs()
	for b.Loop() {
		readAll(b, db, keys, frames*samples+1)
	}
	_, after := largest(b, root, keys[0])
	b.ReportMetric(float64(before), "bare-bytes")
	b.ReportMetric(float64(after), "encoded-bytes")
}

// BenchmarkWriteLatency measures each auto-commit Write of a live writer on disk, once
// a millisecond, beside background work: none; the roll of a file about every 50
// writes; the encoding of a clock of 64 MiB at the default rate; the packing of a
// sensor of 64 MiB, at a rate; the delete of the middle half of a 64 MiB segment; or
// that delete and the rewrite that follows it, at a rate. A window of an iteration
// lasts a second, or as long as its work. It reports the p50, p99, and max of the times
// of the Writes in the windows, and their count.
func BenchmarkWriteLatency(b *testing.B) {
	for _, shape := range []struct {
		name              string
		channels, samples int
	}{
		{name: "1ch-1kHz", channels: 1, samples: 1},
		{name: "32ch-25kHz", channels: 32, samples: 25},
	} {
		for _, c := range []struct {
			beside string
			window latencyWindow
			opts   []cesium.Option
		}{
			{"none", idleWindow, nil},
			{"roll", idleWindow, []cesium.Option{
				cesium.WithFileSizeCap(telem.Size(50 * 8 * shape.samples)),
			}},
			{"encode", encodeWindow, nil},
			{"pack-16MiB", packWindow, []cesium.Option{atRate(16 << 20)}},
			{"pack-64MiB", packWindow, []cesium.Option{atRate(64 << 20)}},
			// No dead share is above 1, so no segment is due for a rewrite.
			{"delete", deleteWindow, []cesium.Option{
				cesium.WithGCConfig(rewrite.GCConfig{Threshold: 1}), noRoom(),
			}},
			{"rewrite-16MiB", rewriteWindow, []cesium.Option{
				atRate(16 << 20), noRoom(),
			}},
			{"rewrite-64MiB", rewriteWindow, []cesium.Option{
				atRate(64 << 20), noRoom(),
			}},
			{"rewrite-256MiB", rewriteWindow, []cesium.Option{
				atRate(256 << 20), noRoom(),
			}},
		} {
			b.Run(fmt.Sprintf("shape=%s/beside=%s", shape.name, c.beside), func(
				b *testing.B,
			) {
				bench := openCompactBench(b, c.opts...)
				l := openLive(b, bench.db, shape.channels, shape.samples)
				took := make([]time.Duration, 0, 1_000*b.N)
				b.ResetTimer()
				for i := range b.N {
					b.StopTimer()
					work, after := c.window(bench, i)
					stop := l.start()
					b.StartTimer()
					work()
					b.StopTimer()
					took = append(took, stop()...)
					after()
					b.StartTimer()
				}
				b.StopTimer()
				closeWriters(b, l.w)
				reportLatency(b, took)
			})
		}
	}
}

// latencyWindow prepares iteration i. work goes on while the live writer writes, and
// after cleans up when the window is over.
type latencyWindow func(c *compactBench, i int) (work, after func())

func idleWindow(*compactBench, int) (work, after func()) {
	return func() { time.Sleep(time.Second) }, func() {}
}

func encodeWindow(c *compactBench, i int) (work, after func()) {
	c.b.Helper()
	const n = 1 << 17
	clock := []cesium.ChannelKey{cesium.ChannelKey(1_000 + i)}
	w := openBenchWriter(c.b, c.db, benchConfig(clock, telem.Float32T))
	start := telem.SecondTS
	for range 64 {
		stamps := benchStamps(n, start, telem.MillisecondTS)
		writeAndCommit(c.b, w, benchFrame(clock, stamps, telem.Series{}))
		start = stamps[n-1] + telem.MillisecondTS + 1
	}
	closeWriters(c.b, w)
	return func() {
		sealAfter(c.b, c.db, clock, start)
		// The default rate keeps the encoding past this sleep, and a poll would add
		// load.
		time.Sleep(8 * time.Second)
		awaitEncoded(c.b, c.fs, clock...)
	}, func() {}
}

func packWindow(c *compactBench, i int) (work, after func()) {
	c.b.Helper()
	const n = 1 << 18
	r := rand.New(rand.NewPCG(3, 4))
	samples := packedSamples(n, func(i int) float32 { return sensorSample(r, i) })
	cfg := benchConfig(benchKeys, telem.Float32T)
	cfg.Start = telem.TimeStamp(i+1) * 2 * sealGap
	w := openBenchWriter(c.b, c.db, cfg)
	next := cfg.Start
	for range 64 {
		stamps := benchStamps(n, next, telem.MillisecondTS)
		writeAndCommit(c.b, w, benchFrame(benchKeys, stamps, samples))
		next = stamps[n-1] + telem.MillisecondTS
	}
	closeWriters(c.b, w)
	_, raw := largest(c.b, c.fs, benchKeys[1])
	return func() {
			sealAfter(c.b, c.db, benchKeys, next)
			for held := raw; held > raw*4/5; _, held = largest(c.b, c.fs, benchKeys[1]) {
				time.Sleep(20 * time.Millisecond)
			}
		}, func() {
			c.delete(benchKeys, cfg.Start.Range(next+sealGap+1))
		}
}

func rewriteWindow(c *compactBench, i int) (work, after func()) {
	c.b.Helper()
	middle, whole := c.prepare(i, 64<<20)
	return func() {
		c.delete(benchKeys[1:], middle)
		<-c.fs.unlinked
	}, func() { c.delete(benchKeys, whole) }
}

// deleteWindow makes the delete of rewriteWindow on a database that rewrites nothing.
func deleteWindow(c *compactBench, i int) (work, after func()) {
	c.b.Helper()
	middle, whole := c.prepare(i, 64<<20)
	return func() {
			c.delete(benchKeys[1:], middle)
			time.Sleep(time.Second)
		}, func() {
			c.delete(benchKeys, whole)
			<-c.fs.unlinked
		}
}

// live is an auto-commit writer of int64 channels of its own.
type live struct {
	b       *testing.B
	w       *cesium.Writer
	keys    []cesium.ChannelKey
	samples int
	next    telem.TimeStamp
}

func openLive(b *testing.B, db *cesium.DB, channels, samples int) *live {
	b.Helper()
	keys := benchRange(10, 1+channels)
	cfg := benchConfig(keys, telem.Int64T)
	cfg.EnableAutoCommit = new(true)
	return &live{
		b:       b,
		w:       openBenchWriter(b, db, cfg),
		keys:    keys,
		samples: samples,
		next:    telem.SecondTS,
	}
}

// start writes once a millisecond until stop is called. stop returns the time of each
// Write.
func (l *live) start() (stop func() []time.Duration) {
	var (
		took []time.Duration
		wg   sync.WaitGroup
		done = make(chan struct{})
		step = telem.MillisecondTS / telem.TimeStamp(l.samples)
	)
	wg.Go(func() {
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
			}
			stamps := benchStamps(l.samples, l.next, step)
			l.next += telem.MillisecondTS
			fr := benchFrame(l.keys, stamps, telem.MakeSeries(telem.Int64T, l.samples))
			begin := time.Now()
			if _, _, err := l.w.Write(l.b.Context(), fr, nil); err != nil {
				l.b.Error(err)
				return
			}
			took = append(took, time.Since(begin))
		}
	})
	return func() []time.Duration {
		close(done)
		wg.Wait()
		return took
	}
}

// reportLatency reports the p50, p99, and max of took, and its count.
func reportLatency(b *testing.B, took []time.Duration) {
	b.Helper()
	if len(took) == 0 {
		b.Fatal("no write started in a measured window")
	}
	slices.Sort(took)
	at := func(q float64) float64 {
		return float64(took[int(math.Ceil(q*float64(len(took))))-1])
	}
	b.ReportMetric(at(0.5), "p50-ns")
	b.ReportMetric(at(0.99), "p99-ns")
	b.ReportMetric(float64(took[len(took)-1]), "max-ns")
	b.ReportMetric(float64(len(took)), "writes")
}
