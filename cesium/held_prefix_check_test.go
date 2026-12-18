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
	"slices"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: CommitHeld of a data writer whose clock another writer "+
	"stamps", func() {
	for fsName, makeFS := range FileSystems {
		Context("FS: "+fsName, func() {
			DescribeTable(
				"Should store the stamped part with no error, and store or report "+
					"the rest once at Close with no error",
				func(
					ctx SpecContext,
					before, after int,
					wantHeld, wantClosed []int64,
					wantReports int,
				) {
					var (
						mu      sync.Mutex
						handled []error
					)
					reports := func() []error {
						mu.Lock()
						defer mu.Unlock()
						return slices.Clone(handled)
					}
					db := mustOpenDBOnFS(
						ctx,
						makeFS(),
						cesium.WithErrorHandler(func(err error) {
							mu.Lock()
							defer mu.Unlock()
							handled = append(handled, err)
						}),
					)
					idx, data := GenerateChannelKey(), GenerateChannelKey()
					createWithIndex(ctx, db, idx, data, telem.Int64T)
					read := func() []int64 {
						GinkgoHelper()
						fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
						values := make([]int64, 0, 4)
						for _, s := range fr.Get(data).Series {
							values = append(values, s.Unmarshal[int64]()...)
						}
						return values
					}
					open := func(key cesium.ChannelKey) *cesium.Writer {
						GinkgoHelper()
						return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{key},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
						}))
					}
					clock, values := open(idx), open(data)
					next := 10
					stamp := func(n int) {
						GinkgoHelper()
						if n == 0 {
							return
						}
						stamps := make([]telem.TimeStamp, n)
						for i := range stamps {
							stamps[i] = telem.TimeStamp(next+i) * telem.SecondTS
						}
						next += n
						MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
							idx,
							telem.NewSeriesV(stamps...),
						), nil))
						MustSucceed2(clock.Commit(ctx, nil))
					}
					MustSucceed2(values.Write(ctx, telem.UnaryFrame(
						data,
						telem.NewSeriesV[int64](1, 2, 3, 4),
					), nil))
					stamp(before)
					Expect(values.CommitHeld(ctx, []cesium.ChannelKey{data})).
						To(Succeed())
					Expect(read()).To(Equal(wantHeld), "the samples at CommitHeld")
					stamp(after)
					Expect(values.Close(ctx)).To(Succeed())
					Expect(read()).To(Equal(wantClosed), "the samples after Close")
					Eventually(reports).Should(HaveLen(wantReports))
					Consistently(reports, 250*time.Millisecond).
						Should(HaveLen(wantReports))
					for _, err := range reports() {
						Expect(err).To(MatchError(index.ErrDiscontinuous))
					}
					Expect(clock.Close(ctx)).To(Succeed())
					fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx))
					Expect(fr.Get(idx).Len()).To(BeEquivalentTo(before + after))
				},
				Entry(
					"when the clock stamps part of the samples, and no more",
					2, 0, []int64{1, 2}, []int64{1, 2}, 1,
				),
				Entry(
					"when the clock stamps none of the samples",
					0, 0, []int64{}, []int64{}, 1,
				),
				Entry(
					"when the clock stamps part of the samples, and the rest before Close",
					2,
					2,
					[]int64{1, 2},
					[]int64{1, 2, 3, 4},
					0,
				),
				Entry(
					"when the clock stamps none of the samples before CommitHeld, and "+
						"part before Close",
					0, 3, []int64{}, []int64{1, 2, 3}, 1,
				),
				Entry(
					"when the clock stamps every sample",
					4, 0, []int64{1, 2, 3, 4}, []int64{1, 2, 3, 4}, 0,
				),
			)
		})
	}
})
