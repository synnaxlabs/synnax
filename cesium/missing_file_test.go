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
	"path"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A channel with a data file that does not exist", func() {
	var (
		disk               fs.FS
		clock, ints, texts cesium.ChannelKey
	)
	BeforeEach(func() {
		DeferCleanup(func() { disk = nil })
	})
	// stamp has digits down to the nanosecond, as the stamps of hardware do.
	stamp := func(s telem.TimeStamp) telem.TimeStamp {
		return s*telem.SecondTS + 123456789
	}
	// put writes two samples of each channel, at the stamps of s and s + 1.
	put := func(ctx SpecContext, db *cesium.DB, s telem.TimeStamp) {
		GinkgoHelper()
		Expect(write(ctx, db, stamp(s), telem.MultiFrame(
			[]cesium.ChannelKey{clock, ints, texts},
			[]telem.Series{
				telem.NewSeriesV(stamp(s), stamp(s+1)),
				telem.NewSeriesV(int64(s), int64(s+1)),
				telem.NewSeriesV(
					strings.Repeat("a", int(s)),
					strings.Repeat("a", int(s+1)),
				),
			},
		))).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) {
		disk = fs.NewMem()
		clock, ints, texts = GenerateChannelKey(),
			GenerateChannelKey(),
			GenerateChannelKey()
		// Each write fills a data file of its own.
		db := openDBOnFS(ctx, disk, cesium.WithFileSizeCap(telem.Byte))
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: clock, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: ints, Index: clock, DataType: telem.Int64T},
			cesium.Channel{Key: texts, Index: clock, DataType: telem.StringT},
		)).To(Succeed())
		for _, s := range []telem.TimeStamp{10, 20, 30} {
			put(ctx, db, s)
		}
		Expect(db.Close(ctx)).To(Succeed())
	})

	DescribeTable(
		"Should write, report the file with its channel, and end the report with a "+
			"delete of the range of the file",
		func(ctx SpecContext, lost *cesium.ChannelKey, keys ...*cesium.ChannelKey) {
			Expect(disk.Remove(path.Join(channelKeyToPath(*lost), "2.domain"))).
				To(Succeed())
			db, errs := openReporting(ctx, disk, cesium.WithFileSizeCap(telem.Byte))
			put(ctx, db, 15)
			Expect(errs).To(Receive(SatisfyAll(
				beMarked(cesium.ErrFileMissing),
				MatchError(ContainSubstring("channel <%d>", *lost)),
				MatchError(ContainSubstring("data file 2.domain does not exist, with "+
					"the samples of [1970-01-01T00:00:20.123456789Z - :21.123456790 (")),
			)))
			Expect(db.Read(ctx, telem.TimeRangeMax, *lost)).Error().
				To(MatchError(ContainSubstring("file does not exist")))
			// The range that the report names.
			tr := stamp(20).Range(stamp(21) + 1)
			deleted := make([]cesium.ChannelKey, len(keys))
			for i, key := range keys {
				deleted[i] = *key
			}
			Expect(db.DeleteTimeRange(ctx, deleted, tr)).To(Succeed())
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, *lost))
			Expect(fr.Count()).To(Equal(3))
			Expect(db.Close(ctx)).To(Succeed())
			Expect(errs).ToNot(Receive())

			db, errs = openReporting(ctx, disk, cesium.WithFileSizeCap(telem.Byte))
			put(ctx, db, 25)
			Expect(db.Close(ctx)).To(Succeed())
			Expect(errs).ToNot(Receive())
		},
		Entry("of numbers", &ints, &ints),
		Entry("of text", &texts, &texts),
		Entry("of a clock", &clock, &clock, &ints, &texts),
	)
})
