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
	"math/rand/v2"
	"os"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Check: a read across the Delete of its key and its index", func() {
	var (
		fs        xfs.FS
		db        *cesium.DB
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		fs = xfs.NewMem()
		db = MustOpen(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(log.MinFileSize),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		))
		StartRun(db.Run)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key: idx, IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
	})
	// write writes the samples of seconds to both keys in one writer, so each key gets
	// one segment for each call.
	write := func(ctx context.Context, seconds ...telem.TimeStamp) {
		GinkgoHelper()
		values := make([]int64, len(seconds))
		for i, s := range seconds {
			values[i] = int64(s)
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    seconds[0] * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(seconds...),
			telem.NewSeries(values),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
	}

	DescribeTable("Should finish a read whose bounds cut inside its pointers, and "+
		"unlink the dropped directories after it", func(ctx SpecContext, both bool) {
		write(ctx, 10, 11, 12)
		write(ctx, 20, 21, 22)
		// The bounds cut inside both pointers, so the read finds each cut through the
		// stamps of the index.
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds: telem.TimeRange{
				Start: 11 * telem.SecondTS,
				End:   22 * telem.SecondTS,
			},
			Channels: []cesium.ChannelKey{data},
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		dropped := []cesium.ChannelKey{data}
		if both {
			dropped = keys
		}
		Expect(db.Delete(dropped)).To(Succeed())
		var got []int64
		for iter.Next(cesium.AutoSpan) {
			for _, s := range iter.Value().Get(data).Series {
				for i := range int(s.Len()) {
					got = append(got, s.ValueAt[int64](i))
				}
			}
		}
		Expect(iter.Error()).To(Succeed())
		Expect(got).To(Equal([]int64{11, 12, 20, 21}))
		Expect(iter.Close()).To(Succeed())
		// The unlinks of the read run after it closes. The poll holds only names, so no
		// failure message walks a file that an unlink still closes.
		for _, k := range dropped {
			dir := strconv.Itoa(int(k))
			Eventually(func() ([]string, error) {
				infos, err := fs.List(dir)
				if errors.Is(err, os.ErrNotExist) {
					return nil, nil
				}
				names := make([]string, 0, len(infos))
				for _, info := range infos {
					names = append(names, info.Name())
				}
				return names, err
			}).Should(BeEmpty(), "key %d", k)
		}
	},
		Entry("in a Delete of the key alone", false),
		Entry("in a Delete of the key and its index", true),
	)

	It("Should remove the files of a deleted key while a read that has not loaded is "+
		"open", func(ctx SpecContext) {
		write(ctx, 10, 11, 12)
		iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{idx},
		}))
		Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
		Eventually(fs.Exists).WithArguments(strconv.Itoa(int(data))).Should(BeFalse())
		Expect(iter.SeekFirst()).To(BeTrue())
	})

	It("Should remove the files of a later Delete after a read loads past the Delete "+
		"of its key and its index", func(ctx SpecContext) {
		write(ctx, 10, 11, 12)
		idx2, other := GenerateChannelKey(), GenerateChannelKey()
		others := []cesium.ChannelKey{idx2, other}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx2, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: other, Index: idx2, DataType: telem.Int64T},
		)).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: others,
			Clock:    idx2,
			Start:    10 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(others, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11, 12),
			telem.NewSeriesV[int64](10, 11, 12),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{data},
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(db.Delete(keys)).To(Succeed())
		Eventually(func() []cesium.ChannelKey {
			stored := MustSucceed(db.Keys())
			out := make([]cesium.ChannelKey, len(stored))
			for i, k := range stored {
				out[i] = k.Key
			}
			return out
		}).Should(ConsistOf(idx2, other))
		// The read loads again past the Delete, which drops its clock and leaves it no
		// live key.
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(cesium.AutoSpan)).To(BeTrue())
		Expect(iter.Value().Get(data).Len()).To(BeEquivalentTo(3))
		Expect(iter.Close()).To(Succeed())
		Expect(db.Delete([]cesium.ChannelKey{other})).To(Succeed())
		for _, k := range append(keys, other) {
			Eventually(fs.Exists).
				WithArguments(strconv.Itoa(int(k))).
				Should(BeFalse(), "key %d", k)
		}
	})
})

var _ = Describe("Check: the directory of a key a read holds at its Delete", func() {
	open := func(ctx context.Context, fs xfs.FS) (*cesium.DB, func()) {
		GinkgoHelper()
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(log.MinFileSize),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		))
		return db, StartRun(db.Run)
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
	ch := cesium.Channel{Key: breakData, Index: breakIdx, DataType: telem.Int64T}
	dir := strconv.Itoa(int(breakData))

	// Files go while Run runs, so a read that ends after Run stops leaves its segment
	// file for the next Open to remove.
	DescribeTable("Should remove the directory with its last segment file, refuse a "+
		"channel of the key until then, and leave no key for the next Open", func(
		ctx SpecContext,
		stopFirst bool,
	) {
		fs := xfs.NewMem()
		db, stop := open(ctx, fs)
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: breakIdx, IsIndex: true, DataType: telem.TimestampT},
			ch,
		)).To(Succeed())
		breakWrite(ctx, db, 10, 11, 12)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{breakData},
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(db.Delete([]cesium.ChannelKey{breakData})).To(Succeed())
		Eventually(func() []cesium.ChannelKey { return stored(db) }).
			Should(Equal([]cesium.ChannelKey{breakIdx}))
		Expect(fs.Exists(dir)).To(BeTrue(), "the directory of a segment a read holds")
		Expect(db.CreateChannel(ctx, ch)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"cannot create the channel because its delete has not finished",
			)),
		))
		if stopFirst {
			stop()
			Expect(iter.Close()).To(Succeed())
			Expect(db.Close()).To(Succeed())
		} else {
			Expect(iter.Close()).To(Succeed())
			Eventually(fs.Exists).WithArguments(dir).Should(BeFalse())
			stop()
			Expect(db.Close()).To(Succeed())
		}
		re, stopRe := open(ctx, fs)
		DeferCleanup(func() {
			stopRe()
			Expect(re.Close()).To(Succeed())
		})
		Expect(stored(re)).To(Equal([]cesium.ChannelKey{breakIdx}))
		Eventually(fs.Exists).WithArguments(dir).Should(BeFalse())
		Expect(re.CreateChannel(ctx, ch)).To(Succeed())
		fr := MustSucceed(re.Read(ctx, telem.TimeRangeMax, breakData))
		Expect(fr.Get(breakData).Len()).To(BeZero())
	},
		Entry("when the read ends while Run runs", false),
		Entry("when the read ends after Run stops", true),
	)
})
