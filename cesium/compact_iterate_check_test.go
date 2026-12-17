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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: an iterator partway through a segment that a rewrite replaces",
	func() {
		DescribeTable(
			"Should read each sample of its view once, and let the old file go "+
				"once it closes",
			func(ctx SpecContext, frozen bool) {
				w, _ := openWaiting(ctx)
				iter := MustSucceed(w.db.OpenIterator(cesium.IteratorConfig{
					Channels:      []cesium.ChannelKey{waitIndex, waitData},
					Bounds:        telem.TimeRangeMax,
					AutoChunkSize: 7000,
				}))
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
				got := make([]float64, 0, 3*waitSamples)
				step := func() bool {
					if !iter.Next(ctx, cesium.AutoSpan) {
						return false
					}
					for _, s := range iter.Value().Get(waitData).Series {
						got = append(got, s.Unmarshal[float64]()...)
					}
					return true
				}
				for len(got) == 0 || got[len(got)-1] < waitValue(1, 2000) {
					Expect(step()).To(BeTrue())
				}
				Expect(got[len(got)-1]).To(BeNumerically("<", waitValue(1, 20_000)))
				view := waitValues([]int{0, 1, 2}, waitCut1)
				stored := view
				if frozen {
					Expect(w.db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{waitIndex, waitData},
						waitCut2,
					)).To(Succeed())
					stored = waitValues([]int{0, 1, 2}, waitCut1, waitCut2)
				}
				w.drain(ctx)
				Expect(w.read(ctx)).To(Equal(stored))
				if frozen {
					Expect(
						waitSegments(w.files()),
					).To(Equal(4), "the old file and its copy")
				}
				for step() {
				}
				Expect(iter.Error()).To(Succeed())
				Expect(got).To(Equal(view))
				Expect(iter.Close()).To(Succeed())
				w.drain(ctx)
				Expect(waitSegments(w.files())).To(Equal(3))
				Expect(w.read(ctx)).To(Equal(stored))
				Expect(w.errors()).To(BeEmpty())
				w.close(ctx)
			},
			Entry("in a view that follows the stored data", false),
			Entry("in a view that a cut of the index froze", true),
		)
	})
