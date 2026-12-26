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
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Relay stop check", func() {
	It("Should not block the writes of a stored channel once the relay stops", func(
		ctx SpecContext,
	) {
		store := storagetestutil.OpenLayer(
			GinkgoT().Context(),
			storage.LayerConfig{ClockKeys: newClockKeys},
		)
		DeferCleanup(func() { Expect(store.Close()).To(Succeed()) })
		store.TS.SetRecordedClocks(nil)
		run, stopRun := context.WithCancel(GinkgoT().Context())
		host := testutil.OpenNode(run, distribution.LayerConfig{Storage: store.Layer})
		DeferCleanup(func() {
			Expect(host.Close()).To(Or(Succeed(), MatchError(context.Canceled)))
		})
		keys := createData(ctx, host, "relay_stop_data")
		wCtx, cancel := context.WithCancel(ctx)
		DeferCleanup(cancel)
		w := MustSucceed(host.Framer.OpenWriter(wCtx, writer.Config{
			ControlSubject: testSubject,
			Keys:           keys,
			Start:          telem.SecondTS,
		}))
		stopRun()
		// More frames than the relay's write buffer holds.
		const frames = 20000
		written := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(written)
			for i := range telem.TimeStamp(frames) {
				Expect(w.Write(clockedFrame(w, keys, i+1))).To(BeTrue())
			}
			Expect(w.Close()).To(Succeed())
		}()
		Eventually(written).WithTimeout(time.Minute).Should(BeClosed())
	})
})
