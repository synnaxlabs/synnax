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
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

// secondTimes returns the time range of each pair of seconds in bounds.
func secondTimes(bounds ...int) []telem.TimeRange {
	times := make([]telem.TimeRange, 0, len(bounds)/2)
	for b := range slices.Chunk(bounds, 2) {
		times = append(times, telem.NewRangeSeconds(b[0], b[1]))
	}
	return times
}

// outside returns the seconds of each channel of all that lie in none of times.
func outside(all [4][]int, times []telem.TimeRange) [4][]int {
	for i := range all {
		all[i] = slices.DeleteFunc(slices.Clone(all[i]), func(at int) bool {
			return slices.ContainsFunc(times, func(tr telem.TimeRange) bool {
				return tr.ContainsStamp(telem.TimeStamp(at) * telem.SecondTS)
			})
		})
	}
	return all
}

// flushCountFS counts the flushes of the log files.
type flushCountFS struct {
	xfs.FS
	count *atomic.Int64
}

func (f flushCountFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return flushCountFS{FS: sub, count: f.count}, nil
}

func (f flushCountFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".log") {
		return file, err
	}
	return flushCountFile{File: file, count: f.count}, nil
}

type flushCountFile struct {
	xfs.File
	count *atomic.Int64
}

func (f flushCountFile) Sync() error {
	f.count.Add(1)
	return f.File.Sync()
}

var _ = Describe("A delete of many time ranges", func() {
	var (
		hold      *holdFS
		flushes   atomic.Int64
		r         *liveRecording
		opts      []cesium.Option
		changesMu sync.Mutex
		changes   []cesium.HistoryChange
	)
	BeforeEach(func() {
		hold, opts, changes = &holdFS{FS: xfs.NewMem()}, nil, nil
	})
	JustBeforeEach(func(ctx SpecContext) {
		r = newLiveRecording(
			mustOpenDBOnFS(ctx, flushCountFS{FS: hold, count: &flushes}, opts...),
		)
		DeferCleanup(r.db.OnHistoryChange(func(
			_ context.Context,
			c cesium.HistoryChange,
		) {
			changesMu.Lock()
			defer changesMu.Unlock()
			changes = append(changes, c)
		}))
	})
	// record writes the seconds from first to end, and closes the writer.
	record := func(ctx context.Context, first, end int) {
		GinkgoHelper()
		r.open(ctx, first)
		r.write(ctx, end-first)
		Expect(r.w.Close(ctx)).To(Succeed())
	}
	all := func(ctx context.Context) [4][]int {
		GinkgoHelper()
		return r.read(ctx, r.db, telem.TimeRangeMax)
	}
	changed := func() []cesium.HistoryChange {
		changesMu.Lock()
		defer changesMu.Unlock()
		return slices.Clone(changes)
	}
	bounded := func(ctx context.Context, start int) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(r.db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: r.keys(),
			Clock:    r.idx,
			Start:    telem.TimeStamp(start) * telem.SecondTS,
			Types:    r.types,
			Bounded:  true,
		}))
	}

	DescribeTable("Should take each time range and nothing between them",
		func(ctx SpecContext, bounds ...int) {
			record(ctx, 0, 20)
			record(ctx, 100, 120)
			times := secondTimes(bounds...)
			left := outside(all(ctx), times)
			Expect(r.db.DeleteTimeRange(ctx, r.keys(), nil, times...)).To(Succeed())
			Expect(all(ctx)).To(Equal(left))
			r.expectAligned(ctx, r.db, left)
		},
		Entry("with samples of each channel between them", 1, 4, 10, 14),
		Entry("with no sample of the slow channels between them", 3, 6, 7, 10),
		Entry("with no sample of the slow channels between three", 3, 6, 7, 10, 11, 14),
		Entry("with no data in the middle one", 2, 5, 40, 50, 103, 106),
		Entry("with only the gap of the data between them", 15, 30, 90, 105),
		Entry("that touch", 3, 5, 5, 8),
		Entry("that overlap, in any order", 10, 13, 3, 6, 4, 8),
		Entry("with an empty one", 3, 5, 7, 7, 9, 10),
		Entry("that take all the data", 0, 20, 100, 120),
	)

	It("Should take samples with no sample between the time ranges", func(
		ctx SpecContext,
	) {
		record(ctx, 0, 20)
		times := make([]telem.TimeRange, 20)
		for i := range times {
			times[i] = (telem.TimeStamp(i) * telem.SecondTS).
				SpanRange(500 * telem.Millisecond)
		}
		Expect(r.db.DeleteTimeRange(ctx, r.keys(), nil, times...)).To(Succeed())
		Expect(all(ctx)).To(Equal([4][]int{{}, {}, {}, {}}))
		record(ctx, 0, 5)
		Expect(all(ctx)[1]).To(Equal([]int{0, 1, 2, 3, 4}))
	})

	It("Should log one time range as one Tombstone of each channel in one entry", func(
		ctx SpecContext,
	) {
		record(ctx, 0, 20)
		tr := telem.NewRangeSeconds(5, 9)
		Expect(r.db.DeleteTimeRange(ctx, r.keys(), nil, tr)).To(Succeed())
		var (
			entries [][]cesium.ChannelKey
			d       log.Decoder
		)
		b := MustSucceed(xfs.ReadFile(hold.FS, log.Name(1)))
		for _, entry := range logEntries(b)[1:] {
			MustSucceed(d.Reset(entry))
			var keys []cesium.ChannelKey
			for {
				rec, ok := MustSucceed2(d.Next())
				if !ok {
					break
				}
				t, ok := rec.(*log.Tombstone)
				if !ok {
					continue
				}
				keys = append(keys, t.Key)
				Expect(t.Start).To(Equal(int64(tr.Start)))
				Expect(t.End).To(Equal(int64(tr.End)))
				if t.Key == r.idx || t.Key == r.fast {
					// Each sample of these channels takes 8 bytes.
					Expect(t.Left.Offset).To(BeEquivalentTo(5 * 8))
					Expect(t.Left.Stamp).To(Equal(int64(4 * telem.SecondTS)))
					Expect(t.Right.Offset).To(BeEquivalentTo(9 * 8))
					Expect(t.Right.Stamp).To(Equal(int64(9 * telem.SecondTS)))
				}
			}
			if len(keys) > 0 {
				entries = append(entries, keys)
			}
		}
		Expect(entries).To(HaveExactElements(ConsistOf(r.keys())))
	})

	It("Should flush the log for all of them at once", func(ctx SpecContext) {
		record(ctx, 0, 400)
		times := make([]telem.TimeRange, 100)
		for i := range times {
			times[i] = telem.NewRangeSeconds(4*i+1, 4*i+3)
		}
		left := outside(all(ctx), times)
		before := flushes.Load()
		Expect(r.db.DeleteTimeRange(ctx, r.keys(), nil, times...)).To(Succeed())
		Expect(flushes.Load() - before).To(BeNumerically("<", 10))
		Expect(all(ctx)).To(Equal(left))
	})

	It("Should read the stamps of a clock once for all the channels that share them",
		func(ctx SpecContext) {
			const n = 200
			var reads atomic.Int64
			keys := make([]cesium.ChannelKey, 10)
			types := make(map[cesium.ChannelKey]telem.DataType, len(keys))
			series := make([]telem.Series, len(keys))
			for i := range keys {
				keys[i] = GenerateChannelKey()
				types[keys[i]] = telem.Int64T
				series[i] = telem.NewSeries(make([]int64, n))
			}
			stamps := make([]telem.TimeStamp, n)
			for i := range stamps {
				stamps[i] = telem.TimeStamp(i) * telem.SecondTS
			}
			types[keys[0]], series[0] = telem.TimestampT, telem.NewSeries(stamps)
			// With a clock that stands still, no background pass reads a segment.
			db := mustOpenDBOnFS(
				ctx,
				countFS{
					FS:      xfs.NewMem(),
					counted: channelKeyToPath(keys[0]),
					reads:   &reads,
				},
				cesium.WithClock(timetestutil.NewClock(time.Unix(0, 0))),
			)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    keys[0],
				Types:    types,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
			mustCommit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
			// clockReads deletes from keys, and returns how often that read the clock.
			clockReads := func(keys []cesium.ChannelKey) int64 {
				GinkgoHelper()
				before, times := reads.Load(), secondTimes(20, 40, 90, 120)
				Expect(db.DeleteTimeRange(ctx, keys, nil, times...)).To(Succeed())
				return reads.Load() - before
			}
			one := clockReads(keys[1:2])
			Expect(one).To(BeNumerically(">", 0))
			Expect(clockReads(keys[2:])).To(Equal(one))
		})

	It("Should take nothing with no time range", func(ctx SpecContext) {
		record(ctx, 0, 20)
		before := all(ctx)
		Expect(r.db.DeleteTimeRange(ctx, r.keys(), nil)).To(Succeed())
		Expect(all(ctx)).To(Equal(before))
		Expect(changed()).To(BeEmpty())
	})

	It("Should take nothing when one time range starts after it ends", func(
		ctx SpecContext,
	) {
		record(ctx, 0, 20)
		before := all(ctx)
		Expect(r.db.DeleteTimeRange(ctx, r.keys(), nil, secondTimes(9, 7, 12, 15)...)).
			To(MatchError(validate.ErrValidation))
		Expect(all(ctx)).To(Equal(before))
	})

	It("Should report each time range of each channel that lost samples in it", func(
		ctx SpecContext,
	) {
		record(ctx, 0, 20)
		times := secondTimes(3, 5, 9, 11, 40, 50)
		Expect(r.db.DeleteTimeRange(
			ctx, []cesium.ChannelKey{r.fast, r.text}, nil, times...,
		)).To(Succeed())
		Expect(changed()).To(ConsistOf(
			cesium.HistoryChange{
				Key:       r.fast,
				TimeRange: times[0],
				Kind:      cesium.HistoryDeleted,
			},
			cesium.HistoryChange{
				Key:       r.fast,
				TimeRange: times[1],
				Kind:      cesium.HistoryDeleted,
			},
			cesium.HistoryChange{
				Key:       r.text,
				TimeRange: times[0],
				Kind:      cesium.HistoryDeleted,
			},
		))
	})

	It("Should take nothing when a bounded writer claims a part of one of them, and "+
		"go on beside one between them", func(ctx SpecContext) {
		record(ctx, 0, 10)
		record(ctx, 20, 30)
		before := all(ctx)
		w := bounded(ctx, 15)
		at := 15 * telem.SecondTS
		Expect(r.db.DeleteTimeRange(
			ctx, r.keys(), nil, secondTimes(2, 5, 14, 16, 22, 25)...,
		)).To(matchHeld(r.idx, at.Range(at+1)))
		Expect(all(ctx)).To(Equal(before))
		Expect(changed()).To(BeEmpty())
		times := secondTimes(2, 5, 22, 25)
		Expect(r.db.DeleteTimeRange(ctx, r.keys(), nil, times...)).To(Succeed())
		r.w, r.next = w, 15
		r.write(ctx, 2)
		Expect(w.Close(ctx)).To(Succeed())
		left := outside(before, times)
		left[0] = slices.Sorted(slices.Values(append(left[0], 15, 16)))
		left[1] = slices.Sorted(slices.Values(append(left[1], 15, 16)))
		left[2] = slices.Sorted(slices.Values(append(left[2], 16)))
		left[3] = left[2]
		Expect(all(ctx)).To(Equal(left))
	})

	It("Should name the time range whose timestamps another channel needs", func(
		ctx SpecContext,
	) {
		record(ctx, 0, 20)
		before := all(ctx)
		times := secondTimes(3, 5, 30, 40)
		Expect(r.db.DeleteTimeRange(ctx, []cesium.ChannelKey{r.idx}, nil, times...)).
			To(MatchError(ContainSubstring(fmt.Sprintf(
				"cannot delete the timestamps in the time range %s", times[0],
			))))
		Expect(all(ctx)).To(Equal(before))
	})

	It("Should keep the newest saved sample of a recording in the last one, and take "+
		"the others in full", func(ctx SpecContext) {
		r.open(ctx, 0)
		r.write(ctx, 20)
		Expect(r.w.Sync(ctx)).To(Succeed())
		Expect(r.db.DeleteTimeRange(
			ctx, r.keys(), nil, secondTimes(0, 3, 5, 1000)...,
		)).To(Succeed())
		left := [4][]int{{3, 4, 16, 17, 18, 19}, {3, 4, 19}, {4, 16}, {4, 16}}
		Expect(all(ctx)).To(Equal(left))
		r.expectAligned(ctx, r.db, left)
		r.write(ctx, 1)
		Expect(r.w.Close(ctx)).To(Succeed())
		for i := range left {
			left[i] = append(left[i], 20)
		}
		Expect(all(ctx)).To(Equal(left))
	})

	It("Should take nothing when one of them holds a recording and newer data, and "+
		"take each in a time range of its own", func(ctx SpecContext) {
		record(ctx, 101, 104)
		r.open(ctx, 0)
		r.write(ctx, 9)
		Expect(r.w.Sync(ctx)).To(Succeed())
		before := all(ctx)
		Expect(r.db.DeleteTimeRange(
			ctx, []cesium.ChannelKey{r.fast}, nil, secondTimes(0, 3, 5, 102)...,
		)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("holds newer data from ")),
		))
		Expect(all(ctx)).To(Equal(before))
		Expect(r.db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{r.fast},
			nil,
			secondTimes(0, 3, 5, 50, 101, 102)...,
		)).To(Succeed())
		Expect(all(ctx)[1]).To(Equal([]int{3, 4, 8, 102, 103}))
		Expect(r.w.Close(ctx)).To(Succeed())
	})

	// marker holds the bytes of the Tombstone of tr in the log.
	marker := func(tr telem.TimeRange) []byte {
		return binary.LittleEndian.AppendUint64(
			binary.LittleEndian.AppendUint64(nil, uint64(tr.Start)), uint64(tr.End),
		)
	}

	It("Should keep a writer out of each of them until they are gone, and let one "+
		"between them open", func(ctx SpecContext) {
		record(ctx, 0, 10)
		record(ctx, 100, 110)
		times := secondTimes(2, 60, 70, 105)
		hold.hold(marker(times[1]))
		DeferCleanup(hold.unhold)
		deleted := make(chan error, 1)
		go func() { deleted <- r.db.DeleteTimeRange(ctx, r.keys(), nil, times...) }()
		Eventually(hold.waiting).Should(Receive())
		Expect(bounded(ctx, 65).Close(ctx)).To(Succeed())
		opened := make(chan *cesium.Writer, 1)
		go func() {
			defer GinkgoRecover()
			opened <- bounded(ctx, 40)
		}()
		Consistently(opened, 100*time.Millisecond).ShouldNot(Receive())
		hold.unhold()
		Eventually(deleted).Should(Receive(Succeed()))
		var w *cesium.Writer
		Eventually(opened).Should(Receive(&w))
		Expect(w.Close(ctx)).To(Succeed())
	})

	Describe("With more of them than one log entry takes", func() {
		const older = 50
		var (
			inEntry int
			times   []telem.TimeRange
		)
		BeforeEach(func() {
			opts = []cesium.Option{cesium.WithLogDeleteReserve(log.MinDeleteReserve)}
			inEntry = log.Tombstones(log.MinDeleteReserve / 2)
			times = make([]telem.TimeRange, older+inEntry)
			for i := range times {
				times[i] = telem.NewRangeSeconds(2*i+10, 2*i+11)
			}
		})
		JustBeforeEach(func(ctx SpecContext) { record(ctx, 10, 2*len(times)+10) })

		It("Should take all of them", func(ctx SpecContext) {
			left := outside(all(ctx), times)[1]
			Expect(r.db.DeleteTimeRange(
				ctx, []cesium.ChannelKey{r.fast}, nil, times...,
			)).To(Succeed())
			Expect(all(ctx)[1]).To(Equal(left))
			Expect(changed()).To(HaveLen(len(times)))
		})

		It("Should keep and report what the entries before a refused one took", func(
			ctx SpecContext,
		) {
			w := bounded(ctx, 2)
			left := outside(all(ctx), times[older:])[1]
			at := 2 * telem.SecondTS
			Expect(r.db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{r.fast},
				nil,
				append(secondTimes(1, 3), times...)...,
			)).To(matchHeld(r.fast, at.Range(at+1)))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(all(ctx)[1]).To(Equal(left))
			Expect(changed()).To(HaveLen(inEntry))
		})

		It("Should report what an entry took before the next one ends", func(
			ctx SpecContext,
		) {
			hold.hold(marker(times[0]))
			DeferCleanup(hold.unhold)
			deleted := make(chan error, 1)
			go func() {
				deleted <- r.db.DeleteTimeRange(
					ctx, []cesium.ChannelKey{r.fast}, nil, times...,
				)
			}()
			Eventually(hold.waiting).Should(Receive())
			Expect(changed()).To(HaveLen(inEntry))
			hold.unhold()
			Eventually(deleted).Should(Receive(Succeed()))
			Expect(changed()).To(HaveLen(len(times)))
		})

		It("Should stop after an entry once the context ends", func(ctx SpecContext) {
			left := outside(all(ctx), times[older:])[1]
			hold.hold(marker(times[len(times)-1]))
			DeferCleanup(hold.unhold)
			ended, cancel := context.WithCancel(ctx)
			defer cancel()
			deleted := make(chan error, 1)
			go func() {
				deleted <- r.db.DeleteTimeRange(
					ended, []cesium.ChannelKey{r.fast}, nil, times...,
				)
			}()
			Eventually(hold.waiting).Should(Receive())
			cancel()
			hold.unhold()
			Eventually(deleted).Should(Receive(MatchError(context.Canceled)))
			Expect(all(ctx)[1]).To(Equal(left))
			Expect(changed()).To(HaveLen(inEntry))
		})
	})
})

var _ = Describe("Check: a delete of many time ranges", func() {
	It(
		"Should leave all or none of their samples after a crash at each disk call",
		func(
			ctx SpecContext,
		) {
			disk := MustSucceed(fault.New(fault.Config{}))
			im := &partDelImages{disk: disk}
			r := newLiveRecording(mustOpenDBOnFS(ctx, &partDelFS{FS: disk, im: im}))
			r.open(ctx, 0)
			r.write(ctx, 15)
			Expect(r.w.Close(ctx)).To(Succeed())
			full := r.read(ctx, r.db, telem.TimeRangeMax)
			times := secondTimes(1, 3, 4, 6, 7, 11)
			im.set(true, false)
			Expect(r.db.DeleteTimeRange(ctx, r.keys(), nil, times...)).To(Succeed())
			im.set(true, true)
			Expect(r.db.DeleteTimeRange(ctx, r.keys(), nil, secondTimes(90, 91)...)).
				To(Succeed())
			im.set(false, true)
			Expect(im.err).ToNot(HaveOccurred())
			Expect(im.list).ToNot(BeEmpty())
			cut := outside(full, times)
			for i, image := range im.list {
				for _, crashed := range []*fault.FS{image.strict, image.lossy} {
					By(fmt.Sprintf("image %d, lossy %t", i, crashed == image.lossy))
					db := openDBOnFS(ctx, crashed)
					stop := StartRun(db.Run)
					got := r.read(ctx, db, telem.TimeRangeMax)
					if image.acked {
						Expect(got).To(Equal(cut))
					} else {
						Expect(got).To(BeElementOf(cut, full))
					}
					r.expectAligned(ctx, db, got)
					stop()
					Expect(db.Close(ctx)).To(Succeed())
				}
				im.list[i] = partDelImage{}
			}
		},
	)

	It("Should leave what a delete of each of them alone leaves", func(
		ctx SpecContext,
	) {
		for trial := range uint64(60) {
			var (
				one, each = newLiveRecording(mustOpenDBOnFS(ctx, xfs.NewMem())),
					newLiveRecording(mustOpenDBOnFS(ctx, xfs.NewMem()))
				errOne, errEach error
				reads           [2][4][]int
			)
			for i, r := range []*liveRecording{one, each} {
				// Both databases take the same steps.
				rng := rand.New(rand.NewPCG(trial, 1))
				at := 0
				for range 1 + rng.IntN(4) {
					at += rng.IntN(12)
					if r.w != nil {
						Expect(r.w.Close(ctx)).To(Succeed())
					}
					r.open(ctx, at)
					for range 1 + rng.IntN(4) {
						n := 1 + rng.IntN(9)
						r.write(ctx, n)
						at += n
						if rng.IntN(2) == 0 {
							Expect(r.w.Sync(ctx)).To(Succeed())
						}
					}
				}
				if rng.IntN(2) == 0 {
					Expect(r.w.Close(ctx)).To(Succeed())
				}
				bounds := make([]int, 0, 16)
				for edge := rng.IntN(5); edge < at+5 && len(bounds) < 16; {
					bounds = append(bounds, edge)
					edge += 1 + rng.IntN(6)
				}
				times := secondTimes(bounds[:len(bounds)/2*2]...)
				keys := r.keys()[rng.IntN(4):]
				if i == 0 {
					errOne = r.db.DeleteTimeRange(ctx, keys, nil, times...)
				} else {
					for _, tr := range slices.Backward(times) {
						if errEach == nil {
							errEach = r.db.DeleteTimeRange(ctx, keys, nil, tr)
						}
					}
				}
				reads[i] = r.read(ctx, r.db, telem.TimeRangeMax)
				r.expectAligned(ctx, r.db, reads[i])
			}
			By(fmt.Sprintf("trial %d", trial))
			if errEach == nil {
				Expect(errOne).ToNot(HaveOccurred())
				Expect(reads[0]).To(Equal(reads[1]))
			} else {
				Expect(errOne).To(MatchError(ContainSubstring("cannot delete")))
			}
		}
	})
})
