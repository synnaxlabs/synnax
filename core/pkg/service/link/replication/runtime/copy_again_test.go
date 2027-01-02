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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// detail is how much of the samples here a copy gets, with what it then holds of the
// samples of storeOld.
type detail struct {
	replication.Samples
	values []int64
}

var _ = Describe("CopyAgain after a policy changed its detail", func() {
	var (
		here  *sender
		other testutil.Core
		line  link.Key
		keys  channel.Keys

		all = detail{
			Samples: replication.Samples{Variant: replication.AllSamples{}},
			values:  []int64{1, 2, 3, 4, 5, 6, 7, 8, 21, 22, 23, 24},
		}
		eachFourth = detail{
			Samples: reduced(4, telem.AggregationDecimate),
			values:  []int64{1, 5, 21},
		}
		averages = detail{
			Samples: reduced(4, telem.AggregationAverage),
			values:  []int64{2, 6, 22},
		}
		extremes = detail{
			Samples: reduced(4, telem.AggregationMinMax),
			values:  []int64{1, 4, 5, 8, 21, 24},
		}
	)
	BeforeEach(func(ctx SpecContext) {
		here, other = serveSender(ctx, "Core A"), testutil.Serve(ctx, "Core B")
		line = here.linkTo(ctx, other, "Core B")
		keys = here.channels(ctx, nil, "p_01")
	})
	// storeOld stores samples in two stretches with a gap between them, and a later one
	// that ends the last group.
	storeOld := func(ctx context.Context) {
		GinkgoHelper()
		here.store(ctx, keys, 1, 2, 3, 4, 5, 6, 7, 8)
		here.store(ctx, keys, 21, 22, 23, 24)
		here.store(ctx, keys, 31)
	}
	// becomes waits until the copy on to holds exactly values from before second 30.
	// What it holds of the later ones depends on whether their group has ended.
	becomes := func(ctx context.Context, to testutil.Core, values ...int64) {
		GinkgoHelper()
		Eventually(here.copyOf).WithArguments(ctx, to, keys[0]).
			WithTimeout(20*time.Second).
			ShouldNot(BeZero(), here.describeCopies(ctx))
		held := MustSucceed(here.copyOf(ctx, to, keys[0]))
		Eventually(func() []int64 {
			return lo.Filter(
				to.Stored(ctx, held.Key()), func(v int64, _ int) bool { return v < 30 },
			)
		}).WithTimeout(20*time.Second).
			Should(Equal(values), here.describeCopies(ctx))
	}
	// copyAs copies the samples here as d, and waits until the copy holds values.
	copyAs := func(ctx context.Context, d detail, values ...int64) {
		GinkgoHelper()
		here.apply(ctx, wholeCoreAs(line, d.Samples))
		becomes(ctx, other, values...)
		here.settle(ctx, keys, 24)
	}
	again := func(ctx context.Context) {
		GinkgoHelper()
		Expect(here.runtime.CopyAgain(ctx, line)).To(Succeed())
	}
	// expire removes the samples before second end here, as a retention rule does.
	expire := func(ctx context.Context, end telem.TimeStamp) {
		GinkgoHelper()
		Expect(here.Framer.ExpireTimeRange(
			ctx, keys, telem.TimeStamp(0).Range(end*telem.SecondTS),
		)).To(Succeed())
	}

	DescribeTable("Should make the old samples there what the policy says now",
		func(ctx SpecContext, from, to detail) {
			storeOld(ctx)
			copyAs(ctx, from, from.values...)
			here.apply(ctx, wholeCoreAs(line, to.Samples))
			again(ctx)
			becomes(ctx, other, to.values...)
		},
		Entry("from all to each fourth", all, eachFourth),
		Entry("from all to averages", all, averages),
		Entry("from all to extremes", all, extremes),
		Entry("from each fourth to all", eachFourth, all),
		Entry("from each fourth to averages", eachFourth, averages),
		Entry("from each fourth to extremes", eachFourth, extremes),
		Entry("from averages to all", averages, all),
		Entry("from averages to each fourth", averages, eachFourth),
		Entry("from averages to extremes", averages, extremes),
		Entry("from extremes to all", extremes, all),
		Entry("from extremes to each fourth", extremes, eachFourth),
		Entry("from extremes to averages", extremes, averages),
	)

	DescribeTable("Should keep there what this Core no longer has",
		func(ctx SpecContext, from, to detail, values []int64) {
			storeOld(ctx)
			copyAs(ctx, from, from.values...)
			expire(ctx, 10)
			here.apply(ctx, wholeCoreAs(line, to.Samples))
			again(ctx)
			becomes(ctx, other, values...)
		},
		Entry("from all to averages", all, averages,
			[]int64{1, 2, 3, 4, 5, 6, 7, 8, 22}),
		Entry("from all to each fourth", all, eachFourth,
			[]int64{1, 2, 3, 4, 5, 6, 7, 8, 21}),
		Entry("from averages to all", averages, all,
			[]int64{2, 6, 21, 22, 23, 24}),
		Entry("from each fourth to all", eachFourth, all,
			[]int64{1, 5, 21, 22, 23, 24}),
	)

	It("Should only fill a copy that always got every sample", func(ctx SpecContext) {
		storeOld(ctx)
		copyAs(ctx, all, all.values...)
		held := channel.Keys{MustSucceed(here.copyOf(ctx, other, keys[0])).Key()}
		here.cut(line)
		Expect(other.Framer.DeleteTimeRange(
			ctx, held, (2 * telem.SecondTS).Range(4*telem.SecondTS),
		)).To(Succeed())
		By("Writing another value there, which a copy that is replaced would lose")
		w := openControlled(ctx, other, held)
		Expect(MustSucceed(w.Write(framer.Frame{}.
			Append(w.Clocks()[held[0]], telem.NewSeriesSecondsTSV(2)).
			Append(held[0], telem.NewSeriesV[int64](9))))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		Expect(other.Stored(ctx, held[0])).To(ContainElement(int64(9)))
		again(ctx)
		here.restore(line)
		becomes(ctx, other, 1, 9, 3, 4, 5, 6, 7, 8, 21, 22, 23, 24)
	})

	It("Should know that a copy is thinned after this Core started again", func(
		ctx SpecContext,
	) {
		storeOld(ctx)
		copyAs(ctx, eachFourth, eachFourth.values...)
		here.apply(ctx, wholeCoreAs(line, all.Samples))
		here.store(ctx, keys, 41)
		here.arrive(ctx, other, keys, 1, 5, 21, 31, 41)
		here.reopen(ctx)
		again(ctx)
		becomes(ctx, other, 1, 2, 3, 4, 5, 6, 7, 8, 21, 22, 23, 24)
	})

	DescribeTable("Should give the same when a person asks twice",
		func(ctx SpecContext, from detail) {
			storeOld(ctx)
			copyAs(ctx, from, from.values...)
			here.apply(ctx, wholeCoreAs(line, all.Samples))
			again(ctx)
			again(ctx)
			becomes(ctx, other, all.values...)
			here.settle(ctx, keys, 24)
			again(ctx)
			here.settle(ctx, keys, 24)
			becomes(ctx, other, all.values...)
		},
		Entry("from each fourth", eachFourth),
		Entry("from averages", averages),
	)

	It("Should keep there what was deleted here while deletes were kept", func(
		ctx SpecContext,
	) {
		storeOld(ctx)
		cfg := wholeCoreAs(line, eachFourth.Samples)
		cfg.KeepDeleted = true
		here.apply(ctx, cfg)
		becomes(ctx, other, eachFourth.values...)
		here.settle(ctx, keys, 24)
		Expect(here.Framer.DeleteTimeRange(
			ctx, keys, telem.TimeStamp(0).Range(5*telem.SecondTS),
		)).To(Succeed())
		cfg = wholeCoreAs(line, all.Samples)
		cfg.KeepDeleted = true
		here.apply(ctx, cfg)
		again(ctx)
		becomes(ctx, other, 1, 5, 6, 7, 8, 21, 22, 23, 24)
	})

	DescribeTable("Should owe what it deleted there until it is written",
		func(
			ctx SpecContext,
			from, to detail,
			newest int64,
			interrupt func(context.Context, link.Key),
		) {
			target, setFree := testutil.ServeOnDisk(ctx, "Core C")
			toC := here.linkTo(ctx, target, "Core C")
			storeOld(ctx)
			here.apply(ctx, wholeCoreAs(toC, from.Samples))
			becomes(ctx, target, from.values...)
			here.settle(ctx, keys, 24)
			held := MustSucceed(here.copyOf(ctx, target, keys[0])).Key()
			Expect(target.Stored(ctx, held)).To(ContainElement(newest))
			here.cut(toC)
			here.apply(ctx, wholeCoreAs(toC, to.Samples))
			setFree(0)
			Expect(here.runtime.CopyAgain(ctx, toC)).To(Succeed())
			here.restore(toC)
			By(
				"Waiting until the newest part is deleted there, which the disk cannot take",
			)
			Eventually(func() []int64 { return target.Stored(ctx, held) }).
				WithTimeout(20 * time.Second).
				ShouldNot(ContainElement(newest))
			Eventually(here.statusOf).WithArguments(ctx, toC).
				WithTimeout(20 * time.Second).
				Should(SatisfyAll(
					HaveField("Variant", status.VariantWarning),
					HaveField("Message", "The disk of Core C is full"),
					HaveField("Details.Owing", uint32(1)),
				))
			interrupt(ctx, toC)
			setFree(testutil.DiskSize)
			becomes(ctx, target, to.values...)
		},
		Entry("samples, while the disk there is full", eachFourth, all, int64(31),
			func(context.Context, link.Key) {}),
		Entry("samples, when the line is cut", eachFourth, all, int64(31),
			func(_ context.Context, toC link.Key) {
				here.cut(toC)
				here.restore(toC)
			}),
		Entry("samples, when this Core starts again", eachFourth, all, int64(31),
			func(ctx context.Context, _ link.Key) { here.reopen(ctx) }),
		Entry("averages, when this Core starts again", all, averages, int64(24),
			func(ctx context.Context, _ link.Key) { here.reopen(ctx) }),
	)

	It("Should add a late sample between old averages without being asked", func(
		ctx SpecContext,
	) {
		here.store(ctx, keys, 1, 2, 3, 4, 5, 6)
		here.store(ctx, keys, 8, 9, 10, 11, 12, 13)
		here.store(ctx, keys, 31)
		here.apply(ctx, wholeCoreAs(line, averages.Samples))
		becomes(ctx, other, 2, 5, 9, 12)
		here.settle(ctx, keys, 13)
		here.apply(ctx, wholeCoreAs(line, all.Samples))
		here.store(ctx, keys, 41)
		here.settle(ctx, keys, 41)
		here.store(ctx, keys, 7)
		becomes(ctx, other, 2, 5, 7, 9, 12)
	})

	It("Should keep there what left this Core between two other samples", func(
		ctx SpecContext,
	) {
		storeOld(ctx)
		copyAs(ctx, all, all.values...)
		Expect(here.Framer.ExpireTimeRange(
			ctx, keys, (4 * telem.SecondTS).Range(6*telem.SecondTS),
		)).To(Succeed())
		here.apply(ctx, wholeCoreAs(line, eachFourth.Samples))
		again(ctx)
		becomes(ctx, other, 1, 4, 5, 21)
	})

	// takeOver copies the samples here as from over one link, and then as to over a new
	// link to the same Core.
	takeOver := func(ctx context.Context, from, to detail) (second link.Key) {
		GinkgoHelper()
		storeOld(ctx)
		copyAs(ctx, from, from.values...)
		here.deleteLink(ctx, line)
		second = here.linkTo(ctx, other, "Core B again")
		here.apply(ctx, wholeCoreAs(second, to.Samples))
		return second
	}

	DescribeTable("Should delete nothing there because the link is a new one",
		func(ctx SpecContext, from, to detail, values []int64) {
			second := takeOver(ctx, from, to)
			here.store(ctx, keys, 41, 42, 43, 44)
			here.store(ctx, keys, 51)
			here.settle(ctx, keys, 44)
			becomes(ctx, other, values...)
			By("Asking for that")
			Expect(here.runtime.CopyAgain(ctx, second)).To(Succeed())
			becomes(ctx, other, to.values...)
		},
		Entry("from all to each fourth", all, eachFourth, all.values),
		Entry("from all to averages", all, averages, all.values),
		Entry("from all to extremes", all, extremes, all.values),
		Entry("from each fourth to all", eachFourth, all,
			[]int64{1, 5, 6, 7, 8, 21, 22, 23, 24}),
		Entry("from averages to all", averages, all,
			[]int64{2, 6, 6, 7, 8, 22, 22, 23, 24}),
		Entry("from averages to averages", averages, averages, averages.values),
		Entry("from averages to extremes", averages, extremes, averages.values),
	)

	It("Should delete nothing there when this Core starts again after a new link", func(
		ctx SpecContext,
	) {
		takeOver(ctx, all, averages)
		here.reopen(ctx)
		here.settle(ctx, keys, 24)
		here.reopen(ctx)
		here.store(ctx, keys, 41, 42, 43, 44)
		here.store(ctx, keys, 51)
		here.settle(ctx, keys, 44)
		becomes(ctx, other, all.values...)
	})

	It("Should replace old samples at once when the memory could not be read", func(
		ctx SpecContext,
	) {
		storeOld(ctx)
		copyAs(ctx, eachFourth, eachFourth.values...)
		here.close()
		testutil.Corrupt[uuid.UUID, *runtime.Memory](ctx, here.DB)
		here.reopen(ctx)
		here.apply(ctx, wholeCoreAs(line, all.Samples))
		again(ctx)
		becomes(ctx, other, all.values...)
	})

	It("Should forget what a person asked for once it is there", func(
		ctx SpecContext,
	) {
		storeOld(ctx)
		copyAs(ctx, all, all.values...)
		here.cut(line)
		again(ctx)
		Expect(here.memoryOf(ctx, other)).
			To(HaveField("Asked", Equal([]channel.Key{keys[0]})))
		here.restore(line)
		here.settle(ctx, keys, 24)
		Eventually(here.memoryOf).WithArguments(ctx, other).
			WithTimeout(10 * time.Second).
			Should(HaveField("Asked", BeEmpty()))
	})

	DescribeTable("Should delete nothing there for a rule made after a person asked",
		func(ctx SpecContext, unrule func(context.Context) link.Key) {
			storeOld(ctx)
			copyAs(ctx, all, all.values...)
			to := unrule(ctx)
			Expect(here.runtime.CopyAgain(ctx, to)).To(Succeed())
			here.apply(ctx, wholeCoreAs(to, eachFourth.Samples))
			here.store(ctx, keys, 41, 42, 43, 44)
			here.settle(ctx, keys, 44)
			becomes(ctx, other, all.values...)
			By("Asking for that")
			Expect(here.runtime.CopyAgain(ctx, to)).To(Succeed())
			becomes(ctx, other, eachFourth.values...)
		},
		Entry("when the rule before it was gone", func(ctx context.Context) link.Key {
			here.stopCopies(ctx, replication.Destination{Link: line})
			return line
		}),
		Entry("when the link is a new one", func(ctx context.Context) link.Key {
			here.deleteLink(ctx, line)
			return here.linkTo(ctx, other, "Core B again")
		}),
	)

	It(
		"Should delete nothing there once the rule that a person asked for is gone",
		func(
			ctx SpecContext,
		) {
			storeOld(ctx)
			copyAs(ctx, all, all.values...)
			here.cut(line)
			again(ctx)
			here.stopCopies(ctx, replication.Destination{Link: line})
			here.apply(ctx, wholeCoreAs(line, eachFourth.Samples))
			here.restore(line)
			here.settle(ctx, keys, 24)
			becomes(ctx, other, all.values...)
		},
	)

	It("Should fill only the groups that a taken over copy lacks", func(
		ctx SpecContext,
	) {
		storeOld(ctx)
		copyAs(ctx, averages, averages.values...)
		held := channel.Keys{MustSucceed(here.copyOf(ctx, other, keys[0])).Key()}
		here.deleteLink(ctx, line)
		Expect(other.Framer.DeleteTimeRange(
			ctx, held, (5 * telem.SecondTS).Range(6*telem.SecondTS),
		)).To(Succeed())
		second := here.linkTo(ctx, other, "Core B again")
		here.apply(ctx, wholeCoreAs(second, extremes.Samples))
		becomes(ctx, other, 2, 5, 8, 22)
	})

	It("Should delete nothing that a rebuilt Core brought back", func(
		ctx SpecContext,
	) {
		storeOld(ctx)
		copyAs(ctx, averages, averages.values...)
		By("Sending a live value, so that the cut ends a stream")
		here.store(ctx, keys, 41, 42, 43, 44)
		here.store(ctx, keys, 51)
		here.settle(ctx, keys, 44)
		held := channel.Keys{MustSucceed(here.copyOf(ctx, other, keys[0])).Key()}
		backup := other.Backup(ctx)
		here.cut(line)
		other = testutil.ServeRebuilt(ctx, "Core B", backup)
		w := openControlled(ctx, other, held)
		MustSucceed(w.Write(framer.Frame{}.
			Append(w.Clocks()[held[0]], telem.NewSeriesSecondsTSV(1)).
			Append(held[0], telem.NewSeriesV[int64](9))))
		Expect(w.Close()).To(Succeed())
		here.lines[line].LeadTo(other)
		here.restore(line)
		becomes(ctx, other, 9, 6, 22)
	})
})
