// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator_test

import (
	"math/rand/v2"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: time.of over converted stamps that repeat", func() {
	DescribeTable(
		"Should give each output the stored stamp of the sample that it uses",
		func(
			ctx SpecContext,
			expression string,
			chunk int64,
			expected []telem.TimeStamp,
		) {
			old := writeOld(ctx, stampsAt(1, 2, 5, 5, 5, 8), stampsAt(1, 4, 5, 5, 9))
			store := DeferClose(storagetestutil.OpenLayer(
				GinkgoT().Context(),
				storage.LayerConfig{
					TSFS: old.disk,
					KVFS: old.kv.CrashClone(vfs.CrashCloneCfg{
						UnsyncedDataPercent: 100,
						RNG:                 rand.New(rand.NewPCG(1, 2)),
					}),
				},
			))
			node := testutil.NewNode(
				ctx,
				distribution.LayerConfig{Storage: store.Layer},
			)
			iteratorSvc, channelSvc, calcSvc := openServices(ctx, node)
			calc := MustSucceed(calctestutil.Creator{
				DB: node.DB, Channel: channelSvc, Calculation: calcSvc,
			}.Create(ctx, calctestutil.Calculation{
				Name:       "times",
				Expression: expression,
				Primary:    new(old.primary.Key()),
			}))
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:      []channel.Key{calc.Key()},
				Bounds:    telem.TimeRangeMax,
				ChunkSize: chunk,
			}))
			var got []telem.TimeStamp
			Expect(iter.SeekFirst()).To(BeTrue())
			for iter.Next(iterator.AutoSpan) {
				fr := iter.Value()
				for _, s := range fr.Get(calc.Key()).Series {
					got = append(got, s.Unmarshal[telem.TimeStamp]()...)
				}
			}
			Expect(iter.Error()).ToNot(HaveOccurred())
			Expect(iter.Close()).To(Succeed())
			Expect(got).To(Equal(expected))
		},
		Entry("of the primary, in chunks of 1",
			"if slow < 0.0 {\n\treturn time.of(slow)\n}\nreturn time.of(fast)",
			int64(1), stampsAt(1, 2, 5, 5, 5, 8)),
		Entry("of the primary, in one chunk",
			"if slow < 0.0 {\n\treturn time.of(slow)\n}\nreturn time.of(fast)",
			int64(100), stampsAt(1, 2, 5, 5, 5, 8)),
		Entry("of a channel on the clock of the primary",
			"if fast < 0.0 {\n\treturn time.of(fast)\n}\nreturn time.of(other)",
			int64(2), stampsAt(1, 2, 5, 5, 5, 8)),
		Entry("of a channel on another clock, in chunks of 1",
			"if fast < 0.0 {\n\treturn time.of(fast)\n}\nreturn time.of(slow)",
			int64(1), stampsAt(1, 1, 5, 5, 5, 5)),
		Entry("of a channel on another clock, in one chunk",
			"if fast < 0.0 {\n\treturn time.of(fast)\n}\nreturn time.of(slow)",
			int64(100), stampsAt(1, 1, 5, 5, 5, 5)),
	)
})
