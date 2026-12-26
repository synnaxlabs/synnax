// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Repair helpers", func() {
	ShouldNotLeakGoroutinesPerSpec()
	var dir string
	BeforeEach(func() { dir = GinkgoT().TempDir() })
	seconds := func(s ...telem.TimeStamp) []telem.TimeStamp {
		out := make([]telem.TimeStamp, len(s))
		for i, v := range s {
			out[i] = v * telem.SecondTS
		}
		return out
	}
	decline := func(cesium.Report) bool { return false }

	It("Should give the config of a data directory", func() {
		cfg := testutil.PointerLog(dir)
		Expect(cfg.Dirname).To(Equal(dir))
		Expect(cfg.Version).To(Equal("0.0.0"))
	})

	It("Should write each commit of stamps and read them back", func(ctx SpecContext) {
		testutil.WriteSynced(ctx, dir, []telem.TimeStamp{1, 2}, []telem.TimeStamp{3})
		Expect(testutil.Stamps(ctx, dir)).To(Equal(seconds(1, 2, 3)))
	})

	It("Should write the stamps as the samples of the data channel too", func(
		ctx SpecContext,
	) {
		testutil.WriteSyncedData(ctx, dir, []telem.TimeStamp{1, 2})
		l := MustSucceed(storage.OpenLayer(ctx, testutil.PointerLog(dir)))
		stop := GoRun(ctx, l.Run)
		fr := MustSucceed(l.TS.Read(ctx, telem.TimeRangeMax, testutil.DataKey))
		Expect(stop()).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
		Expect(fr.Get(testutil.DataKey).Series).To(HaveLen(1))
		Expect(fr.Get(testutil.DataKey).Series[0].Len()).To(Equal(int64(2)))
		Expect(testutil.Stamps(ctx, dir)).To(Equal(seconds(1, 2)))
	})

	Describe("BreakCommit", func() {
		It("Should break the frame of the commit that holds the stamp", func(
			ctx SpecContext,
		) {
			testutil.WriteSynced(
				ctx,
				dir,
				[]telem.TimeStamp{1, 2},
				[]telem.TimeStamp{3},
			)
			testutil.BreakCommit(dir, 3*telem.SecondTS)
			rep := MustSucceed(storage.Repair(ctx, decline, testutil.PointerLog(dir)))
			Expect(rep.BadFrames).To(HaveLen(1))
		})

		It("Should fail when no commit holds the stamp", func(ctx SpecContext) {
			testutil.WriteSynced(ctx, dir, []telem.TimeStamp{1, 2})
			Expect(InterceptGomegaFailure(func() {
				testutil.BreakCommit(dir, 9*telem.SecondTS)
			})).To(MatchError(ContainSubstring("not to equal")))
		})
	})
})
