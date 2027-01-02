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
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// readBack asks for the samples in tr that the Core at the other end of the link with
// key holds, or stops the read-back when tr is nil.
func (s *sender) readBack(ctx context.Context, key link.Key, tr *telem.TimeRange) {
	GinkgoHelper()
	Expect(s.runtime.ReadBack(ctx, key, tr, false)).To(Succeed())
}

// lose removes the samples of keys on s, as a cleanup rule does. Their copies keep
// them.
func (s *sender) lose(ctx context.Context, keys channel.Keys) {
	GinkgoHelper()
	Expect(s.Framer.ExpireTimeRange(ctx, keys, telem.TimeRangeMax)).To(Succeed())
	for _, key := range keys {
		Expect(s.Stored(ctx, key)).To(BeEmpty())
	}
}

// regain waits until s stores exactly values for each of keys.
func (s *sender) regain(ctx context.Context, keys channel.Keys, values ...int64) {
	GinkgoHelper()
	for _, key := range keys {
		Eventually(func() []int64 { return s.Stored(ctx, key) }).
			WithTimeout(20*time.Second).
			Should(Equal(values), s.describeCopies(ctx))
	}
}

// rebuild returns the Core that takes the place of s, which was rebuilt from backup and
// has no samples. s loses the link with key, as a Core that is gone does.
func (s *sender) rebuild(ctx context.Context, backup []byte, key link.Key) *sender {
	GinkgoHelper()
	s.deleteLink(ctx, key)
	rebuilt := openSender(ctx, testutil.ServeRebuilt(ctx, "Engine", backup))
	rebuilt.lines[key] = s.lines[key]
	return rebuilt
}

var _ = Describe("Read back", func() {
	var (
		here  *sender
		other testutil.Core
		all   = new(telem.TimeStamp(0).Range(100 * telem.SecondTS))
	)
	BeforeEach(func(ctx SpecContext) {
		here, other = serveSender(ctx, "Engine"), testutil.Serve(ctx, "Lab")
	})
	describes := func(text string) OmegaMatcher {
		return HaveField("Description", ContainSubstring(text))
	}

	It("Should bring back the samples of a Core that was rebuilt", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01", "p_02")
		here.store(ctx, keys, 1, 2)
		to := here.linkTo(ctx, other, "Lab")
		here.apply(ctx, wholeCore(to))
		here.arrive(ctx, other, keys, 1, 2)

		rebuilt := here.rebuild(ctx, here.Backup(ctx), to)
		Expect(rebuilt.Stored(ctx, keys[0])).To(BeEmpty())
		rebuilt.store(ctx, keys, 5)
		rebuilt.arrive(ctx, other, keys, 1, 2, 5)
		Expect(rebuilt.Stored(ctx, keys[0])).To(HaveExactElements(int64(5)))

		rebuilt.readBack(ctx, to, all)
		rebuilt.regain(ctx, keys, 1, 2, 5)
		Eventually(rebuilt.statusOf).WithArguments(ctx, to).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Details.ReadsBack", BeFalse()),
				describes("The samples of this copy are back."),
			))
		rebuilt.arrive(ctx, other, keys, 1, 2, 5)
	})

	It("Should bring back each sample in the unit that it had", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2)
		here.ApplyTo(ctx, keys[0],
			channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "psi"}),
			channel.NewLabelUnitAction(channel.LabelUnitPayload{
				Key: channel.UnlabeledUnit, Unit: "bar",
			}),
		)
		here.store(ctx, keys, 5, 6)
		to := here.linkTo(ctx, other, "Lab")
		here.apply(ctx, wholeCore(to))
		here.arrive(ctx, other, keys, 1, 2, 5, 6)

		rebuilt := here.rebuild(ctx, here.Backup(ctx), to)
		rebuilt.store(ctx, keys, 9)
		rebuilt.arrive(ctx, other, keys, 1, 2, 5, 6, 9)
		rebuilt.readBack(ctx, to, all)
		rebuilt.regain(ctx, keys, 1, 2, 5, 6, 9)
		Expect(rebuilt.Channel.StoredUnits(
			ctx, keys[0], telem.TimeStamp(0).Range(4*telem.SecondTS),
		)).To(Equal([]channel.UnitKey{0}))
		Expect(rebuilt.Channel.StoredUnits(
			ctx, keys[0], (4 * telem.SecondTS).Range(9*telem.SecondTS),
		)).To(Equal([]channel.UnitKey{firstPSI}))
	})

	It("Should bring back the units that a backup lacks", func(ctx SpecContext) {
		type units = map[channel.UnitKey]string
		setPSI := channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "psi"})
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		to := here.linkTo(ctx, other, "Lab")
		here.apply(ctx, wholeCore(to))
		here.arrive(ctx, other, keys, 1)
		backup := here.Backup(ctx)
		here.ApplyTo(ctx, keys[0], setPSI, channel.NewLabelUnitAction(
			channel.LabelUnitPayload{Key: channel.UnlabeledUnit, Unit: "bar"},
		))
		here.store(ctx, keys, 5)
		here.arrive(ctx, other, keys, 1, 5)
		held := MustSucceed(here.copyOf(ctx, other, keys[0]))
		unitsThere := func(start, end telem.TimeStamp) []channel.UnitKey {
			GinkgoHelper()
			return MustSucceed(other.Channel.StoredUnits(
				ctx, held.Key(), (start * telem.SecondTS).Range(end*telem.SecondTS),
			))
		}

		rebuilt := here.rebuild(ctx, backup, to)
		rebuilt.store(ctx, keys, 9)
		rebuilt.arrive(ctx, other, keys, 1, 5, 9)
		By("Sending no sample from after the rebuild in a unit that it may not have")
		Expect(
			unitsThere(8, 10),
		).To(Equal([]channel.UnitKey{channel.UnitKey(telem.UnknownUnit)}))
		Expect(rebuilt.copyOf(ctx, other, keys[0])).To(SatisfyAll(
			HaveField("Unit", firstPSI),
			HaveField("Units", units{0: "bar", firstPSI: "psi"}),
		))

		By("Reading back before a person sets the unit")
		rebuilt.readBack(ctx, to, all)
		rebuilt.regain(ctx, keys, 1, 5, 9)
		Expect(rebuilt.Channel.StoredUnits(
			ctx, keys[0], (4 * telem.SecondTS).Range(6*telem.SecondTS),
		)).To(Equal([]channel.UnitKey{firstPSI}))
		var ch channel.Channel
		Expect(rebuilt.Channel.NewRetrieve().
			Where(channel.MatchKeys(keys...)).
			Entry(&ch).
			Exec(ctx, rebuilt.DB)).To(Succeed())
		Expect(ch.Unit).To(Equal(channel.UnlabeledUnit))
		Expect(ch.Units).To(Equal(units{firstPSI: "psi"}))

		By("Finding the old key when a person sets the unit again")
		rebuilt.ApplyTo(ctx, keys[0], setPSI)
		rebuilt.store(ctx, keys, 12)
		rebuilt.arrive(ctx, other, keys, 1, 5, 9, 12)
		Expect(unitsThere(11, 13)).To(Equal([]channel.UnitKey{firstPSI}))
	})

	It("Should go on after a cut and a restart", func(ctx SpecContext) {
		to := here.linkTo(ctx, other, "Lab")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2)
		here.apply(ctx, wholeCore(to))
		here.arrive(ctx, other, keys, 1, 2)
		here.lose(ctx, keys)
		here.cut(to)
		here.readBack(ctx, to, all)
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Details.ReadsBack", BeTrue()),
				describes("The samples to read back wait for the link."),
			))
		here.reopen(ctx)
		here.restore(to)
		here.regain(ctx, keys, 1, 2)
	})

	It("Should bring back the old samples of a channel that is live", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2)
		to := here.linkTo(ctx, other, "Lab")
		here.apply(ctx, wholeCore(to))
		here.arrive(ctx, other, keys, 1, 2)
		here.lose(ctx, keys)
		w := MustOpen(here.openWriter(ctx, keys))
		stopWriting := StartRun(func(ctx context.Context) error {
			ticker := time.NewTicker(5 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return nil
				case <-ticker.C:
				}
				if _, err := w.Write(framer.Frame{}.
					Append(w.Clocks()[keys[0]], telem.NewSeriesV(telem.Now())).
					Append(keys[0], telem.NewSeriesV[int64](0)),
				); err != nil {
					return err
				}
			}
		})
		// The writer ends with ctx, before the cleanup.
		defer stopWriting()
		held := MustSucceed(here.copyOf(ctx, other, keys[0]))
		Eventually(func() []int64 { return other.Stored(ctx, held.Key()) }).
			WithTimeout(20 * time.Second).
			Should(HaveLen(BeNumerically(">", 100)))

		here.readBack(ctx, to, new(telem.TimeStamp(0).Range(telem.TimeStampMax)))
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(20 * time.Second).
			Should(describes("The samples of this copy are back."))
		Expect(here.Stored(ctx, keys[0])[:3]).To(Equal([]int64{1, 2, 0}))
	})

	It("Should show samples that are not back before a warning", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01", "p_02")
		here.store(ctx, keys, 1, 2)
		to := here.linkTo(ctx, other, "Lab")
		here.apply(ctx, wholeCore(to))
		here.arrive(ctx, other, keys, 1, 2)
		here.apply(ctx, only(to, channel.ResourceID(keys[1])))
		deleteChannel(ctx, here.Core, keys[1])
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", "The policies name nothing to copy"),
			))
		here.lose(ctx, keys[:1])
		w := MustOpen(here.openWriter(ctx, keys[:1]))
		MustSucceed(w.Write(secondsFrame(w, keys[:1], 1)))
		here.readBack(ctx, to, all)
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Variant", status.VariantError),
				HaveField("Message", "Some samples are not back"),
				describes("Samples of 1 channel are not back"),
			))
	})

	It("Should warn while a failed read-back tries again by itself", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2)
		to := here.linkTo(ctx, other, "Lab")
		here.apply(ctx, wholeCore(to))
		here.arrive(ctx, other, keys, 1, 2)
		here.lose(ctx, keys)
		accept := other.RefuseCalls("/api/v1/frame/read")
		here.readBack(ctx, to, all)
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", "Some samples are not back"),
				describes("answered 503 Service Unavailable. It tries again."),
			))
		accept()
		here.regain(ctx, keys, 1, 2)
	})

	It("Should show an error while the user of the link may not read there", func(
		ctx SpecContext,
	) {
		as := other.CreateUser(ctx)
		grant := func(actions []access.Action, typ resource.Type) policy.Policy {
			GinkgoHelper()
			return MustSucceed(rbactestutil.Grant(
				ctx, other.DB, other.RBAC, other.User, as, actions,
				resource.ID{Type: typ},
			))
		}
		// The first grant takes the role that the user has until then.
		grant(access.AllActions, resource.TypeProject)
		grant(access.AllActions, resource.TypeGroup)
		grant(access.AllActions, resource.TypeChannel)
		grant([]access.Action{access.ActionCreate}, resource.TypeFramer)
		read := grant([]access.Action{access.ActionRetrieve}, resource.TypeFramer)
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2)
		to := here.LinkAs(ctx, other, "Lab", as)
		here.apply(ctx, wholeCore(to))
		here.arrive(ctx, other, keys, 1, 2)
		here.settle(ctx, keys, 1)
		here.lose(ctx, keys)
		Expect(other.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return other.RBAC.Policy.NewWriter(tx, false).Delete(ctx, read.Key)
		})).To(Succeed())
		here.readBack(ctx, to, all)
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Variant", status.VariantError),
				HaveField("Message", "Some samples are not back"),
				describes("The user of the link cannot read the samples back."),
			))
		grant([]access.Action{access.ActionRetrieve}, resource.TypeFramer)
		here.regain(ctx, keys, 1, 2)
	})

	It("Should name the channels whose time a writer holds", func(ctx SpecContext) {
		keys := here.channels(ctx, nil, "p_01", "p_02")
		here.store(ctx, keys[:1], 1, 2)
		here.store(ctx, keys[1:], 1, 2)
		to := here.linkTo(ctx, other, "Lab")
		here.apply(ctx, wholeCore(to))
		here.arrive(ctx, other, keys, 1, 2)
		here.lose(ctx, keys)
		w := MustOpen(here.openWriter(ctx, keys[:1]))
		MustSucceed(w.Write(secondsFrame(w, keys[:1], 1)))
		here.readBack(ctx, to, all)
		here.regain(ctx, keys[1:], 1, 2)
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Variant", status.VariantError),
				HaveField("Message", "Some samples are not back"),
				describes("Samples of 1 channel are not back"),
			))
	})

	It("Should name both reasons when a writer holds one channel, and the copy of "+
		"another holds averages", func(ctx SpecContext) {
		keys := here.channels(ctx, nil, "held", "mean")
		here.store(ctx, keys[:1], 1, 2)
		here.store(ctx, keys[1:], 2, 3, 4)
		to := here.linkTo(ctx, other, "Lab")
		here.apply(ctx, wholeCore(to).with(
			channel.ResourceID(keys[1]),
			reduced(0.5, telem.AggregationAverage),
		))
		here.arrive(ctx, other, keys[:1], 1, 2)
		here.arrive(ctx, other, keys[1:], 2)
		here.lose(ctx, keys)
		w := MustOpen(here.openWriter(ctx, keys[:1]))
		MustSucceed(w.Write(secondsFrame(w, keys[:1], 1)))
		here.readBack(ctx, to, all)
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Variant", status.VariantError),
				describes("Samples of 1 channel are not back"),
				describes("leaves out 1 channel whose copy once got at most 0.5 Hz"),
			))

		By("Saying it also once no policy is left")
		here.apply(ctx, policies{Link: to})
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Variant", status.VariantError),
				HaveField("Message", "Some samples are not back"),
				HaveField("Description", HavePrefix("Samples of 1 channel")),
			))
	})

	It("Should send what comes back to another Core with a copy", func(
		ctx SpecContext,
	) {
		third := testutil.Serve(ctx, "Archive")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2)
		to := here.linkTo(ctx, other, "Lab")
		here.apply(ctx, wholeCore(to))
		here.arrive(ctx, other, keys, 1, 2)
		here.lose(ctx, keys)
		here.apply(ctx, wholeCore(here.linkTo(ctx, third, "Archive")))
		here.store(ctx, keys, 5)
		here.arrive(ctx, third, keys, 5)
		here.readBack(ctx, to, all)
		here.regain(ctx, keys, 1, 2, 5)
		here.arrive(ctx, third, keys, 1, 2, 5)
	})

	It("Should take the time that a person asked for last", func(ctx SpecContext) {
		to := here.linkTo(ctx, other, "Lab")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2, 3)
		here.apply(ctx, wholeCore(to))
		here.arrive(ctx, other, keys, 1, 2, 3)
		here.lose(ctx, keys)
		here.cut(to)
		here.readBack(ctx, to, all)
		here.readBack(ctx, to, new(
			(2 * telem.SecondTS).Range(3*telem.SecondTS),
		))
		here.restore(to)
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(20 * time.Second).
			Should(describes("The samples of this copy are back."))
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(int64(2)))
	})

	It("Should wait for room on the disk of this Core", func(ctx SpecContext) {
		small, setFree := testutil.ServeOnDisk(ctx, "Small")
		source := openSender(ctx, small)
		keys := source.channels(ctx, nil, "p_01")
		source.store(ctx, keys, 1, 2)
		to := source.linkTo(ctx, other, "Lab")
		source.apply(ctx, wholeCore(to))
		source.arrive(ctx, other, keys, 1, 2)
		source.lose(ctx, keys)
		setFree(MustBeOK(small.Framer.DiskSpace()).Reserve * 3 / 2)
		source.readBack(ctx, to, all)
		Eventually(source.statusOf).WithArguments(ctx, to).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Variant", status.VariantError),
				describes(
					"The samples to read back wait for free disk space on this Core.",
				),
			))
		Expect(source.Stored(ctx, keys[0])).To(BeEmpty())
		setFree(testutil.DiskSize)
		source.regain(ctx, keys, 1, 2)
	})

	It("Should let live values through on a slow line", func(ctx SpecContext) {
		far, setRate := testutil.ServeOnLine(ctx, "Far")
		keys := here.channels(ctx, nil, "p_01")
		w := MustOpen(here.openWriter(ctx, keys))
		const old = 400_000
		seconds := lo.RangeFrom(int64(1), old)
		MustSucceed(w.Write(secondsFrame(w, keys, seconds...)))
		MustSucceed2(w.Commit())
		to := here.linkTo(ctx, far, "Far")
		here.apply(ctx, wholeCore(to))
		Eventually(here.copyOf).WithArguments(ctx, far, keys[0]).
			WithTimeout(20 * time.Second).
			ShouldNot(BeZero())
		held := MustSucceed(here.copyOf(ctx, far, keys[0])).Key()
		Eventually(func() []int64 { return far.Stored(ctx, held) }).
			WithTimeout(20 * time.Second).
			Should(HaveLen(old))
		Expect(w.Close()).To(Succeed())
		here.lose(ctx, keys)
		hear := far.Listen(ctx, held, 2*time.Second)
		// The slowest line that a copy supports, 3 Mbit/s. More than 6 MB come back.
		setRate(375_000)
		here.readBack(ctx, to, new(
			telem.TimeStamp(0).Range(telem.TimeStampMax),
		))
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(10 * time.Second).
			Should(describes("Samples come back"))
		for i := range int64(10) {
			here.store(ctx, keys, 2*old+i)
			hear(2*old + i)
		}
		Expect(here.statusOf(ctx, to)).
			To(HaveField("Details.ReadsBack", BeTrue()))
		setRate(0)
	})

	It("Should bring back every sample when a person names no time", func(
		ctx SpecContext,
	) {
		to := here.linkTo(ctx, other, "Lab")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2)
		here.store(ctx, keys, 5_000_000_000)
		here.apply(ctx, wholeCore(to))
		here.arrive(ctx, other, keys, 1, 2, 5_000_000_000)
		here.lose(ctx, keys)
		here.readBack(ctx, to, nil)
		here.regain(ctx, keys, 1, 2, 5_000_000_000)
	})

	It("Should stop when a person ends it", func(ctx SpecContext) {
		to := here.linkTo(ctx, other, "Lab")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2)
		here.apply(ctx, wholeCore(to))
		here.arrive(ctx, other, keys, 1, 2)
		here.lose(ctx, keys)
		here.cut(to)
		here.readBack(ctx, to, all)
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(20 * time.Second).
			Should(HaveField("Details.ReadsBack", BeTrue()))
		here.runtime.StopReadBack(ctx, to)
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(20 * time.Second).
			Should(HaveField("Details.ReadsBack", BeFalse()))
		here.restore(to)
		here.store(ctx, keys, 5)
		here.arrive(ctx, other, keys, 1, 2, 5)
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(int64(5)))
	})

	It("Should leave out a copy that held averages, also once it holds samples", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "plain", "mean")
		here.store(ctx, keys, 1, 2, 3, 4, 5)
		to := here.linkTo(ctx, other, "Lab")
		here.apply(ctx, wholeCore(to).with(
			channel.ResourceID(keys[1]),
			reduced(0.5, telem.AggregationAverage),
		))
		here.arrive(ctx, other, keys[:1], 1, 2, 3, 4, 5)
		here.arrive(ctx, other, keys[1:], 1, 2)
		here.cut(to)
		here.lose(ctx, keys)
		here.apply(ctx, wholeCore(to))
		here.restore(to)
		here.store(ctx, keys, 9)
		here.arrive(ctx, other, keys[1:], 1, 2, 9)
		here.readBack(ctx, to, all)
		here.regain(ctx, keys[:1], 1, 2, 3, 4, 5, 9)
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Variant", status.VariantError),
				describes("leaves out 1 channel whose copy once got at most 0.5 Hz."),
			))
		Expect(here.Stored(ctx, keys[1])).To(HaveExactElements(int64(9)))
	})

	It("Should leave out a copy that took averages after the backup", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "plain", "mean")
		here.store(ctx, keys, 1, 2)
		to := here.linkTo(ctx, other, "Lab")
		here.apply(ctx, wholeCore(to))
		here.arrive(ctx, other, keys, 1, 2)
		backup := here.Backup(ctx)
		here.apply(ctx, wholeCore(to).with(
			channel.ResourceID(keys[1]),
			reduced(0.5, telem.AggregationAverage),
		))
		Eventually(here.copyOf).WithArguments(ctx, other, keys[1]).
			WithTimeout(20 * time.Second).
			Should(HaveField("Origin.Reduced", true))

		// The rebuilt Core copies each sample, as the backup says.
		rebuilt := here.rebuild(ctx, backup, to)
		rebuilt.store(ctx, keys, 5)
		rebuilt.arrive(ctx, other, keys, 1, 2, 5)
		rebuilt.readBack(ctx, to, all)
		rebuilt.regain(ctx, keys[:1], 1, 2, 5)
		Eventually(rebuilt.statusOf).WithArguments(ctx, to).
			WithTimeout(10 * time.Second).
			Should(describes("leaves out 1 channel whose copy once got at most 0.5 Hz."))
		Expect(rebuilt.Stored(ctx, keys[1])).To(HaveExactElements(int64(5)))
	})

	It("Should stop while the link is down, also after a restart", func(
		ctx SpecContext,
	) {
		to := here.linkTo(ctx, other, "Lab")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2)
		here.apply(ctx, wholeCore(to))
		here.arrive(ctx, other, keys, 1, 2)
		here.lose(ctx, keys)
		here.cut(to)
		here.readBack(ctx, to, all)
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(20 * time.Second).
			Should(HaveField("Details.ReadsBack", BeTrue()))
		here.reopen(ctx)
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(10 * time.Second).
			Should(HaveField("Message", "The link is not connected"))
		here.runtime.StopReadBack(ctx, to)
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(20 * time.Second).
			Should(HaveField("Details.ReadsBack", BeFalse()))
		here.restore(to)
		here.store(ctx, keys, 5)
		here.arrive(ctx, other, keys, 1, 2, 5)
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(int64(5)))
	})

	It("Should not bring back what a person deletes meanwhile, also when the other "+
		"Core keeps it", func(ctx SpecContext) {
		to := here.linkTo(ctx, other, "Lab")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2, 3, 4)
		cfg := wholeCore(to)
		cfg.KeepDeleted = true
		here.apply(ctx, cfg)
		here.arrive(ctx, other, keys, 1, 2, 3, 4)
		remove := func(value telem.TimeStamp) {
			GinkgoHelper()
			at := value * telem.SecondTS
			Expect(
				here.Framer.DeleteTimeRange(ctx, keys, at.SpanRange(1)),
			).To(Succeed())
		}
		remove(1)
		here.cut(to)
		here.readBack(ctx, to, all)
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(20 * time.Second).
			Should(describes("The samples to read back wait for the link."))
		remove(2)
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(int64(3), int64(4)))
		here.restore(to)
		here.regain(ctx, keys, 1, 3, 4)
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(20 * time.Second).
			Should(describes("The samples of this copy are back."))
		here.arrive(ctx, other, keys, 1, 2, 3, 4)

		here.readBack(ctx, to, all)
		here.regain(ctx, keys, 1, 2, 3, 4)
	})

	DescribeTable("Should not bring back what a person deletes meanwhile, once",
		func(ctx SpecContext, kept bool) {
			to := here.linkTo(ctx, other, "Lab")
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1, 2, 3)
			cfg := wholeCore(to)
			cfg.KeepDeleted = kept
			here.apply(ctx, cfg)
			here.arrive(ctx, other, keys, 1, 2, 3)
			here.lose(ctx, keys)
			here.store(ctx, keys, 5, 6)
			here.arrive(ctx, other, keys, 1, 2, 3, 5, 6)
			here.cut(to)
			if !kept {
				here.apply(ctx, policies{Link: to})
			}
			here.readBack(ctx, to, all)
			Eventually(here.statusOf).WithArguments(ctx, to).
				WithTimeout(20 * time.Second).
				Should(HaveField("Details.ReadsBack", BeTrue()))
			here.awaitPolicies(ctx)
			Expect(here.Framer.DeleteTimeRange(
				ctx, keys, (5 * telem.SecondTS).SpanRange(1),
			)).To(Succeed())
			if kept {
				cfg.KeepDeleted = false
				here.apply(ctx, cfg)
			}
			here.restore(to)
			here.regain(ctx, keys, 1, 2, 3, 6)
			if kept {
				// This delete crosses, so the one before it would have too.
				Expect(here.Framer.DeleteTimeRange(
					ctx, keys, (3 * telem.SecondTS).SpanRange(1),
				)).To(Succeed())
				here.arrive(ctx, other, keys, 1, 2, 5, 6)
				return
			}
			Eventually(here.statusOf).WithArguments(ctx, to).
				WithTimeout(20 * time.Second).
				Should(HaveField("Details.ReadsBack", BeFalse()))
			here.awaitPolicies(ctx)
			here.arrive(ctx, other, keys, 1, 2, 3, 5, 6)
		},
		Entry("the other Core no longer keeps what is deleted", true),
		Entry("no policy covers the channel", false),
	)

	It("Should bring back samples of a link with no policy", func(ctx SpecContext) {
		keys := here.channels(ctx, nil, "p_01", "p_02")
		here.store(ctx, keys, 1, 2)
		to := here.linkTo(ctx, other, "Lab")
		here.apply(ctx, wholeCore(to))
		here.arrive(ctx, other, keys, 1, 2)
		here.stopCopies(ctx, replication.Destination{Link: to})
		here.lose(ctx, keys)
		here.store(ctx, keys, 5)
		here.readBack(ctx, to, all)
		here.regain(ctx, keys, 1, 2, 5)

		By("Saying how it went, and copying nothing meanwhile")
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Message", "Read samples back"),
				describes("The samples of this copy are back."),
				HaveField("Details.ReadsBack", BeFalse()),
			))
		// The worker has ended by then, and its end would commit what it copied.
		here.awaitPolicies(ctx)
		for _, key := range keys {
			held := MustSucceed(here.copyOf(ctx, other, key))
			Expect(other.Stored(ctx, held.Key())).To(Equal([]int64{1, 2}))
		}
	})

	It("Should bring back samples over a link that never copied", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2)
		first := here.linkTo(ctx, other, "Lab")
		here.apply(ctx, wholeCore(first))
		here.arrive(ctx, other, keys, 1, 2)
		here.deleteLink(ctx, first)
		Eventually(here.memories).WithArguments(ctx).
			WithTimeout(10 * time.Second).
			Should(BeZero())
		here.lose(ctx, keys)
		here.readBack(ctx, here.linkTo(ctx, other, "Lab again"), all)
		here.regain(ctx, keys, 1, 2)
	})

	It("Should not speak of policies while it reads back without one", func(
		ctx SpecContext,
	) {
		far, setRate := testutil.ServeOnLine(ctx, "Far")
		keys := here.channels(ctx, nil, "p_01")
		w := MustOpen(here.openWriter(ctx, keys))
		const old = 400_000
		MustSucceed(w.Write(secondsFrame(w, keys, lo.RangeFrom(int64(1), old)...)))
		MustSucceed2(w.Commit())
		to := here.linkTo(ctx, far, "Far")
		here.apply(ctx, wholeCore(to))
		here.settle(ctx, keys, old)
		here.stopCopies(ctx, replication.Destination{Link: to})
		Expect(w.Close()).To(Succeed())
		here.lose(ctx, keys)
		setRate(375_000)
		here.readBack(ctx, to, nil)
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(20 * time.Second).
			Should(SatisfyAll(
				HaveField("Message", "Reading samples back"),
				describes("Samples come back"),
				Not(describes("policies")),
			))
		setRate(0)
	})

	It("Should do nothing on a stop with no read-back", func(ctx SpecContext) {
		here.runtime.StopReadBack(ctx, here.LinkDown(ctx, "Core C"))
		Expect(here.memories(ctx)).To(BeZero())
	})

	Describe("What a read-back stores", func() {
		waits := SatisfyAll(
			HaveField("Message", "The link is not connected"),
			HaveField("Details.ReadsBack", BeTrue()),
		)
		isBack := describes("The samples of this copy are back.")
		misses := SatisfyAll(
			HaveField("Variant", status.VariantError),
			HaveField("Message", "Some samples are not back"),
			describes("Samples of 1 channel are not back"),
			HaveField("Details.ReadsBack", BeFalse()),
		)
		says := func(ctx context.Context, to link.Key, what OmegaMatcher) {
			GinkgoHelper()
			Eventually(here.statusOf).WithArguments(ctx, to).
				WithTimeout(20 * time.Second).
				Should(what)
		}
		remove := func(ctx context.Context, keys channel.Keys, at telem.TimeStamp) {
			GinkgoHelper()
			Expect(here.Framer.DeleteTimeRange(
				ctx, keys, (at * telem.SecondTS).SpanRange(1),
			)).To(Succeed())
		}
		copied := func(ctx context.Context) (channel.Keys, policies) {
			GinkgoHelper()
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1, 2, 3)
			to := here.linkTo(ctx, other, "Lab")
			here.apply(ctx, wholeCore(to))
			here.arrive(ctx, other, keys, 1, 2, 3)
			here.settle(ctx, keys, 3)
			return keys, wholeCore(to)
		}
		// relinked replaces the link of copied by one that copies nothing.
		relinked := func(ctx context.Context) (channel.Keys, link.Key) {
			GinkgoHelper()
			keys, cfg := copied(ctx)
			here.deleteLink(ctx, cfg.Link)
			Eventually(here.memories).WithArguments(ctx).
				WithTimeout(10 * time.Second).
				Should(BeZero())
			return keys, here.linkTo(ctx, other, "Lab again")
		}
		// missed returns a link whose read-back is over and misses the samples of a
		// channel that a writer holds.
		missed := func(ctx context.Context, hasPolicy bool) link.Key {
			GinkgoHelper()
			keys, cfg := copied(ctx)
			if !hasPolicy {
				here.stopCopies(ctx, replication.Destination{Link: cfg.Link})
			}
			here.lose(ctx, keys)
			w := MustOpen(here.openWriter(ctx, keys))
			MustSucceed(w.Write(secondsFrame(w, keys, 1)))
			here.readBack(ctx, cfg.Link, all)
			says(ctx, cfg.Link, misses)
			return cfg.Link
		}

		It("Should not bring back what a person deletes meanwhile, over a link that "+
			"never copied", func(ctx SpecContext) {
			keys, to := relinked(ctx)
			here.readBack(ctx, to, all)
			says(ctx, to, isBack)
			here.cut(to)
			here.readBack(ctx, to, all)
			says(ctx, to, waits)
			remove(ctx, keys, 2)
			here.restore(to)
			says(ctx, to, isBack)
			Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(int64(1), int64(3)))
		})

		It("Should not bring back what a person deletes before the first connection, "+
			"also after a restart", func(ctx SpecContext) {
			keys, to := relinked(ctx)
			// The runtime learns which Core this is, and no worker ever connects.
			here.close()
			Expect(here.runtime.ReadBack(ctx, to, all, false)).To(Succeed())
			here.cut(to)
			here.reopen(ctx)
			says(ctx, to, waits)
			remove(ctx, keys, 2)
			here.reopen(ctx)
			here.restore(to)
			says(ctx, to, isBack)
			Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(int64(1), int64(3)))
		})

		It("Should not bring back what a person deletes meanwhile, after a restart",
			func(ctx SpecContext) {
				keys, cfg := copied(ctx)
				cfg.KeepDeleted = true
				here.apply(ctx, cfg)
				here.awaitPolicies(ctx)
				here.cut(cfg.Link)
				here.readBack(ctx, cfg.Link, all)
				says(ctx, cfg.Link, waits)
				remove(ctx, keys, 2)
				here.reopen(ctx)
				here.restore(cfg.Link)
				says(ctx, cfg.Link, isBack)
				Expect(here.Stored(ctx, keys[0])).
					To(HaveExactElements(int64(1), int64(3)))
			},
		)

		It("Should bring back what a person deleted before the last ask, also after a "+
			"restart", func(ctx SpecContext) {
			keys, cfg := copied(ctx)
			cfg.KeepDeleted = true
			here.apply(ctx, cfg)
			here.awaitPolicies(ctx)
			here.cut(cfg.Link)
			here.readBack(ctx, cfg.Link, all)
			remove(ctx, keys, 2)
			here.readBack(ctx, cfg.Link, all)
			remove(ctx, keys, 3)
			here.reopen(ctx)
			here.restore(cfg.Link)
			says(ctx, cfg.Link, isBack)
			Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(int64(1), int64(2)))
		})

		DescribeTable("Should still say after a restart which samples are not back",
			func(ctx SpecContext, hasPolicy bool) {
				to := missed(ctx, hasPolicy)
				here.reopen(ctx)
				here.awaitPolicies(ctx)
				says(ctx, to, misses)
				Consistently(here.statusOf).WithArguments(ctx, to).
					WithTimeout(500 * time.Millisecond).
					Should(misses)
			},
			Entry("with a policy", true),
			Entry("without a policy", false),
		)

		It("Should say while the link is down which samples are not back", func(
			ctx SpecContext,
		) {
			to := missed(ctx, true)
			here.reopen(ctx)
			here.cut(to)
			says(ctx, to, SatisfyAll(
				HaveField("Message", "The link is not connected"),
				describes("Samples of 1 channel are not back"),
				HaveField("Details.ReadsBack", BeFalse()),
			))
		})

		It("Should forget which samples are not back when a person stops it", func(
			ctx SpecContext,
		) {
			to := missed(ctx, true)
			here.runtime.StopReadBack(ctx, to)
			isCopied := HaveField("Message", "Nothing waits to be copied")
			says(ctx, to, isCopied)
			here.reopen(ctx)
			here.awaitPolicies(ctx)
			says(ctx, to, isCopied)
		})

		It("Should delete the status when a person stops it over a link with no policy",
			func(ctx SpecContext) {
				to := missed(ctx, false)
				here.runtime.StopReadBack(ctx, to)
				here.loseStatus(ctx, to)
				here.reopen(ctx)
				here.awaitPolicies(ctx)
				here.loseStatus(ctx, to)
			},
		)

		It("Should end with its link, and say nothing over the next one", func(
			ctx SpecContext,
		) {
			keys, cfg := copied(ctx)
			next := here.linkTo(ctx, other, "Lab again")
			here.apply(ctx, wholeCore(next))
			says(ctx, next, HaveField(
				"Message", "Another link already copies to the same Core",
			))
			here.cut(cfg.Link)
			here.readBack(ctx, cfg.Link, all)
			says(ctx, cfg.Link, waits)
			// The look that this starts leaves the worker open for a second more, in
			// which the next link takes its place.
			here.readBack(ctx, cfg.Link, all)
			here.deleteLink(ctx, cfg.Link)
			here.store(ctx, keys, 4)
			here.arrive(ctx, other, keys, 1, 2, 3, 4)
			says(ctx, next, SatisfyAll(
				HaveField("Message", "Nothing waits to be copied"),
				HaveField("Description", Not(ContainSubstring("back"))),
			))
		})

		It("Should end on a stop while the Core waits for the link", func(
			ctx SpecContext,
		) {
			_, cfg := copied(ctx)
			here.cut(cfg.Link)
			here.readBack(ctx, cfg.Link, all)
			says(ctx, cfg.Link, waits)
			before := MustSucceed(here.statusOf(ctx, cfg.Link)).Time
			here.isSlow = true
			here.reopen(ctx)
			says(ctx, cfg.Link, SatisfyAll(
				waits, HaveField("Time", BeNumerically(">", before)),
			))
			here.runtime.StopReadBack(ctx, cfg.Link)
			says(ctx, cfg.Link, SatisfyAll(
				HaveField("Message", "The link is not connected"),
				HaveField("Details.ReadsBack", BeFalse()),
			))
		})

		It("Should start at once after a failure that a person ended", func(
			ctx SpecContext,
		) {
			here.isSlow = true
			here.reopen(ctx)
			keys, cfg := copied(ctx)
			next := here.linkTo(ctx, other, "Lab again")
			here.apply(ctx, wholeCore(next))
			says(ctx, next, HaveField(
				"Message", "Another link already copies to the same Core",
			))
			here.lose(ctx, keys)
			here.deleteLink(ctx, cfg.Link)
			here.readBack(ctx, next, all)
			here.regain(ctx, keys, 1, 2, 3)
			says(ctx, next, isBack)
		})

		It("Should go on after a person copies everything again", func(
			ctx SpecContext,
		) {
			keys, cfg := copied(ctx)
			cfg.KeepDeleted = true
			here.apply(ctx, cfg)
			here.awaitPolicies(ctx)
			here.lose(ctx, keys)
			here.store(ctx, keys, 5, 6)
			here.arrive(ctx, other, keys, 1, 2, 3, 5, 6)
			here.cut(cfg.Link)
			here.readBack(ctx, cfg.Link, all)
			says(ctx, cfg.Link, waits)
			remove(ctx, keys, 5)
			Expect(here.runtime.CopyAgain(ctx, cfg.Link)).To(Succeed())
			here.restore(cfg.Link)
			here.regain(ctx, keys, 1, 2, 3, 6)
			says(ctx, cfg.Link, isBack)
		})

		It("Should not bring back what a person deletes while the Core forgets the "+
			"copies", func(ctx SpecContext) {
			keys, cfg := copied(ctx)
			cfg.KeepDeleted = true
			here.apply(ctx, cfg)
			here.awaitPolicies(ctx)
			here.cut(cfg.Link)
			here.readBack(ctx, cfg.Link, all)
			says(ctx, cfg.Link, waits)
			var once sync.Once
			// CopyAgain waits for this listener after it stored the memory.
			DeferCleanup(here.DB.Observe().OnChange(
				func(context.Context, gorp.Commit) {
					defer GinkgoRecover()
					if len(MustSucceed(here.memoryOf(ctx, other)).Lost) > 0 {
						once.Do(func() { remove(ctx, keys, 2) })
					}
				},
			))
			Expect(here.runtime.CopyAgain(ctx, cfg.Link)).To(Succeed())
			Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(int64(1), int64(3)))
			Eventually(here.memoryOf).WithArguments(ctx, other).
				WithTimeout(10 * time.Second).
				Should(HaveField("ReadBack.Deletes", Equal([]runtime.Span{{
					Channels: keys, TimeRange: (2 * telem.SecondTS).SpanRange(1),
				}})))
			here.restore(cfg.Link)
			says(ctx, cfg.Link, isBack)
			Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(int64(1), int64(3)))
		})

		It("Should still miss samples after a person copies everything again", func(
			ctx SpecContext,
		) {
			to := missed(ctx, true)
			Expect(here.runtime.CopyAgain(ctx, to)).To(Succeed())
			free := here.channels(ctx, nil, "p_02")
			here.store(ctx, free, 5)
			here.arrive(ctx, other, free, 5)
			says(ctx, to, misses)
			Consistently(here.statusOf).WithArguments(ctx, to).
				WithTimeout(time.Second).
				Should(misses)
		})
	})

	DescribeTable("Should refuse", func(
		ctx SpecContext,
		to func(context.Context) link.Key,
		tr telem.TimeRange,
		refusal OmegaMatcher,
	) {
		Expect(here.runtime.ReadBack(ctx, to(ctx), &tr, false)).To(refusal)
	},
		Entry("a link that never connected",
			func(ctx context.Context) link.Key { return here.LinkDown(ctx, "Core C") },
			*all, MatchError(link.ErrDown),
		),
		Entry("a link back to this Core",
			func(ctx context.Context) link.Key {
				return here.linkTo(ctx, here.Core, "Myself")
			},
			*all, SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("The link leads back to this Core")),
			),
		),
		Entry("a time range that does not end after its start",
			func(ctx context.Context) link.Key { return here.LinkDown(ctx, "Core C") },
			telem.TimeStamp(5).Range(5),
			SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("must end after its start")),
			),
		),
	)
})
