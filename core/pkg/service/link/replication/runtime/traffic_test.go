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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/testutil"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Traffic", func() {
	It("Should count the bytes of the copies in the direction that they go", func(
		ctx SpecContext,
	) {
		here, other := serveSender(ctx, "Engine"), testutil.Serve(ctx, "Lab")
		// Each sample is 8 bytes, and so is its time. A rate covers 10 seconds.
		seconds := lo.RangeFrom(int64(1), 1000)
		rate := And(BeNumerically(">=", 1600), BeNumerically("<", 1800))
		expect := func(s *sender, to link.Key, counts ...OmegaMatcher) {
			GinkgoHelper()
			Eventually(s.Link.Traffic).WithTimeout(10 * time.Second).
				Should(ConsistOf(And(append(counts, HaveField("Link", to))...)))
		}
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, seconds...)
		to := here.linkTo(ctx, other, "Lab")
		here.apply(ctx, wholeCore(to))
		here.arrive(ctx, other, keys, seconds...)
		expect(here, to, HaveField("Sent", rate), HaveField("Received", BeZero()))

		rebuilt := here.rebuild(ctx, here.Backup(ctx), to)
		rebuilt.readBack(ctx, to, new(telem.TimeStamp(0).Range(2000*telem.SecondTS)))
		rebuilt.regain(ctx, keys, seconds...)
		expect(rebuilt, to, HaveField("Received", rate))
	})

	It("Should count what a copy of averages gets, not what this Core stores", func(
		ctx SpecContext,
	) {
		here, other := serveSender(ctx, "Engine"), testutil.Serve(ctx, "Lab")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, lo.RangeFrom(int64(1), 1000)...)
		to := here.linkTo(ctx, other, "Lab")
		here.apply(ctx, wholeCoreAs(to, reduced(0.25, telem.AggregationAverage)))
		// One average for each 4 samples, where every sample is over 1600.
		Eventually(here.Link.Traffic).WithTimeout(20 * time.Second).
			Should(ConsistOf(HaveField("Sent", And(
				BeNumerically(">=", 390), BeNumerically("<", 600),
			))))
	})

	It("Should not count the messages of a writer that hold no samples", func(
		ctx SpecContext,
	) {
		here, other := serveSender(ctx, "Engine"), testutil.Serve(ctx, "Lab")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		to := here.linkTo(ctx, other, "Lab")
		here.apply(ctx, wholeCore(to))
		here.arrive(ctx, other, keys, 1)
		var traffic []link.Traffic
		Eventually(func() []link.Traffic {
			traffic = here.Link.Traffic()
			return traffic
		}).WithTimeout(10 * time.Second).
			Should(ConsistOf(HaveField("Sent", BeNumerically(">", 0))))
		// The message that opens the writer alone is over 15 bytes a second. The first
		// rate holds it, before it leaves the 10 seconds.
		Expect(traffic[0].Sent).To(BeNumerically("<", 15))
	})
})
