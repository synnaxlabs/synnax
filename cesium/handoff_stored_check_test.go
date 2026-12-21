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
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = It(
	"Check: a handoff on the pointer log to a start in another writer's stored data",
	func(ctx SpecContext) {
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
		types := testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)
		write := func(w *cesium.Writer, seconds ...telem.TimeStamp) {
			GinkgoHelper()
			stamps := make([]telem.TimeStamp, len(seconds))
			values := make([]int64, len(seconds))
			for i, s := range seconds {
				stamps[i], values[i] = s*telem.SecondTS, int64(s)
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries(stamps),
				telem.NewSeries(values),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
		}
		open := func(start telem.TimeStamp) cesium.WriterConfig {
			return cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    start * telem.SecondTS,
				Types:    types,
			}
		}
		other := MustSucceed(db.OpenWriter(ctx, open(30)))
		write(other, 30, 31)
		Expect(other.Close(ctx)).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, open(10)))
		write(w, 10, 11, 12)
		// The claims of the next writer would start inside the data of the other
		// writer, so the handoff refuses, and w goes on.
		cfg := open(30)
		cfg.Inheriting = true
		next := MustSucceed(db.OpenWriter(ctx, cfg))
		Expect(db.Handoff(ctx, idx, w, next)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("inside its stored data from 30000000000")),
			MatchError(ContainSubstring("write conflict")),
			Not(beMarked(cesium.ErrHandoffRefused)),
		))
		Expect(next.Close(ctx)).To(Succeed())
		write(w, 13)
		Expect(w.Close(ctx)).To(Succeed())
		got := make([]int64, 0, 6)
		for _, s := range MustSucceed(
			db.Read(ctx, telem.TimeRangeMax, data),
		).Get(data).Series {
			got = append(got, s.Unmarshal[int64]()...)
		}
		Expect(got).To(Equal([]int64{10, 11, 12, 13, 30, 31}))
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	},
)
