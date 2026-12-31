// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package graph tracks every calculated channel, its dependencies, and its inferred
package writer_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A write that a late sample splits", func() {
	It("Should not be authorized when another writer takes control between its halves",
		func(ctx SpecContext) {
			// limit is how long a goroutine can take to reach the place where it waits.
			const limit = 10 * time.Second
			disk := Intercept(fs.NewMem())
			db := mustOpenDBOnFS(ctx, disk)
			key := channel.Key(db.createStored(ctx, telem.Int64T))
			cfg := controlConfig("low", 100, key)
			cfg.EnableAutoCommit, cfg.SkipsLate = new(true), new(true)
			low := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
			Expect(low.Write(samplesAt(low, 10, key))).To(BeTrue())

			// The sample at 10 s is late, so the write runs in halves. The first write
			// to the file is that of the sample at 11 s, in the older half.
			gate := disk.Hold(dataCalls(key, OpWrite, OpWriteAt))
			wrote := writeBeside(
				low,
				clockedFrame(low, channel.Keys{key}, 10, 11, 12, 13),
			)
			Eventually(ctx, gate.Held).Should(BeClosed())
			opened := make(chan *writer.Writer, 1)
			go func() {
				defer GinkgoRecover()
				cfg := controlConfig("high", 200, key)
				cfg.Start = 20 * telem.SecondTS
				opened <- MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
			}()
			// The open waits for the lock of the channel, and gets it before the newer
			// half does.
			Eventually(waitsToLock(".(*Service).Open("), limit).Should(BeTrue())
			Expect(wrote).ToNot(Receive(), "the hold did not catch the write")
			gate.Release()

			Eventually(ctx, wrote).Should(Receive(BeFalse()))
			var high *writer.Writer
			Eventually(ctx, opened).Should(Receive(&high))
			Expect(high.Close()).To(Succeed())
			Expect(low.Close()).To(Succeed())
			Expect(db.values(ctx, telem.TimeRangeMax, cesium.ChannelKey(key))).
				To(Equal([]int64{10, 11}))
		},
	)
})
