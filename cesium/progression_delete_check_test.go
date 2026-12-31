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
	"math/rand/v2"
	"path"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A delete during an encode try", func() {
	It("Should encode a clock whose irregular stamps it removed", func(
		ctx SpecContext,
	) {
		const irregular, regular = 30_000, 20_000
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		dir := strconv.FormatUint(uint64(idx), 10)
		mem := fstestutil.Intercept(xfs.NewMem())
		db := MustOpenContext(cesium.Open(
			ctx,
			"",
			cesium.WithFS(mem),
			cesium.WithGCConfig(rewrite.GCConfig{Rate: 1 << 30}),
		))
		StartRun(db.Run)
		// The first remove of a segment of idx ends an encode try that did not fit.
		tried := mem.Hold(func(c *fstestutil.Call) bool {
			return segmentRemove(c) && path.Dir(c.Path) == dir
		})
		types := testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)
		write := func(stamps []telem.TimeStamp) {
			GinkgoHelper()
			fr := telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries(stamps),
				telem.NewSeries(make([]int64, len(stamps))),
			})
			Expect(commitOn(ctx, db, idx, stamps[0], types, fr)).To(Succeed())
		}
		r := rand.New(rand.NewPCG(3, 4))
		stamps := make([]telem.TimeStamp, irregular+regular)
		x := telem.SecondTS
		for i := range stamps {
			if i < irregular {
				x += telem.TimeStamp(1 + r.Int64N(1_000_000))
			} else {
				x += 40_000
			}
			stamps[i] = x
		}
		write(stamps)
		// A sample past the span bound seals the segments of stamps.
		write([]telem.TimeStamp{x + (1<<22)*telem.SecondTS})
		Eventually(tried.Held).Should(BeClosed())
		dead := stamps[0].Range(stamps[irregular])
		Expect(db.DeleteTimeRange(ctx, keys, nil, dead)).To(Succeed())
		tried.Release()
		// Version 2 gives these stamps one block and its trailer, and version 1 three.
		Eventually(segmentSizes).WithArguments(mem, idx).
			Should(ConsistOf(int64(65_540), int64(8)))
	})
})
