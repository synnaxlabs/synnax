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
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a read that seeks while a delete buries its segments", func() {
	It("Should unlink each buried segment once the read seeks past its use", func(
		ctx SpecContext,
	) {
		fs := xfs.NewMem()
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithFileSizeCap(64*telem.Byte),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		))
		stop := StartRun(db.Run)
		defer func() {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		}()
		idx, data := cesium.ChannelKey(1), cesium.ChannelKey(2)
		keys := []cesium.ChannelKey{idx, data}
		types := testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)
		segments := func() int {
			GinkgoHelper()
			n := 0
			for _, e := range MustSucceed(fs.List("2")) {
				if strings.HasSuffix(e.Name(), ".seg") {
					n++
				}
			}
			return n
		}
		// Each commit of 8 samples fills the 64-byte cap, so each seals a segment of
		// its own, and the delete buries all of them in one publish of the state.
		const commits, per = 100, 8
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    1,
			Types:    types,
		}))
		stamps := make([]telem.TimeStamp, per)
		values := make([]int64, per)
		for c := range commits {
			for j := range per {
				stamps[j] = telem.TimeStamp(c*per + j + 1)
				values[j] = int64(c*per + j)
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries(stamps),
				telem.NewSeries(values),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
		}
		Expect(w.Close(ctx)).To(Succeed())
		Expect(segments()).To(BeNumerically(">=", commits))
		iters := make([]*cesium.Iterator, 4)
		defer func() {
			for _, iter := range iters {
				if iter != nil {
					Expect(iter.Close()).To(Succeed())
				}
			}
		}()
		for i := range iters {
			iters[i] = MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{data},
			}))
			Expect(iters[i].SeekFirst(ctx)).To(BeTrue())
		}
		// Each read seeks in a loop until it sees the delete, so a seek of one read
		// likely lands in the publish that buries the segments, and loads after it.
		seen := make([]chan struct{}, len(iters))
		for i, iter := range iters {
			seen[i] = make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(seen[i])
				for iter.SeekFirst(ctx) {
				}
			}()
		}
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{data}, nil, telem.TimeRange{
			Start: 0,
			End:   telem.TimeStamp(commits*per + 1),
		})).To(Succeed())
		for _, s := range seen {
			Eventually(s).WithTimeout(10 * time.Second).Should(BeClosed())
		}
		Eventually(func(g Gomega) int {
			for _, iter := range iters {
				g.Expect(iter.SeekFirst(ctx)).To(BeFalse())
			}
			return segments()
		}).WithTimeout(10 * time.Second).Should(BeZero())
		for _, iter := range iters {
			Expect(iter.Error()).To(Succeed())
		}
	})
})
