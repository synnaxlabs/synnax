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
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// stringDB is an in-memory DB with an index channel idx, and an int64 channel num and
// a string channel str on idx.
type stringDB struct {
	db             *cesium.DB
	idx, num, str  cesium.ChannelKey
	keys, readKeys []cesium.ChannelKey
	types          map[cesium.ChannelKey]telem.DataType
}

func openStringDB(ctx context.Context) *stringDB {
	GinkgoHelper()
	s := &stringDB{db: mustOpenDBOnFS(ctx, xfs.NewMem())}
	s.idx, s.num, s.str = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
	s.keys = []cesium.ChannelKey{s.idx, s.num, s.str}
	s.readKeys = []cesium.ChannelKey{s.num, s.str}
	s.types = testutil.Types(
		testutil.Channel{Key: s.idx, IsIndex: true, DataType: telem.TimestampT},
		testutil.Channel{Key: s.num, Index: s.idx, DataType: telem.Int64T},
		testutil.Channel{Key: s.str, Index: s.idx, DataType: telem.StringT},
	)
	return s
}

// write writes the samples from to to in one writer, in commits of per samples. The
// sample at second n holds the values that sample returns for n.
func (s *stringDB) write(
	ctx context.Context,
	from, to, per int,
	sample func(n int) (int64, string),
) {
	GinkgoHelper()
	w := MustSucceed(s.db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: s.keys,
		Clock:    s.idx,
		Start:    telem.TimeStamp(from) * telem.SecondTS,
		Types:    s.types,
	}))
	for start := from; start <= to; start += per {
		var (
			stamps []telem.TimeStamp
			nums   []int64
			strs   []string
		)
		for n := start; n < start+per && n <= to; n++ {
			num, str := sample(n)
			stamps = append(stamps, telem.TimeStamp(n))
			nums, strs = append(nums, num), append(strs, str)
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(s.keys, []telem.Series{
			telem.NewSeriesSecondsTSV(stamps...),
			telem.NewSeries(nums),
			telem.NewSeries(strs),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
	}
	Expect(w.Close(ctx)).To(Succeed())
}

// samples returns the numbers and the strings of a frame of num and str.
func (s *stringDB) samples(fr cesium.Frame) ([]int64, []string) {
	nums := make([]int64, 0, fr.Get(s.num).Len())
	strs := make([]string, 0, fr.Get(s.str).Len())
	for _, sr := range fr.Get(s.num).Series {
		nums = append(nums, sr.Unmarshal[int64]()...)
	}
	for _, sr := range fr.Get(s.str).Series {
		for j := range int(sr.Len()) {
			strs = append(strs, string(sr.At(j)))
		}
	}
	return nums, strs
}

// read reads the numbers and the strings of all time.
func (s *stringDB) read(ctx context.Context) ([]int64, []string) {
	GinkgoHelper()
	return s.samples(MustSucceed(s.db.Read(ctx, telem.TimeRangeMax, s.readKeys...)))
}

// readIter reads the numbers and the strings of iter from its first sample to its
// last.
func (s *stringDB) readIter(
	ctx context.Context,
	iter *cesium.Iterator,
) ([]int64, []string) {
	var (
		nums []int64
		strs []string
	)
	for ok := iter.SeekFirst(ctx); ok; ok = iter.Next(ctx, cesium.AutoSpan) {
		ns, ss := s.samples(iter.Value())
		nums, strs = append(nums, ns...), append(strs, ss...)
	}
	return nums, strs
}
