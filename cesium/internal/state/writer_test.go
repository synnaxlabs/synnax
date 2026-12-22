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
	"cmp"
	"context"
	"math"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func clockWriter(start int64, bounded bool, keys ...uint32) state.WriterConfig {
	cfg := state.WriterConfig{
		Clock: keys[0], Start: telem.TimeStamp(start),
		Bounded: bounded,
	}
	for _, k := range keys {
		cfg.Keys = append(cfg.Keys, state.WriterKey{Key: k, DataType: 4})
	}
	return cfg
}

var _ = Describe("Writer", func() {
	var (
		a    *appended
		s    *state.State
		stop func()
	)

	start := func(h *state.Snapshot, opts ...func(*state.Config)) {
		GinkgoHelper()
		a = &appended{}
		cfg := config(a)
		for _, opt := range opts {
			opt(&cfg)
		}
		s = MustSucceed(state.Open(cfg, h))
		a.s, a.seq = s, h.Sequence
		stop = run(s)
	}

	// durable hands the state records as durable at the next sequence, as the log owner
	// does after their frame is synced.
	durable := func(records ...log.Record) {
		GinkgoHelper()
		Expect(a.durable(records)).To(Succeed())
		seq := a.last()
		Expect(MustSucceed(s.Snapshot()).Sequence).To(BeNumerically(">=", seq))
		Expect(s.Err()).To(Succeed())
	}

	open := func(cfg state.WriterConfig) *state.Writer {
		GinkgoHelper()
		return MustSucceed(s.OpenWriter(context.Background(), cfg))
	}

	DescribeTable("Should refuse a writer only between pointers of one stretch",
		func(leftInPart, rightInPart bool, index, searches int) {
			h := head(5, 3)
			left := pointer(1, 0, 10, 10, 0, 4, 1)
			var right state.Pointer
			if index >= 0 {
				right = pointer(1, uint32(index), 30, 30, 0, 4, 1)
			}
			var held []state.Segment
			keep := func(id uint64, p state.Pointer) {
				held = append(held, state.Segment{
					ID: id, Clock: 5, Version: 1, DataType: 4, Sealed: true, Length: 4,
					Pointers: state.NewPointers(p),
				})
			}
			if !leftInPart {
				keep(1, left)
			}
			if !rightInPart {
				keep(2, right)
			}
			ch := state.NewChannel(5, held...)
			ch.Oldest, ch.Newest, ch.PartedLast = 7, 7, 30
			h.Channels = []*state.Channel{ch}
			loads := 0
			start(h, func(cfg *state.Config) {
				cfg.Parts = []state.Part{{ID: 7}}
				cfg.Preload = func(
					pre []state.Preload,
					n state.Needs,
				) ([]state.Preload, error) {
					loads++
					Expect(loads).To(BeNumerically("<=", searches))
					p := state.Preload{Key: 5, Parts: s.Channel(5).Parts}
					if slices.Contains(n.Neighbors, uint32(5)) {
						p.Neighbors = true
						if slices.Contains(n.Previous, uint32(5)) {
							Expect(leftInPart).To(BeTrue())
							p.Before = left
						} else {
							p.Earlier = leftInPart
						}
						if rightInPart {
							p.After = right
						}
					} else {
						p.Earlier, p.Later = leftInPart, rightInPart
					}
					return append(pre[:0], p), nil
				}
			})
			w, err := s.OpenWriter(context.Background(), clockWriter(20, true, 5))
			Expect(loads).To(Equal(searches))
			if index != 1 {
				Expect(err).ToNot(HaveOccurred())
				Expect(w.Close()).To(Succeed())
				return
			}
			Expect(err).To(SatisfyAll(
				conflict(),
				MatchError(ContainSubstring("inside its stored data from 11 to 30")),
			))
		},
		Entry("first pointer in a part", true, false, 1, 3),
		Entry("second pointer in a part", false, true, 1, 2),
		Entry("both pointers in parts", true, true, 1, 3),
		Entry("no later pointer", true, true, -1, 2),
		Entry("a new stretch", true, true, 0, 2),
		Entry("a missing sample between the pointers", true, true, 2, 3),
	)

	It("Should return at the deadline of an open that waits for Run, and never run it",
		func() {
			a = &appended{}
			s = MustSucceed(state.Open(config(a), head(5, 3)))
			a.s = s
			ctx, cancel := context.WithTimeout(
				context.Background(),
				50*time.Millisecond,
			)
			defer cancel()
			Expect(s.OpenWriter(ctx, clockWriter(50, true, 5))).Error().
				To(MatchError(context.DeadlineExceeded))
			run(s)
			// The open that gave up holds no claim, so the same start opens.
			w := open(clockWriter(50, true, 5))
			Expect(w.Close()).To(Succeed())
		})

	It("Should give out segment identities from the durable limit, after a Reserve at "+
		"the open of one more than its keys, and then of 1,024", func() {
		start(head(5, 3))
		keys := make([]uint32, 0, 20)
		for k := range uint32(20) {
			keys = append(keys, k+1)
		}
		w := open(clockWriter(0, false, keys...))
		for i, k := range keys {
			Expect(w.NewSegment(k)).To(Equal(uint64(5 + i)))
		}
		Expect(a.reserves()).To(Equal([]log.Reserve{
			{Segments: 26, Alignments: 19},
			{Segments: 1050, Alignments: 19},
		}))
	})

	It("Should return from an open whose keys pass the room before its Reserve is "+
		"durable", func() {
		a = &appended{}
		s = MustSucceed(state.Open(config(a), head(5, 3)))
		stop = run(s)
		w := open(clockWriter(0, false, 1, 2, 3))
		Expect(a.reserves()).To(Equal([]log.Reserve{{Segments: 21, Alignments: 19}}))
		Expect(w.Close()).To(Succeed())
	})

	It("Should run each step of the owner on the goroutine of Run without an executor",
		func() {
			start(head(5, 3), func(c *state.Config) { c.Executor = nil })
			w := open(clockWriter(0, false, 1))
			Expect(w.NewSegment(1)).To(Equal(uint64(5)))
			Expect(w.NewAlignment()).To(Equal(uint32(3)))
			Expect(w.Close()).To(Succeed())
		})

	It("Should append no Reserve at an open with room for its keys", func() {
		start(head(5, 3))
		open(clockWriter(0, false, 1))
		Expect(a.reserves()).To(HaveLen(1))
		w := open(clockWriter(0, false, 2, 3, 4))
		Expect(w.NewSegment(2)).To(Equal(uint64(5)))
		Expect(w.NewAlignment()).To(Equal(uint32(3)))
		Expect(a.reserves()).To(Equal([]log.Reserve{{Segments: 21, Alignments: 19}}))
	})

	It("Should refuse a new segment of a key that the writer does not write", func() {
		start(head(5, 3))
		w := open(clockWriter(0, false, 1))
		Expect(w.NewSegment(9)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("writer does not write key 9")),
		))
	})

	It("Should refuse a new segment of a key while the writer holds an open one",
		func() {
			start(head(5, 3))
			w := open(clockWriter(0, false, 1))
			Expect(w.NewSegment(1)).To(Equal(uint64(5)))
			Expect(w.NewSegment(1)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("writer holds open segment 5 of key 1")),
			))
		})

	It("Should keep a held Channel the same while later seals of its key go on",
		func() {
			start(head(5, 3))
			w := open(clockWriter(0, false, 5))
			seal := func(at int64) {
				GinkgoHelper()
				id := MustSucceed(w.NewSegment(5))
				n := MustSucceed(w.NewAlignment())
				Expect(
					w.Commit(nil, commit(1, n, 0, at, at, slot(id, 8))),
				).Error().To(Succeed())
				MustSucceed(w.Seal(5))
			}
			for at := range int64(5) {
				seal(at)
			}
			old := s.Channel(5)
			first := segments(old)
			Expect(first).To(HaveLen(5))
			var (
				read  = make(chan struct{})
				done  = make(chan struct{})
				reads = make(chan int, 1)
			)
			go func() {
				defer GinkgoRecover()
				for n := 1; ; n++ {
					Expect(segments(old)).To(Equal(first))
					if n == 1 {
						close(read)
					}
					select {
					case <-done:
						reads <- n
						return
					default:
					}
				}
			}()
			Eventually(read).Should(BeClosed())
			for at := range int64(20) {
				seal(5 + at)
			}
			close(done)
			Eventually(reads).Should(Receive(BeNumerically(">", 1)))
			Expect(s.Channel(5).Len()).To(Equal(25))
		})

	It("Should keep the time order of a held Channel the same while later commits "+
		"extend, add, and seal pointers of its key", func() {
		start(head(5, 3))
		w := open(clockWriter(0, false, 5))
		var (
			id            = MustSucceed(w.NewSegment(5))
			number, index uint32
			length        uint32
		)
		// add commits a sample at a new alignment, which starts a pointer, and ext
		// commits the next sample of the alignment, which extends it.
		add := func(at int64) {
			GinkgoHelper()
			number, index, length = MustSucceed(w.NewAlignment()), 1, length+8
			Expect(
				w.Commit(nil, commit(1, number, 0, at, at, slot(id, length))),
			).Error().
				To(Succeed())
		}
		ext := func(at int64) {
			GinkgoHelper()
			index, length = index+1, length+8
			Expect(
				w.Commit(nil, commit(1, number, index-1, at, at, slot(id, length))),
			).Error().
				To(Succeed())
		}
		seal := func() {
			GinkgoHelper()
			MustSucceed(w.Seal(5))
			id, length = MustSucceed(w.NewSegment(5)), 0
		}
		ranges := func(ch *state.Channel) []state.Range {
			var out []state.Range
			for i := 0; ; i++ {
				r, ok := ch.At(i)
				if !ok {
					return out
				}
				out = append(out, r)
			}
		}
		add(10)
		ext(11)
		add(20)
		seal()
		ext(21)
		add(40)
		add(30)
		ext(31)
		old := s.Channel(5)
		first := ranges(old)
		Expect(first).To(HaveLen(5))
		Expect(first[2].Start).To(Equal(first[1].Pointer.Last + 1))
		var (
			read  = make(chan struct{})
			done  = make(chan struct{})
			reads = make(chan int, 1)
		)
		go func() {
			defer GinkgoRecover()
			for n := 1; ; n++ {
				Expect(ranges(old)).To(Equal(first))
				for i, r := range first {
					Expect(old.SearchGE(r.Pointer.First)).To(Equal(i))
					Expect(old.SearchLE(r.Pointer.Last)).To(Equal(i))
				}
				if n == 1 {
					close(read)
				}
				select {
				case <-done:
					reads <- n
					return
				default:
				}
			}
		}()
		Eventually(read).Should(BeClosed())
		// gaps are free stamps between the pointers of old.
		gaps := slices.Concat(
			[]int64{12, 13, 14, 15, 16, 17, 18, 19},
			[]int64{22, 23, 24, 25, 26, 27, 28, 29},
			[]int64{32, 33, 34, 35},
		)
		for i, gap := range gaps {
			at := 100 + 10*int64(i)
			add(at)
			ext(at + 1)
			add(at - 5)
			ext(at - 4)
			if i%4 == 0 {
				seal()
				ext(at - 3)
			}
			add(gap)
		}
		close(done)
		Eventually(reads).Should(Receive(BeNumerically(">", 1)))
		all := ranges(s.Channel(5))
		Expect(all).To(HaveLen(5 + 3*len(gaps) + 5))
		for i := 1; i < len(all); i++ {
			Expect(all[i].Pointer.First).To(BeNumerically(">", all[i-1].Pointer.Last))
		}
	})

	Describe("An old view of an open segment", func() {
		var (
			w       *state.Writer
			id      uint64
			length  uint32
			numbers []uint32
		)
		// add commits one sample at at in a new alignment, which adds a pointer.
		add := func(at int64) {
			GinkgoHelper()
			n := MustSucceed(w.NewAlignment())
			numbers, length = append(numbers, n), length+8
			Expect(
				w.Commit(nil, commit(1, n, 0, at, at, slot(id, length))),
			).Error().To(Succeed())
		}
		BeforeEach(func() {
			start(head(5, 3))
			w = open(clockWriter(0, false, 5))
			id, length, numbers = MustSucceed(w.NewSegment(5)), 0, nil
			for _, at := range []int64{10, 20, 30, 40} {
				add(at)
			}
		})
		// added returns the pointer of the sample that add committed at at.
		added := func(i int, at int64) state.Pointer {
			return pointer(numbers[i], 0, at, at, uint32(8*i), 8, 1)
		}
		DescribeTable(
			"Should keep its pointers while a reader reads them and a later commit "+
				"changes the segment",
			func(change func() []state.Pointer) {
				old := s.Channel(5)
				first := pointerList(segments(old)[0].Pointers)
				Expect(first).To(HaveLen(4))
				var (
					read  = make(chan struct{})
					done  = make(chan struct{})
					reads = make(chan int, 1)
				)
				go func() {
					defer GinkgoRecover()
					for n := 1; ; n++ {
						ptrs := segments(old)[0].Pointers
						for i, p := range first {
							Expect(ptrs.At(i)).To(Equal(p))
						}
						if n == 1 {
							close(read)
						}
						select {
						case <-done:
							reads <- n
							return
						default:
						}
					}
				}()
				Eventually(read).Should(BeClosed())
				want := change()
				close(done)
				Eventually(reads).Should(Receive(BeNumerically(">", 1)))
				Expect(pointerList(segments(old)[0].Pointers)).To(Equal(first))
				Expect(pointerList(segments(s.Channel(5))[0].Pointers)).To(Equal(want))
			},
			Entry("that extends its last pointer", func() []state.Pointer {
				Expect(
					w.Commit(nil, commit(1, numbers[3], 1, 41, 41, slot(id, 40))),
				).Error().
					To(Succeed())
				return []state.Pointer{
					added(0, 10),
					added(1, 20),
					added(2, 30),
					pointer(numbers[3], 0, 40, 41, 24, 16, 2),
				}
			}),
			Entry("that adds a pointer", func() []state.Pointer {
				add(50)
				return []state.Pointer{
					added(0, 10),
					added(1, 20),
					added(2, 30),
					added(3, 40),
					added(4, 50),
				}
			}),
			Entry("that a later record of its commit refuses, then one that adds a "+
				"pointer", func() []state.Pointer {
				a, b := MustSucceed(w.NewAlignment()), MustSucceed(w.NewAlignment())
				Expect(w.Commit(
					nil,
					commit(1, a, 0, 50, 50, slot(id, 40)),
					commit(1, b, 0, 50, 50, slot(id, 48)),
				)).Error().To(MatchError(ContainSubstring("overlaps an earlier record")))
				add(60)
				return []state.Pointer{
					added(0, 10),
					added(1, 20),
					added(2, 30),
					added(3, 40),
					added(4, 60),
				}
			}),
		)
	})

	It("Should give out segment 1 and alignment number 1 first in a new database",
		func() {
			start(head(0, 0))
			w := open(clockWriter(0, false, 1))
			id := MustSucceed(w.NewSegment(1))
			Expect(id).To(Equal(uint64(1)))
			Expect(w.NewAlignment()).To(Equal(uint32(1)))
			durable(create(id, 1, 1))
		})

	It("Should give out alignment numbers from the durable limit, after a Reserve",
		func() {
			start(head(5, 3))
			w := open(clockWriter(0, false, 1))
			for i := range uint32(17) {
				Expect(w.NewAlignment()).To(Equal(3 + i))
			}
			Expect(a.reserves()).To(Equal([]log.Reserve{
				{Segments: 21, Alignments: 19},
				{Segments: 21, Alignments: 1043},
			}))
		})

	It("Should refuse a new stretch once every stored alignment number is out", func() {
		start(head(5, 1<<31-1))
		w := open(clockWriter(0, false, 1))
		Expect(w.NewAlignment()).To(Equal(uint32(1<<31 - 1)))
		Expect(w.NewAlignment()).Error().To(SatisfyAll(
			MatchError(state.ErrExhausted),
			MatchError("alignment numbers are exhausted"),
		))
	})

	It("Should fail the requests that wait for a Reserve that the log refuses for "+
		"room, and let no commit name its values", func() {
		start(head(5, 3))
		full := errors.New("log file is full")
		a.refuse(errors.Wrap(full, "no room"))
		w := open(clockWriter(0, false, 1))
		Expect(w.NewAlignment()).Error().To(MatchError(full))
		Expect(w.NewSegment(1)).Error().To(MatchError(full))
		Expect(
			w.Commit(nil, commit(1, 3, 0, 100, 100, slot(5, 8))),
		).Error().
			To(SatisfyAll(
				refused(),
				MatchError(
					ContainSubstring("alignment number 3, not from 1 to below the "+
						"limit 3"),
				),
			))
		a.refuse(nil)
		Expect(w.NewAlignment()).To(Equal(uint32(3)))
		Expect(w.NewSegment(1)).To(Equal(uint64(5)))
		Expect(a.reserves()).To(HaveExactElements(
			log.Reserve{Segments: 21, Alignments: 19},
			log.Reserve{Segments: 21, Alignments: 19},
			log.Reserve{Segments: 21, Alignments: 19},
			log.Reserve{Segments: 21, Alignments: 19},
		), "the open's, the alignment's and the segment's refused, then one durable")
		Expect(s.Err()).To(Succeed())
	})

	Describe("Commit", func() {
		var (
			w         *state.Writer
			clk, data uint64
			number    uint32
		)
		BeforeEach(func() {
			start(head(5, 3))
			w = open(clockWriter(100, false, 5, 6))
			clk, data = MustSucceed(w.NewSegment(5)), MustSucceed(w.NewSegment(6))
			number = MustSucceed(w.NewAlignment())
		})

		first := func() *log.Commit {
			return commit(2, number, 0, 100, 110, slot(clk, 16), slot(data, 8))
		}
		// takenOf returns a Taken of each of keys from start to end.
		takenOf := func(start, end telem.TimeStamp, keys ...uint32) []state.Taken {
			taken := make([]state.Taken, len(keys))
			for i, key := range keys {
				taken[i] = state.Taken{Key: key, TimeRange: start.Range(end)}
			}
			return taken
		}

		It("Should make a commit visible at once, and durable once the log has it",
			func() {
				before := s.Channel(5)
				Expect(w.Commit(nil, first())).Error().To(Succeed())
				Expect(pointerList(segments(s.Channel(5))[0].Pointers)).
					To(Equal([]state.Pointer{pointer(number, 0, 100, 110, 0, 16, 2)}))
				Expect(
					pointerList(segments(before)[0].Pointers),
				).To(BeEmpty(), "copy on write")
				Expect(MustSucceed(s.Snapshot()).Channels).To(BeEmpty())
				durable(create(clk, 5, 5), create(data, 6, 5), first())
				snap := MustSucceed(s.Snapshot())
				Expect(snap.Channels).To(HaveLen(2))
				Expect(pointerList(segments(snap.Channels[1])[0].Pointers)).
					To(Equal([]state.Pointer{pointer(number, 0, 100, 110, 0, 8, 2)}))
			})

		It("Should extend the pointer of a commit whose alignment follows it", func() {
			Expect(w.Commit(nil, first())).Error().To(Succeed())
			Expect(w.Commit(nil, commit(1, number, 2, 120, 120, slot(clk, 24),
				slot(data, 12)))).Error().To(Succeed())
			Expect(pointerList(segments(s.Channel(6))[0].Pointers)).
				To(Equal([]state.Pointer{pointer(number, 0, 100, 120, 0, 12, 3)}))
		})

		It("Should check each record of a commit against the view that the records "+
			"before it leave", func() {
			Expect(w.Commit(nil, first(), commit(1, number, 2, 120, 120, slot(clk, 24),
				slot(data, 12)))).Error().To(Succeed())
			Expect(pointerList(segments(s.Channel(5))[0].Pointers)).
				To(Equal([]state.Pointer{pointer(number, 0, 100, 120, 0, 24, 3)}))
		})

		It("Should refuse a record that overlaps an earlier record of its commit, "+
			"and make neither visible", func() {
			n := MustSucceed(w.NewAlignment())
			Expect(w.Commit(nil, first(), commit(1, n, 0, 105, 105, slot(clk, 24),
				slot(data, 12)))).Error().To(SatisfyAll(
				conflict(),
				MatchError(ContainSubstring(
					"overlaps an earlier record of its commit from 100 to 110",
				)),
			))
			Expect(pointerList(segments(s.Channel(5))[0].Pointers)).To(BeEmpty())
			Expect(pointerList(segments(s.Channel(6))[0].Pointers)).To(BeEmpty())
		})

		It("Should refuse a commit over stored data", func() {
			Expect(w.Commit(nil, first())).Error().To(Succeed())
			n := MustSucceed(w.NewAlignment())
			Expect(w.Commit(nil, commit(1, n, 0, 110, 110, slot(clk, 24),
				slot(data, 12)))).Error().To(SatisfyAll(
				conflict(),
				MatchError(
					ContainSubstring("overlaps its stored data from 100 to 110"),
				),
			))
		})

		It("Should refuse a commit over stored data that a backfill wrote earlier in "+
			"its segment", func() {
			Expect(w.Commit(nil, first())).Error().To(Succeed())
			n := MustSucceed(w.NewAlignment())
			Expect(
				w.Commit(nil, commit(1, n, 0, 50, 50, slot(clk, 24), slot(data, 12))),
			).Error().
				To(Succeed())
			n = MustSucceed(w.NewAlignment())
			Expect(
				w.Commit(nil, commit(1, n, 0, 50, 50, slot(clk, 32), slot(data, 16))),
			).Error().
				To(SatisfyAll(
					conflict(),
					MatchError(
						ContainSubstring("overlaps its stored data from 50 to 50"),
					),
				))
		})

		It("Should refuse a writer that starts inside stored data that a backfill "+
			"wrote", func() {
			Expect(w.Commit(nil, first())).Error().To(Succeed())
			n := MustSucceed(w.NewAlignment())
			Expect(
				w.Commit(nil, commit(2, n, 0, 40, 60, slot(clk, 32), slot(data, 16))),
			).Error().
				To(Succeed())
			Expect(w.Close()).To(Succeed())
			Expect(
				s.OpenWriter(context.Background(), clockWriter(50, true, 5)),
			).Error().
				To(SatisfyAll(
					conflict(),
					MatchError(
						ContainSubstring("inside its stored data from 40 to 60"),
					),
				))
		})

		// sealAndGoOn commits first, seals both segments, and goes on with the stretch
		// at 200 in new segments, which it returns.
		sealAndGoOn := func() (uint64, uint64) {
			GinkgoHelper()
			Expect(w.Commit(nil, first())).Error().To(Succeed())
			MustSucceed(w.Seal(5))
			MustSucceed(w.Seal(6))
			c5, c6 := MustSucceed(w.NewSegment(5)), MustSucceed(w.NewSegment(6))
			Expect(
				w.Commit(nil, commit(1, number, 2, 200, 200, slot(c5, 8), slot(c6, 4))),
			).Error().
				To(Succeed())
			return c5, c6
		}

		It("Should refuse a commit in a new segment whose stretch goes on over "+
			"stored data from the sealed segment", func() {
			Expect(w.Commit(nil, first())).Error().To(Succeed())
			MustSucceed(w.Seal(5))
			MustSucceed(w.Seal(6))
			c5, c6 := MustSucceed(w.NewSegment(5)), MustSucceed(w.NewSegment(6))
			n := MustSucceed(w.NewAlignment())
			Expect(
				w.Commit(nil, commit(1, n, 0, 150, 150, slot(c5, 8), slot(c6, 4))),
			).Error().
				To(Succeed())
			Expect(w.Commit(nil, commit(1, number, 2, 200, 200, slot(c5, 16),
				slot(c6, 8)))).Error().To(SatisfyAll(
				conflict(),
				MatchError(
					ContainSubstring("overlaps its stored data from 150 to 150"),
				),
			))
		})

		It("Should refuse a commit in the time that a stretch goes on over from a "+
			"sealed segment", func() {
			c5, c6 := sealAndGoOn()
			n := MustSucceed(w.NewAlignment())
			Expect(
				w.Commit(nil, commit(1, n, 0, 150, 150, slot(c5, 16), slot(c6, 8))),
			).Error().
				To(SatisfyAll(
					conflict(),
					MatchError(
						ContainSubstring("overlaps its stored data from 111 to 200"),
					),
				))
		})

		DescribeTable("Should refuse a writer that starts in the time that a stretch "+
			"goes on over, whether or not a segment sealed in between",
			func(goOn func(), stored string) {
				goOn()
				Expect(w.Close()).To(Succeed())
				Expect(
					s.OpenWriter(context.Background(), clockWriter(150, true, 5)),
				).Error().
					To(SatisfyAll(
						conflict(),
						MatchError(ContainSubstring("inside its stored data "+stored)),
					))
			},
			Entry("in one segment", func() {
				GinkgoHelper()
				Expect(w.Commit(nil, first())).Error().To(Succeed())
				Expect(w.Commit(nil, commit(1, number, 2, 200, 200, slot(clk, 24),
					slot(data, 12)))).Error().To(Succeed())
			}, "from 100 to 200"),
			Entry("after a seal", func() { sealAndGoOn() }, "from 111 to 200"),
		)

		DescribeTable(
			"Should refuse a commit that breaks a value rule",
			func(c func() *log.Commit, msg string) {
				Expect(w.Commit(nil, c())).Error().To(SatisfyAll(
					refused(),
					MatchError(ContainSubstring(msg)),
				))
			},
			Entry("no slot", func() *log.Commit { return commit(1, number, 0, 1, 1) },
				"commit with no slot"),
			Entry("one sample with two stamps", func() *log.Commit {
				return commit(1, number, 0, 100, 101, slot(clk, 8))
			}, "commit of 1 samples from 100 to 101"),
			Entry("a number the state did not give out", func() *log.Commit {
				return commit(1, 900, 0, 100, 100, slot(clk, 8))
			}, "alignment number 900, not from 1 to below the limit"),
			Entry("a segment the writer does not hold", func() *log.Commit {
				return commit(1, number, 0, 100, 100, slot(99, 8))
			}, "names segment 99, which the writer does not hold"),
			Entry("a length that does not grow", func() *log.Commit {
				return commit(1, number, 0, 100, 100, slot(clk, 0))
			}, "length 0, not above 0"),
			Entry("fewer bytes than samples", func() *log.Commit {
				return commit(4, number, 0, 100, 110, slot(clk, 2))
			}, "pointer of 4 samples in 2 bytes"),
		)

		It("Should refuse a commit whose stamps go back inside its stretch, and keep "+
			"its pointer", func() {
			Expect(w.Commit(nil, first())).Error().To(Succeed())
			Expect(w.Commit(nil, commit(1, number, 2, 50, 50, slot(clk, 24),
				slot(data, 12)))).Error().To(SatisfyAll(
				refused(),
				MatchError(ContainSubstring("at 50 goes back inside its stretch, "+
					"which reaches 110")),
			))
			Expect(pointerList(segments(s.Channel(5))[0].Pointers)).
				To(Equal([]state.Pointer{pointer(number, 0, 100, 110, 0, 16, 2)}))
		})

		It("Should take back a segment whose Create the log never got, with no Seal",
			func() {
				Expect(w.Commit(nil, first())).Error().To(Succeed())
				durable(create(clk, 5, 5))
				seals, taken := MustSucceed2(w.TakeBack())
				Expect(seals).To(Equal([]log.Seal{{Segment: clk}}))
				Expect(taken).To(Equal(takenOf(100, 111, 5, 6)))
				Expect(s.Channel(6)).To(emptyChannel())
				Expect(a.takeDead(s)).To(HaveExactElements(deadSegment(data, 6, 0)))
				durable(&log.Seal{Segment: clk})
				Expect(a.takeDead(s)).To(
					HaveExactElements(deadSegment(clk, 5, a.last())),
					"sealed with no durable pointer",
				)
			})

		It("Should keep a segment whose Create the log may hold, sealed with no "+
			"samples, after a take back with its entry unknown", func() {
			Expect(w.Commit(nil, first())).Error().To(Succeed())
			durable(create(clk, 5, 5))
			Expect(w.TakeBackUnknown()).To(Equal(takenOf(100, 111, 5, 6)))
			Expect(segments(s.Channel(6))).To(Equal([]state.Segment{
				{ID: data, Clock: 5, Version: 1, DataType: 4, Sealed: true},
			}))
			Expect(a.takeDead(s)).To(BeEmpty())
			c5, c6 := MustSucceed(w.NewSegment(5)), MustSucceed(w.NewSegment(6))
			n := MustSucceed(w.NewAlignment())
			Expect(
				w.Commit(nil, commit(1, n, 0, 120, 120, slot(c5, 8), slot(c6, 4))),
			).Error().
				To(Succeed())
		})

		It("Should take a segment that a durable Seal buries out of the view of "+
			"readers, and keep the other segments of its key", func() {
			Expect(w.Commit(nil, first())).Error().To(Succeed())
			durable(create(clk, 5, 5), create(data, 6, 5), first())
			sealClk := MustSucceed(w.Seal(5))
			buried := MustSucceed(w.NewSegment(5))
			sealBuried := MustSucceed(w.Seal(5))
			durable(&sealClk, create(buried, 5, 5), &sealBuried)
			Expect(
				a.takeDead(s),
			).To(HaveExactElements(deadSegment(buried, 5, a.last())))
			Expect(segments(s.Channel(5))).To(ConsistOf(HaveField("ID", clk)))
		})

		It("Should take a commit over the samples that a take back cut, "+
			"and refuse one over the durable data that it kept", func() {
			Expect(w.Commit(nil, first())).Error().To(Succeed())
			durable(create(clk, 5, 5), create(data, 6, 5), first())
			Expect(w.Commit(nil, commit(1, number, 2, 120, 120, slot(clk, 24),
				slot(data, 12)))).Error().To(Succeed())
			seals, taken := MustSucceed2(w.TakeBack())
			Expect(seals).To(HaveLen(2))
			Expect(taken).To(Equal(takenOf(111, 121, 5, 6)))
			durable(&seals[0], &seals[1])
			c5, c6 := MustSucceed(w.NewSegment(5)), MustSucceed(w.NewSegment(6))
			n := MustSucceed(w.NewAlignment())
			c := commit(1, n, 0, 120, 120, slot(c5, 8), slot(c6, 4))
			Expect(w.Commit(nil, c)).Error().To(Succeed())
			durable(create(c5, 5, 5), create(c6, 6, 5), c)
			n = MustSucceed(w.NewAlignment())
			Expect(
				w.Commit(nil, commit(1, n, 0, 105, 105, slot(c5, 16), slot(c6, 8))),
			).Error().
				To(SatisfyAll(
					conflict(),
					MatchError(
						ContainSubstring("overlaps its stored data from 100 to 110"),
					),
				))
		})

		It("Should seal the held segment of a key at its committed length", func() {
			Expect(w.Commit(nil, first())).Error().To(Succeed())
			Expect(w.Seal(6)).To(Equal(log.Seal{Segment: data, Length: 8, TailCRC: 24}))
			Expect(segments(s.Channel(6))[0].Sealed).To(BeTrue())
			Expect(w.Seal(6)).Error().To(MatchError(ContainSubstring(
				"writer holds no open segment of key 6",
			)))
			Expect(w.NewSegment(6)).To(BeNumerically(">", data))
		})

		It("Should take visible samples that no record covers back, return their "+
			"time ranges, and seal at the durable length", func() {
			Expect(w.Commit(nil, first())).Error().To(Succeed())
			durable(create(clk, 5, 5), create(data, 6, 5), first())
			Expect(w.Commit(nil, commit(1, number, 2, 120, 120, slot(clk, 24),
				slot(data, 12)))).Error().To(Succeed())
			seals, taken := MustSucceed2(w.TakeBack())
			Expect(seals).To(Equal([]log.Seal{
				{Segment: clk, Length: 16, TailCRC: 48},
				{Segment: data, Length: 8, TailCRC: 24},
			}))
			Expect(taken).To(Equal(takenOf(111, 121, 5, 6)))
			seg := segments(s.Channel(6))[0]
			Expect(seg.Sealed).To(BeTrue())
			Expect(seg.Length).To(Equal(uint32(8)))
			Expect(pointerList(seg.Pointers)).
				To(Equal([]state.Pointer{pointer(number, 0, 100, 110, 0, 8, 2)}))
		})

		DescribeTable("Should keep the visible samples that no record covers when a "+
			"durable Tombstone cuts the durable part of their pointer, as replay does",
			func(tombstone func() *log.Tombstone, want func() []state.Pointer) {
				Expect(w.Commit(nil, first())).Error().To(Succeed())
				durable(create(clk, 5, 5), create(data, 6, 5), first())
				third := commit(1, number, 2, 120, 120, slot(clk, 24), slot(data, 12))
				fourth := commit(1, number, 3, 130, 130, slot(clk, 32), slot(data, 16))
				Expect(w.Commit(nil, third)).Error().To(Succeed())
				Expect(w.Commit(nil, fourth)).Error().To(Succeed())
				n := MustSucceed(w.NewAlignment())
				fifth := commit(1, n, 0, 140, 140, slot(clk, 40), slot(data, 20))
				Expect(w.Commit(nil, fifth)).Error().To(Succeed())
				durable(tombstone())
				ptrs := append(want(), pointer(n, 0, 140, 140, 16, 4, 1))
				Expect(pointerList(segments(s.Channel(6))[0].Pointers)).To(Equal(ptrs))
				durable(third, fourth, fifth)
				Expect(pointerList(segments(s.Channel(6))[0].Pointers)).To(Equal(ptrs))
				Expect(
					pointerList(
						segments(MustSucceed(s.Snapshot()).Channels[1])[0].Pointers,
					),
				).
					To(Equal(ptrs), "the durable view")
			},
			Entry("a range that holds the whole durable part", func() *log.Tombstone {
				return &log.Tombstone{Key: 6, Start: 0, End: 111}
			}, func() []state.Pointer {
				return []state.Pointer{pointer(number, 2, 120, 130, 8, 8, 2)}
			}),
			Entry("a left cut", func() *log.Tombstone {
				return &log.Tombstone{Key: 6, Start: 105, End: 111, Left: &log.Cut{
					Segment:   data,
					Offset:    4,
					Alignment: uint64(telem.NewAlignment(number, 1)),
					Stamp:     100,
				}}
			}, func() []state.Pointer {
				return []state.Pointer{
					pointer(number, 0, 100, 100, 0, 4, 1),
					pointer(number, 2, 120, 130, 8, 8, 2),
				}
			}),
			Entry("a right cut, which the samples follow", func() *log.Tombstone {
				return &log.Tombstone{Key: 6, Start: 0, End: 105, Right: &log.Cut{
					Segment:   data,
					Offset:    4,
					Alignment: uint64(telem.NewAlignment(number, 1)),
					Stamp:     110,
				}}
			}, func() []state.Pointer {
				return []state.Pointer{pointer(number, 1, 110, 130, 4, 12, 3)}
			}),
		)

		It("Should keep the first stamp of a pending commit after a partial durable "+
			"apply, when a Tombstone cuts the durable part", func() {
			Expect(w.Commit(nil, first())).Error().To(Succeed())
			durable(create(clk, 5, 5), create(data, 6, 5), first())
			second := commit(1, number, 2, 120, 120, slot(clk, 24), slot(data, 12))
			third := commit(1, number, 3, 130, 130, slot(clk, 32), slot(data, 16))
			Expect(w.Commit(nil, second)).Error().To(Succeed())
			Expect(w.Commit(nil, third)).Error().To(Succeed())
			durable(second)
			durable(&log.Tombstone{Key: 6, Start: 0, End: 121})
			want := []state.Pointer{pointer(number, 3, 130, 130, 12, 4, 1)}
			Expect(pointerList(segments(s.Channel(6))[0].Pointers)).To(Equal(want))
			durable(third)
			Expect(pointerList(segments(s.Channel(6))[0].Pointers)).To(Equal(want))
			Expect(
				pointerList(
					segments(MustSucceed(s.Snapshot()).Channels[1])[0].Pointers,
				),
			).
				To(Equal(want), "the durable view")
		})

		It(
			"Should fail the state on a durable commit whose create the log lacks",
			func() {
				Expect(w.Commit(nil, first())).Error().To(Succeed())
				durable(create(clk, 5, 5))
				Expect(a.durable([]log.Record{first()})).To(Succeed())
				Eventually(s.Err).Should(MatchError(ContainSubstring(
					"commit names segment " + strconv.FormatUint(data, 10) +
						", which no create made",
				)))
			},
		)

		It("Should refuse a commit to a segment that the writer sealed", func() {
			Expect(w.Commit(nil, first())).Error().To(Succeed())
			MustSucceed(w.Seal(6))
			Expect(w.Commit(nil, commit(1, number, 2, 120, 120, slot(clk, 24),
				slot(data, 12)))).Error().To(SatisfyAll(
				refused(),
				MatchError(ContainSubstring("which the writer does not hold")),
			))
		})

		It("Should fail the state on a durable record that breaks a rule", func() {
			Expect(a.durable([]log.Record{create(0, 9, 9)})).To(Succeed())
			Eventually(s.Err).Should(refused())
			Expect(
				w.Commit(nil, first()),
			).Error().To(MatchError(ContainSubstring("state failed")))
			Expect(a.durable(nil)).To(refused())
		})
	})

	Describe("Backfills of a Commit", func() {
		BeforeEach(func() { start(head(5, 3)) })
		// writerOf opens a bounded writer of keys at from. It returns a function that
		// commits a sample of each key at each of stamps in one call, each stamp in a
		// stretch of its own.
		writerOf := func(
			from int64,
			keys ...uint32,
		) func(stamps ...int64) ([]state.Backfill, error) {
			GinkgoHelper()
			w := open(clockWriter(from, true, keys...))
			slots := make([]log.Slot, len(keys))
			for i, key := range keys {
				slots[i].Segment = MustSucceed(w.NewSegment(key))
			}
			return func(stamps ...int64) ([]state.Backfill, error) {
				GinkgoHelper()
				commits := make([]*log.Commit, len(stamps))
				for i, stamp := range stamps {
					for j, sl := range slots {
						slots[j] = slot(sl.Segment, sl.Length+8)
					}
					n := MustSucceed(w.NewAlignment())
					commits[i] = commit(1, n, 0, stamp, stamp, slices.Clone(slots)...)
				}
				return w.Commit(nil, commits...)
			}
		}

		It("Should name a record when another writer committed a later sample first",
			func() {
				early, late := writerOf(100, 5), writerOf(200, 5)
				Expect(late(200)).To(BeEmpty())
				Expect(early(100)).To(Equal([]state.Backfill{{Commit: 0, Key: 5}}))
			})

		It("Should name no record when another writer commits a later sample after it",
			func() {
				early, late := writerOf(100, 5), writerOf(200, 5)
				Expect(early(100)).To(BeEmpty())
				Expect(late(200)).To(BeEmpty())
			})

		It("Should name each channel of each record in order, and only those of the "+
			"last call", func() {
			early, late := writerOf(100, 6, 5), writerOf(200, 6, 5)
			Expect(late(200)).To(BeEmpty())
			Expect(early(100, 110)).To(Equal([]state.Backfill{
				{Commit: 0, Key: 6},
				{Commit: 0, Key: 5},
				{Commit: 1, Key: 6},
				{Commit: 1, Key: 5},
			}))
			Expect(early(120)).To(Equal([]state.Backfill{
				{Commit: 0, Key: 6},
				{Commit: 0, Key: 5},
			}))
		})

		It("Should name only the channels that hold a later sample", func() {
			early, late := writerOf(100, 5, 6), writerOf(200, 5)
			Expect(late(200)).To(BeEmpty())
			Expect(early(100)).To(Equal([]state.Backfill{{Commit: 0, Key: 5}}))
		})

		It("Should not count a later sample of the same call", func() {
			Expect(writerOf(100, 5)(120, 110)).To(BeEmpty())
		})

		It("Should return no list with an error, after a call that named a record",
			func() {
				early, late := writerOf(100, 5), writerOf(200, 5)
				Expect(late(200)).To(BeEmpty())
				Expect(early(100)).To(HaveLen(1))
				Expect(early(100)).Error().
					To(MatchError(ContainSubstring("overlaps its stored data")))
			})
	})

	Describe("Drops", func() {
		BeforeEach(func() { start(head(5, 3)) })

		It("Should refuse a key that a Drop dropped after the read of its channels",
			func() {
				cfg := clockWriter(100, false, 5)
				cfg.Drops = s.Drops()
				durable(&log.Drop{Key: 5})
				Expect(s.OpenWriter(context.Background(), cfg)).Error().
					To(MatchError(channel.ErrNotFound))
			})

		It("Should open a key that a Drop dropped before the read of its channels",
			func() {
				durable(&log.Drop{Key: 5})
				cfg := clockWriter(100, false, 5)
				cfg.Drops = s.Drops()
				Expect(open(cfg).Close()).To(Succeed())
			})
	})

	Describe("ClaimFor", func() {
		// stored commits samples of key 5 from 200 to 210.
		stored := func() {
			GinkgoHelper()
			w := open(clockWriter(200, true, 5))
			id := MustSucceed(w.NewSegment(5))
			n := MustSucceed(w.NewAlignment())
			Expect(w.Commit(nil, commit(2, n, 0, 200, 210, slot(id, 16)))).Error().
				To(Succeed())
			Expect(w.Close()).To(Succeed())
		}
		BeforeEach(func() { start(head(5, 3)) })

		DescribeTable(
			"Should refuse a time that stored data reaches, and move no claim",
			func(ctx SpecContext, first, last telem.TimeStamp) {
				stored()
				w := open(clockWriter(300, false, 5))
				Expect(w.ClaimFor(ctx, first, last)).Error().To(SatisfyAll(
					MatchError(state.ErrWriteConflict),
					Equal(state.TakenError{Key: 5, First: 200, Last: 210}),
				))
				Expect(open(clockWriter(250, true, 5)).Close()).To(Succeed())
			},
			Entry("at its last stamp", telem.TimeStamp(210), telem.TimeStamp(210)),
			Entry("on both sides of it", telem.TimeStamp(150), telem.TimeStamp(250)),
			Entry("inside it", telem.TimeStamp(205), telem.TimeStamp(206)),
		)

		DescribeTable("Should claim a time that no stored data reaches",
			func(ctx SpecContext, first, last, room telem.TimeStamp) {
				stored()
				w := open(clockWriter(300, false, 5))
				Expect(w.ClaimFor(ctx, first, last)).To(Equal(room))
				Expect(s.OpenWriter(ctx, clockWriter(int64(first), false, 5))).Error().
					To(MatchError(claim.ErrHeld))
			},
			Entry(
				"before it",
				telem.TimeStamp(100), telem.TimeStamp(199), telem.TimeStamp(200),
			),
			Entry(
				"after it",
				telem.TimeStamp(211), telem.TimeStamp(220), telem.TimeStampMax,
			),
		)

		It("Should count the claim of a bounded writer with no data as taken", func(
			ctx SpecContext,
		) {
			open(clockWriter(200, true, 5))
			w := open(clockWriter(300, false, 5))
			Expect(w.ClaimFor(ctx, 199, 200)).Error().
				To(MatchError(state.TakenError{Key: 5, First: 200, Last: 200}))
			Expect(w.ClaimFor(ctx, 201, 210)).To(Equal(telem.TimeStampMax))
			Expect(w.ClaimFor(ctx, 100, 199)).To(Equal(telem.TimeStamp(200)))
		})
	})

	Describe("ClaimFrom", func() {
		BeforeEach(func() { start(head(5, 3)) })

		idle := func(bounded bool) state.WriterConfig {
			cfg := clockWriter(100, bounded, 5)
			cfg.Idle = true
			return cfg
		}
		from := func(start telem.TimeStamp) telem.TimeRange {
			return telem.TimeRange{Start: start, End: telem.TimeStampMax}
		}

		It("Should hold no time before it", func(ctx SpecContext) {
			w := open(idle(false))
			Expect(MustSucceed(
				s.BeginDelete([]uint32{5}, s.Drops(), 50, 300),
			).Release()).To(Succeed())
			b := open(clockWriter(200, true, 5))
			id := MustSucceed(b.NewSegment(5))
			n := MustSucceed(b.NewAlignment())
			Expect(b.Commit(nil, commit(2, n, 0, 200, 210, slot(id, 16)))).Error().
				To(Succeed())
			Expect(b.Close()).To(Succeed())
			Expect(w.ClaimFrom(ctx, 300)).To(Succeed())
			Expect(s.OpenWriter(ctx, clockWriter(350, true, 5))).Error().To(held(
				5, from(300), telem.TimeRange{Start: 350, End: 351}, false, BeNil(),
			))
			Expect(s.BeginDelete([]uint32{5}, s.Drops(), 290, 301)).Error().To(held(
				5, from(300), telem.TimeRange{Start: 300, End: 301}, false, BeNil(),
			))
		})

		It("Should refuse a second writer that is not bounded before it", func(
			ctx SpecContext,
		) {
			open(idle(false))
			Expect(s.OpenWriter(ctx, clockWriter(50, false, 5))).Error().
				To(MatchError(ContainSubstring("reaches the claim")))
			Expect(s.OpenWriter(ctx, idle(false))).Error().
				To(MatchError(ContainSubstring("reaches the claim")))
		})

		It("Should open a bounded writer inside a live claim, and refuse its commit "+
			"there", func(ctx SpecContext) {
			open(clockWriter(50, false, 5))
			b := open(idle(true))
			id := MustSucceed(b.NewSegment(5))
			n := MustSucceed(b.NewAlignment())
			Expect(b.ClaimFrom(ctx, 60)).To(Succeed())
			Expect(b.Commit(nil, commit(2, n, 0, 60, 70, slot(id, 16)))).Error().
				To(held(
					5, from(50), telem.TimeRange{Start: 60, End: 71}, true, BeNil(),
				))
		})

		It("Should wait for a delete that it reaches", func(ctx SpecContext) {
			w := open(idle(false))
			d := MustSucceed(s.BeginDelete([]uint32{5}, s.Drops(), 150, 250))
			claimed := make(chan error, 1)
			go func() { claimed <- w.ClaimFrom(ctx, 200) }()
			Consistently(claimed, 50*time.Millisecond).ShouldNot(Receive())
			Expect(d.Release()).To(Succeed())
			Eventually(claimed).Should(Receive(BeNil()))
		})

		// deleting opens an idle writer, and starts a ClaimFrom of it that waits for a
		// delete.
		deleting := func(ctx context.Context) (
			w *state.Writer,
			end func() error,
			claimed chan error,
		) {
			GinkgoHelper()
			w = open(idle(false))
			d := MustSucceed(s.BeginDelete([]uint32{5}, s.Drops(), 150, 250))
			claimed = make(chan error, 1)
			go func() { claimed <- w.ClaimFrom(ctx, 200) }()
			Consistently(claimed, 50*time.Millisecond).ShouldNot(Receive())
			return w, d.Release, claimed
		}

		It("Should hold no time when ctx ends during the wait for a delete, and start "+
			"at the next call", func(ctx SpecContext) {
			waitCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			w, end, claimed := deleting(waitCtx)
			cancel()
			Eventually(claimed).Should(Receive(MatchError(context.Canceled)))
			Expect(end()).To(Succeed())
			Expect(open(clockWriter(300, true, 5)).Close()).To(Succeed())
			Expect(w.ClaimFrom(ctx, 260)).To(Succeed())
			Expect(s.OpenWriter(ctx, clockWriter(300, true, 5))).Error().To(held(
				5, from(260), telem.TimeRange{Start: 300, End: 301}, false, BeNil(),
			))
		})

		It("Should fail when a request ahead of it fails the state", func(
			ctx SpecContext,
		) {
			// gate, once set, holds the next step until it closes.
			var gate atomic.Pointer[chan struct{}]
			start(head(5, 3), func(cfg *state.Config) {
				cfg.Executor = func(f func()) {
					go func() {
						if g := gate.Load(); g != nil {
							<-*g
						}
						f()
					}()
				}
			})
			w := open(idle(false))
			g := make(chan struct{})
			release := sync.OnceFunc(func() { close(g) })
			DeferCleanup(release)
			gate.Store(&g)
			Expect(a.durable([]log.Record{
				commit(2, 1, 0, 200, 210, slot(99, 16)),
			})).To(Succeed())
			claimed := make(chan error, 1)
			go func() { claimed <- w.ClaimFrom(ctx, 200) }()
			Consistently(claimed, 50*time.Millisecond).ShouldNot(Receive())
			release()
			Eventually(claimed).Should(Receive(refused()))
		})

		It("Should fail when the state closes during the wait for a delete", func(
			ctx SpecContext,
		) {
			_, _, claimed := deleting(ctx)
			stop()
			Eventually(claimed).
				Should(Receive(MatchError(ContainSubstring("state is closed"))))
		})

		It("Should keep the first start of the claim", func(ctx SpecContext) {
			w := open(idle(false))
			Expect(w.ClaimFrom(ctx, 200)).To(Succeed())
			Expect(w.ClaimFrom(ctx, 400)).To(Succeed())
			Expect(s.OpenWriter(ctx, clockWriter(250, true, 5))).Error().To(held(
				5, from(200), telem.TimeRange{Start: 250, End: 251}, false, BeNil(),
			))
		})

		It("Should start the claims that a handoff moved", func(ctx SpecContext) {
			first := open(clockWriter(50, false, 5))
			cfg := idle(false)
			cfg.Inheriting = true
			w := open(cfg)
			Expect(first.HandTo(ctx, w, []uint32{5})).To(BeTrue())
			Expect(open(clockWriter(200, true, 5)).Close()).To(Succeed())
			Expect(w.ClaimFrom(ctx, 150)).To(Succeed())
			Expect(s.OpenWriter(ctx, clockWriter(200, true, 5))).Error().To(held(
				5, from(150), telem.TimeRange{Start: 200, End: 201}, false, BeNil(),
			))
		})
	})

	Describe("ClaimFrom of a started writer", func() {
		BeforeEach(func() { start(head(5, 3)) })

		from := func(start telem.TimeStamp) telem.TimeRange {
			return telem.TimeRange{Start: start, End: telem.TimeStampMax}
		}

		It("Should move the claim back to first", func(ctx SpecContext) {
			w := open(clockWriter(100, false, 5))
			Expect(w.ClaimFrom(ctx, 60)).To(Succeed())
			Expect(s.BeginDelete([]uint32{5}, s.Drops(), 60, 61)).Error().To(held(
				5, from(60), telem.TimeRange{Start: 60, End: 61}, false, BeNil(),
			))
		})

		It("Should wait for a delete that the move reaches, then move", func(
			ctx SpecContext,
		) {
			w := open(clockWriter(100, false, 5))
			d := MustSucceed(s.BeginDelete([]uint32{5}, s.Drops(), 50, 80))
			claimed := make(chan error, 1)
			go func() { claimed <- w.ClaimFrom(ctx, 60) }()
			Consistently(claimed, 50*time.Millisecond).ShouldNot(Receive())
			Expect(d.Release()).To(Succeed())
			Eventually(claimed).Should(Receive(BeNil()))
			Expect(s.BeginDelete([]uint32{5}, s.Drops(), 60, 61)).Error().To(held(
				5, from(60), telem.TimeRange{Start: 60, End: 61}, false, BeNil(),
			))
		})

		It("Should keep the claim when ctx ends during the wait for a delete", func(
			ctx SpecContext,
		) {
			w := open(clockWriter(100, false, 5))
			d := MustSucceed(s.BeginDelete([]uint32{5}, s.Drops(), 50, 80))
			waitCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			claimed := make(chan error, 1)
			go func() { claimed <- w.ClaimFrom(waitCtx, 60) }()
			Consistently(claimed, 50*time.Millisecond).ShouldNot(Receive())
			cancel()
			Eventually(claimed).Should(Receive(MatchError(context.Canceled)))
			Expect(d.Release()).To(Succeed())
			Expect(MustSucceed(
				s.BeginDelete([]uint32{5}, s.Drops(), 60, 61),
			).Release()).To(Succeed())
		})

		It("Should refuse a move that reaches another live claim of the key, and "+
			"keep the claim", func(ctx SpecContext) {
			live := open(clockWriter(30, false, 5))
			cfg := clockWriter(100, true, 5)
			cfg.Idle = true
			b := open(cfg)
			Expect(b.ClaimFrom(ctx, 100)).To(Succeed())
			Expect(b.ClaimFrom(ctx, 60)).To(held(
				5, from(30), telem.TimeRange{Start: 60, End: 100}, false, BeNil(),
			))
			Expect(live.Close()).To(Succeed())
			Expect(MustSucceed(
				s.BeginDelete([]uint32{5}, s.Drops(), 60, 61),
			).Release()).To(Succeed())
		})

		It("Should move over a bounded claim, whose commit then fails", func(
			ctx SpecContext,
		) {
			w := open(clockWriter(100, false, 5))
			b := open(clockWriter(70, true, 5))
			id := MustSucceed(b.NewSegment(5))
			n := MustSucceed(b.NewAlignment())
			Expect(w.ClaimFrom(ctx, 60)).To(Succeed())
			Expect(b.Commit(nil, commit(2, n, 0, 70, 80, slot(id, 16)))).Error().
				To(held(
					5, from(60), telem.TimeRange{Start: 70, End: 81}, true, BeNil(),
				))
		})
	})

	Describe("Claims", func() {
		BeforeEach(func() { start(head(5, 3)) })

		It("Should refuse a second writer that is not bounded on a key", func() {
			first := clockWriter(100, false, 5)
			first.Holder = "first"
			open(first)
			Expect(
				s.OpenWriter(context.Background(), clockWriter(200, false, 5)),
			).Error().
				To(SatisfyAll(
					held(
						5,
						telem.TimeRange{Start: 100, End: telem.TimeStampMax},
						telem.TimeRange{Start: 200, End: telem.TimeStampMax},
						false,
						"first",
					),
					MatchError(
						ContainSubstring(
							"reaches the claim of another writer from 100",
						),
					),
				))
		})

		It("Should name the first key of the writer, in its order, that reaches "+
			"a claim", func() {
			open(clockWriter(100, false, 5, 6, 7, 8, 9, 10, 11, 12))
			Expect(s.OpenWriter(
				context.Background(),
				clockWriter(200, false, 12, 11, 10, 9, 8, 7, 6, 5),
			)).Error().To(held(
				12,
				telem.TimeRange{Start: 100, End: telem.TimeStampMax},
				telem.TimeRange{Start: 200, End: telem.TimeStampMax},
				false,
				BeNil(),
			))
		})

		It("Should give an inheriting writer no claim on each key that another "+
			"writer holds", func() {
			open(clockWriter(100, false, 5, 6, 7, 8, 9, 10, 11, 12))
			cfg := clockWriter(200, false, 12, 11, 10, 9, 8, 7, 6, 5)
			cfg.Inheriting = true
			w := open(cfg)
			for key := uint32(5); key <= 12; key++ {
				Expect(w.Unclaimed(key)).To(held(
					key,
					telem.TimeRange{Start: 100, End: telem.TimeStampMax},
					telem.TimeRange{Start: 200, End: telem.TimeStampMax},
					false,
					BeNil(),
				))
			}
		})

		It("Should refuse a bounded writer that starts inside another claim", func() {
			open(clockWriter(100, false, 5))
			Expect(
				s.OpenWriter(context.Background(), clockWriter(150, true, 5)),
			).Error().
				To(SatisfyAll(
					held(
						5,
						telem.TimeRange{Start: 100, End: telem.TimeStampMax},
						telem.TimeRange{Start: 150, End: 151},
						false,
						BeNil(),
					),
					MatchError(ContainSubstring("reaches the claim")),
				))
		})

		It("Should open a bounded writer before every claim, "+
			"and refuse its commit that reaches one", func() {
			open(clockWriter(100, false, 5))
			b := open(clockWriter(50, true, 5))
			id := MustSucceed(b.NewSegment(5))
			n := MustSucceed(b.NewAlignment())
			Expect(
				b.Commit(nil, commit(2, n, 0, 60, 70, slot(id, 16))),
			).Error().
				To(Succeed())
			Expect(b.Commit(nil, commit(2, n, 2, 90, 100, slot(id, 32)))).Error().
				To(MatchError(ContainSubstring(
					"reaches the claim of another writer from 100",
				)))
		})

		It("Should make no record of a commit visible when a later record reaches "+
			"the claim of another writer", func() {
			open(clockWriter(100, false, 5))
			b := open(clockWriter(50, true, 5))
			id := MustSucceed(b.NewSegment(5))
			n := MustSucceed(b.NewAlignment())
			before := commit(2, n, 0, 60, 70, slot(id, 16))
			Expect(
				b.Commit(nil, before, commit(2, n, 2, 90, 100, slot(id, 32))),
			).Error().
				To(SatisfyAll(
					held(
						5,
						telem.TimeRange{Start: 100, End: telem.TimeStampMax},
						telem.TimeRange{Start: 100, End: 101},
						true,
						BeNil(),
					),
					MatchError(ContainSubstring(
						"reaches the claim of another writer from 100",
					)),
				))
			Expect(pointerList(segments(s.Channel(5))[0].Pointers)).To(BeEmpty())
			Expect(b.Commit(nil, before)).Error().To(Succeed())
			Expect(pointerList(segments(s.Channel(5))[0].Pointers)).
				To(Equal([]state.Pointer{pointer(n, 0, 60, 70, 0, 16, 2)}))
		})

		It("Should name the claim of an open writer over its stored data in a "+
			"refused commit", func() {
			l := open(clockWriter(100, false, 5))
			lid := MustSucceed(l.NewSegment(5))
			ln := MustSucceed(l.NewAlignment())
			Expect(
				l.Commit(nil, commit(2, ln, 0, 110, 120, slot(lid, 16))),
			).Error().To(Succeed())
			b := open(clockWriter(50, true, 5))
			id := MustSucceed(b.NewSegment(5))
			n := MustSucceed(b.NewAlignment())
			Expect(
				b.Commit(nil, commit(2, n, 0, 60, 70, slot(id, 16))),
			).Error().
				To(Succeed())
			Expect(b.Commit(nil, commit(2, n, 2, 90, 130, slot(id, 32)))).Error().
				To(MatchError(ContainSubstring(
					"reaches the claim of another writer from 110",
				)))
		})

		It("Should open a live writer over a bounded claim, "+
			"and refuse the commit that reaches it", func() {
			open(clockWriter(50, true, 5))
			w := open(clockWriter(40, false, 5))
			id := MustSucceed(w.NewSegment(5))
			n := MustSucceed(w.NewAlignment())
			Expect(
				w.Commit(nil, commit(2, n, 0, 45, 50, slot(id, 16))),
			).Error().
				To(SatisfyAll(
					held(
						5,
						telem.TimeRange{Start: 50, End: 51},
						telem.TimeRange{Start: 50, End: 51},
						true,
						BeNil(),
					),
					MatchError(ContainSubstring("reaches the claim")),
				))
		})

		It("Should refuse a writer that starts inside stored data", func() {
			w := open(clockWriter(100, false, 5))
			id := MustSucceed(w.NewSegment(5))
			n := MustSucceed(w.NewAlignment())
			Expect(
				w.Commit(nil, commit(2, n, 0, 100, 110, slot(id, 16))),
			).Error().
				To(Succeed())
			Expect(w.Close()).To(Succeed())
			Expect(
				s.OpenWriter(context.Background(), clockWriter(105, true, 5)),
			).Error().
				To(SatisfyAll(
					conflict(),
					MatchError(
						ContainSubstring("inside its stored data from 100 to 110"),
					),
				))
		})

		It("Should move a live claim back to its first stamp, over time no one wrote",
			func() {
				w := open(clockWriter(100, false, 5))
				id := MustSucceed(w.NewSegment(5))
				n := MustSucceed(w.NewAlignment())
				Expect(
					w.Commit(nil, commit(2, n, 0, 50, 60, slot(id, 16))),
				).Error().To(Succeed())
				Expect(
					s.OpenWriter(context.Background(), clockWriter(70, true, 5)),
				).Error().
					To(SatisfyAll(
						held(
							5,
							telem.TimeRange{Start: 50, End: telem.TimeStampMax},
							telem.TimeRange{Start: 70, End: 71},
							false,
							BeNil(),
						),
						MatchError(ContainSubstring("reaches the claim")),
					))
			})

		It("Should free the time before the first commit of a live writer's new "+
			"stretch for a bounded writer", func() {
			w := open(clockWriter(10, false, 5))
			id := MustSucceed(w.NewSegment(5))
			n := MustSucceed(w.NewAlignment())
			Expect(
				w.Commit(nil, commit(2, n, 0, 10, 11, slot(id, 16))),
			).Error().
				To(Succeed())
			Expect(
				s.OpenWriter(context.Background(), clockWriter(15, true, 5)),
			).Error().To(SatisfyAll(
				held(
					5,
					telem.TimeRange{Start: 10, End: telem.TimeStampMax},
					telem.TimeRange{Start: 15, End: 16},
					false,
					BeNil(),
				),
				MatchError(ContainSubstring("reaches the claim")),
			))
			m := MustSucceed(w.NewAlignment())
			Expect(
				w.Commit(nil, commit(2, m, 0, 20, 21, slot(id, 32))),
			).Error().
				To(Succeed())
			open(clockWriter(15, true, 5))
		})

		It("Should free the time before the first commit of a live writer for a "+
			"bounded writer", func() {
			w := open(clockWriter(10, false, 5))
			id := MustSucceed(w.NewSegment(5))
			n := MustSucceed(w.NewAlignment())
			Expect(
				w.Commit(nil, commit(2, n, 0, 100, 101, slot(id, 16))),
			).Error().
				To(Succeed())
			open(clockWriter(20, true, 5))
		})

		It("Should move a live claim back to the first commit of a new stretch that "+
			"starts before the last one", func() {
			w := open(clockWriter(10, false, 5))
			id := MustSucceed(w.NewSegment(5))
			n := MustSucceed(w.NewAlignment())
			Expect(
				w.Commit(nil, commit(2, n, 0, 20, 21, slot(id, 16))),
			).Error().
				To(Succeed())
			m := MustSucceed(w.NewAlignment())
			Expect(
				w.Commit(nil, commit(2, m, 0, 10, 11, slot(id, 32))),
			).Error().
				To(Succeed())
			Expect(
				s.OpenWriter(context.Background(), clockWriter(15, true, 5)),
			).Error().To(held(
				5,
				telem.TimeRange{Start: 10, End: telem.TimeStampMax},
				telem.TimeRange{Start: 15, End: 16},
				false,
				BeNil(),
			))
		})

		It("Should free the time between the stretches of a bounded writer", func() {
			b := open(clockWriter(10, true, 5))
			id := MustSucceed(b.NewSegment(5))
			n := MustSucceed(b.NewAlignment())
			Expect(
				b.Commit(nil, commit(2, n, 0, 10, 11, slot(id, 16))),
			).Error().
				To(Succeed())
			m := MustSucceed(b.NewAlignment())
			Expect(
				b.Commit(nil, commit(2, m, 0, 20, 21, slot(id, 32))),
			).Error().
				To(Succeed())
			open(clockWriter(15, true, 5))
		})

		It(
			"Should move a live claim to the first stamp of a new stretch that a commit "+
				"of two records starts",
			func() {
				w := open(clockWriter(10, false, 5, 6))
				clk, data := MustSucceed(w.NewSegment(5)), MustSucceed(w.NewSegment(6))
				n := MustSucceed(w.NewAlignment())
				Expect(
					w.Commit(
						nil,
						commit(2, n, 0, 10, 11, slot(clk, 16), slot(data, 16)),
					),
				).Error().
					To(Succeed())
				m := MustSucceed(w.NewAlignment())
				Expect(w.Commit(
					nil,
					commit(2, m, 0, 20, 21, slot(data, 32)),
					commit(1, m, 0, 22, 22, slot(clk, 24)),
				)).Error().To(Succeed())
				open(clockWriter(15, true, 5))
				Expect(
					s.OpenWriter(context.Background(), clockWriter(21, true, 5)),
				).Error().To(SatisfyAll(
					held(
						5,
						telem.TimeRange{Start: 20, End: telem.TimeStampMax},
						telem.TimeRange{Start: 21, End: 22},
						false,
						BeNil(),
					),
					MatchError(
						ContainSubstring("reaches the claim of another writer from 20"),
					),
				))
			},
		)

		Describe("With a key that a commit leaves out", func() {
			var (
				w               *state.Writer
				clk, data, late uint64
				first           uint32
				withheld        = []uint32{7}
			)
			// commitOn commits two samples of the clock and the data, stamped at and
			// at+1, as the start of stretch n.
			commitOn := func(withheld []uint32, n uint32, at int64, length uint32) {
				GinkgoHelper()
				Expect(w.Commit(withheld, commit(
					2, n, 0, at, at+1, slot(clk, length), slot(data, length),
				))).Error().To(Succeed())
			}
			BeforeEach(func() {
				w = open(clockWriter(10, false, 5, 6, 7))
				clk = MustSucceed(w.NewSegment(5))
				data = MustSucceed(w.NewSegment(6))
				late = MustSucceed(w.NewSegment(7))
				first = MustSucceed(w.NewAlignment())
			})

			It(
				"Should keep the time of the withheld samples of the key claimed",
				func() {
					commitOn(withheld, first, 10, 16)
					commitOn(withheld, MustSucceed(w.NewAlignment()), 20, 32)
					Expect(
						s.OpenWriter(context.Background(), clockWriter(15, true, 7)),
					).Error().To(held(
						7,
						telem.TimeRange{Start: 10, End: telem.TimeStampMax},
						telem.TimeRange{Start: 15, End: 16},
						false,
						BeNil(),
					))
					open(clockWriter(15, true, 6))
				},
			)

			It("Should free the time before the new stretch when the key withholds no "+
				"samples", func() {
				commitOn(nil, first, 10, 16)
				commitOn(nil, MustSucceed(w.NewAlignment()), 20, 32)
				open(clockWriter(15, true, 7))
			})

			DescribeTable(
				"Should claim the withheld samples of a live writer that stores "+
					"before the start of its claim",
				func(store func()) {
					store()
					Expect(
						s.OpenWriter(context.Background(), clockWriter(5, true, 7)),
					).Error().To(held(
						7,
						telem.TimeRange{Start: 4, End: telem.TimeStampMax},
						telem.TimeRange{Start: 5, End: 6},
						false,
						BeNil(),
					))
				},
				Entry("in one stretch", func() { commitOn(withheld, first, 4, 16) }),
				Entry("in the first of two stretches", func() {
					second := MustSucceed(w.NewAlignment())
					Expect(w.Commit(
						withheld,
						commit(2, first, 0, 4, 5, slot(clk, 16), slot(data, 16)),
						commit(2, second, 0, 20, 21, slot(clk, 32), slot(data, 32)),
					)).Error().To(Succeed())
				}),
			)

			DescribeTable(
				"Should free the time between the stretches for each key once a "+
					"later commit stores the withheld samples",
				func(both bool) {
					commitOn(withheld, first, 10, 16)
					second := MustSucceed(w.NewAlignment())
					commitOn(withheld, second, 20, 32)
					commits := []*log.Commit{
						commit(2, first, 0, 10, 11, slot(late, 16)),
					}
					if both {
						commits = append(
							commits,
							commit(2, second, 0, 20, 21, slot(late, 32)),
						)
					}
					Expect(w.Commit(nil, commits...)).Error().To(Succeed())
					open(clockWriter(15, true, 5, 6, 7))
				},
				Entry("of both stretches", true),
				Entry("of the earlier stretch only", false),
			)

			It("Should leave the time that a commit freed to another writer after a "+
				"commit of the earlier samples of a different key", func() {
				commitOn(withheld, first, 10, 16)
				commitOn(withheld, MustSucceed(w.NewAlignment()), 20, 32)
				other := open(clockWriter(15, true, 6))
				id := MustSucceed(other.NewSegment(6))
				n := MustSucceed(other.NewAlignment())
				Expect(w.Commit(
					[]uint32{6},
					commit(2, first, 0, 10, 11, slot(late, 16)),
				)).Error().To(Succeed())
				Expect(
					other.Commit(nil, commit(2, n, 0, 15, 16, slot(id, 16))),
				).Error().To(Succeed())
			})
		})

		It("Should keep the claim of a live writer across later commits of one stretch",
			func() {
				w := open(clockWriter(5, false, 5))
				id := MustSucceed(w.NewSegment(5))
				n := MustSucceed(w.NewAlignment())
				Expect(
					w.Commit(nil, commit(2, n, 0, 10, 11, slot(id, 16))),
				).Error().To(Succeed())
				Expect(
					w.Commit(nil, commit(2, n, 2, 20, 21, slot(id, 32))),
				).Error().To(Succeed())
				b := open(clockWriter(1, true, 5))
				bid := MustSucceed(b.NewSegment(5))
				m := MustSucceed(b.NewAlignment())
				Expect(
					b.Commit(nil, commit(2, m, 0, 12, 13, slot(bid, 16))),
				).Error().To(SatisfyAll(
					held(
						5,
						telem.TimeRange{Start: 10, End: telem.TimeStampMax},
						telem.TimeRange{Start: 12, End: 14},
						true,
						BeNil(),
					),
					MatchError(
						ContainSubstring("reaches the claim of another writer from 10"),
					),
				))
			})

		DescribeTable("Should refuse a writer of a key with a live delete intent as "+
			"not found", func(cfg state.WriterConfig) {
			durable(&log.Intent{Key: 5})
			Expect(s.OpenWriter(context.Background(), cfg)).Error().To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(ContainSubstring("key 5 has a delete intent")),
			))
		},
			Entry("a key that it writes", clockWriter(100, false, 5)),
			Entry("the clock that it pins", state.WriterConfig{
				Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
				Clock: 5,
				Start: 100,
			}),
		)

		It("Should let another writer claim a key after Close", func() {
			w := open(clockWriter(100, false, 5))
			Expect(w.Close()).To(Succeed())
			open(clockWriter(200, false, 5))
		})

		It("Should report the intents that open writers write or pin as claimed, "+
			"until they close, with the durable state", func() {
			w := open(clockWriter(100, false, 5))
			d := open(state.WriterConfig{
				Keys:  []state.WriterKey{{Key: 7, DataType: 4}},
				Clock: 6,
				Start: 100,
			})
			durable(
				&log.Intent{Key: 5},
				&log.Intent{Key: 6},
				&log.Intent{Key: 7},
				&log.Intent{Key: 8},
			)
			snapshot, claimed := MustSucceed2(s.Claimed())
			Expect(snapshot.Intents).To(Equal([]uint32{5, 6, 7, 8}))
			Expect(claimed).To(Equal(set.New[uint32](5, 6, 7)))
			Expect(w.Close()).To(Succeed())
			Expect(d.Close()).To(Succeed())
			_, claimed = MustSucceed2(s.Claimed())
			Expect(claimed).To(BeEmpty())
		})

		It("Should pin the clock of a writer of data against stored stamps, with no "+
			"conflict with the clock's writer", func() {
			c := open(clockWriter(100, false, 5))
			clockID := MustSucceed(c.NewSegment(5))
			n := MustSucceed(c.NewAlignment())
			Expect(
				c.Commit(nil, commit(2, n, 0, 150, 160, slot(clockID, 16))),
			).Error().To(Succeed())
			d := open(state.WriterConfig{
				Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
				Clock: 5,
				Start: 150,
			})
			id := MustSucceed(d.NewSegment(6))
			Expect(
				d.Commit(nil, commit(2, n, 0, 150, 160, slot(id, 16))),
			).Error().
				To(Succeed())
		})
	})

	Describe("Data against stored stamps", func() {
		var (
			n          uint32
			clock      *state.Writer
			clockID    uint64
			clockStamp *log.Commit
			data       *state.Writer
			id         uint64
		)
		BeforeEach(func() {
			start(head(10, 4))
			clock = open(clockWriter(100, false, 5))
			clockID = MustSucceed(clock.NewSegment(5))
			n = MustSucceed(clock.NewAlignment())
			clockStamp = commit(3, n, 0, 100, 120, slot(clockID, 24))
			Expect(clock.Commit(nil, clockStamp)).Error().To(Succeed())
			data = open(state.WriterConfig{
				Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
				Clock: 5,
				Start: 100,
			})
			id = MustSucceed(data.NewSegment(6))
		})

		It("Should commit a sample on an inner stamp of the clock", func() {
			Expect(
				data.Commit(nil, commit(1, n, 1, 110, 110, slot(id, 8))),
			).Error().To(Succeed())
		})

		It("Should claim a key from the last stretch of its samples once no earlier "+
			"sample of it waits for a commit", func() {
			m := MustSucceed(clock.NewAlignment())
			Expect(
				clock.Commit(nil, commit(1, m, 0, 200, 200, slot(clockID, 32))),
			).Error().
				To(Succeed())
			w := open(state.WriterConfig{
				Keys: []state.WriterKey{
					{Key: 7, DataType: 4},
					{Key: 8, DataType: 4},
				},
				Clock: 5,
				Start: 100,
			})
			prompt, late := MustSucceed(w.NewSegment(7)), MustSucceed(w.NewSegment(8))
			Expect(w.Commit(
				[]uint32{8},
				commit(3, n, 0, 100, 120, slot(prompt, 24)),
				commit(1, m, 0, 200, 200, slot(prompt, 32)),
			)).Error().To(Succeed())
			Expect(open(clockWriter(150, true, 7)).Close()).To(Succeed())
			Expect(
				s.OpenWriter(context.Background(), clockWriter(150, true, 8)),
			).Error().To(held(
				8,
				telem.TimeRange{Start: 100, End: telem.TimeStampMax},
				telem.TimeRange{Start: 150, End: 151},
				false,
				BeNil(),
			))
			Expect(
				w.Commit(nil, commit(3, n, 0, 100, 120, slot(late, 24))),
			).Error().To(Succeed())
			open(clockWriter(150, true, 7, 8))
		})

		It(
			"Should keep the stamps of its earlier commits from a delete after a commit "+
				"in a later stretch of the clock",
			func() {
				m := MustSucceed(clock.NewAlignment())
				Expect(
					clock.Commit(nil, commit(1, m, 0, 200, 200, slot(clockID, 32))),
				).Error().
					To(Succeed())
				Expect(
					data.Commit(nil, commit(3, n, 0, 100, 120, slot(id, 24))),
				).Error().To(Succeed())
				Expect(
					data.Commit(nil, commit(1, m, 0, 200, 200, slot(id, 32))),
				).Error().To(Succeed())
				Expect(s.BeginDelete([]uint32{5}, s.Drops(), 100, 120)).Error().To(held(
					5,
					telem.TimeRange{Start: 100, End: telem.TimeStampMax},
					telem.TimeRange{Start: 100, End: 120},
					false,
					BeNil(),
				))
			},
		)

		DescribeTable(
			"Should refuse a commit unless the clock holds its stamps",
			func(samples, number, offset uint32, first, last int64) {
				Expect(data.Commit(nil, commit(samples, n+number, offset, first, last,
					slot(id, samples*8)))).Error().To(SatisfyAll(
					MatchError(index.ErrDiscontinuous),
					MatchError(ContainSubstring("finds no stored stamps of clock 5")),
				))
			},
			Entry("at an alignment number the clock does not hold", uint32(1),
				uint32(1), uint32(0), int64(100), int64(100)),
			Entry("past the last stamp of the clock", uint32(4), uint32(0), uint32(0),
				int64(100), int64(130)),
			Entry("at a first stamp that is not the clock's", uint32(1), uint32(0),
				uint32(0), int64(105), int64(105)),
			Entry("at a first stamp that is not the clock's, and a last stamp that is",
				uint32(2), uint32(0), uint32(0), int64(105), int64(110)),
			Entry("at a last stamp that is not the clock's", uint32(3), uint32(0),
				uint32(0), int64(100), int64(125)),
			Entry("at an inner stamp outside the pointer of the clock", uint32(1),
				uint32(0), uint32(1), int64(130), int64(130)),
		)

		It("Should refuse a commit across a hole in a stretch of the clock", func() {
			c := open(clockWriter(200, false, 7))
			first := MustSucceed(c.NewSegment(7))
			m := MustSucceed(c.NewAlignment())
			Expect(
				c.Commit(nil, commit(2, m, 0, 200, 210, slot(first, 16))),
			).Error().To(Succeed())
			MustSucceed(c.Seal(7))
			second := MustSucceed(c.NewSegment(7))
			Expect(
				c.Commit(nil, commit(2, m, 3, 230, 240, slot(second, 16))),
			).Error().To(Succeed())
			d := open(state.WriterConfig{
				Keys:  []state.WriterKey{{Key: 8, DataType: 4}},
				Clock: 7,
				Start: 200,
			})
			dataID := MustSucceed(d.NewSegment(8))
			Expect(d.Commit(nil, commit(5, m, 0, 200, 240, slot(dataID, 40)))).Error().
				To(SatisfyAll(
					MatchError(index.ErrDiscontinuous),
					MatchError(ContainSubstring("finds no stored stamps of clock 7")),
				))
		})

		It("Should commit across two segments of the clock in one stretch", func() {
			c := open(clockWriter(200, false, 7))
			first := MustSucceed(c.NewSegment(7))
			m := MustSucceed(c.NewAlignment())
			Expect(
				c.Commit(nil, commit(2, m, 0, 200, 210, slot(first, 16))),
			).Error().To(Succeed())
			MustSucceed(c.Seal(7))
			second := MustSucceed(c.NewSegment(7))
			Expect(
				c.Commit(nil, commit(2, m, 2, 220, 230, slot(second, 16))),
			).Error().To(Succeed())
			d := open(state.WriterConfig{
				Keys:  []state.WriterKey{{Key: 8, DataType: 4}},
				Clock: 7,
				Start: 200,
			})
			dataID := MustSucceed(d.NewSegment(8))
			Expect(
				d.Commit(nil, commit(4, m, 0, 200, 230, slot(dataID, 32))),
			).Error().To(Succeed())
		})

		It("Should find durable stamps in a pointer of the clock that a later commit "+
			"extends, and not the stamps of the extension", func() {
			durable(create(clockID, 5, 5), clockStamp)
			Expect(
				clock.Commit(nil, commit(1, n, 3, 130, 130, slot(clockID, 32))),
			).Error().
				To(Succeed())
			inner := commit(1, n, 1, 110, 110, slot(id, 8))
			Expect(data.Commit(nil, inner)).Error().To(Succeed())
			Expect(data.StampsDurable(inner)).To(Succeed())
			extended := commit(2, n, 2, 120, 130, slot(id, 24))
			Expect(data.Commit(nil, extended)).Error().To(Succeed())
			Expect(data.StampsDurable(extended)).To(SatisfyAll(
				MatchError(index.ErrDiscontinuous),
				MatchError(ContainSubstring(
					"clock 5 has not made the stamps from 120 to 130 durable",
				)),
			))
		})

		It("Should end a wait for stamps at its context while the clock's commit is "+
			"not durable, and at once when it is", func() {
			c := commit(1, n, 1, 110, 110, slot(id, 8))
			Expect(data.Commit(nil, c)).Error().To(Succeed())
			ctx, cancel := context.WithTimeout(
				context.Background(),
				50*time.Millisecond,
			)
			defer cancel()
			undurable := MatchError(ContainSubstring(
				"clock 5 has not made the stamps from 110 to 110 durable",
			))
			Expect(data.WaitStamps(ctx, c)).
				To(SatisfyAll(MatchError(context.DeadlineExceeded), undurable))
			Expect(data.StampsDurable(c)).
				To(SatisfyAll(MatchError(state.ErrStampsNotDurable), undurable))
			durable(create(clockID, 5, 5), clockStamp)
			Expect(data.WaitStamps(context.Background(), c)).To(Succeed())
			Expect(data.StampsDurable(c)).To(Succeed())
		})

		It("Should end a parked wait for stamps at the durable apply of the clock's "+
			"commit", func() {
			c := commit(1, n, 1, 110, 110, slot(id, 8))
			Expect(data.Commit(nil, c)).Error().To(Succeed())
			waited := make(chan error, 1)
			go func() { waited <- data.WaitStamps(context.Background(), c) }()
			Consistently(waited, 50*time.Millisecond).ShouldNot(Receive())
			durable(create(clockID, 5, 5), clockStamp)
			Eventually(waited).Should(Receive(BeNil()))
		})

		It("Should take back the visible data whose stamps the clock takes back, in "+
			"the same step, and fail its wait", func() {
			c := commit(1, n, 1, 110, 110, slot(id, 8))
			Expect(data.Commit(nil, c)).Error().To(Succeed())
			waited := make(chan error, 1)
			go func() { waited <- data.WaitStamps(context.Background(), c) }()
			Consistently(waited, 50*time.Millisecond).ShouldNot(Receive())
			MustSucceed2(clock.TakeBack())
			Expect(segments(s.Channel(6))).To(ContainElement(
				HaveField("Pointers", WithTransform(pointerList, BeEmpty())),
			))
			tookBack := SatisfyAll(
				MatchError(index.ErrDiscontinuous),
				Not(MatchError(state.ErrStampsNotDurable)),
				MatchError(
					ContainSubstring("clock 5 took back the stamps from 110 to 110"),
				),
			)
			Eventually(waited).Should(Receive(tookBack))
			Expect(data.StampsDurable(c)).To(tookBack)
		})

		It("Should return as taken the visible data whose stamps the clock takes "+
			"back, and not again at the data's own take back", func() {
			Expect(
				data.Commit(nil, commit(1, n, 1, 110, 110, slot(id, 8))),
			).Error().To(Succeed())
			_, taken := MustSucceed2(clock.TakeBack())
			Expect(taken).To(Equal([]state.Taken{
				{Key: 5, TimeRange: telem.TimeStamp(100).Range(121)},
				{Key: 6, TimeRange: telem.TimeStamp(110).Range(111)},
			}))
			_, taken = MustSucceed2(data.TakeBack())
			Expect(taken).To(BeEmpty())
		})

		It("Should take back the data of a segment that the data writer sealed "+
			"before its Seal is durable, keep it sealed, and give its Seal at the "+
			"data's own take back", func() {
			Expect(
				data.Commit(nil, commit(1, n, 1, 110, 110, slot(id, 8))),
			).Error().To(Succeed())
			durable(create(id, 6, 5))
			MustSucceed(data.Seal(6))
			_, taken := MustSucceed2(clock.TakeBack())
			Expect(taken).To(ContainElement(
				state.Taken{Key: 6, TimeRange: telem.TimeStamp(110).Range(111)},
			))
			Expect(segments(s.Channel(6))).To(ConsistOf(SatisfyAll(
				HaveField("ID", id),
				HaveField("Sealed", true),
				HaveField("Length", BeZero()),
				HaveField("Pointers", WithTransform(pointerList, BeEmpty())),
			)))
			seals, taken := MustSucceed2(data.TakeBack())
			Expect(taken).To(BeEmpty())
			Expect(seals).To(ConsistOf(SatisfyAll(
				HaveField("Segment", id),
				HaveField("Length", BeZero()),
			)))
		})

		It("Should take back the visible data whose stamps lie in a segment that the "+
			"clock sealed, when the clock also holds an open segment with later "+
			"stamps", func() {
			Expect(
				data.Commit(nil, commit(1, n, 1, 110, 110, slot(id, 8))),
			).Error().To(Succeed())
			MustSucceed(clock.Seal(5))
			later := MustSucceed(clock.NewSegment(5))
			m := MustSucceed(clock.NewAlignment())
			Expect(
				clock.Commit(nil, commit(1, m, 0, 200, 200, slot(later, 8))),
			).Error().To(Succeed())
			_, taken := MustSucceed2(clock.TakeBack())
			Expect(taken).To(ConsistOf(
				state.Taken{Key: 5, TimeRange: telem.TimeStamp(100).Range(121)},
				state.Taken{Key: 5, TimeRange: telem.TimeStamp(200).Range(201)},
				state.Taken{Key: 6, TimeRange: telem.TimeStamp(110).Range(111)},
			))
			Expect(segments(s.Channel(6))).To(ConsistOf(
				HaveField("Pointers", WithTransform(pointerList, BeEmpty())),
			))
		})

		Context("When a delete claims stamps of the clock", func() {
			var d *state.Delete
			BeforeEach(func() {
				durable(create(clockID, 5, 5), clockStamp)
				Expect(clock.Close()).To(Succeed())
				Expect(data.Close()).To(Succeed())
				d = MustSucceed(s.BeginDelete([]uint32{5}, s.Drops(), 110, 121))
			})

			// tombstone logs the delete of the stamps from 110 to 121.
			tombstone := func() {
				GinkgoHelper()
				Expect(d.Log([]*log.Tombstone{{
					Key:   5,
					Start: 110,
					End:   121,
					Left: &log.Cut{
						Segment:   clockID,
						Offset:    8,
						Alignment: uint64(telem.NewAlignment(n, 1)),
						Stamp:     100,
					},
				}})).To(Succeed())
			}

			dataWriter := func(bounded bool) state.WriterConfig {
				return state.WriterConfig{
					Keys:    []state.WriterKey{{Key: 6, DataType: 4}},
					Clock:   5,
					Start:   100,
					Bounded: bounded,
				}
			}

			It("Should refuse a commit of a bounded writer, so no visible sample "+
				"loses its stamps to the delete", func() {
				data = open(dataWriter(true))
				id = MustSucceed(data.NewSegment(6))
				deleted := telem.TimeRange{Start: 110, End: 121}
				Expect(
					data.Commit(nil, commit(2, n, 1, 110, 120, slot(id, 16))),
				).Error().
					To(held(5, deleted, deleted, true))
				tombstone()
				_, visible := s.Channel(6).At(0)
				Expect(visible).To(BeFalse())
			})

			It("Should wait to open a writer that is not bounded until the delete "+
				"ends", func(ctx SpecContext) {
				opened := make(chan error, 1)
				go func() {
					defer GinkgoRecover()
					_, err := s.OpenWriter(ctx, dataWriter(false))
					opened <- err
				}()
				Consistently(opened, 50*time.Millisecond).ShouldNot(Receive())
				tombstone()
				Eventually(opened).Should(Receive(BeNil()))
			})

			It("Should wait to open the next writer of a handoff at a start that the "+
				"delete reaches until the delete ends", func(ctx SpecContext) {
				data = open(dataWriter(true))
				next := dataWriter(true)
				next.Start, next.Inheriting = 115, true
				opened := make(chan error, 1)
				go func() {
					defer GinkgoRecover()
					_, err := s.OpenWriter(ctx, next)
					opened <- err
				}()
				Consistently(opened, 50*time.Millisecond).ShouldNot(Receive())
				tombstone()
				Eventually(opened).Should(Receive(BeNil()))
			})
		})
	})

	Describe("HandTo", func() {
		var (
			id uint64
			n  uint32
		)
		BeforeEach(func() { start(head(5, 3)) })

		// committed opens a writer of keys from 100 that the holder "first" holds, and
		// commits stamps 100 and 110 of the first key in segment id.
		committed := func(bounded bool, keys ...uint32) *state.Writer {
			GinkgoHelper()
			cfg := clockWriter(100, bounded, keys...)
			cfg.Holder = "first"
			w := open(cfg)
			id = MustSucceed(w.NewSegment(keys[0]))
			n = MustSucceed(w.NewAlignment())
			Expect(
				w.Commit(nil, commit(2, n, 0, 100, 110, slot(id, 16))),
			).Error().
				To(Succeed())
			return w
		}
		// next opens an inheriting writer of keys from start that the holder "next"
		// holds.
		next := func(start int64, keys ...uint32) *state.Writer {
			GinkgoHelper()
			cfg := clockWriter(start, false, keys...)
			cfg.Holder = "next"
			cfg.Inheriting = true
			return open(cfg)
		}

		It("Should open an inheriting writer with no claim on a key that another "+
			"writer holds",
			func() {
				committed(false, 5)
				w := next(120, 5)
				Expect(w.Unclaimed(5)).To(held(
					5,
					telem.TimeRange{Start: 100, End: telem.TimeStampMax},
					telem.TimeRange{Start: 120, End: telem.TimeStampMax},
					false,
					"first",
				))
				_, ok := MustSucceed2(w.Held(5))
				Expect(ok).To(BeFalse())
			})

		It("Should move the claims and the open segments of a writer to the next "+
			"writer", func(ctx SpecContext) {
			first := committed(false, 5)
			w := next(120, 5)
			Expect(first.HandTo(ctx, w, []uint32{5})).To(BeTrue())
			Expect(w.Unclaimed(5)).To(Succeed())
			Expect(first.Unclaimed(5)).To(held(
				5,
				telem.TimeRange{Start: 120, End: telem.TimeStampMax},
				telem.TimeRange{Start: 120, End: telem.TimeStampMax},
				false,
				"next",
			))
			seg, ok := MustSucceed2(w.Held(5))
			Expect(ok).To(BeTrue())
			Expect(seg.ID).To(Equal(id))
			Expect(
				w.Commit(nil, commit(2, n, 2, 120, 130, slot(id, 32))),
			).Error().
				To(Succeed())
			Expect(s.OpenWriter(ctx, clockWriter(200, false, 5))).Error().To(held(
				5,
				telem.TimeRange{Start: 120, End: telem.TimeStampMax},
				telem.TimeRange{Start: 200, End: telem.TimeStampMax},
				false,
				"next",
			))
		})

		It("Should move one key to a writer that does not list it, and keep the others",
			func(ctx SpecContext) {
				first := committed(false, 5, 6)
				w := open(state.WriterConfig{
					Keys:       []state.WriterKey{{Key: 5, DataType: 4}},
					Clock:      5,
					Start:      120,
					Inheriting: true,
					Holder:     "next",
				})
				Expect(first.HandTo(ctx, w, []uint32{6})).To(BeTrue())
				Expect(first.Unclaimed(5)).To(Succeed())
				Expect(first.Unclaimed(6)).To(MatchError(
					ContainSubstring("held by another writer"),
				))
				Expect(w.Unclaimed(5)).To(MatchError(
					ContainSubstring("held by another writer"),
				))
				Expect(w.HandTo(ctx, first, []uint32{6})).To(BeTrue())
				Expect(first.Unclaimed(6)).To(Succeed())
			})

		DescribeTable(
			"Should move nothing",
			func(ctx SpecContext, setup func() (*state.Writer, *state.Writer)) {
				first, w := setup()
				Expect(first.HandTo(ctx, w, []uint32{5})).To(BeFalse())
				Expect(first.Unclaimed(5)).To(Succeed())
			},
			Entry("from a writer that does not claim the key",
				func() (*state.Writer, *state.Writer) {
					return committed(false, 6), next(120, 5)
				},
			),
			Entry("to a writer that claims a key of the writer",
				func() (*state.Writer, *state.Writer) {
					first := committed(false, 5)
					return first, open(clockWriter(50, true, 5))
				},
			),
			Entry("from a bounded writer",
				func() (*state.Writer, *state.Writer) {
					open(clockWriter(300, false, 5))
					return committed(true, 5), next(120, 5)
				},
			),
		)

		DescribeTable(
			"Should refuse a move as an open at the start of the next writer "+
				"does",
			func(
				ctx SpecContext,
				setup func() (*state.Writer, *state.Writer),
				refusal types.GomegaMatcher,
			) {
				first, w := setup()
				Expect(first.HandTo(ctx, w, []uint32{5})).Error().To(refusal)
			},
			Entry(
				"a key with a live delete intent",
				func() (*state.Writer, *state.Writer) {
					first := committed(false, 5)
					w := next(120, 5)
					durable(&log.Intent{Key: 5})
					return first, w
				},
				SatisfyAll(
					MatchError(query.ErrNotFound),
					MatchError(ContainSubstring("key 5 has a delete intent")),
				),
			),
		)

		It("Should wait for a delete that the claim of the next writer reaches, and "+
			"move once the delete ends", func(ctx SpecContext) {
			first := open(clockWriter(100, false, 5))
			w := next(50, 5)
			d := MustSucceed(s.BeginDelete([]uint32{5}, s.Drops(), 60, 70))
			moved := make(chan bool, 1)
			go func() {
				defer GinkgoRecover()
				moved <- MustSucceed(first.HandTo(ctx, w, []uint32{5}))
			}()
			Consistently(moved, 50*time.Millisecond).ShouldNot(Receive())
			Expect(d.Release()).To(Succeed())
			Eventually(moved).Should(Receive(BeTrue()))
		})
	})

	Describe("ClaimFree", func() {
		BeforeEach(func() { start(head(5, 3)) })
		inheriting := func(start int64, keys ...uint32) *state.Writer {
			GinkgoHelper()
			cfg := clockWriter(start, false, keys...)
			cfg.Inheriting = true
			return open(cfg)
		}
		// startsAt checks that the claim of the writer that holds key, on clock 5,
		// starts at first.
		startsAt := func(key uint32, first telem.TimeStamp) {
			GinkgoHelper()
			Expect(s.HolderClock(key, 0, first-1)).To(BeZero())
			Expect(s.HolderClock(key, first, first)).To(Equal(uint32(5)))
		}

		It("Should claim a key that its holder released, with its open segment, from "+
			"the end of the last commit of the holder", func(ctx SpecContext) {
			first := open(clockWriter(100, false, 5))
			w := inheriting(100, 5)
			id := MustSucceed(first.NewSegment(5))
			n := MustSucceed(first.NewAlignment())
			c := commit(2, n, 0, 100, 110, slot(id, 16))
			Expect(first.Commit(nil, c)).Error().To(Succeed())
			durable(create(id, 5, 5), c)
			Expect(first.Close()).To(Succeed())
			Expect(w.ClaimFree(ctx, []uint32{5})).To(Equal([]uint32{5}))
			Expect(w.Unclaimed(5)).To(Succeed())
			seg := MustBeOk(MustSucceed2(w.Held(5)))
			Expect(seg.ID).To(Equal(id))
			Expect(s.OpenWriter(ctx, clockWriter(200, false, 5))).Error().To(held(
				5,
				telem.TimeRange{Start: 111, End: telem.TimeStampMax},
				telem.TimeRange{Start: 200, End: telem.TimeStampMax},
				false,
				BeNil(),
			))
		})

		DescribeTable(
			"Should claim from the last commit of the key after writers that "+
				"committed nothing",
			func(ctx SpecContext, silent func(SpecContext, *state.Writer)) {
				first := open(clockWriter(100, false, 5))
				between, w := inheriting(20, 5), inheriting(105, 5)
				id := MustSucceed(first.NewSegment(5))
				n := MustSucceed(first.NewAlignment())
				c := commit(2, n, 0, 100, 110, slot(id, 16))
				Expect(first.Commit(nil, c)).Error().To(Succeed())
				seal := MustSucceed(first.Seal(5))
				durable(create(id, 5, 5), c, &seal)
				Expect(first.Close()).To(Succeed())
				Expect(between.ClaimFree(ctx, []uint32{5})).To(Equal([]uint32{5}))
				silent(ctx, between)
				Expect(w.ClaimFree(ctx, []uint32{5})).To(Equal([]uint32{5}))
				startsAt(5, 111)
			},
			Entry("after a close", func(_ SpecContext, w *state.Writer) {
				Expect(w.Close()).To(Succeed())
			}),
			Entry("after a close, and a handoff of the next writer", func(
				ctx SpecContext,
				w *state.Writer,
			) {
				Expect(w.Close()).To(Succeed())
				from, to := inheriting(200, 5), inheriting(105, 5)
				Expect(from.HandTo(ctx, to, []uint32{5})).To(BeTrue())
				Expect(to.Close()).To(Succeed())
			}),
			Entry("after a handoff and a close", func(
				ctx SpecContext,
				w *state.Writer,
			) {
				to := inheriting(105, 5)
				Expect(w.HandTo(ctx, to, []uint32{5})).To(BeTrue())
				Expect(to.Close()).To(Succeed())
				Expect(w.Close()).To(Succeed())
			}),
			Entry("after a move and a close", func(ctx SpecContext, w *state.Writer) {
				to := inheriting(105, 5)
				Expect(w.MoveTo(ctx, to, []uint32{5})).To(BeTrue())
				Expect(to.Close()).To(Succeed())
				Expect(w.Close()).To(Succeed())
			}),
			Entry("after a commit that it took back", func(
				_ SpecContext,
				w *state.Writer,
			) {
				id := MustSucceed(w.NewSegment(5))
				n := MustSucceed(w.NewAlignment())
				c := commit(2, n, 0, 120, 130, slot(id, 16))
				Expect(w.Commit(nil, c)).Error().To(Succeed())
				Expect(w.TakeBack()).Error().To(Succeed())
				Expect(w.Close()).To(Succeed())
			}),
		)

		It("Should claim from the last commit of a key that the last stretch of its "+
			"holder left out", func(ctx SpecContext) {
			first, w := open(clockWriter(100, false, 5, 6)), inheriting(105, 5, 6)
			five := MustSucceed(first.NewSegment(5))
			six := MustSucceed(first.NewSegment(6))
			n := MustSucceed(first.NewAlignment())
			Expect(first.Commit(nil, commit(2, n, 0, 100, 110, slot(five, 16),
				slot(six, 16)))).Error().To(Succeed())
			n = MustSucceed(first.NewAlignment())
			Expect(first.Commit(nil, commit(2, n, 0, 120, 130, slot(five, 32)))).
				Error().To(Succeed())
			Expect(first.Close()).To(Succeed())
			Expect(w.ClaimFree(ctx, []uint32{6})).To(Equal([]uint32{6}))
			startsAt(6, 111)
		})

		DescribeTable(
			"Should claim from the last commit of the key after a holder that "+
				"wrote only earlier samples",
			func(ctx SpecContext, release func(SpecContext, *state.Writer)) {
				first := open(clockWriter(200, false, 5))
				between, w := inheriting(205, 5), inheriting(205, 5)
				id := MustSucceed(first.NewSegment(5))
				n := MustSucceed(first.NewAlignment())
				late := commit(2, n, 0, 200, 210, slot(id, 16))
				Expect(first.Commit(nil, late)).Error().To(Succeed())
				seal := MustSucceed(first.Seal(5))
				durable(create(id, 5, 5), late, &seal)
				Expect(first.Close()).To(Succeed())
				Expect(between.ClaimFree(ctx, []uint32{5})).To(Equal([]uint32{5}))
				Expect(between.ClaimFrom(ctx, 100)).To(Succeed())
				id = MustSucceed(between.NewSegment(5))
				n = MustSucceed(between.NewAlignment())
				early := commit(2, n, 0, 100, 110, slot(id, 16))
				Expect(between.Commit(nil, early)).Error().To(Succeed())
				release(ctx, between)
				Expect(w.ClaimFree(ctx, []uint32{5})).To(Equal([]uint32{5}))
				startsAt(5, 211)
			},
			Entry("after a close", func(_ SpecContext, w *state.Writer) {
				Expect(w.Close()).To(Succeed())
			}),
			Entry(
				"after a handoff and a close",
				func(ctx SpecContext, w *state.Writer) {
					to := inheriting(205, 5)
					Expect(w.HandTo(ctx, to, []uint32{5})).To(BeTrue())
					Expect(to.Close()).To(Succeed())
					Expect(w.Close()).To(Succeed())
				},
			),
		)

		It(
			"Should claim from the end of a segment that a silent holder took over from "+
				"a bounded writer",
			func(ctx SpecContext) {
				first := open(clockWriter(100, true, 5))
				id := MustSucceed(first.NewSegment(5))
				n := MustSucceed(first.NewAlignment())
				c := commit(2, n, 0, 100, 110, slot(id, 16))
				Expect(first.Commit(nil, c)).Error().To(Succeed())
				durable(create(id, 5, 5), c)
				Expect(first.Close()).To(Succeed())
				silent, w := open(clockWriter(200, false, 5)), inheriting(105, 5)
				Expect(silent.Close()).To(Succeed())
				Expect(w.ClaimFree(ctx, []uint32{5})).To(Equal([]uint32{5}))
				startsAt(5, 111)
			},
		)

		It("Should leave a key that another writer holds, with its refusal", func(
			ctx SpecContext,
		) {
			first := clockWriter(100, false, 5, 6)
			first.Holder = "first"
			holder := open(first)
			w := inheriting(120, 5, 6)
			Expect(holder.HandTo(ctx, w, []uint32{6})).To(BeTrue())
			Expect(w.ClaimFree(ctx, []uint32{5})).To(BeEmpty())
			Expect(w.Unclaimed(5)).To(held(
				5,
				telem.TimeRange{Start: 100, End: telem.TimeStampMax},
				telem.TimeRange{Start: 120, End: telem.TimeStampMax},
				false,
				"first",
			))
		})

		It("Should wait for a delete that the claim reaches", func(ctx SpecContext) {
			first := open(clockWriter(100, false, 5))
			w := inheriting(50, 5)
			Expect(first.Close()).To(Succeed())
			d := MustSucceed(s.BeginDelete([]uint32{5}, s.Drops(), 60, 70))
			claimed := make(chan []uint32, 1)
			go func() {
				defer GinkgoRecover()
				claimed <- MustSucceed(w.ClaimFree(ctx, []uint32{5}))
			}()
			Consistently(claimed, 50*time.Millisecond).ShouldNot(Receive())
			Expect(d.Release()).To(Succeed())
			Eventually(claimed).Should(Receive(Equal([]uint32{5})))
		})

		It("Should refuse a key with a live delete intent", func(ctx SpecContext) {
			first := open(clockWriter(100, false, 5))
			w := inheriting(120, 5)
			Expect(first.Close()).To(Succeed())
			durable(&log.Intent{Key: 5})
			Expect(w.ClaimFree(ctx, []uint32{5})).Error().To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(ContainSubstring("key 5 has a delete intent")),
			))
		})
	})

	Describe("Gained", func() {
		BeforeEach(func() { start(head(5, 3)) })
		// inherits opens a writer of key 5 that inherits.
		inherits := func() *state.Writer {
			GinkgoHelper()
			cfg := clockWriter(100, false, 5)
			cfg.Inheriting = true
			return open(cfg)
		}
		// own is the gain of a key whose stored samples end at stored, after writers
		// that
		// stored up to end at stamps of their own.
		own := func(end, stored telem.TimeStamp) state.Gain {
			return state.Gain{Stored: stored, Own: true, End: end}
		}
		// storeAt commits samples of key 5 at first and 10 after it on w.
		storeAt := func(w *state.Writer, first int64) {
			GinkgoHelper()
			id := MustSucceed(w.NewSegment(5))
			n := MustSucceed(w.NewAlignment())
			c := commit(2, n, 0, first, first+10, slot(id, 16))
			Expect(w.Commit(nil, c)).Error().To(Succeed())
			durable(create(id, 5, 5), c)
		}
		// store commits samples of key 5 at 100 and 110 on w.
		store := func(w *state.Writer) {
			GinkgoHelper()
			storeAt(w, 100)
		}

		It(
			"Should return zero for a key that the writer claims since its open",
			func() {
				Expect(inherits().Gained(5)).To(BeZero())
			},
		)

		It("Should return the last end of the writer that handed the key over, until "+
			"the key moves on", func(ctx SpecContext) {
			first, second := inherits(), inherits()
			store(first)
			Expect(second.Gained(5)).To(BeZero())
			Expect(first.HandTo(ctx, second, []uint32{5})).To(BeTrue())
			Expect(second.Gained(5)).To(Equal(own(111, 111)))
			Expect(first.Gained(5)).To(BeZero())
			Expect(second.HandTo(ctx, first, []uint32{5})).To(BeTrue())
			Expect(first.Gained(5)).To(Equal(own(111, 111)))
			Expect(second.Gained(5)).To(BeZero())
		})

		It("Should return a zero end when the writer before committed nothing", func(
			ctx SpecContext,
		) {
			first, second := inherits(), inherits()
			Expect(first.HandTo(ctx, second, []uint32{5})).To(BeTrue())
			Expect(second.Gained(5)).To(Equal(state.Gain{Own: true}))
		})

		It("Should return what a closed writer left to a ClaimFree", func(
			ctx SpecContext,
		) {
			first, second := inherits(), inherits()
			store(first)
			Expect(first.Close()).To(Succeed())
			Expect(second.ClaimFree(ctx, []uint32{5})).To(Equal([]uint32{5}))
			Expect(second.Gained(5)).To(Equal(own(111, 111)))
		})

		It("Should return what a writer left before one that committed nothing", func(
			ctx SpecContext,
		) {
			first, silent, third := inherits(), inherits(), inherits()
			store(first)
			Expect(first.Close()).To(Succeed())
			Expect(silent.ClaimFree(ctx, []uint32{5})).To(Equal([]uint32{5}))
			Expect(silent.Close()).To(Succeed())
			Expect(third.ClaimFree(ctx, []uint32{5})).To(Equal([]uint32{5}))
			Expect(third.Gained(5)).To(Equal(own(111, 111)))
		})

		// A first writer stores samples at 100 and 110 and closes. A second one stores
		// samples from start, or none, and gives the key to the waiting writer.
		DescribeTable("Should return the latest end of the writers that were "+
			"open at the same time as the waiting one",
			func(ctx SpecContext, before, hands bool, start int64, want state.Gain) {
				first := inherits()
				var waiting *state.Writer
				if before {
					waiting = inherits()
				}
				store(first)
				Expect(first.Close()).To(Succeed())
				second := open(clockWriter(cmp.Or(start, 120), false, 5))
				if !before {
					waiting = inherits()
				}
				if start != 0 {
					storeAt(second, start)
				}
				if hands {
					Expect(second.HandTo(ctx, waiting, []uint32{5})).To(BeTrue())
				} else {
					Expect(second.Close()).To(Succeed())
					Expect(waiting.ClaimFree(ctx, []uint32{5})).To(Equal([]uint32{5}))
				}
				Expect(waiting.Gained(5)).To(Equal(want))
			},
			Entry("both, and the second stored later samples and closed",
				true, false, int64(120), own(131, 131)),
			Entry("both, and the second stored earlier samples and closed",
				true, false, int64(50), own(111, 111)),
			Entry("both, and the second stored nothing and closed",
				true, false, int64(0), own(111, 111)),
			Entry("both, and the second stored later samples and handed over",
				true, true, int64(120), own(131, 131)),
			Entry("both, and the second stored earlier samples and handed over",
				true, true, int64(50), own(111, 111)),
			Entry("both, and the second stored nothing and handed over",
				true, true, int64(0), own(111, 111)),
			Entry("the second, which stored later samples and closed",
				false, false, int64(120), own(131, 131)),
			Entry("the second, which stored earlier samples and closed",
				false, false, int64(50), own(61, 111)),
			Entry("the second, which stored nothing and closed",
				false, false, int64(0), state.Gain{Stored: 111}),
			Entry("the second, which stored later samples and handed over",
				false, true, int64(120), own(131, 131)),
			Entry("the second, which stored earlier samples and handed over",
				false, true, int64(50), own(61, 111)),
			Entry("the second, which stored nothing and handed over",
				false, true, int64(0), state.Gain{Stored: 111}),
		)

		It("Should return the latest end of three writers",
			func(ctx SpecContext) {
				early := inherits()
				store(early)
				Expect(early.Close()).To(Succeed())
				second := open(clockWriter(70, false, 5))
				waiting := inherits()
				storeAt(second, 70)
				Expect(second.Close()).To(Succeed())
				third := open(clockWriter(50, false, 5))
				storeAt(third, 50)
				Expect(third.Close()).To(Succeed())
				Expect(waiting.ClaimFree(ctx, []uint32{5})).To(Equal([]uint32{5}))
				Expect(waiting.Gained(5)).To(Equal(own(81, 111)))
			})

		It("Should return what a writer stored before the samples that it found",
			func(ctx SpecContext) {
				first := inherits()
				store(first)
				silent := inherits()
				Expect(first.Close()).To(Succeed())
				Expect(silent.ClaimFree(ctx, []uint32{5})).To(Equal([]uint32{5}))
				waiting := inherits()
				MustSucceed(silent.Seal(5))
				storeAt(silent, 50)
				Expect(silent.HandTo(ctx, waiting, []uint32{5})).To(BeTrue())
				Expect(waiting.Gained(5)).To(Equal(own(61, 111)))
			})

		// A first writer stores samples at 100 and 110 and gives the key to a second
		// one,
		// which stores nothing.
		DescribeTable(
			"Should return what a writer stored before the open of the waiting one, when "+
				"it was still open then",
			func(ctx SpecContext, closesFirst, hands bool) {
				first, second := inherits(), inherits()
				store(first)
				Expect(first.HandTo(ctx, second, []uint32{5})).To(BeTrue())
				waiting := inherits()
				if closesFirst {
					Expect(first.Close()).To(Succeed())
				}
				if hands {
					Expect(second.HandTo(ctx, waiting, []uint32{5})).To(BeTrue())
				} else {
					Expect(second.Close()).To(Succeed())
					Expect(waiting.ClaimFree(ctx, []uint32{5})).To(Equal([]uint32{5}))
				}
				Expect(waiting.Gained(5)).To(Equal(own(111, 111)))
			},
			Entry("and the second one closes", false, false),
			Entry("and the second one hands the key over", false, true),
			Entry("until it closes before the second one does", true, false),
			Entry(
				"until it closes before the second one hands the key over",
				true,
				true,
			),
		)

		It(
			"Should return what the last writer stored, not the samples that one with no "+
				"commit found",
			func(ctx SpecContext) {
				first := inherits()
				store(first)
				Expect(first.Close()).To(Succeed())
				silent := open(clockWriter(120, false, 5))
				waiting := inherits()
				Expect(silent.Close()).To(Succeed())
				last := open(clockWriter(50, false, 5))
				storeAt(last, 50)
				Expect(last.Close()).To(Succeed())
				Expect(waiting.ClaimFree(ctx, []uint32{5})).To(Equal([]uint32{5}))
				Expect(waiting.Gained(5)).To(Equal(own(61, 111)))
			},
		)

		It(
			"Should not bring back a key that a Drop took out, when a writer that stored "+
				"it and gave it away closes",
			func(ctx SpecContext) {
				first, second := inherits(), inherits()
				waiting := inherits()
				store(first)
				Expect(first.HandTo(ctx, second, []uint32{5})).To(BeTrue())
				Expect(second.Close()).To(Succeed())
				durable(&log.Drop{Key: 5})
				Expect(first.Close()).To(Succeed())
				MustSucceed(s.Snapshot())
				Expect(slices.Collect(s.Keys())).ToNot(ContainElement(uint32(5)))
				Expect(s.Channel(5)).To(BeNil())
				Expect(waiting.Gained(5)).To(BeZero())
			},
		)

		It("Should return no end when the writer before closed before the open, also "+
			"through writers that committed nothing", func(
			ctx SpecContext,
		) {
			first, waiting := inherits(), inherits()
			store(first)
			Expect(first.Close()).To(Succeed())
			Expect(waiting.ClaimFree(ctx, []uint32{5})).To(Equal([]uint32{5}))
			late, later := inherits(), inherits()
			Expect(waiting.HandTo(ctx, late, []uint32{5})).To(BeTrue())
			Expect(late.Gained(5)).To(Equal(state.Gain{Stored: 111}))
			Expect(late.HandTo(ctx, later, []uint32{5})).To(BeTrue())
			Expect(later.Gained(5)).To(Equal(state.Gain{Stored: 111}))
			Expect(later.HandTo(ctx, waiting, []uint32{5})).To(BeTrue())
			Expect(waiting.Gained(5)).To(Equal(own(111, 111)))
		})
	})

	Describe("ClockHeld", func() {
		It(
			"Should return the refusal of a take of the clock only while another writer "+
				"holds it",
			func() {
				start(head(5, 3))
				cfg := clockWriter(100, false, 5)
				cfg.Holder = "clock"
				clock := open(cfg)
				data := open(state.WriterConfig{
					Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
					Clock: 5,
					Start: 100,
				})
				Expect(MustSucceed(data.ClockHeld(120))).To(held(
					5,
					telem.TimeRange{Start: 100, End: telem.TimeStampMax},
					telem.TimeRange{Start: 120, End: telem.TimeStampMax},
					false,
					"clock",
				))
				Expect(clock.Close()).To(Succeed())
				Expect(data.ClockHeld(120)).To(Succeed())
			},
		)
	})

	Describe("TakeClock", func() {
		var (
			n               uint32
			clockID, id     uint64
			stamps, samples *log.Commit
		)
		BeforeEach(func() {
			start(head(10, 4))
			clock := open(clockWriter(100, false, 5))
			clockID = MustSucceed(clock.NewSegment(5))
			n = MustSucceed(clock.NewAlignment())
			stamps = commit(3, n, 0, 100, 120, slot(clockID, 24))
			Expect(clock.Commit(nil, stamps)).Error().To(Succeed())
			Expect(clock.Close()).To(Succeed())
		})

		// against opens a writer of key 6 against the stamps of clock 5 from 100, and
		// commits samples on the stamps from 100 to 120.
		against := func(bounded bool) *state.Writer {
			GinkgoHelper()
			w := open(state.WriterConfig{
				Keys:    []state.WriterKey{{Key: 6, DataType: 4}},
				Clock:   5,
				Start:   100,
				Bounded: bounded,
			})
			id = MustSucceed(w.NewSegment(6))
			samples = commit(3, n, 0, 100, 120, slot(id, 24))
			Expect(w.Commit(nil, samples)).Error().To(Succeed())
			return w
		}

		It("Should make the clock a key of the writer, and claim it from the first "+
			"stamp", func(ctx SpecContext) {
			data := against(false)
			Expect(data.NewSegment(5)).Error().To(MatchError(validate.ErrValidation))
			Expect(data.TakeClock(ctx, 200, 4)).To(Succeed())
			Expect(data.NewSegment(5)).To(BeNumerically(">", 0))
			Expect(s.OpenWriter(ctx, clockWriter(300, false, 5))).Error().To(held(
				5,
				telem.TimeRange{Start: 200, End: telem.TimeStampMax},
				telem.TimeRange{Start: 300, End: telem.TimeStampMax},
				false,
				BeNil(),
			))
		})

		It("Should keep the pin of the clock over the earlier commits until Close",
			func(ctx SpecContext) {
				data := against(false)
				durable(create(clockID, 5, 5), create(id, 6, 5), stamps, samples)
				Expect(data.TakeClock(ctx, 200, 4)).To(Succeed())
				Expect(s.BeginDelete([]uint32{5}, s.Drops(), 100, 120)).Error().To(held(
					5,
					telem.TimeRange{Start: 100, End: telem.TimeStampMax},
					telem.TimeRange{Start: 100, End: 120},
					false,
					BeNil(),
				))
				Expect(data.Close()).To(Succeed())
				d := MustSucceed(s.BeginDelete([]uint32{5}, s.Drops(), 100, 120))
				Expect(d.Release()).To(Succeed())
			})

		It("Should take over the open segment of the clock as an open does",
			func(ctx SpecContext) {
				data := against(false)
				durable(create(clockID, 5, 5), create(id, 6, 5), stamps, samples)
				Expect(data.TakeClock(ctx, 200, 4)).To(Succeed())
				Expect(MustBeOk(MustSucceed2(data.Held(5))).ID).To(Equal(clockID))
				Expect(data.Close()).To(Succeed())
			})

		It("Should keep the start of its claim on the clock after a commit that goes "+
			"on in the stretch of the earlier commits", func(ctx SpecContext) {
			durable(create(clockID, 5, 5), stamps)
			Expect(open(clockWriter(121, true, 5)).CloseKeeping(state.Stretch{
				Number: n, Next: 3, Last: 120, Step: 10,
			})).To(Succeed())
			data := against(false)
			Expect(data.TakeClock(ctx, 130, 4)).To(Succeed())
			_, continues := MustSucceed2(data.Continue(130, 1))
			Expect(continues).To(BeTrue())
			Expect(data.Commit(nil, commit(
				1, n, 3, 130, 130, slot(clockID, 32), slot(id, 32),
			))).Error().To(Succeed())
			Expect(s.OpenWriter(ctx, clockWriter(300, false, 5))).Error().To(held(
				5,
				telem.TimeRange{Start: 121, End: telem.TimeStampMax},
				telem.TimeRange{Start: 300, End: telem.TimeStampMax},
				false,
				BeNil(),
			))
		})

		It("Should release the pin that TakeClock kept at Unpin, and change nothing "+
			"at an Unpin with no such pin", func(ctx SpecContext) {
			data := against(false)
			durable(create(clockID, 5, 5), create(id, 6, 5), stamps, samples)
			pinned := held(
				5,
				telem.TimeRange{Start: 100, End: telem.TimeStampMax},
				telem.TimeRange{Start: 100, End: 120},
				false,
				BeNil(),
			)
			Expect(data.Unpin()).To(Succeed())
			Expect(s.BeginDelete([]uint32{5}, s.Drops(), 100, 120)).Error().To(pinned)
			Expect(data.TakeClock(ctx, 200, 4)).To(Succeed())
			Expect(s.BeginDelete([]uint32{5}, s.Drops(), 100, 120)).Error().To(pinned)
			Expect(data.Unpin()).To(Succeed())
			d := MustSucceed(s.BeginDelete([]uint32{5}, s.Drops(), 100, 120))
			Expect(d.Release()).To(Succeed())
			Expect(data.Unpin()).To(Succeed())
			Expect(s.OpenWriter(ctx, clockWriter(300, false, 5))).Error().To(held(
				5,
				telem.TimeRange{Start: 200, End: telem.TimeStampMax},
				telem.TimeRange{Start: 300, End: telem.TimeStampMax},
				false,
				BeNil(),
			))
			Expect(data.Close()).To(Succeed())
		})

		DescribeTable("Should refuse a take as an open of the clock at the first "+
			"stamp does", func(
			ctx SpecContext,
			setup func() int64,
			refusal types.GomegaMatcher,
		) {
			data := against(false)
			first := setup()
			Expect(data.TakeClock(ctx, telem.TimeStamp(first), 4)).To(refusal)
		},
			Entry("a first stamp inside the stored stamps", func() int64 { return 110 },
				SatisfyAll(
					conflict(),
					MatchError(
						ContainSubstring("inside its stored data from 100 to 120"),
					),
				),
			),
			Entry("a claim that reaches the claim of another writer", func() int64 {
				open(clockWriter(200, false, 5))
				return 300
			}, held(
				5,
				telem.TimeRange{Start: 200, End: telem.TimeStampMax},
				telem.TimeRange{Start: 300, End: telem.TimeStampMax},
				false,
				BeNil(),
			)),
			Entry("a clock with a live delete intent", func() int64 {
				durable(&log.Intent{Key: 5})
				return 200
			}, SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(ContainSubstring("key 5 has a delete intent")),
			)),
		)

		It("Should wait for a delete that the claim at the first stamp reaches, and "+
			"take the clock once the delete ends", func(ctx SpecContext) {
			data := against(true)
			d := MustSucceed(s.BeginDelete([]uint32{5}, s.Drops(), 250, 260))
			took := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				took <- data.TakeClock(ctx, 255, 4)
			}()
			Consistently(took, 50*time.Millisecond).ShouldNot(Receive())
			Expect(d.Release()).To(Succeed())
			Eventually(took).Should(Receive(BeNil()))
		})
	})

	Describe("Stretch", func() {
		var (
			w         *state.Writer
			clk, data uint64
			number    uint32
		)
		BeforeEach(func() {
			start(head(5, 3))
			w = open(clockWriter(100, true, 5, 6))
			clk, data = MustSucceed(w.NewSegment(5)), MustSucceed(w.NewSegment(6))
			number = MustSucceed(w.NewAlignment())
			Expect(w.Commit(nil, commit(2, number, 0, 100, 110, slot(clk, 16),
				slot(data, 8)))).Error().To(Succeed())
		})

		// extend returns a commit of one sample at stamp that extends the stretch of w.
		extend := func(stamp int64) *log.Commit {
			return commit(1, number, 2, stamp, stamp, slot(clk, 24), slot(data, 12))
		}

		// other commits one sample at stamp through a bounded writer of its own, closes
		// the writer, and returns its records.
		other := func(stamp int64) []log.Record {
			GinkgoHelper()
			o := open(clockWriter(stamp, true, 5, 6))
			c5, c6 := MustSucceed(o.NewSegment(5)), MustSucceed(o.NewSegment(6))
			n := MustSucceed(o.NewAlignment())
			c := commit(1, n, 0, stamp, stamp, slot(c5, 8), slot(c6, 4))
			Expect(o.Commit(nil, c)).Error().To(Succeed())
			Expect(o.Close()).To(Succeed())
			return []log.Record{create(c5, 5, 5), create(c6, 6, 5), c}
		}

		It("Should refuse a commit that extends its stretch over the stored data of "+
			"another writer, and change nothing", func() {
			other(115)
			Expect(w.Commit(nil, extend(120))).Error().To(SatisfyAll(
				conflict(),
				MatchError(ContainSubstring("commit of key 5 from 111 to 120 "+
					"overlaps its stored data from 115 to 115")),
			))
			Expect(pointerList(segments(s.Channel(5))[0].Pointers)).
				To(Equal([]state.Pointer{pointer(number, 0, 100, 110, 0, 16, 2)}))
		})

		It("Should refuse a commit that extends its stretch over the claim of an "+
			"open writer with no commit", func() {
			open(clockWriter(115, true, 5, 6))
			Expect(w.Commit(nil, extend(120))).Error().To(SatisfyAll(
				held(
					5,
					telem.TimeRange{Start: 115, End: 116},
					telem.TimeRange{Start: 115, End: 116},
					true,
					BeNil(),
				),
				MatchError(ContainSubstring("commit of key 5 from 111 to 120 "+
					"reaches the claim of another writer from 115")),
			))
		})

		It("Should take a commit that extends its stretch to one stamp before the "+
			"stored data of another writer", func() {
			other(115)
			Expect(w.Commit(nil, extend(114))).Error().To(Succeed())
			Expect(pointerList(segments(s.Channel(5))[0].Pointers)).
				To(Equal([]state.Pointer{pointer(number, 0, 100, 114, 0, 24, 3)}))
		})

		DescribeTable(
			"Should refuse a writer of the data alone that starts between two "+
				"samples of the stretch",
			func(sealed bool, stored string) {
				sample := slot(data, 12)
				if sealed {
					MustSucceed(w.Seal(6))
					sample = slot(MustSucceed(w.NewSegment(6)), 4)
				}
				Expect(w.Commit(nil, commit(1, number, 2, 120, 120, slot(clk, 24),
					sample))).Error().To(Succeed())
				Expect(w.Close()).To(Succeed())
				cfg := clockWriter(115, true, 5, 6)
				cfg.Keys = cfg.Keys[1:]
				Expect(s.OpenWriter(context.Background(), cfg)).Error().To(SatisfyAll(
					conflict(),
					MatchError(
						ContainSubstring("writer of key 6 starts at 115, inside "+
							"its stored data "+stored),
					),
				))
			},
			Entry("in one segment of the data", false, "from 100 to 120"),
			Entry("in two segments of the data", true, "from 111 to 120"),
		)

		Describe("Over two segments of its clock", func() {
			var next uint64
			BeforeEach(func() {
				MustSucceed(w.Seal(5))
				next = MustSucceed(w.NewSegment(5))
			})

			// goOn returns a commit of one sample at 120 that goes on with the stretch
			// in the new segment of the clock, and extends the pointer of the data.
			goOn := func() *log.Commit {
				return commit(1, number, 2, 120, 120, slot(data, 12), slot(next, 8))
			}

			// otherClock opens a bounded writer of the clock alone at 115.
			otherClock := func() *state.Writer {
				GinkgoHelper()
				return open(clockWriter(115, true, 5))
			}

			// store commits one sample at 115 in a stretch of its own through o.
			store := func(o *state.Writer) ([]state.Backfill, error) {
				GinkgoHelper()
				id, n := MustSucceed(o.NewSegment(5)), MustSucceed(o.NewAlignment())
				return o.Commit(nil, commit(1, n, 0, 115, 115, slot(id, 8)))
			}

			It("Should refuse a commit that goes on over the stored data of another "+
				"writer of the clock, and change nothing", func() {
				o := otherClock()
				Expect(store(o)).Error().To(Succeed())
				Expect(o.Close()).To(Succeed())
				Expect(w.Commit(nil, goOn())).Error().To(SatisfyAll(
					conflict(),
					MatchError(ContainSubstring("commit of key 5 from 111 to 120 "+
						"overlaps its stored data from 115 to 115")),
				))
				Expect(pointerList(segments(s.Channel(6))[0].Pointers)).
					To(Equal([]state.Pointer{pointer(number, 0, 100, 110, 0, 8, 2)}))
			})

			It("Should refuse a commit that goes on over the claim of an open writer "+
				"of the clock", func() {
				otherClock()
				Expect(w.Commit(nil, goOn())).Error().To(SatisfyAll(
					held(
						5,
						telem.TimeRange{Start: 115, End: 116},
						telem.TimeRange{Start: 115, End: 116},
						true,
						BeNil(),
					),
					MatchError(ContainSubstring("commit of key 5 from 111 to 120 "+
						"reaches the claim of another writer from 115")),
				))
			})

			It("Should refuse a commit that goes back inside the stretch", func() {
				Expect(w.Commit(nil, commit(1, number, 2, 105, 105, slot(next, 8)))).
					Error().
					To(SatisfyAll(
						conflict(),
						MatchError(ContainSubstring("commit of key 5 from 105 to 105 "+
							"overlaps its stored data from 100 to 110")),
					))
			})

			It("Should refuse a writer that starts between the two segments", func() {
				Expect(w.Commit(nil, goOn())).Error().To(Succeed())
				Expect(w.Close()).To(Succeed())
				Expect(
					s.OpenWriter(context.Background(), clockWriter(115, true, 5)),
				).Error().To(SatisfyAll(
					conflict(),
					MatchError(
						ContainSubstring("inside its stored data from 111 to 120"),
					),
				))
			})

			It("Should refuse the commit of another writer between the two segments",
				func() {
					Expect(w.Commit(nil, goOn())).Error().To(Succeed())
					Expect(w.Close()).To(Succeed())
					o := open(clockWriter(50, true, 5))
					Expect(store(o)).Error().To(SatisfyAll(
						conflict(),
						MatchError(ContainSubstring("commit of key 5 from 115 to 115 "+
							"overlaps its stored data from 111 to 120")),
					))
				})

			It("Should leave the time between two stretches free when a new segment "+
				"starts the second", func() {
				n := MustSucceed(w.NewAlignment())
				Expect(w.Commit(nil, commit(1, n, 0, 120, 120, slot(data, 12),
					slot(next, 8)))).Error().To(Succeed())
				Expect(store(otherClock())).
					To(Equal([]state.Backfill{{Commit: 0, Key: 5}}))
			})
		})

		It("Should fail the state on a durable commit that extends a stretch over "+
			"the pointer of another writer", func() {
			durable(create(clk, 5, 5), create(data, 6, 5),
				commit(2, number, 0, 100, 110, slot(clk, 16), slot(data, 8)))
			durable(other(115)...)
			Expect(a.durable([]log.Record{extend(120)})).To(Succeed())
			Eventually(s.Err).Should(SatisfyAll(refused(), MatchError(ContainSubstring(
				"commit of key 5 from 111 to 120 overlaps its pointer from 115 to 115",
			))))
		})
	})

	Describe("Kept stretch", func() {
		kept := state.Stretch{Number: 2, Next: 3, Last: 120, Step: 10}
		BeforeEach(func() { start(head(5, 3)) })

		// store opens a bounded writer of clock 5 that commits the samples of st
		// durably in a new segment, and returns it open. A session goes on with a kept
		// stretch only when it takes over the segment whose last pointer ends the
		// stretch.
		store := func(st state.Stretch) *state.Writer {
			GinkgoHelper()
			first := int64(st.Last) - int64(st.Next-1)*int64(st.Step)
			w := open(clockWriter(first, true, 5))
			id := MustSucceed(w.NewSegment(5))
			c := commit(
				st.Next,
				st.Number,
				0,
				first,
				int64(st.Last),
				slot(id, 8*st.Next),
			)
			Expect(w.Commit(nil, c)).Error().To(Succeed())
			durable(create(id, 5, 5), c)
			return w
		}

		// keep stores st and closes its writer keeping st.
		keep := func(st state.Stretch) {
			GinkgoHelper()
			Expect(store(st).CloseKeeping(st)).To(Succeed())
		}

		// nextFrom opens a writer of clock 5 at start, closes it, and returns what its
		// Continue at first gave.
		nextFrom := func(start, first int64) (state.Stretch, bool) {
			GinkgoHelper()
			cfg := clockWriter(start, false, 5)
			cfg.Drops = s.Drops()
			w := open(cfg)
			st, ok := MustSucceed2(w.Continue(telem.TimeStamp(first), 1))
			Expect(w.Close()).To(Succeed())
			return st, ok
		}

		It("Should give a Cursor the kept next stamp as the first uncommitted one",
			func() {
				keep(kept)
				later := open(clockWriter(130, false, 5))
				_, continues := MustSucceed2(later.Continue(130, 1))
				Expect(continues).To(BeTrue())
				at := telem.NewAlignment(kept.Number, kept.Next)
				later.Publish(at)
				data := open(state.WriterConfig{
					Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
					Clock: 5,
					Start: 135,
				})
				cursor, ok := MustSucceed2(data.Cursor(135))
				Expect(ok).To(BeTrue())
				Expect(cursor.Uncommitted).To(Equal(at))
				Expect(cursor.Next).To(Equal(at))
				Expect(data.Close()).To(Succeed())
				Expect(later.Close()).To(Succeed())
			},
		)

		// next is nextFrom for a writer that starts at first.
		next := func(first int64) (state.Stretch, bool) {
			GinkgoHelper()
			return nextFrom(first, first)
		}

		Describe("Ended", func() {
			// endedWith returns what Ended gives a writer of data against clock 5 for
			// the stretch with alignment number n and gap.
			endedWith := func(n uint32, gap telem.TimeRange) bool {
				GinkgoHelper()
				w := open(state.WriterConfig{
					Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
					Clock: 5,
					Start: 1000,
					Drops: s.Drops(),
				})
				defer func() { Expect(w.Close()).To(Succeed()) }()
				return MustSucceed(w.Ended(n, gap))
			}
			ended := func(n uint32) bool {
				GinkgoHelper()
				return endedWith(n, telem.TimeRangeZero)
			}
			// free is a gap that no writer claims.
			free := telem.TimeRange{Start: 50, End: 60}
			// session opens a writer of clock 5 at first, and returns it with whether
			// its Continue at first went on with the kept stretch.
			session := func(first int64) (*state.Writer, bool) {
				GinkgoHelper()
				cfg := clockWriter(first, false, 5)
				cfg.Drops = s.Drops()
				w := open(cfg)
				_, ok := MustSucceed2(w.Continue(telem.TimeStamp(first), 1))
				return w, ok
			}

			It("Should report a stretch that the clock keeps as not ended", func() {
				keep(kept)
				Expect(ended(kept.Number)).To(BeFalse())
				Expect(endedWith(kept.Number, free)).To(BeFalse())
			})

			It("Should report a stretch as not ended while a session that went on "+
				"with it is open, before its first commit", func() {
				keep(kept)
				w, ok := session(130)
				Expect(ok).To(BeTrue())
				Expect(ended(kept.Number)).To(BeFalse())
				Expect(endedWith(kept.Number, free)).To(BeFalse())
				Expect(w.Close()).To(Succeed())
				Expect(ended(kept.Number)).To(BeTrue())
			})

			It("Should report the kept stretch as ended once the next session starts "+
				"another, and the new one as not ended while that session is open",
				func() {
					keep(kept)
					w, ok := session(200)
					Expect(ok).To(BeFalse())
					number := MustSucceed(w.NewAlignment())
					Expect(ended(kept.Number)).To(BeTrue())
					Expect(ended(number)).To(BeFalse())
					Expect(w.Close()).To(Succeed())
					Expect(ended(number)).To(BeTrue())
				},
			)

			DescribeTable(
				"Should report an ended stretch as not ended only while an "+
					"open writer of the clock claims a time in the gap",
				func(start int64, bounded, expected bool) {
					keep(kept)
					w, ok := session(200)
					Expect(ok).To(BeFalse())
					Expect(w.Close()).To(Succeed())
					cfg := clockWriter(start, bounded, 5)
					cfg.Drops = s.Drops()
					w = open(cfg)
					gap := telem.TimeRange{Start: 121, End: 200}
					Expect(endedWith(kept.Number, gap)).To(Equal(expected))
					Expect(ended(kept.Number)).To(BeTrue())
					Expect(w.Close()).To(Succeed())
					Expect(endedWith(kept.Number, gap)).To(BeTrue())
				},
				Entry("a writer that starts in the gap", int64(130), false, false),
				Entry(
					"a bounded writer that starts in the gap",
					int64(130),
					true,
					false,
				),
				Entry("a writer at the last time of the gap", int64(199), false, false),
				Entry(
					"a writer that starts at the end of the gap",
					int64(200),
					false,
					true,
				),
				Entry("a bounded writer before the gap", int64(50), true, true),
			)
		})

		It("Should give no stretch to the first session of a clock", func() {
			st, ok := next(100)
			Expect(st).To(BeZero())
			Expect(ok).To(BeFalse())
		})

		DescribeTable("Should go on with the kept stretch only when the first stamp "+
			"comes less than 1.5 steps after its last stamp", func(
			start, first int64,
			continues bool,
		) {
			keep(kept)
			st, ok := nextFrom(start, first)
			Expect(st).To(Equal(kept))
			Expect(ok).To(Equal(continues))
		},
			Entry("one step after", int64(130), int64(130), true),
			Entry("just less than 1.5 steps after", int64(134), int64(134), true),
			Entry("1.5 steps after", int64(135), int64(135), false),
			Entry("two steps after", int64(140), int64(140), false),
			Entry("at the last stamp", int64(125), int64(120), false),
			Entry("before the last stamp", int64(125), int64(110), false),
		)

		DescribeTable("Should go on with a kept stretch of an odd step only when the "+
			"first stamp comes less than 1.5 steps after its last stamp", func(
			first int64,
			continues bool,
		) {
			odd := state.Stretch{Number: 2, Next: 3, Last: 120, Step: 3}
			keep(odd)
			st, ok := next(first)
			Expect(st).To(Equal(odd))
			Expect(ok).To(Equal(continues))
		},
			Entry("4/3 steps after", int64(124), true),
			Entry("5/3 steps after", int64(125), false),
		)

		DescribeTable(
			"Should claim the gap only if the first write fits in the stretch",
			func(next uint32, samples int64, continues bool) {
				w := open(clockWriter(100, true, 5))
				id := MustSucceed(w.NewSegment(5))
				c := commit(3, kept.Number, next-3, 100, 120, slot(id, 24))
				Expect(w.Commit(nil, c)).Error().To(Succeed())
				durable(create(id, 5, 5), c)
				previous := kept
				previous.Next = next
				Expect(w.CloseKeeping(previous)).To(Succeed())
				later := open(clockWriter(130, false, 5))
				defer func() { Expect(later.Close()).To(Succeed()) }()
				st, ok := MustSucceed2(later.Continue(130, samples))
				Expect(ok).To(Equal(continues))
				if continues {
					Expect(st).To(Equal(previous))
					return
				}
				Expect(st).To(BeZero())
				Expect(open(clockWriter(125, true, 5)).Close()).To(Succeed())
			},
			Entry("a full stretch", uint32(math.MaxUint32), int64(1), false),
			Entry("one sample too many", uint32(math.MaxUint32-1), int64(2), false),
			Entry("an exact fit", uint32(math.MaxUint32-1), int64(1), true),
		)

		It("Should never go on with a kept stretch whose end no stored pointer holds",
			func() {
				Expect(
					open(clockWriter(1000, true, 5)).CloseKeeping(kept),
				).To(Succeed())
				st, ok := next(130)
				Expect(st).To(Equal(kept))
				Expect(ok).To(BeFalse())
			})

		It("Should give the next session the open segment whose last pointer ends the "+
			"kept stretch, before one created earlier", func() {
			earlier := store(state.Stretch{Number: 1, Next: 2, Last: 60, Step: 10})
			w := store(kept)
			seg, ok := MustSucceed2(w.Held(5))
			Expect(ok).To(BeTrue())
			Expect(earlier.Close()).To(Succeed())
			Expect(w.CloseKeeping(kept)).To(Succeed())
			later := open(clockWriter(130, false, 5))
			held, ok := MustSucceed2(later.Held(5))
			Expect(ok).To(BeTrue())
			Expect(held.ID).To(Equal(seg.ID))
			_, ok = MustSucceed2(later.Continue(130, 1))
			Expect(ok).To(BeTrue())
			Expect(later.Close()).To(Succeed())
		})

		It("Should never go on with a stretch of one stamp", func() {
			one := state.Stretch{Number: 2, Next: 1, Last: 120}
			keep(one)
			st, ok := next(121)
			Expect(st).To(Equal(one))
			Expect(ok).To(BeFalse())
		})

		It("Should give the kept stretch to the next session only", func() {
			keep(kept)
			st, ok := next(130)
			Expect(st).To(Equal(kept))
			Expect(ok).To(BeTrue())
			st, ok = next(130)
			Expect(st).To(BeZero())
			Expect(ok).To(BeFalse())
		})

		It("Should leave the kept stretch at the close of a session that did not ask "+
			"for it", func() {
			keep(kept)
			Expect(open(clockWriter(125, false, 5)).Close()).To(Succeed())
			st, ok := next(130)
			Expect(st).To(Equal(kept))
			Expect(ok).To(BeTrue())
		})

		DescribeTable("Should clear the kept stretch of a clock only at a Drop of the "+
			"clock", func(key uint32, want state.Stretch, continues bool) {
			keep(kept)
			durable(&log.Drop{Key: key})
			st, ok := next(130)
			Expect(st).To(Equal(want))
			Expect(ok).To(Equal(continues))
		},
			Entry("of the clock", uint32(5), state.Stretch{}, false),
			Entry("of another key", uint32(6), kept, true),
		)

		DescribeTable("Should keep the stretch of a close only when its last stamp is "+
			"after that of the kept one", func(
			other state.Stretch,
			first int64,
			want state.Stretch,
			continues bool,
		) {
			keep(kept)
			Expect(open(clockWriter(1000, true, 5)).CloseKeeping(other)).To(Succeed())
			st, ok := next(first)
			Expect(st).To(Equal(want))
			Expect(ok).To(Equal(continues), "only the stored kept stretch goes on")
		},
			Entry(
				"after it",
				state.Stretch{Number: 3, Next: 2, Last: 130, Step: 10},
				int64(140),
				state.Stretch{Number: 3, Next: 2, Last: 130, Step: 10},
				false,
			),
			Entry(
				"at it",
				state.Stretch{Number: 3, Next: 2, Last: 120, Step: 10},
				int64(130),
				kept,
				true,
			),
			Entry(
				"before it",
				state.Stretch{Number: 3, Next: 2, Last: 110, Step: 10},
				int64(130),
				kept,
				true,
			),
		)

		DescribeTable("Should take a new number when the gap since the last stamp of "+
			"the kept stretch holds", func(hold func()) {
			w := store(kept)
			hold()
			Expect(w.CloseKeeping(kept)).To(Succeed())
			st, ok := next(130)
			Expect(st).To(Equal(kept))
			Expect(ok).To(BeFalse())
		},
			Entry("the claim of another writer", func() {
				DeferCleanup(open(clockWriter(125, true, 5)).Close)
			}),
			Entry("the claim of a delete", func() {
				DeferCleanup(
					MustSucceed(s.BeginDelete([]uint32{5}, s.Drops(), 125, 126)).
						Release,
				)
			}),
			Entry("a stored pointer", func() {
				w := open(clockWriter(125, true, 5))
				id := MustSucceed(w.NewSegment(5))
				c := commit(1, MustSucceed(w.NewAlignment()), 0, 125, 125, slot(id, 8))
				Expect(w.Commit(nil, c)).Error().To(Succeed())
				durable(create(id, 5, 5), c)
				Expect(w.Close()).To(Succeed())
			}),
		)

		It("Should go on with the kept stretch while a writer of data pins the clock "+
			"over the gap", func() {
			keep(kept)
			data := open(state.WriterConfig{
				Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
				Clock: 5,
				Start: 125,
			})
			st, ok := next(130)
			Expect(st).To(Equal(kept))
			Expect(ok).To(BeTrue())
			Expect(data.Close()).To(Succeed())
		})

		It("Should move the claims of a writer that goes on back to right after the "+
			"last stamp of the kept stretch", func() {
			keep(kept)
			w := open(clockWriter(130, false, 5))
			_, ok := MustSucceed2(w.Continue(130, 1))
			Expect(ok).To(BeTrue())
			Expect(s.OpenWriter(context.Background(), clockWriter(125, true, 5))).
				Error().
				To(MatchError(ContainSubstring("reaches the claim of another writer")))
			Expect(w.Close()).To(Succeed())
		})
	})

	Describe("Takeover", func() {
		BeforeEach(func() { start(head(5, 3)) })

		It("Should give a later writer the open segment of an earlier one once its "+
			"commits are durable", func() {
			w := open(clockWriter(100, false, 5))
			id := MustSucceed(w.NewSegment(5))
			n := MustSucceed(w.NewAlignment())
			c := commit(2, n, 0, 100, 110, slot(id, 16))
			Expect(w.Commit(nil, c)).Error().To(Succeed())
			durable(create(id, 5, 5), c)
			Expect(w.Close()).To(Succeed())
			later := open(clockWriter(200, false, 5))
			held, ok := MustSucceed2(later.Held(5))
			Expect(ok).To(BeTrue())
			Expect(held.ID).To(Equal(id))
			Expect(held.Length).To(Equal(uint32(16)))
			n2 := MustSucceed(later.NewAlignment())
			Expect(
				later.Commit(nil, commit(1, n2, 0, 200, 200, slot(id, 24))),
			).Error().To(Succeed())
		})

		It(
			"Should not give a later writer a segment with commits the log lacks",
			func() {
				w := open(clockWriter(100, false, 5))
				id := MustSucceed(w.NewSegment(5))
				n := MustSucceed(w.NewAlignment())
				Expect(
					w.Commit(nil, commit(2, n, 0, 100, 110, slot(id, 16))),
				).Error().To(Succeed())
				Expect(w.Close()).To(Succeed())
				later := open(clockWriter(200, false, 5))
				_, ok := MustSucceed2(later.Held(5))
				Expect(ok).To(BeFalse())
			},
		)

		DescribeTable("Should give a later writer an open segment only when its last "+
			"stamp is before the start of the writer", func(at int64, held bool) {
			w := open(clockWriter(100, false, 5))
			id := MustSucceed(w.NewSegment(5))
			n := MustSucceed(w.NewAlignment())
			c := commit(2, n, 0, 100, 110, slot(id, 16))
			Expect(w.Commit(nil, c)).Error().To(Succeed())
			durable(create(id, 5, 5), c)
			Expect(w.Close()).To(Succeed())
			later := open(clockWriter(at, false, 5))
			seg, ok := MustSucceed2(later.Held(5))
			Expect(ok).To(Equal(held))
			if held {
				Expect(seg.ID).To(Equal(id))
			}
		},
			Entry("after the last stamp", int64(111), true),
			Entry("before the first stamp", int64(50), false),
		)

		// unheld commits a segment of key 5 of length 8 and one of key 6 of length 4,
		// then closes their writer, so no writer holds them.
		unheld := func() (uint64, uint64) {
			GinkgoHelper()
			w := open(clockWriter(100, false, 5, 6))
			a5, a6 := MustSucceed(w.NewSegment(5)), MustSucceed(w.NewSegment(6))
			n := MustSucceed(w.NewAlignment())
			c := commit(1, n, 0, 100, 100, slot(a5, 8), slot(a6, 4))
			Expect(w.Commit(nil, c)).Error().To(Succeed())
			durable(create(a5, 5, 5), create(a6, 6, 5), c)
			Expect(w.Close()).To(Succeed())
			return a5, a6
		}

		It("Should keep at a switch the open segments that no writer holds below "+
			"their bounds", func() {
			unheld()
			Expect(s.Switch(4)).To(Succeed())
			Eventually(a.switched).Should(HaveLen(1))
			Expect(a.seals()).To(BeEmpty())
			Expect(segments(s.Channel(5))[0].Sealed).To(BeFalse())
			Expect(segments(s.Channel(6))[0].Sealed).To(BeFalse())
		})

		It("Should seal at a switch an open segment that no writer holds at a bound, "+
			"and log its seal", func() {
			start(head(5, 3), func(c *state.Config) { c.Bounds.Length = 8 })
			a5, _ := unheld()
			holder := open(clockWriter(200, false, 7))
			MustSucceed(holder.NewSegment(7))
			Expect(s.Switch(4)).To(Succeed())
			Eventually(a.switched).Should(HaveLen(1))
			Expect(
				a.seals(),
			).To(Equal([]log.Seal{{Segment: a5, Length: 8, TailCRC: 24}}))
			Expect(segments(s.Channel(5))[0].Sealed).To(BeTrue())
			Expect(segments(s.Channel(6))[0].Sealed).To(BeFalse())
			Expect(segments(s.Channel(7))[0].Sealed).To(BeFalse())
			Expect(segments(a.switched()[0].Channels[0])[0].Sealed).
				To(BeFalse(), "the seal is not durable at the switch")
		})

		DescribeTable("Should seal at a switch the open segments that no writer "+
			"holds whose first stamp lies more than the span from now",
			func(now telem.TimeStamp, sealed bool) {
				start(head(5, 3), func(c *state.Config) {
					c.Now = func() telem.TimeStamp { return now }
				})
				a5, a6 := unheld()
				Expect(s.Switch(4)).To(Succeed())
				Eventually(a.switched).Should(HaveLen(1))
				if !sealed {
					Expect(a.seals()).To(BeEmpty())
					return
				}
				Expect(a.seals()).To(ConsistOf(
					log.Seal{Segment: a5, Length: 8, TailCRC: 24},
					log.Seal{Segment: a6, Length: 4, TailCRC: 12},
				))
			},
			Entry("after it", 100+7*telem.DayTS+1, true),
			Entry("before it", 100-7*telem.DayTS-1, true),
			Entry("not past the span", 100+7*telem.DayTS, false),
		)

		It("Should seal at a switch the open segments that no writer holds with the "+
			"most durable pointers while their pointers pass the open pointer count",
			func() {
				start(head(5, 3), func(c *state.Config) { c.OpenPointers = 2 })
				w5 := open(clockWriter(100, false, 5))
				a5 := MustSucceed(w5.NewSegment(5))
				c5 := commit(
					1,
					MustSucceed(w5.NewAlignment()),
					0,
					100,
					100,
					slot(a5, 8),
				)
				Expect(w5.Commit(nil, c5)).Error().To(Succeed())
				w6 := open(clockWriter(100, false, 6))
				a6 := MustSucceed(w6.NewSegment(6))
				c61 := commit(
					1,
					MustSucceed(w6.NewAlignment()),
					0,
					100,
					100,
					slot(a6, 4),
				)
				Expect(w6.Commit(nil, c61)).Error().To(Succeed())
				c62 := commit(
					1,
					MustSucceed(w6.NewAlignment()),
					0,
					200,
					200,
					slot(a6, 8),
				)
				Expect(w6.Commit(nil, c62)).Error().To(Succeed())
				durable(create(a5, 5, 5), c5, create(a6, 6, 6), c61, c62)
				Expect(w5.Close()).To(Succeed())
				Expect(w6.Close()).To(Succeed())
				Expect(pointerList(segments(s.Channel(6))[0].Pointers)).To(HaveLen(2))
				Expect(s.Switch(4)).To(Succeed())
				Eventually(a.switched).Should(HaveLen(1))
				Expect(
					a.seals(),
				).To(Equal([]log.Seal{{Segment: a6, Length: 8, TailCRC: 24}}))
				Expect(segments(s.Channel(5))[0].Sealed).To(BeFalse())
			},
		)

		It("Should seal at a switch an unheld open segment with a durable Create and "+
			"no commit, and give it out as dead once its seal is durable", func() {
			w := open(clockWriter(100, false, 5))
			id := MustSucceed(w.NewSegment(5))
			durable(create(id, 5, 5))
			Expect(w.Close()).To(Succeed())
			Expect(s.Switch(4)).To(Succeed())
			Eventually(a.switched).Should(HaveLen(1))
			seals := a.seals()
			Expect(seals).To(HaveExactElements(log.Seal{Segment: id}))
			Expect(segments(s.Channel(5))[0].Sealed).To(BeTrue())
			durable(&seals[0])
			Expect(s.Channel(5)).To(emptyChannel())
			Expect(a.takeDead(s)).To(HaveExactElements(
				deadSegment(id, 5, a.last()),
			))
		})

		It("Should take the snapshot of a switch after every durable entry before it "+
			"and before any after it", func() {
			w := open(clockWriter(100, false, 5))
			id := MustSucceed(w.NewSegment(5))
			n := MustSucceed(w.NewAlignment())
			c := commit(1, n, 0, 100, 100, slot(id, 8))
			Expect(w.Commit(nil, c)).Error().To(Succeed())
			Expect(a.durable([]log.Record{create(id, 5, 5), c})).To(Succeed())
			seq := a.last()
			Expect(s.Switch(4)).To(Succeed())
			Expect(a.durable([]log.Record{&log.Intent{Key: 9}})).To(Succeed())
			Eventually(a.switched).Should(HaveLen(1))
			snap := a.switched()[0]
			Expect(snap.Sequence).To(Equal(seq))
			Expect(snap.Channels).To(HaveLen(1))
			Expect(snap.Intents).To(BeEmpty())
		})

		It("Should drop at a switch an unheld open segment that no durable Create "+
			"made, and give it out as dead", func() {
			w := open(clockWriter(100, false, 5))
			id := MustSucceed(w.NewSegment(5))
			Expect(w.Close()).To(Succeed())
			Expect(s.Switch(4)).To(Succeed())
			Eventually(a.switched).Should(HaveLen(1))
			Expect(a.seals()).To(BeEmpty())
			Expect(s.Channel(5)).To(emptyChannel())
			Expect(a.takeDead(s)).To(HaveExactElements(deadSegment(id, 5, 0)))
			Expect(a.takeDead(s)).To(BeEmpty())
		})

		It("Should not seal at a switch the open segments of a key with a live delete "+
			"intent, which its Drop takes out", func() {
			start(head(5, 3), func(c *state.Config) {
				c.Now = func() telem.TimeStamp { return 100 + 7*telem.DayTS + 1 }
			})
			a5, a6 := unheld()
			durable(&log.Intent{Key: 6})
			Expect(s.Switch(4)).To(Succeed())
			Eventually(a.switched).Should(HaveLen(1))
			Expect(a.seals()).To(HaveExactElements(
				log.Seal{Segment: a5, Length: 8, TailCRC: 24},
			))
			Expect(segments(s.Channel(6))[0].Sealed).To(BeFalse())
			durable(&log.Drop{Key: 6})
			Expect(s.Channel(6)).To(BeNil())
			Expect(a.takeDead(s)).To(HaveExactElements(deadSegment(a6, 6, a.last())))
		})

		It("Should fail a request that comes after the state failed", func() {
			w := open(clockWriter(100, false, 5))
			Expect(
				s.Durable(a.last()+5, []log.Record{&log.Intent{Key: 1}}),
			).To(Succeed())
			Eventually(s.Err).Should(MatchError(ContainSubstring("follows entry")))
			Expect(s.Snapshot()).Error().To(MatchError(s.Err()))
			Expect(w.Held(5)).Error().To(MatchError(s.Err()))
			Expect(w.Continue(0, 0)).Error().To(MatchError(s.Err()))
			Expect(w.Ended(1, telem.TimeRangeZero)).Error().To(MatchError(s.Err()))
			Expect(w.StampsDurable(&log.Commit{})).To(MatchError(s.Err()))
			Expect(w.CloseKeeping(state.Stretch{})).To(MatchError(s.Err()))
		})
	})

	Describe("Channel", func() {
		It("Should give the loaded keys to a read after Open, and to a reader that "+
			"starts right after Run", func() {
			loaded := MustSucceed(state.Open(config(&appended{}), sample()))
			Expect(segments(loaded.Channel(5))).
				To(Equal(segments(sample().Channels[0])))
			run(loaded)
			seen := make(chan []state.Segment, 1)
			go func() {
				defer GinkgoRecover()
				seen <- segments(loaded.Channel(6))
			}()
			Eventually(seen).Should(Receive(Equal(segments(sample().Channels[1]))))
		})

		It("Should return nil for a key with only claims, or one it never saw", func() {
			start(head(5, 3))
			open(clockWriter(0, false, 9))
			Expect(s.Channel(9)).To(BeNil())
			Expect(s.Channel(99)).To(BeNil())
		})

		It("Should hide a key from readers once a durable Drop of it applies", func() {
			start(head(5, 3))
			w := open(clockWriter(0, false, 5))
			id := MustSucceed(w.NewSegment(5))
			n := MustSucceed(w.NewAlignment())
			c := commit(1, n, 0, 10, 10, slot(id, 8))
			Expect(w.Commit(nil, c)).Error().To(Succeed())
			Expect(w.Close()).To(Succeed())
			durable(create(id, 5, 5), c)
			Expect(s.Channel(5)).ToNot(BeNil())
			durable(&log.Drop{Key: 5})
			Expect(s.Channel(5)).To(BeNil())
		})
	})

	It("Should keep its durable view exact with writers, the log, and readers at once",
		func() {
			start(head(1, 1))
			var (
				wg      sync.WaitGroup
				mu      sync.Mutex
				entries [][]log.Record
			)
			for k := range uint32(4) {
				wg.Go(func() {
					defer GinkgoRecover()
					w := open(clockWriter(0, false, 10+k))
					id := MustSucceed(w.NewSegment(10 + k))
					n := MustSucceed(w.NewAlignment())
					recs := make([]log.Record, 0, 51)
					recs = append(recs, create(id, 10+k, 10+k))
					for i := range uint32(50) {
						c := commit(1, n, i, int64(i), int64(i), slot(id, 8*(i+1)))
						Expect(w.Commit(nil, c)).Error().To(Succeed())
						recs = append(recs, c)
						Expect(s.Channel(10 + k)).To(HaveField("Key", 10+k))
					}
					mu.Lock()
					entries = append(entries, recs)
					mu.Unlock()
				})
			}
			wg.Wait()
			for _, e := range entries {
				durable(e...)
			}
			snap := MustSucceed(s.Snapshot())
			Expect(snap.Channels).To(HaveLen(4))
			for _, ch := range snap.Channels {
				Expect(pointerList(segments(ch)[0].Pointers)).To(HaveLen(1))
				Expect(segments(ch)[0].Pointers.At(0).Samples).To(Equal(uint32(50)))
				Expect(segments(s.Channel(ch.Key))).To(Equal(segments(ch)))
			}
		})
})
