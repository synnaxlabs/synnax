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
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Pointer log delete check", func() {
	var (
		fs        xfs.FS
		db        *cesium.DB
		stop      func()
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
	)
	// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
	BeforeEach(func() { DeferCleanup(func() { fs, db, stop = nil, nil, nil }) })
	open := func(ctx context.Context) {
		GinkgoHelper()
		db = MustOpenContext(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		))
		stop = StartRun(db.Run)
	}
	BeforeEach(func(ctx SpecContext) {
		fs = xfs.NewMem()
		open(ctx)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, data}
	})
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
			Types: testutil.Types(
				testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			),
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(seconds...),
			telem.NewSeries(values),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	segments := func(key cesium.ChannelKey) int {
		GinkgoHelper()
		n := 0
		for _, info := range MustSucceed(fs.List(strconv.Itoa(int(key)))) {
			if strings.HasSuffix(info.Name(), ".seg") {
				n++
			}
		}
		return n
	}

	It("Should unlink a segment that a delete empties once a switch seals it", func(
		ctx SpecContext,
	) {
		write(ctx, 10, 11, 12)
		Expect(db.DeleteTimeRange(ctx, keys, nil, telem.TimeRange{
			Start: 10 * telem.SecondTS,
			End:   13 * telem.SecondTS,
		})).To(Succeed())
		// The switch to log 2 seals every open segment that no writer holds.
		switchLog(ctx, db, fs, GenerateChannelKey(), minLogFileSize)
		// The close of a writer takes the segments that left the state, and each is
		// unlinked once the log covers the record that took it out.
		write(ctx, 20, 21)
		for _, k := range keys {
			Eventually(func() int { return segments(k) }).
				Should(Equal(1), "segment files of key %d", k)
		}
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx)
		for _, k := range keys {
			Expect(segments(k)).To(Equal(1), "segment files of key %d after a "+
				"reopen", k)
		}
	})
})
