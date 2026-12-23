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
	"runtime"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: a read of an index beside the first commit of new data",
	func() {
		// silent is the number of channels with no sample that the read also names. A
		// seek
		// looks at each of them, which leaves room for a commit in the middle of it.
		const channels, silent, trials = 5, 4000, 400

		// open stores one sample of a new index, and opens a read of it and of data
		// channels with no sample, and a writer of both.
		open := func(ctx context.Context, db *cesium.DB, quiet []cesium.ChannelKey) (
			it *cesium.Iterator, w *cesium.Writer, keys []cesium.ChannelKey,
		) {
			GinkgoHelper()
			index := GenerateChannelKey()
			keys = []cesium.ChannelKey{index}
			types := []testutil.Channel{{
				Key: index, IsIndex: true, DataType: telem.TimestampT,
			}}
			Expect(write(ctx, db, 5*telem.SecondTS, telem.UnaryFrame(
				index, telem.NewSeriesSecondsTSV(5),
			), types...)).To(Succeed())
			for range channels {
				key := GenerateChannelKey()
				keys = append(keys, key)
				types = append(types, testutil.Channel{
					Key: key, Index: index, DataType: telem.Uint8T,
				})
			}
			w = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    index,
				Start:    10 * telem.SecondTS,
				Types:    testutil.Types(types...),
			}))
			it = MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels: append(append([]cesium.ChannelKey{}, keys...), quiet...),
				Bounds:   telem.TimeRangeMax,
			}))
			return it, w, keys
		}

		first := func(keys []cesium.ChannelKey) telem.Frame[cesium.ChannelKey] {
			series := []telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12)}
			for range keys[1:] {
				series = append(series, telem.NewSeriesV[uint8](1, 2, 3))
			}
			return telem.MultiFrame(keys, series)
		}

		It("Should give the new stamps with the data of each new channel or not at all",
			func(ctx SpecContext) {
				var (
					db           = mustOpenDBOnFS(ctx, fs.NewMem())
					r            = rand.New(rand.NewPCG(8253, 2))
					quiet        = make([]cesium.ChannelKey, silent)
					took         = time.Millisecond
					before, some int
					split        []int
				)
				for i := range quiet {
					quiet[i] = GenerateChannelKey()
				}
				for trial := range trials {
					it, w, keys := open(ctx, db, quiet)
					MustSucceed2(w.Write(ctx, first(keys), nil))
					var (
						wait  = time.Duration(r.Float64() * 1.2 * float64(took))
						done  = make(chan error, 1)
						start = time.Now()
					)
					go func() {
						for time.Since(start) < wait {
							runtime.Gosched()
						}
						_, _, err := w.Commit(ctx, nil)
						done <- err
					}()
					Expect(it.SeekLast(ctx)).To(BeTrue())
					took = time.Since(start)
					Eventually(done).Should(Receive(BeNil()))
					Expect(it.Prev(ctx, telem.TimeSpanMax)).To(BeTrue())
					Expect(it.Error()).To(Succeed())
					given := 0
					for _, key := range keys[1:] {
						if it.Value().Get(key).Len() == 3 {
							given++
						}
					}
					switch stamps := it.Value().Get(keys[0]).Len(); {
					case stamps == 1 && given == 0:
						before++
					case stamps == 4 && given == channels:
						some++
					default:
						split = append(split, trial)
					}
					Expect(it.Close()).To(Succeed())
					Expect(w.Close(ctx)).To(Succeed())
				}
				GinkgoWriter.Printf(
					"a seek took %v, old %d, new %d, split %d\n",
					took, before, some, len(split),
				)
				Expect(split).To(BeEmpty(), "trials with new stamps and no data")
				Expect(before).To(BeNumerically(">", trials/20))
				Expect(some).To(BeNumerically(">", trials/20))
			},
		)

		DescribeTable("Probe: a whole commit between a seek and its move",
			func(
				ctx SpecContext,
				seek func(*cesium.Iterator, context.Context) bool,
				move func(*cesium.Iterator, context.Context, telem.TimeSpan) bool,
			) {
				it, w, keys := open(ctx, mustOpenDBOnFS(ctx, fs.NewMem()), nil)
				Expect(seek(it, ctx)).To(BeTrue())
				MustSucceed2(w.Write(ctx, first(keys), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(move(it, ctx, telem.TimeSpanMax)).To(BeTrue())
				stamps := it.Value().Get(keys[0]).Len()
				values := it.Value().Get(keys[1]).Len()
				Expect(it.Close()).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
				Expect([]int64{stamps, values}).To(
					Or(Equal([]int64{1, 0}), Equal([]int64{4, 3})), "stamps and values",
				)
			},
			Entry("the first sample, then Next",
				(*cesium.Iterator).SeekFirst, (*cesium.Iterator).Next),
			Entry("the last sample, then Prev",
				(*cesium.Iterator).SeekLast, (*cesium.Iterator).Prev),
		)
	},
)
