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
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	xtestutil "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// benchKeys are the keys of a benchmark with one clock and one data channel.
var benchKeys = []cesium.ChannelKey{1, 2}

// benchRoot returns an empty root in memory, or on disk when mem is false.
func benchRoot(b *testing.B, mem bool) xfs.FS {
	b.Helper()
	if mem {
		return xfs.NewMem()
	}
	root, err := xfs.Default.Sub(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	return root
}

// openIdle opens the database in root with the identity that root holds, with no Run,
// and returns the time that the open took.
func openIdle(
	b *testing.B,
	root xfs.FS,
	opts ...cesium.Option,
) (*cesium.DB, time.Duration) {
	b.Helper()
	id, _, err := cesium.RootIdentity(root)
	if err != nil {
		b.Fatal(err)
	}
	opts = append([]cesium.Option{
		cesium.WithFS(root),
		cesium.WithIdentity(id),
		cesium.WithInstrumentation(alamos.New("bench")),
	}, opts...)
	began := time.Now()
	db, err := cesium.Open(b.Context(), "", opts...)
	if err != nil {
		b.Fatal(err)
	}
	return db, time.Since(began)
}

// runBench runs db, and returns a function that ends it.
func runBench(b *testing.B, db *cesium.DB) (end func()) {
	b.Helper()
	stop := xtestutil.GoRun(b.Context(), db.Run)
	return func() {
		b.Helper()
		// The context of b ends before its cleanups.
		if err := errors.Join(stop(), db.Close(context.Background())); err != nil {
			b.Error(err)
		}
	}
}

// openBench opens and runs the database in root with the identity that root holds, and
// returns a function that ends it.
func openBench(
	b *testing.B,
	root xfs.FS,
	opts ...cesium.Option,
) (db *cesium.DB, end func()) {
	b.Helper()
	db, _ = openIdle(b, root, opts...)
	return db, runBench(b, db)
}

// openBenchDB opens and runs a new database until b ends. It has noRoom, so the samples
// stay as they are written, unless opts give it room.
func openBenchDB(b *testing.B, mem bool, opts ...cesium.Option) *cesium.DB {
	b.Helper()
	opts = append([]cesium.Option{noRoom()}, opts...)
	db, end := openBench(b, benchRoot(b, mem), opts...)
	b.Cleanup(end)
	return db
}

// benchTypes returns the data types of keys, a clock and data channels of type dt.
func benchTypes(
	keys []cesium.ChannelKey,
	dt telem.DataType,
) map[cesium.ChannelKey]telem.DataType {
	types := make(map[cesium.ChannelKey]telem.DataType, len(keys))
	for _, key := range keys {
		types[key] = dt
	}
	types[keys[0]] = telem.TimestampT
	return types
}

// benchRange returns n keys from first on.
func benchRange(first cesium.ChannelKey, n int) []cesium.ChannelKey {
	keys := make([]cesium.ChannelKey, n)
	for i := range keys {
		keys[i] = first + cesium.ChannelKey(i)
	}
	return keys
}

// openBenchWriter opens a writer of cfg that starts at the first second, unless cfg
// gives a start, and syncs it when its SyncDue fires.
func openBenchWriter(
	b *testing.B,
	db *cesium.DB,
	cfg cesium.WriterConfig,
) *cesium.Writer {
	b.Helper()
	if cfg.Start == 0 {
		cfg.Start = telem.SecondTS
	}
	w, err := db.OpenWriter(b.Context(), cfg)
	if err != nil {
		b.Fatal(err)
	}
	serveSyncDue(b, w)
	return w
}

// benchConfig returns the config of a writer of keys, a clock and data channels of type
// dt.
func benchConfig(keys []cesium.ChannelKey, dt telem.DataType) cesium.WriterConfig {
	return cesium.WriterConfig{
		Channels: keys,
		Clock:    keys[0],
		Types:    benchTypes(keys, dt),
	}
}

// serveSyncDue syncs each of writers when its SyncDue fires, on a goroutine of its own,
// until stop is called or b ends. Without it, the work that only a Sync releases piles
// up.
func serveSyncDue(b *testing.B, writers ...*cesium.Writer) (stop func()) {
	b.Helper()
	ctx, cancel := context.WithCancel(b.Context())
	var wg sync.WaitGroup
	for _, w := range writers {
		due := w.SyncDue()
		if due == nil {
			continue
		}
		wg.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-due:
					err := w.Sync(ctx)
					if err == nil {
						continue
					}
					if ctx.Err() == nil && !errors.Is(err, cesium.ErrWriterClosed) {
						b.Error(err)
					}
					return
				}
			}
		})
	}
	stop = sync.OnceFunc(func() {
		cancel()
		wg.Wait()
	})
	b.Cleanup(stop)
	return stop
}

func writeAndCommit(b *testing.B, w *cesium.Writer, fr cesium.Frame) {
	b.Helper()
	if _, _, err := w.Write(b.Context(), fr, nil); err != nil {
		b.Fatal(err)
	}
	if _, _, err := w.Commit(b.Context(), nil); err != nil {
		b.Fatal(err)
	}
}

// closeWriters closes each of ws in order.
func closeWriters(b *testing.B, ws ...*cesium.Writer) {
	b.Helper()
	for _, w := range ws {
		if err := w.Close(b.Context()); err != nil {
			b.Error(err)
		}
	}
}

// benchStamps returns n stamps step apart from start.
func benchStamps(n int, start, step telem.TimeStamp) []telem.TimeStamp {
	stamps := make([]telem.TimeStamp, n)
	for i := range stamps {
		stamps[i] = start + telem.TimeStamp(i)*step
	}
	return stamps
}

// benchFrame returns a frame of stamps for the first of keys and data for each other.
func benchFrame(
	keys []cesium.ChannelKey,
	stamps []telem.TimeStamp,
	data telem.Series,
) cesium.Frame {
	series := make([]telem.Series, len(keys))
	series[0] = telem.NewSeries(stamps)
	for i := 1; i < len(series); i++ {
		series[i] = data
	}
	return telem.MultiFrame(keys, series)
}

// storeBench stores stamps on the first of keys and data on each other in one commit.
func storeBench(
	b *testing.B,
	db *cesium.DB,
	keys []cesium.ChannelKey,
	stamps []telem.TimeStamp,
	data telem.Series,
) {
	b.Helper()
	cfg := benchConfig(keys, data.DataType)
	cfg.Start = stamps[0]
	w, err := db.OpenWriter(b.Context(), cfg)
	if err != nil {
		b.Fatal(err)
	}
	writeAndCommit(b, w, benchFrame(keys, stamps, data))
	closeWriters(b, w)
}

// floats returns n zeros.
func floats(n int) telem.Series { return telem.NewSeries(make([]float32, n)) }

// createIndexedChannels returns the given number of index channels, each with perIndex
// float32 data channels that it indexes, each index followed by its data channels.
func createIndexedChannels(indexes, perIndex int) []testutil.Channel {
	keys := benchRange(1, indexes*(1+perIndex))
	channels := make([]testutil.Channel, len(keys))
	for i, key := range keys {
		index := keys[i-i%(1+perIndex)]
		channels[i] = testutil.Channel{Key: key, Index: index, DataType: telem.Float32T}
		if key == index {
			channels[i] = testutil.Channel{
				Key:      key,
				IsIndex:  true,
				DataType: telem.TimestampT,
			}
		}
	}
	return channels
}

// countSamples reads every sample of an iterator of cfg, span at a time, and returns
// the number read.
func countSamples(
	ctx context.Context,
	db *cesium.DB,
	cfg cesium.IteratorConfig,
	span telem.TimeSpan,
) (int, error) {
	iter, err := db.OpenIterator(cfg)
	if err != nil {
		return 0, err
	}
	read := 0
	for iter.SeekFirst(ctx); iter.Next(ctx, span); {
		for _, series := range iter.Value().SeriesSlice() {
			read += int(series.Len())
		}
	}
	return read, errors.Join(iter.Error(), iter.Close())
}

// readAll reads every sample of keys, and expects want samples. It is safe to call on
// several goroutines.
func readAll(b *testing.B, db *cesium.DB, keys []cesium.ChannelKey, want int) {
	b.Helper()
	read, err := countSamples(b.Context(), db, cesium.IteratorConfig{
		Bounds:   telem.TimeRangeMax,
		Channels: keys,
	}, cesium.AutoSpan)
	if err != nil {
		b.Error(err)
	} else if read != want {
		b.Errorf("read %d samples, want %d", read, want)
	}
}

// loopReaders makes b.N reads on readers goroutines. It calls start for each goroutine,
// with random numbers of its own, and the goroutine calls the function that start
// returns for each read.
func loopReaders(b *testing.B, readers int, start func(*rand.Rand) (read func())) {
	b.Helper()
	b.ReportAllocs()
	if readers == 1 {
		read := start(rand.New(rand.NewPCG(1, 2)))
		for b.Loop() {
			read()
		}
		return
	}
	reads := make([]func(), readers)
	for i := range reads {
		reads[i] = start(rand.New(rand.NewPCG(uint64(i+1), 2)))
	}
	b.ResetTimer()
	var wg sync.WaitGroup
	for i, read := range reads {
		wg.Go(func() {
			for j := i; j < b.N; j += readers {
				read()
			}
		})
	}
	wg.Wait()
}

// waitUntil waits until done returns true. It fails b with the name of what it waits
// for after a minute.
func waitUntil(b *testing.B, name string, done func() (bool, error)) {
	b.Helper()
	for deadline := time.Now().Add(time.Minute); ; {
		ok, err := done()
		if err != nil {
			b.Fatal(err)
		}
		if ok {
			return
		}
		if time.Now().After(deadline) {
			b.Fatalf("no %s", name)
		}
		time.Sleep(time.Millisecond)
	}
}

// benchClock returns a clock that a benchmark moves by hand.
func benchClock() *timetestutil.Clock {
	return timetestutil.NewClock(
		time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
	)
}

// dailyDB is a database in memory whose switches a benchmark makes by moving its clock,
// one a day.
type dailyDB struct {
	b     *testing.B
	fs    xfs.FS
	clock *timetestutil.Clock
	size  telem.Size
	opts  []cesium.Option
	db    *cesium.DB
	end   func()
	// head is the generation of the newest head.
	head int
}

// openDailyDB opens a database with the part size size, or for zero the default of 8
// MiB, which these benchmarks never fill.
func openDailyDB(b *testing.B, size telem.Size, opts ...cesium.Option) *dailyDB {
	b.Helper()
	d := &dailyDB{b: b, fs: xfs.NewMem(), clock: benchClock(), size: size, opts: opts}
	d.db, d.end = d.open(d.fs)
	d.head = 1
	return d
}

// open opens the database in fs on the clock of d.
func (d *dailyDB) open(fs xfs.FS) (*cesium.DB, func()) {
	d.b.Helper()
	return openBench(d.b, fs, append([]cesium.Option{
		cesium.WithClock(d.clock),
		cesium.WithPartSize(d.size),
	}, d.opts...)...)
}

func (d *dailyDB) reopen() {
	d.b.Helper()
	d.end()
	d.db, d.end = d.open(d.fs)
}

// pass moves the clock by a day and waits for the head of the switch.
func (d *dailyDB) pass() {
	d.b.Helper()
	d.head++
	name := fmt.Sprintf("%016x.head", d.head)
	d.clock.Advance(25 * time.Hour)
	waitUntil(d.b, name, func() (bool, error) { return d.fs.Exists(name) })
}

// storeDays stores samples int64 samples a second apart, from sample first, on keys.
func storeDays(
	b *testing.B,
	db *cesium.DB,
	keys []cesium.ChannelKey,
	first, samples int,
) {
	b.Helper()
	storeBench(b, db, keys, benchStamps(
		samples,
		telem.TimeStamp(first+1)*telem.SecondTS,
		telem.SecondTS,
	), telem.MakeSeries(telem.Int64T, samples))
}
