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
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkOpenWriter opens and closes a writer of an index and a data channel. With
// held=30000, each open takes over the open segment of the channel that holds that many
// strings.
func BenchmarkOpenWriter(b *testing.B) {
	for _, held := range []int{0, 30_000} {
		b.Run(fmt.Sprintf("held=%d", held), func(b *testing.B) {
			db := openBenchDB(b, true)
			cfg := benchConfig(benchKeys, telem.StringT)
			cfg.Start = telem.SecondTS + telem.TimeStamp(held)
			if held > 0 {
				stamps := benchStamps(held, telem.SecondTS, 1)
				texts := telem.NewSeries(slices.Repeat([]string{"x"}, held))
				storeBench(b, db, benchKeys, stamps, texts)
			}
			b.ReportAllocs()
			for b.Loop() {
				w, err := db.OpenWriter(b.Context(), cfg)
				if err != nil {
					b.Fatal(err)
				}
				closeWriters(b, w)
			}
		})
	}
}

// BenchmarkOpenWriterStamps opens a writer of 1,000 int64 channels that picks the clock
// of their last samples, writes one sample to each, and closes it, per iteration. One
// channel moved to that clock, and holds older samples on a clock of its own. With
// parts=true, a part holds the first record of each. With recorded=true, the Core
// records that clock as a channel. It reports the time of the opens as open-ns/op.
func BenchmarkOpenWriterStamps(b *testing.B) {
	for _, parts := range []bool{false, true} {
		for _, recorded := range []bool{false, true} {
			b.Run(fmt.Sprintf("parts=%t/recorded=%t", parts, recorded), func(
				b *testing.B,
			) {
				benchmarkOpenWriterStamps(b, parts, recorded)
			})
		}
	}
}

func benchmarkOpenWriterStamps(b *testing.B, parts, recorded bool) {
	b.Helper()
	d := openDailyDB(b, 64*telem.Kilobyte, cesium.WithClockKeys((&clockLease{}).take))
	defer d.end()
	indexed, own := benchRange(1, 1_000), benchRange(5_000, 2)
	storeDays(b, d.db, indexed, 0, 10)
	storeDays(b, d.db, own, 0, 10)
	if parts {
		d.pass()
		d.pass()
	}
	if recorded {
		d.db.SetRecordedClocks(own[:1])
	} else {
		d.db.SetRecordedClocks(nil)
	}
	keys := append([]cesium.ChannelKey{own[0]}, indexed[1:]...)
	cfg := cesium.WriterConfig{
		Groups: []cesium.Group{{Keys: keys}},
		Types:  benchTypes(keys, telem.Int64T),
		Start:  20 * telem.SecondTS,
	}
	var opens time.Duration
	write := func() {
		began := time.Now()
		w, err := d.db.OpenWriter(b.Context(), cfg)
		opens += time.Since(began)
		if err != nil {
			b.Fatal(err)
		}
		stop := serveSyncDue(b, w)
		stamps := telem.NewSeriesV(cfg.Start)
		series := slices.Repeat([]telem.Series{telem.NewSeriesV(int64(1))}, 1+len(keys))
		// own[0] holds stamps, as the clock of the group does.
		series[0], series[1] = stamps, stamps
		all := append(w.Clocks(), keys...)
		writeAndCommit(b, w, telem.MultiFrame(all, series))
		closeWriters(b, w)
		stop()
		cfg.Start += telem.MillisecondTS
	}
	// The first writer moves the keys to the picked clock.
	write()
	opens = 0
	b.ReportAllocs()
	for b.Loop() {
		write()
	}
	b.ReportMetric(float64(opens.Nanoseconds())/float64(b.N), "open-ns/op")
}

// BenchmarkDelete deletes one stored domain of 100 samples of an index and a data
// channel per iteration.
func BenchmarkDelete(b *testing.B) {
	const samples = 100
	db := openBenchDB(b, true)
	start := telem.SecondTS
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		stamps := benchStamps(samples, start, 1)
		storeBench(b, db, benchKeys, stamps, floats(samples))
		b.StartTimer()
		tr := start.Range(start + samples)
		if err := db.DeleteTimeRange(b.Context(), benchKeys, nil, tr); err != nil {
			b.Fatal(err)
		}
		start += samples
	}
}

// BenchmarkDeleteGap deletes a time range that holds no sample, between two of the 100
// stretches of a channel, on a database that just opened. With parts=true, parts hold
// the records of the stretches, and otherwise the state does.
func BenchmarkDeleteGap(b *testing.B) {
	for _, parted := range []bool{false, true} {
		b.Run(fmt.Sprintf("parts=%t", parted), func(b *testing.B) {
			const stretches, samples = 100, 100
			var size telem.Size
			if parted {
				size = telem.Byte
			}
			d := openDailyDB(b, size)
			for i := range stretches {
				storeDays(b, d.db, benchKeys, i*samples, samples)
			}
			d.pass()
			d.pass()
			if parted {
				name := "0000000000000001.part"
				waitUntil(b, name, func() (bool, error) { return d.fs.Exists(name) })
			}
			d.reopen()
			defer func() { d.end() }()
			gap := (secondAt(stretches/2*samples-1) + 1).
				Range(secondAt(stretches / 2 * samples))
			b.ReportAllocs()
			for b.Loop() {
				if err := d.db.DeleteTimeRange(
					b.Context(), benchKeys[1:], nil, gap,
				); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkDeleteEnd deletes the end of one pointer of samples samples on disk: a left
// cut, which places itself by the stamps of the clock, and the durable Tombstone. Each
// delete starts one sample before the last, so each cuts a pointer of about as many
// samples. The cut of a string channel also finds the offset of its sample in strings
// of 20 bytes.
func BenchmarkDeleteEnd(b *testing.B) {
	const chunk = 1 << 16
	for _, c := range []struct {
		dt      telem.DataType
		samples int
	}{{telem.Float32T, 1 << 23}, {telem.StringT, 1 << 21}} {
		b.Run("type="+string(c.dt), func(b *testing.B) {
			db := openBenchDB(b, false)
			data := floats(chunk)
			if c.dt == telem.StringT {
				texts := []string{strings.Repeat("0", 20)}
				data = telem.NewSeries(slices.Repeat(texts, chunk))
			}
			w := openBenchWriter(b, db, benchConfig(benchKeys, c.dt))
			for first := 0; first < c.samples; first += chunk {
				fr := benchFrame(
					benchKeys,
					benchStamps(chunk, secondAt(first), telem.SecondTS),
					data,
				)
				if _, _, err := w.Write(b.Context(), fr, nil); err != nil {
					b.Fatal(err)
				}
			}
			if _, _, err := w.Commit(b.Context(), nil); err != nil {
				b.Fatal(err)
			}
			closeWriters(b, w)
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				tr := secondAt(
					c.samples - 2 - i%(c.samples/2),
				).Range(telem.TimeStampMax)
				i++
				if err := db.DeleteTimeRange(
					b.Context(), benchKeys[1:], nil, tr,
				); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkOpen opens and closes a database on disk whose head names its first log,
// which holds frames of one commit each up to 1 MiB before the switch to the next log
// at three quarters of the file. So the recovery of the longest log that an open
// replays is what it measures. It reports the number of commits in the log.
func BenchmarkOpen(b *testing.B) {
	mem, root := xfs.NewMem(), benchRoot(b, false)
	commits := fillFirstLog(b, mem, log.FileSize/4*3-1<<20)
	if err := xfs.CopyDir(mem, root, ""); err != nil {
		b.Fatal(err)
	}
	id, _, err := cesium.RootIdentity(root)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		db, err := cesium.Open(
			b.Context(), "", cesium.WithFS(root), cesium.WithIdentity(id),
		)
		if err != nil {
			b.Fatal(err)
		}
		if err = db.Close(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(commits), "commits")
}

// fillFirstLog commits and syncs one stamp at a time to a database in fs until its
// first log holds data in the block at offset at, and returns the number of commits. It
// fails b when the database switched to its second log.
func fillFirstLog(b *testing.B, fs xfs.FS, at int64) int {
	b.Helper()
	db, end := openBench(b, fs)
	w := openBenchWriter(b, db, benchConfig(benchKeys[:1], telem.Float32T))
	file, err := fs.Open(log.Name(1), os.O_RDONLY)
	if err != nil {
		b.Fatal(err)
	}
	block := make([]byte, log.BlockSize)
	reached := func() bool {
		if _, err := file.ReadAt(block, at); err != nil {
			b.Fatal(err)
		}
		return slices.ContainsFunc(block, func(c byte) bool { return c != 0 })
	}
	commits := 0
	for ; !reached(); commits++ {
		stamps := benchStamps(1, telem.SecondTS+telem.TimeStamp(commits), 0)
		writeAndCommit(b, w, benchFrame(benchKeys[:1], stamps, telem.Series{}))
		if err := w.Sync(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
	if err := file.Close(); err != nil {
		b.Fatal(err)
	}
	closeWriters(b, w)
	end()
	if switched, err := fs.Exists(checkpoint.Name(2)); err != nil {
		b.Fatal(err)
	} else if switched {
		b.Fatal("the database switched to its second log")
	}
	return commits
}

// BenchmarkConvert times the first open of a root of the old layout on disk, which
// converts it: groups of an index and 9 data channels, each with one domain of 1,000
// samples in each of its data files.
func BenchmarkConvert(b *testing.B) {
	for _, keys := range []int{100, 1_000} {
		for _, files := range []int{1, 16} {
			b.Run(fmt.Sprintf("keys=%d/files=%d", keys, files), func(b *testing.B) {
				old := oldKeys(keys, files)
				dir := b.TempDir()
				for i := 0; b.Loop(); i++ {
					b.StopTimer()
					name := fmt.Sprintf("%s/%d", dir, i)
					root := writeOld(b, name, old)
					b.StartTimer()
					db, err := cesium.Open(b.Context(), "", cesium.WithFS(root))
					if err != nil {
						b.Fatal(err)
					}
					b.StopTimer()
					closeConverted(b, db, root)
					if err = os.RemoveAll(name); err != nil {
						b.Fatal(err)
					}
					b.StartTimer()
				}
			})
		}
	}
}

// oldKeys returns count channels of the old layout, in groups of an index and 9 data
// channels, each with one domain of 1,000 samples in each of files data files.
func oldKeys(count, files int) []oldlayout.Key {
	const samples = 1_000
	chs := createIndexedChannels(count/10, 9)
	old := make([]oldlayout.Key, len(chs))
	for i, ch := range chs {
		k := oldlayout.Key{
			Channel: oldChannel(ch),
			Counter: uint32(files),
			Files:   make(map[uint16][]byte, files),
		}
		for f := range files {
			stamps := benchStamps(samples, secondAt(f*samples), telem.SecondTS)
			data := floats(samples)
			if ch.IsIndex {
				data = telem.NewSeries(stamps)
			}
			k.Files[uint16(f+1)] = data.Data
			k.Pointers = append(k.Pointers, oldlayout.Pointer{
				TimeRange: stamps[0].Range(stamps[samples-1] + 1),
				File:      uint16(f + 1),
				Size:      uint32(len(data.Data)),
			})
		}
		old[i] = k
	}
	return old
}

// writeOld writes keys in the old layout to a new root at the path name on disk, and
// syncs them.
func writeOld(b *testing.B, name string, keys []oldlayout.Key) xfs.FS {
	b.Helper()
	root, err := xfs.Default.Sub(name)
	if err != nil {
		b.Fatal(err)
	}
	if err = oldlayout.Write(root, keys...); err != nil {
		b.Fatal(err)
	}
	syncFiles(b, root)
	return root
}

// closeConverted closes db, and fails b when its open did not convert root.
func closeConverted(b *testing.B, db *cesium.DB, root xfs.FS) {
	b.Helper()
	if err := db.Close(b.Context()); err != nil {
		b.Fatal(err)
	}
	if id, _, err := cesium.RootIdentity(root); err != nil || id == 0 {
		b.Fatalf("the open converted nothing: %v", err)
	}
}

// syncFiles syncs each file in the directories of root, so that a benchmark does not
// time the writes of its setup.
func syncFiles(b *testing.B, root xfs.FS) {
	b.Helper()
	dirs, err := root.List("")
	if err != nil {
		b.Fatal(err)
	}
	for _, dir := range dirs {
		files, err := root.List(dir.Name())
		if err != nil {
			b.Fatal(err)
		}
		for _, info := range files {
			f, err := root.Open(dir.Name()+"/"+info.Name(), os.O_RDWR)
			if err != nil {
				b.Fatal(err)
			}
			if err = errors.Join(f.Sync(), f.Close()); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// BenchmarkOpenBacklog opens a database on disk again that holds 1,000 sealed clocks of
// 16,400 stamps 1 ms apart, past 2 blocks each, which wait for their encoding. It
// reports the time of that open, the time from its start until every clock is encoded
// at the default rate, the time per clock of the same backlog at no rate limit, the
// time of an open of the cleared database, and the bytes of the head before and after
// the encodings. The default log holds the whole backlog, so no head does. The smallest
// log switches often, so the heads hold the backlog.
func BenchmarkOpenBacklog(b *testing.B) {
	b.Run("log=default", func(b *testing.B) { benchmarkOpenBacklog(b) })
	b.Run("log=smallest", func(b *testing.B) {
		benchmarkOpenBacklog(
			b,
			cesium.WithLogDeleteReserve(log.MinDeleteReserve),
			cesium.WithLogFileSize(telem.Size(log.MinFileSizeAt(log.MinDeleteReserve))),
		)
	})
}

func benchmarkOpenBacklog(b *testing.B, opts ...cesium.Option) {
	b.Helper()
	const clocks = 1_000
	keys := benchRange(1, clocks)
	at := func(rate telem.Size) []cesium.Option {
		return append(slices.Clone(opts), atRate(rate))
	}
	// encode writes the clocks to a new root and encodes them at rate after a restart.
	encode := func(rate telem.Size) (root xfs.FS, opened, cleared time.Duration) {
		root = benchRoot(b, false)
		db, end := openBench(b, root, at(heldRate)...)
		for i := range keys {
			stamps := benchStamps(16_400, telem.SecondTS, telem.MillisecondTS)
			storeBench(b, db, keys[i:i+1], stamps, telem.Series{})
			sealAfter(b, db, keys[i:i+1], stamps[len(stamps)-1])
		}
		end()
		b.ReportMetric(float64(newestHead(b, root)), "head-bytes")
		began := time.Now()
		db, opened = openIdle(b, root, at(rate)...)
		end = runBench(b, db)
		awaitEncoded(b, root, keys...)
		cleared = time.Since(began)
		end()
		return root, opened, cleared
	}
	for b.Loop() {
		_, _, unlimited := encode(fastRate)
		root, opened, cleared := encode(0)
		b.ReportMetric(float64(newestHead(b, root)), "head-clear-bytes")
		db, openedClear := openIdle(b, root, at(0)...)
		b.ReportMetric(float64(openedClear), "open-clear-ns")
		runBench(b, db)()
		b.ReportMetric(float64(opened), "open-ns")
		b.ReportMetric(float64(cleared), "backlog-ns")
		b.ReportMetric(float64(unlimited)/clocks, "clock-ns")
	}
}

// newestHead returns the bytes of the newest head file in root.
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
