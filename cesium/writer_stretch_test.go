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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer stretches on the pointer log", func() {
	var (
		fs        xfs.FS
		db        *cesium.DB
		stop      func()
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
	)
	BeforeEach(func() { DeferCleanup(func() { fs, db, stop = nil, nil, nil }) })
	open := func(ctx context.Context, opts ...cesium.Option) {
		GinkgoHelper()
		db = MustOpen(cesium.Open(ctx, "", append(
			[]cesium.Option{
				cesium.WithFS(fs),
				cesium.WithPointerLog(),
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
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key: idx, IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{
				Key: data, Index: idx, DataType: telem.Int64T,
			},
		)).To(Succeed())
	})
	second := func(n telem.TimeStamp) telem.TimeStamp { return n * telem.SecondTS }
	// write writes a sample of each key at each of stamps.
	write := func(ctx context.Context, w *cesium.Writer, stamps ...telem.TimeStamp) {
		GinkgoHelper()
		values := make([]int64, len(stamps))
		for i, s := range stamps {
			values[i] = int64(s)
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
		}), nil))
	}
	// session writes a sample of each key at each of stamps in one writer, then commits
	// and closes.
	session := func(ctx context.Context, stamps ...telem.TimeStamp) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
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

	It("Should go on with the stretch of the clock in a session that starts within 3 "+
		"steps of its last stamp", func(ctx SpecContext) {
		session(ctx, second(10), second(11), second(12))
		session(ctx, second(15), second(16))
		of := alignments(ctx)
		Expect(of).To(HaveLen(5))
		Expect(of[second(10)].SampleIndex()).To(BeZero())
		for i, stamp := range []telem.TimeStamp{11, 12, 15, 16} {
			Expect(
				of[second(stamp)],
			).To(Equal(of[second(10)].AddSamples(uint32(i + 1))))
		}
	})

	It(
		"Should take a new number for a session that starts more than 3 steps after the "+
			"last stamp",
		func(ctx SpecContext) {
			session(ctx, second(10), second(11), second(12))
			session(ctx, second(15)+1)
			expectNew(alignments(ctx), second(12), second(15)+1)
		},
	)

	It(
		"Should take a new number for a session whose gap since the last stamp holds "+
			"the claim of another writer",
		func(ctx SpecContext) {
			a := bounded(ctx, second(10))
			write(ctx, a, second(10), second(11), second(12))
			MustSucceed2(a.Commit(ctx, nil))
			Expect(a.Close(ctx)).To(Succeed())
			b, c := bounded(ctx, second(14)), bounded(ctx, second(13))
			write(ctx, b, second(14))
			MustSucceed2(b.Commit(ctx, nil))
			write(ctx, c, second(13))
			MustSucceed2(c.Commit(ctx, nil))
			Expect(b.Close(ctx)).To(Succeed())
			Expect(c.Close(ctx)).To(Succeed())
			of := alignments(ctx)
			Expect(of).To(HaveKey(second(13)))
			expectNew(of, second(12), second(14))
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

	It("Should refuse a writer that starts in the gap that a session that went on "+
		"stores", func(ctx SpecContext) {
		session(ctx, second(10), second(11), second(12))
		session(ctx, second(14), second(15))
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    second(13),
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
		Expect(db.Close()).To(Succeed())
		open(ctx)
		session(ctx, second(13))
		expectNew(alignments(ctx), second(12), second(13))
	})

	It("Should take a new number after a session that closed with uncommitted samples",
		func(ctx SpecContext) {
			session(ctx, second(10), second(11), second(12))
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    second(13),
			}))
			write(ctx, w, second(13))
			MustSucceed2(w.Commit(ctx, nil))
			write(ctx, w, second(14))
			Expect(w.Close(ctx)).To(Succeed())
			session(ctx, second(15))
			of := alignments(ctx)
			Expect(of[second(13)]).To(Equal(of[second(10)].AddSamples(3)))
			expectNew(of, second(13), second(15))
		})

	It("Should take a new number after a session that ended its stretch", func(
		ctx SpecContext,
	) {
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    second(10),
		}))
		write(ctx, w, second(10), second(11))
		Expect(w.EndDomain(ctx, nil)).To(BeFalse())
		write(ctx, w, second(12), second(13))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		session(ctx, second(14))
		of := alignments(ctx)
		expectNew(of, second(11), second(12))
		Expect(of[second(14)]).To(Equal(of[second(12)].AddSamples(2)))
	})

	It("Should go on with no stretch whose last pointer the session cannot extend, so "+
		"no other writer stores into its gap", func(ctx SpecContext) {
		stop()
		Expect(db.Close()).To(Succeed())
		// Each commit seals the segments it fills, so the next session writes new ones.
		open(ctx, cesium.WithFileSizeCap(16))
		session(ctx, second(10), second(11), second(12))
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    second(14),
		}))
		write(ctx, w, second(14))
		MustSucceed2(w.Commit(ctx, nil))
		b := bounded(ctx, second(13))
		write(ctx, b, second(13))
		MustSucceed2(b.Commit(ctx, nil))
		Expect(b.Close(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		of := alignments(ctx)
		expectNew(of, second(12), second(14))
		expectNew(of, second(12), second(13))
		Expect(of[second(13)].DomainIndex()).ToNot(Equal(of[second(14)].DomainIndex()))
	})

	It("Should never take the gap across an ended stretch as the step of the next",
		func(ctx SpecContext) {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    second(10),
			}))
			write(ctx, w, second(10), second(11), second(12))
			Expect(w.EndDomain(ctx, nil)).To(BeFalse())
			write(ctx, w, second(12+3600))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			session(ctx, second(12+3*3600))
			expectNew(alignments(ctx), second(12+3600), second(12+3*3600))
		})

	It("Should take a new number for a session that ends its stretch before its "+
		"first write", func(ctx SpecContext) {
		session(ctx, second(10), second(11))
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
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
