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
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: channels that come late to a read", func() {
	const (
		idx  = cesium.ChannelKey(1)
		a    = cesium.ChannelKey(2)
		b    = cesium.ChannelKey(3)
		idx2 = cesium.ChannelKey(4)
		c    = cesium.ChannelKey(5)
		d    = cesium.ChannelKey(6)
	)
	open := func(
		ctx context.Context,
		db *cesium.DB,
		start telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		types := make(map[cesium.ChannelKey]telem.DataType, len(keys))
		for _, key := range keys {
			types[key] = telem.Int64T
		}
		types[keys[0]] = telem.TimestampT
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    keys[0],
			Types:    types,
			Start:    start * telem.SecondTS,
		}))
	}
	// commit writes two samples from the second at to each key, and commits them once.
	// The value of a sample is its second.
	commit := func(
		ctx context.Context,
		w *cesium.Writer,
		at int64,
		keys ...cesium.ChannelKey,
	) error {
		series := make([]telem.Series, len(keys))
		series[0] = telem.NewSeriesSecondsTSV(
			telem.TimeStamp(at),
			telem.TimeStamp(at+1),
		)
		for i := range series[1:] {
			series[i+1] = telem.NewSeriesV(at, at+1)
		}
		if _, _, err := w.Write(ctx, telem.MultiFrame(keys, series), nil); err != nil {
			return err
		}
		_, _, err := w.Commit(ctx, nil)
		return err
	}
	// last returns the end of the alignments of key in fr, or 0 when fr has none.
	last := func(fr cesium.Frame, key cesium.ChannelKey) telem.Alignment {
		var end telem.Alignment
		for _, s := range fr.Get(key).Series {
			end = max(end, s.AlignmentBounds().Upper)
		}
		return end
	}
	values := func(fr cesium.Frame, key cesium.ChannelKey) []int64 {
		got := fr.Get(key)
		out := make([]int64, 0, got.Len())
		for _, s := range got.Series {
			out = append(out, s.Unmarshal[int64]()...)
		}
		slices.Sort(out)
		return out
	}
	// placed returns the sample of key at each alignment in fr. A frame can hold a
	// stamp twice, when a longer series of stamps comes after a shorter one.
	placed := func(fr cesium.Frame, key cesium.ChannelKey) map[telem.Alignment]int64 {
		GinkgoHelper()
		out := make(map[telem.Alignment]int64)
		for _, s := range fr.Get(key).Series {
			for i, v := range s.Unmarshal[int64]() {
				at := s.Alignment.AddSamples(uint32(i))
				if held, ok := out[at]; ok {
					Expect(v).To(Equal(held), "key %d at %v", key, at)
				}
				out[at] = v
			}
		}
		return out
	}
	// readAll seeks to an end of the bounds and reads all of them.
	readAll := func(
		ctx context.Context,
		iter *cesium.Iterator,
		span telem.TimeSpan,
		backward bool,
	) cesium.Frame {
		GinkgoHelper()
		if backward {
			if iter.SeekLast(ctx) {
				iter.Prev(ctx, span)
			}
		} else if iter.SeekFirst(ctx) {
			iter.Next(ctx, span)
		}
		Expect(iter.Error()).To(Succeed())
		return iter.Value()
	}

	DescribeTable("Should give each frame one state of two channels that every commit "+
		"writes together",
		func(ctx SpecContext, early []cesium.ChannelKey, apart, backward bool) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			at := int64(10)
			if len(early) > 0 {
				w := open(ctx, db, telem.TimeStamp(at), early...)
				Expect(commit(ctx, w, at, early...)).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
				at += 2
			}
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{a, b},
				Bounds:   telem.TimeRangeMax,
			}))
			if apart {
				w := open(ctx, db, telem.TimeStamp(at), idx, a)
				Expect(commit(ctx, w, at, idx, a)).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
				at += 2
				readAll(ctx, iter, telem.TimeSpanMax, backward)
			}
			w := open(ctx, db, telem.TimeStamp(at), idx, a, b)
			Expect(commit(ctx, w, at, idx, a, b)).To(Succeed())
			at += 2
			stop, done := make(chan struct{}), make(chan error, 1)
			go func() {
				for {
					select {
					case <-stop:
						done <- nil
						return
					default:
					}
					if err := commit(ctx, w, at, idx, a, b); err != nil {
						done <- err
						return
					}
					at += 2
				}
			}()
			torn, frames := 0, 0
			for end := time.Now().Add(2 * time.Second); time.Now().Before(end); {
				fr := readAll(ctx, iter, telem.TimeSpanMax, backward)
				frames++
				if last(fr, a) != last(fr, b) {
					torn++
				}
			}
			close(stop)
			Eventually(done).Should(Receive(Succeed()))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(iter.Close()).To(Succeed())
			Expect(frames).To(BeNumerically(">", 10))
			Expect(torn).To(BeZero(), "of %d frames", frames)
		},
		Entry("both before the open", []cesium.ChannelKey{idx, a, b}, false, false),
		Entry("both late at one step", nil, false, false),
		Entry("both late at one step, read backward", nil, false, true),
		Entry("late at two steps", nil, true, false),
		Entry("late at two steps, read backward", nil, true, true),
		Entry("one late on a clock that the open holds",
			[]cesium.ChannelKey{idx, a}, false, false),
		Entry("one late on a clock that the open holds, read backward",
			[]cesium.ChannelKey{idx, a}, false, true),
	)

	DescribeTable("Should read the same samples as a new iterator at each step",
		func(ctx SpecContext, seed uint64) {
			rng := rand.New(rand.NewPCG(seed, 1))
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			channels := []cesium.ChannelKey{a, c, b, d, idx}
			cfg := cesium.IteratorConfig{Channels: channels, Bounds: telem.TimeRangeMax}
			iter := MustSucceed(db.OpenIterator(cfg))
			groups := [][]cesium.ChannelKey{{idx, a, b}, {idx2, c, d}}
			at := int64(10)
			for range 60 {
				switch g := groups[rng.IntN(2)]; rng.IntN(5) {
				case 0, 1, 2:
					// A write of one or both data keys, so a key can come at any step.
					keys := slices.Clone(g)
					if n := rng.IntN(3); n > 0 {
						keys = slices.Delete(keys, n, n+1)
					}
					w := open(ctx, db, telem.TimeStamp(at), keys...)
					Expect(commit(ctx, w, at, keys...)).To(Succeed())
					Expect(w.Close(ctx)).To(Succeed())
					at += 2 + rng.Int64N(3)
				case 3:
					start := telem.TimeStamp(10 + rng.Int64N(at-9))
					end := start + 1 + telem.TimeStamp(rng.IntN(4))
					Expect(db.DeleteTimeRange(
						ctx,
						g[1+rng.IntN(2):],
						nil,
						(start * telem.SecondTS).Range(end*telem.SecondTS),
					)).To(Succeed())
				case 4:
					start := telem.TimeStamp(rng.Int64N(at)) * telem.SecondTS
					cfg.Bounds = start.Range(
						start + telem.TimeStamp(1+rng.Int64N(at))*telem.SecondTS,
					)
					if rng.IntN(2) == 0 {
						cfg.Bounds = telem.TimeRangeMax
					}
					iter.SetBounds(cfg.Bounds)
				}
				// A step with no read leaves channels that come at the same take.
				if rng.IntN(3) == 0 {
					continue
				}
				backward := rng.IntN(2) == 0
				span := []telem.TimeSpan{telem.TimeSpanMax, cesium.AutoSpan}[rng.IntN(2)]
				got := readAll(ctx, iter, span, backward)
				fresh := MustSucceed(db.OpenIterator(cfg))
				want := readAll(ctx, fresh, span, backward)
				for _, key := range channels {
					Expect(values(got, key)).To(Equal(values(want, key)), "key %d", key)
				}
				Expect(fresh.Close()).To(Succeed())
			}
			Expect(iter.Close()).To(Succeed())
		},
		func() []TableEntry {
			entries := make([]TableEntry, 0, 20)
			for seed := range uint64(20) {
				entries = append(entries, Entry(nil, seed))
			}
			return entries
		}(),
	)

	DescribeTable("Should read the samples and stamps that a new iterator reads when "+
		"late channels move between clocks",
		func(ctx SpecContext, seed uint64) {
			rng := rand.New(rand.NewPCG(seed, 2))
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			clocks := make([]cesium.ChannelKey, 3+8*(seed%2))
			for i := range clocks {
				clocks[i] = cesium.ChannelKey(100 + i)
			}
			data := []cesium.ChannelKey{a, b, c, d}
			cfg := cesium.IteratorConfig{
				Channels: append(slices.Clone(data), clocks[1]),
				Timed:    data,
				Bounds:   telem.TimeRangeMax,
			}
			iter := MustSucceed(db.OpenIterator(cfg))
			// A clock in Channels adds no stamps to a frame, so only a read of the data
			// keys alone holds the stamp of each sample.
			bareCfg := cfg
			bareCfg.Channels = data
			bare := MustSucceed(db.OpenIterator(bareCfg))
			// clockOf is the clock of the sample at each second.
			clockOf := make(map[int64]cesium.ChannelKey)
			at := int64(10)
			for range 60 {
				keys := []cesium.ChannelKey{clocks[rng.IntN(len(clocks))]}
				for _, key := range data {
					if rng.IntN(3) == 0 {
						keys = append(keys, key)
					}
				}
				w := open(ctx, db, telem.TimeStamp(at), keys...)
				for range 1 + rng.IntN(3) {
					Expect(commit(ctx, w, at, keys...)).To(Succeed())
					clockOf[at], clockOf[at+1] = keys[0], keys[0]
					at += 2
				}
				Expect(w.Close(ctx)).To(Succeed())
				at += rng.Int64N(3)
				if len(keys) > 1 && rng.IntN(3) == 0 {
					start := telem.TimeStamp(10 + rng.Int64N(at-9))
					Expect(db.DeleteTimeRange(
						ctx,
						keys[len(keys)-1:],
						nil,
						(start * telem.SecondTS).Range((start+2)*telem.SecondTS),
					)).To(Succeed())
				}
				// The edges of the read cut segments, so it looks stamps up on each
				// clock.
				from := telem.TimeStamp(9+rng.Int64N(at-8)) * telem.SecondTS
				span := telem.TimeSpan(1+rng.Int64N(at)) * telem.Second
				backward := rng.IntN(2) == 0
				step := func(it *cesium.Iterator) cesium.Frame {
					GinkgoHelper()
					if backward {
						if it.SeekLE(ctx, from) {
							it.Prev(ctx, span)
						}
					} else if it.SeekGE(ctx, from) {
						it.Next(ctx, span)
					}
					Expect(it.Error()).To(Succeed())
					return it.Value()
				}
				// compare compares a step of late with a step of a new iterator, and
				// checks that late gives the stamp of each sample, except on skip.
				compare := func(
					late *cesium.Iterator,
					cfg cesium.IteratorConfig,
					skip cesium.ChannelKey,
				) {
					GinkgoHelper()
					fresh := MustSucceed(db.OpenIterator(cfg))
					got, want := step(late), step(fresh)
					stamps := make(map[telem.Alignment][]int64)
					for _, key := range clocks {
						held := placed(got, key)
						Expect(held).To(Equal(placed(want, key)), "clock %d", key)
						for at, stamp := range held {
							stamps[at] = append(stamps[at], stamp)
						}
					}
					// The value of a sample is the second of its stamp.
					for _, key := range data {
						Expect(values(got, key)).To(
							Equal(values(want, key)), "key %d", key,
						)
						for at, v := range placed(got, key) {
							if clockOf[v] == skip {
								continue
							}
							Expect(stamps[at]).To(
								ContainElement(v*int64(telem.Second)),
								"the stamp of key %d at %v, on clock %d",
								key, at, clockOf[v],
							)
						}
					}
					Expect(fresh.Close()).To(Succeed())
				}
				compare(iter, cfg, clocks[1])
				compare(bare, bareCfg, 0)
			}
			Expect(bare.Close()).To(Succeed())
			Expect(iter.Close()).To(Succeed())
		},
		func() []TableEntry {
			entries := make([]TableEntry, 0, 40)
			for seed := range uint64(40) {
				entries = append(entries, Entry(nil, seed))
			}
			return entries
		}(),
	)

	It("Should fail each later step once a Delete takes a channel that came late", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem())
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{a, b},
			Bounds:   telem.TimeRangeMax,
		}))
		w := open(ctx, db, 10, idx, a, b)
		Expect(commit(ctx, w, 10, idx, a, b)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		fr := readAll(ctx, iter, telem.TimeSpanMax, false)
		Expect(values(fr, a)).To(Equal([]int64{10, 11}))
		Expect(values(fr, b)).To(Equal([]int64{10, 11}))
		Expect(db.Delete([]cesium.ChannelKey{a})).To(Succeed())
		Expect(iter.SeekFirst(ctx)).To(BeFalse())
		Expect(iter.Error()).To(MatchError(cesium.ErrChannelNotFound))
		Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
	})
})
