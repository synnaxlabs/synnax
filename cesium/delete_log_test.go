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
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path"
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
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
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

// setIndex makes index the index channel of key in fs, the files of a closed database
// on the pointer log that never switched its log.
func setIndex(fs xfs.FS, key, index cesium.ChannelKey) {
	GinkgoHelper()
	head, _ := MustSucceed2(checkpoint.Read(fs, 1))
	dir := MustSucceed(fs.Sub(strconv.Itoa(int(key))))
	var ch cesium.Channel
	Expect(json.Unmarshal(MustSucceed(xfs.ReadFile(dir, "channel"))[8:], &ch)).
		To(Succeed())
	ch.Index = index
	body := MustSucceed(json.Marshal(ch))
	length := binary.LittleEndian.AppendUint32(nil, uint32(len(body)))
	sum := place.Update(place.Channel(head.DB, key).Start(), length)
	b := binary.LittleEndian.AppendUint32(length, place.Update(sum, body))
	f := MustSucceed(dir.Open("channel", os.O_RDWR|os.O_TRUNC))
	MustSucceed(f.WriteAt(append(b, body...), 0))
	Expect(f.Close()).To(Succeed())
}

// holdFS holds the write of a log frame that holds marker, until unhold.
type holdFS struct {
	xfs.FS
	mu      sync.Mutex
	marker  []byte
	waiting chan struct{}
	release chan struct{}
}

func (f *holdFS) Sub(name string) (xfs.FS, error) {
	if name != "" {
		return f.FS.Sub(name)
	}
	return f, nil
}

func (f *holdFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".log") {
		return file, err
	}
	return &holdFile{File: file, fs: f}, nil
}

// hold makes the next log write that holds marker wait for unhold.
func (f *holdFS) hold(marker []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.marker = marker
	f.waiting, f.release = make(chan struct{}, 1), make(chan struct{})
}

// unhold lets a held write go on. It does nothing when no hold is set.
func (f *holdFS) unhold() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.marker != nil {
		f.marker = nil
		close(f.release)
	}
}

type holdFile struct {
	xfs.File
	fs *holdFS
}

func (f *holdFile) WriteAt(p []byte, off int64) (int, error) {
	f.fs.mu.Lock()
	marker, waiting, release := f.fs.marker, f.fs.waiting, f.fs.release
	f.fs.mu.Unlock()
	if marker != nil && bytes.Contains(p, marker) {
		waiting <- struct{}{}
		<-release
	}
	return f.File.WriteAt(p, off)
}

// errSyncRefused is the error of a sync that syncRefuseFS refuses.
var errSyncRefused = errors.New("sync refused")

// syncRefuseFS refuses the first sync of the directory synced after the removal of
// target. A zero synced is the root.
type syncRefuseFS struct {
	xfs.FS
	dir, target, synced string
	removed             *atomic.Bool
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
	if path.Join(f.dir, name) == f.synced && f.removed.Swap(false) {
		return errSyncRefused
	}
	return f.FS.SyncDir(name)
}

var _ = Describe("Delete on the pointer log", func() {
	var (
		fs        *holdFS
		db        *cesium.DB
		stop      func()
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
		changes   []cesium.HistoryChange
		// changesMu guards changes, since deletes on their own goroutines report at
		// once.
		changesMu sync.Mutex
	)
	BeforeEach(func() {
		DeferCleanup(func() { fs, db, stop = nil, nil, nil })
	})
	BeforeEach(func() { DeferCleanup(func() { fs, db, stop = nil, nil, nil }) })
	open := func(ctx context.Context, opts ...cesium.Option) {
		GinkgoHelper()
		db = MustOpenContext(cesium.Open(ctx, "", append([]cesium.Option{
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithPointerLog(),
			cesium.WithRandom(rand.NewPCG(1, 2)),
			cesium.WithLogFileSize(minLogFileSize),
		}, opts...)...))
		stop = StartRun(db.Run)
		db.OnHistoryChange(func(_ context.Context, c cesium.HistoryChange) {
			changesMu.Lock()
			defer changesMu.Unlock()
			changes = append(changes, c)
		})
	}
	BeforeEach(func(ctx SpecContext) {
		fs, changes = &holdFS{FS: xfs.NewMem()}, nil
		open(ctx)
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
		Expect(w.Close(ctx)).To(Succeed())
	}
	values := func(ctx context.Context, key cesium.ChannelKey) []int64 {
		GinkgoHelper()
		var out []int64
		for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).
			Get(key).Series {
			for i := range int(s.Len()) {
				if key == idx {
					out = append(
						out,
						int64(s.ValueAt[telem.TimeStamp](i)/telem.SecondTS),
					)
				} else {
					out = append(out, s.ValueAt[int64](i))
				}
			}
		}
		return out
	}
	span := func(start, end telem.TimeStamp) telem.TimeRange {
		return (start * telem.SecondTS).Range(end * telem.SecondTS)
	}

	Describe("Reads of the keys on one clock", func() {
		var (
			more cesium.ChannelKey
			all  []cesium.ChannelKey
			iter *cesium.Iterator
		)
		BeforeEach(func() {
			DeferCleanup(func() { iter = nil })
		})
		BeforeEach(func() { DeferCleanup(func() { iter = nil }) })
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
			Expect(w.Close(ctx)).To(Succeed())
		}
		writeAll := func(ctx context.Context, from int) {
			GinkgoHelper()
			writeOn(ctx, from, all...)
		}
		BeforeEach(func(ctx SpecContext) {
			// A chunk of a read in one call holds three samples of each of two keys.
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			open(ctx, cesium.WithChunkSize(6))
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
		step := func(
			ctx context.Context,
			span telem.TimeSpan,
		) map[cesium.ChannelKey][]int64 {
			GinkgoHelper()
			Expect(iter.Next(ctx, span)).To(BeTrue())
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
		// seconds returns the seconds from first up to end.
		seconds := func(first, end int64) []int64 {
			out := make([]int64, 0, end-first)
			for s := first; s < end; s++ {
				out = append(out, s)
			}
			return out
		}
		both := func(values ...int64) map[cesium.ChannelKey][]int64 {
			return map[cesium.ChannelKey][]int64{data: values, more: values}
		}
		// chunks reads the next span in one call, and returns the values of each key as
		// step does. It runs the nth function of at after the nth chunk of three
		// samples.
		chunks := func(
			ctx context.Context,
			span telem.TimeSpan,
			at ...func(),
		) map[cesium.ChannelKey][]int64 {
			GinkgoHelper()
			out := make(map[cesium.ChannelKey][]int64)
			n := 0
			Expect(iter.NextChunks(ctx, span, func(fr cesium.Frame) error {
				defer GinkgoRecover()
				for _, key := range []cesium.ChannelKey{data, more} {
					for _, se := range fr.Get(key).Series {
						out[key] = append(out[key], se.Unmarshal[int64]()...)
					}
				}
				if n < len(at) {
					at[n]()
				}
				n++
				return nil
			})).To(BeTrue())
			return out
		}
		// gone expects each call of iter to fail with the not found error of data,
		// which a Delete took.
		gone := func(ctx context.Context) {
			GinkgoHelper()
			Expect(iter.SeekFirst(ctx)).To(BeFalse())
			Expect(iter.Error()).To(MatchError(cesium.ErrChannelNotFound))
			Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
		}

		It("Should read each key from its last load for the rest of a call when a "+
			"delete takes stamps of the clock during it, and the new state at the next "+
			"call", func(ctx SpecContext) {
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(chunks(ctx, 10*telem.Second, func() {
				Expect(db.DeleteTimeRange(ctx, all, nil, span(13, 16))).To(Succeed())
			})).To(Equal(both(seconds(10, 20)...)))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(
				step(ctx, 10*telem.Second),
			).To(Equal(both(10, 11, 12, 16, 17, 18, 19)))
		})

		It("Should read the samples that a write adds between two steps at a seek of "+
			"the second", func(ctx SpecContext) {
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(step(ctx, 3*telem.Second)).To(Equal(both(10, 11, 12)))
			writeAll(ctx, 20)
			Expect(iter.SeekGE(ctx, 20*telem.SecondTS)).To(BeTrue())
			Expect(step(ctx, 5*telem.Second)).To(Equal(both(20, 21, 22, 23, 24)))
		})

		It("Should keep reading a key that a Delete takes during a call from its last "+
			"load, with each other key on its clock", func(ctx SpecContext) {
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(chunks(ctx, 20*telem.Second, func() {
				deleteKeys(db, data)
			})).To(Equal(both(seconds(10, 20)...)))
			gone(ctx)
		})

		It("Should keep the stamps of a key that a Delete took during a call once a "+
			"delete cuts them from the clock", func(ctx SpecContext) {
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(chunks(ctx, 20*telem.Second, func() {
				deleteKeys(db, data)
			}, func() {
				Expect(
					db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{idx, more},
						nil,
						span(16, 18),
					),
				).To(Succeed())
			})).To(Equal(both(seconds(10, 20)...)))
			gone(ctx)
		})

		It("Should read every key from its last load for the rest of a call once a "+
			"delete cuts stamps of the clock, and no sample written after until the "+
			"next call", func(ctx SpecContext) {
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(chunks(ctx, 20*telem.Second, func() {
				Expect(db.DeleteTimeRange(ctx, all, nil, span(13, 16))).To(Succeed())
				writeAll(ctx, 20)
			})).To(Equal(both(seconds(10, 20)...)))
			Expect(iter.SeekGE(ctx, 20*telem.SecondTS)).To(BeTrue())
			Expect(step(ctx, 10*telem.Second)).To(Equal(both(seconds(20, 30)...)))
			Expect(iter.Error()).To(Succeed())
		})

		It("Should keep reading every key of a clock that a Delete takes with them "+
			"for the rest of a call", func(ctx SpecContext) {
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(chunks(ctx, 10*telem.Second, func() {
				deleteKeys(db, all...)
			})).To(Equal(both(seconds(10, 20)...)))
			gone(ctx)
		})

		It("Should leave out the samples that a delete of one key takes between two "+
			"steps at a seek of the second", func(ctx SpecContext) {
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(step(ctx, 3*telem.Second)).To(Equal(both(10, 11, 12)))
			Expect(
				db.DeleteTimeRange(ctx, []cesium.ChannelKey{data}, nil, span(13, 16)),
			).
				To(Succeed())
			Expect(iter.SeekGE(ctx, 13*telem.SecondTS)).To(BeTrue())
			Expect(step(ctx, 7*telem.Second)).To(Equal(map[cesium.ChannelKey][]int64{
				data: {16, 17, 18, 19},
				more: {13, 14, 15, 16, 17, 18, 19},
			}))
		})
	})

	It("Should read no sample that a delete took at an automatic Next after a seek "+
		"that finds no range", func(ctx SpecContext) {
		write(ctx, 10, 11)
		write(ctx, 20, 21)
		// holder keeps the file of the segment that the delete empties.
		holder := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{data},
		}))
		DeferCleanup(func() { Expect(holder.Close()).To(Succeed()) })
		Expect(holder.SeekFirst(ctx)).To(BeTrue())
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   span(0, 15),
			Channels: []cesium.ChannelKey{data},
		}))
		DeferCleanup(func() { Expect(iter.Close()).To(Succeed()) })
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{data}, nil, span(0, 15))).
			To(Succeed())
		Expect(iter.SeekGE(ctx, 12*telem.SecondTS)).To(BeFalse())
		iter.Next(ctx, cesium.AutoSpan)
		Expect(iter.Value().Get(data).Series).To(BeEmpty())
		Expect(iter.Error()).To(Succeed())
	})

	It("Should delete a range from the middle of the data of a key", func(
		ctx SpecContext,
	) {
		write(ctx, 10, 11, 12, 13, 14, 15, 16)
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{data}, nil, span(12, 15))).
			To(Succeed())
		Expect(values(ctx, data)).To(Equal([]int64{10, 11, 15, 16}))
		Expect(values(ctx, idx)).To(Equal([]int64{10, 11, 12, 13, 14, 15, 16}))
		Expect(changes).To(Equal([]cesium.HistoryChange{
			{Key: data, TimeRange: span(12, 15)},
		}))
	})

	It("Should delete an index with its data, and keep the deletes across a reopen",
		func(ctx SpecContext) {
			write(ctx, 10, 11, 12, 13, 14)
			Expect(db.DeleteTimeRange(ctx, keys, nil, span(11, 13))).To(Succeed())
			Expect(changes).To(ConsistOf(
				cesium.HistoryChange{Key: data, TimeRange: span(11, 13)},
				cesium.HistoryChange{Key: idx, TimeRange: span(11, 13)},
			))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			open(ctx)
			Expect(values(ctx, data)).To(Equal([]int64{10, 13, 14}))
			Expect(values(ctx, idx)).To(Equal([]int64{10, 13, 14}))
		})

	It("Should delete over segments whose stamps two index channels hold", func(
		ctx SpecContext,
	) {
		write(ctx, 10, 11, 12)
		second := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key: second, IsIndex: true, DataType: telem.TimestampT,
		})).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		setIndex(fs, data, second)
		open(ctx)
		idx, keys = second, []cesium.ChannelKey{second, data}
		write(ctx, 20, 21, 22)
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{data}, nil, span(11, 22))).
			To(Succeed())
		Expect(values(ctx, data)).To(Equal([]int64{10, 22}))
	})

	DescribeTable("Should refuse a delete of samples that a live writer committed and "+
		"has not synced, and delete them once they are durable",
		func(ctx SpecContext, synced bool, held telem.TimeRange) {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    10 * telem.SecondTS,
			}))
			if synced {
				MustSucceed2(w.Write(ctx, frame(10), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Sync(ctx)).To(Succeed())
				MustSucceed2(w.Write(ctx, frame(11), nil))
			} else {
				MustSucceed2(w.Write(ctx, frame(10, 11), nil))
			}
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.EndDomain(ctx, nil)).To(BeFalse())
			MustSucceed2(w.Write(ctx, frame(20, 21), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(
				db.DeleteTimeRange(ctx, []cesium.ChannelKey{data}, nil, span(10, 12)),
			).
				To(SatisfyAll(
					MatchError(ContainSubstring("reaches samples of another writer "+
						"that are not durable")),
					matchHeld(data, held),
					Not(MatchError(validate.ErrValidation)),
				))
			Expect(changes).To(BeEmpty())
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(
				db.DeleteTimeRange(ctx, []cesium.ChannelKey{data}, nil, span(10, 12)),
			).
				To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			Expect(values(ctx, data)).To(Equal([]int64{20, 21}))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			open(ctx)
			Expect(values(ctx, data)).To(Equal([]int64{20, 21}))
		},
		Entry("in a pointer with no durable part", false, telem.TimeRange{
			Start: 10 * telem.SecondTS,
			End:   11*telem.SecondTS + 1,
		}),
		Entry("in the part of a pointer past its durable end", true, telem.TimeRange{
			Start: 10*telem.SecondTS + 1,
			End:   11*telem.SecondTS + 1,
		}),
	)

	It("Should refuse a delete of an index range that a data key outside it uses",
		func(ctx SpecContext) {
			write(ctx, 10, 11, 12)
			Expect(
				db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, nil, span(11, 12)),
			).
				To(MatchError(fmt.Sprintf(
					"channel <%d>: cannot delete the index on the time range %v: "+
						"channel <%d>: depends on the index",
					idx,
					span(11, 12),
					data,
				)))
			Expect(values(ctx, idx)).To(Equal([]int64{10, 11, 12}))
			Expect(changes).To(BeEmpty())
		})

	Describe("A delete with a key that refuses it", func() {
		var idx2, data2 cesium.ChannelKey
		BeforeEach(func(ctx SpecContext) {
			idx2, data2 = GenerateChannelKey(), GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx2, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data2, Index: idx2, DataType: telem.Int64T},
			)).To(Succeed())
			write(ctx, 10, 11, 12)
		})

		// open opens a writer of idx2 and data2 from start.
		open := func(ctx context.Context, start telem.TimeStamp) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{idx2, data2},
				Clock:    idx2,
				Start:    start * telem.SecondTS,
			}))
		}

		It("Should delete no key when an index of the call keeps data of another "+
			"key", func(ctx SpecContext) {
			w := open(ctx, 10)
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{idx2, data2},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11, 12),
					telem.NewSeriesV[int64](1, 2, 3),
				},
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{data, idx2},
				nil,
				span(10, 13),
			)).To(MatchError(ContainSubstring(fmt.Sprintf(
				"channel <%d>: depends on the index",
				data2,
			))))
			Expect(values(ctx, data)).To(Equal([]int64{10, 11, 12}))
			Expect(changes).To(BeEmpty())
		})

		It("Should delete no key when a writer claims the range of a key of the call",
			func(ctx SpecContext) {
				w := open(ctx, 5)
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{data, idx2},
					nil,
					span(10, 13),
				)).To(SatisfyAll(
					MatchError(ContainSubstring("reaches the claim of another writer")),
					matchHeld(idx2, span(10, 13)),
					Not(MatchError(validate.ErrValidation)),
				))
				Expect(w.Close(ctx)).To(Succeed())
				Expect(values(ctx, data)).To(Equal([]int64{10, 11, 12}))
				Expect(changes).To(BeEmpty())
			})
	})

	Describe("A first write before the start of its writer", func() {
		// open opens a writer of idx and data from start.
		open := func(ctx context.Context, start telem.TimeStamp) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    start * telem.SecondTS,
			}))
		}

		It("Should hold its time, so a delete of that time is refused, and commit",
			func(ctx SpecContext) {
				w := open(ctx, 10)
				MustSucceed2(w.Write(ctx, frame(5, 6, 7), nil))
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{data},
					nil,
					span(5, 8),
				)).To(matchHeld(data, span(5, 8)))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
				Expect(values(ctx, data)).To(Equal([]int64{5, 6, 7}))
				Expect(changes).To(BeEmpty())
			})

		It("Should move over a bounded writer there, whose commit then fails and "+
			"stores nothing", func(ctx SpecContext) {
			w := open(ctx, 10)
			b := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    6 * telem.SecondTS,
				Bounded:  true,
			}))
			MustSucceed2(b.Write(ctx, frame(6, 7), nil))
			MustSucceed2(w.Write(ctx, frame(5), nil))
			refused := SatisfyAll(
				matchHeld(idx, (6*telem.SecondTS).Range(7*telem.SecondTS+1)),
				MatchError(validate.ErrValidation),
			)
			Expect(b.Commit(ctx, nil)).Error().To(refused)
			Expect(b.Close(ctx)).To(refused)
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(values(ctx, data)).To(Equal([]int64{5}))
		})

		It("Should keep the claim of a writer of data alone at its start, so a delete "+
			"of earlier data goes on", func(ctx SpecContext) {
			write(ctx, 5, 6, 7)
			stamps := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock:    idx,
				Channels: []cesium.ChannelKey{idx},
				Start:    10 * telem.SecondTS,
			}))
			MustSucceed2(stamps.Write(
				ctx,
				telem.UnaryFrame(idx, telem.NewSeriesSecondsTSV(10, 11, 12)),
				nil,
			))
			MustSucceed2(stamps.Commit(ctx, nil))
			Expect(stamps.Close(ctx)).To(Succeed())
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock:    idx,
				Channels: []cesium.ChannelKey{data},
				Start:    10 * telem.SecondTS,
			}))
			MustSucceed2(w.Write(
				ctx,
				telem.UnaryFrame(data, telem.NewSeriesV[int64](10, 11, 12)),
				nil,
			))
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{data},
				nil,
				span(5, 8),
			)).To(Succeed())
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(values(ctx, data)).To(Equal([]int64{10, 11, 12}))
		})

		It("Should store the write after a delete of its time that ended before it",
			func(ctx SpecContext) {
				write(ctx, 5, 6, 7)
				Expect(db.DeleteTimeRange(ctx, keys, nil, span(5, 8))).To(Succeed())
				Expect(values(ctx, data)).To(BeEmpty())
				w := open(ctx, 10)
				MustSucceed2(w.Write(ctx, frame(5, 6, 7), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
				Expect(values(ctx, data)).To(Equal([]int64{5, 6, 7}))
				Expect(values(ctx, idx)).To(Equal([]int64{5, 6, 7}))
			})
	})

	Describe("A delete that waits for its log write", func() {
		var deleted chan error
		BeforeEach(func() {
			DeferCleanup(func() { deleted = nil })
		})
		BeforeEach(func(ctx SpecContext) {
			write(ctx, 10, 11, 12)
			tr := span(11, 12)
			fs.hold(binary.LittleEndian.AppendUint64(
				binary.LittleEndian.AppendUint64(nil, uint64(tr.Start)),
				uint64(tr.End),
			))
			DeferCleanup(fs.unhold)
			deleted = make(chan error, 1)
			go func() { deleted <- db.DeleteTimeRange(ctx, keys, nil, tr) }()
			Eventually(fs.waiting).Should(Receive())
		})

		It("Should let a read and a create of another channel go on", func(
			ctx SpecContext,
		) {
			Expect(values(ctx, data)).To(Equal([]int64{10, 11, 12}))
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key:      GenerateChannelKey(),
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			fs.unhold()
			Eventually(deleted).Should(Receive(BeNil()))
			Expect(values(ctx, data)).To(Equal([]int64{10, 12}))
		})

		It("Should run a delete whose range meets the waiting one once that one ends, "+
			"and open again to the same data", func(ctx SpecContext) {
			second := make(chan error, 1)
			go func() { second <- db.DeleteTimeRange(ctx, keys, nil, span(12, 13)) }()
			Consistently(second, 100*time.Millisecond).ShouldNot(Receive())
			fs.unhold()
			Eventually(deleted).Should(Receive(BeNil()))
			Eventually(second).Should(Receive(BeNil()))
			Expect(values(ctx, data)).To(Equal([]int64{10}))
			Expect(values(ctx, idx)).To(Equal([]int64{10}))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			open(ctx)
			Expect(values(ctx, data)).To(Equal([]int64{10}))
			Expect(values(ctx, idx)).To(Equal([]int64{10}))
		})

		It("Should make a create of a channel on a deleted index wait until the "+
			"delete ends", func(ctx SpecContext) {
			created := make(chan error, 1)
			go func() {
				created <- db.CreateChannel(ctx, cesium.Channel{
					Key:      GenerateChannelKey(),
					Index:    idx,
					DataType: telem.Int64T,
				})
			}()
			Consistently(created, 50*time.Millisecond).ShouldNot(Receive())
			fs.unhold()
			Eventually(deleted).Should(Receive(BeNil()))
			Eventually(created).Should(Receive(BeNil()))
		})

		It(
			"Should stop a create of a channel on a deleted index from waiting when its "+
				"ctx ends",
			func() {
				ctx, cancel := context.WithCancel(context.Background())
				created := make(chan error, 1)
				go func() {
					created <- db.CreateChannel(ctx, cesium.Channel{
						Key:      GenerateChannelKey(),
						Index:    idx,
						DataType: telem.Int64T,
					})
				}()
				Consistently(created, 50*time.Millisecond).ShouldNot(Receive())
				cancel()
				Eventually(created).Should(Receive(MatchError(context.Canceled)))
				fs.unhold()
				Eventually(deleted).Should(Receive(BeNil()))
			},
		)
	})

	DescribeTable("Should refuse a delete", func(ctx SpecContext, closed bool) {
		stop()
		if closed {
			Expect(db.Close(ctx)).To(Succeed())
		}
		Expect(db.DeleteTimeRange(ctx, keys, nil, span(0, 1))).
			To(MatchError(cesium.ErrDBClosed))
	},
		Entry("after the stop of Run", false),
		Entry("after Close", true),
	)

	DescribeTable(
		"Should change nothing for a range with no data",
		func(ctx SpecContext, tr telem.TimeRange) {
			write(ctx, 10, 11, 12)
			Expect(db.DeleteTimeRange(ctx, keys, nil, tr)).To(Succeed())
			Expect(values(ctx, data)).To(Equal([]int64{10, 11, 12}))
			read := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			Expect(read.Get(data).Series).To(HaveLen(1), "the pointer stays whole")
			Expect(changes).To(BeEmpty())
		},
		Entry("past the data", span(20, 30)),
		Entry("of no length, inside the data", span(11, 11)),
		Entry("between two samples", (11*telem.SecondTS+200*telem.MillisecondTS).
			Range(11*telem.SecondTS+800*telem.MillisecondTS)),
	)

	It("Should refuse a range that starts after it ends", func(ctx SpecContext) {
		write(ctx, 10, 11, 12)
		Expect(db.DeleteTimeRange(ctx, keys, nil, span(12, 11))).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(fmt.Sprintf(
				"delete start %d cannot be after delete end %d",
				12*telem.SecondTS,
				11*telem.SecondTS,
			))),
		))
		Expect(values(ctx, data)).To(Equal([]int64{10, 11, 12}))
		Expect(changes).To(BeEmpty())
	})

	It("Should cut a key of variable density at its sample offsets", func(
		ctx SpecContext,
	) {
		text := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key: text, Index: idx, DataType: telem.StringT,
		})).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{idx, text},
			Clock:    idx,
			Start:    10 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, text},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12, 13),
				telem.NewSeriesV("a", "bb", "ccc", "dddd"),
			},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{text}, nil, span(11, 13))).
			To(Succeed())
		series := MustSucceed(db.Read(ctx, telem.TimeRangeMax, text)).Get(text).Series
		Expect(series).To(HaveLen(2))
		Expect(series[0]).To(MatchSeriesDataV("a"))
		Expect(series[1]).To(MatchSeriesDataV("dddd"))
	})

	DescribeTable(
		"Should cut a pointer of several blocks of stamps on a block edge and "+
			"inside a block",
		func(ctx SpecContext, start, end int) {
			// perBlock is the number of stamps in a block of a clock segment.
			const perBlock = segment.BlockSize / 8
			seconds := make([]telem.TimeStamp, 3*perBlock+1000)
			for i := range seconds {
				seconds[i] = telem.TimeStamp(i + 1)
			}
			// The series of write scales its stamps in place.
			write(ctx, slices.Clone(seconds)...)
			Expect(
				db.DeleteTimeRange(ctx, keys, nil, span(seconds[start], seconds[end])),
			).
				To(Succeed())
			want := make([]int64, 0, len(seconds))
			for i, s := range seconds {
				if i < start || i >= end {
					want = append(want, int64(s))
				}
			}
			Expect(values(ctx, data)).To(Equal(want))
			Expect(values(ctx, idx)).To(Equal(want))
		},
		Entry("left on an edge, right inside", 2*segment.BlockSize/8,
			2*segment.BlockSize/8+100),
		Entry("left inside, right on an edge", 8000, segment.BlockSize/8),
		Entry("in blocks far apart", 100, 3*segment.BlockSize/8+5),
	)

	DescribeTable("Should cut a key of variable density over several blocks on a "+
		"block edge and inside a block", func(ctx SpecContext, start, end int) {
		// Each sample is a 4 byte length and 60 bytes, so a block holds perBlock whole
		// samples, and sample perBlock * m starts block m.
		const perBlock = segment.BlockSize / 64
		text := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key: text, Index: idx, DataType: telem.StringT,
		})).To(Succeed())
		n := 3*perBlock + 100
		stamps := make([]telem.TimeStamp, n)
		strs := make([]string, n)
		for i := range n {
			stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
			strs[i] = fmt.Sprintf("%060d", i)
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{idx, text},
			Clock:    idx,
			Start:    stamps[0],
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, text},
			[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(strs)},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		// The first delete leaves a pointer that starts at sample 10, past offset 0.
		for _, tr := range []telem.TimeRange{
			stamps[0].Range(stamps[10]),
			stamps[start].Range(stamps[end]),
		} {
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{text}, nil, tr)).
				To(Succeed())
		}
		var got []string
		for _, series := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, text)).
			Get(text).Series {
			for i := range int(series.Len()) {
				got = append(got, string(series.At(i)))
			}
		}
		Expect(got).To(Equal(slices.Concat(strs[10:start], strs[end:])))
	},
		Entry("left on an edge, right inside", 2*segment.BlockSize/64,
			2*segment.BlockSize/64+10),
		Entry("left inside, right on an edge", 1000, segment.BlockSize/64),
		Entry("in blocks far apart", 17, 3*segment.BlockSize/64+50),
	)

	// segments returns the segment files of data.
	segments := func() int {
		GinkgoHelper()
		n := 0
		for _, e := range MustSucceed(fs.List(strconv.FormatUint(uint64(data), 10))) {
			if strings.HasSuffix(e.Name(), ".seg") {
				n++
			}
		}
		return n
	}
	// reopenCapped reopens db with a segment cap of two samples, so that each
	// two-sample session writes its own segment instead of taking over the last one.
	reopenCapped := func(ctx context.Context) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx, cesium.WithFileSizeCap(16*telem.Byte))
	}

	Describe("An open read across a delete of one key", func() {
		var iter *cesium.Iterator
		BeforeEach(func() {
			DeferCleanup(func() { iter = nil })
		})
		BeforeEach(func() { DeferCleanup(func() { iter = nil }) })
		BeforeEach(func(ctx SpecContext) {
			write(ctx, 10, 11, 12, 13)
			iter = MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{data},
			}))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(iter.Value().Get(data).Series[0]).
				To(MatchSeriesDataV[int64](10, 11, 12, 13))
		})

		It("Should show a delete that buries every segment of the key at each seek, "+
			"and let the file of the segment go", func(ctx SpecContext) {
			Expect(
				db.DeleteTimeRange(ctx, []cesium.ChannelKey{data}, nil, span(10, 14)),
			).
				To(Succeed())
			// The segment leaves the state once the Seal of the delete is durable, and
			// its file goes once the read seeks past its use.
			Eventually(func(g Gomega) int {
				g.Expect(iter.SeekFirst(ctx)).To(BeFalse())
				return segments()
			}).WithTimeout(10 * time.Second).Should(BeZero())
			Expect(iter.Error()).To(Succeed())
		})

		It("Should show a delete that leaves one sample of the key at the next seek",
			func(ctx SpecContext) {
				Expect(
					db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{data},
						nil,
						span(10, 13),
					),
				).To(Succeed())
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
				Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
				Expect(iter.Value().Get(data).Series[0]).To(MatchSeriesDataV[int64](13))
			})
	})

	Describe("A read between its calls", func() {
		var iter *cesium.Iterator
		BeforeEach(func() { DeferCleanup(func() { iter = nil }) })
		// openOn opens iter on the keys of on, and step returns the values of data in
		// the next Next or Prev of AutoSpan, which reads two samples.
		openOn := func(on ...cesium.ChannelKey) {
			GinkgoHelper()
			iter = MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Bounds:        telem.TimeRangeMax,
				Channels:      on,
				AutoChunkSize: 2,
			}))
		}
		step := func(ctx context.Context, prev bool) []int64 {
			GinkgoHelper()
			var ok bool
			if prev {
				ok = iter.Prev(ctx, cesium.AutoSpan)
			} else {
				ok = iter.Next(ctx, cesium.AutoSpan)
			}
			Expect(ok).To(BeTrue())
			series := iter.Value().Get(data).Series
			out := make([]int64, 0, len(series))
			for _, s := range series {
				out = append(out, s.Unmarshal[int64]()...)
			}
			return out
		}

		It("Should let a delete unlink a segment of the key while an idle read of "+
			"the key stays open", func(ctx SpecContext) {
			reopenCapped(ctx)
			write(ctx, 10, 11)
			write(ctx, 20, 21)
			Expect(segments()).To(Equal(2))
			openOn(data)
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(step(ctx, false)).To(Equal([]int64{10, 11}))
			Expect(db.DeleteTimeRange(ctx, keys, nil, span(0, 15))).To(Succeed())
			Eventually(segments).WithTimeout(10 * time.Second).Should(Equal(1))
			Expect(step(ctx, false)).To(Equal([]int64{20, 21}))
		})

		It("Should let a delete unlink a segment of a key while an idle read of "+
			"another key stays open", func(ctx SpecContext) {
			reopenCapped(ctx)
			write(ctx, 10, 11)
			write(ctx, 20, 21)
			otherIdx, other := GenerateChannelKey(), GenerateChannelKey()
			createWithIndex(ctx, db, otherIdx, other, telem.Int64T)
			on := []cesium.ChannelKey{otherIdx, other}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: on,
				Clock:    otherIdx,
				Start:    10 * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(on, []telem.Series{
				telem.NewSeriesSecondsTSV(10),
				telem.NewSeriesV[int64](10),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			openOn(other)
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(db.DeleteTimeRange(ctx, keys, nil, span(0, 15))).To(Succeed())
			Eventually(segments).WithTimeout(10 * time.Second).Should(Equal(1))
		})

		It("Should read on from its place, each sample once, after a writer takes "+
			"over the segment of the read", func(ctx SpecContext) {
			write(ctx, 10, 11)
			openOn(data)
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, telem.Second)).To(BeTrue())
			Expect(iter.Value().Get(data).Series).
				To(ConsistOf(MatchSeriesDataV[int64](10)))
			write(ctx, 12, 13)
			Expect(step(ctx, false)).To(Equal([]int64{11, 12}))
			Expect(step(ctx, false)).To(Equal([]int64{13}))
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeFalse())
			Expect(iter.Error()).To(Succeed())
		})

		It("Should read the state that a range delete leaves at its next step",
			func(ctx SpecContext) {
				write(ctx, 10, 11, 12, 13)
				openOn(data)
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
				Expect(iter.Next(ctx, 2*telem.Second)).To(BeTrue())
				Expect(iter.Value().Get(data).Series).
					To(ConsistOf(MatchSeriesDataV[int64](10, 11)))
				Expect(db.DeleteTimeRange(ctx, keys, nil, span(12, 13))).To(Succeed())
				Expect(step(ctx, false)).To(Equal([]int64{13}))
			})

		DescribeTable("Should move on from the nearest sample in its direction "+
			"after a delete takes its place", func(
			ctx SpecContext,
			prev bool,
			deleted telem.TimeRange,
			before, after []int64,
		) {
			write(ctx, 10, 11)
			write(ctx, 20, 21)
			write(ctx, 30, 31)
			openOn(data)
			if prev {
				Expect(iter.SeekLast(ctx)).To(BeTrue())
			} else {
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
			}
			Expect(step(ctx, prev)).To(Equal(before))
			Expect(db.DeleteTimeRange(ctx, keys, nil, deleted)).To(Succeed())
			Expect(step(ctx, prev)).To(Equal(after))
		},
			Entry("Next", false, span(5, 15), []int64{10, 11}, []int64{20, 21}),
			Entry("Prev", true, span(25, 35), []int64{30, 31}, []int64{20, 21}),
		)

		DescribeTable("Should read every sample in its bounds of a segment that a "+
			"write puts back over the same stamps between a seek and its next step",
			func(
				ctx SpecContext,
				prev bool,
			) {
				write(ctx, 10, 12)
				iter = MustOpen(db.OpenIterator(cesium.IteratorConfig{
					Bounds:   span(11, 13),
					Channels: []cesium.ChannelKey{data},
				}))
				if prev {
					Expect(iter.SeekLast(ctx)).To(BeTrue())
				} else {
					Expect(iter.SeekFirst(ctx)).To(BeTrue())
				}
				Expect(db.DeleteTimeRange(ctx, keys, nil, span(0, 15))).To(Succeed())
				write(ctx, 10, 11, 12)
				if prev {
					Expect(iter.Prev(ctx, telem.TimeSpanMax)).To(BeTrue())
				} else {
					Expect(iter.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
				}
				Expect(iter.Value().Get(data).Series).
					To(ConsistOf(MatchSeriesDataV[int64](11, 12)))
			},
			Entry("Next", false),
			Entry("Prev", true),
		)

		It("Should fail each call after a Delete of its key until Close, also once a "+
			"create makes the key again, and let the files of the key go while it "+
			"stays open", func(ctx SpecContext) {
			write(ctx, 10, 11)
			write(ctx, 20, 21)
			openOn(data)
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(step(ctx, false)).To(Equal([]int64{10, 11}))
			deleteKeys(db, data)
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeFalse())
			Expect(iter.Error()).To(MatchError(cesium.ErrChannelNotFound))
			Expect(iter.Error()).To(MatchError(ContainSubstring(
				strconv.FormatUint(uint64(data), 10),
			)))
			dir := strconv.FormatUint(uint64(data), 10)
			Eventually(fs.Exists).
				WithArguments(dir).
				WithTimeout(10 * time.Second).
				Should(BeFalse())
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key: data, Index: idx, DataType: telem.Int64T,
			})).To(Succeed())
			write(ctx, 30)
			Expect(iter.SeekFirst(ctx)).To(BeFalse())
			Expect(iter.Error()).To(MatchError(cesium.ErrChannelNotFound))
			Expect(iter.NextChunks(ctx, telem.Second, func(cesium.Frame) error {
				return nil
			})).Error().To(MatchError(cesium.ErrChannelNotFound))
			Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
		})

		It("Should read on through a Delete of its key within one call", func(
			ctx SpecContext,
		) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			open(ctx, cesium.WithChunkSize(2))
			write(ctx, 10, 11)
			write(ctx, 20, 21)
			openOn(data)
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			var got []int64
			Expect(iter.NextChunks(ctx, 20*telem.Second, func(fr cesium.Frame) error {
				for _, s := range fr.Get(data).Series {
					got = append(got, s.Unmarshal[int64]()...)
				}
				if len(got) == 2 {
					deleteKeys(db, data)
				}
				return nil
			})).To(BeTrue())
			Expect(got).To(Equal([]int64{10, 11, 20, 21}))
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeFalse())
			Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
		})
	})

	It("Should unlink a segment that a delete empties while a read that seeks on "+
		"stays open", func(ctx SpecContext) {
		write(ctx, 10, 11)
		write(ctx, 20, 21)
		iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{data},
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{data}, nil, span(0, 15))).
			To(Succeed())
		Eventually(func(g Gomega) int {
			g.Expect(iter.SeekFirst(ctx)).To(BeTrue())
			return segments()
		}).WithTimeout(10 * time.Second).Should(Equal(1))
	})

	It("Should unlink a segment that a delete empties while a read with a key that a "+
		"Delete took stays open", func(ctx SpecContext) {
		write(ctx, 10, 11)
		write(ctx, 20, 21)
		clock, other, gone := GenerateChannelKey(), GenerateChannelKey(),
			GenerateChannelKey()
		on := []cesium.ChannelKey{clock, other, gone}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key: clock, IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{
				Key: other, Index: clock, DataType: telem.Int64T,
			},
			cesium.Channel{
				Key: gone, Index: clock, DataType: telem.Int64T,
			},
		)).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: on,
			Clock:    clock,
			Start:    10 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(on, []telem.Series{
			telem.NewSeriesSecondsTSV(10),
			telem.NewSeriesV[int64](10),
			telem.NewSeriesV[int64](10),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: on[1:],
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		deleteKeys(db, gone)
		Expect(iter.SeekFirst(ctx)).To(BeFalse())
		Expect(iter.Error()).To(MatchError(cesium.ErrChannelNotFound))
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{data}, nil, span(0, 15))).
			To(Succeed())
		Eventually(segments).WithTimeout(10 * time.Second).Should(Equal(1))
		Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
	})

	It("Should finish a call that loaded the segments of a key before its Delete, "+
		"and remove the directory of the key once the call ends", func(
		ctx SpecContext,
	) {
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx, cesium.WithChunkSize(2))
		write(ctx, 10, 11)
		write(ctx, 20, 21)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{data},
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		dir := strconv.FormatUint(uint64(data), 10)
		var got []int64
		Expect(iter.NextChunks(ctx, 20*telem.Second, func(fr cesium.Frame) error {
			for _, s := range fr.Get(data).Series {
				got = append(got, s.Unmarshal[int64]()...)
			}
			if len(got) == 2 {
				deleteKeys(db, data)
				Expect(fs.Exists(dir)).To(BeTrue())
			}
			return nil
		})).To(BeTrue())
		Expect(got).To(Equal([]int64{10, 11, 20, 21}))
		Eventually(fs.Exists).
			WithArguments(dir).
			WithTimeout(10 * time.Second).
			Should(BeFalse())
		Expect(iter.Close()).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		db = mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
		Expect(db.Keys()).ToNot(ContainElement(HaveField("Key", data)))
	})

	It("Should remove the directory of a deleted key while a read of another key on "+
		"its clock stays open", func(ctx SpecContext) {
		write(ctx, 10, 11)
		iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{idx},
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		deleteKeys(db, data)
		dir := strconv.FormatUint(uint64(data), 10)
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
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
			Expect(w.Close(ctx)).To(Succeed())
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
					iter.SeekFirst(ctx)
				}
			})
		}
		Expect(db.Delete([]cesium.ChannelKey{gone})).To(Succeed())
		Eventually(fs.Exists).
			WithArguments(strconv.FormatUint(uint64(gone), 10)).
			WithTimeout(10 * time.Second).
			Should(BeFalse())
	})

	Describe("The segments of a deleted key that a read holds at a crash", func() {
		var (
			iter *cesium.Iterator
			dir  string
		)
		BeforeEach(func() {
			DeferCleanup(func() { iter = nil })
		})
		BeforeEach(func() { DeferCleanup(func() { iter = nil }) })
		// A read holds the segments of a key only during a call, and Run returns after
		// each call ends, so the image of the disk comes from a crash during a call
		// that holds them after the removal took the channel file of the key.
		BeforeEach(func(ctx SpecContext) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			disk := MustSucceed(fault.New(fault.Config{}))
			fs = &holdFS{FS: disk}
			open(ctx)
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{
					Key: idx, IsIndex: true, DataType: telem.TimestampT,
				},
				cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
			write(ctx, 10, 11)
			iter = MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{data},
			}))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			dir = strconv.FormatUint(uint64(data), 10)
			var image *fault.FS
			Expect(iter.NextChunks(ctx, cesium.AutoSpan, func(cesium.Frame) error {
				deleteKeys(db, data)
				Eventually(fs.Exists).WithArguments(dir + "/channel").Should(BeFalse())
				image = MustSucceed(disk.Crash(fault.CrashConfig{
					DataSurvivalRate:  1,
					EntrySurvivalRate: 1,
				}))
				return nil
			})).To(BeTrue())
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			fs = &holdFS{FS: image}
			Expect(fs.Exists(dir)).To(BeTrue())
		})

		It("Should leave the files to the next Open, and remove no file when an "+
			"idle read closes after it", func(ctx SpecContext) {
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
			refused := DeferCloseContext(openDBOnFS(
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
			Expect(refused.Close(ctx)).To(Succeed())
			db = mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
			Expect(fs.Exists(dir)).To(BeFalse())
			Expect(db.Keys()).To(ConsistOf(HaveField("Key", idx)))
		})

		It("Should remove the directory at Open when the sync of its removal "+
			"fails, and send the failure to the error handler", func(ctx SpecContext) {
			Expect(iter.Close()).To(Succeed())
			errs := make(chan error, 10)
			opened := DeferCloseContext(openDBOnFS(
				ctx,
				syncRefuseFS{FS: fs, target: dir, removed: &atomic.Bool{}},
				cesium.WithPointerLog(),
				cesium.WithErrorHandler(func(err error) { errs <- err }),
			))
			Eventually(errs).Should(Receive(SatisfyAll(
				MatchError(errSyncRefused),
				beMarked(cesium.ErrRemoveFailed),
			)))
			Expect(fs.Exists(dir)).To(BeFalse())
			Expect(opened.Keys()).To(ConsistOf(HaveField("Key", idx)))
		})
	})

	It("Should refuse a channel of a deleted key until a call that holds its "+
		"segments ends", func(ctx SpecContext) {
		write(ctx, 10, 11)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{data},
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		again := cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T}
		Expect(iter.NextChunks(ctx, cesium.AutoSpan, func(cesium.Frame) error {
			deleteKeys(db, data)
			Expect(db.CreateChannel(ctx, again)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("its delete has not finished")),
			))
			return nil
		})).To(BeTrue())
		Eventually(db.CreateChannel).
			WithArguments(ctx, again).
			WithTimeout(10 * time.Second).
			Should(Succeed())
		Expect(iter.Close()).To(Succeed())
	})

	It(
		"Should hold a backfill that straddles an end of a delete in flight until "+
			"the delete ends, then store it",
		func(ctx SpecContext) {
			write(ctx, 10, 11, 12, 13)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    30 * telem.SecondTS,
			}))
			tr := span(12, 15)
			fs.hold(binary.LittleEndian.AppendUint64(
				binary.LittleEndian.AppendUint64(nil, uint64(tr.Start)),
				uint64(tr.End),
			))
			DeferCleanup(fs.unhold)
			deleted := make(chan error, 1)
			go func() {
				deleted <- db.DeleteTimeRange(ctx, []cesium.ChannelKey{data}, nil, tr)
			}()
			Eventually(fs.waiting).Should(Receive())
			written := make(chan error, 1)
			go func() {
				_, _, err := w.Write(ctx, frame(14, 15, 16), nil)
				written <- err
			}()
			Consistently(written, 50*time.Millisecond).ShouldNot(Receive())
			fs.unhold()
			Eventually(deleted).Should(Receive(BeNil()))
			Eventually(written).Should(Receive(BeNil()))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(values(ctx, data)).To(Equal([]int64{10, 11, 14, 15, 16}))
		},
	)

	It("Should refuse a delete of a missing channel", func(ctx SpecContext) {
		missing := GenerateChannelKey()
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{missing}, nil, span(0, 1))).
			To(MatchError(cesium.ErrChannelNotFound))
	})
})

var _ = Describe("Range deletes and channel deletes on the pointer log", func() {
	It("Should remove the files of a key that a channel Delete takes while a range "+
		"delete reads its cuts, once the range delete ends", func(ctx SpecContext) {
		fs := newReadGateFS(xfs.NewMem())
		db := mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.StringT},
		)).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    10 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11, 12, 13),
			telem.NewSeriesV("a", "bb", "ccc", "dddd"),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		dir := strconv.FormatUint(uint64(data), 10)
		fs.arm(strconv.FormatUint(uint64(idx), 10) + "/")
		deleted := make(chan error, 1)
		go func() {
			deleted <- db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{data},
				nil,
				telem.TimeRange{Start: 11 * telem.SecondTS, End: 12 * telem.SecondTS},
			)
		}()
		Eventually(fs.g.entered).Should(BeClosed())
		Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
		Consistently(fs.Exists).
			WithArguments(dir).
			WithTimeout(300*time.Millisecond).
			Should(BeTrue(), "the range delete claims the key")
		close(fs.g.release)
		Eventually(deleted).Should(Receive(MatchError(cesium.ErrChannelNotFound)))
		Eventually(fs.Exists).
			WithArguments(dir).
			WithTimeout(10 * time.Second).
			Should(BeFalse())
	})
})

var _ = Describe("Range deletes across clock segments on the pointer log", func() {
	It("Should cut a key of one byte a sample in the second clock segment of its "+
		"pointer", func(ctx SpecContext) {
		db := mustOpenDBOnFS(
			ctx,
			xfs.NewMem(),
			cesium.WithPointerLog(),
			cesium.WithFileSizeCap(800*telem.Byte),
		)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Uint8T},
		)).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    0,
		}))
		// The clock seals at 100 stamps, and the data of 200 bytes stays in one
		// pointer.
		want := make([]uint8, 0, 200)
		for c := range 4 {
			stamps, values := make([]telem.TimeStamp, 50), make([]uint8, 50)
			for i := range 50 {
				s := c*50 + i
				stamps[i], values[i] = telem.TimeStamp(s)*telem.SecondTS, uint8(s)
				if s < 150 || s >= 160 {
					want = append(want, uint8(s))
				}
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries(stamps),
				telem.NewSeries(values),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
		}
		Expect(w.Close(ctx)).To(Succeed())
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{data},
			nil,
			(150 * telem.SecondTS).Range(160*telem.SecondTS),
		)).To(Succeed())
		got := make([]uint8, 0, len(want))
		for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).
			Get(data).Series {
			got = append(got, s.Unmarshal[uint8]()...)
		}
		Expect(got).To(Equal(want))
	})
})

var _ = Describe("Delete on the pointer log of a key whose directory is gone", func() {
	It("Should take the key out of the list with no error", func(ctx SpecContext) {
		var (
			mem    = xfs.NewMem()
			key    = GenerateChannelKey()
			failed = make(chan error, 8)
		)
		db := mustOpenDBOnFS(
			ctx,
			mem,
			cesium.WithPointerLog(),
			cesium.WithErrorHandler(func(err error) { failed <- err }),
		)
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key: key, IsIndex: true, DataType: telem.TimestampT,
		})).To(Succeed())
		Expect(mem.Remove(strconv.Itoa(int(key)))).To(Succeed())
		Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
		// Run would mark the key torn on its next pass after a failed removal.
		Eventually(db.Keys).Should(BeEmpty())
		Consistently(db.Keys).Should(BeEmpty())
		Expect(failed).ToNot(Receive())
	})
})

// gapSyncFS holds each sync of the root directory that starts while it is armed and
// the directory target is gone, until release closes. It sends on held when it holds
// a sync.
type gapSyncFS struct {
	xfs.FS
	dir     string
	target  string
	armed   *atomic.Bool
	held    chan struct{}
	release chan struct{}
}

func (f gapSyncFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	f.FS, f.dir = sub, path.Join(f.dir, name)
	return f, err
}

func (f gapSyncFS) SyncDir(name string) error {
	if path.Join(f.dir, name) == "" && f.armed.Load() {
		if exists, err := f.Exists(f.target); err == nil && !exists {
			select {
			case f.held <- struct{}{}:
			default:
			}
			<-f.release
		}
	}
	return f.FS.SyncDir(name)
}

var _ = Describe("Delete on the pointer log before the removal is durable", func() {
	It("Should refuse a channel of the deleted key after its directory goes and "+
		"until the root syncs", func(ctx SpecContext) {
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		fs := gapSyncFS{
			FS:      xfs.NewMem(),
			target:  strconv.Itoa(int(data)),
			armed:   &atomic.Bool{},
			held:    make(chan struct{}, 1),
			release: make(chan struct{}),
		}
		db := mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
		released := sync.OnceFunc(func() { close(fs.release) })
		DeferCleanup(released)
		createWithIndex(ctx, db, idx, data, telem.Int64T)
		fs.armed.Store(true)
		Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
		Eventually(fs.held).Should(Receive())
		Expect(fs.Exists(fs.target)).To(BeFalse())
		ch := cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T}
		Expect(db.CreateChannel(ctx, ch)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("its delete has not finished")),
		))
		released()
		Eventually(db.CreateChannel).WithArguments(ctx, ch).Should(Succeed())
	})
})
