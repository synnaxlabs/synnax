// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"context"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// streamsOnly returns cfg for a writer that stores nothing.
func streamsOnly(cfg writer.Config) writer.Config {
	cfg.Mode = writer.ModeStreamOnly
	return cfg
}

// timeOf returns cfg for a writer that takes its time from source.
func timeOf(cfg writer.Config, source channel.Key) writer.Config {
	cfg.TimeOf = source
	return cfg
}

var _ = Describe("End domain", func() {
	var s *storeSpec
	BeforeEach(func(ctx SpecContext) { s = newStoreSpec(ctx) })

	groupA2 := channel.Keys{keyA2}
	DescribeTable("Should end the domains that the writer controls when",
		func(ctx SpecContext, steps ...storeStep) { s.play(ctx, s.visible, steps...) },
		Entry(
			"it names one of two groups",
			openStep(groupsConfig("w", 5, groupA, groupB)),
			writeStep("w", 10, keyA, keyB),
			endStep("w", true, keyA).holds("A 10"),
			writeStep("w", 12, keyA, keyB),
			commitStep("w", after(12), true).holds("A 10 | 12", "B 10 12"),
		),
		Entry(
			"it names one of two groups and only persists",
			openStep(persistOnly(groupsConfig("w", 5, groupA, groupB))),
			writeStep("w", 10, keyA, keyB),
			endStep("w", true, keyA).holds("A 10"),
			writeStep("w", 12, keyA, keyB),
			commitStep("w", after(12), true).holds("A 10 | 12", "B 10 12"),
		),
		Entry(
			"it took the channel, and samples not committed, before its first write",
			openStep(groupsConfig("a", 5, groupA)),
			writeStep("a", 10, keyA),
			openStep(groupsConfig("b", 6, groupA)),
			endStep("b", true, keyA),
			writeStep("b", 14, keyA).holds("A 10"),
			commitStep("b", after(14), true).holds("A 10 | 14"),
		),
		Entry(
			"another writer takes the channel after the end",
			openStep(groupsConfig("a", 5, groupA)),
			writeStep("a", 10, keyA),
			endStep("a", true, keyA).holds("A 10"),
			openStep(groupsConfig("b", 6, groupA)),
			writeStep("b", 14, keyA),
			commitStep("b", after(14), true).holds("A 10 | 14"),
			commitStep("a", after(10), true),
		),
		Entry(
			"another writer took the channel and gave it back",
			openStep(groupsConfig("a", 5, groupA)),
			writeStep("a", 10, keyA),
			openStep(groupsConfig("b", 6, groupA)),
			closeStep("b"),
			endStep("a", true, keyA).holds("A 10"),
			writeStep("a", 14, keyA),
			commitStep("a", after(14), true).holds("A 10 | 14"),
		),
		Entry(
			"another writer ends a domain of its own between two of the writer",
			openStep(groupsConfig("a", 5, groupA)),
			writeStep("a", 10, keyA),
			commitStep("a", after(10), true).holds("A 10"),
			openStep(groupsConfig("b", 6, groupA)),
			writeStep("b", 12, keyA),
			endStep("b", true, keyA).holds("A 10 | 12"),
			closeStep("b"),
			writeStep("a", 20, keyA),
			commitStep("a", after(20), true).holds("A 10 | 12 | 20"),
		),
		Entry(
			"another writer has samples that it did not commit",
			openStep(groupsConfig("b", 5, groupA)),
			writeStep("b", 10, keyA),
			commitStep("b", after(10), true).holds("A 10"),
			openStep(groupsConfig("a", 6, groupA)),
			writeStep("a", 11, keyA),
			setStep("a", 4),
			endStep("b", true, keyA),
			writeStep("b", 20, keyA).holds("A 10 | 11"),
			commitStep("b", after(20), true).holds("A 10 | 11 | 20"),
			setStep("a", 6),
			writeStep("a", 30, keyA),
			commitStep("a", after(30), true).holds("A 10 | 11 | 20 | 30"),
		),
		Entry(
			"it stores beside a live writer and streams nothing",
			openStep(from(groupsConfig("live", 6, groupA), 100)),
			openStep(from(persistOnly(groupsConfig("w", 5, groupA)), 1)),
			writeStep("w", 1, keyA),
			commitStep("w", after(1), true).holds("A 1"),
			endStep("w", true, keyA),
			writeStep("w", 5, keyA),
			endStep("w", true, keyA).holds("A 1 | 5"),
		),
		Entry(
			"it took control back after a refused write",
			openStep(groupsConfig("w", 5, groupA)),
			writeStep("w", 10, keyA),
			openStep(groupsConfig("x", 6, groupA)),
			refusedStep("w", 11, groupA, keyA),
			closeStep("x"),
			endStep("w", true, keyA).holds("A 10"),
		),
		Entry(
			"another writer holds back samples behind a refused write",
			openStep(groupsConfig("a", 5, groupA)),
			openStep(groupsConfig("b", 4, groupA)),
			writeStep("a", 10, keyA),
			setStep("a", 3),
			refusedStep("a", 11, groupA, keyA),
			writeStep("b", 12, keyA).holds("A 10"),
			endStep("b", true, keyA).holds("A 10 | 12"),
			setStep("a", 5),
			commitStep("a", after(10), false),
			commitStep("a", after(10), true),
			writeStep("a", 13, keyA),
			commitStep("a", after(13), true).holds("A 10 | 12 | 13"),
		),
		// The end stores no sample of another session: a stores its held sample at its
		// next authorized commit.
		Entry(
			"another writer holds back samples, and the writer has none",
			openStep(groupsConfig("a", 5, groupA)),
			openStep(groupsConfig("b", 4, groupA)),
			writeStep("a", 10, keyA),
			setStep("a", 3),
			refusedStep("a", 11, groupA, keyA),
			endStep("b", true, keyA),
			setStep("a", 5),
			commitStep("a", at(10), false),
			commitStep("a", after(10), true).holds("A 10"),
			writeStep("a", 13, keyA),
			commitStep("a", after(13), true).holds("A 10 13"),
		),
		Entry(
			"it takes its time from another writer, whose domain goes on",
			openStep(autoCommits(groupsConfig("source", 5, groupA), telem.Hour)),
			writeStep("source", 10, keyA).holds("A 10"),
			openStep(autoCommits(
				timeOf(from(controlConfig("w", 5, keyB), 10), keyA), telem.Hour,
			)),
			writeStep("w", 10, keyB).holds("A 10", "B 10"),
			endStep("w", true, keyB),
			writeStep("source", 11, keyA).holds("A 10 11", "B 10"),
			writeStep("w", 11, keyB).holds("A 10 11", "B 10 11"),
		),
	)

	DescribeTable(
		"Should refuse an end, and keep the domain, when another writer holds",
		func(ctx SpecContext, steps ...storeStep) { s.play(ctx, s.visible, steps...) },
		Entry(
			"the channel of a writer that only streams",
			openStep(keysConfig("x", 6, groupA...)),
			openStep(streamsOnly(keysConfig("s", 5, groupA...))),
			endStep("s", false, keyA),
			closeStep("x"),
			endStep("s", true, keyA),
		),
		Entry(
			"the channel, and writes on",
			openStep(groupsConfig("w", 5, groupA)),
			openStep(groupsConfig("x", 6, groupA)),
			writeStep("x", 10, keyA),
			commitStep("x", after(10), true).holds("A 10"),
			endStep("w", false, keyA),
			writeStep("x", 12, keyA),
			commitStep("x", after(12), true).holds("A 10 12"),
		),
		Entry(
			"one channel of the group",
			openStep(groupsConfig("w", 5, groupAA)),
			writeStep("w", 10, groupAA...),
			commitStep("w", after(10), true).holds("A 10", "A2 10"),
			openStep(groupsConfig("x", 6, groupA)),
			endStep("w", false, groupAA...),
			closeStep("x"),
			writeStep("w", 20, groupAA...),
			commitStep("w", after(20), true).holds("A 10 20", "A2 10 20"),
		),
		Entry(
			"one of three groups",
			openStep(groupsConfig("w", 5, groupA, groupA2, groupB)),
			writeStep("w", 10, keyA, keyA2, keyB),
			commitStep("w", after(10), true).holds("A 10", "A2 10", "B 10"),
			openStep(groupsConfig("x", 6, groupA)),
			endStep("w", false, keyA, keyA2, keyB),
			closeStep("x"),
			writeStep("w", 20, keyA, keyA2, keyB),
			commitStep("w", after(20), true).
				holds("A 10 20", "A2 10 | 20", "B 10 | 20"),
		),
		Entry(
			"one of two groups, and has samples that it did not commit",
			openStep(groupsConfig("w", 5, groupA, groupB)),
			openStep(groupsConfig("x", 4, groupB)),
			writeStep("w", 10, keyA),
			setStep("x", 6),
			writeStep("x", 10, keyB),
			endStep("w", false, keyA, keyB).holds("A 10"),
			commitStep("x", after(10), true).holds("A 10", "B 10"),
		),
		Entry(
			"one channel of the group, after a refused write that stored the other",
			openStep(groupsConfig("w", 5, groupAA)),
			writeStep("w", 10, groupAA...),
			openStep(groupsConfig("x", 6, groupA2)),
			refusedStep("w", 12, groupA2, groupAA...),
			endStep("w", false, groupAA...).holds("A 10 12"),
		),
		Entry(
			"one channel of the group, and still holds it at the next commit",
			openStep(groupsConfig("w", 5, groupAA, groupB)),
			writeStep("w", 10, keyA, keyA2, keyB),
			openStep(groupsConfig("x", 6, groupA2)),
			endStep("w", false, keyA).holds("A 10"),
			commitStep("w", 0, false).holds("A 10", "B 10"),
		),
		Entry(
			"one channel of the group, and closes before the next commit",
			openStep(groupsConfig("w", 5, groupAA, groupB)),
			writeStep("w", 10, keyA, keyA2, keyB),
			openStep(groupsConfig("x", 6, groupA2)),
			endStep("w", false, keyA).holds("A 10"),
			closeStep("x"),
			commitStep("w", after(10), true).holds("A 10", "A2 10", "B 10"),
		),
		// The refused end uses up the flag of the refused write, so the next commit
		// stores the data while it answers unauthorized.
		Entry(
			"the channel, and refused a write before the end",
			openStep(groupsConfig("w", 5, groupA)),
			writeStep("w", 10, keyA),
			openStep(groupsConfig("x", 6, groupA)),
			refusedStep("w", 11, groupA, keyA),
			endStep("w", false, keyA),
			closeStep("x"),
			commitStep("w", after(10), false).holds("A 10"),
			commitStep("w", after(10), true),
		),
		Entry(
			"one channel of the group, and stores nothing",
			openStep(groupsConfig("w", 5, groupAA)),
			writeStep("w", 10, groupAA...),
			commitStep("w", after(10), true).holds("A 10", "A2 10"),
			openStep(streamsOnly(groupsConfig("x", 6, groupA2))),
			writeStep("x", 30, keyA2),
			refusedStep("w", 13, groupA2, groupAA...),
			endStep("w", false, groupAA...).holds("A 10 13", "A2 10"),
			closeStep("x"),
			writeStep("w", 14, groupAA...),
			commitStep("w", after(14), false).holds("A 10 13 14", "A2 10 14"),
		),
		Entry(
			"one channel of the group, stores nothing, and took it before a commit",
			openStep(groupsConfig("w", 5, groupAA)),
			writeStep("w", 10, groupAA...),
			commitStep("w", after(10), true).holds("A 10", "A2 10"),
			writeStep("w", 12, groupAA...),
			openStep(streamsOnly(groupsConfig("x", 6, groupA2))),
			writeStep("x", 30, keyA2),
			refusedStep("w", 13, groupA2, groupAA...),
			endStep("w", false, groupAA...).holds("A 10 12 13", "A2 10"),
			closeStep("x"),
			writeStep("w", 14, groupAA...),
			commitStep("w", after(14), false).holds("A 10 12 13 14", "A2 10 12 14"),
		),
		Entry(
			"the channel of a writer that takes its time from another",
			openStep(autoCommits(groupsConfig("source", 5, groupA), telem.Hour)),
			writeStep("source", 10, keyA).holds("A 10"),
			openStep(autoCommits(
				timeOf(from(controlConfig("w", 5, keyB), 10), keyA), telem.Hour,
			)),
			writeStep("w", 10, keyB).holds("A 10", "B 10"),
			openStep(streamsOnly(groupsConfig("x", 6, groupB))),
			endStep("w", false, keyB),
			closeStep("x"),
			writeStep("source", 11, keyA).holds("A 10 11", "B 10"),
			writeStep("w", 11, keyB).holds("A 10 11", "B 10 11"),
		),
	)

	// The call ends each domain before it syncs, so the take lands after the ends. "w"
	// writes at 10 to each of groups, and the gate holds the sync of the first group.
	DescribeTable("Should end each domain of a call, and keep the samples of the next "+
		"holder, when another writer takes a channel while the call syncs the ends",
		func(
			ctx SpecContext,
			groups []channel.Keys,
			taken channel.Key,
			raises bool,
			want ...string,
		) {
			cfg := groupsConfig("w", 5, groups...)
			w := s.open(ctx, cfg)
			Expect(w.Write(pairs(w, cfg.Keys, 10))).To(BeTrue())
			taker := groupsConfig("taker", 6, channel.Keys{taken})
			var next *writer.Writer
			if raises {
				taker.Authorities = []control.Authority{4}
				next = MustSucceed(s.db.svc.Open(context.WithoutCancel(ctx), taker))
			}
			gate := s.gates.Hold(dataSync(cfg.Keys[0]))
			ended, wrote := make(chan bool, 1), make(chan bool, 1)
			took := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				ended <- MustSucceed(w.EndDomain(clocksOf(w, cfg.Keys)))
			}()
			Eventually(ctx, gate.Held).Should(BeClosed())
			go func() {
				defer GinkgoRecover()
				if raises {
					Expect(next.SetAuthority(writer.Config{
						Authorities: []control.Authority{6},
					})).To(Succeed())
				} else {
					next = MustSucceed(
						s.db.svc.Open(context.WithoutCancel(ctx), taker),
					)
				}
				close(took)
				wrote <- MustSucceed(next.Write(pairs(next, taker.Keys, 11)))
			}()
			// The take MAY wait for a sync of its own group.
			if !slices.Contains(groups[0], taken) {
				Eventually(ctx, took).Should(BeClosed())
			}
			Consistently(ended).ShouldNot(Receive(), "the gate did not hold the end")
			// The write MAY wait for the sync that the end holds, as it waits for a
			// slow disk.
			gate.Release()
			Expect(receive(ctx, ended)).To(BeTrue())
			Expect(receive(ctx, wrote)).To(BeTrue())
			end, authorized := MustSucceed2(next.Commit())
			Expect(end).To(Equal(after(11)))
			Expect(authorized).To(BeTrue())
			Expect(next.Close()).To(Succeed())
			Expect(s.visible(ctx)).To(Equal(want))
		},
		Entry(
			"by an open, the only one",
			[]channel.Keys{groupA}, keyA, false,
			"A 10 | 11",
		),
		Entry(
			"by an open, one of the group",
			[]channel.Keys{groupAA}, keyA2, false,
			"A 10", "A2 10 | 11",
		),
		Entry(
			"by an open, one of another group than the sync",
			[]channel.Keys{groupB, groupAA}, keyA2, false,
			"A 10", "A2 10 | 11", "B 10",
		),
		Entry(
			"by an authority, one of another group than the sync",
			[]channel.Keys{groupA, groupB}, keyB, true,
			"A 10", "B 10 | 11",
		),
	)
})
