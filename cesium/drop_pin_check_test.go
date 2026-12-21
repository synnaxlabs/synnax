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
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a read across the Delete of its key and its index", func() {
	var (
		fs        xfs.FS
		db        *cesium.DB
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
		types     map[cesium.ChannelKey]telem.DataType
	)
	// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
	BeforeEach(func() { DeferCleanup(func() { fs, db = nil, nil }) })
	BeforeEach(func(ctx SpecContext) {
		fs = xfs.NewMem()
		db = MustOpenContext(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithRandom(rand.NewPCG(1, 2)),
			// A chunk of a fixed span holds two samples of one key.
			cesium.WithChunkSize(2),
		))
		StartRun(db.Run)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, data}
		types = testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)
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
			Types:    types,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(seconds...),
			telem.NewSeries(values),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}

	DescribeTable(
		"Should finish a call whose bounds cut inside its pointers, fail the "+
			"next call, and unlink the dropped directories while the read stays open",
		func(
			ctx SpecContext,
			both bool,
		) {
			write(ctx, 10, 11, 12)
			write(ctx, 20, 21, 22)
			// The bounds cut inside both pointers, so the read finds each cut through
			// the stamps of the index.
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds: telem.TimeRange{
					Start: 11 * telem.SecondTS,
					End:   22 * telem.SecondTS,
				},
				Channels: []cesium.ChannelKey{data},
			}))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			dropped := []cesium.ChannelKey{data}
			if both {
				dropped = keys
			}
			// The Delete comes after the first chunk, so the call reads the second
			// pointer from its last load.
			var got []int64
			Expect(iter.NextChunks(ctx, 20*telem.Second, func(fr cesium.Frame) error {
				for _, s := range fr.Get(data).Series {
					got = append(got, s.Unmarshal[int64]()...)
				}
				if len(got) == 2 {
					Expect(db.Delete(dropped)).To(Succeed())
				}
				return nil
			})).To(BeTrue())
			Expect(got).To(Equal([]int64{11, 12, 20, 21}))
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeFalse())
			Expect(iter.Error()).To(SatisfyAll(
				MatchError(cesium.ErrChannelNotFound),
				MatchError(ContainSubstring(strconv.Itoa(int(data)))),
			))
			// The poll holds only names, so no failure message walks a file that an
			// unlink still closes.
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
			Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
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
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
	})

	It("Should remove the files of a later Delete while a read that the Delete of its "+
		"key and its index failed stays open", func(ctx SpecContext) {
		write(ctx, 10, 11, 12)
		idx2, other := GenerateChannelKey(), GenerateChannelKey()
		others := []cesium.ChannelKey{idx2, other}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: others,
			Clock:    idx2,
			Start:    10 * telem.SecondTS,
			Types: testutil.Types(
				testutil.Channel{Key: idx2, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: other, Index: idx2, DataType: telem.Int64T},
			),
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(others, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11, 12),
			telem.NewSeriesV[int64](10, 11, 12),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{data},
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(db.Delete(keys)).To(Succeed())
		Eventually(func() []cesium.ChannelKey {
			stored := MustSucceed(db.Keys())
			out := make([]cesium.ChannelKey, len(stored))
			for i, k := range stored {
				out[i] = k.Key
			}
			return out
		}).Should(ConsistOf(idx2, other))
		Expect(iter.SeekFirst(ctx)).To(BeFalse())
		Expect(iter.Error()).To(SatisfyAll(
			MatchError(cesium.ErrChannelNotFound),
			MatchError(ContainSubstring(strconv.Itoa(int(data)))),
		))
		Expect(db.Delete([]cesium.ChannelKey{other})).To(Succeed())
		for _, k := range append(keys, other) {
			Eventually(fs.Exists).
				WithArguments(strconv.Itoa(int(k))).
				Should(BeFalse(), "key %d", k)
		}
		Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
	})
})

var _ = Describe("Check: the directory of a key a read holds at its Delete", func() {
	open := func(ctx context.Context, fs xfs.FS) (*cesium.DB, func()) {
		GinkgoHelper()
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(minLogFileSize),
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
	// openData opens a writer on breakData and closes it.
	openData := func(ctx context.Context, db *cesium.DB) error {
		w, err := db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{breakIdx, breakData},
			Clock:    breakIdx,
			Start:    100 * telem.SecondTS,
			Types: testutil.Types(
				testutil.Channel{
					Key:      breakIdx,
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				testutil.Channel{
					Key:      breakData,
					Index:    breakIdx,
					DataType: telem.Int64T,
				},
			),
		})
		if err != nil {
			return err
		}
		return w.Close(ctx)
	}
	dir := strconv.Itoa(int(breakData))

	// A call holds the segment file only until it ends, and Run waits for each call,
	// so the directory goes while Run runs, also when the read closes after Run stops.
	DescribeTable("Should remove the directory once the call that holds its last "+
		"segment file ends, refuse a channel of the key until then, fail each later "+
		"call of the read, and leave no key for the next Open", func(
		ctx SpecContext,
		stopFirst bool,
	) {
		fs := xfs.NewMem()
		db, stop := open(ctx, fs)
		breakWrite(ctx, db, 10, 11, 12)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{breakData},
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.NextChunks(ctx, cesium.AutoSpan, func(cesium.Frame) error {
			Expect(db.Delete([]cesium.ChannelKey{breakData})).To(Succeed())
			Expect(db.WaitRemoved(ctx, []cesium.ChannelKey{breakData})).To(Succeed())
			Expect(db.Keys()).To(ConsistOf(
				SatisfyAll(HaveField("Key", breakIdx), HaveField("Deleted", false)),
				cesium.StoredKey{Key: breakData, Deleted: true},
			))
			Expect(
				fs.Exists(dir),
			).To(BeTrue(), "the directory of a segment a call holds")
			Expect(openData(ctx, db)).To(MatchError(cesium.ErrChannelNotFound))
			return nil
		})).To(BeTrue())
		Eventually(fs.Exists).WithArguments(dir).Should(BeFalse())
		Expect(iter.SeekFirst(ctx)).To(BeFalse())
		Expect(iter.Error()).To(SatisfyAll(
			MatchError(cesium.ErrChannelNotFound),
			MatchError(ContainSubstring(dir)),
		))
		if stopFirst {
			stop()
			Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
			Expect(db.Close(ctx)).To(Succeed())
		} else {
			Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		}
		re, stopRe := open(ctx, fs)
		DeferCleanup(func(ctx SpecContext) {
			stopRe()
			Expect(re.Close(ctx)).To(Succeed())
		})
		Expect(stored(re)).To(Equal([]cesium.ChannelKey{breakIdx}))
		Eventually(fs.Exists).WithArguments(dir).Should(BeFalse())
		Eventually(openData).WithArguments(ctx, re).Should(Succeed())
		fr := MustSucceed(re.Read(ctx, telem.TimeRangeMax, breakData))
		Expect(fr.Get(breakData).Len()).To(BeZero())
	},
		Entry("when the read closes while Run runs", false),
		Entry("when the read closes after Run stops", true),
	)
})
