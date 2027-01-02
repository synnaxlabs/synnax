// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Copies with at most some samples a second", func() {
	// fourth is the rate of copies with one value for each 4 seconds, such as 4 to 7.
	const fourth telem.Rate = 0.25
	var (
		here  *sender
		other testutil.Core
		line  link.Key
		keys  channel.Keys
		// closed is true while nothing copies, as when Core A is off.
		closed bool
	)
	BeforeEach(func(ctx SpecContext) {
		here, other = serveSender(ctx, "Core A"), testutil.Serve(ctx, "Core B")
		line = here.linkTo(ctx, other, "Core B")
		keys, closed = here.channels(ctx, nil, "p_01"), false
	})
	// copyAs copies the samples here as aggregation of each slot from now on.
	copyAs := func(ctx context.Context, aggregation telem.Aggregation) {
		GinkgoHelper()
		here.apply(ctx, wholeCoreAs(line, reduced(fourth, aggregation)))
		if !closed {
			here.awaitPolicies(ctx)
		}
	}

	DescribeTable(
		"Should keep finer samples there when late ones come between them",
		func(
			ctx SpecContext, aggregation telem.Aggregation, stopped bool, values ...int64,
		) {
			here.store(ctx, keys, 4, 5)
			here.store(ctx, keys, 7, 8, 9, 10, 11)
			here.apply(ctx, wholeCore(line))
			here.arrive(ctx, other, keys, 4, 5, 7, 8, 9, 10, 11)
			here.settle(ctx, keys, 11)
			if closed = stopped; closed {
				here.close()
			}
			copyAs(ctx, aggregation)
			if closed {
				here.reopen(ctx)
			}
			here.store(ctx, keys, 12, 13, 14, 15, 16)
			here.arrive(ctx, other, keys, values...)
			here.store(ctx, keys, 6)
			with := append([]int64{4, 5, 6}, values[2:]...)
			here.arrive(ctx, other, keys, with...)
		},
		Entry("as averages", telem.AggregationAverage, false,
			int64(4), int64(5), int64(7), int64(8), int64(9), int64(10), int64(11),
			int64(13)),
		Entry("as first samples", telem.AggregationDecimate, false,
			int64(4), int64(5), int64(7), int64(8), int64(9), int64(10), int64(11),
			int64(12), int64(16)),
		Entry(
			"as averages, set while this Core was off",
			telem.AggregationAverage,
			true,
			int64(4),
			int64(5),
			int64(7),
			int64(8),
			int64(9),
			int64(10),
			int64(11),
			int64(13),
		),
	)

	It("Should reduce what waited while the link was down", func(ctx SpecContext) {
		here.store(ctx, keys, 1)
		here.apply(ctx, wholeCore(line))
		here.arrive(ctx, other, keys, 1)
		here.settle(ctx, keys, 1)
		here.cut(line)
		here.store(ctx, keys, 4, 5, 6, 7, 8, 9, 10, 11, 12)
		copyAs(ctx, telem.AggregationDecimate)
		here.restore(line)
		here.arrive(ctx, other, keys, 1, 4, 8, 12)
	})

	It("Should send nothing as the policies before said once the link is back", func(
		ctx SpecContext,
	) {
		here.store(ctx, keys, 1)
		here.isSlow = true
		here.reopen(ctx)
		here.apply(ctx, wholeCore(line))
		here.arrive(ctx, other, keys, 1)
		here.settle(ctx, keys, 1)
		here.cut(line)
		here.store(ctx, keys, 4, 5, 6, 7, 8, 9, 10, 11, 12)
		copyAs(ctx, telem.AggregationDecimate)
		here.restore(line)
		here.arrive(ctx, other, keys, 1, 4, 8, 12)
	})

	It("Should take a save with the same rate for no change", func(ctx SpecContext) {
		here.store(ctx, keys, 4, 5, 6, 7)
		here.store(ctx, keys, 9, 10, 11, 12)
		copyAs(ctx, telem.AggregationAverage)
		here.arrive(ctx, other, keys, 5, 10)
		copyAs(ctx, telem.AggregationAverage)
		By("Making the slot again, as its value was made with the same setting")
		here.store(ctx, keys, 8)
		here.arrive(ctx, other, keys, 5, 9)
	})

	It("Should send averages again to a rebuilt Core when none goes out", func(
		ctx SpecContext,
	) {
		here.store(ctx, keys, 4, 5, 6, 7, 8, 9, 10, 11, 12)
		copyAs(ctx, telem.AggregationAverage)
		here.arrive(ctx, other, keys, 5, 9)
		here.settle(ctx, keys, 11)
		backup := other.Backup(ctx)
		here.cut(line)
		rebuilt := testutil.ServeRebuilt(ctx, "Core B", backup)
		here.lines[line].LeadTo(rebuilt)
		here.restore(line)
		here.arrive(ctx, rebuilt, keys, 5, 9)
	})

	DescribeTable("Should come back only when a person asks for incomplete copies",
		func(ctx SpecContext, aggregation telem.Aggregation, values ...int64) {
			here.store(ctx, keys, 4, 5, 6, 7, 8, 9, 10, 11, 12)
			copyAs(ctx, aggregation)
			here.arrive(ctx, other, keys, values...)
			here.settle(ctx, keys, 11)
			here.lose(ctx, keys)
			here.readBack(ctx, line, new(telem.TimeRangeMax))
			Eventually(here.statusOf).WithArguments(ctx, line).
				WithTimeout(10 * time.Second).
				Should(SatisfyAll(
					HaveField("Variant", status.VariantWarning),
					HaveField("Description", ContainSubstring(
						"leaves out 1 channel whose copy once got at most 0.25 Hz",
					)),
				))
			Expect(here.Stored(ctx, keys[0])).To(BeEmpty())
			Expect(here.runtime.ReadBack(
				ctx, line, new(telem.TimeRangeMax), true,
			)).To(Succeed())
			here.regain(ctx, keys, values...)
		},
		Entry("of averages", telem.AggregationAverage, int64(5), int64(9)),
		Entry("of first samples", telem.AggregationDecimate,
			int64(4), int64(8), int64(12)),
	)
})
