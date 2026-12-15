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
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	gapIndex cesium.ChannelKey = 1
	gapData  cesium.ChannelKey = 2
)

func gapDB(ctx context.Context, sizeCap telem.Size) *cesium.DB {
	GinkgoHelper()
	db := MustSucceed(cesium.Open(
		ctx,
		"",
		cesium.WithFS(MustSucceed(fault.New(fault.Config{}))),
		cesium.WithFileSizeCap(sizeCap),
		cesium.WithPointerLog(),
	))
	stop := StartRun(db.Run)
	DeferCleanup(func() {
		stop()
		Expect(db.Close()).To(Succeed())
	})
	Expect(db.CreateChannel(
		ctx,
		cesium.Channel{Key: gapIndex, IsIndex: true, DataType: telem.TimestampT},
		cesium.Channel{Key: gapData, Index: gapIndex, DataType: telem.Float64T},
	)).To(Succeed())
	return db
}

// gapWriter opens a writer of the clock and its data from second start on.
func gapWriter(
	ctx context.Context,
	db *cesium.DB,
	start int,
	bounded bool,
) (*cesium.Writer, error) {
	return db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: []cesium.ChannelKey{gapIndex, gapData},
		Clock:    gapIndex,
		Start:    telem.TimeStamp(start) * telem.SecondTS,
		Bounded:  bounded,
	})
}

// gapCommit writes and commits n samples of w from second start on, each with its
// second as its value.
func gapCommit(ctx context.Context, w *cesium.Writer, start, n int) error {
	stamps, values := make([]telem.TimeStamp, n), make([]float64, n)
	for i := range n {
		stamps[i] = telem.TimeStamp(start+i) * telem.SecondTS
		values[i] = float64(start + i)
	}
	if _, _, err := w.Write(ctx, telem.MultiFrame(
		[]cesium.ChannelKey{gapIndex, gapData},
		[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
	), nil); err != nil {
		return err
	}
	_, _, err := w.Commit(ctx, nil)
	return err
}

// gapSeconds returns the seconds from start up to end.
func gapSeconds(start, end int) []float64 {
	out := make([]float64, 0, end-start)
	for s := start; s < end; s++ {
		out = append(out, float64(s))
	}
	return out
}

// gapRead returns the data of all time.
func gapRead(ctx context.Context, db *cesium.DB) ([]float64, error) {
	fr, err := db.Read(ctx, telem.TimeRangeMax, gapData)
	if err != nil {
		return nil, err
	}
	var out []float64
	for _, s := range fr.Get(gapData).Series {
		out = append(out, s.Unmarshal[float64]()...)
	}
	return out, nil
}

var _ = Describe("Check: a writer of a clock whose commits leave a gap that another "+
	"writer fills", func() {
	conflict := ContainSubstring("write overlaps with existing data")

	DescribeTable("Should refuse a commit past the stamps of the other writer, or "+
		"keep a read of all the data",
		func(ctx SpecContext, sizeCap telem.Size, bounded, deleted bool) {
			db := gapDB(ctx, sizeCap)
			other := MustSucceed(gapWriter(ctx, db, 692, false))
			Expect(gapCommit(ctx, other, 692, 3)).To(Succeed())
			Expect(other.Close()).To(Succeed())
			want := gapSeconds(692, 695)
			if deleted {
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{gapData},
					telem.NewRangeSeconds(692, 695),
				)).To(Succeed())
				want = nil
			}
			w := MustSucceed(gapWriter(ctx, db, 679, bounded))
			Expect(gapCommit(ctx, w, 679, 1)).To(Succeed())
			Expect(gapCommit(ctx, w, 680, 2)).To(Succeed())
			Expect(gapCommit(ctx, w, 685, 4)).To(Succeed())
			want = append(
				gapSeconds(679, 682),
				append(gapSeconds(685, 689), want...)...,
			)
			// A writer that fails a commit gives the same error at its close.
			if err := gapCommit(ctx, w, 699, 2); err == nil {
				want = append(want, 699, 700)
				Expect(w.Close()).To(Succeed())
			} else {
				Expect(err).To(MatchError(conflict))
				Expect(w.Close()).To(MatchError(conflict))
			}
			Expect(gapRead(ctx, db)).To(Equal(want))
		},
		Entry("in files of 1 byte, the data of the other writer deleted",
			telem.Size(1), false, true),
		Entry("in files of 1 byte, a bounded writer, the data of the other deleted",
			telem.Size(1), true, true),
		Entry("in files of 600 bytes, a bounded writer, the data of the other deleted",
			telem.Size(600), true, true),
		Entry("in one file, a bounded writer, the data of the other deleted",
			telem.Size(0), true, true),
		Entry("in files of 1 byte, a bounded writer, the data of the other kept",
			telem.Size(1), true, false),
	)

	DescribeTable(
		"Should refuse the other writer, or keep a read of all the data after "+
			"a delete of its data",
		func(ctx SpecContext, sizeCap telem.Size, bounded bool) {
			db := gapDB(ctx, sizeCap)
			w := MustSucceed(gapWriter(ctx, db, 367, bounded))
			Expect(gapCommit(ctx, w, 367, 10)).To(Succeed())
			Expect(gapCommit(ctx, w, 465, 5)).To(Succeed())
			Expect(w.Close()).To(Succeed())
			if other, err := gapWriter(ctx, db, 403, false); err != nil {
				Expect(err).To(MatchError(conflict))
			} else if err = gapCommit(ctx, other, 403, 4); err != nil {
				Expect(err).To(MatchError(conflict))
				Expect(other.Close()).To(MatchError(conflict))
			} else {
				Expect(other.Close()).To(Succeed())
			}
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{gapData},
				telem.NewRangeSeconds(382, 433),
			)).To(Succeed())
			Expect(gapRead(ctx, db)).To(Equal(
				append(gapSeconds(367, 377), gapSeconds(465, 470)...),
			))
		},
		Entry("in files of 1 byte", telem.Size(1), false),
		Entry("in files of 1 byte, a bounded writer", telem.Size(1), true),
		Entry("in files of 600 bytes", telem.Size(600), false),
		Entry("in one file", telem.Size(0), false),
	)
})
