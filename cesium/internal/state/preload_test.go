// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state_test

import (
	"context"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Preloads", func() {
	var (
		a *appended
		s *state.State
		// five and six are the records of segment 2 of clock 5 and of segment 3 of key
		// 6, which part 7 of head 5 holds.
		five, six state.Segment
		// records holds the records that Preload gives for each key, and loads the
		// needs of each call of it.
		records map[uint32][]state.Segment
		loads   []state.Needs
		// after runs once, after the next Preload and before the step that uses it.
		after func()
		// failed is the error of each Preload.
		failed error
		// load is a Preload that gives records and failed.
		load func([]state.Preload, state.Needs) ([]state.Preload, error)
	)
	// parted hands s the tags of five and six, and the range of keys 5 and 6 in part 7,
	// as those of the head of generation.
	parted := func(generation uint64) {
		GinkgoHelper()
		Expect(s.Parted(
			generation,
			[]state.Tag{{Part: 7, Segment: five}, {Part: 7, Segment: six}},
			[]state.PartRange{
				{Key: 5, Oldest: 7, Newest: 7},
				{Key: 6, Oldest: 7, Newest: 7},
			},
			[]state.Part{{ID: 7}},
			func(uint64) {},
		)).To(Succeed())
		MustSucceed(s.Snapshot())
	}
	// open opens a state of sample(edits...) with segment 3 sealed, whose steps use
	// preload.
	open := func(
		preload func([]state.Preload, state.Needs) ([]state.Preload, error),
		edits ...func(*draft),
	) {
		GinkgoHelper()
		a = &appended{}
		cfg := config(a)
		cfg.Preload = preload
		s = MustSucceed(state.Open(cfg, sample(edits...)))
		Expect(s.Replay(10, []log.Record{
			&log.Seal{Segment: 3, Length: 12, TailCRC: 3},
		})).To(Succeed())
		a.s, a.seq = s, 10
		run(s)
		MustSucceed(s.Snapshot())
		five, six = segments(sample().Channels[0])[0], segments(s.Channel(6))[0]
		parted(5)
	}
	BeforeEach(func() {
		records, loads = map[uint32][]state.Segment{}, nil
		after, failed = nil, nil
		load = func(pre []state.Preload, needs state.Needs) ([]state.Preload, error) {
			needs.Keys = slices.Clone(needs.Keys)
			loads = append(loads, needs)
			pre = pre[:0]
			for _, key := range needs.Keys {
				ch := s.Channel(key)
				pre = append(pre, state.Preload{
					Key: key, Parts: ch.Parts, Kills: ch.Kills, Segments: records[key],
				})
			}
			if after != nil {
				f := after
				after = nil
				f()
			}
			return pre, failed
		}
		open(load)
	})
	// kill cuts the sample at 20 out of key 6, which kills the record six.
	kill := func() {
		GinkgoHelper()
		Expect(a.durable([]log.Record{&log.Tombstone{
			Key: 6, Start: 15, End: 25, Left: cutOf(1, 10), Right: cutOf(2, 30),
		}})).To(Succeed())
		MustSucceed(s.Snapshot())
		records[6] = nil
	}
	// needs returns the Needs of keys at stamp 20 alone, the stamp of each commit.
	needs := func(keys ...uint32) state.Needs {
		return state.Needs{Keys: keys, First: 20, Last: 20}
	}
	// writer writes key 6 from start against the stored stamps of clock 5.
	writer := func(start int64) state.WriterConfig {
		return state.WriterConfig{
			Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
			Clock: 5,
			Start: telem.TimeStamp(start),
		}
	}
	// inside matches the refusal of a claim that starts inside five or six.
	inside := SatisfyAll(
		conflict(),
		MatchError(ContainSubstring("inside its stored data from 10 to 30")),
	)

	It("Should take the records of the segments that parts hold from the preload "+
		"alone", func() {
		records[6] = []state.Segment{six}
		Expect(s.OpenWriter(context.Background(), writer(20))).Error().To(inside)
		records[6] = nil
		w := MustSucceed(s.OpenWriter(context.Background(), writer(20)))
		Expect(w.Close()).To(Succeed())
		Expect(loads).To(HaveExactElements(needs(6), needs(6)))
	})

	It("Should check the records that parts hold before ClaimFree claims a key",
		func(ctx SpecContext) {
			holder := MustSucceed(s.OpenWriter(ctx, writer(31)))
			cfg := writer(20)
			cfg.Inheriting = true
			w := MustSucceed(s.OpenWriter(ctx, cfg))
			DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
			Expect(holder.Close()).To(Succeed())
			records[6] = []state.Segment{six}
			Expect(w.ClaimFree(ctx, []uint32{6})).Error().To(inside)
			records[6] = nil
			Expect(w.ClaimFree(ctx, []uint32{6})).To(Equal([]uint32{6}))
		},
	)

	It("Should load nothing for a step after the last stamp of a key", func() {
		w := MustSucceed(s.OpenWriter(context.Background(), writer(31)))
		Expect(w.Close()).To(Succeed())
		Expect(loads).To(BeEmpty())
	})

	It("Should refuse a step over a key that parts hold with no Preload", func() {
		open(nil)
		Expect(s.OpenWriter(context.Background(), writer(20))).Error().To(SatisfyAll(
			refused(),
			MatchError(ContainSubstring("no preload of key 6, which parts hold")),
		))
	})

	It("Should return the error of a Preload", func() {
		failed = errors.New("part read failed")
		Expect(s.OpenWriter(context.Background(), writer(20))).Error().
			To(MatchError(failed))
		Expect(s.BeginDelete([]uint32{6}, s.Drops(), 15, 25)).Error().
			To(MatchError(failed))
	})

	It("Should load again when the parts of a key change during a load", func() {
		records[6] = []state.Segment{six}
		after = func() { parted(6); records[6] = nil }
		w := MustSucceed(s.OpenWriter(context.Background(), writer(20)))
		Expect(w.Close()).To(Succeed())
		Expect(loads).To(HaveLen(2))
	})

	It("Should load again when the kills of a key change during a load", func() {
		records[6] = []state.Segment{six}
		after = kill
		w := MustSucceed(s.OpenWriter(context.Background(), writer(20)))
		Expect(w.Close()).To(Succeed())
		Expect(loads).To(HaveLen(2))
	})

	It("Should commit against the stamps of a clock that only a part holds", func() {
		open(load, func(d *draft) { d.five = d.five[1:] })
		kill()
		records[5] = []state.Segment{five}
		w := MustSucceed(s.OpenWriter(context.Background(), writer(5)))
		id := MustSucceed(w.NewSegment(6))
		Expect(
			w.Commit(nil, commit(1, 1, 1, 20, 20, slot(id, 8))),
		).Error().
			To(Succeed())
		Expect(w.Close()).To(Succeed())
	})

	It("Should find the ends of a delete in the preloaded records", func() {
		records[6] = []state.Segment{six}
		after = func() { parted(6) }
		d := MustSucceed(s.BeginDelete([]uint32{6}, s.Drops(), 15, 25))
		whole := state.Needs{Keys: []uint32{6}, First: 15, Last: 24}
		Expect(loads).To(HaveExactElements(whole, whole))
		Expect(d.Ends).To(HaveLen(1))
		Expect(d.Ends[0].Left.Segment.ID).To(Equal(uint64(3)))
		Expect(d.Ends[0].Right.Segment.ID).To(Equal(uint64(3)))
		Expect(d.Release()).To(Succeed())
		records[6] = nil
		d = MustSucceed(s.BeginDelete([]uint32{6}, s.Drops(), 15, 25))
		Expect(d.Ends).To(BeEmpty())
		Expect(d.Release()).To(Succeed())
	})

	It("Should refuse a writer that starts inside preloaded records before it "+
		"checks the claims on its key", func() {
		ctx := context.Background()
		held := MustSucceed(s.OpenWriter(ctx, writer(40)))
		DeferCleanup(func() { Expect(held.Close()).To(Succeed()) })
		records[5], records[6] = []state.Segment{five}, []state.Segment{six}
		Expect(s.OpenWriter(ctx, writer(15))).Error().To(inside)
	})

	Describe("Open writers", func() {
		var (
			w  *state.Writer
			id uint64
		)
		BeforeEach(func() {
			w = MustSucceed(s.OpenWriter(context.Background(), writer(5)))
			DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
			id = MustSucceed(w.NewSegment(6))
			records[5], records[6] = []state.Segment{five}, []state.Segment{six}
			loads = nil
		})
		// inner is a commit of one sample on the inner stamp of the pointer of clock 5.
		inner := func() *log.Commit { return commit(1, 1, 1, 20, 20, slot(id, 8)) }

		It("Should refuse a commit that overlaps a preloaded record", func() {
			Expect(w.Commit(nil, inner())).Error().To(SatisfyAll(
				conflict(),
				MatchError(ContainSubstring("overlaps its stored data from 10 to 30")),
			))
			kill()
			after = func() { parted(6) }
			Expect(w.Commit(nil, inner())).Error().To(Succeed())
			Expect(loads).To(HaveExactElements(
				needs(5, 6), needs(5, 6), needs(5, 6),
			))
		})

		It("Should load every key of a commit again when the records of one change",
			func() {
				after = kill
				Expect(w.Commit(nil, inner())).Error().To(Succeed())
				Expect(loads).To(HaveExactElements(needs(5, 6), needs(5, 6)))
			})

		It("Should load from the first stamp to the last of every record of a commit",
			func() {
				kill()
				Expect(w.Commit(
					nil,
					inner(),
					commit(1, 2, 0, 40, 40, slot(id, 16)),
				)).Error().To(Succeed())
				Expect(loads).To(HaveExactElements(
					state.Needs{Keys: []uint32{5, 6}, First: 20, Last: 40},
				))
			})

		It("Should check a stretch across two preloaded clock segments", func() {
			kill()
			left, right := five, five
			left.ID = 7
			left.Pointers = state.NewPointers(pointer(1, 0, 10, 10, 0, 8, 1))
			right.Pointers = state.NewPointers(pointer(1, 1, 20, 30, 0, 16, 2))
			cfg := writer(5)
			cfg.Keys[0].Key = 42
			data := MustSucceed(s.OpenWriter(context.Background(), cfg))
			DeferCleanup(func() { Expect(data.Close()).To(Succeed()) })
			seg := MustSucceed(data.NewSegment(42))
			rec := commit(3, 1, 0, 10, 30, slot(seg, 12))
			records[5] = []state.Segment{left}
			Expect(data.Commit(nil, rec)).Error().To(MatchError(index.ErrDiscontinuous))
			records[5] = []state.Segment{right, left}
			Expect(data.Commit(nil, rec)).Error().To(Succeed())
		})

		It("Should take the stamps of a clock that parts hold from a preload", func() {
			kill()
			records[5] = nil
			Expect(w.Commit(nil, inner())).Error().To(SatisfyAll(
				MatchError(index.ErrDiscontinuous),
				MatchError(ContainSubstring("finds no stored stamps of clock 5")),
			))
			records[5] = []state.Segment{five}
			Expect(w.Commit(nil, inner())).Error().To(Succeed())
		})

		It("Should check the take of a clock against its preloaded records", func() {
			ctx := context.Background()
			Expect(w.TakeClock(ctx, 20, 4)).To(inside)
			records[5] = nil
			parted(6)
			after = func() { parted(7) }
			Expect(w.TakeClock(ctx, 20, 4)).To(Succeed())
			Expect(loads).To(HaveExactElements(
				needs(5), needs(5), needs(5),
			))
		})
	})

	It(
		"Should load again when a record of a commit falls outside the last load, after "+
			"a claim that stopped the step before that record goes away",
		func(ctx SpecContext) {
			kill()
			bounded := func(start int64) state.WriterConfig {
				cfg := writer(start)
				cfg.Bounded = true
				return cfg
			}
			w := MustSucceed(s.OpenWriter(ctx, bounded(5)))
			DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
			id := MustSucceed(w.NewSegment(6))
			other := MustSucceed(s.OpenWriter(ctx, bounded(40)))
			records[5], loads = []state.Segment{five}, nil
			after = func() { Expect(other.Close()).To(Succeed()) }
			Expect(w.Commit(
				nil,
				commit(1, 1, 1, 20, 20, slot(id, 8)),
				commit(1, 2, 0, 40, 40, slot(id, 16)),
			)).Error().To(Succeed())
			Expect(loads).To(HaveExactElements(
				needs(5, 6),
				state.Needs{Keys: []uint32{5, 6}, First: 20, Last: 40},
			))
		},
	)

	It("Should check both keys again before handing their claims to a writer",
		func(ctx SpecContext) {
			w := MustSucceed(s.OpenWriter(ctx, clockWriter(5, false, 5, 6)))
			DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
			cfg := clockWriter(20, false, 5, 6)
			cfg.Inheriting = true
			to := MustSucceed(s.OpenWriter(ctx, cfg))
			DeferCleanup(func() { Expect(to.Close()).To(Succeed()) })
			loads = nil
			records[6] = []state.Segment{six}
			Expect(w.HandTo(ctx, to, []uint32{5, 6})).Error().To(inside)
			Expect(w.Unclaimed(6)).To(Succeed())
			records[6] = nil
			parted(6)
			after = func() { parted(7) }
			Expect(w.HandTo(ctx, to, []uint32{5, 6})).To(BeTrue())
			Expect(to.Unclaimed(5)).To(Succeed())
			Expect(to.Unclaimed(6)).To(Succeed())
			both := needs(5, 6)
			Expect(loads).To(HaveExactElements(both, both, both))
		})
})
