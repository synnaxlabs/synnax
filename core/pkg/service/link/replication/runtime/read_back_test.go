// Copyright 2026 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	linkcopy "github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// readBack asks running, a started t, for the samples in tr that the other Core holds,
// or stops the read-back when tr is nil.
func (s *sender) readBack(
	ctx context.Context,
	running driver.Task,
	t task.Task,
	tr *telem.TimeRange,
) {
	GinkgoHelper()
	Expect(running.Exec(ctx, task.Command{
		Task: t.Key, Type: "read_back", Key: uuid.New().String(),
		Args: encode(linkcopy.ReadBackArgs{TimeRange: tr}),
	})).To(Succeed())
}

// watch returns the statuses that t gets from now on. The warning of a task soon takes
// the place of an answer in the stored status.
func (s *sender) watch(t task.Task) <-chan status.Status[any] {
	statuses := make(chan status.Status[any], 1000)
	DeferCleanup(s.Status.Observe().OnChange(func(
		_ context.Context,
		changes gorp.TxReader[status.Key, *status.Status[any]],
	) {
		for change := range changes {
			stat := change.Value
			if stat != nil && stat.Owner != nil && *stat.Owner == t.ResourceID() {
				statuses <- *stat
			}
		}
	}))
	return statuses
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
			WithTimeout(20 * time.Second).
			Should(Equal(values))
	}
}

// createTask stores a copy task with cfg and its config, without which a rebuilt Core
// does not start.
func (s *sender) createTask(ctx context.Context, cfg linkcopy.Config) task.Task {
	GinkgoHelper()
	t := task.Task{
		Rack:   new(s.Rack.EmbeddedKey),
		Name:   "Copy",
		Type:   "link_copy",
		Config: encode(cfg),
	}
	Expect(s.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return s.Task.NewWriter(tx).Create(ctx, &t)
	})).To(Succeed())
	return t
}

// rebuild returns the Core that takes the place of s, which was rebuilt from backup and
// has no samples. s loses t and the link to, as a Core that is gone does.
func (s *sender) rebuild(
	ctx context.Context,
	backup []byte,
	t task.Task,
	to link.Key,
) *sender {
	GinkgoHelper()
	Expect(s.DB.WithTx(ctx, func(tx gorp.Tx) error {
		if err := s.Task.NewWriter(tx).Delete(ctx, t.Key, false); err != nil {
			return err
		}
		return s.Link.NewWriter(tx).Delete(ctx, to)
	})).To(Succeed())
	rebuilt := &sender{
		Core:         testutil.ServeRebuilt(ctx, "Engine", backup),
		saveInterval: s.saveInterval,
	}
	StartRun(rebuilt.beat)
	rebuilt.reopen(ctx)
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
		to := here.LinkTo(ctx, other, "Lab")
		t := here.createTask(ctx, wholeCore(to))
		stop := here.start(ctx, t)
		here.arrive(ctx, other, keys, 1, 2)
		stop()

		rebuilt := here.rebuild(ctx, here.Backup(ctx), t, to)
		Expect(rebuilt.Stored(ctx, keys[0])).To(BeEmpty())
		running, stop := rebuilt.open(ctx, t)
		defer stop()
		rebuilt.store(ctx, keys, 5)
		rebuilt.arrive(ctx, other, keys, 1, 2, 5)
		Expect(rebuilt.Stored(ctx, keys[0])).To(HaveExactElements(int64(5)))

		rebuilt.readBack(ctx, running, t, all)
		rebuilt.regain(ctx, keys, 1, 2, 5)
		Eventually(rebuilt.progressTo).WithArguments(ctx, other).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Details.ReadBack", BeNil()),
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
		to := here.LinkTo(ctx, other, "Lab")
		t := here.createTask(ctx, wholeCore(to))
		stop := here.start(ctx, t)
		here.arrive(ctx, other, keys, 1, 2, 5, 6)
		stop()

		rebuilt := here.rebuild(ctx, here.Backup(ctx), t, to)
		running, stop := rebuilt.open(ctx, t)
		defer stop()
		rebuilt.store(ctx, keys, 9)
		rebuilt.arrive(ctx, other, keys, 1, 2, 5, 6, 9)
		rebuilt.readBack(ctx, running, t, all)
		rebuilt.regain(ctx, keys, 1, 2, 5, 6, 9)
		Expect(rebuilt.Channel.StoredUnits(
			ctx, keys[0], telem.TimeStamp(0).Range(4*telem.SecondTS),
		)).To(Equal([]channel.UnitKey{0}))
		Expect(rebuilt.Channel.StoredUnits(
			ctx, keys[0], (4 * telem.SecondTS).Range(9*telem.SecondTS),
		)).To(Equal([]channel.UnitKey{1}))
	})

	It("Should bring back the units that a backup lacks", func(ctx SpecContext) {
		type units = map[channel.UnitKey]string
		setPSI := channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "psi"})
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		to := here.LinkTo(ctx, other, "Lab")
		t := here.createTask(ctx, wholeCore(to))
		stop := here.start(ctx, t)
		here.arrive(ctx, other, keys, 1)
		backup := here.Backup(ctx)
		here.ApplyTo(ctx, keys[0], setPSI, channel.NewLabelUnitAction(
			channel.LabelUnitPayload{Key: channel.UnlabeledUnit, Unit: "bar"},
		))
		here.store(ctx, keys, 5)
		here.arrive(ctx, other, keys, 1, 5)
		stop()
		held := MustSucceed(here.copyOf(ctx, other, keys[0]))
		unitsThere := func(start, end telem.TimeStamp) []channel.UnitKey {
			GinkgoHelper()
			return MustSucceed(other.Channel.StoredUnits(
				ctx, held.Key(), (start * telem.SecondTS).Range(end*telem.SecondTS),
			))
		}

		rebuilt := here.rebuild(ctx, backup, t, to)
		running, stop := rebuilt.open(ctx, t)
		defer stop()
		rebuilt.store(ctx, keys, 9)
		rebuilt.arrive(ctx, other, keys, 1, 5, 9)
		By("Sending no sample from after the rebuild in a unit that it may not have")
		Expect(
			unitsThere(8, 10),
		).To(Equal([]channel.UnitKey{channel.UnitKey(telem.UnknownUnit)}))
		Expect(rebuilt.copyOf(ctx, other, keys[0])).To(SatisfyAll(
			HaveField("Unit", channel.UnitKey(1)),
			HaveField("Units", units{0: "bar", 1: "psi"}),
		))

		By("Reading back before a person sets the unit")
		rebuilt.readBack(ctx, running, t, all)
		rebuilt.regain(ctx, keys, 1, 5, 9)
		Expect(rebuilt.Channel.StoredUnits(
			ctx, keys[0], (4 * telem.SecondTS).Range(6*telem.SecondTS),
		)).To(Equal([]channel.UnitKey{1}))
		var ch channel.Channel
		Expect(rebuilt.Channel.NewRetrieve().
			Where(channel.MatchKeys(keys...)).
			Entry(&ch).
			Exec(ctx, rebuilt.DB)).To(Succeed())
		Expect(ch.Unit).To(Equal(channel.UnlabeledUnit))
		Expect(ch.Units).To(Equal(units{1: "psi"}))

		By("Finding the old key when a person sets the unit again")
		rebuilt.ApplyTo(ctx, keys[0], setPSI)
		rebuilt.store(ctx, keys, 12)
		rebuilt.arrive(ctx, other, keys, 1, 5, 9, 12)
		Expect(unitsThere(11, 13)).To(Equal([]channel.UnitKey{1}))
	})

	It("Should go on after a cut and a restart", func(ctx SpecContext) {
		through, proxy := here.LinkThrough(ctx, other, "Lab")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2)
		t := here.newTask(ctx, "Copy", wholeCore(through))
		running, stop := here.open(ctx, t)
		here.arrive(ctx, other, keys, 1, 2)
		here.lose(ctx, keys)
		proxy.Cut()
		here.readBack(ctx, running, t, all)
		Eventually(here.progressTo).WithArguments(ctx, other).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Details.ReadBack", Equal(all)),
				describes("The samples to read back wait for the link."),
			))
		stop()
		here.reopen(ctx)
		proxy.Restore()
		stop = here.start(ctx, t)
		defer stop()
		here.regain(ctx, keys, 1, 2)
	})

	It("Should bring back the old samples of a channel that is live", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2)
		t := here.newTask(ctx, "Copy", wholeCore(here.LinkTo(ctx, other, "Lab")))
		running, stop := here.open(ctx, t)
		defer stop()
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

		here.readBack(
			ctx,
			running,
			t,
			new(telem.TimeStamp(0).Range(telem.TimeStampMax)),
		)
		Eventually(here.progressTo).WithArguments(ctx, other).
			WithTimeout(20 * time.Second).
			Should(describes("The samples of this copy are back."))
		Expect(here.Stored(ctx, keys[0])[:3]).To(Equal([]int64{1, 2, 0}))
	})

	It("Should name the channels whose time a writer holds", func(ctx SpecContext) {
		keys := here.channels(ctx, nil, "p_01", "p_02")
		here.store(ctx, keys[:1], 1, 2)
		here.store(ctx, keys[1:], 1, 2)
		t := here.newTask(ctx, "Copy", wholeCore(here.LinkTo(ctx, other, "Lab")))
		running, stop := here.open(ctx, t)
		defer stop()
		here.arrive(ctx, other, keys, 1, 2)
		here.lose(ctx, keys)
		w := MustOpen(here.openWriter(ctx, keys[:1]))
		MustSucceed(w.Write(secondsFrame(w, keys[:1], 1)))
		here.readBack(ctx, running, t, all)
		here.regain(ctx, keys[1:], 1, 2)
		Eventually(here.progressTo).WithArguments(ctx, other).
			WithTimeout(10 * time.Second).
			Should(describes("Samples of 1 channel are not back"))
	})

	It("Should send what comes back to another Core with a copy", func(
		ctx SpecContext,
	) {
		third := testutil.Serve(ctx, "Archive")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2)
		t := here.newTask(ctx, "Copy", wholeCore(here.LinkTo(ctx, other, "Lab")))
		running, stop := here.open(ctx, t)
		defer stop()
		here.arrive(ctx, other, keys, 1, 2)
		here.lose(ctx, keys)
		toThird := here.newTask(
			ctx, "Copy to Archive", wholeCore(here.LinkTo(ctx, third, "Archive")),
		)
		defer here.start(ctx, toThird)()
		here.store(ctx, keys, 5)
		here.arrive(ctx, third, keys, 5)
		here.readBack(ctx, running, t, all)
		here.regain(ctx, keys, 1, 2, 5)
		here.arrive(ctx, third, keys, 1, 2, 5)
	})

	It("Should take the time that a person asked for last", func(ctx SpecContext) {
		through, proxy := here.LinkThrough(ctx, other, "Lab")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2, 3)
		t := here.newTask(ctx, "Copy", wholeCore(through))
		running, stop := here.open(ctx, t)
		defer stop()
		here.arrive(ctx, other, keys, 1, 2, 3)
		here.lose(ctx, keys)
		proxy.Cut()
		here.readBack(ctx, running, t, all)
		here.readBack(ctx, running, t, new(
			(2 * telem.SecondTS).Range(3*telem.SecondTS),
		))
		proxy.Restore()
		Eventually(here.progressTo).WithArguments(ctx, other).
			WithTimeout(20 * time.Second).
			Should(describes("The samples of this copy are back."))
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(int64(2)))
	})

	It("Should wait for room on the disk of this Core", func(ctx SpecContext) {
		small, setFree := testutil.ServeOnDisk(ctx, "Small")
		source := &sender{Core: small, saveInterval: here.saveInterval}
		StartRun(source.beat)
		source.reopen(ctx)
		keys := source.channels(ctx, nil, "p_01")
		source.store(ctx, keys, 1, 2)
		t := source.newTask(ctx, "Copy", wholeCore(source.LinkTo(ctx, other, "Lab")))
		running, stop := source.open(ctx, t)
		defer stop()
		source.arrive(ctx, other, keys, 1, 2)
		source.lose(ctx, keys)
		setFree(MustBeOK(small.Framer.DiskSpace()).Reserve * 3 / 2)
		source.readBack(ctx, running, t, all)
		Eventually(source.progressTo).WithArguments(ctx, other).
			WithTimeout(10 * time.Second).
			Should(describes(
				"The samples to read back wait for free disk space on this Core.",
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
		t := here.newTask(ctx, "Copy", wholeCore(here.LinkTo(ctx, far, "Far")))
		running, stop := here.open(ctx, t)
		defer stop()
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
		here.readBack(ctx, running, t, new(
			telem.TimeStamp(0).Range(telem.TimeStampMax),
		))
		Eventually(here.progressTo).WithArguments(ctx, far).
			WithTimeout(10 * time.Second).
			Should(describes("Samples come back"))
		for i := range int64(10) {
			here.store(ctx, keys, 2*old+i)
			hear(2*old + i)
		}
		Expect(here.progressTo(ctx, far)).
			To(HaveField("Details.ReadBack", Not(BeNil())))
		setRate(0)
	})

	It("Should stop when a person asks for nothing", func(ctx SpecContext) {
		through, proxy := here.LinkThrough(ctx, other, "Lab")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2)
		t := here.newTask(ctx, "Copy", wholeCore(through))
		running, stop := here.open(ctx, t)
		defer stop()
		here.arrive(ctx, other, keys, 1, 2)
		here.lose(ctx, keys)
		proxy.Cut()
		here.readBack(ctx, running, t, all)
		Eventually(here.progressTo).WithArguments(ctx, other).
			WithTimeout(20 * time.Second).
			Should(HaveField("Details.ReadBack", Equal(all)))
		here.readBack(ctx, running, t, nil)
		Eventually(here.progressTo).WithArguments(ctx, other).
			WithTimeout(20 * time.Second).
			Should(HaveField("Details.ReadBack", BeNil()))
		proxy.Restore()
		here.store(ctx, keys, 5)
		here.arrive(ctx, other, keys, 1, 2, 5)
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(int64(5)))
	})

	It("Should leave out a copy that held averages, also once it holds samples", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "plain", "mean")
		here.store(ctx, keys, 1, 2, 3, 4, 5)
		cfg := wholeCore(here.LinkTo(ctx, other, "Lab"))
		averages := cfg
		averages.Sources = append(averages.Sources, linkcopy.Source{
			Item: item(keys[1]), Every: 2, Aggregation: telem.AggregationAverage,
		})
		t := here.newTask(ctx, "Copy", averages)
		stop := here.start(ctx, t)
		here.arrive(ctx, other, keys[:1], 1, 2, 3, 4, 5)
		here.arrive(ctx, other, keys[1:], 1, 3)
		stop()
		here.lose(ctx, keys)
		t.Config = encode(cfg)
		here.setTask(ctx, t)
		running, stop := here.open(ctx, t)
		defer stop()
		here.store(ctx, keys, 9)
		here.arrive(ctx, other, keys[1:], 1, 3, 9)
		here.readBack(ctx, running, t, all)
		here.regain(ctx, keys[:1], 1, 2, 3, 4, 5, 9)
		Eventually(here.progressTo).WithArguments(ctx, other).
			WithTimeout(10 * time.Second).
			Should(describes("This leaves out 1 channel whose copy holds, or once " +
				"held, averages, minimums, or maximums."))
		Expect(here.Stored(ctx, keys[1])).To(HaveExactElements(int64(9)))
	})

	It("Should leave out a copy that took averages after the backup", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "plain", "mean")
		here.store(ctx, keys, 1, 2)
		to := here.LinkTo(ctx, other, "Lab")
		cfg := wholeCore(to)
		t := here.createTask(ctx, cfg)
		stop := here.start(ctx, t)
		here.arrive(ctx, other, keys, 1, 2)
		stop()
		backup := here.Backup(ctx)
		averages := t
		cfg.Sources = append(cfg.Sources, linkcopy.Source{
			Item: item(keys[1]), Every: 2, Aggregation: telem.AggregationAverage,
		})
		averages.Config = encode(cfg)
		stop = here.start(ctx, averages)
		Eventually(here.copyOf).WithArguments(ctx, other, keys[1]).
			WithTimeout(20 * time.Second).
			Should(HaveField("Reduced", true))
		stop()

		// The task of the rebuilt Core copies each sample, as the backup says.
		rebuilt := here.rebuild(ctx, backup, t, to)
		running, stop := rebuilt.open(ctx, t)
		defer stop()
		rebuilt.store(ctx, keys, 5)
		rebuilt.arrive(ctx, other, keys, 1, 2, 5)
		rebuilt.readBack(ctx, running, t, all)
		rebuilt.regain(ctx, keys[:1], 1, 2, 5)
		Eventually(rebuilt.progressTo).WithArguments(ctx, other).
			WithTimeout(10 * time.Second).
			Should(describes("This leaves out 1 channel whose copy holds, or once " +
				"held, averages, minimums, or maximums."))
		Expect(rebuilt.Stored(ctx, keys[1])).To(HaveExactElements(int64(5)))
	})

	It("Should stop while the task does not reach the other Core", func(
		ctx SpecContext,
	) {
		through, proxy := here.LinkThrough(ctx, other, "Lab")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2)
		t := here.newTask(ctx, "Copy", wholeCore(through))
		running, stop := here.open(ctx, t)
		here.arrive(ctx, other, keys, 1, 2)
		here.lose(ctx, keys)
		proxy.Cut()
		here.readBack(ctx, running, t, all)
		Eventually(here.progressTo).WithArguments(ctx, other).
			WithTimeout(20 * time.Second).
			Should(HaveField("Details.ReadBack", Equal(all)))
		stop()
		here.reopen(ctx)
		running, stop = here.open(ctx, t)
		defer stop()
		Eventually(here.statusOf).WithArguments(ctx, t).
			WithTimeout(10 * time.Second).
			Should(HaveField("Message", "Cannot copy to Lab"))
		here.readBack(ctx, running, t, nil)
		Eventually(here.progressTo).WithArguments(ctx, other).
			WithTimeout(20 * time.Second).
			Should(HaveField("Details.ReadBack", BeNil()))
		proxy.Restore()
		here.store(ctx, keys, 5)
		here.arrive(ctx, other, keys, 1, 2, 5)
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(int64(5)))
	})

	It("Should not bring back what a person deletes meanwhile, also when the other "+
		"Core keeps it", func(ctx SpecContext) {
		through, proxy := here.LinkThrough(ctx, other, "Lab")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2, 3, 4)
		cfg := wholeCore(through)
		cfg.KeepsDeleted = true
		t := here.newTask(ctx, "Copy", cfg)
		running, stop := here.open(ctx, t)
		defer stop()
		here.arrive(ctx, other, keys, 1, 2, 3, 4)
		remove := func(value telem.TimeStamp) {
			GinkgoHelper()
			at := value * telem.SecondTS
			Expect(
				here.Framer.DeleteTimeRange(ctx, keys, at.SpanRange(1)),
			).To(Succeed())
		}
		remove(1)
		proxy.Cut()
		here.readBack(ctx, running, t, all)
		Eventually(here.progressTo).WithArguments(ctx, other).
			WithTimeout(20 * time.Second).
			Should(describes("The samples to read back wait for the link."))
		remove(2)
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(int64(3), int64(4)))
		proxy.Restore()
		here.regain(ctx, keys, 1, 3, 4)
		Eventually(here.progressTo).WithArguments(ctx, other).
			WithTimeout(20 * time.Second).
			Should(describes("The samples of this copy are back."))
		here.arrive(ctx, other, keys, 1, 2, 3, 4)

		here.readBack(ctx, running, t, all)
		here.regain(ctx, keys, 1, 2, 3, 4)
	})

	It("Should refuse the command while the task does not copy", func(
		ctx SpecContext,
	) {
		t := here.newTask(ctx, "Copy", wholeCore(here.LinkDown(ctx, "Lab")))
		running, stop := here.open(ctx, t)
		defer stop()
		Eventually(here.statusOf).WithArguments(ctx, t).
			WithTimeout(10 * time.Second).
			Should(HaveField("Message", "Cannot copy to Lab"))
		statuses := here.watch(t)
		here.readBack(ctx, running, t, all)
		Eventually(statuses).WithTimeout(10 * time.Second).
			Should(Receive(HaveField("Message", "Cannot read samples back")))
	})

	It("Should refuse a time range that does not end after its start", func(
		ctx SpecContext,
	) {
		t := here.newTask(ctx, "Copy", wholeCore(here.LinkDown(ctx, "Lab")))
		running, stop := here.open(ctx, t)
		defer stop()
		Eventually(here.statusOf).WithArguments(ctx, t).
			WithTimeout(10 * time.Second).
			Should(HaveField("Message", "Cannot copy to Lab"))
		statuses := here.watch(t)
		here.readBack(ctx, running, t, new(telem.TimeStamp(5).Range(5)))
		Eventually(statuses).WithTimeout(10 * time.Second).
			Should(Receive(describes("must end after its start")))
	})
})
