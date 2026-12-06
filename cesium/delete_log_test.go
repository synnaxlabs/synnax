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
	"math/rand/v2"
	"os"
	"path"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// deleteKeys deletes keys from db, and returns once Run has taken each of them out of
// the state, so a later load of a read finds none of them.
func deleteKeys(db *cesium.DB, keys ...cesium.ChannelKey) {
	GinkgoHelper()
	Expect(db.Delete(keys)).To(Succeed())
	Eventually(db.Keys).ShouldNot(ContainElement(HaveField("Key", BeElementOf(keys))))
}

// errRootSyncRefused is the error of a sync of the root that syncRefuseFS refuses.
var errRootSyncRefused = errors.New("root sync refused")

// syncRefuseFS refuses the first sync of its root after the removal of target.
type syncRefuseFS struct {
	xfs.FS
	dir, target string
	removed     *atomic.Bool
}

func (f syncRefuseFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS, f.dir = sub, path.Join(f.dir, name)
	return f, nil
}

func (f syncRefuseFS) Remove(name string) error {
	err := f.FS.Remove(name)
	if err == nil && path.Join(f.dir, name) == f.target {
		f.removed.Store(true)
	}
	return err
}

func (f syncRefuseFS) SyncDir(name string) error {
	if path.Join(f.dir, name) == "" && f.removed.Swap(false) {
		return errRootSyncRefused
	}
	return f.FS.SyncDir(name)
}

var _ = Describe("Delete on the pointer log", func() {
	var (
		fs        xfs.FS
		db        *cesium.DB
		stopRun   func()
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		fs = xfs.NewMem()
		db = MustOpen(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			cesium.WithPointerLog(),
			cesium.WithRandom(rand.NewPCG(1, 2)),
			cesium.WithLogFileSize(telem.Size(log.MinFileSize)),
		))
		stopRun = StartRun(db.Run)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key: idx, IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
	})
	frame := func(seconds ...telem.TimeStamp) cesium.Frame {
		values := make([]int64, len(seconds))
		for i, s := range seconds {
			values[i] = int64(s)
		}
		return telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(seconds...),
			telem.NewSeries(values),
		})
	}
	write := func(ctx context.Context, seconds ...telem.TimeStamp) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    seconds[0] * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, frame(seconds...), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
	}
	Describe("Reads of the keys on one clock", func() {
		var (
			more cesium.ChannelKey
			all  []cesium.ChannelKey
			iter *cesium.Iterator
		)
		// writeOn writes the stamps from second from, ten of them, to idx, and the
		// seconds as values to each key of on after idx, its first.
		writeOn := func(ctx context.Context, from int, on ...cesium.ChannelKey) {
			GinkgoHelper()
			seconds := make([]telem.TimeStamp, 10)
			ints := make([]int64, 10)
			for i := range seconds {
				seconds[i], ints[i] = telem.TimeStamp(from+i), int64(from+i)
			}
			series := make([]telem.Series, len(on))
			series[0] = telem.NewSeriesSecondsTSV(seconds...)
			for i := range on[1:] {
				series[i+1] = telem.NewSeries(ints)
			}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: on,
				Clock:    idx,
				Start:    telem.TimeStamp(from) * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(on, series), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
		}
		writeAll := func(ctx context.Context, from int) {
			GinkgoHelper()
			writeOn(ctx, from, all...)
		}
		BeforeEach(func(ctx SpecContext) {
			more = GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key: more, Index: idx, DataType: telem.Int64T,
			})).To(Succeed())
			all = []cesium.ChannelKey{idx, data, more}
			writeAll(ctx, 10)
			iter = MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{data, more},
			}))
		})
		// step returns the values of each key in the next span. Each value is the
		// second of its stamp, so a key whose samples and stamps came from two states
		// returns values outside the span.
		step := func(span telem.TimeSpan) map[cesium.ChannelKey][]int64 {
			GinkgoHelper()
			Expect(iter.Next(span)).To(BeTrue())
			out := make(map[cesium.ChannelKey][]int64)
			for _, key := range []cesium.ChannelKey{data, more} {
				for _, se := range iter.Value().Get(key).Series {
					for i := range int(se.Len()) {
						out[key] = append(out[key], se.ValueAt[int64](i))
					}
				}
			}
			return out
		}
		both := func(values ...int64) map[cesium.ChannelKey][]int64 {
			return map[cesium.ChannelKey][]int64{data: values, more: values}
		}

		It("Should read the samples that a write adds between two steps at a seek of "+
			"the second", func(ctx SpecContext) {
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(step(3 * telem.Second)).To(Equal(both(10, 11, 12)))
			writeAll(ctx, 20)
			Expect(iter.SeekGE(20 * telem.SecondTS)).To(BeTrue())
			Expect(step(5 * telem.Second)).To(Equal(both(20, 21, 22, 23, 24)))
		})

		// seconds returns the seconds from first up to end.
		seconds := func(first, end int64) []int64 {
			out := make([]int64, 0, end-first)
			for s := first; s < end; s++ {
				out = append(out, s)
			}
			return out
		}

		It("Should keep reading a key that a Delete takes from its last load, while "+
			"another key on its clock reads new samples", func(ctx SpecContext) {
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(step(3 * telem.Second)).To(Equal(both(10, 11, 12)))
			deleteKeys(db, data)
			writeOn(ctx, 20, idx, more)
			Expect(iter.SeekGE(13 * telem.SecondTS)).To(BeTrue())
			Expect(step(17 * telem.Second)).To(Equal(map[cesium.ChannelKey][]int64{
				data: seconds(13, 20),
				more: seconds(13, 30),
			}))
			Expect(iter.Error()).To(Succeed())
		})

		It("Should keep reading every key of a clock that a Delete takes with them",
			func(ctx SpecContext) {
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(step(3 * telem.Second)).To(Equal(both(10, 11, 12)))
				deleteKeys(db, all...)
				Expect(iter.SeekGE(13 * telem.SecondTS)).To(BeTrue())
				Expect(step(7 * telem.Second)).To(Equal(both(seconds(13, 20)...)))
				Expect(iter.Error()).To(Succeed())
			})
	})

	It("Should finish a read that loaded the segments of a key before its Delete, "+
		"and remove the directory of the key after the read", func(ctx SpecContext) {
		write(ctx, 10, 11)
		write(ctx, 20, 21)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{data},
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		deleteKeys(db, data)
		dir := strconv.FormatUint(uint64(data), 10)
		Expect(fs.Exists(dir)).To(BeTrue())
		var got []int64
		for iter.Next(cesium.AutoSpan) {
			for _, s := range iter.Value().Get(data).Series {
				for i := range int(s.Len()) {
					got = append(got, s.ValueAt[int64](i))
				}
			}
		}
		Expect(iter.Error()).To(Succeed())
		Expect(got).To(Equal([]int64{10, 11, 20, 21}))
		Expect(iter.Close()).To(Succeed())
		Eventually(fs.Exists).
			WithArguments(dir).
			WithTimeout(10 * time.Second).
			Should(BeFalse())
		stopRun()
		Expect(db.Close()).To(Succeed())
		db = mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
		Expect(db.Keys()).ToNot(ContainElement(HaveField("Key", data)))
	})

	It("Should remove the directory of a deleted key once each open read loads past "+
		"its Delete", func(ctx SpecContext) {
		write(ctx, 10, 11)
		iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{idx},
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		deleteKeys(db, data)
		dir := strconv.FormatUint(uint64(data), 10)
		Expect(fs.Exists(dir)).To(BeTrue())
		Expect(iter.SeekFirst()).To(BeTrue())
		Eventually(fs.Exists).
			WithArguments(dir).
			WithTimeout(10 * time.Second).
			Should(BeFalse())
	})

	It("Should unlink the files of a deleted key once open reads of another key on "+
		"its clock seek past its Drop, when they seek during its publish", func(
		ctx SpecContext,
	) {
		gone := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key: gone, Index: idx, DataType: telem.Int64T,
		})).To(Succeed())
		all := []cesium.ChannelKey{idx, data, gone}
		// Each writer seals the segments that it takes over, so gone gets one segment
		// for each, and its Drop buries them all in one publish.
		for i := range 100 {
			start := telem.TimeStamp(10 + i)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: all,
				Clock:    idx,
				Start:    start * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(all, []telem.Series{
				telem.NewSeriesSecondsTSV(start),
				telem.NewSeriesV(int64(i)),
				telem.NewSeriesV(int64(i)),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
		}
		var (
			stop  atomic.Bool
			seeks sync.WaitGroup
		)
		for range 4 {
			iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{data},
			}))
			// Cleanups run last in, first out, so the seeks stop before iter closes.
			DeferCleanup(func() {
				stop.Store(true)
				seeks.Wait()
			})
			seeks.Go(func() {
				for !stop.Load() {
					iter.SeekFirst()
				}
			})
		}
		Expect(db.Delete([]cesium.ChannelKey{gone})).To(Succeed())
		Eventually(fs.Exists).
			WithArguments(strconv.FormatUint(uint64(gone), 10)).
			WithTimeout(10 * time.Second).
			Should(BeFalse())
	})

	Describe("A read that holds the files of a deleted key at Close", func() {
		var (
			iter *cesium.Iterator
			dir  string
		)
		BeforeEach(func(ctx SpecContext) {
			write(ctx, 10, 11)
			iter = MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{data},
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			deleteKeys(db, data)
			stopRun()
			Expect(db.Close()).To(Succeed())
			dir = strconv.FormatUint(uint64(data), 10)
			Expect(fs.Exists(dir)).To(BeTrue())
		})

		It("Should leave the files to the next Open, and remove no file when the read "+
			"closes after it", func(ctx SpecContext) {
			db = mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
			Expect(fs.Exists(dir)).To(BeFalse())
			Expect(db.Keys()).To(ConsistOf(HaveField("Key", idx)))
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key: data, Index: idx, DataType: telem.Int64T,
			})).To(Succeed())
			write(ctx, 20, 21)
			Expect(iter.Close()).To(Succeed())
			Consistently(fs.Exists).
				WithArguments(dir).
				WithTimeout(300 * time.Millisecond).
				Should(BeTrue())
			read := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			Expect(read.Get(data).Series).To(HaveLen(1))
			Expect(read.Get(data).Series[0]).To(MatchSeriesDataV[int64](20, 21))
		})

		It("Should keep at the next Open a directory of the key that holds a file "+
			"other than a segment", func(ctx SpecContext) {
			Expect(iter.Close()).To(Succeed())
			f := MustSucceed(fs.Open(dir+"/note", os.O_CREATE|os.O_WRONLY))
			Expect(f.Close()).To(Succeed())
			db = mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
			Expect(fs.Exists(dir + "/note")).To(BeTrue())
			Expect(db.Keys()).To(ContainElement(HaveField("Key", data)))
		})

		It("Should open with the key torn when the removal of its directory fails, "+
			"and remove it at the next Open", func(ctx SpecContext) {
			Expect(iter.Close()).To(Succeed())
			refuse := newRefuseFS(fs)
			refuse.prefix.Store(&dir)
			errs := make(chan error, 10)
			refused := DeferClose(openDBOnFS(
				ctx,
				refuse,
				cesium.WithPointerLog(),
				cesium.WithErrorHandler(func(err error) { errs <- err }),
			))
			Eventually(errs).Should(Receive(SatisfyAll(
				MatchError(errRemoveRefused),
				beMarked(cesium.ErrRemoveFailed),
			)))
			Expect(fs.Exists(dir)).To(BeTrue())
			Expect(refused.Keys()).To(ContainElement(HaveField("Key", data)))
			Expect(refused.Close()).To(Succeed())
			db = mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
			Expect(fs.Exists(dir)).To(BeFalse())
			Expect(db.Keys()).To(ConsistOf(HaveField("Key", idx)))
		})

		It("Should remove the directory at Open when the sync of its removal "+
			"fails, and send the failure to the error handler", func(ctx SpecContext) {
			Expect(iter.Close()).To(Succeed())
			errs := make(chan error, 10)
			opened := DeferClose(openDBOnFS(
				ctx,
				syncRefuseFS{FS: fs, target: dir, removed: &atomic.Bool{}},
				cesium.WithPointerLog(),
				cesium.WithErrorHandler(func(err error) { errs <- err }),
			))
			Eventually(errs).Should(Receive(SatisfyAll(
				MatchError(errRootSyncRefused),
				beMarked(cesium.ErrRemoveFailed),
			)))
			Expect(fs.Exists(dir)).To(BeFalse())
			Expect(opened.Keys()).To(ConsistOf(HaveField("Key", idx)))
		})
	})

	It("Should refuse a channel of a deleted key until a read that holds its segments "+
		"ends", func(ctx SpecContext) {
		write(ctx, 10, 11)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{data},
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		deleteKeys(db, data)
		again := cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T}
		Expect(db.CreateChannel(ctx, again)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("its delete has not finished")),
		))
		Expect(iter.Close()).To(Succeed())
		Eventually(db.CreateChannel).
			WithArguments(ctx, again).
			WithTimeout(10 * time.Second).
			Should(Succeed())
	})
})
