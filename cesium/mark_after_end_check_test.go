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
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a data-only writer after a holder that writes the index "+
	"wrote a later domain of the channel", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			DescribeTable(
				"Should store each sample of the writer at its own stamp and commit "+
					"it with no error",
				func(ctx SpecContext, commitFirst, holderEnds bool) {
					var (
						mu      sync.Mutex
						reports []error
					)
					db := mustOpenDBOnFS(ctx, openFS(), cesium.WithErrorHandler(
						func(err error) {
							mu.Lock()
							defer mu.Unlock()
							reports = append(reports, err)
						},
					))
					idx, d, e := GenerateChannelKey(), GenerateChannelKey(),
						GenerateChannelKey()
					Expect(db.CreateChannel(
						ctx,
						cesium.Channel{
							Key:      idx,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						cesium.Channel{Key: d, Index: idx, DataType: telem.Int64T},
						cesium.Channel{Key: e, Index: idx, DataType: telem.Int64T},
					)).To(Succeed())
					Expect(write(ctx, db, 10*telem.SecondTS, telem.UnaryFrame(
						idx,
						telem.NewSeriesSecondsTSV(10, 11, 12),
					))).To(Succeed())
					open := func(
						start telem.TimeStamp,
						keys ...cesium.ChannelKey,
					) *cesium.Writer {
						GinkgoHelper()
						return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels:         keys,
							Clock:            idx,
							Start:            start,
							EnableAutoCommit: new(false),
						}))
					}
					de := func(v int64) cesium.Frame {
						return telem.MultiFrame(
							[]cesium.ChannelKey{d, e},
							[]telem.Series{telem.NewSeriesV(v), telem.NewSeriesV(v)},
						)
					}
					w := open(10*telem.SecondTS, d, e)
					mustWrite(ctx, w, de(1))
					if commitFirst {
						Expect(mustCommit(ctx, w)).To(Equal(10*telem.SecondTS + 1))
					}
					h := open(20*telem.SecondTS, idx, d)
					mustWrite(ctx, h, telem.MultiFrame(
						[]cesium.ChannelKey{idx, d},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(20),
							telem.NewSeriesV[int64](200),
						},
					))
					Expect(mustCommit(ctx, h)).To(Equal(20*telem.SecondTS + 1))
					if holderEnds {
						Expect(h.EndDomain(ctx, nil)).To(BeFalse())
					}
					Expect(h.Close(ctx)).To(Succeed())
					mustWrite(ctx, w, de(2))
					Expect(mustCommit(ctx, w)).To(Equal(11*telem.SecondTS + 1))
					Expect(w.Close(ctx)).To(Succeed())
					bySecond := func(key cesium.ChannelKey) [][]int64 {
						GinkgoHelper()
						out := make([][]int64, 0, 11)
						for s := range 11 {
							series := MustSucceed(db.Read(
								ctx,
								telem.NewRangeSeconds(10+s, 11+s),
								key,
							)).Get(key)
							vals := []int64{}
							for _, sr := range series.Series {
								vals = append(vals, sr.Unmarshal[int64]()...)
							}
							out = append(out, vals)
						}
						return out
					}
					Expect(bySecond(d)).To(Equal([][]int64{
						{1}, {2}, {}, {}, {}, {}, {}, {}, {}, {}, {200},
					}))
					Expect(bySecond(e)).To(Equal([][]int64{
						{1}, {2}, {}, {}, {}, {}, {}, {}, {}, {}, {},
					}))
					mu.Lock()
					got := reports
					mu.Unlock()
					Expect(got).To(BeEmpty())
				},
				Entry(
					"when the writer committed, and the holder wrote a later domain",
					true, false,
				),
				Entry(
					"when the writer committed, and the holder ended its domain",
					true, true,
				),
				Entry(
					"when the writer did not commit, and the holder ended its domain",
					false, true,
				),
			)
		})
	}
})
