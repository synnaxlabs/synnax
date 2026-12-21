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
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a Delete of a channel that an open writer uses", func() {
	const index, data, free cesium.ChannelKey = 1, 2, 5
	dir := func(key cesium.ChannelKey) string { return strconv.Itoa(int(key)) }
	types := testutil.Types(
		testutil.Channel{Key: index, IsIndex: true, DataType: telem.TimestampT},
		testutil.Channel{Key: data, Index: index, DataType: telem.Int64T},
	)
	create := func(ctx context.Context, db *cesium.DB) {
		GinkgoHelper()
		Expect(write(
			ctx,
			db,
			telem.SecondTS,
			telem.UnaryFrame(free, telem.NewSeriesSecondsTSV(1)),
			testutil.Channel{Key: free, IsIndex: true, DataType: telem.TimestampT},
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
			Clock:    index,
			Start:    10 * telem.SecondTS,
			Types:    types,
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
		Expect(w.Close(ctx)).To(Succeed())
		Eventually(fs.Exists).WithArguments(dir(data)).Should(BeFalse())
		// Keys lists a deleted key until its removal ends, after its directory goes.
		Eventually(func() []cesium.ChannelKey { return stored(db) }).
			Should(Equal([]cesium.ChannelKey{index}))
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
			Clock:    index,
			Start:    10 * telem.SecondTS,
			Types:    types,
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
		Expect(w.Close(ctx)).To(Succeed())
		Eventually(fs.Exists).WithArguments(dir(data)).Should(BeFalse())
		Eventually(fs.Exists).WithArguments(dir(index)).Should(BeFalse())
		Eventually(func() []cesium.ChannelKey { return stored(db) }).Should(BeEmpty())
	},
		Entry("on the old layout"),
		Entry("on the pointer log", cesium.WithPointerLog()),
	)

	DescribeTable("Should refuse a new writer and a read of a deleted channel at once "+
		"while its writer stays open", func(ctx SpecContext, opts ...cesium.Option) {
		fs := xfs.NewMem()
		db := mustOpenDBOnFS(ctx, fs, opts...)
		create(ctx, db)
		keys := []cesium.ChannelKey{index, data}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    index,
			Start:    10 * telem.SecondTS,
			Types:    types,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesV[int64](1, 2),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
		passed(db, fs)
		Expect(fs.Exists(dir(data))).To(BeTrue(), "the files of a key a writer holds")
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{data},
			Clock:    index,
			Start:    20 * telem.SecondTS,
			Types:    types,
		})).Error().To(MatchError(cesium.ErrChannelNotFound))
		Expect(db.Read(ctx, telem.TimeRangeMax, data)).Error().
			To(MatchError(cesium.ErrChannelNotFound))
		Expect(w.Close(ctx)).To(Succeed())
		Eventually(fs.Exists).WithArguments(dir(data)).Should(BeFalse())
	},
		Entry("on the old layout"),
		Entry("on the pointer log", cesium.WithPointerLog()),
	)

	DescribeTable(
		"Should remove the files of a deleted channel at the next Open after "+
			"a crash before its writer closes",
		func(
			ctx SpecContext,
			crash fault.CrashConfig,
			opts ...cesium.Option,
		) {
			disk := MustSucceed(fault.New(fault.Config{}))
			db := mustOpenDBOnFS(ctx, disk, opts...)
			create(ctx, db)
			keys := []cesium.ChannelKey{index, data}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    index,
				Start:    10 * telem.SecondTS,
				Types:    types,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11),
				telem.NewSeriesV[int64](1, 2),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
			passed(db, disk)
			Expect(
				disk.Exists(dir(data)),
			).To(BeTrue(), "the files of a key a writer holds")
			image := MustSucceed(disk.Crash(crash))
			Expect(w.Close(ctx)).To(Succeed())
			re := mustOpenDBOnFS(ctx, image, opts...)
			Expect(re.Keys()).ToNot(ContainElement(SatisfyAll(
				HaveField("Key", data),
				HaveField("Deleted", false),
			)))
			Eventually(image.Exists).WithArguments(dir(data)).Should(BeFalse())
			Eventually(func() []cesium.ChannelKey { return stored(re) }).
				Should(Equal([]cesium.ChannelKey{index}))
		},
		Entry("that keeps nothing unsynced, on the old layout", fault.CrashConfig{}),
		Entry(
			"that keeps nothing unsynced, on the pointer log",
			fault.CrashConfig{},
			cesium.WithPointerLog(),
		),
		Entry(
			"that keeps all of it, on the old layout",
			fault.CrashConfig{EntrySurvivalRate: 1, DataSurvivalRate: 1},
		),
		Entry(
			"that keeps all of it, on the pointer log",
			fault.CrashConfig{EntrySurvivalRate: 1, DataSurvivalRate: 1},
			cesium.WithPointerLog(),
		),
	)
	DescribeTable("Should keep the committed samples of the index of a deleted channel "+
		"after a crash before its writer closes", func(
		ctx SpecContext,
		opts ...cesium.Option,
	) {
		disk := MustSucceed(fault.New(fault.Config{}))
		db := mustOpenDBOnFS(ctx, disk, opts...)
		create(ctx, db)
		keys := []cesium.ChannelKey{index, data}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    index,
			Start:    10 * telem.SecondTS,
			Types:    types,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesV[int64](1, 2),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
		passed(db, disk)
		image := MustSucceed(disk.Crash(
			fault.CrashConfig{EntrySurvivalRate: 1, DataSurvivalRate: 1},
		))
		Expect(w.Close(ctx)).To(Succeed())
		re := mustOpenDBOnFS(ctx, image, opts...)
		fr := MustSucceed(re.Read(ctx, telem.TimeRangeMax, index))
		Expect(fr.Get(index).Len()).To(Equal(int64(2)))
	},
		Entry("on the old layout"),
		Entry("on the pointer log", cesium.WithPointerLog()),
	)

	DescribeTable("Should keep the committed samples of a writer that a deleted "+
		"channel accepts while its old writer stays open", func(
		ctx SpecContext,
		opts ...cesium.Option,
	) {
		fs := xfs.NewMem()
		db := mustOpenDBOnFS(ctx, fs, opts...)
		create(ctx, db)
		keys := []cesium.ChannelKey{index, data}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    index,
			Start:    10 * telem.SecondTS,
			Types:    types,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesV[int64](1, 2),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
		passed(db, fs)
		next := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    index,
			Start:    20 * telem.SecondTS,
			Types:    types,
		}))
		MustSucceed2(next.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(20, 21),
			telem.NewSeriesV[int64](5, 6),
		}), nil))
		MustSucceed2(next.Commit(ctx, nil))
		Expect(next.Close(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		passed(db, fs)
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
		var got []int64
		for _, s := range fr.Get(data).Series {
			got = append(got, s.Unmarshal[int64]()...)
		}
		Expect(got).To(Equal([]int64{5, 6}))
	},
		Entry("on the old layout"),
		Entry("on the pointer log", cesium.WithPointerLog()),
	)
})
