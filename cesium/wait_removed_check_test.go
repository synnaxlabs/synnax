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
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("WaitRemoved check of a key in removal", func() {
	var (
		disk *fstestutil.Interceptor
		db   *cesium.DB
		errs chan error
	)
	BeforeEach(func(ctx SpecContext) {
		disk, errs = fstestutil.Intercept(xfs.NewMem()), make(chan error, 10)
		db = DeferCloseContext(openDBOnFS(
			ctx,
			disk,
			cesium.WithErrorHandler(func(err error) { errs <- err }),
		))
		StartRun(db.Run)
	})
	// writeIndexes commits one sample to each of keys, each an index of its own.
	writeIndexes := func(ctx SpecContext, keys ...cesium.ChannelKey) {
		GinkgoHelper()
		for _, key := range keys {
			Expect(commitOn(
				ctx, db, key, telem.SecondTS,
				testutil.Types(testutil.Channel{
					Key: key, IsIndex: true, DataType: telem.TimestampT,
				}),
				telem.UnaryFrame(key, telem.NewSeriesSecondsTSV(1)),
			)).To(Succeed())
		}
	}
	wait := func(ctx SpecContext, key cesium.ChannelKey) chan error {
		waited := make(chan error, 1)
		go func() { waited <- db.WaitRemoved(ctx, []cesium.ChannelKey{key}) }()
		return waited
	}
	// expectGone waits until dir is gone. The wait for a key can end while an unlink of
	// one of its segments is in flight, and the directory then goes after that unlink.
	expectGone := func(dir string) {
		GinkgoHelper()
		Eventually(func() (bool, error) { return disk.Exists(dir) }).Should(BeFalse())
	}

	It("Should not end the wait on the failed removal of another key", func(
		ctx SpecContext,
	) {
		failing, other := GenerateChannelKey(), GenerateChannelKey()
		writeIndexes(ctx, failing, other)
		otherDir := strconv.Itoa(int(other))
		failEach(disk, removesIn(failing), errRemoveRefused)
		Expect(db.Delete([]cesium.ChannelKey{failing})).To(Succeed())
		Eventually(errs).Should(Receive(MatchError(errRemoveRefused)))
		held := disk.Hold(removesIn(other))
		Expect(db.Delete([]cesium.ChannelKey{other})).To(Succeed())
		Eventually(held.Held).Should(BeClosed())
		waited := wait(ctx, other)
		Consistently(waited, 100*time.Millisecond).ShouldNot(Receive())
		held.Release()
		Eventually(waited).Should(Receive(BeNil()))
		expectGone(otherDir)
	})

	It("Should end the wait for a removed key while the removal of a later key of the "+
		"same delete is held", func(ctx SpecContext) {
		first, later := GenerateChannelKey(), GenerateChannelKey()
		Expect(first).To(BeNumerically("<", later))
		writeIndexes(ctx, first, later)
		firstDir, laterDir := strconv.Itoa(int(first)), strconv.Itoa(int(later))
		firstHeld := disk.Hold(removesIn(first))
		Expect(db.Delete([]cesium.ChannelKey{first, later})).To(Succeed())
		Eventually(firstHeld.Held).Should(BeClosed())
		waited := wait(ctx, first)
		Consistently(waited, 50*time.Millisecond).ShouldNot(Receive())
		laterHeld := disk.Hold(removesIn(later))
		firstHeld.Release()
		Eventually(laterHeld.Held).Should(BeClosed())
		Eventually(waited).Should(Receive(BeNil()))
		expectGone(firstDir)
		laterHeld.Release()
		Eventually(wait(ctx, later)).Should(Receive(BeNil()))
		expectGone(laterDir)
	})
})
