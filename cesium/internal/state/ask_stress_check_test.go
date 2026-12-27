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
	"runtime"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: calls that wait for a delete", func() {
	var (
		a *appended
		s *state.State
	)
	open := func() (stop func()) {
		GinkgoHelper()
		a = &appended{}
		s = MustSucceed(state.Open(config(a), head(5, 3)))
		a.s = s
		return run(s)
	}
	turns := func(n int) {
		for range n {
			runtime.Gosched()
		}
	}

	It("Should return nothing beside an error, and write nothing after it, when ctx "+
		"ends at any point", func(ctx SpecContext) {
		open()
		ended := make(chan struct{})
		quit := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(ended)
			for i := 0; ; i++ {
				select {
				case <-quit:
					return
				default:
				}
				d := MustSucceed(beginDelete(s, []uint32{5}, s.Drops(), 50, 80))
				turns(i % 9)
				Expect(d.Release()).To(Succeed())
				turns(i % 5)
			}
		}()
		failed, passed := 0, 0
		count := func(err error) {
			GinkgoHelper()
			if err == nil {
				passed++
				return
			}
			failed++
			Expect(err).To(MatchError(context.Canceled))
		}
		for i := range 1500 {
			w := MustSucceed(s.OpenWriter(ctx, clockWriter(300, false, 5)))
			short, cancel := context.WithCancel(ctx)
			go func() {
				turns(i % 23)
				cancel()
			}()
			room, err := w.ClaimFor(short, 60, 70)
			if err != nil {
				Expect(room).To(BeZero())
			} else {
				Expect(room).To(Equal(telem.TimeStampMax))
			}
			count(err)
			Expect(w.Close()).To(Succeed())
			opened, err := s.OpenWriter(short, clockWriter(60, false, 5))
			count(err)
			if err != nil {
				Expect(opened).To(BeNil())
			} else {
				Expect(opened.Close()).To(Succeed())
			}
			clocks, err := s.PickClocks(
				short, [][]uint32{{6}}, nil, nil, 100, false,
			)
			count(err)
			if err != nil {
				Expect(clocks).To(BeNil())
			}
			cancel()
			// A claim that a call left behind would refuse this open.
			Expect(MustSucceed(
				s.OpenWriter(ctx, clockWriter(60, false, 5)),
			).Close()).To(Succeed())
		}
		close(quit)
		Eventually(ended, 10*time.Second).Should(BeClosed())
		Expect(failed).To(BeNumerically(">", 0))
		Expect(passed).To(BeNumerically(">", 0))
	})

	// waiting starts a commit at 40 that waits for the delete d.
	waiting := func(ctx context.Context) (
		w *state.Writer, d *state.Delete, committed chan error,
	) {
		GinkgoHelper()
		d = MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 35, 45))
		w = MustSucceed(s.OpenWriter(ctx, state.WriterConfig{
			Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
			Clock: 5, Start: 300,
		}))
		seg, ok := MustSucceed2(w.Held(6))
		Expect(ok).To(BeTrue())
		committed = make(chan error, 1)
		go func() {
			_, err := w.Commit(
				nil, commit(1, 2, 0, 40, 40, slot(seg.ID, seg.Length+4)),
			)
			committed <- err
		}()
		return w, d, committed
	}
	openSample := func() (stop func()) {
		GinkgoHelper()
		a = &appended{}
		s = MustSucceed(state.Open(config(a), sample()))
		a.s, a.seq = s, sample().Sequence
		return run(s)
	}

	It("Should answer a commit when the state closes during its wait", func(
		ctx SpecContext,
	) {
		closedFirst := 0
		for i := range 300 {
			stop := openSample()
			_, d, committed := waiting(ctx)
			turns(i % 40)
			released := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(released)
				turns(i % 7)
				if i%2 == 0 {
					// The state can close first.
					Expect(d.Release()).To(Or(
						Succeed(),
						MatchError(ContainSubstring("state is closed")),
					))
				}
			}()
			turns(i % 11)
			stop()
			var err error
			Eventually(committed, 10*time.Second).Should(Receive(&err))
			if err != nil {
				closedFirst++
				Expect(err).To(MatchError(ContainSubstring("state is closed")))
			} else {
				Expect(i%2).To(BeZero(), "the delete that it waits for never ended")
			}
			Eventually(released, 10*time.Second).Should(BeClosed())
		}
		Expect(closedFirst).To(BeNumerically(">=", 150))
	})
})

var _ = Describe("Check: a load, then a delete claim, then a load", func() {
	var (
		s       *state.State
		record  state.Segment
		loads   int
		between func()
	)
	BeforeEach(func() {
		loads, between = 0, nil
		a := &appended{}
		cfg := config(a)
		cfg.Preload = func(
			pre []state.Preload,
			needs state.Needs,
		) ([]state.Preload, error) {
			loads++
			pre = pre[:0]
			for _, key := range needs.Keys {
				ch := s.Channel(key)
				p := state.Preload{Key: key, Parts: ch.Parts, Kills: ch.Kills}
				if key == 6 && len(ch.Kills) == 0 {
					p.Segments = []state.Segment{record}
				}
				// No key has key 6 as its clock, so the load has no users of it.
				if slices.Contains(needs.Users, key) {
					Expect(key).To(Equal(uint32(6)))
					p.UserParts = s.Parts()
				}
				pre = append(pre, p)
			}
			if f := between; f != nil {
				between = nil
				f()
			}
			return pre, nil
		}
		s = MustSucceed(state.Open(cfg, sample()))
		Expect(s.Replay(10, []log.Record{
			&log.Seal{Segment: 3, Length: 12, TailCRC: 3},
		})).To(Succeed())
		a.s, a.seq = s, 10
		run(s)
		MustSucceed(s.Snapshot())
		record = segments(s.Channel(6))[0]
		Expect(s.Parted(
			5,
			[]state.Tag{{Part: 7, Segment: record}},
			[]state.PartRange{{Key: 6, Oldest: 7, Newest: 7, Size: 12}},
			[]state.Part{{ID: 7}},
			nil,
			func(uint64) {},
		)).To(Succeed())
		MustSucceed(s.Snapshot())
		// The state no longer holds the segment, so only a load can give the record.
		Expect(s.Channel(6).Oldest).To(Equal(uint64(7)))
		Expect(segments(s.Channel(6))).To(BeEmpty())
	})
	It("Should wait for the delete, then load again and claim", func(
		ctx SpecContext,
	) {
		w := MustSucceed(s.OpenWriter(ctx, state.WriterConfig{
			Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
			Clock: 5, Start: 40,
		}))
		begun := make(chan *state.Delete, 1)
		claim := func() {
			GinkgoHelper()
			begun <- MustSucceed(s.BeginCuts([]uint32{6}, s.Drops(), 4, 9))
		}
		loads, between = 0, claim
		short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		Expect(w.ClaimFor(short, 5, 8)).Error().
			To(MatchError(context.DeadlineExceeded))
		var d *state.Delete
		Expect(begun).To(Receive(&d))
		Expect(d.Release()).To(Succeed())

		loads, between = 0, claim
		answers := make(chan error, 1)
		go func() {
			_, err := w.ClaimFor(ctx, 5, 8)
			answers <- err
		}()
		Consistently(answers, 50*time.Millisecond).ShouldNot(Receive())
		Eventually(begun).Should(Receive(&d))
		Expect(d.Release()).To(Succeed())
		Eventually(answers).Should(Receive(BeNil()))
		Expect(loads).To(BeNumerically(">=", 2))
		Expect(w.Close()).To(Succeed())
	})
})
