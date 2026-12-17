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
	"os"
	"slices"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// refuse asks for a cut that needs a part that cannot be read.
func (r *partFailRun) refuse(ctx context.Context, first, last int) {
	GinkgoHelper()
	Expect(r.db.DeleteTimeRange(ctx, partFailKeys, telem.TimeRange{
		Start: telem.TimeStamp(first) * telem.SecondTS,
		End:   telem.TimeStamp(last) * telem.SecondTS,
	})).To(MatchError(errPartFail))
}

var _ = Describe(
	"Check: deletes and a Drop while a switch cannot read the parts",
	func() {
		It(
			"Should commit each head, give back no deleted sample at any crash, and fold "+
				"the deletes after a reopen",
			func(ctx SpecContext) {
				r := openPartFailRun(ctx, partFailStep{suffix: ".part", call: "read"})
				stop := StartRun(r.db.Run)
				cleared := r.firstHead(ctx)
				// Cut after the snapshot and before publication. A later cut would
				// warm the cache and hide the read fault at the next switch.
				before, gate := r.newest(), r.fault.hold()
				resume := sync.OnceFunc(func() { close(gate.release) })
				DeferCleanup(resume)
				r.nudge(ctx)
				Eventually(r.clock.Pending).Should(BeNumerically(">", 0))
				r.clock.Advance(25 * time.Hour)
				Eventually(gate.opened).Should(BeClosed())
				r.blind = true
				r.im.set(true, false)
				r.cut(ctx, 205, 305)
				r.fault.arm(true)
				resume()
				Eventually(r.newest).Should(Equal(before + 1))
				_, parts := partedNewest(r.disk)
				Expect(parts).To(BeNumerically(">", 0))
				r.switchHead(ctx)
				unread := SatisfyAll(
					ContainSubstring(cesium.ErrPartReadFailed.Error()),
					ContainSubstring(errPartFail.Error()),
				)
				Eventually(r.events).Should(HaveExactElements(Equal(cleared), unread))
				r.write(ctx, 700, 709)
				r.refuse(ctx, 508, 703)
				r.switchHead(ctx)
				r.drop(ctx)
				r.refuse(ctx, 100, 104)
				r.switchHead(ctx)
				stop()
				Expect(r.db.Close(ctx)).To(Succeed())
				failed := len(r.events())
				Expect(r.events()[1:]).To(HaveEach(unread))

				r.fault.arm(false)
				r.open(ctx)
				want := r.states[len(r.states)-1].String()
				stop = StartRun(r.db.Run)
				Expect(partFailRead(ctx, r.db)).To(Equal(want), "after a reopen")
				r.cut(ctx, 508, 703)
				r.cut(ctx, 100, 104)
				r.cut(ctx, 400, 403)
				r.switchHead(ctx)
				r.write(ctx, 800, 809)
				r.switchHead(ctx)
				r.im.set(false, true)
				want = r.states[len(r.states)-1].String()
				Expect(partFailRead(ctx, r.db)).To(Equal(want))
				stop()
				Expect(r.db.Close(ctx)).To(Succeed())
				Expect(r.events()[failed:]).To(HaveExactElements(
					ContainSubstring("cleared at head"),
				), "no read fails after the reopen")
				Expect(partFailRecover(ctx, r.disk)).To(Equal(want), "after the folds")
				Expect(r.im.err).ToNot(HaveOccurred())
				Expect(len(r.im.list)).To(BeNumerically(">", 30), "crash images")
				Expect(r.check(ctx)).To(BeEmpty())
			},
		)

		DescribeTable(
			"Should keep the rest of a segment that a delete cut while the head that puts "+
				"it in a part was open",
			func(ctx SpecContext, first, last int, readable bool) {
				// The delay lets the owner of the heads make the next log before it
				// writes a head, so the log can switch again while that write is held.
				delayed := func(f func()) {
					go func() {
						time.Sleep(10 * time.Millisecond)
						f()
					}()
				}
				r := openPartFailRun(
					ctx,
					partFailStep{suffix: ".part", call: "read"},
					cesium.WithExecutor(delayed),
				)
				stop := StartRun(r.db.Run)
				r.create(ctx)
				r.write(ctx, 700, 709)
				r.blind = true
				before, gate := r.newest(), r.fault.hold()
				advance := func() {
					r.nudge(ctx)
					Eventually(r.clock.Pending).Should(BeNumerically(">", 0))
					r.clock.Advance(25 * time.Hour)
				}
				advance()
				Eventually(gate.opened).Should(BeClosed())
				r.cut(ctx, 703, 706)
				r.fault.arm(true)
				advance()
				Eventually(func() bool {
					f := MustSucceed(r.disk.Open(log.Name(before+2), os.O_RDONLY))
					defer func() { Expect(f.Close()).To(Succeed()) }()
					header := make([]byte, 512)
					MustSucceed(f.ReadAt(header, 0))
					return slices.ContainsFunc(
						header,
						func(b byte) bool { return b != 0 },
					)
				}).Should(BeTrue(), "the switch to the log after the held head")
				r.nudge(ctx)
				Expect(r.newest()).To(Equal(before))
				close(gate.release)
				Eventually(r.newest).Should(Equal(before + 2))
				Eventually(r.events).Should(ContainElement(
					ContainSubstring(cesium.ErrPartReadFailed.Error()),
				))
				if last > first {
					if !readable {
						r.refuse(ctx, first, last)
						r.switchHead(ctx)
					}
					r.fault.arm(false)
					r.cut(ctx, first, last)
					r.switchHead(ctx)
				}
				r.fault.arm(false)
				want := r.states[len(r.states)-1].String()
				Expect(partFailRead(ctx, r.db)).To(Equal(want))
				stop()
				Expect(r.db.Close(ctx)).To(Succeed())
				Expect(partFailRecover(ctx, r.disk)).To(Equal(want), "after a reopen")
				// A reopen that runs reads the parts again and folds the kept kills.
				r.open(ctx)
				stop = StartRun(r.db.Run)
				r.switchHead(ctx)
				Expect(partFailRead(ctx, r.db)).To(Equal(want), "after the fold")
				stop()
				Expect(r.db.Close(ctx)).To(Succeed())
				Expect(partFailRecover(ctx, r.disk)).To(Equal(want), "after the folds")
			},
			Entry("and no later cut", 0, 0, false),
			Entry("and a cut after it, with the part unread", 707, 709, false),
			Entry("and a cut after it, with the part readable", 707, 709, true),
			Entry("and a cut of its start, with the part unread", 700, 702, false),
			Entry(
				"and a cut over the first one, with the part unread",
				702,
				708,
				false,
			),
			Entry("and a cut of all of it, with the part unread", 700, 710, false),
			Entry("and a cut of all of it, with the part readable", 700, 710, true),
		)
	},
)
