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
	BeforeEach(func(ctx SpecContext) {
		faulty = WrapFaultyFS(fs.NewMem())
		db = mustOpenDBOnFS(ctx, faulty, cesium.WithChunkSize(4))
		DeferCleanup(func() { faulty.SetOptions() })
		keys = []cesium.ChannelKey{GenerateChannelKey(), GenerateChannelKey()}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: keys[0], DataType: telem.TimestampT, IsIndex: true},
			cesium.Channel{Key: keys[1], DataType: telem.Int64T, Index: keys[0]},
		)).To(Succeed())
		Expect(db.Write(ctx, 10*telem.SecondTS, telem.MultiFrame(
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
		Expect(i.SeekFirst()).To(BeTrue())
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

	It("Should keep the error of a Next with a span for Error and Close", func() {
		i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: keys,
		}))
		Expect(i.SeekFirst()).To(BeTrue())
		faulty.SetOptions(WithFailReadAt())
		ok := i.Next(10 * telem.Second)
		err := i.Error()
		faulty.SetOptions()
		// Close before the checks, so a failed check leaves no open iterator.
		closeErr := i.Close()
		Expect(ok).To(BeFalse())
		Expect(err).To(MatchError(ErrFault))
		Expect(channelOf(err)).To(Equal(keys[0]))
		Expect(closeErr).To(MatchError(ErrFault))
	})

	It("Should return the error of a Read", func(ctx SpecContext) {
		faulty.SetOptions(WithFailReadAt())
		_, err := db.Read(ctx, telem.TimeRangeMax, keys...)
		faulty.SetOptions()
		Expect(err).To(MatchError(ErrFault))
		Expect(channelOf(err)).To(Equal(keys[0]))
	})
})
