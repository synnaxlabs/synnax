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
	"math/rand/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = DescribeTable(
	"Check: a handoff on the pointer log to a start in another writer's stored data",
	func(ctx SpecContext, second telem.TimeStamp, result types.GomegaMatcher,
		want ...int64,
	) {
		const idx, data = cesium.ChannelKey(1), cesium.ChannelKey(2)
		keys := []cesium.ChannelKey{idx, data}
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(xfs.NewMem()),
			cesium.WithRandom(rand.NewPCG(1, 2)),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(minLogFileSize),
		))
		stop := StartRun(db.Run)
		dataTypes := testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)
		write := func(w *cesium.Writer, seconds ...telem.TimeStamp) error {
			stamps := make([]telem.TimeStamp, len(seconds))
			values := make([]int64, len(seconds))
			for i, s := range seconds {
				stamps[i], values[i] = s*telem.SecondTS, int64(s)
			}
			if _, _, err := w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries(stamps),
				telem.NewSeries(values),
			}), nil); err != nil {
				return err
			}
			_, _, err := w.Commit(ctx, nil)
			return err
		}
		open := func(start telem.TimeStamp) cesium.WriterConfig {
			return cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    start * telem.SecondTS,
				Types:    dataTypes,
			}
		}
		other := MustSucceed(db.OpenWriter(ctx, open(30)))
		Expect(write(other, 30, 31)).To(Succeed())
		Expect(other.Close(ctx)).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, open(10)))
		Expect(write(w, 10, 11, 12)).To(Succeed())
		// The claims of the next writer start after the data of the other writer, and
		// each commit checks the stored data.
		cfg := open(30)
		cfg.Inheriting = true
		next := MustSucceed(db.OpenWriter(ctx, cfg))
		Expect(db.Handoff(ctx, idx, w, next)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		err := write(next, second)
		Expect(err).To(result)
		if err == nil {
			Expect(next.Close(ctx)).To(Succeed())
		} else {
			Expect(next.Close(ctx)).To(MatchError(err))
		}
		got := make([]int64, 0, len(want))
		for _, s := range MustSucceed(
			db.Read(ctx, telem.TimeRangeMax, data),
		).Get(data).Series {
			got = append(got, s.Unmarshal[int64]()...)
		}
		Expect(got).To(Equal(want))
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	},
	Entry("refuses the first stored stamp", telem.TimeStamp(30), SatisfyAll(
		MatchError(validate.ErrValidation),
		MatchError(ContainSubstring("its stored data from 30000000000")),
		MatchError(ContainSubstring("write conflict")),
	),
		int64(10), int64(11), int64(12), int64(30), int64(31)),
	Entry("refuses the last stored stamp", telem.TimeStamp(31), SatisfyAll(
		MatchError(validate.ErrValidation),
		MatchError(ContainSubstring("its stored data from 30000000000")),
		MatchError(ContainSubstring("write conflict")),
	),
		int64(10), int64(11), int64(12), int64(30), int64(31)),
	Entry("stores a sample after the stored data", telem.TimeStamp(32), Succeed(),
		int64(10), int64(11), int64(12), int64(30), int64(31), int64(32)),
	Entry("stores a sample before the stored data", telem.TimeStamp(13), Succeed(),
		int64(10), int64(11), int64(12), int64(13), int64(30), int64(31)),
)
