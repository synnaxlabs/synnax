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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a Delete of a channel that an open writer uses", func() {
	const index, data, free cesium.ChannelKey = 1, 2, 5
	dir := func(key cesium.ChannelKey) string { return strconv.Itoa(int(key)) }
	create := func(ctx context.Context, db *cesium.DB) {
		GinkgoHelper()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: index, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: index, DataType: telem.Int64T},
			cesium.Channel{Key: free, IsIndex: true, DataType: telem.TimestampT},
		)).To(Succeed())
	}
	// passed returns once a removal has run after each Delete before it: the files of
	// free, which no writer uses, go in the first removal that sees its delete.
	passed := func(db *cesium.DB, fs xfs.FS) {
		GinkgoHelper()
		Expect(db.Delete([]cesium.ChannelKey{free})).To(Succeed())
		Eventually(fs.Exists).WithArguments(dir(free)).Should(BeFalse())
	}
	stored := func(db *cesium.DB) []cesium.ChannelKey {
		GinkgoHelper()
		keys := MustSucceed(db.Keys())
		out := make([]cesium.ChannelKey, len(keys))
		for i, k := range keys {
			out[i] = k.Key
		}
		return out
	}

	DescribeTable("Should keep the files of a deleted channel until its writer "+
		"closes, and let the writer write and commit until then", func(
		ctx SpecContext,
		opts ...cesium.Option,
	) {
		fs := xfs.NewMem()
		db := mustOpenDBOnFS(ctx, fs, opts...)
		create(ctx, db)
		keys := []cesium.ChannelKey{index, data}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Start:    10 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesV[int64](1, 2),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
		passed(db, fs)
		Expect(fs.Exists(dir(data))).To(BeTrue(), "the files of a key a writer holds")
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(12, 13),
			telem.NewSeriesV[int64](3, 4),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
		Eventually(fs.Exists).WithArguments(dir(data)).Should(BeFalse())
		Expect(stored(db)).To(Equal([]cesium.ChannelKey{index}))
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, index))
		Expect(fr.Get(index).Len()).To(Equal(int64(4)))
	},
		Entry("on the old layout"),
		Entry("on the pointer log", cesium.WithPointerLog()),
	)

	DescribeTable("Should keep the files of a deleted index and its data until their "+
		"writer closes, when the writer has not yet written", func(
		ctx SpecContext,
		opts ...cesium.Option,
	) {
		fs := xfs.NewMem()
		db := mustOpenDBOnFS(ctx, fs, opts...)
		create(ctx, db)
		keys := []cesium.ChannelKey{index, data}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Start:    10 * telem.SecondTS,
		}))
		Expect(db.Delete(keys)).To(Succeed())
		passed(db, fs)
		Expect(fs.Exists(dir(index))).To(BeTrue(), "the files of the writer's clock")
		Expect(fs.Exists(dir(data))).To(BeTrue(), "the files of a key a writer holds")
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesV[int64](1, 2),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
		Eventually(fs.Exists).WithArguments(dir(data)).Should(BeFalse())
		Eventually(fs.Exists).WithArguments(dir(index)).Should(BeFalse())
		Expect(stored(db)).To(BeEmpty())
	},
		Entry("on the old layout"),
		Entry("on the pointer log", cesium.WithPointerLog()),
	)
})
