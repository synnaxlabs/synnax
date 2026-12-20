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
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: placement of samples written before their stamps", func() {
	const sequences = 300
	entries := make([]TableEntry, 0, sequences)
	for sequence := range uint64(sequences) {
		entries = append(entries, Entry(fmt.Sprintf("sequence %d", sequence), sequence))
	}
	DescribeTable(
		"Should store each sample at its own stamp, or count it in an error",
		func(ctx SpecContext, sequence uint64) {
			rng := rand.New(rand.NewPCG(sequence, 6918))
			var (
				mu      sync.Mutex
				reports []error
				steps   []string
			)
			db := mustOpenDBOnFS(
				ctx,
				xfs.NewMem(),
				cesium.WithPointerLog(),
				cesium.WithErrorHandler(func(err error) {
					mu.Lock()
					defer mu.Unlock()
					reports = append(reports, err)
				}),
			)
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
			// Each sample holds its own stamp, so a read shows where it landed.
			n := 10 + rng.IntN(50)
			stamps := make([]telem.TimeStamp, n)
			at := 10 * telem.SecondTS
			for i := range n {
				at += telem.TimeStamp(1+rng.IntN(3)) * telem.SecondTS
				stamps[i] = at
			}
			var iw *cesium.Writer
			dw := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Groups: []cesium.Group{{
					Index: idx,
					Keys:  []cesium.ChannelKey{data},
					SyncClock: func(ctx context.Context) error {
						if iw == nil {
							return nil
						}
						return iw.Sync(ctx)
					},
				}},
				Start: stamps[0],
			}))
			dropped := 0
			count := func(what string, err error) {
				GinkgoHelper()
				if err == nil {
					return
				}
				Expect(err).To(MatchError(cesium.ErrSamplesDropped), what)
				dropped += droppedCounts(err)[data]
			}
			batch := func(from int) int { return min(from+1+rng.IntN(6), n) }
			dataNext, stampNext := 0, 0
			for dataNext < n || stampNext < n {
				switch r := rng.IntN(10); {
				case r < 4 && dataNext < n:
					to := batch(dataNext)
					values := make([]int64, 0, to-dataNext)
					for _, s := range stamps[dataNext:to] {
						values = append(values, int64(s))
					}
					steps = append(steps, fmt.Sprintf("data %d-%d", dataNext, to))
					_, _, err := dw.Write(
						ctx, telem.UnaryFrame(data, telem.NewSeriesV(values...)), nil,
					)
					count("data write", err)
					dataNext = to
				case r < 8 && stampNext < n:
					if iw == nil {
						steps = append(steps, "open clock")
						iw = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Start:    stamps[0],
							Channels: []cesium.ChannelKey{idx},
							Clock:    idx,
						}))
					}
					to := batch(stampNext)
					steps = append(steps, fmt.Sprintf("stamps %d-%d", stampNext, to))
					MustSucceed2(iw.Write(ctx, telem.UnaryFrame(
						idx,
						telem.NewSeriesV(stamps[stampNext:to]...),
					), nil))
					stampNext = to
				case r == 8:
					steps = append(steps, "data commit")
					_, _, err := dw.Commit(ctx, nil)
					count("data commit", err)
				case r == 9 && iw != nil:
					steps = append(steps, "clock commit")
					MustSucceed2(iw.Commit(ctx, nil))
				}
			}
			_, _, err := dw.Commit(ctx, nil)
			count("last data commit", err)
			if rng.IntN(2) == 0 {
				steps = append(steps, "data close first")
				count("data close", dw.Close(ctx))
				MustSucceed2(iw.Commit(ctx, nil))
				Expect(iw.Close(ctx)).To(Succeed())
			} else {
				steps = append(steps, "clock close first")
				MustSucceed2(iw.Commit(ctx, nil))
				Expect(iw.Close(ctx)).To(Succeed())
				count("data close", dw.Close(ctx))
			}
			stored := 0
			var wrong []string
			for i, s := range stamps {
				fr := MustSucceed(db.Read(ctx, s.SpanRange(telem.Second), data))
				var got []int64
				for _, sr := range fr.Get(data).Series {
					got = append(got, sr.Unmarshal[int64]()...)
				}
				stored += len(got)
				if len(got) > 1 || (len(got) == 1 && got[0] != int64(s)) {
					wrong = append(wrong, fmt.Sprintf(
						"stamp %d (%v) holds %v", i, s, got,
					))
				}
			}
			var all int
			for _, sr := range MustSucceed(
				db.Read(ctx, telem.TimeRangeMax, data),
			).Get(data).Series {
				all += int(sr.Len())
			}
			mu.Lock()
			defer mu.Unlock()
			GinkgoWriter.Printf(
				"RESULT sequence=%d samples=%d stored=%d dropped=%d reports=%d wrong=%d "+
					"steps=[%s]\n",
				sequence, n, stored, dropped, len(reports), len(wrong),
				strings.Join(steps, ", "),
			)
			Expect(wrong).To(BeEmpty())
			Expect(all).To(Equal(stored))
			Expect(stored + dropped).To(Equal(n))
			Expect(reports).To(BeEmpty())
		},
		entries,
	)
})
