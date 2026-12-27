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
	"strings"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// The source is keyA, and the data that take its stamps are keyB and keyA2.
var _ = Describe("Data at the stamps of a source", func() {
	var s *storeSpec
	BeforeEach(func(ctx SpecContext) { s = newStoreSpec(ctx) })
	auto := func(cfg writer.Config) writer.Config { return autoCommits(cfg, telem.Hour) }
	inMode := func(cfg writer.Config, mode writer.Mode) writer.Config {
		cfg.Mode = mode
		return cfg
	}
	// data returns a writer of data on keys, which starts at the write at 10.
	data := func(
		name string,
		auth control.Authority,
		keys ...channel.Key,
	) writer.Config {
		return timeOf(from(controlConfig(name, auth, keys...), 10), keyA)
	}
	src := groupsConfig("src", 5, groupA)
	notStored := SatisfyAll(
		MatchError(validate.ErrValidation),
		MatchError(ContainSubstring("has no stored sample at")),
	)
	// goOn is a session on the source and the data after the others closed.
	goOn := []storeStep{
		openStep(from(groupsConfig("next", 5, channel.Keys{keyA, keyB}), 20)),
		writeStep("next", 20, keyA, keyB),
		commitStep("next", after(20), true),
		closeStep("next"),
	}
	// goesOn returns goOn, after which the store holds samples, live and after a crash.
	goesOn := func(samples ...string) []storeStep {
		steps := slices.Clone(goOn)
		steps[2] = steps[2].holds(samples...)
		steps[3] = steps[3].syncs(samples...)
		return steps
	}

	DescribeTable("Should store each sample at its stamp when",
		func(ctx SpecContext, steps ...storeStep) { s.play(ctx, s.visible, steps...) },
		Entry(
			"two writers wrote the source, and the first one came back",
			openStep(auto(groupsConfig("first", 5, groupA))),
			writeStep("first", 10, keyA).holds("A 10"),
			writeStep("first", 11, keyA).holds("A 10 11"),
			openStep(auto(from(groupsConfig("live", 6, groupA), 20))),
			writeStep("live", 20, keyA).holds("A 10 11 | 20"),
			closeStep("live"),
			writeStep("first", 30, keyA).holds("A 10 11 | 20 | 30"),
			closeStep("first"),
			openStep(auto(data("d", 5, keyB))),
			spanStep("d", nil, groupB, 10, 11, 20).
				holds("A 10 11 | 20 | 30", "B 10 11 | 20"),
			closeStep("d"),
			openStep(auto(from(data("e", 5, keyB), 30))),
			writeStep("e", 30, keyB).
				holds("A 10 11 | 20 | 30", "B 10 11 | 20 | 30"),
			closeStep("e"),
		),
		Entry(
			"a higher writer of the source commits the last stamp",
			openStep(auto(src)),
			writeStep("src", 10, keyA).holds("A 10"),
			writeStep("src", 11, keyA).holds("A 10 11"),
			openStep(auto(data("d", 5, keyB))),
			writeStep("d", 10, keyB).holds("A 10 11", "B 10"),
			writeStep("d", 11, keyB).holds("A 10 11", "B 10 11"),
			openStep(from(groupsConfig("live", 6, groupA), 12)),
			writeStep("live", 12, keyA),
			commitStep("live", after(12), true).holds("A 10 11 | 12", "B 10 11"),
			writeStep("d", 12, keyB).holds("A 10 11 | 12", "B 10 11 | 12"),
			closeStep("d"),
		),
		Entry(
			"the same writer commits it in front of old samples",
			openStep(auto(from(groupsConfig("old", 5, groupA), 100))),
			writeStep("old", 100, keyA).holds("A 100"),
			closeStep("old"),
			openStep(auto(src)),
			writeStep("src", 10, keyA).holds("A 10 | 100"),
			writeStep("src", 11, keyA).holds("A 10 11 | 100"),
			openStep(auto(data("d", 5, keyB))),
			writeStep("d", 10, keyB).holds("A 10 11 | 100", "B 10"),
			writeStep("d", 11, keyB).holds("A 10 11 | 100", "B 10 11"),
			openStep(from(groupsConfig("live", 6, groupA), 12)),
			writeStep("live", 12, keyA),
			commitStep("live", after(12), true).holds("A 10 11 | 12 | 100", "B 10 11"),
			writeStep("d", 12, keyB).holds("A 10 11 | 12 | 100", "B 10 11 | 12"),
			closeStep("d"),
		),
		Entry(
			"it closes before the writer of the source syncs",
			openStep(auto(src)),
			writeStep("src", 10, keyA).holds("A 10"),
			writeStep("src", 11, keyA).holds("A 10 11").syncs(),
			openStep(auto(data("d", 5, keyB))),
			writeStep("d", 10, keyB).holds("A 10 11", "B 10"),
			writeStep("src", 12, keyA).holds("A 10 11 12", "B 10"),
			spanStep("d", nil, groupB, 11, 12).holds("A 10 11 12", "B 10 11 12"),
			closeStep("d").syncs("A 10 11 12", "B 10 11 12"),
			closeStep("src"),
		),
		Entry(
			"another writer takes the channel after a write that it did not commit",
			openStep(src),
			spanStep("src", nil, groupA, 10, 11, 12, 13),
			commitStep("src", after(13), true).holds("A 10 11 12 13"),
			openStep(data("d", 5, keyB)),
			openStep(data("e", 4, keyB)),
			spanStep("d", nil, groupB, 10, 11, 12),
			commitStep("d", after(12), true).holds("A 10 11 12 13", "B 10 11 12"),
			writeStep("d", 13, keyB),
			setStep("e", 6),
			closeStep("d"),
		),
		Entry(
			"another writer takes the channel after a write that committed",
			openStep(src),
			spanStep("src", nil, groupA, 10, 11, 12, 13),
			commitStep("src", after(13), true).holds("A 10 11 12 13"),
			openStep(auto(data("d", 5, keyB))),
			openStep(data("e", 4, keyB)),
			spanStep("d", nil, groupB, 10, 11, 12).
				holds("A 10 11 12 13", "B 10 11 12"),
			commitStep("d", after(12), true),
			writeStep("d", 13, keyB).holds("A 10 11 12 13", "B 10 11 12 13"),
			setStep("e", 6),
			closeStep("d"),
		),
		Entry(
			"another writer takes the channel before a write",
			openStep(src),
			spanStep("src", nil, groupA, 10, 11, 12, 13),
			commitStep("src", after(13), true).holds("A 10 11 12 13"),
			openStep(data("d", 5, keyB)),
			openStep(data("e", 4, keyB)),
			spanStep("d", nil, groupB, 10, 11, 12),
			commitStep("d", after(12), true).holds("A 10 11 12 13", "B 10 11 12"),
			setStep("e", 6),
			refusedStep("d", 13, groupB, keyB),
			closeStep("d"),
		),
		Entry(
			"a sample of a channel waits for its commit, which keeps its time from a "+
				"session that only persists",
			openStep(src),
			spanStep("src", nil, groupA, 10, 11),
			endStep("src", true, keyA).holds("A 10 11"),
			writeStep("src", 20, keyA),
			commitStep("src", after(20), true).holds("A 10 11 | 20"),
			closeStep("src"),
			openStep(data("d", 1, keyB, keyA2)),
			writeStep("d", 10, keyB, keyA2),
			openStep(
				streamsOnly(from(groupsConfig("viewer", 9, channel.Keys{keyA2}), 10)),
			),
			commitStep("d", 0, false).holds("A 10 11 | 20", "B 10"),
			spanStep("d", channel.Keys{keyA2}, channel.Keys{keyB, keyA2}, 11, 20),
			commitStep("d", 0, false).holds("A 10 11 | 20", "B 10 11 | 20"),
			failedOpen(persistOnly(data("backfill", 9, keyA2)), SatisfyAll(
				MatchError(control.ErrUnauthorized),
				MatchError(ContainSubstring("because writer [d]<d-key> holds it")),
			)),
			closeStep("viewer"),
			commitStep("d", after(20), true).
				holds("A 10 11 | 20", "A2 10", "B 10 11 | 20"),
			closeStep("d"),
		),
		Entry(
			"no sample of a channel waits, which leaves the time before the last commit "+
				"to a session that only persists",
			openStep(src),
			spanStep("src", nil, groupA, 10, 11),
			endStep("src", true, keyA).holds("A 10 11"),
			writeStep("src", 20, keyA),
			commitStep("src", after(20), true).holds("A 10 11 | 20"),
			closeStep("src"),
			openStep(data("d", 1, keyB, keyA2)),
			openStep(
				streamsOnly(from(groupsConfig("viewer", 9, channel.Keys{keyA2}), 10)),
			),
			spanStep("d", channel.Keys{keyA2}, channel.Keys{keyB, keyA2}, 10, 11, 20),
			commitStep("d", after(20), true).holds("A 10 11 | 20", "B 10 11 | 20"),
			openStep(persistOnly(data("backfill", 9, keyA2))),
			spanStep("backfill", nil, channel.Keys{keyA2}, 10, 11),
			commitStep("backfill", after(11), true).
				holds("A 10 11 | 20", "A2 10 11", "B 10 11 | 20"),
			closeStep("backfill"),
			closeStep("viewer"),
			commitStep("d", after(20), true),
			closeStep("d"),
		),
	)

	DescribeTable(
		"Should make data durable at its commit while the writer of the source "+
			"is idle with stamps that no sync covers",
		func(ctx SpecContext, source, mode writer.Mode) {
			s.play(
				ctx, s.visible,
				openStep(inMode(auto(src), source)),
				writeStep("src", 10, keyA).holds("A 10"),
				writeStep("src", 11, keyA).holds("A 10 11").syncs(),
				openStep(inMode(from(data("d", 5, keyB), 11), mode)),
				writeStep("d", 11, keyB),
				commitStep("d", after(11), true).
					holds("A 10 11", "B 11").syncs("A 10 11", "B 11"),
				closeStep("d"),
				closeStep("src"),
			)
		},
		Entry("and both stream", writer.ModePersistStream, writer.ModePersistStream),
		Entry("which only persists", writer.ModePersistOnly, writer.ModePersistStream),
		Entry(
			"and the data only persist",
			writer.ModePersistStream,
			writer.ModePersistOnly,
		),
	)

	It(
		"Should store the samples of one commit at the stamps of two writers in several "+
			"files",
		func(ctx SpecContext) {
			s = newStoreSpec(ctx, cesium.WithFileSizeCap(16*telem.Byte))
			s.play(
				ctx, s.visible,
				openStep(auto(groupsConfig("first", 5, groupA))),
				writeStep("first", 10, keyA).holds("A 10"),
				writeStep("first", 11, keyA).holds("A 10 11"),
				openStep(auto(from(groupsConfig("live", 6, groupA), 20))),
				writeStep("live", 20, keyA).holds("A 10 11 | 20"),
				closeStep("live"),
				writeStep("first", 30, keyA).holds("A 10 11 | 20 | 30"),
				closeStep("first"),
				openStep(data("d", 5, keyB)),
				spanStep("d", nil, groupB, 10, 11),
				// A write at the stamps of another writer commits the samples before it.
				writeStep("d", 20, keyB).holds("A 10 11 | 20 | 30", "B 10 11"),
				writeStep("d", 30, keyB).holds("A 10 11 | 20 | 30", "B 10 11 | 20"),
				commitStep("d", after(30), true).
					holds("A 10 11 | 20 | 30", "B 10 11 | 20 | 30"),
				closeStep("d"),
			)
		},
	)

	DescribeTable("Should refuse data at a stamp that its source has not stored when",
		func(ctx SpecContext, steps ...storeStep) { s.play(ctx, s.visible, steps...) },
		Entry(
			"a higher writer of the source did not commit it",
			openStep(auto(src)),
			writeStep("src", 10, keyA).holds("A 10"),
			openStep(auto(data("d", 5, keyB))),
			writeStep("d", 10, keyB).holds("A 10", "B 10"),
			openStep(from(groupsConfig("live", 6, groupA), 12)),
			writeStep("live", 12, keyA),
			failedWrite("d", 12, notStored, keyB),
			failedClose("d", notStored),
			closeStep("live"),
			closeStep("src"),
		),
		Entry(
			"the same writer did not commit it in front of old samples",
			openStep(auto(from(groupsConfig("old", 5, groupA), 100))),
			writeStep("old", 100, keyA).holds("A 100"),
			closeStep("old"),
			openStep(auto(src)),
			writeStep("src", 10, keyA).holds("A 10 | 100"),
			openStep(auto(data("d", 5, keyB))),
			writeStep("d", 10, keyB).holds("A 10 | 100", "B 10"),
			openStep(from(groupsConfig("live", 6, groupA), 12)),
			writeStep("live", 12, keyA),
			failedWrite("d", 12, notStored, keyB),
			failedClose("d", notStored),
			closeStep("live"),
			closeStep("src"),
		),
		Entry(
			"the writer of the source lost control before it committed it",
			openStep(src),
			writeStep("src", 10, keyA),
			failedOpen(data("early", 5, keyB), noStart),
			commitStep("src", after(10), true).holds("A 10"),
			spanStep("src", nil, groupA, 11, 12, 13),
			openStep(from(groupsConfig("other", 6, groupA), 14)),
			commitStep("src", 0, false),
			failedOpen(from(data("early", 5, keyB), 11), noStart),
			openStep(data("d", 5, keyB)),
			failedSpan("d", notStored, groupB, 10, 11, 12, 13),
			failedClose("d", MatchError(validate.ErrValidation)),
			closeStep("other"),
			commitStep("src", after(13), true).holds("A 10 11 12 13"),
			openStep(data("late", 5, keyB)),
			spanStep("late", nil, groupB, 10, 11, 12, 13),
			commitStep("late", after(13), true).
				holds("A 10 11 12 13", "B 10 11 12 13"),
			closeStep("late"),
			closeStep("src"),
		),
	)

	DescribeTable(
		"Should refuse data that the source has not committed, and leave both to "+
			"the next session",
		func(ctx SpecContext, mode writer.Mode, commits bool) {
			steps := []storeStep{
				openStep(persistOnly(src)),
				writeStep("src", 10, keyA),
				commitStep("src", after(10), true).holds("A 10"),
				openStep(auto(inMode(data("d", 5, keyB), mode))),
				writeStep("src", 11, keyA),
				failedWrite("d", 11, notStored, keyB),
				failedClose("d", MatchError(validate.ErrValidation)),
			}
			source := "A 10"
			if commits {
				source = "A 10 11"
				steps = append(steps, commitStep("src", after(11), true).holds(source))
			}
			steps = append(steps, closeStep("src").syncs(source))
			s.play(ctx, s.visible, append(steps, goesOn(source+" | 20", "B 20")...)...)
		},
		Entry("when it commits them later", writer.ModePersistStream, true),
		Entry("when it never commits them", writer.ModePersistStream, false),
		Entry("in a session that only persists, when it commits them later",
			writer.ModePersistOnly, true),
		Entry("in a session that only persists, when it never commits them",
			writer.ModePersistOnly, false),
	)

	// The source and the data each committed a write at 10, which synced, and wrote at
	// 11.
	synced := func(mode writer.Mode) []storeStep {
		return []storeStep{
			openStep(auto(persistOnly(src))),
			writeStep("src", 10, keyA).holds("A 10"),
			openStep(inMode(data("d", 5, keyB), mode)),
			writeStep("d", 10, keyB),
			commitStep(
				"d",
				after(10),
				true,
			).holds("A 10", "B 10").
				syncs("A 10", "B 10"),
			writeStep("src", 11, keyA).holds("A 10 11", "B 10"),
			writeStep("d", 11, keyB),
		}
	}
	eio := MatchError(syscall.EIO)
	tookBack := MatchError(ContainSubstring("took back the stamps"))

	DescribeTable(
		"Should store no data at the stamps that a failed close of the source "+
			"lost, and fail the next commit",
		func(ctx SpecContext, mode writer.Mode) {
			s.play(ctx, s.visible, append(
				synced(mode),
				whileSyncsFail(failedClose("src", eio)).holds("A 10", "B 10"),
				failedCommit("d", tookBack),
				failedClose("d", tookBack).syncs("A 10", "B 10"),
			)...)
		},
		Entry("in a session that streams", writer.ModePersistStream),
		Entry("in a session that only persists", writer.ModePersistOnly),
	)

	DescribeTable("Should wait at a commit for the close of the source",
		func(ctx SpecContext, mode writer.Mode, fault error) {
			s.play(ctx, s.visible, synced(mode)...)
			if fault != nil {
				s.gates.Add(segmentSync(keyA), func(*Call, func() error) error {
					return fault
				})
			}
			hold := s.gates.Hold(segmentSync(keyA))
			d, source := s.opened["d"], s.opened["src"]
			if fault != nil {
				s.doomed.Add("d", "src")
			}
			closed, committed := make(chan error, 1), make(chan error, 1)
			go func() { closed <- source.Close() }()
			Eventually(ctx, hold.Held).Should(BeClosed())
			go func() {
				_, ok, err := d.Commit()
				committed <- allowed("the commit", ok, err)
			}()
			Eventually(commitWaits, callLimit).Should(BeTrue())
			hold.Release()
			want, held := Succeed(), []string{"A 10 11", "B 10 11"}
			if fault != nil {
				want, held = MatchError(fault), []string{"A 10", "B 10"}
			}
			Eventually(closed, callLimit).Should(Receive(want))
			Eventually(committed, callLimit).Should(Receive(want))
			if fault != nil {
				Expect(d.Commit()).Error().To(want)
			}
			Expect(within("the close of the data", d.Close)).To(want)
			Expect(s.visible(ctx)).To(Equal(held))
			s.afterCrash(ctx, func(ts *cesium.DB) {
				GinkgoHelper()
				Expect(samples(ctx, ts)).To(Equal(held))
			})
		},
		Entry("of a session that streams", writer.ModePersistStream, nil),
		Entry("of a session that only persists", writer.ModePersistOnly, nil),
		Entry("of a session that streams, and return its failure",
			writer.ModePersistStream, syscall.EIO),
		Entry("of a session that only persists, and return its failure",
			writer.ModePersistOnly, syscall.EIO),
	)

	DescribeTable(
		"Should take committed data out of view, and leave the source to the "+
			"next session, when a failed close of the source lost its stamps",
		func(ctx SpecContext, mode writer.Mode, syncs, again bool) {
			steps := []storeStep{
				openStep(auto(persistOnly(src))),
				writeStep("src", 10, keyA).holds("A 10"),
				openStep(auto(inMode(data("d", 5, keyB), mode))),
				writeStep("d", 10, keyB).holds("A 10", "B 10"),
				writeStep("src", 11, keyA).holds("A 10 11", "B 10"),
				writeStep("d", 11, keyB).holds("A 10 11", "B 10 11").syncs(),
				whileSyncsFail(failedClose("src", eio)).holds(),
			}
			var source string
			if again {
				source = "A 10 11"
				steps = append(
					steps,
					openStep(auto(persistOnly(groupsConfig("again", 5, groupA)))),
					spanStep("again", nil, groupA, 10, 11).holds(source),
				)
			}
			if syncs {
				steps = append(
					steps,
					advanceStep(2*telem.Hour),
					laterFailedCommit("d", tookBack),
				)
			} else {
				// It has nothing left to commit, and no sync has met the loss.
				steps = append(steps, commitStep("d", after(11), true))
			}
			steps = append(steps, failedClose("d", tookBack))
			if again {
				steps = append(steps, closeStep("again").syncs(source))
				s.play(
					ctx,
					s.visible,
					append(steps, goesOn(source+" | 20", "B 20")...)...,
				)
				return
			}
			s.play(ctx, s.visible, append(steps, goesOn("A 20", "B 20")...)...)
		},
		Entry("at the close", writer.ModePersistStream, false, false),
		Entry("at a commit that syncs", writer.ModePersistStream, true, false),
		Entry("at the close of a session that only persists",
			writer.ModePersistOnly, false, false),
		Entry("at a commit that syncs of a session that only persists",
			writer.ModePersistOnly, true, false),
		Entry("after a new session wrote the stamps again",
			writer.ModePersistStream, false, true),
		Entry(
			"in a session that only persists, after a new session wrote the stamps again",
			writer.ModePersistOnly,
			false,
			true,
		),
	)

	DescribeTable("Should close while deletes of its range come in",
		func(ctx SpecContext, mode writer.Mode) {
			s.play(
				ctx, s.visible,
				openStep(auto(persistOnly(src))),
				writeStep("src", 10, keyA).holds("A 10"),
				openStep(auto(inMode(data("d", 5, keyB), mode))),
				writeStep("d", 10, keyB).holds("A 10", "B 10"),
				writeStep("src", 11, keyA).holds("A 10 11", "B 10"),
				writeStep("d", 11, keyB).holds("A 10 11", "B 10 11"),
			)
			remove := func() error {
				return s.db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{uint32(keyA), uint32(keyB)},
					nil,
					at(10).Range(at(11)),
				)
			}
			stop, removed := make(chan struct{}), make(chan error, 1)
			go func() {
				for {
					// The claim of a source that only persists refuses the delete.
					if err := remove(); err != nil &&
						!strings.Contains(err.Error(), "held by another writer") {
						removed <- err
						return
					}
					select {
					case <-stop:
						removed <- nil
						return
					default:
					}
				}
			}()
			d := s.opened["d"]
			Expect(
				within("the close of the source", s.opened["src"].Close),
			).To(Succeed())
			Expect(within("the commit", func() error {
				_, ok, err := d.Commit()
				return allowed("the commit", ok, err)
			})).To(Succeed())
			Expect(within("the close of the data", d.Close)).To(Succeed())
			close(stop)
			Eventually(removed, callLimit).Should(Receive(BeNil()))
			Expect(within("a delete", remove)).To(Succeed())
			s.play(ctx, s.visible, goesOn("A 11 | 20", "B 11 | 20")...)
		},
		Entry("in a session that streams", writer.ModePersistStream),
		Entry("in a session that only persists", writer.ModePersistOnly),
	)

	It(
		"Should store its samples when it closes together with a source that only persists",
		func(ctx SpecContext) {
			for range 50 {
				s = newStoreSpec(ctx)
				s.play(
					ctx, s.visible,
					openStep(auto(persistOnly(src))),
					writeStep("src", 10, keyA).holds("A 10"),
					writeStep("src", 11, keyA).holds("A 10 11"),
					openStep(auto(from(data("d", 5, keyB), 11))),
					writeStep("d", 11, keyB).holds("A 10 11", "B 11"),
				)
				closed := make(chan error, 1)
				go func() { closed <- s.opened["src"].Close() }()
				Expect(
					within("the close of the data", s.opened["d"].Close),
				).To(Succeed())
				Eventually(closed, callLimit).Should(Receive(BeNil()))
				Expect(s.visible(ctx)).To(Equal([]string{"A 10 11", "B 11"}))
			}
		},
	)

	DescribeTable(
		"Should commit, with no deadlock, while the writer of the source writes",
		func(ctx SpecContext, source writer.Mode, autoCommit bool) {
			const n = 50
			seconds := lo.RangeFrom(telem.TimeStamp(100), n)
			w := s.open(ctx, auto(inMode(src, source)))
			Expect(w.Write(clockedFrame(w, groupA, seconds...))).To(BeTrue())
			cfg := data("d", 5, keyB)
			if autoCommit {
				cfg = auto(cfg)
			}
			d := s.open(ctx, cfg)
			stop, sourced := make(chan struct{}), make(chan error, 1)
			go func() {
				for next := seconds[n-1] + 1; ; next++ {
					select {
					case <-stop:
						sourced <- nil
						return
					default:
					}
					if _, err := w.Write(clockedFrame(w, groupA, next)); err != nil {
						sourced <- err
						return
					}
				}
			}()
			Expect(within("the writes of the data", func() error {
				defer close(stop)
				for _, second := range seconds {
					ok, err := d.Write(clockedFrame(d, groupB, second))
					if err = allowed("a write", ok, err); err != nil {
						return err
					}
					if autoCommit {
						continue
					}
					_, ok, err = d.Commit()
					if err = allowed("a commit", ok, err); err != nil {
						return err
					}
				}
				return d.Close()
			})).To(Succeed())
			Eventually(sourced, callLimit).Should(Receive(BeNil()))
			Expect(within("the close of the source", w.Close)).To(Succeed())
			expectSeconds(ctx, s.db.DB, keyB, seconds)
		},
		Entry(
			"through the shared writer, at each commit",
			writer.ModePersistStream,
			false,
		),
		Entry("through its own writer, at each commit", writer.ModePersistOnly, false),
		Entry(
			"through the shared writer, at the close",
			writer.ModePersistStream,
			true,
		),
		Entry("through its own writer, at the close", writer.ModePersistOnly, true),
	)

	DescribeTable(
		"Should keep each committed sample at its stamp while another session "+
			"writes, commits, and syncs the source, and deletes come in",
		func(ctx SpecContext, sourceBatches, dataBatches int) {
			const stretches, batch = 6, 5
			// Each batch passes the cap, so it fills a segment, which needs durable
			// stamps.
			s = newStoreSpec(ctx, cesium.WithFileSizeCap(32*telem.Byte))
			both := channel.Keys{keyA, keyB}
			old := s.open(ctx, controlConfig("old", 5, both...))
			olds := lo.RangeFrom(telem.TimeStamp(10), 200)
			Expect(old.Write(clockedFrame(old, both, olds...))).To(BeTrue())
			Expect(old.Commit()).Error().ToNot(HaveOccurred())
			Expect(old.Close()).To(Succeed())
			gone, kept := lo.FilterReject(olds, func(t telem.TimeStamp, _ int) bool {
				return t%2 == 0
			})
			ends, deleted := make(chan error, 2), make(chan error, 1)
			go func() {
				var err error
				for _, second := range gone {
					err = errors.Join(err, s.db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{uint32(keyA), uint32(keyB)},
						nil,
						(second*telem.SecondTS).SpanRange(telem.Second),
					))
				}
				deleted <- err
			}()
			wantA, wantB := slices.Clone(kept), slices.Clone(kept)
			for i := range stretches {
				first := telem.TimeStamp(10_000 * (i + 1))
				startsHere := func(cfg writer.Config) writer.Config {
					cfg.Start = first * telem.SecondTS
					return cfg
				}
				secondsOf := func(b int) []telem.TimeStamp {
					return lo.RangeFrom(first+telem.TimeStamp(b*batch), batch)
				}
				wantA = append(wantA, lo.RangeFrom(first, (sourceBatches+1)*batch)...)
				wantB = append(wantB, lo.RangeFrom(first, (dataBatches+1)*batch)...)
				w := s.open(ctx, startsHere(auto(persistOnly(src))))
				write := func(w *writer.Writer, keys channel.Keys, b int) error {
					ok, err := w.Write(clockedFrame(w, keys, secondsOf(b)...))
					return allowed("a write", ok, err)
				}
				commit := func(w *writer.Writer) error {
					_, ok, err := w.Commit()
					return allowed("a commit", ok, err)
				}
				Expect(write(w, groupA, 0)).To(Succeed())
				d := s.open(ctx, startsHere(data("d", 5, keyB)))
				Expect(write(d, groupB, 0)).To(Succeed())
				Expect(commit(d)).To(Succeed())
				// ready counts the batches of the source that committed.
				ready := make(chan struct{}, sourceBatches)
				go func() {
					err := func() error {
						defer close(ready)
						for b := 1; b <= sourceBatches; b++ {
							if err := write(w, groupA, b); err != nil {
								return err
							}
							// A commit by hand syncs.
							if b%7 == 0 {
								if err := commit(w); err != nil {
									return err
								}
							}
							ready <- struct{}{}
						}
						return nil
					}()
					ends <- errors.Join(err, w.Close())
				}()
				go func() {
					err := func() error {
						for b := 1; b <= dataBatches; b++ {
							<-ready
							if err := write(d, groupB, b); err != nil {
								return err
							}
							if err := commit(d); err != nil {
								return err
							}
						}
						return nil
					}()
					ends <- errors.Join(err, d.Close())
				}()
				for range 2 {
					Eventually(ends, 30*time.Second).Should(Receive(BeNil()))
				}
			}
			Eventually(deleted, 30*time.Second).Should(Receive(BeNil()))
			s.afterCrash(ctx, func(ts *cesium.DB) {
				GinkgoHelper()
				expectSeconds(ctx, ts, keyA, wantA)
				expectSeconds(ctx, ts, keyB, wantB)
				for i := range stretches {
					second := 10_000*(i+1) + dataBatches*batch/2
					Expect(storedValues(
						ctx, ts, telem.NewRangeSeconds(second, second+1), uint32(keyB),
					)).To(Equal([]int64{int64(second)}))
				}
			})
		},
		Entry("until both close", 100, 100),
		Entry("until the source closes in the middle", 50, 50),
		Entry("until the session of data closes in the middle", 100, 50),
	)
})

// noStart matches the refusal of an open at a time where the source has no sample.
var noStart = SatisfyAll(
	MatchError(validate.ErrValidation),
	MatchError(ContainSubstring("sample at the start")),
)

// commitWaits reports whether a commit of a session waits in storage for the stamps of
// its source.
func commitWaits() bool {
	return countStacks(func(stack string) bool {
		return strings.Contains(stack, ".(*session).commit(") &&
			strings.Contains(stack, "waitStamps")
	}) > 0
}

// expectSeconds expects ts to hold a sample of key at each of seconds, whose value is
// the second.
func expectSeconds(
	ctx context.Context,
	ts *cesium.DB,
	key channel.Key,
	seconds []telem.TimeStamp,
) {
	GinkgoHelper()
	Expect(storedValues(ctx, ts, telem.TimeRangeMax, uint32(key))).To(Equal(lo.Map(
		seconds, func(t telem.TimeStamp, _ int) int64 { return int64(t) },
	)))
	Expect(storedTimes(ctx, ts, uint32(key))).To(Equal(lo.Map(
		seconds,
		func(t telem.TimeStamp, _ int) telem.TimeStamp { return t * telem.SecondTS },
	)))
}
