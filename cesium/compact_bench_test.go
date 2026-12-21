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
	"math"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/testutil"
)

// unlinkFS signals unlinked when it removes the file that watch named.
type unlinkFS struct {
	xfs.FS
	unlinked chan struct{}
	mu       sync.Mutex
	target   string
}

func (f *unlinkFS) watch(name string) {
	f.mu.Lock()
	f.target = name
	f.mu.Unlock()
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
	hit := err == nil && name == f.target
	f.mu.Unlock()
	if hit {
		f.unlinked <- struct{}{}
	}
	return err
}

// largest returns the path of the largest file in dir of fs.
func largest(b *testing.B, fs xfs.FS, dir string) string {
	b.Helper()
	infos, err := fs.List(dir)
	if err != nil {
		b.Fatal(err)
	}
	if len(infos) == 0 {
		b.Fatalf("no file in %s", dir)
	}
	top := slices.MaxFunc(infos, func(x, y os.FileInfo) int {
		return cmp.Compare(x.Size(), y.Size())
	})
	return dir + "/" + top.Name()
}

// BenchmarkCompact rewrites one sealed segment of int64 samples whose middle half a
// delete took out, per iteration, on the OS file system with no rate limit. The time of
// an iteration runs from the return of the delete to the unlink of the old file, and
// its bytes are the live bytes of the copy.
func BenchmarkCompact(b *testing.B) {
	for _, size := range []int{1 << 20, 64 << 20} {
		b.Run(fmt.Sprintf("size=%dMiB", size>>20), func(b *testing.B) {
			benchmarkCompact(b, size)
		})
	}
}

// compactBench is a database on the OS file system with an index channel and an int64
// channel.
type compactBench struct {
	b      *testing.B
	db     *cesium.DB
	root   xfs.FS
	fs     *unlinkFS
	keys   []cesium.ChannelKey
	stamps []telem.TimeStamp
	data   telem.Series
}

func openCompactBench(b *testing.B, gc cesium.GCConfig) *compactBench {
	b.Helper()
	root, err := xfs.Default.Sub(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	c := &compactBench{
		b:    b,
		root: root,
		fs:   &unlinkFS{FS: root, unlinked: make(chan struct{}, 1)},
		keys: []cesium.ChannelKey{1, 2},
	}
	if c.db, err = cesium.Open(
		b.Context(),
		"",
		cesium.WithFS(c.fs),
		cesium.WithPointerLog(),
		cesium.WithInstrumentation(alamos.New("bench")),
		cesium.WithGCConfig(gc),
	); err != nil {
		b.Fatal(err)
	}
	stop := testutil.GoRun(b.Context(), c.db.Run)
	b.Cleanup(func() {
		if err := errors.Join(stop(), c.db.Close(context.Background())); err != nil {
			b.Error(err)
		}
	})
	if err = c.db.CreateChannel(
		b.Context(),
		cesium.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
		cesium.Channel{Key: 2, Index: 1, DataType: telem.Int64T},
	); err != nil {
		b.Fatal(err)
	}
	return c
}

// write writes stamps and data from start in one commit.
func (c *compactBench) write(start telem.TimeStamp, stamps, data telem.Series) {
	c.b.Helper()
	w, err := c.db.OpenWriter(
		c.b.Context(),
		cesium.WriterConfig{Channels: c.keys, Clock: c.keys[0], Start: start},
	)
	if err != nil {
		c.b.Fatal(err)
	}
	serveSyncDue(c.b, w)
	if _, _, err = w.Write(
		c.b.Context(),
		telem.MultiFrame(c.keys, []telem.Series{stamps, data}),
		nil,
	); err != nil {
		c.b.Fatal(err)
	}
	if _, _, err = w.Commit(c.b.Context(), nil); err != nil {
		c.b.Fatal(err)
	}
	if err = w.Close(c.b.Context()); err != nil {
		c.b.Fatal(err)
	}
}

// sealGap is past the span bound, so a write that starts it after a segment seals it.
const sealGap = 8 * 24 * 60 * 60 * telem.SecondTS

// prepare writes a sealed segment of size bytes of int64 samples at stretch i, and
// returns the middle half of its stamps and its whole stretch.
func (c *compactBench) prepare(i, size int) (middle, whole telem.TimeRange) {
	c.b.Helper()
	n := size / 8
	if len(c.stamps) != n {
		c.stamps = make([]telem.TimeStamp, n)
		c.data = telem.NewSeries(make([]int64, n))
	}
	first := telem.TimeStamp(i+1) * 2 * sealGap
	for j := range c.stamps {
		c.stamps[j] = first + telem.TimeStamp(j)*telem.MillisecondTS
	}
	c.write(first, telem.NewSeries(c.stamps), c.data)
	last := first + sealGap
	c.write(
		last,
		telem.NewSeries([]telem.TimeStamp{last}),
		telem.NewSeries([]int64{0}),
	)
	c.encoded(size)
	quarter := telem.TimeStamp(n/4) * telem.MillisecondTS
	return (first + quarter).Range(first + 3*quarter), first.Range(last + 1)
}

// encoded waits until the compactor stores the sealed clock of size stamp bytes as
// progressions, so that a timed rewrite of the data is the only one in progress.
func (c *compactBench) encoded(size int) {
	c.b.Helper()
	for {
		infos, err := c.root.List("1")
		if err != nil {
			c.b.Fatal(err)
		}
		if !slices.ContainsFunc(infos, func(f os.FileInfo) bool {
			return f.Size() >= int64(size)
		}) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (c *compactBench) delete(keys []cesium.ChannelKey, tr telem.TimeRange) {
	c.b.Helper()
	if err := c.db.DeleteTimeRange(c.b.Context(), keys, nil, tr); err != nil {
		c.b.Fatal(err)
	}
}

func benchmarkCompact(b *testing.B, size int) {
	b.Helper()
	c := openCompactBench(b, cesium.GCConfig{Rate: 1 << 50})
	b.SetBytes(int64(size / 2))
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		b.StopTimer()
		middle, whole := c.prepare(i, size)
		c.fs.watch(largest(b, c.root, "2"))
		c.delete(c.keys[1:], middle)
		b.StartTimer()
		<-c.fs.unlinked
		b.StopTimer()
		// The delete of the whole stretch unlinks the segments of both keys, which
		// keeps the disk use flat.
		c.delete(c.keys, whole)
		b.StartTimer()
	}
}

// latencyShape is the load of a live writer: one write a millisecond, of samples
// samples to each of channels int64 channels and their index.
type latencyShape struct {
	name     string
	channels int
	samples  int
}

// BenchmarkCompactLatency measures each auto-commit Write of a live writer on the OS
// file system while the compactor rewrites a 64 MiB segment whose middle half a delete
// took out, at each rate. At rate=off no segment is a candidate of a rewrite, and the
// window runs for a second after the same delete. It reports the p50, p99, and max of
// the times of the Writes that start in the windows, and their count. The time of an
// iteration runs from the return of the delete to the unlink of the old file.
func BenchmarkCompactLatency(b *testing.B) {
	shapes := []latencyShape{
		{name: "1ch-1kHz", channels: 1, samples: 1},
		{name: "32ch-25kHz", channels: 32, samples: 25},
	}
	for _, shape := range shapes {
		for _, rate := range []telem.Size{0, 16 << 20, 64 << 20, 256 << 20} {
			name := "off"
			if rate > 0 {
				name = fmt.Sprintf("%dMiB", rate>>20)
			}
			b.Run(
				fmt.Sprintf("shape=%s/rate=%s", shape.name, name),
				func(b *testing.B) { benchmarkCompactLatency(b, shape, rate) },
			)
		}
	}
}

func benchmarkCompactLatency(b *testing.B, shape latencyShape, rate telem.Size) {
	b.Helper()
	// No dead share is above 1, so a threshold of 1 makes no candidate of a rewrite.
	gc := cesium.GCConfig{Threshold: 1}
	if rate > 0 {
		gc = cesium.GCConfig{Rate: rate}
	}
	c := openCompactBench(b, gc)
	l := c.openLive(shape)
	const size = 64 << 20
	if rate > 0 {
		b.SetBytes(size / 2)
	}
	windows := make([][]time.Duration, 0, b.N)
	b.ResetTimer()
	for i := range b.N {
		b.StopTimer()
		middle, whole := c.prepare(i, size)
		c.fs.watch(largest(b, c.root, "2"))
		stop := l.run()
		c.delete(c.keys[1:], middle)
		b.StartTimer()
		if rate > 0 {
			<-c.fs.unlinked
		} else {
			time.Sleep(time.Second)
		}
		b.StopTimer()
		windows = append(windows, stop())
		c.delete(c.keys, whole)
		b.StartTimer()
	}
	b.StopTimer()
	// The context of b ends before its cleanups, and with it the log that a close
	// needs.
	if err := l.w.Close(b.Context()); err != nil {
		b.Fatal(err)
	}
	reportLatency(b, slices.Concat(windows...))
}

// live is an auto-commit writer of a latencyShape on channels of its own.
type live struct {
	b       *testing.B
	w       *cesium.Writer
	keys    []cesium.ChannelKey
	samples int
	next    telem.TimeStamp
	step    telem.TimeStamp
}

func (c *compactBench) openLive(shape latencyShape) *live {
	c.b.Helper()
	keys := make([]cesium.ChannelKey, shape.channels+1)
	chs := make([]cesium.Channel, len(keys))
	for j := range keys {
		keys[j] = cesium.ChannelKey(10 + j)
		chs[j] = cesium.Channel{Key: keys[j], Index: keys[0], DataType: telem.Int64T}
	}
	chs[0] = cesium.Channel{Key: keys[0], IsIndex: true, DataType: telem.TimestampT}
	if err := c.db.CreateChannel(c.b.Context(), chs...); err != nil {
		c.b.Fatal(err)
	}
	w, err := c.db.OpenWriter(c.b.Context(), cesium.WriterConfig{
		Channels:         keys,
		Clock:            keys[0],
		Start:            telem.SecondTS,
		EnableAutoCommit: new(true),
	})
	if err != nil {
		c.b.Fatal(err)
	}
	serveSyncDue(c.b, w)
	return &live{
		b:       c.b,
		w:       w,
		keys:    keys,
		samples: shape.samples,
		next:    telem.SecondTS,
		step:    telem.SecondTS / telem.TimeStamp(1000*shape.samples),
	}
}

// run writes once a millisecond until stop is called. stop returns the time of each
// Write, from its call to its return.
func (l *live) run() (stop func() []time.Duration) {
	done := make(chan struct{})
	exited := make(chan struct{})
	var (
		took []time.Duration
		err  error
	)
	go func() {
		defer close(exited)
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
			}
			fr := l.frame()
			begin := time.Now()
			if _, _, err = l.w.Write(l.b.Context(), fr, nil); err != nil {
				return
			}
			took = append(took, time.Since(begin))
		}
	}()
	return func() []time.Duration {
		close(done)
		<-exited
		if err != nil {
			l.b.Fatal(err)
		}
		return took
	}
}

func (l *live) frame() telem.Frame[cesium.ChannelKey] {
	stamps := make([]telem.TimeStamp, l.samples)
	for j := range stamps {
		stamps[j] = l.next
		l.next += l.step
	}
	series := make([]telem.Series, len(l.keys))
	series[0] = telem.NewSeries(stamps)
	for j := 1; j < len(series); j++ {
		series[j] = telem.NewSeries(make([]int64, l.samples))
	}
	return telem.MultiFrame(l.keys, series)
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
