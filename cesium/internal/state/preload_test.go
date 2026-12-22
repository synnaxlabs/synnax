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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium/internal/claim"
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
			nil,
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
		five.Part, six.Part = 7, 7
		parted(5)
	}
	BeforeEach(func() {
		records, loads = map[uint32][]state.Segment{}, nil
		after, failed = nil, nil
		load = func(pre []state.Preload, needs state.Needs) ([]state.Preload, error) {
			needs.Keys = slices.Clone(needs.Keys)
			needs.Users = slices.Clone(needs.Users)
			loads = append(loads, needs)
			if len(loads) > 8 {
				return nil, errors.New("the step never takes its preload")
			}
			pre = pre[:0]
			for _, key := range needs.Keys {
				ch := s.Channel(key)
				l := state.Preload{
					Key: key, Parts: ch.Parts, Kills: ch.Kills, Segments: records[key],
				}
				if slices.Contains(needs.Users, key) {
					l.UserParts = s.Parts()
				}
				pre = append(pre, l)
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
	// remove logs t, a Tombstone of key 6, through a delete. It leaves loads as it is.
	remove := func(t *log.Tombstone) {
		GinkgoHelper()
		before := loads
		deleteRange(s, t)
		loads = before
	}
	// kill cuts the sample at 20 out of key 6, which kills the record six.
	kill := func() {
		GinkgoHelper()
		records[6] = []state.Segment{six}
		remove(&log.Tombstone{
			Key: 6, Start: 15, End: 25, Left: cutOf(1, 10), Right: cutOf(2, 30),
		})
		records[6] = nil
	}
	// needs returns the Needs of keys at stamp alone.
	needs := func(stamp telem.TimeStamp, keys ...uint32) state.Needs {
		return state.Needs{Keys: keys, First: stamp, Last: stamp}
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
		Expect(loads).To(HaveExactElements(needs(20, 6), needs(20, 6)))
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
		records[5] = []state.Segment{five}
		w := MustSucceed(s.OpenWriter(context.Background(), writer(5)))
		id := MustSucceed(w.NewSegment(6))
		Expect(
			w.Commit(nil, commit(1, 1, 1, 20, 20, slot(id, 8))),
		).Error().
			To(Succeed())
		Expect(w.Close()).To(Succeed())
	})

	It("Should delete an unwritten clock without loading unrelated parts", func() {
		open(func([]state.Preload, state.Needs) ([]state.Preload, error) {
			return nil, errors.New("requested users of an unwritten clock")
		})
		w := MustSucceed(s.OpenWriter(context.Background(), clockWriter(1, false, 42)))
		Expect(w.Close()).To(Succeed())
		Expect(s.Channel(42)).To(BeNil())
		d := MustSucceed(s.BeginDelete([]uint32{42}, s.Drops(), 0, telem.TimeStampMax))
		Expect(d.Ends).To(BeEmpty())
		Expect(d.Release()).To(Succeed())
	})

	It("Should find the ends of a delete in the preloaded records", func() {
		records[6] = []state.Segment{six}
		after = func() { parted(6) }
		d := MustSucceed(s.BeginDelete([]uint32{6}, s.Drops(), 15, 25))
		whole := state.Needs{
			Keys: []uint32{6}, Users: []uint32{6}, First: 15, Last: 24,
		}
		// The left end reaches from 10 to 30, so the stamps of its clock do too.
		edge := state.Needs{
			Keys: []uint32{5, 6}, Users: []uint32{6}, First: 10, Last: 30,
		}
		Expect(loads).To(HaveExactElements(whole, whole, edge))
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
				MatchError(state.ErrWriteConflict),
				MatchError(ContainSubstring("overlaps its stored data from 10 to 30")),
			))
			records[6] = nil
			parted(6)
			after = func() { parted(7) }
			Expect(w.Commit(nil, inner())).Error().To(Succeed())
			Expect(loads).To(HaveExactElements(
				needs(20, 5, 6), needs(20, 5, 6), needs(20, 5, 6),
			))
		})

		It("Should load every key of a commit again when the records of one change",
			func() {
				// The delete of segment 8 lies before the claim of the writer.
				open(load, func(d *draft) {
					d.six = append(d.six, state.Segment{
						ID: 8, Clock: 5, Version: 1, DataType: 4, Sealed: true,
						Length: 4, Pointers: state.NewPointers(
							pointer(5, 0, 2, 2, 0, 4, 1),
						),
					})
				})
				w := MustSucceed(s.OpenWriter(context.Background(), writer(5)))
				DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
				id = MustSucceed(w.NewSegment(6))
				loads = nil
				after = func() {
					records[6] = nil
					remove(&log.Tombstone{Key: 6, Start: 2, End: 3})
				}
				Expect(w.Commit(nil, inner())).Error().To(Succeed())
				Expect(loads).To(HaveExactElements(needs(20, 5, 6), needs(20, 5, 6)))
			})

		It("Should load from the first stamp to the last of every record of a commit",
			func() {
				records[6] = nil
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
			parted(6)
			Expect(data.Commit(nil, rec)).Error().To(Succeed())
		})

		It("Should take the stamps of a clock that parts hold from a preload", func() {
			records[5], records[6] = nil, nil
			Expect(w.Commit(nil, inner())).Error().To(SatisfyAll(
				MatchError(index.ErrDiscontinuous),
				MatchError(ContainSubstring("finds no stored stamps of clock 5")),
			))
			records[5] = []state.Segment{five}
			Expect(w.Commit(nil, inner())).Error().To(Succeed())
		})

		It("Should check the durable stamps of a clock against its preloaded records",
			func() {
				records[5] = nil
				Expect(w.StampsDurable(inner())).To(MatchError(
					ContainSubstring("clock 5 took back the stamps from 20 to 20"),
				))
				after = func() { parted(6); records[5] = []state.Segment{five} }
				Expect(w.StampsDurable(inner())).To(Succeed())
				Expect(loads).To(HaveExactElements(
					needs(20, 5), needs(20, 5), needs(20, 5),
				))
			})

		It("Should load the stamps of every commit, in any order", func() {
			later := commit(2, 2, 0, 40, 50, slot(id, 8))
			Expect(w.StampsDurable(later, inner())).To(Succeed())
			Expect(loads).To(HaveExactElements(
				state.Needs{Keys: []uint32{5}, First: 20, Last: 50},
			))
		})

		It("Should load again for a parked wait whose stamps a new head parts in part",
			func() {
				c := MustSucceed(
					s.OpenWriter(context.Background(), clockWriter(100, false, 5)),
				)
				DeferCleanup(func() { Expect(c.Close()).To(Succeed()) })
				first, number := MustSucceed(
					c.NewSegment(5),
				), MustSucceed(
					c.NewAlignment(),
				)
				early := commit(2, number, 0, 100, 110, slot(first, 16))
				Expect(c.Commit(nil, early)).Error().To(Succeed())
				seal := MustSucceed(c.Seal(5))
				Expect(a.durable(
					[]log.Record{create(first, 5, 5), early, &seal},
				)).To(Succeed())
				second := MustSucceed(c.NewSegment(5))
				late := commit(2, number, 2, 120, 130, slot(second, 16))
				Expect(c.Commit(nil, late)).Error().To(Succeed())
				both := commit(4, number, 0, 100, 130, slot(id, 16))
				Expect(w.Commit(nil, both)).Error().To(Succeed())
				loads = nil
				loaded := make(chan struct{})
				after = func() { close(loaded) }
				waited := make(chan error, 1)
				go func() { waited <- w.WaitStamps(context.Background(), both) }()
				Eventually(loaded).Should(BeClosed())
				Consistently(waited, 50*time.Millisecond).ShouldNot(Receive())
				// A wait that does not load again finds the stamps of first gone.
				five = segments(s.Channel(5))[1]
				Expect(five.ID).To(Equal(first))
				five.Part = 7
				records[5] = []state.Segment{five}
				parted(6)
				Expect(a.durable([]log.Record{create(second, 5, 5), late})).
					To(Succeed())
				Eventually(waited).Should(Receive(BeNil()))
				whole := state.Needs{Keys: []uint32{5}, First: 100, Last: 130}
				Expect(loads).To(HaveExactElements(whole, whole))
			})

		It("Should check the take of a clock against its preloaded records", func() {
			ctx := context.Background()
			Expect(w.TakeClock(ctx, 20, 4)).To(inside)
			records[5] = nil
			parted(6)
			after = func() { parted(7) }
			Expect(w.TakeClock(ctx, 20, 4)).To(Succeed())
			Expect(loads).To(HaveExactElements(
				needs(20, 5), needs(20, 5), needs(20, 5),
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
			after = func() {
				GinkgoHelper()
				Expect(other.Close()).To(Succeed())
			}
			Expect(w.Commit(
				nil,
				commit(1, 1, 1, 20, 20, slot(id, 8)),
				commit(1, 2, 0, 40, 40, slot(id, 16)),
			)).Error().To(Succeed())
			Expect(loads).To(HaveExactElements(
				state.Needs{Keys: []uint32{5, 6}, First: 20, Last: 20},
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
			both := needs(20, 5, 6)
			Expect(loads).To(HaveExactElements(both, both, both))
		})

	It("Should check the gap again after a switch before moving a claim",
		func(ctx SpecContext) {
			from := MustSucceed(s.OpenWriter(ctx, clockWriter(5, false, 5)))
			DeferCleanup(func() { Expect(from.Close()).To(Succeed()) })
			cfg := clockWriter(20, false, 5)
			cfg.Inheriting = true
			to := MustSucceed(s.OpenWriter(ctx, cfg))
			DeferCleanup(func() { Expect(to.Close()).To(Succeed()) })
			after = func() {
				records[5] = []state.Segment{{
					ID: 2, Part: 7, Pointers: state.NewPointers(
						pointer(1, 0, 10, 10, 0, 8, 1),
						pointer(1, 1, 30, 30, 8, 8, 1),
					),
				}}
				parted(6)
			}
			loads = nil
			Expect(from.HandTo(ctx, to, []uint32{5})).Error().To(SatisfyAll(
				conflict(),
				MatchError(ContainSubstring("inside its stored data from 11 to 30")),
			))
			Expect(from.Unclaimed(5)).To(Succeed())
			Expect(to.Unclaimed(5)).To(MatchError(claim.ErrHeld))
			Expect(loads).To(HaveLen(2))
		})

	Describe("MoveTo", func() {
		// moving claims keys 5 and 6 from 5 on clock 5.
		moving := func(ctx context.Context) *state.Writer {
			GinkgoHelper()
			return MustOpen(s.OpenWriter(ctx, clockWriter(5, false, 5, 6)))
		}
		// target opens an inheriting writer of keys from start on clock 9, as a pause
		// move does, after edit changes its config.
		target := func(
			ctx context.Context,
			start int64,
			edit func(*state.WriterConfig),
			keys ...uint32,
		) *state.Writer {
			GinkgoHelper()
			cfg := clockWriter(start, false, append([]uint32{9}, keys...)...)
			cfg.Inheriting = true
			if edit != nil {
				edit(&cfg)
			}
			return MustOpen(s.OpenWriter(ctx, cfg))
		}
		bounded := func(cfg *state.WriterConfig) { cfg.Bounded = true }

		DescribeTable("Should move nothing",
			func(
				ctx SpecContext,
				setup func(context.Context) (*state.Writer, *state.Writer),
				key uint32,
			) {
				from, to := setup(ctx)
				kept := to.Unclaimed(key)
				Expect(from.MoveTo(ctx, to, []uint32{key})).To(BeFalse())
				Expect(from.Unclaimed(key)).To(Succeed())
				if kept == nil {
					Expect(to.Unclaimed(key)).To(Succeed())
				} else {
					Expect(to.Unclaimed(key)).To(MatchError(kept))
				}
			},
			Entry("from a bounded writer",
				func(ctx context.Context) (*state.Writer, *state.Writer) {
					from := MustOpen(s.OpenWriter(ctx, clockWriter(5, true, 5, 6)))
					return from, target(ctx, 31, nil, 6)
				},
				uint32(6),
			),
			Entry("to a bounded writer",
				func(ctx context.Context) (*state.Writer, *state.Writer) {
					// A bounded writer cannot open on a key that another writer
					// claims, so the target claims only its clock.
					return moving(ctx), target(ctx, 31, bounded)
				},
				uint32(6),
			),
			Entry("of a key that the writer does not claim",
				func(ctx context.Context) (*state.Writer, *state.Writer) {
					from := MustOpen(s.OpenWriter(ctx, clockWriter(5, false, 5)))
					return from, target(ctx, 31, nil, 6)
				},
				uint32(6),
			),
			Entry("of the clock that the writer pins",
				func(ctx context.Context) (*state.Writer, *state.Writer) {
					from := MustOpen(s.OpenWriter(ctx, writer(31)))
					return from, target(ctx, 31, nil, 5)
				},
				uint32(5),
			),
			Entry("to a writer that pins the key",
				func(ctx context.Context) (*state.Writer, *state.Writer) {
					from := MustOpen(s.OpenWriter(ctx, clockWriter(5, false, 5)))
					return from, MustOpen(s.OpenWriter(ctx, writer(31)))
				},
				uint32(5),
			),
		)

		DescribeTable("Should refuse a move as an open at the start of the target does",
			func(
				ctx SpecContext,
				setup func(context.Context) (*state.Writer, *state.Writer),
				refusal types.GomegaMatcher,
			) {
				from, to := setup(ctx)
				Expect(from.MoveTo(ctx, to, []uint32{6})).Error().To(refusal)
				Expect(from.Unclaimed(6)).To(Succeed())
				Expect(to.Unclaimed(6)).To(MatchError(claim.ErrHeld))
			},
			Entry("of a key with a live delete intent",
				func(ctx context.Context) (*state.Writer, *state.Writer) {
					from, to := moving(ctx), target(ctx, 20, nil, 6)
					Expect(a.durable([]log.Record{&log.Intent{Key: 6}})).To(Succeed())
					return from, to
				},
				MatchError(ContainSubstring("key 6 has a delete intent")),
			),
			Entry("that starts inside the stored data of the key",
				func(ctx context.Context) (*state.Writer, *state.Writer) {
					from, to := moving(ctx), target(ctx, 20, nil, 6)
					records[6] = []state.Segment{six}
					return from, to
				},
				inside,
			),
		)

		It("Should give an idle writer a claim that starts at its ClaimFrom", func(
			ctx SpecContext,
		) {
			from := moving(ctx)
			to := target(ctx, 31, func(cfg *state.WriterConfig) { cfg.Idle = true }, 6)
			Expect(from.MoveTo(ctx, to, []uint32{6})).To(BeTrue())
			Expect(to.Unclaimed(6)).To(Succeed())
			Expect(from.Unclaimed(6)).To(MatchError(claim.ErrHeld))
			Expect(to.ClaimFrom(ctx, 40)).To(Succeed())
			Expect(s.OpenWriter(ctx, clockWriter(45, false, 6))).
				Error().To(MatchError(claim.ErrHeld))
		})

		It(
			"Should keep the data type of a target that lists the key with another one, "+
				"and leave the open segment with the writer that wrote it",
			func(ctx SpecContext) {
				from := moving(ctx)
				left := MustSucceed(from.NewSegment(6))
				to := target(ctx, 31, func(cfg *state.WriterConfig) {
					cfg.Keys[1].DataType = 7
				}, 6)
				Expect(from.MoveTo(ctx, to, []uint32{6})).To(BeTrue())
				_, ok := MustSucceed2(to.Held(6))
				Expect(ok).To(BeFalse())
				kept := MustBeOk(MustSucceed2(from.Held(6)))
				Expect(kept.ID).To(Equal(left))
				Expect(kept.Clock).To(Equal(uint32(5)))
				Expect(kept.DataType).To(Equal(uint8(4)))
				opened := MustSucceed(to.NewSegment(6))
				seg := MustBeOk(MustSucceed2(to.Held(6)))
				Expect(seg.ID).To(Equal(opened))
				Expect(seg.Clock).To(Equal(uint32(9)))
				Expect(seg.DataType).To(Equal(uint8(7)))
			},
		)

		It("Should check the key again when its part records change during the move",
			func(ctx SpecContext) {
				from, to := moving(ctx), target(ctx, 20, nil, 6)
				loads = nil
				records[6] = []state.Segment{six}
				Expect(from.MoveTo(ctx, to, []uint32{6})).Error().To(inside)
				records[6] = nil
				parted(6)
				after = func() { parted(7) }
				Expect(from.MoveTo(ctx, to, []uint32{6})).To(BeTrue())
				Expect(to.Unclaimed(6)).To(Succeed())
				Expect(from.Unclaimed(6)).To(MatchError(claim.ErrHeld))
				Expect(loads).To(HaveExactElements(
					needs(20, 6), needs(20, 6), needs(20, 6),
				))
			})

		It("Should wait for a delete that the claim of the target reaches, and move "+
			"once the delete ends", func(ctx SpecContext) {
			from := MustOpen(s.OpenWriter(ctx, clockWriter(100, false, 5, 6)))
			to := target(ctx, 50, nil, 6)
			d := MustSucceed(s.BeginDelete([]uint32{6}, s.Drops(), 60, 70))
			moved := make(chan bool, 1)
			go func() {
				defer GinkgoRecover()
				moved <- MustSucceed(from.MoveTo(ctx, to, []uint32{6}))
			}()
			Consistently(moved, 50*time.Millisecond).ShouldNot(Receive())
			Expect(d.Release()).To(Succeed())
			Eventually(moved).Should(Receive(BeTrue()))
			Expect(to.Unclaimed(6)).To(Succeed())
		})
	})

	Describe("Kept stretch", func() {
		var (
			next *state.Writer
			kept state.Stretch
		)
		// The state holds a later pointer of clock 5, so a part can reach the gap
		// between the kept stretch, which ends at 120, and the next session.
		BeforeEach(func() {
			open(load, func(d *draft) {
				d.five = append(d.five, state.Segment{
					ID: 7, Clock: 5, Version: 1, DataType: 7, Sealed: true, Length: 16,
					Pointers: state.NewPointers(pointer(3, 0, 200, 210, 0, 16, 2)),
				})
			})
			w := MustSucceed(
				s.OpenWriter(context.Background(), clockWriter(100, true, 5)),
			)
			id, number := MustSucceed(w.NewSegment(5)), MustSucceed(w.NewAlignment())
			c := commit(3, number, 0, 100, 120, slot(id, 24))
			Expect(w.Commit(nil, c)).Error().To(Succeed())
			Expect(a.durable([]log.Record{create(id, 5, 5), c})).To(Succeed())
			kept = state.Stretch{Number: number, Next: 3, Last: 120, Step: 10}
			Expect(w.CloseKeeping(kept)).To(Succeed())
			next = MustSucceed(
				s.OpenWriter(context.Background(), clockWriter(130, false, 5)),
			)
			DeferCleanup(func() { Expect(next.Close()).To(Succeed()) })
			loads = nil
		})
		gap := state.Needs{Keys: []uint32{5}, First: 121, Last: 129}

		It("Should not go on over a gap that a preloaded record reaches", func() {
			records[5] = []state.Segment{{
				ID: 9, Clock: 5, Version: 1, DataType: 7, Sealed: true, Length: 8,
				Pointers: state.NewPointers(pointer(4, 0, 125, 125, 0, 8, 1)),
			}}
			st, ok := MustSucceed2(next.Continue(130, 1))
			Expect(st).To(Equal(kept))
			Expect(ok).To(BeFalse())
			Expect(loads).To(HaveExactElements(gap))
		})

		It("Should keep the stretch while it loads the records of the gap", func() {
			after = func() { parted(6) }
			st, ok := MustSucceed2(next.Continue(130, 1))
			Expect(st).To(Equal(kept))
			Expect(ok).To(BeTrue())
			Expect(loads).To(HaveExactElements(gap, gap))
		})
	})

	Describe("Replay", func() {
		var cfg state.Config
		// nine is the record of segment 9 of key 6, which part 7 holds and the state
		// does not.
		nine := state.Segment{
			ID: 9, Clock: 5, Version: 1, DataType: 4, Sealed: true, Length: 4,
			Pointers: state.NewPointers(pointer(3, 0, 35, 35, 0, 4, 1)),
		}
		BeforeEach(func() {
			a = &appended{}
			cfg = config(a)
			cfg.Preload = load
			h := sample(func(d *draft) {
				d.six[0].Sealed = true
				d.six = append(d.six, state.Segment{
					ID: 5, Clock: 5, Version: 1, DataType: 4, Length: 4, TailCRC: 12,
					Pointers: state.NewPointers(pointer(4, 0, 60, 60, 0, 4, 1)),
				})
			})
			for _, ch := range h.Channels {
				ch.Oldest, ch.Newest, ch.PartedSize = 7, 7, 4
			}
			cfg.Parts = []state.Part{{ID: 7}}
			s = MustSucceed(state.Open(cfg, h))
			records[6] = []state.Segment{nine}
		})
		// whole removes segment 9 whole.
		whole := &log.Tombstone{Key: 6, Start: 35, End: 36}

		It(
			"Should open with the parts of the head and the part range of each key",
			func() {
				Expect(s.Parts()).To(Equal(cfg.Parts))
				for _, key := range []uint32{5, 6} {
					ch := s.Channel(key)
					Expect(ch.Parts).To(Equal(cfg.Parts))
					Expect([]uint64{ch.Oldest, ch.Newest}).To(Equal([]uint64{7, 7}))
					Expect(ch.PartedSize).To(Equal(telem.Size(4)))
				}
			},
		)

		It("Should put back the part records that a Tombstone cuts", func() {
			Expect(s.Replay(10, []log.Record{whole})).To(Succeed())
			Expect(loads).To(HaveExactElements(needs(35, 6)))
			s.EndReplay()
			Expect(s.Channel(6).Kills).To(Equal([]state.Kill{
				{Key: 6, Segment: 9, Generation: 1},
			}))
		})

		It("Should load with the kills of the entries before", func() {
			Expect(s.Replay(10, []log.Record{&log.Tombstone{
				Key: 6, Start: 15, End: 25, Left: cutOf(1, 10), Right: cutOf(2, 30),
			}})).To(Succeed())
			Expect(s.Replay(11, []log.Record{whole})).To(Succeed())
			s.EndReplay()
			Expect(s.Channel(6).Kills).To(Equal([]state.Kill{
				{
					Key:        6,
					Segment:    3,
					Generation: 1,
				},
				{Key: 6, Segment: 9, Generation: 1},
			}))
		})

		It("Should load the records of every Tombstone of an entry at once", func() {
			Expect(s.Replay(10, []log.Record{
				whole, &log.Tombstone{Key: 5, Start: 35, End: 36},
			})).To(Succeed())
			Expect(loads).To(HaveExactElements(needs(35, 5, 6)))
		})

		It("Should return the error of a Preload for a Tombstone", func() {
			failed = errors.New("part read failed")
			h := sample()
			h.Channels[1].Oldest, h.Channels[1].Newest = 7, 7
			s = MustSucceed(state.Open(cfg, h))
			Expect(s.Replay(10, []log.Record{
				&log.Tombstone{Key: 6, Start: 0, End: 40},
			})).To(MatchError(failed))
		})

		It("Should load nothing for a Commit", func() {
			Expect(s.Replay(10, []log.Record{
				create(10, 6, 5), commit(1, 5, 0, 35, 35, slot(10, 4)),
			})).To(Succeed())
			Expect(loads).To(BeEmpty())
		})
	})
})
