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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Late commits", func() {
	var (
		db      *testDB
		keys    channel.Keys
		clock   *timetestutil.Clock
		commits []cesium.HistoryChange
	)
	BeforeEach(func(ctx SpecContext) {
		clock = timetestutil.NewClock(time.Unix(100, 0))
		db = openClockedDB(ctx, xfs.NewMem(), clock, cesium.WithClock(clock))
		keys = channel.Keys{channel.Key(db.createStored(ctx, telem.Int64T))}
		commits = nil
		DeferCleanup(db.OnHistoryChange(
			func(_ context.Context, c cesium.HistoryChange) {
				if c.Kind == cesium.HistoryCommitted {
					commits = append(commits, c)
				}
			},
		))
	})
	open := func(
		ctx context.Context,
		subject string,
		auth control.Authority,
		autoCommit bool,
	) *writer.Writer {
		GinkgoHelper()
		return DeferClose(MustSucceed(db.svc.Open(ctx, writer.Config{
			ControlSubject:   control.Subject{Key: subject, Name: subject},
			Keys:             keys,
			Start:            90 * telem.SecondTS,
			Authorities:      []control.Authority{auth},
			EnableAutoCommit: new(autoCommit),
			Sync:             new(true),
		})))
	}
	committed := func(key channel.Key, first, last telem.TimeStamp) cesium.HistoryChange {
		return cesium.HistoryChange{
			Key:       cesium.ChannelKey(key),
			TimeRange: (first * telem.SecondTS).Range(last*telem.SecondTS + 1),
			Kind:      cesium.HistoryCommitted,
		}
	}
	// late returns the late commits of keys and of their clock over the seconds from
	// first to last.
	late := func(w *writer.Writer, first, last telem.TimeStamp) []cesium.HistoryChange {
		return []cesium.HistoryChange{
			committed(keys[0], first, last),
			committed(w.Clocks()[keys[0]], first, last),
		}
	}

	It("Should report every write since the last commit once the first one is more "+
		"than a second old", func(ctx SpecContext) {
		w := open(ctx, "manual", 1, false)
		Expect(w.Write(clockedFrame(w, keys, 100, 101))).To(BeTrue())
		Expect(w.Write(clockedFrame(w, keys, 102))).To(BeTrue())
		clock.Advance(3 * time.Second)
		Expect(commits).To(BeEmpty())
		MustCommit(w)
		Expect(commits).To(ConsistOf(late(w, 100, 102)))
		commits = nil
		MustCommit(w)
		Expect(commits).To(BeEmpty())
		Expect(w.Write(clockedFrame(w, keys, 103))).To(BeTrue())
		clock.Advance(2 * time.Second)
		MustCommit(w)
		Expect(commits).To(ConsistOf(late(w, 103, 103)))
	})

	It("Should not report a commit of samples of the last second", func(
		ctx SpecContext,
	) {
		w := open(ctx, "manual", 1, false)
		Expect(w.Write(clockedFrame(w, keys, 99, 100))).To(BeTrue())
		MustCommit(w)
		Expect(commits).To(BeEmpty())
	})

	It("Should not report the commits of a writer that auto commits", func(
		ctx SpecContext,
	) {
		w := open(ctx, "auto", 1, true)
		Expect(w.Write(clockedFrame(w, keys, 91, 92))).To(BeTrue())
		MustCommit(w)
		Expect(commits).To(BeEmpty())
	})

	It("Should report the commit at the end of a domain", func(ctx SpecContext) {
		w := open(ctx, "manual", 1, false)
		Expect(w.Write(clockedFrame(w, keys, 91, 92))).To(BeTrue())
		Expect(w.EndDomain(clocksOf(w, keys))).To(BeTrue())
		Expect(commits).To(ConsistOf(late(w, 91, 92)))
	})

	DescribeTable("Should report samples that a commit skipped for lack of control "+
		"once they are stored by", func(
		ctx SpecContext,
		store func(w *writer.Writer),
	) {
		low := open(ctx, "low", 1, false)
		Expect(low.Write(clockedFrame(low, keys, 91, 92))).To(BeTrue())
		high := MustSucceed(db.svc.Open(ctx, writer.Config{
			ControlSubject: control.Subject{Key: "high", Name: "high"},
			Keys:           keys,
			Start:          95 * telem.SecondTS,
			Authorities:    []control.Authority{2},
		}))
		Expect(low.Commit()).Error().ToNot(HaveOccurred())
		Expect(commits).To(BeEmpty())
		Expect(high.Close()).To(Succeed())
		store(low)
		Expect(commits).To(ConsistOf(late(low, 91, 92)))
	},
		Entry("the next commit", func(w *writer.Writer) { MustCommit(w) }),
		Entry("the end of a domain", func(w *writer.Writer) {
			Expect(w.EndDomain(clocksOf(w, keys))).To(BeTrue())
		}),
	)

	It("Should report the samples of a writer that loses its channel to another one",
		func(ctx SpecContext) {
			low := open(ctx, "low", 1, false)
			Expect(low.Write(clockedFrame(low, keys, 91, 92))).To(BeTrue())
			want := late(low, 91, 92)
			high := open(ctx, "high", 2, true)
			Expect(commits).To(BeEmpty())
			Expect(high.Write(clockedFrame(high, keys, 95))).To(BeTrue())
			Expect(commits).To(ConsistOf(want))
			Expect(low.Close()).To(Succeed())
			Expect(commits).To(ConsistOf(want))
		})

	It("Should report the samples that a writer that only stores puts on the stored "+
		"time of another channel", func(ctx SpecContext) {
		source := open(ctx, "source", 1, true)
		Expect(source.Write(clockedFrame(source, keys, 90, 91, 92))).To(BeTrue())
		derived := channel.Key(db.createStored(ctx, telem.Int64T))
		w := DeferClose(MustSucceed(db.svc.Open(ctx, writer.Config{
			ControlSubject:   control.Subject{Key: "derived", Name: "derived"},
			Keys:             channel.Keys{derived},
			Start:            90 * telem.SecondTS,
			Mode:             writer.ModePersistOnly,
			TimeOf:           keys[0],
			EnableAutoCommit: new(false),
			Sync:             new(true),
		})))
		Expect(w.Write(clockedFrame(w, channel.Keys{derived}, 90, 91))).To(BeTrue())
		Expect(commits).To(BeEmpty())
		MustCommit(w)
		Expect(commits).To(ConsistOf(committed(derived, 90, 91)))
	})

	It("Should report only the time groups whose samples are old", func(
		ctx SpecContext,
	) {
		other := channel.Key(db.createStored(ctx, telem.Int64T))
		w := DeferClose(MustSucceed(db.svc.Open(ctx, writer.Config{
			ControlSubject:   control.Subject{Key: "manual", Name: "manual"},
			Keys:             channel.Keys{keys[0], other},
			TimeGroups:       []channel.Keys{keys, {other}},
			Start:            90 * telem.SecondTS,
			EnableAutoCommit: new(false),
			Sync:             new(true),
		})))
		Expect(w.Write(clockedFrame(w, keys, 91, 92))).To(BeTrue())
		Expect(w.Write(clockedFrame(w, channel.Keys{other}, 100))).To(BeTrue())
		MustCommit(w)
		Expect(commits).To(ConsistOf(late(w, 91, 92)))
	})

	It("Should report the uncommitted samples once a write finds the disk full", func(
		ctx SpecContext,
	) {
		w := open(ctx, "manual", 1, false)
		Expect(w.Write(clockedFrame(w, keys, 91, 92))).To(BeTrue())
		db.full.Store(true)
		DeferCleanup(func() { db.full.Store(false) })
		Expect(w.Write(clockedFrame(w, keys, 93))).To(BeTrue())
		Expect(commits).To(ConsistOf(late(w, 91, 92)))
		MustCommit(w)
		Expect(commits).To(ConsistOf(late(w, 91, 92)))
	})
})
