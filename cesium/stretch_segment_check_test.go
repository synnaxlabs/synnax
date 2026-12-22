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
	"github.com/synnaxlabs/cesium/internal/domain"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the open segment that a session goes on with", func() {
	var (
		fs                xfs.FS
		db                *cesium.DB
		stop              func()
		idx, narrow, wide cesium.ChannelKey
		types             map[cesium.ChannelKey]telem.DataType
	)
	// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
	BeforeEach(func() { DeferCleanup(func() { fs, db, stop = nil, nil, nil }) })
	second := func(n telem.TimeStamp) telem.TimeStamp { return n * telem.SecondTS }
	open := func(ctx context.Context, opts ...cesium.Option) {
		GinkgoHelper()
		db = MustSucceed(cesium.Open(ctx, "", append([]cesium.Option{
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(minLogFileSize),
		}, opts...)...))
		stop = StartRun(db.Run)
	}
	// create opens the database on a new file system with opts, and picks the index and
	// two data channels: narrow, of one byte a sample, and wide, of 16.
	create := func(ctx context.Context, opts ...cesium.Option) {
		GinkgoHelper()
		fs = xfs.NewMem()
		open(ctx, opts...)
		DeferCleanup(func(ctx SpecContext) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		})
		idx = GenerateChannelKey()
		narrow, wide = GenerateChannelKey(), GenerateChannelKey()
		types = testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: narrow, Index: idx, DataType: telem.Uint8T},
			testutil.Channel{Key: wide, Index: idx, DataType: telem.UUIDT},
		)
	}
	reopen := func(ctx context.Context, opts ...cesium.Option) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx, opts...)
	}
	// frame holds a sample of each of keys at each of stamps. A data sample holds the
	// second of its stamp.
	frame := func(keys []cesium.ChannelKey, stamps ...telem.TimeStamp) cesium.Frame {
		series := make([]telem.Series, len(keys))
		for i, k := range keys {
			switch k {
			case idx:
				series[i] = telem.NewSeries(stamps)
			case narrow:
				values := make([]uint8, len(stamps))
				for j, s := range stamps {
					values[j] = uint8(s / telem.SecondTS)
				}
				series[i] = telem.NewSeries(values)
			case wide:
				data := make([]byte, 16*len(stamps))
				for j, s := range stamps {
					data[16*j] = byte(s / telem.SecondTS)
				}
				series[i] = telem.Series{DataType: telem.UUIDT, Data: data}
			}
		}
		return telem.MultiFrame(keys, series)
	}
	writerAt := func(
		ctx context.Context,
		keys []cesium.ChannelKey,
		start telem.TimeStamp,
		bounded bool,
	) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    start,
			Bounded:  bounded,
			Types:    types,
		}))
	}
	// commit writes a sample of each of keys at each of stamps in w, and commits.
	commit := func(
		ctx context.Context,
		w *cesium.Writer,
		keys []cesium.ChannelKey,
		stamps ...telem.TimeStamp,
	) {
		GinkgoHelper()
		MustSucceed2(w.Write(ctx, frame(keys, stamps...), nil))
		MustSucceed2(w.Commit(ctx, nil))
	}
	session := func(
		ctx context.Context,
		keys []cesium.ChannelKey,
		stamps ...telem.TimeStamp,
	) {
		GinkgoHelper()
		w := writerAt(ctx, keys, stamps[0], false)
		commit(ctx, w, keys, stamps...)
		Expect(w.Close(ctx)).To(Succeed())
	}
	// alignments returns the alignment of each stored stamp of the index, and checks
	// that each data sample has the alignment of the stamp of its second.
	alignments := func(ctx context.Context) map[telem.TimeStamp]telem.Alignment {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx, narrow, wide))
		of := make(map[telem.TimeStamp]telem.Alignment)
		for _, s := range fr.Get(idx).Series {
			for i, stamp := range s.Unmarshal[telem.TimeStamp]() {
				of[stamp] = s.Alignment.AddSamples(uint32(i))
			}
		}
		for _, s := range fr.Get(narrow).Series {
			for i, v := range s.Unmarshal[uint8]() {
				Expect(s.Alignment.AddSamples(uint32(i))).
					To(Equal(of[second(telem.TimeStamp(v))]), "narrow at %d", v)
			}
		}
		for _, s := range fr.Get(wide).Series {
			for i := range int(s.Len()) {
				v := s.Data[16*i]
				Expect(s.Alignment.AddSamples(uint32(i))).
					To(Equal(of[second(telem.TimeStamp(v))]), "wide at %d", v)
			}
		}
		return of
	}

	DescribeTable("Should go on with the kept stretch of the writer that stored the "+
		"last stamps in its own open segment, when two writers left open segments "+
		"that end at different pointers",
		func(ctx SpecContext, aFirst, between bool) {
			create(ctx)
			keys := []cesium.ChannelKey{idx, narrow, wide}
			a := writerAt(ctx, keys, second(10), true)
			c := writerAt(ctx, keys, second(20), true)
			commit(ctx, a, keys, second(10), second(11), second(12))
			commit(ctx, c, keys, second(20), second(21), second(22))
			if aFirst {
				Expect(a.Close(ctx)).To(Succeed())
				Expect(c.Close(ctx)).To(Succeed())
			} else {
				Expect(c.Close(ctx)).To(Succeed())
				Expect(a.Close(ctx)).To(Succeed())
			}
			if between {
				b := writerAt(ctx, keys, second(13), true)
				commit(ctx, b, keys, second(13))
				Expect(b.Close(ctx)).To(Succeed())
			}
			session(ctx, keys, second(23), second(24))
			of := alignments(ctx)
			if between {
				// The third writer's session takes the kept stretch, so the last
				// session goes on with none.
				Expect(of).To(HaveLen(9))
				Expect(of[second(13)].DomainIndex()).
					ToNot(Equal(of[second(12)].DomainIndex()))
				Expect(of[second(13)].DomainIndex()).
					ToNot(Equal(of[second(20)].DomainIndex()))
				Expect(of[second(23)].SampleIndex()).To(BeZero())
				Expect(of[second(23)].DomainIndex()).
					ToNot(Equal(of[second(22)].DomainIndex()))
			} else {
				Expect(of).To(HaveLen(8))
				Expect(of[second(23)]).To(Equal(of[second(20)].AddSamples(3)))
			}
			Expect(of[second(24)]).To(Equal(of[second(23)].AddSamples(1)))
			reopen(ctx)
			Expect(alignments(ctx)).To(Equal(of))
		},
		Entry("when the first writer closes first", true, false),
		Entry("when the later writer closes first", false, false),
		Entry("when the first writer closes first, and a third writer stores a stamp "+
			"between them", true, true),
		Entry("when the later writer closes first, and a third writer stores a stamp "+
			"between them", false, true),
	)

	It("Should take a new number when a file size cap sealed the segment of the "+
		"clock and not the segment of a data channel", func(ctx SpecContext) {
		// Three stamps fill 24 bytes of the clock's segment, and three samples of
		// narrow fill 3 bytes of its segment.
		capped := cesium.WithFileSizeCap(20)
		create(ctx, capped)
		keys := []cesium.ChannelKey{idx, narrow}
		session(ctx, keys, second(10), second(11), second(12))
		session(ctx, keys, second(13), second(14))
		of := alignments(ctx)
		Expect(of).To(HaveLen(5))
		Expect(of[second(13)].SampleIndex()).To(BeZero())
		Expect(of[second(13)].DomainIndex()).ToNot(Equal(of[second(12)].DomainIndex()))
		Expect(of[second(14)]).To(Equal(of[second(13)].AddSamples(1)))
		reopen(ctx, capped)
		Expect(alignments(ctx)).To(Equal(of))
	})

	// Two stamps fill 16 bytes of the clock's segment, and two samples of wide fill 32
	// bytes of its segment, so the cap seals only the segment of wide.
	DescribeTable("Should go on with the stretch of a clock in its open segment, and "+
		"refuse a writer of a data channel alone that starts between two samples "+
		"where the clock has no stamp",
		func(ctx SpecContext, opts ...cesium.Option) {
			create(ctx, opts...)
			keys := []cesium.ChannelKey{idx, wide}
			session(ctx, keys, second(10), second(20))
			session(ctx, keys, second(34), second(44))
			of := alignments(ctx)
			Expect(of).To(HaveLen(4))
			Expect(of[second(34)]).To(Equal(of[second(10)].AddSamples(2)))
			Expect(of[second(44)]).To(Equal(of[second(10)].AddSamples(3)))
			refuse := func() {
				GinkgoHelper()
				Expect(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{wide},
					Clock:    idx,
					Start:    second(27),
					Bounded:  true,
					Types:    types,
				})).Error().To(SatisfyAll(
					MatchError(domain.ErrWriteConflict),
					MatchError(ContainSubstring(
						"writer of key %d starts at %d, inside its stored data",
						wide,
						second(27),
					)),
				))
				Expect(alignments(ctx)).To(Equal(of))
			}
			refuse()
			reopen(ctx, opts...)
			refuse()
		},
		Entry("when one segment holds both samples"),
		Entry(
			"when a file size cap sealed the segment of the first one",
			cesium.WithFileSizeCap(32),
		),
	)

	DescribeTable("Should store the sample of a data channel alone between two others "+
		"when the clock has its stamp, and a file size cap sealed the segment of the "+
		"first one",
		func(ctx SpecContext, deleted bool) {
			capped := cesium.WithFileSizeCap(32)
			create(ctx, capped)
			keys := []cesium.ChannelKey{idx, wide}
			session(ctx, keys, second(10), second(20))
			if deleted {
				session(ctx, keys, second(30), second(40))
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{wide},
					nil,
					second(30).SpanRange(telem.Second),
				)).To(Succeed())
			} else {
				session(ctx, []cesium.ChannelKey{idx}, second(30))
				session(ctx, keys, second(40))
			}
			seconds := func() []byte {
				GinkgoHelper()
				var out []byte
				for _, s := range MustSucceed(
					db.Read(ctx, telem.TimeRangeMax, wide),
				).Get(wide).Series {
					for i := range int(s.Len()) {
						out = append(out, s.Data[16*i])
					}
				}
				return out
			}
			Expect(seconds()).To(Equal([]byte{10, 20, 40}))
			of := alignments(ctx)
			w := writerAt(ctx, []cesium.ChannelKey{wide}, second(30), true)
			commit(ctx, w, []cesium.ChannelKey{wide}, second(30))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(seconds()).To(Equal([]byte{10, 20, 30, 40}))
			Expect(alignments(ctx)).To(Equal(of))
			reopen(ctx, capped)
			Expect(seconds()).To(Equal([]byte{10, 20, 30, 40}))
			Expect(alignments(ctx)).To(Equal(of))
		},
		Entry("after a delete of it", true),
		Entry("after a session of the clock alone", false),
	)
})
