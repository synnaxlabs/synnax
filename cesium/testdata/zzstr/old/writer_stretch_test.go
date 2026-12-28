// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"context"
	"strconv"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer stretches on the pointer log", func() {
	var (
		fs        xfs.FS
		db        *cesium.DB
		stop      func()
		idx, data cesium.ChannelKey
		types     map[cesium.ChannelKey]telem.DataType
		keys      []cesium.ChannelKey
	)
	BeforeEach(func() {
		DeferCleanup(func() { fs, db, stop = nil, nil, nil })
	})
	BeforeEach(func() { DeferCleanup(func() { fs, db, stop = nil, nil, nil }) })
	open := func(ctx context.Context, opts ...cesium.Option) {
		GinkgoHelper()
		db = MustOpenContext(cesium.Open(ctx, "", append(
			[]cesium.Option{
				cesium.WithFS(fs), heldIdentity(fs),
				cesium.WithLogFileSize(minLogFileSize),
			},
			opts...,
		)...))
		stop = StartRun(db.Run)
	}
	BeforeEach(func(ctx SpecContext) {
		fs = xfs.NewMem()
		open(ctx)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, data}
		types = testutil.Types(withIndex(idx, data, telem.Int64T)...)
	})
	second := func(n telem.TimeStamp) telem.TimeStamp { return n * telem.SecondTS }
	frame := func(stamps ...telem.TimeStamp) cesium.Frame {
		values := make([]int64, len(stamps))
		for i, s := range stamps {
			values[i] = int64(s)
		}
		return telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
		})
	}
	write := func(ctx context.Context, w *cesium.Writer, stamps ...telem.TimeStamp) {
		GinkgoHelper()
		MustSucceed2(w.Write(ctx, frame(stamps...), nil))
	}
	// session writes a sample of each key at each of stamps in one writer, then commits
	// and closes.
	session := func(ctx context.Context, stamps ...telem.TimeStamp) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Channels: keys,
			Clock:    idx,
			Start:    stamps[0],
		}))
		write(ctx, w, stamps...)
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	// alignments returns the alignment of each stored stamp of the clock, and checks
	// that each data sample has the alignment of its stamp.
	alignments := func(ctx context.Context) map[telem.TimeStamp]telem.Alignment {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx, data))
		of := make(map[telem.TimeStamp]telem.Alignment)
		for _, s := range fr.Get(idx).Series {
			for i, stamp := range s.Unmarshal[telem.TimeStamp]() {
				of[stamp] = s.Alignment.AddSamples(uint32(i))
			}
		}
		for _, s := range fr.Get(data).Series {
			for i, value := range s.Unmarshal[int64]() {
				Expect(s.Alignment.AddSamples(uint32(i))).
					To(Equal(of[telem.TimeStamp(value)]), "data at %d", value)
			}
		}
		return of
	}
	// bounded opens a writer of the keys that claims only what it commits, at start.
	bounded := func(ctx context.Context, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Channels: keys,
			Clock:    idx,
			Start:    start,
			Bounded:  true,
		}))
	}
	// expectNew expects the stamp at to start a stretch with a new number after the
	// stretch of the stamp before.
	expectNew := func(of map[telem.TimeStamp]telem.Alignment, before, at telem.TimeStamp) {
		GinkgoHelper()
		Expect(of[at].SampleIndex()).To(BeZero())
		Expect(of[at].DomainIndex()).ToNot(Equal(of[before].DomainIndex()))
	}
	// expectGoesOn expects the stamp at to go on with the stretch of the stamp last
	// when goesOn is true, and to start a new stretch when it is false.
	expectGoesOn := func(
		of map[telem.TimeStamp]telem.Alignment,
		last, at telem.TimeStamp,
		goesOn bool,
	) {
		GinkgoHelper()
		if goesOn {
			Expect(of[at]).To(Equal(of[last].AddSamples(1)))
			return
		}
		expectNew(of, last, at)
	}

	DescribeTable("Should go on with the stretch of the clock only in a session that "+
		"starts less than 1.5 steps after its last stamp",
		func(ctx SpecContext, first telem.TimeStamp, goesOn bool) {
			session(ctx, second(10), second(11), second(12))
			session(ctx, first, first+telem.SecondTS)
			of := alignments(ctx)
			Expect(of).To(HaveLen(5))
			expectGoesOn(of, second(12), first, goesOn)
			Expect(of[first+telem.SecondTS]).To(Equal(of[first].AddSamples(1)))
		},
		Entry("one step after", second(13), true),
		Entry("just less than 1.5 steps after", second(13)+telem.SecondTS/2-1, true),
		Entry("1.5 steps after", second(13)+telem.SecondTS/2, false),
		Entry("two steps after, with one sample missed", second(14), false),
	)

	DescribeTable(
		"Should take the smallest time between two stamps of a stretch as "+
			"its step",
		func(ctx SpecContext, first telem.TimeStamp, goesOn bool) {
			session(ctx, second(10), second(12), second(13), second(15))
			session(ctx, first)
			expectGoesOn(alignments(ctx), second(15), first, goesOn)
		},
		Entry("so a session one smallest step after goes on", second(16), true),
		Entry(
			"and a session one last step after takes a new number",
			second(17),
			false,
		),
	)

	DescribeTable("Should resume the nominal cadence across sessions",
		func(ctx SpecContext, middle telem.TimeStamp, breaks bool) {
			session(ctx, 100, 110, middle, 130)
			session(ctx, 140, 150)
			session(ctx, 160)
			session(ctx, 170)
			of := alignments(ctx)
			Expect(of).To(HaveLen(8))
			expectGoesOn(of, 130, 140, !breaks)
			for i, at := range []telem.TimeStamp{150, 160, 170} {
				Expect(of[at]).To(Equal(of[140].AddSamples(uint32(i + 1))))
			}
		},
		Entry("at a steady rate", telem.TimeStamp(120), false),
		Entry("with ten percent jitter", telem.TimeStamp(119), false),
		Entry("after a 1 ns step", telem.TimeStamp(111), true),
	)

	DescribeTable("Should start a new stretch on retry in a new writer",
		func(ctx SpecContext, commit bool) {
			var faults syncFaults
			if !commit {
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				fs = syncFaultFS{FS: fs, faults: &faults}
				open(ctx)
			}
			session(ctx, 8, 9)
			w := bounded(ctx, 10)
			write(ctx, w, 10, 11)
			failure := MatchError(syscall.ENOSPC)
			if commit {
				failure = SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("reaches the claim of another writer")),
				)
				other := bounded(ctx, 12)
				write(ctx, w, 13)
				Expect(w.Commit(ctx, nil)).Error().To(failure)
				Expect(other.Close(ctx)).To(Succeed())
			} else {
				faults.segmentsFull.Store(true)
				Expect(w.Write(ctx, frame(13), nil)).Error().To(failure)
				faults.segmentsFull.Store(false)
			}
			Expect(w.Write(ctx, frame(10, 11), nil)).Error().To(failure)
			Expect(w.Close(ctx)).To(failure)
			session(ctx, 10, 14)
			session(ctx, 18)
			of := alignments(ctx)
			Expect(of).To(HaveLen(5))
			expectNew(of, 9, 10)
			expectGoesOn(of, 14, 18, true)
		},
		Entry("after a failed commit", true),
		Entry("after a failed append", false),
	)

	DescribeTable("Should keep the smallest step of an earlier write of the session",
		func(ctx SpecContext, first telem.TimeStamp, goesOn bool) {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    types,
				Channels: keys,
				Clock:    idx,
				Start:    second(10),
			}))
			write(ctx, w, second(10), second(11))
			write(ctx, w, second(13), second(15))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			session(ctx, first)
			expectGoesOn(alignments(ctx), second(15), first, goesOn)
		},
		Entry("so a session one smallest step after goes on", second(16), true),
		Entry(
			"and a session one last step after takes a new number",
			second(17),
			false,
		),
	)

	It("Should take no step back to a kept stretch that a session starts before",
		func(ctx SpecContext) {
			session(ctx, second(20))
			for _, stamps := range [][]telem.TimeStamp{
				{second(10), second(11)},
				{second(12)},
			} {
				w := bounded(ctx, stamps[0])
				write(ctx, w, stamps...)
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
			}
			expectGoesOn(alignments(ctx), second(11), second(12), true)
		})

	It("Should take the gap that a session goes on over as a step", func(
		ctx SpecContext,
	) {
		session(ctx, second(10), second(12))
		session(ctx, second(13))
		session(ctx, second(15))
		of := alignments(ctx)
		expectGoesOn(of, second(12), second(13), true)
		expectGoesOn(of, second(13), second(15), false)
	})

	It("Should take no step of a stretch before a gap that breaks it", func(
		ctx SpecContext,
	) {
		session(ctx, second(10), second(11))
		session(ctx, second(20), second(30))
		session(ctx, second(40))
		of := alignments(ctx)
		expectGoesOn(of, second(11), second(20), false)
		expectGoesOn(of, second(30), second(40), true)
	})

	DescribeTable("Should fill an outage between two sessions of a live writer",
		func(ctx SpecContext, full, committed bool) {
			if full {
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				// Three samples fill a file, so the first session seals its segments.
				open(ctx, cesium.WithFileSizeCap(24))
			}
			session(ctx, second(9), second(10), second(11))
			next := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    types,
				Channels: keys,
				Clock:    idx,
				Start:    second(13),
			}))
			write(ctx, next, second(13))
			if committed {
				MustSucceed2(next.Commit(ctx, nil))
			}
			missed := bounded(ctx, second(12))
			write(ctx, missed, second(12))
			MustSucceed2(missed.Commit(ctx, nil))
			Expect(missed.Close(ctx)).To(Succeed())
			write(ctx, next, second(14))
			MustSucceed2(next.Commit(ctx, nil))
			Expect(next.Close(ctx)).To(Succeed())
			of := alignments(ctx)
			Expect(of).To(HaveLen(6))
			expectNew(of, second(11), second(12))
			expectNew(of, second(11), second(13))
			Expect(of[second(14)]).To(Equal(of[second(13)].AddSamples(1)))
		},
		Entry("before the next session commits", false, false),
		Entry("after the next session commits", false, true),
		Entry("with a full file of the clock", true, true),
	)

	// openAt opens the DB again with a clock that reads at. A writer with no start
	// opens at that time, and seals a segment whose first sample is too old by then.
	openAt := func(ctx context.Context, at telem.TimeStamp) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx, cesium.WithClock(timetestutil.NewClock(time.Unix(0, int64(at)))))
	}

	DescribeTable(
		"Should leave the time before a session with no start free for a late writer",
		func(
			ctx SpecContext,
			skipsLate bool,
			late []telem.TimeStamp,
			live ...[]telem.TimeStamp,
		) {
			openAt(ctx, second(100))
			for _, stamps := range live {
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:     types,
					Channels:  keys,
					Clock:     idx,
					SkipsLate: skipsLate,
				}))
				write(ctx, w, stamps...)
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
			}
			// A second segment would start a new stretch on its own.
			Expect(entryNames(fs, strconv.Itoa(int(idx)))).To(HaveLen(1))
			w := bounded(ctx, late[0])
			write(ctx, w, late...)
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			of := alignments(ctx)
			for _, stamp := range late {
				Expect(of).To(HaveKey(stamp))
			}
			expectNew(of, live[len(live)-2][0], live[len(live)-1][0])
		},
		Entry("at an uneven pace", false,
			[]telem.TimeStamp{second(50), second(60)},
			[]telem.TimeStamp{second(10), second(40)}, []telem.TimeStamp{second(70)}),
		Entry("at an uneven pace, from writers that skip late samples", true,
			[]telem.TimeStamp{second(50), second(60)},
			[]telem.TimeStamp{second(10), second(40)}, []telem.TimeStamp{second(70)}),
		Entry("at an even pace, with one sample in each session", false,
			[]telem.TimeStamp{second(13)},
			[]telem.TimeStamp{second(10)}, []telem.TimeStamp{second(12)},
			[]telem.TimeStamp{second(14)}),
	)

	It("Should leave the time before a session with no start free when the session "+
		"gets its clock from a writer that closes", func(ctx SpecContext) {
		openAt(ctx, second(100))
		cfg := cesium.WriterConfig{
			Types:      types,
			Channels:   keys,
			Clock:      idx,
			Inheriting: true,
		}
		first := MustSucceed(db.OpenWriter(ctx, cfg))
		next := MustSucceed(db.OpenWriter(ctx, cfg))
		write(ctx, first, second(10), second(40))
		MustSucceed2(first.Commit(ctx, nil))
		Expect(first.Close(ctx)).To(Succeed())
		write(ctx, next, second(70))
		MustSucceed2(next.Commit(ctx, nil))
		late := bounded(ctx, second(50))
		write(ctx, late, second(50), second(60))
		MustSucceed2(late.Commit(ctx, nil))
		Expect(late.Close(ctx)).To(Succeed())
		Expect(next.Close(ctx)).To(Succeed())
		of := alignments(ctx)
		Expect(of).To(HaveLen(5))
		expectNew(of, second(40), second(70))
	})

	DescribeTable(
		"Should store each late sample before the first one of a session with no start",
		func(ctx SpecContext, before int) {
			openAt(ctx, second(100))
			session(ctx, second(10), second(40))
			next := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    types,
				Channels: keys,
				Clock:    idx,
			}))
			late := []telem.TimeStamp{second(50), second(60), second(65)}
			for i, stamp := range late {
				if i == before {
					write(ctx, next, second(70))
				}
				w := bounded(ctx, stamp)
				write(ctx, w, stamp)
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
			}
			if before == len(late) {
				write(ctx, next, second(70))
			}
			write(ctx, next, second(80))
			MustSucceed2(next.Commit(ctx, nil))
			Expect(next.Close(ctx)).To(Succeed())
			of := alignments(ctx)
			Expect(of).To(HaveLen(7))
			expectNew(of, second(65), second(70))
			Expect(of[second(80)]).To(Equal(of[second(70)].AddSamples(1)))
		},
		Entry("when they all come after it", 0),
		Entry("when one comes before it", 1),
		Entry("when they all come before it", 3),
	)

	It(
		"Should take a new number for a session whose gap since the last stamp holds "+
			"the claim of another writer",
		func(ctx SpecContext) {
			a := bounded(ctx, second(10))
			write(ctx, a, second(10), second(11), second(12))
			MustSucceed2(a.Commit(ctx, nil))
			Expect(a.Close(ctx)).To(Succeed())
			between := second(12) + telem.SecondTS/2
			b, c := bounded(ctx, second(13)), bounded(ctx, between)
			write(ctx, b, second(13))
			MustSucceed2(b.Commit(ctx, nil))
			write(ctx, c, between)
			MustSucceed2(c.Commit(ctx, nil))
			Expect(b.Close(ctx)).To(Succeed())
			Expect(c.Close(ctx)).To(Succeed())
			of := alignments(ctx)
			Expect(of).To(HaveKey(between))
			expectNew(of, second(12), second(13))
		},
	)

	It(
		"Should go on with no stretch that a writer kept at a close after another "+
			"writer stored later stamps",
		func(ctx SpecContext) {
			a := bounded(ctx, second(10))
			write(ctx, a, second(10), second(11), second(12))
			MustSucceed2(a.Commit(ctx, nil))
			c := bounded(ctx, second(13))
			write(ctx, c, second(13), second(14))
			MustSucceed2(c.Commit(ctx, nil))
			Expect(c.Close(ctx)).To(Succeed())
			Expect(a.Close(ctx)).To(Succeed())
			session(ctx, second(15))
			of := alignments(ctx)
			Expect(
				of[second(15)].DomainIndex(),
			).ToNot(Equal(of[second(12)].DomainIndex()))
			Expect(of[second(15)]).To(Equal(of[second(14)].AddSamples(1)))
		},
	)

	It("Should keep the time between two segments of one stretch after a switch "+
		"and a reopen", func(ctx SpecContext) {
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		open(ctx, cesium.WithClock(clock), cesium.WithPartSize(1),
			cesium.WithFileSizeCap(16))
		w := bounded(ctx, second(10))
		write(ctx, w, second(10), second(11), second(12))
		MustSucceed2(w.Commit(ctx, nil))
		write(ctx, w, second(14), second(15), second(16))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		// Both commits sealed their segments. One switch writes the part.
		Eventually(func() (bool, error) {
			clock.Advance(25 * time.Hour)
			return fs.Exists("0000000000000002.head")
		}).Should(BeTrue())
		Expect(fs.Exists(partFile)).To(BeTrue())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx)
		of := alignments(ctx)
		Expect(of[second(14)]).To(Equal(of[second(12)].AddSamples(1)))
		other, err := db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Channels: keys,
			Clock:    idx,
			Start:    second(13),
			Bounded:  true,
		})
		if err == nil {
			Expect(other.Close(ctx)).To(Succeed())
		}
		Expect(err).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("inside its stored data")),
		))
	})

	It("Should refuse a writer that starts in the gap that a session that went on "+
		"stores", func(ctx SpecContext) {
		session(ctx, second(10), second(12), second(14))
		session(ctx, second(16), second(18))
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Channels: keys,
			Clock:    idx,
			Start:    second(15),
			Bounded:  true,
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("inside its stored data")),
		))
	})

	It("Should take new numbers for the first two one-stamp sessions after a break, "+
		"and go on with the stretch of the second", func(ctx SpecContext) {
		session(ctx, second(10), second(11), second(12))
		for _, at := range []telem.TimeStamp{100, 110, 120, 130} {
			session(ctx, second(at))
		}
		of := alignments(ctx)
		expectNew(of, second(12), second(100))
		expectNew(of, second(100), second(110))
		Expect(of[second(120)]).To(Equal(of[second(110)].AddSamples(1)))
		Expect(of[second(130)]).To(Equal(of[second(110)].AddSamples(2)))
	})

	It("Should take a new number for the first session after a restart", func(
		ctx SpecContext,
	) {
		session(ctx, second(10), second(11), second(12))
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx)
		session(ctx, second(13))
		expectNew(alignments(ctx), second(12), second(13))
	})

	It("Should take a new number after a session that closed with uncommitted samples",
		func(ctx SpecContext) {
			session(ctx, second(10), second(11), second(12))
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    types,
				Channels: keys,
				Clock:    idx,
				Start:    second(13),
			}))
			write(ctx, w, second(13))
			MustSucceed2(w.Commit(ctx, nil))
			write(ctx, w, second(14))
			Expect(w.Close(ctx)).To(Succeed())
			session(ctx, second(14))
			of := alignments(ctx)
			Expect(of[second(13)]).To(Equal(of[second(10)].AddSamples(3)))
			expectNew(of, second(13), second(14))
		})

	It("Should take a new number and step when the writer ends its stretch", func(
		ctx SpecContext,
	) {
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Channels: keys,
			Clock:    idx,
			Start:    second(10),
		}))
		write(ctx, w, second(10), second(11))
		Expect(w.EndDomain(ctx, nil)).To(BeFalse())
		write(ctx, w, second(12), second(22))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		session(ctx, second(32))
		of := alignments(ctx)
		expectNew(of, second(11), second(12))
		Expect(of[second(32)]).To(Equal(of[second(12)].AddSamples(2)))
	})

	It("Should go on with no stretch whose last pointer the session cannot extend, so "+
		"no other writer stores into its gap", func(ctx SpecContext) {
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		// Each commit seals the segments it fills, so the next session writes new ones.
		open(ctx, cesium.WithFileSizeCap(16))
		session(ctx, second(10), second(11), second(12))
		between := second(12) + telem.SecondTS/2
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Channels: keys,
			Clock:    idx,
			Start:    second(13),
		}))
		write(ctx, w, second(13))
		MustSucceed2(w.Commit(ctx, nil))
		b := bounded(ctx, between)
		write(ctx, b, between)
		MustSucceed2(b.Commit(ctx, nil))
		Expect(b.Close(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		of := alignments(ctx)
		expectNew(of, second(12), second(13))
		expectNew(of, second(12), between)
		Expect(of[between].DomainIndex()).ToNot(Equal(of[second(13)].DomainIndex()))
	})

	It("Should never take the gap across an ended stretch as the step of the next",
		func(ctx SpecContext) {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    types,
				Channels: keys,
				Clock:    idx,
				Start:    second(10),
			}))
			write(ctx, w, second(10), second(11), second(12))
			Expect(w.EndDomain(ctx, nil)).To(BeFalse())
			write(ctx, w, second(12+3600))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			session(ctx, second(12+2*3600))
			expectNew(alignments(ctx), second(12+3600), second(12+2*3600))
		})

	It("Should take a new number for a session that ends its stretch before its "+
		"first write", func(ctx SpecContext) {
		session(ctx, second(10), second(11))
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Channels: keys,
			Clock:    idx,
			Start:    second(12),
		}))
		Expect(w.EndDomain(ctx, nil)).To(BeFalse())
		write(ctx, w, second(12))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		expectNew(alignments(ctx), second(11), second(12))
	})

	It("Should leave the kept stretch to the next session after an unstored writer "+
		"ends its stretch", func(ctx SpecContext) {
		session(ctx, second(10), second(11), second(12))
		stream := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Channels: keys,
			Clock:    idx,
			Start:    second(13),
			Unstored: true,
		}))
		write(ctx, stream, second(13))
		Expect(stream.EndDomain(ctx, nil)).To(BeFalse())
		Expect(stream.Close(ctx)).To(Succeed())
		session(ctx, second(13))
		of := alignments(ctx)
		Expect(of[second(13)]).To(Equal(of[second(10)].AddSamples(3)))
	})

	It("Should take a number in a loop of one-sample sessions at its first two "+
		"sessions only", func(ctx SpecContext) {
		for stamp := range telem.TimeStamp(6) {
			session(ctx, second(10+stamp))
		}
		of := alignments(ctx)
		expectNew(of, second(10), second(11))
		for stamp := telem.TimeStamp(12); stamp < 16; stamp++ {
			Expect(of[second(stamp)]).To(Equal(of[second(stamp-1)].AddSamples(1)))
		}
	})
})
