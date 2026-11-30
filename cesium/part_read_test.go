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
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// switchLog appends Intends of 1,000 keys each to db on fs until the log switches to
// generation, which asks for the file of the log after it. It first waits for the file
// of generation, since the live log goes on past three quarters until that file is
// ready. The checkpointer writes the head of the switch after it returns.
func switchLog(db *cesium.DB, fs xfs.FS, generation uint64) error {
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(time.Millisecond) {
		info, err := fs.Stat(log.Name(generation))
		if err == nil && info.Size() == log.FileSize {
			break
		}
		if time.Now().After(deadline) {
			return errors.Newf("the file of log %d is not ready: %v", generation, err)
		}
	}
	keys := make([]cesium.ChannelKey, 1_000)
	for i := range keys {
		keys[i] = cesium.ChannelKey(1_000_000 + i)
	}
	for range log.FileSize / 16_000 {
		if switched, err := fs.Exists(
			log.Name(generation + 1),
		); err != nil ||
			switched {
			return err
		}
		if err := db.Intend(keys); err != nil {
			return err
		}
	}
	return errors.Newf("the log did not switch to %d", generation)
}

// waitHead waits for the head of generation to read whole from fs.
func waitHead(fs xfs.FS, generation uint64) {
	GinkgoHelper()
	Eventually(func() error {
		_, _, err := checkpoint.Read(fs, generation)
		return err
	}).WithTimeout(30 * time.Second).Should(Succeed())
}

// gateFS makes the first open of a part file after arm wait until the spec closes
// release.
type gateFS struct {
	xfs.FS
	mu               sync.Mutex
	armed            bool
	waiting, release chan struct{}
}

func (f *gateFS) Sub(name string) (xfs.FS, error) {
	if name != "" {
		return f.FS.Sub(name)
	}
	return f, nil
}

func (f *gateFS) Open(name string, flag int) (xfs.File, error) {
	f.mu.Lock()
	held := f.armed && strings.HasSuffix(name, ".part")
	waiting, release := f.waiting, f.release
	f.armed = f.armed && !held
	f.mu.Unlock()
	if held {
		waiting <- struct{}{}
		<-release
	}
	return f.FS.Open(name, flag)
}

func (f *gateFS) arm() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.armed, f.waiting, f.release = true, make(chan struct{}, 1), make(chan struct{})
}

var errPartOpen = errors.New("open of a part file refused")

// partOpenFS refuses each open of a part file with errPartOpen while refusing is true.
type partOpenFS struct {
	xfs.FS
	refusing atomic.Bool
}

func (f *partOpenFS) Sub(name string) (xfs.FS, error) {
	if name != "" {
		return f.FS.Sub(name)
	}
	return f, nil
}

func (f *partOpenFS) Open(name string, flag int) (xfs.File, error) {
	if f.refusing.Load() && strings.HasSuffix(name, ".part") {
		return nil, errPartOpen
	}
	return f.FS.Open(name, flag)
}

// partedDB opens a database of the pointer log layout on fs whose switch writes every
// sealed segment to a part.
func partedDB(ctx context.Context, fs xfs.FS) *cesium.DB {
	GinkgoHelper()
	return MustSucceed(cesium.Open(
		ctx,
		"",
		cesium.WithFS(fs),
		cesium.WithPointerLog(),
		cesium.WithPartSize(1),
	))
}

// writeParted writes writers stretches of samples of data, timed by idx, to db, then
// switches log 1, so the samples move to parts. It returns the values of data.
func writeParted(
	ctx context.Context,
	db *cesium.DB,
	fs xfs.FS,
	idx, data cesium.ChannelKey,
	writers, samples int,
) []int64 {
	GinkgoHelper()
	values := make([]int64, 0, writers*samples)
	for w := range writers {
		stamps := make([]telem.TimeStamp, samples)
		vals := make([]int64, samples)
		for i := range samples {
			stamps[i] = telem.TimeStamp(w*samples+i+1) * telem.SecondTS
			vals[i] = int64(w*samples + i)
		}
		values = append(values, vals...)
		writer := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{idx, data},
			Clock:    idx,
			Start:    stamps[0],
		}))
		MustSucceed2(writer.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(vals)},
		), nil))
		MustSucceed2(writer.Commit(ctx, nil))
		Expect(writer.Close()).To(Succeed())
	}
	// The writers append to one open segment, which switch 2 seals and switch 3 moves
	// into a part.
	for generation := uint64(2); generation <= 3; generation++ {
		Expect(switchLog(db, fs, generation)).To(Succeed())
		waitHead(fs, generation)
	}
	Expect(partFile(fs)).ToNot(BeEmpty())
	return values
}

// partFile returns the name of a part file in the root of fs, or "".
func partFile(fs xfs.FS) string {
	GinkgoHelper()
	for _, info := range MustSucceed(fs.List("")) {
		if strings.HasSuffix(info.Name(), ".part") {
			return info.Name()
		}
	}
	return ""
}

// flipByte changes one byte at off of the file name in fs.
func flipByte(fs xfs.FS, name string, off int64) {
	GinkgoHelper()
	f := MustSucceed(fs.Open(name, os.O_RDWR))
	b := make([]byte, 1)
	MustSucceed(f.ReadAt(b, off))
	b[0] ^= 0xFF
	MustSucceed(f.WriteAt(b, off))
	Expect(f.Close()).To(Succeed())
}

var _ = Describe("Reads through parts", func() {
	It("Should read the samples of segments that a part holds through the part "+
		"cache", func(ctx SpecContext) {
		fs := xfs.NewMem()
		db := partedDB(ctx, fs)
		stop := StartRun(db.Run)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key:      idx,
				Name:     "time",
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Name: "data", Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		values := writeParted(ctx, db, fs, idx, data, 3, 10)
		stop()
		Expect(db.Close()).To(Succeed())

		db = partedDB(ctx, fs)
		DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
		DeferCleanup(StartRun(db.Run))
		// A writer's open waits for the state owner, which applies the tags of the
		// parts that the open loaded first.
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{idx, data},
			Clock:    idx,
			Start:    telem.TimeStamp(1_000_000) * telem.SecondTS,
		}))
		Expect(w.Close()).To(Succeed())

		part := partFile(fs)
		flipByte(fs, part, checkpoint.BodyStart+40)
		Expect(db.Read(ctx, telem.TimeRangeMax, data)).Error().
			To(MatchError(place.ErrCorrupt))
		flipByte(fs, part, checkpoint.BodyStart+40)
		frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
		got := make([]int64, 0, len(values))
		for _, s := range frame.Get(data).Series {
			got = append(got, s.Unmarshal[int64]()...)
		}
		Expect(got).To(Equal(values))
	})

	Describe("A commit before data that only parts hold", func() {
		var (
			fs        xfs.FS
			db        *cesium.DB
			idx, data cesium.ChannelKey
		)
		BeforeEach(func(ctx SpecContext) {
			fs = xfs.NewMem()
			db = partedDB(ctx, fs)
			stop := StartRun(db.Run)
			idx, data = GenerateChannelKey(), GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{
					Key:      idx,
					Name:     "time",
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesium.Channel{
					Key:      data,
					Name:     "data",
					Index:    idx,
					DataType: telem.Int64T,
				},
			)).To(Succeed())
			writeParted(ctx, db, fs, idx, data, 3, 10)
			stop()
			Expect(db.Close()).To(Succeed())
			// The open seals the last segments, and switch 3 writes them to a part too.
			db = partedDB(ctx, fs)
			stop = StartRun(db.Run)
			Expect(switchLog(db, fs, 3)).To(Succeed())
			waitHead(fs, 3)
			stop()
			Expect(db.Close()).To(Succeed())
			db = partedDB(ctx, fs)
			DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
			DeferCleanup(StartRun(db.Run))
		})
		start := 100 * telem.MillisecondTS
		// backfill commits one sample at start, before every stored sample.
		backfill := func(ctx context.Context) error {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{idx, data},
				Clock:    idx,
				Start:    start,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{idx, data},
				[]telem.Series{
					telem.NewSeries([]telem.TimeStamp{start}),
					telem.NewSeries([]int64{-1}),
				},
			), nil))
			_, _, err := w.Commit(ctx, nil)
			return errors.Join(err, w.Close())
		}

		It("Should report the commit to history", func(ctx SpecContext) {
			var changes []cesium.HistoryChange
			DeferCleanup(db.OnHistoryChange(
				func(_ context.Context, c cesium.HistoryChange) {
					changes = append(changes, c)
				},
			))
			Expect(backfill(ctx)).To(Succeed())
			tr := start.Range(start + 1)
			Expect(changes).To(ConsistOf(
				cesium.HistoryChange{Key: idx, TimeRange: tr},
				cesium.HistoryChange{Key: data, TimeRange: tr},
			))
		})

		It("Should fail the commit when a part that holds the data fails its check",
			func(ctx SpecContext) {
				for _, info := range MustSucceed(fs.List("")) {
					if strings.HasSuffix(info.Name(), ".part") {
						flipByte(fs, info.Name(), checkpoint.BodyStart+40)
					}
				}
				Expect(backfill(ctx)).To(MatchError(place.ErrCorrupt))
			})
	})

	It("Should read what a delete over parted segments leaves, before and after the "+
		"switch that folds its kills, and after a reopen", func(ctx SpecContext) {
		fs := xfs.NewMem()
		db := partedDB(ctx, fs)
		stop := StartRun(db.Run)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key:      idx,
				Name:     "time",
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Name: "data", Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		values := writeParted(ctx, db, fs, idx, data, 3, 10)
		stop()
		Expect(db.Close()).To(Succeed())
		db = partedDB(ctx, fs)
		stop = StartRun(db.Run)
		// Samples 4 to 23 sit at seconds 5 to 24, in the parted records of all
		// three writers.
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{data}, telem.TimeRange{
			Start: 5 * telem.SecondTS,
			End:   25 * telem.SecondTS,
		})).To(Succeed())
		want := append(slices.Clone(values[:4]), values[24:]...)
		read := func() []int64 {
			GinkgoHelper()
			frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			got := make([]int64, 0, len(want))
			for _, s := range frame.Get(data).Series {
				got = append(got, s.Unmarshal[int64]()...)
			}
			return got
		}
		Expect(read()).To(Equal(want))
		Expect(switchLog(db, fs, 4)).To(Succeed())
		waitHead(fs, 4)
		Eventually(read).Should(Equal(want))
		stop()
		Expect(db.Close()).To(Succeed())
		db = partedDB(ctx, fs)
		DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
		DeferCleanup(StartRun(db.Run))
		Expect(read()).To(Equal(want))
	})

	It("Should keep a part that two switches leave out for a read that loaded before "+
		"them, and remove it once that read ends", func(ctx SpecContext) {
		gate := &gateFS{FS: xfs.NewMem()}
		db := partedDB(ctx, gate)
		stop := StartRun(db.Run)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key:      idx,
				Name:     "time",
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Name: "data", Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		writeParted(ctx, db, gate, idx, data, 2, 15)
		part := partFile(gate)
		stop()
		Expect(db.Close()).To(Succeed())

		db = partedDB(ctx, gate)
		DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
		DeferCleanup(StartRun(db.Run))
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{idx},
		}))
		gate.arm()
		sought := make(chan bool, 1)
		go func() { sought <- iter.SeekFirst() }()
		Eventually(gate.waiting).WithTimeout(10 * time.Second).Should(Receive())
		// The kills of the data records leave the part half dead, so switch 4 writes it
		// again, and switch 5 leaves the last head that names it.
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{data}, telem.TimeRangeMax)).
			To(Succeed())
		for generation := uint64(4); generation <= 5; generation++ {
			Expect(switchLog(db, gate, generation)).To(Succeed())
			waitHead(gate, generation)
		}
		Expect(gate.Exists(part)).To(BeTrue())
		close(gate.release)
		Expect(<-sought).To(BeTrue())
		// A read that loads after the switches does not use the part.
		later := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{idx},
		}))
		Expect(later.SeekFirst()).To(BeTrue())
		Expect(samplesOf(iter, idx)).To(Equal(30))
		Expect(iter.Close()).To(Succeed())
		Eventually(func() (bool, error) { return gate.Exists(part) }).Should(BeFalse())
		Expect(samplesOf(later, idx)).To(Equal(30))
		Expect(later.Close()).To(Succeed())
	})

	It("Should keep the parts of a key that a Drop froze in a read, across the "+
		"switches that leave them out", func(ctx SpecContext) {
		fs := xfs.NewMem()
		db := partedDB(ctx, fs)
		stop := StartRun(db.Run)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key:      idx,
				Name:     "time",
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Name: "data", Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		writeParted(ctx, db, fs, idx, data, 2, 15)
		part := partFile(fs)
		stop()
		Expect(db.Close()).To(Succeed())

		db = partedDB(ctx, fs)
		DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
		DeferCleanup(StartRun(db.Run))
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: keys,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(db.Drop(ctx, []cesium.ChannelKey{data})).To(Succeed())
		// The seek after the Drop freezes data, so the read keeps its files.
		Expect(iter.SeekFirst()).To(BeTrue())
		for generation := uint64(4); generation <= 5; generation++ {
			Expect(switchLog(db, fs, generation)).To(Succeed())
			waitHead(fs, generation)
		}
		// The seek after the switches moves the clock past them, so only the hold of
		// the frozen key keeps the part.
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(fs.Exists(part)).To(BeTrue())
		Expect(samplesOf(iter, data)).To(Equal(30))
		Expect(iter.Close()).To(Succeed())
		Eventually(func() (bool, error) { return fs.Exists(part) }).Should(BeFalse())
	})
})

var _ = Describe("Drop of parted records", func() {
	// parted writes three writers' samples of a data channel into one segment, moves
	// it to a part, and reopens the database, which then holds none of them in memory.
	parted := func(
		ctx SpecContext,
		fs xfs.FS,
	) (*cesium.DB, cesium.ChannelKey, cesium.ChannelKey) {
		GinkgoHelper()
		db := partedDB(ctx, fs)
		stop := StartRun(db.Run)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key:      idx,
				Name:     "time",
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Name: "data", Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		writeParted(ctx, db, fs, idx, data, 3, 10)
		Expect(switchLog(db, fs, 3)).To(Succeed())
		waitHead(fs, 3)
		stop()
		Expect(db.Close()).To(Succeed())
		db = partedDB(ctx, fs)
		DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
		return db, idx, data
	}
	segments := func(fs xfs.FS, key cesium.ChannelKey) int {
		GinkgoHelper()
		n := 0
		for _, info := range MustSucceed(fs.List(strconv.FormatUint(uint64(key), 10))) {
			if strings.HasSuffix(info.Name(), ".seg") {
				n++
			}
		}
		return n
	}

	// passOrphans waits for the orphan pass of db, since the first write of a writer
	// waits for it. It writes one sample of idx, after the samples of parted, and
	// closes the writer at cleanup, since that close unlinks dead segments.
	passOrphans := func(ctx SpecContext, db *cesium.DB, idx cesium.ChannelKey) {
		GinkgoHelper()
		start := telem.TimeStamp(1_000_000) * telem.SecondTS
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{idx},
			Clock:    idx,
			Start:    start,
		}))
		DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
		MustSucceed2(w.Write(ctx, telem.UnaryFrame(idx, telem.NewSeriesV(start)), nil))
	}

	It("Should keep at open the files of the segments that only parts hold", func(
		ctx SpecContext,
	) {
		fs := xfs.NewMem()
		db, idx, data := parted(ctx, fs)
		Expect(segments(fs, data)).To(Equal(1))
		DeferCleanup(StartRun(db.Run))
		passOrphans(ctx, db, idx)
		Expect(segments(fs, data)).To(Equal(1))
	})

	It(
		"Should keep in a sweep a key that only parts hold, with its size, and count "+
			"it in the highest key",
		func(ctx SpecContext) {
			fs := xfs.NewMem()
			db, idx, data := parted(ctx, fs)
			DeferCleanup(StartRun(db.Run))
			kept, highest := MustSucceed2(db.Sweep(ctx, nil))
			Expect(kept).To(ContainElement(cesium.KeptChannel{
				Key:   data,
				Index: idx,
				Size:  30 * 8,
			}))
			Expect(highest).To(BeNumerically(">=", data))
		},
	)

	Describe("A Drop during a load that pins parts", func() {
		// dropDuringLoad drops data while a load of data holds the parts of its range,
		// and returns the keys of parted and the iterator of that load.
		dropDuringLoad := func(
			ctx SpecContext,
			gate *gateFS,
		) (idx, data cesium.ChannelKey, iter io.Closer) {
			GinkgoHelper()
			db, idx, data := parted(ctx, gate)
			DeferCleanup(StartRun(db.Run))
			it := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{data},
			}))
			gate.arm()
			sought := make(chan bool, 1)
			go func() { sought <- it.SeekFirst() }()
			Eventually(gate.waiting).WithTimeout(10 * time.Second).Should(Receive())
			Expect(
				db.Drop(context.Background(), []cesium.ChannelKey{data}),
			).To(Succeed())
			Expect(segments(gate, data)).To(Equal(1))
			close(gate.release)
			Eventually(sought).WithTimeout(10 * time.Second).Should(Receive())
			return idx, data, it
		}

		It("Should remove every segment file of the key once the load ends", func(
			ctx SpecContext,
		) {
			gate := &gateFS{FS: xfs.NewMem()}
			_, data, iter := dropDuringLoad(ctx, gate)
			Expect(iter.Close()).To(Succeed())
			Eventually(func() int { return segments(gate, data) }).Should(BeZero())
		})

		It("Should remove every segment file of the key at the open after a crash "+
			"during the load", func(ctx SpecContext) {
			gate := &gateFS{FS: xfs.NewMem()}
			idx, data, iter := dropDuringLoad(ctx, gate)
			crashed := xfs.NewMem()
			Expect(xfs.CopyDir(gate.FS, crashed, "")).To(Succeed())
			Expect(iter.Close()).To(Succeed())
			db := partedDB(ctx, crashed)
			DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
			DeferCleanup(StartRun(db.Run))
			passOrphans(ctx, db, idx)
			Expect(segments(crashed, data)).To(BeZero())
		})
	})

	It("Should remove the files of a dropped key after a read that loaded twice at "+
		"one publish count and failed to read a part", func(ctx SpecContext) {
		fs := &partOpenFS{FS: xfs.NewMem()}
		db, _, data := parted(ctx, fs)
		DeferCleanup(StartRun(db.Run))
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{data},
		}))
		fs.refusing.Store(true)
		Expect(iter.SeekFirst()).To(BeFalse())
		// With no publish since the first seek, the second loads at the same count.
		Expect(iter.SeekFirst()).To(BeFalse())
		fs.refusing.Store(false)
		Expect(iter.Close()).To(MatchError(errPartOpen))
		Expect(db.Drop(ctx, []cesium.ChannelKey{data})).To(Succeed())
		dir := strconv.FormatUint(uint64(data), 10)
		Eventually(func() (bool, error) { return fs.Exists(dir) }).Should(BeFalse())
	})
})

var _ = Describe("Claims over parts", func() {
	It("Should refuse a delete of an index over the parted data of a key that it times",
		func(ctx SpecContext) {
			fs := xfs.NewMem()
			db := partedDB(ctx, fs)
			stop := StartRun(db.Run)
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{
					Key:      idx,
					Name:     "time",
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesium.Channel{
					Key:      data,
					Name:     "data",
					Index:    idx,
					DataType: telem.Int64T,
				},
			)).To(Succeed())
			writeParted(ctx, db, fs, idx, data, 3, 10)
			stop()
			Expect(db.Close()).To(Succeed())
			db = partedDB(ctx, fs)
			DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
			DeferCleanup(StartRun(db.Run))
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, telem.TimeRange{
				Start: 5 * telem.SecondTS,
				End:   6 * telem.SecondTS,
			})).To(MatchError(ContainSubstring(fmt.Sprintf(
				"which key %d uses from 1000000000 to 10000000000", data,
			))))
		})

	It("Should write in a gap between parted segments, and replay the commit to the "+
		"same state", func(ctx SpecContext) {
		fs := xfs.NewMem()
		db := partedDB(ctx, fs)
		stop := StartRun(db.Run)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key:      idx,
				Name:     "time",
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Name: "data", Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		writeParted(ctx, db, fs, idx, data, 3, 10)
		stop()
		Expect(db.Close()).To(Succeed())
		db = partedDB(ctx, fs)
		stop = StartRun(db.Run)
		// Seconds 10 and 11 end and start two parted segments, so the commit reaches
		// the bounds of their part and its check preloads their records.
		gap := []telem.TimeStamp{10*telem.SecondTS + 250, 10*telem.SecondTS + 500}
		Expect(write(ctx, db, gap[0], telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{telem.NewSeries(gap), telem.NewSeries([]int64{-1, -2})},
		))).To(Succeed())
		read := func() []int64 {
			GinkgoHelper()
			frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			got := make([]int64, 0, 32)
			for _, s := range frame.Get(data).Series {
				got = append(got, s.Unmarshal[int64]()...)
			}
			return got
		}
		live := read()
		Expect(live).To(HaveLen(32))
		stop()
		Expect(db.Close()).To(Succeed())
		db = partedDB(ctx, fs)
		DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
		DeferCleanup(StartRun(db.Run))
		Expect(read()).To(Equal(live))
	})

	It("Should refuse a writer that starts in parted data, and a commit that reaches "+
		"it", func(ctx SpecContext) {
		fs := xfs.NewMem()
		db := partedDB(ctx, fs)
		stop := StartRun(db.Run)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key:      idx,
				Name:     "time",
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Name: "data", Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		// The samples sit at seconds 1 to 30 in three segments.
		writeParted(ctx, db, fs, idx, data, 3, 10)
		stop()
		Expect(db.Close()).To(Succeed())
		db = partedDB(ctx, fs)
		DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
		DeferCleanup(StartRun(db.Run))
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{idx, data},
			Clock:    idx,
			Start:    15 * telem.SecondTS,
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("inside its stored data from 11000000000")),
		))
		Expect(write(ctx, db, telem.SecondTS/2, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{
				telem.NewSeries(
					[]telem.TimeStamp{telem.SecondTS / 2, 2 * telem.SecondTS},
				),
				telem.NewSeries([]int64{1, 2}),
			},
		))).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("overlaps its stored data from 1000000000")),
		))
	})
})

// samplesOf reads iter to its end, and returns the samples of key that it read.
func samplesOf(
	iter interface {
		Next(span telem.TimeSpan) bool
		Value() cesium.Frame
		Error() error
	},
	key cesium.ChannelKey,
) int {
	GinkgoHelper()
	n := 0
	for iter.Next(cesium.AutoSpan) {
		for _, s := range iter.Value().Get(key).Series {
			n += int(s.Len())
		}
	}
	Expect(iter.Error()).ToNot(HaveOccurred())
	return n
}
