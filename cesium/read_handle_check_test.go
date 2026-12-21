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
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the read handles of a deleted key", func() {
	It("Should close the read handles of each segment of the key by Close",
		func(ctx SpecContext) {
			faulty := fstestutil.WrapFaultyFS(xfs.NewMem())
			// A file size cap of one byte puts the samples of each writer in a segment
			// of their own.
			db := MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(faulty),
				cesium.WithPointerLog(),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithRandom(rand.NewPCG(1, 2)),
				cesium.WithFileSizeCap(1),
			))
			stop := StartRun(db.Run)
			breakWrite(ctx, db, 10, 11)
			breakWrite(ctx, db, 20, 21)
			Expect(breakSegments(faulty)).To(HaveLen(2))
			// The read opens a handle of each segment.
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, breakData))
			Expect(fr.Get(breakData).Len()).To(Equal(int64(4)))
			Expect(db.Delete([]cesium.ChannelKey{breakData})).To(Succeed())
			// Commits of the index make the log cover the Delete, so the engine
			// removes each segment of the key.
			for s := telem.TimeStamp(30); s < 34; s++ {
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{breakIdx},
					Clock:    breakIdx,
					Start:    s * telem.SecondTS,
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
				}))
				MustSucceed2(w.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{breakIdx},
					[]telem.Series{telem.NewSeriesSecondsTSV(s)},
				), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
			}
			Eventually(faulty.Exists).
				WithArguments(strconv.Itoa(int(breakData))).
				Should(BeFalse())
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			Expect(faulty.OpenFiles()).To(BeZero())
		})
})
