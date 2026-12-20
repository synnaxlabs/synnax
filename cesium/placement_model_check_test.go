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
	"slices"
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
			// Two or three data keys, each with its own write order: a writer of one
			// key can hide a fault in how the writer places the keys after the first.
			idx := GenerateChannelKey()
			keys := make([]cesium.ChannelKey, 2+rng.IntN(2))
			channels := []cesium.Channel{
				{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			}
			for k := range keys {
				keys[k] = GenerateChannelKey()
				channels = append(
					channels,
					cesium.Channel{Key: keys[k], Index: idx, DataType: telem.Int64T},
				)
			}
			Expect(db.CreateChannel(ctx, channels...)).To(Succeed())
			// Sample i of key k holds stamp i plus k, so a read shows where it landed.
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
					Keys:  keys,
					SyncClock: func(ctx context.Context) error {
						if iw == nil {
							return nil
						}
						return iw.Sync(ctx)
					},
				}},
				Start: stamps[0],
			}))
			dropped := map[cesium.ChannelKey]int{}
			count := func(what string, err error) {
				GinkgoHelper()
				if err == nil {
					return
				}
				Expect(err).To(MatchError(cesium.ErrSamplesDropped), what)
				for key, c := range droppedCounts(err) {
					dropped[key] += c
				}
			}
			batch := func(from int) int { return min(from+1+rng.IntN(6), n) }
			dataNext, stampNext := make([]int, len(keys)), 0
			dataLeft := func() bool {
				return slices.ContainsFunc(dataNext, func(d int) bool { return d < n })
			}
			for dataLeft() || stampNext < n {
				switch r := rng.IntN(10); {
				case r < 4 && dataLeft():
					var (
						frKeys []cesium.ChannelKey
						series []telem.Series
						names  []string
					)
					for k, key := range keys {
						if dataNext[k] == n || rng.IntN(3) == 0 {
							continue
						}
						to := batch(dataNext[k])
						values := make([]int64, 0, to-dataNext[k])
						for _, s := range stamps[dataNext[k]:to] {
							values = append(values, int64(s)+int64(k))
						}
						frKeys = append(frKeys, key)
						series = append(series, telem.NewSeriesV(values...))
						names = append(names, fmt.Sprintf("%d:%d-%d", k, dataNext[k], to))
						dataNext[k] = to
					}
					if len(frKeys) == 0 {
						continue
					}
					steps = append(steps, "data "+strings.Join(names, " "))
					_, _, err := dw.Write(ctx, telem.MultiFrame(frKeys, series), nil)
					count("data write", err)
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
			stored := make([]int, len(keys))
			all := make([]int, len(keys))
			var wrong []string
			for k, key := range keys {
				for i, s := range stamps {
					fr := MustSucceed(db.Read(ctx, s.SpanRange(telem.Second), key))
					var got []int64
					for _, sr := range fr.Get(key).Series {
						got = append(got, sr.Unmarshal[int64]()...)
					}
					stored[k] += len(got)
					want := int64(s) + int64(k)
					if len(got) > 1 || (len(got) == 1 && got[0] != want) {
						wrong = append(wrong, fmt.Sprintf(
							"key %d stamp %d holds %v, not %d", k, i, got, want,
						))
					}
				}
				for _, sr := range MustSucceed(
					db.Read(ctx, telem.TimeRangeMax, key),
				).Get(key).Series {
					all[k] += int(sr.Len())
				}
			}
			mu.Lock()
			defer mu.Unlock()
			GinkgoWriter.Printf(
				"RESULT sequence=%d keys=%d samples=%d stored=%v dropped=%v reports=%d "+
					"wrong=%v steps=[%s]\n",
				sequence,
				len(keys),
				n,
				stored,
				dropped,
				len(reports),
				wrong,
				strings.Join(steps, ", "),
			)
			Expect(wrong).To(BeEmpty())
			Expect(all).To(Equal(stored))
			for k, key := range keys {
				Expect(stored[k]+dropped[key]).To(Equal(n), "key %d", k)
			}
			Expect(reports).To(BeEmpty())
		},
		entries,
	)
})
