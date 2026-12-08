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
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the step of a stretch after a break for a gap", func() {
	const index, data cesium.ChannelKey = 1, 2
	keys := []cesium.ChannelKey{index, data}
	var db *cesium.DB
	BeforeEach(func(ctx SpecContext) {
		db = MustOpen(cesium.Open(
			ctx,
			"",
			cesium.WithFS(xfs.NewMem()),
			cesium.WithPointerLog(),
		))
		DeferCleanup(StartRun(db.Run))
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: index, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: index, DataType: telem.Int64T},
		)).To(Succeed())
	})
	// session writes a sample of each key at each of the seconds in one writer, then
	// commits and closes.
	session := func(ctx context.Context, seconds ...int) {
		GinkgoHelper()
		stamps := make([]telem.TimeStamp, len(seconds))
		values := make([]int64, len(seconds))
		for i, s := range seconds {
			stamps[i], values[i] = telem.TimeStamp(s)*telem.SecondTS, int64(s)
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    index,
			Start:    stamps[0],
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
	}
	// alignments returns the alignment of the stamp at each second.
	alignments := func(ctx context.Context) map[int]telem.Alignment {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, index))
		of := make(map[int]telem.Alignment)
		for _, s := range fr.Get(index).Series {
			for i, stamp := range s.Unmarshal[telem.TimeStamp]() {
				of[int(stamp/telem.SecondTS)] = s.Alignment.AddSamples(uint32(i))
			}
		}
		return of
	}

	DescribeTable("Should take a new number for a session more than 3 steps of the "+
		"clock after a session of one stamp that a gap broke off", func(
		ctx SpecContext,
		broken, after int,
	) {
		session(ctx, 10, 11, 12)
		session(ctx, broken)
		session(ctx, after)
		of := alignments(ctx)
		Expect(of[broken].SampleIndex()).To(BeZero())
		Expect(of[broken].DomainIndex()).ToNot(Equal(of[12].DomainIndex()))
		Expect(of[after].SampleIndex()).To(BeZero())
		Expect(of[after].DomainIndex()).ToNot(Equal(of[broken].DomainIndex()))
	},
		Entry("88 steps, then 200 steps", 100, 300),
		Entry("8 steps, then 20 steps", 20, 40),
	)
})
