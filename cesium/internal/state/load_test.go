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
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Load", func() {
	It("Should report a publish after the loads", func() {
		s := MustSucceed(state.Open(config(&appended{}), sample()))
		run(s)
		Expect(s.Settle()).To(Succeed())
		chs := make([]*state.Channel, 2)
		count := s.Load([]uint32{6, 5}, chs)
		Expect(chs[0].Key).To(Equal(uint32(6)))
		Expect(chs[1].Key).To(Equal(uint32(5)))
		Expect(s.Count()).To(Equal(count))
		Expect(s.Durable(10, []log.Record{&log.Drop{Key: 6}})).To(Succeed())
		Eventually(s.Count).ShouldNot(Equal(count))
	})

	// pairAnd returns the keys 1 and 2, and others keys that no state of a spec holds.
	pairAnd := func(others int) []uint32 {
		keys := make([]uint32, 2+others)
		keys[0], keys[1] = 1, 2
		for i := range others {
			keys[2+i] = uint32(100 + i)
		}
		return keys
	}
	// start opens and runs an empty state whose log makes each Reserve durable at once,
	// so its writers get segments.
	start := func(opts ...func(*state.Config)) (*appended, *state.State) {
		GinkgoHelper()
		a := &appended{}
		cfg := config(a)
		for _, opt := range opts {
			opt(&cfg)
		}
		s := MustSucceed(state.Open(cfg, head(5, 3)))
		a.s = s
		run(s)
		return a, s
	}
	// open opens a writer of clock and data, and returns a function that commits one
	// sample of both at a second.
	open := func(
		ctx context.Context,
		s *state.State,
		clock, data uint32,
	) (*state.Writer, func(second uint32)) {
		GinkgoHelper()
		w := MustSucceed(s.OpenWriter(ctx, state.WriterConfig{
			Keys: []state.WriterKey{
				{Key: clock, DataType: 4}, {Key: data, DataType: 4},
			},
			Clock: clock,
			Start: 1,
			Drops: s.Drops(),
		}))
		ids := []uint64{
			MustSucceed(w.NewSegment(clock)), MustSucceed(w.NewSegment(data)),
		}
		number := MustSucceed(w.NewAlignment())
		return w, func(second uint32) {
			GinkgoHelper()
			Expect(w.Commit(nil, &log.Commit{
				Samples:   1,
				Alignment: uint64(telem.NewAlignment(number, second-1)),
				First:     int64(second),
				Last:      int64(second),
				Slots: []log.Slot{
					{Segment: ids[0], Length: 8 * second},
					{Segment: ids[1], Length: 4 * second},
				},
			})).Error().To(Succeed())
		}
	}
	// lastOf returns the last stamp of ch, or telem.TimeStampMin when it is nil.
	lastOf := func(ch *state.Channel) telem.TimeStamp {
		if ch == nil {
			return telem.TimeStampMin
		}
		return ch.Last()
	}
	// loadPairs loads keys, whose first two are a clock and its key, n times while
	// others run, and expects one state of the two in each load. With stay, the state
	// never drops them.
	loadPairs := func(s *state.State, keys []uint32, n int, stay bool) {
		GinkgoHelper()
		chs := make([]*state.Channel, len(keys))
		for range n {
			before := s.Count()
			if count := s.Load(keys, chs); count < before || count%2 != 0 {
				Fail(
					fmt.Sprintf(
						"a load returned %d after a count of %d",
						count,
						before,
					),
				)
			}
			if stay && (chs[0] == nil || chs[1] == nil) {
				Fail("a load lacks a key that the state holds")
			}
			if a, b := lastOf(chs[0]), lastOf(chs[1]); a != b {
				Fail(
					fmt.Sprintf(
						"one load ends the clock at %d and its key at %d",
						a,
						b,
					),
				)
			}
		}
	}

	// Many keys make a pass slower than a commit, so the owner runs some of the loads.
	DescribeTable(
		"Should give one state of a clock and its key while their writer and "+
			"a writer of other keys commit",
		func(ctx SpecContext, others, n int) {
			_, s := start()
			var (
				stop    atomic.Bool
				writers sync.WaitGroup
			)
			for _, clock := range []uint32{1, 3} {
				w, commit := open(ctx, s, clock, clock+1)
				writers.Go(func() {
					defer GinkgoRecover()
					for i := uint32(1); !stop.Load(); i++ {
						commit(i)
					}
					Expect(w.Close()).To(Succeed())
				})
			}
			loadPairs(s, pairAnd(others), n, true)
			stop.Store(true)
			writers.Wait()
		},
		Entry("of only the two keys", 0, 20000),
		Entry("with many keys that the state does not hold", 5000, 300),
	)

	It("Should end on each worker of the executor that also runs the steps of the "+
		"owner", func(ctx SpecContext) {
		// The two workers are both busy with loads at times, so no step can start.
		workers := make(chan struct{}, 2)
		execute := func(f func()) {
			go func() {
				workers <- struct{}{}
				defer func() { <-workers }()
				f()
			}()
		}
		_, s := start(func(cfg *state.Config) { cfg.Executor = execute })
		var (
			stop    atomic.Bool
			writers sync.WaitGroup
			keys    = pairAnd(5000)
			ended   = make(chan struct{}, 40)
		)
		w, commit := open(ctx, s, 1, 2)
		writers.Go(func() {
			defer GinkgoRecover()
			for i := uint32(1); !stop.Load(); i++ {
				commit(i)
			}
			Expect(w.Close()).To(Succeed())
		})
		for range cap(ended) {
			execute(func() {
				defer GinkgoRecover()
				loadPairs(s, keys, 5, true)
				ended <- struct{}{}
			})
		}
		for range cap(ended) {
			Eventually(ctx, ended).Should(Receive())
		}
		stop.Store(true)
		writers.Wait()
	}, SpecTimeout(time.Minute))

	It("Should give one state of a clock and its key while they come and go", func(
		ctx SpecContext,
	) {
		a, s := start()
		var (
			stop    atomic.Bool
			changes sync.WaitGroup
		)
		changes.Go(func() {
			defer GinkgoRecover()
			for !stop.Load() {
				w, commit := open(ctx, s, 1, 2)
				commit(1)
				Expect(w.Close()).To(Succeed())
				Expect(a.durable(
					[]log.Record{&log.Drop{Key: 2}, &log.Drop{Key: 1}},
				)).To(Succeed())
				// The next open reads the count of the applied drops.
				Expect(s.Settle()).To(Succeed())
			}
		})
		loadPairs(s, []uint32{1, 2}, 20000, false)
		stop.Store(true)
		changes.Wait()
		Expect(s.Err()).To(Succeed())
	})

	It("Should set the Channel of a key with no segment to nil", func() {
		s := MustSucceed(state.Open(config(&appended{}), sample()))
		run(s)
		Eventually(func() *state.Channel { return s.Channel(6) }).
			Should(HaveField("Key", uint32(6)))
		chs := []*state.Channel{nil, {Key: 9}}
		s.Load([]uint32{6, 9}, chs)
		Expect(chs[0].Key).To(Equal(uint32(6)))
		Expect(chs[1]).To(BeNil())
	})
})

var _ = Describe("Keys", func() {
	It("Should return each key that the state holds, and leave out one that a Drop "+
		"took out", func() {
		s := MustSucceed(state.Open(config(&appended{}), sample()))
		run(s)
		Expect(s.Settle()).To(Succeed())
		Expect(slices.Collect(s.Keys())).To(ConsistOf(uint32(5), uint32(6)))
		Expect(s.Durable(10, []log.Record{&log.Drop{Key: 6}})).To(Succeed())
		Expect(s.Settle()).To(Succeed())
		Expect(slices.Collect(s.Keys())).To(ConsistOf(uint32(5)))
	})
})

var _ = Describe("HasSegments", func() {
	It("Should tell a key with a segment or a live record in a part from the others",
		func() {
			s := MustSucceed(state.Open(
				config(&appended{}),
				sample(func(d *draft) { d.six = nil }),
			))
			run(s)
			Expect(s.Settle()).To(Succeed())
			Expect(s.HasSegments(5)).To(BeTrue())
			Expect(s.HasSegments(6)).To(BeFalse())
			Expect(s.HasSegments(9)).To(BeFalse())
			Expect(s.Parted(
				1,
				nil,
				[]state.PartRange{{Key: 6, Oldest: 7, Newest: 7}},
				[]state.Part{{ID: 7}},
				nil,
				func(uint64) {},
			)).To(Succeed())
			Expect(s.Settle()).To(Succeed())
			Expect(s.Channel(6).Len()).To(BeZero())
			Expect(s.HasSegments(6)).To(BeTrue())
		},
	)
})

var _ = Describe("Cuts", func() {
	It("Should count the Tombstones of a key in what readers see", func() {
		s := MustSucceed(state.Open(config(&appended{}), sample()))
		run(s)
		MustSucceed(s.Snapshot())
		Expect(s.Channel(6).Cuts).To(BeZero())
		Expect(s.Durable(10, []log.Record{&log.Tombstone{
			Key: 6, Start: 0, End: 25,
			Right: cutOf(2, 30),
		}})).To(Succeed())
		Eventually(func() uint64 { return s.Channel(6).Cuts }).Should(Equal(uint64(1)))
		Expect(s.Channel(5).Cuts).To(BeZero())
	})

	It("Should not count a Tombstone that takes no sample of the key", func() {
		s := MustSucceed(state.Open(config(&appended{}), sample()))
		run(s)
		Expect(s.Durable(10, []log.Record{
			&log.Tombstone{Key: 6, Start: 1000, End: 2000},
		})).To(Succeed())
		Expect(s.Settle()).To(Succeed())
		Expect(s.Err()).To(Succeed())
		Expect(s.Channel(6).Cuts).To(BeZero())
	})

	Describe("Of a clock with a new segment", func() {
		var (
			a  *appended
			s  *state.State
			w  *state.Writer
			id uint64
		)
		BeforeEach(func() {
			a = &appended{}
			s = MustSucceed(state.Open(config(a), sample()))
			a.s, a.seq = s, sample().Sequence
			run(s)
			w = MustSucceed(
				s.OpenWriter(context.Background(), clockWriter(100, false, 9)),
			)
			id = MustSucceed(w.NewSegment(9))
		})
		commitOne := func() *log.Commit {
			GinkgoHelper()
			n := MustSucceed(w.NewAlignment())
			c := commit(1, n, 0, 100, 100, slot(id, 8))
			Expect(w.Commit(nil, c)).Error().To(Succeed())
			Expect(pointerList(segments(s.Channel(9))[0].Pointers)).To(HaveLen(1))
			return c
		}

		// taken100 is the Taken of the sample that commitOne commits.
		taken100 := []state.Taken{{Key: 9, TimeRange: telem.TimeStamp(100).Range(101)}}

		DescribeTable("Should count each take back of visible samples, and no other "+
			"change",
			func(change func(), cuts uint64) {
				change()
				Expect(s.Channel(9).Cuts).To(Equal(cuts))
			},
			Entry("a take back of a segment with a durable Create", func() {
				commitOne()
				Expect(a.durable([]log.Record{create(id, 9, 9)})).To(Succeed())
				seals, taken := MustSucceed2(w.TakeBack())
				Expect(seals).To(HaveLen(1))
				Expect(taken).To(Equal(taken100))
				Expect(pointerList(segments(s.Channel(9))[0].Pointers)).To(BeEmpty())
			}, uint64(1)),
			Entry("a take back of a segment sealed with no durable Seal", func() {
				c := commitOne()
				Expect(a.durable([]log.Record{create(id, 9, 9), c})).To(Succeed())
				n := MustSucceed(w.NewAlignment())
				Expect(w.Commit(nil, commit(1, n, 0, 200, 200, slot(id, 16)))).
					Error().To(Succeed())
				Expect(MustSucceed(w.Seal(9)).Length).To(Equal(uint32(16)))
				seals, taken := MustSucceed2(w.TakeBack())
				Expect(
					seals,
				).To(Equal([]log.Seal{{Segment: id, Length: 8, TailCRC: 24}}))
				Expect(taken).To(Equal([]state.Taken{
					{Key: 9, TimeRange: telem.TimeStamp(200).Range(201)},
				}))
				segs := segments(s.Channel(9))
				Expect(segs).To(HaveLen(1))
				Expect(segs[0].Sealed).To(BeTrue())
				Expect(pointerList(segs[0].Pointers)).To(HaveLen(1))
			}, uint64(1)),
			Entry("a take back of a segment with no durable Create", func() {
				commitOne()
				seals, taken := MustSucceed2(w.TakeBack())
				Expect(seals).To(BeEmpty())
				Expect(taken).To(Equal(taken100))
				Expect(s.Channel(9)).To(emptyChannel())
			}, uint64(1)),
			Entry("an unknown take back of a segment with no durable Create", func() {
				commitOne()
				Expect(w.TakeBackUnknown()).To(Equal(taken100))
				Expect(pointerList(segments(s.Channel(9))[0].Pointers)).To(BeEmpty())
			}, uint64(1)),
			Entry("a take back of a segment whose commits are all durable", func() {
				c := commitOne()
				Expect(a.durable([]log.Record{create(id, 9, 9), c})).To(Succeed())
				Expect(w.TakeBack()).To(HaveLen(1))
				Expect(pointerList(segments(s.Channel(9))[0].Pointers)).To(HaveLen(1))
			}, uint64(0)),
			Entry("a take back of a segment with no durable Create and no sample",
				func() {
					Expect(w.TakeBack()).To(BeEmpty())
					Expect(s.Channel(9)).To(emptyChannel())
				}, uint64(0)),
			Entry("an unknown take back of a segment with no sample", func() {
				Expect(w.TakeBackUnknown()).To(BeEmpty())
				Expect(segments(s.Channel(9))[0].Sealed).To(BeTrue())
			}, uint64(0)),
			Entry("a commit", func() { commitOne() }, uint64(0)),
			Entry("a switch that drops the segment, which holds no sample, as no "+
				"durable Create made it", func() {
				Expect(w.Close()).To(Succeed())
				Expect(s.Switch(4)).To(Succeed())
				Eventually(a.switched).Should(HaveLen(1))
				Expect(s.Channel(9)).To(emptyChannel())
			}, uint64(0)),
		)

		It("Should give a read of the clock a new load with the same Cuts after a "+
			"switch drops the segment, so the read keeps loading", func() {
			chs := make([]*state.Channel, 1)
			before := s.Load([]uint32{9}, chs)
			cuts := chs[0].Cuts
			Expect(w.Close()).To(Succeed())
			Expect(s.Switch(4)).To(Succeed())
			Eventually(a.switched).Should(HaveLen(1))
			Expect(s.Load([]uint32{9}, chs)).To(BeNumerically(">", before))
			Expect(chs[0]).To(emptyChannel())
			Expect(chs[0].Cuts).To(Equal(cuts))
		})
	})
})
