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
	"maps"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// partKeptSizes returns, by key, the size of the samples of each record in the parts of
// the newest head of fs that only a kill of its segment marks, and that the head keeps.
func partKeptSizes(fs xfs.FS) (map[cesium.ChannelKey]telem.Size, error) {
	sizes := map[cesium.ChannelKey]telem.Size{}
	g, _ := partedNewest(fs)
	if g == 0 {
		return sizes, nil
	}
	h, s, err := checkpoint.Read(fs, g)
	if err != nil {
		return nil, err
	}
	index := checkpoint.NewIndex(h, s)
	o, err := checkpoint.New(checkpoint.Config{
		FS:         fs,
		DB:         h.DB,
		LogSize:    1 << 20,
		OnPrepared: func(uint64, error) {},
		OnFailed:   func(uint64, error) {},
		Executor:   func(f func()) { f() },
		Parts:      index,
	})
	if err != nil {
		return nil, err
	}
	// A kill marks only the records of the parts before it, so the size is that of the
	// records that the Drops leave less that of the records that every kill leaves.
	add := func(sign telem.Size, drops bool) error {
		for _, p := range index.Parts() {
			if err := o.Cache().Scan(
				p,
				func(key uint32) ([]state.Kill, bool) {
					return slices.DeleteFunc(
						slices.Clone(s.Kills),
						func(k state.Kill) bool {
							return k.Key != key || drops && !k.All
						},
					), true
				},
				func(key uint32, seg state.Segment) {
					sizes[key] += sign * seg.Pointers.Size()
				},
			); err != nil {
				return err
			}
		}
		return nil
	}
	if err = errors.Join(add(1, true), add(-1, false)); err != nil {
		return nil, err
	}
	maps.DeleteFunc(sizes, func(_ cesium.ChannelKey, size telem.Size) bool {
		return size == 0
	})
	return sizes, nil
}

// partKeptExecutor lets the owner of the heads make the next log before it writes a
// head, so the log can switch again while that write is held.
func partKeptExecutor() cesium.Option {
	return cesium.WithExecutor(func(f func()) {
		go func() {
			time.Sleep(10 * time.Millisecond)
			f()
		}()
	})
}

// advance asks for a switch.
func (r *partFailRun) advance(ctx context.Context) {
	GinkgoHelper()
	r.nudge(ctx)
	Eventually(r.clock.Pending).Should(BeNumerically(">", 0))
	r.clock.Advance(25 * time.Hour)
}

// unreadSwitch calls during while the next head is open, and then arms the fault, so
// the head after it cannot read the part that the next head wrote.
func (r *partFailRun) unreadSwitch(ctx context.Context, during func()) {
	GinkgoHelper()
	before, gate := r.newest(), r.fault.hold()
	r.advance(ctx)
	Eventually(gate.opened).Should(BeClosed())
	during()
	r.fault.arm(true)
	r.advance(ctx)
	Eventually(func() (bool, error) { return partFailLive(r.disk, before+2) }).
		Should(BeTrue(), "the switch to the log after the held head")
	r.nudge(ctx)
	Expect(r.newest()).To(Equal(before))
	close(gate.release)
	Eventually(func() bool { return r.taken.has(before + 2) }).
		Should(BeTrue(), "the state takes the parts of the second head")
	Expect(r.newest()).To(Equal(before + 2))
	Eventually(r.events).Should(ContainElement(
		ContainSubstring(cesium.ErrPartReadFailed.Error()),
	))
}

// refuse asks for a delete of the samples from first up to last, some of which are in a
// part that cannot be read. The DB must refuse it.
func (r *partFailRun) refuse(ctx context.Context, first, last int) {
	GinkgoHelper()
	Expect(r.db.DeleteTimeRange(ctx, partFailKeys, nil, telem.TimeRange{
		Start: telem.TimeStamp(first) * telem.SecondTS,
		End:   telem.TimeStamp(last) * telem.SecondTS,
	})).To(SatisfyAll(
		MatchError(cesium.ErrPartReadFailed), MatchError(errPartFail),
	))
}

var _ = Describe(
	"Check: deletes and a Drop while a switch cannot read the parts",
	func() {
		It(
			"Should commit each head, give back no deleted sample at any crash, "+
				"refuse a delete over those parts, and fold the deletes after a reopen",
			func(ctx SpecContext) {
				r := openPartFailRun(
					ctx,
					partFailStep{suffix: ".part", call: "read"},
					partKeptExecutor(),
				)
				stop := StartRun(r.db.Run)
				r.create(ctx)
				for s := 700; s <= 900; s += 100 {
					r.write(ctx, s, s+9)
				}
				r.blind = true
				r.im.set(true, false)
				r.unreadSwitch(ctx, func() { r.cut(ctx, 705, 803) })
				// The nudges put 10,000 in the time span of each part. Only later
				// samples fall outside the part that failed.
				r.write(ctx, 20_000, 20_009)
				r.refuse(ctx, 508, 703)
				r.refuse(ctx, 805, 20_003)
				r.cut(ctx, 20_003, 20_005)
				r.switchHead(ctx)
				r.drop(ctx)
				r.refuse(ctx, 20_000, 20_001)
				r.switchHead(ctx)
				stop()
				Expect(r.db.Close(ctx)).To(Succeed())
				failed := len(r.events())
				Expect(r.events()[1:]).To(HaveEach(SatisfyAll(
					ContainSubstring(cesium.ErrPartReadFailed.Error()),
					ContainSubstring(errPartFail.Error()),
				)))

				r.fault.arm(false)
				kept := MustSucceed(partKeptSizes(r.disk))
				Expect(kept).To(HaveKeyWithValue(partDelData, 20*8*telem.Byte))
				r.open(ctx)
				want := r.states[len(r.states)-1].String()
				stop = StartRun(r.db.Run)
				Expect(partFailReadKept(ctx, r.db, kept)).
					To(Equal(want), "after a reopen")
				r.cut(ctx, 508, 703)
				r.cut(ctx, 20_000, 20_001)
				r.switchHead(ctx)
				r.write(ctx, 21_000, 21_009)
				r.switchHead(ctx)
				r.im.set(false, true)
				want = r.states[len(r.states)-1].String()
				Expect(partFailRead(ctx, r.db)).To(Equal(want))
				stop()
				Expect(r.db.Close(ctx)).To(Succeed())
				Expect(r.events()[failed:]).To(HaveExactElements(
					ContainSubstring("cleared at head"),
				), "no read fails after the reopen")
				Expect(partKeptSizes(r.disk)).To(BeEmpty())
				Expect(partFailRecover(ctx, r.disk)).To(Equal(want), "after the folds")
				Expect(r.im.err).ToNot(HaveOccurred())
				Expect(len(r.im.list)).To(BeNumerically(">", 30), "crash images")
				Expect(r.check(ctx)).To(BeEmpty())
			},
		)

		DescribeTable(
			"Should keep the rest of a segment that a delete cut while the head that "+
				"puts it in a part was open",
			func(ctx SpecContext, first, last int, refused bool) {
				r := openPartFailRun(
					ctx,
					partFailStep{suffix: ".part", call: "read"},
					partKeptExecutor(),
				)
				stop := StartRun(r.db.Run)
				r.create(ctx)
				r.write(ctx, 700, 709)
				r.blind = true
				r.unreadSwitch(ctx, func() { r.cut(ctx, 703, 706) })
				if refused {
					r.refuse(ctx, first, last)
					// The kill of the first cut stays over a second head.
					r.switchHead(ctx)
				}
				r.fault.arm(false)
				if last > first {
					r.cut(ctx, first, last)
					r.switchHead(ctx)
				}
				want := r.states[len(r.states)-1].String()
				Expect(partFailRead(ctx, r.db)).To(Equal(want))
				stop()
				Expect(r.db.Close(ctx)).To(Succeed())
				// A switch that reads the part folds the kill and takes the samples
				// off.
				kept := map[cesium.ChannelKey]telem.Size{}
				if last == first {
					kept[partDelIndex], kept[partDelData] = 80, 80
				}
				Expect(partKeptSizes(r.disk)).To(Equal(kept))
				Expect(partFailRecover(ctx, r.disk)).To(Equal(want), "after a reopen")
				// A reopen that runs reads the parts again and folds the kept kills.
				r.open(ctx)
				stop = StartRun(r.db.Run)
				r.switchHead(ctx)
				Expect(partFailRead(ctx, r.db)).To(Equal(want), "after the fold")
				stop()
				Expect(r.db.Close(ctx)).To(Succeed())
				Expect(partKeptSizes(r.disk)).To(BeEmpty())
				Expect(partFailRecover(ctx, r.disk)).To(Equal(want), "after the folds")
			},
			Entry("and no later cut", 0, 0, false),
			Entry("and a cut after it", 707, 709, false),
			Entry("and a cut after it, refused at first", 707, 709, true),
			Entry("and a cut of its start, refused at first", 700, 702, true),
			Entry("and a cut over the first one, refused at first", 702, 708, true),
			Entry("and a cut of all of it", 700, 710, false),
			Entry("and a cut of all of it, refused at first", 700, 710, true),
		)
	},
)
