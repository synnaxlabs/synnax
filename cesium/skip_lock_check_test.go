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
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Skip check under the claim lock", func() {
	// flips returns a skip that is false on its first call and true after, as when a
	// writer loses control between the check with no lock and the claim lock.
	flips := func() func(cesium.ChannelKey) bool {
		calls := 0
		return func(cesium.ChannelKey) bool {
			calls++
			return calls > 1
		}
	}
	frame := func(index cesium.ChannelKey, first telem.TimeStamp) cesium.Frame {
		return telem.MultiFrame(
			[]cesium.ChannelKey{index},
			[]telem.Series{telem.NewSeriesSecondsTSV(first, first+1)},
		)
	}
	// opened opens a database with an index and a writer of it. When shared, it also
	// opens a second writer that shares the claim of the index. Each writer writes two
	// samples after the samples of the writers before it.
	opened := func(
		ctx SpecContext,
		shared bool,
	) (*cesium.DB, []*cesium.Writer, cesium.ChannelKey) {
		GinkgoHelper()
		db := mustOpenDBOnFS(ctx, xfs.NewMem())
		index := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key: index, IsIndex: true, DataType: telem.TimestampT,
		})).To(Succeed())
		n := 1
		if shared {
			n = 2
		}
		ws := make([]*cesium.Writer, n)
		for i := range ws {
			ws[i] = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index},
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			DeferCleanup(ws[i].Close)
			MustSucceed2(ws[i].Write(ctx, frame(index, telem.TimeStamp(10+2*i)), nil))
		}
		return db, ws, index
	}
	// lastCall returns the count of skip calls of a commit of the first writer that
	// opened returns, with a skip that is false on each call.
	lastCall := func(ctx SpecContext, shared bool) int {
		GinkgoHelper()
		_, ws, _ := opened(ctx, shared)
		calls := 0
		MustSucceed2(ws[0].Commit(ctx, func(cesium.ChannelKey) bool {
			calls++
			return false
		}))
		Expect(calls).To(BeNumerically(">", 0))
		return calls
	}

	It("Should skip a write when skip turns true under the claim lock", func(
		ctx SpecContext,
	) {
		db, ws, index := opened(ctx, false)
		written, skipped := MustSucceed2(ws[0].Write(ctx, frame(index, 10), flips()))
		Expect(skipped).To(BeTrue())
		Expect(written.Count()).To(BeZero())
		MustSucceed2(ws[0].Commit(ctx, nil))
		Expect(
			MustSucceed(db.Read(ctx, telem.TimeRangeMax, index)).Count(),
		).To(BeZero())
	})

	It("Should skip a commit when the last call of skip turns true", func(
		ctx SpecContext,
	) {
		last := lastCall(ctx, false)
		db, ws, index := opened(ctx, false)
		calls := 0
		end, refused := MustSucceed2(ws[0].Commit(ctx, func(cesium.ChannelKey) bool {
			calls++
			return calls == last
		}))
		Expect(refused).To(BeTrue())
		Expect(end).To(BeZero())
		Expect(
			MustSucceed(db.Read(ctx, telem.TimeRangeMax, index)).Count(),
		).To(BeZero())
	})

	It("Should make the last call of skip of a commit under the claim lock", func(
		ctx SpecContext,
	) {
		last := lastCall(ctx, true)
		db, ws, index := opened(ctx, true)
		entered, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		free := func() { once.Do(func() { close(release) }) }
		DeferCleanup(free)
		committed, other := make(chan error, 1), make(chan error, 1)
		go func() {
			defer GinkgoRecover()
			calls := 0
			_, _, err := ws[0].Commit(ctx, func(cesium.ChannelKey) bool {
				calls++
				if calls == last {
					close(entered)
					select {
					case <-release:
					case <-ctx.Done():
					}
				}
				return false
			})
			committed <- err
		}()
		Eventually(entered).Should(BeClosed())
		go func() {
			defer GinkgoRecover()
			_, _, err := ws[1].Commit(ctx, nil)
			other <- err
		}()
		// The second writer waits for the claim lock while the last call runs.
		Consistently(other, 200*time.Millisecond).ShouldNot(Receive())
		free()
		Eventually(committed).Should(Receive(BeNil()))
		Eventually(other).Should(Receive(BeNil()))
		Expect(
			MustSucceed(db.Read(ctx, telem.TimeRangeMax, index)).Len(),
		).To(BeEquivalentTo(4))
	})
})
