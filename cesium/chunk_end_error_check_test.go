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
	xerrors "github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the error of a failed chunk end lookup", func() {
	var (
		faulty *FaultyFS
		db     *cesium.DB
		keys   []cesium.ChannelKey
	)
	BeforeEach(func() {
		DeferCleanup(func() { faulty, db = nil, nil })
	})
	BeforeEach(func(ctx SpecContext) {
		faulty = WrapFaultyFS(fs.NewMem())
		// A file size cap of one byte puts each write in its own file.
		db = mustOpenDBOnFS(
			ctx,
			faulty,
			cesium.WithChunkSize(4),
			cesium.WithFileSizeCap(1),
		)
		DeferCleanup(func() { faulty.SetOptions() })
		keys = []cesium.ChannelKey{GenerateChannelKey(), GenerateChannelKey()}
		createWithIndex(ctx, db, keys[0], keys[1], telem.Int64T)
		Expect(commitFrame(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
			keys,
			[]telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14),
				telem.NewSeriesV[int64](0, 1, 2, 3, 4),
			},
		))).To(Succeed())
	})

	// channelOf returns the key of the channel that err is an error of.
	channelOf := func(err error) cesium.ChannelKey {
		GinkgoHelper()
		return MustBeOk(xerrors.AsType[cesium.ChannelError](err)).Key
	}

	It("Should name one channel in the error of a NextChunks", func(ctx SpecContext) {
		i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: keys[1:],
		}))
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		ok, err := i.NextChunks(ctx, 10*telem.Second, func(cesium.Frame) error {
			faulty.SetOptions(WithFailReadAt())
			return nil
		})
		faulty.SetOptions()
		Expect(ok).To(BeFalse())
		Expect(err).To(MatchError(ErrFault))
		named := MustBeOk(xerrors.AsType[cesium.ChannelError](err))
		Expect(named.Key).To(Equal(keys[1]))
		_, nested := xerrors.AsType[cesium.ChannelError](named.Err)
		Expect(nested).To(BeFalse(), "a second channel error under the first")
		Expect(i.Close()).To(Succeed())
	})

	// open opens an iterator on both channels that the spec's cleanup closes.
	open := func() *cesium.Iterator {
		GinkgoHelper()
		i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: keys,
		}))
		DeferCleanup(func() {
			Expect(i.Close()).To(Or(Succeed(), MatchError(ErrFault)))
		})
		return i
	}

	// failNext runs a Next with a span from the first sample whose first chunk end
	// lookup fails.
	failNext := func(ctx context.Context, i *cesium.Iterator) {
		GinkgoHelper()
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		faulty.SetOptions(WithFailReadAt())
		Expect(i.Next(ctx, 10*telem.Second)).To(BeFalse())
		faulty.SetOptions()
		Expect(i.Error()).To(MatchError(ErrFault))
	}

	It(
		"Should keep the error of a Next with a span for Error and Close",
		func(ctx SpecContext) {
			i := open()
			failNext(ctx, i)
			Expect(channelOf(i.Error())).To(Equal(keys[0]))
			Expect(i.Close()).To(MatchError(ErrFault))
		},
	)

	It(
		"Should keep the error of a Prev with a span for Error and Close",
		func(ctx SpecContext) {
			i := open()
			Expect(i.SeekLast(ctx)).To(BeTrue())
			faulty.SetOptions(WithFailReadAt())
			Expect(i.Prev(ctx, 10*telem.Second)).To(BeFalse())
			faulty.SetOptions()
			err := i.Error()
			Expect(err).To(MatchError(ErrFault))
			Expect(channelOf(err)).To(Equal(keys[0]))
			Expect(i.Close()).To(MatchError(ErrFault))
		},
	)

	It("Should read no more after a failed Next until a seek", func(ctx SpecContext) {
		i := open()
		failNext(ctx, i)
		Expect(i.Next(ctx, 10*telem.Second)).To(BeFalse())
		Expect(i.Error()).To(MatchError(ErrFault))
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		Expect(i.Error()).To(Succeed())
		Expect(i.Next(ctx, 10*telem.Second)).To(BeTrue())
		Expect(i.Value().Get(keys[1]).Len()).To(Equal(int64(5)))
		Expect(i.Close()).To(Succeed())
	})

	DescribeTable(
		"Should clear the error of a failed Next",
		func(
			ctx SpecContext,
			move func(context.Context, *cesium.Iterator),
		) {
			i := open()
			failNext(ctx, i)
			move(ctx, i)
			Expect(i.Error()).To(Succeed())
			Expect(i.Close()).To(Succeed())
		},
		Entry(
			"on SeekFirst",
			func(ctx context.Context, i *cesium.Iterator) { i.SeekFirst(ctx) },
		),
		Entry(
			"on SeekLast",
			func(ctx context.Context, i *cesium.Iterator) { i.SeekLast(ctx) },
		),
		Entry(
			"on SeekLE",
			func(ctx context.Context, i *cesium.Iterator) {
				i.SeekLE(ctx, 12*telem.SecondTS)
			},
		),
		Entry(
			"on SeekGE",
			func(ctx context.Context, i *cesium.Iterator) {
				i.SeekGE(ctx, 12*telem.SecondTS)
			},
		),
		Entry("on SetBounds", func(_ context.Context, i *cesium.Iterator) {
			i.SetBounds(telem.TimeRangeMax)
		}),
	)

	It("Should return no frame beside the error of a Read", func(ctx SpecContext) {
		Expect(commitFrame(ctx, db, 15*telem.SecondTS, telem.MultiFrame(
			keys,
			[]telem.Series{
				telem.NewSeriesSecondsTSV(15, 16),
				telem.NewSeriesV[int64](5, 6),
			},
		))).To(Succeed())
		// The lookup at 14s reads the second file, after the read of 10s to 13s.
		faulty.SetOptions(WithFailReadAt("2.domain"))
		first := (10 * telem.SecondTS).Range(14 * telem.SecondTS)
		Expect(MustSucceed(db.Read(ctx, first, keys...)).Get(keys[1]).Len()).
			To(Equal(int64(4)))
		Expect(db.Read(ctx, telem.TimeRangeMax, keys...)).Error().To(SatisfyAll(
			MatchError(ErrFault),
			WithTransform(channelOf, Equal(keys[0])),
		))
	})
})
