// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"runtime"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// waitsToLock reports whether a call of fn waits for the write lock of a group.
func waitsToLock(fn string) func() bool {
	return func() bool {
		stacks := make([]byte, 1<<20)
		stacks = stacks[:runtime.Stack(stacks, true)]
		for g := range strings.SplitSeq(string(stacks), "\n\n") {
			if strings.Contains(g, "sync.(*RWMutex).Lock(") &&
				strings.Contains(g, fn) {
				return true
			}
		}
		return false
	}
}

var _ = Describe("A write that a session refuses while it gives up its keys", func() {
	It("Should store the write when the holder closes after the refusal", func(
		ctx SpecContext,
	) {
		hold := newSyncHold()
		DeferCleanup(hold.free)
		db := openTestDB(ctx, syncHoldFS{FS: xfs.NewMem(), hold: hold})
		keys := channel.Keys{
			channel.Key(db.createStored(ctx, telem.Int64T)),
			channel.Key(db.createStored(ctx, telem.Int64T)),
		}
		slices.Sort(keys)
		open := func(name string, auth control.Authority, keys channel.Keys) *writer.Writer {
			GinkgoHelper()
			return MustSucceed(db.svc.Open(ctx, writer.Config{
				ControlSubject: control.Subject{Key: name, Name: name},
				Keys:           keys,
				Start:          13 * telem.SecondTS,
				Authorities:    []control.Authority{auth},
				// The holder stores its sample before the writer takes the key.
				Sync: new(true),
				// No sync covers the samples of the holder before its close.
				EnableAutoCommit:         new(true),
				AutoIndexPersistInterval: telem.Hour,
			}))
		}
		// The holder shares only the second key, so its close does not lock the group
		// of the writer.
		holder := open("holder", 1, keys[1:])
		Expect(holder.Write(clockedFrame(holder, keys[1:], 13))).To(BeTrue())
		w := open("writer", 2, keys)
		hold.armed.Store(true)
		closed := make(chan error, 1)
		go func() { closed <- holder.Close() }()
		Eventually(ctx, hold.held).Should(BeClosed())
		done := make(chan bool, 1)
		go func() {
			defer GinkgoRecover()
			defer close(done)
			done <- MustSucceed(w.Write(clockedFrame(w, keys, 14, 15)))
		}()
		Eventually(waitsToLock(".(*session).takeHeld(")).Should(BeTrue())
		hold.free()
		Eventually(ctx, done).Should(Receive(BeTrue()))
		Eventually(ctx, closed).Should(Receive(Succeed()))
		Expect(w.Close()).To(Succeed())
		Expect(db.values(ctx, telem.TimeRangeMax, uint32(keys[0]))).
			To(Equal([]int64{14, 15}))
		Expect(db.values(ctx, telem.TimeRangeMax, uint32(keys[1]))).
			To(Equal([]int64{13, 14, 15}))
	})
})
