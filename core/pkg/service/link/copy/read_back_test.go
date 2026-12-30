// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package copy_test

import (
	"context"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	linkcopy "github.com/synnaxlabs/synnax/pkg/service/link/copy"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/testutil"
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
		// A Core starts only while each of its tasks has a stored config.
		t := task.Task{
			Rack:   new(here.Rack.EmbeddedKey),
			Name:   "Copy",
			Type:   "link_copy",
			Config: encode(wholeCore(here.LinkTo(ctx, other, "Lab"))),
		}
		Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return here.Task.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		stop := here.start(ctx, t)
		here.arrive(ctx, other, keys, 1, 2)
		stop()

		rebuilt := &sender{
			Core:         testutil.ServeRebuilt(ctx, "Engine", here.Backup(ctx)),
			saveInterval: here.saveInterval,
		}
		StartRun(rebuilt.beat)
		rebuilt.reopen(ctx)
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
				describes("Every sample that the other Core holds is back."),
			))
		rebuilt.arrive(ctx, other, keys, 1, 2, 5)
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
		StartRun(func(ctx context.Context) error {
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
			Should(describes("Every sample that the other Core holds is back."))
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
			Should(HaveField("Details.ReadBack", Equal(all)))
		here.readBack(ctx, running, t, nil)
		Eventually(here.progressTo).WithArguments(ctx, other).
			Should(HaveField("Details.ReadBack", BeNil()))
		proxy.Restore()
		here.store(ctx, keys, 5)
		here.arrive(ctx, other, keys, 1, 2, 5)
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(int64(5)))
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
		here.readBack(ctx, running, t, all)
		Eventually(here.statusOf).WithArguments(ctx, t).
			WithTimeout(10 * time.Second).
			Should(HaveField("Message", "Cannot read samples back"))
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
		here.readBack(ctx, running, t, new(telem.TimeStamp(5).Range(5)))
		Eventually(here.statusOf).WithArguments(ctx, t).
			WithTimeout(10 * time.Second).
			Should(describes("must end after its start"))
	})
})
