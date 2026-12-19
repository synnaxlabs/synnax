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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Writer of the index after a stamp with no data", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			const s = telem.SecondTS
			var (
				db      *cesium.DB
				reports chan error
				idx, d  cesium.ChannelKey
			)
			BeforeEach(func() {
				DeferCleanup(func() { db, reports = nil, nil })
			})
			BeforeEach(func(ctx SpecContext) {
				reports = make(chan error, 16)
				db = mustOpenDBOnFS(ctx, openFS(), cesium.WithErrorHandler(
					func(err error) { reports <- err },
				))
				idx, d = GenerateChannelKey(), GenerateChannelKey()
				createWithIndex(ctx, db, idx, d, telem.Int64T)
			})
			open := func(
				ctx SpecContext,
				start telem.TimeStamp,
				keys ...cesium.ChannelKey,
			) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    idx,
					Start:    start,
				}))
			}
			stamps := func(seconds ...telem.TimeStamp) cesium.Frame {
				return telem.UnaryFrame(idx, telem.NewSeriesSecondsTSV(seconds...))
			}
			between := func(ctx SpecContext, from, to int) []int64 {
				GinkgoHelper()
				series := MustSucceed(
					db.Read(ctx, telem.NewRangeSeconds(from, to), d),
				).Get(d)
				out := make([]int64, 0, series.Len())
				for _, sr := range series.Series {
					out = append(out, sr.Unmarshal[int64]()...)
				}
				return out
			}

			DescribeTable(
				"Should store the sample of a writer of the index at its own stamp",
				func(ctx SpecContext, handsOver bool) {
					clock := open(ctx, 10*s, idx)
					mustWrite(ctx, clock, stamps(10))
					mustCommit(ctx, clock)
					// No writer of the data writes at 12 s.
					mustWrite(ctx, clock, stamps(11, 12))
					var both *cesium.Writer
					if handsOver {
						both = open(ctx, 20*s, idx, d)
					}
					data := open(ctx, 10*s, d)
					mustWrite(ctx, data, telem.UnaryFrame(
						d,
						telem.NewSeriesV[int64](1, 2),
					))
					Expect(mustCommit(ctx, data)).To(Equal(10*s + 1))
					if handsOver {
						Expect(data.Close(ctx)).To(Succeed())
					}
					mustCommit(ctx, clock)
					if !handsOver {
						both = open(ctx, 20*s, idx, d)
					}
					mustWrite(ctx, both, telem.MultiFrame(
						[]cesium.ChannelKey{idx, d},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(20),
							telem.NewSeriesV[int64](3),
						},
					))
					Expect(mustCommit(ctx, both)).To(Equal(20*s + 1))
					Expect(both.Close(ctx)).To(Succeed())
					Expect(clock.Close(ctx)).To(Succeed())
					if !handsOver {
						Expect(data.Close(ctx)).To(Succeed())
					}
					Expect(between(ctx, 10, 21)).To(Equal([]int64{1, 2, 3}))
					Expect(between(ctx, 20, 21)).To(Equal([]int64{3}))
					Expect(reports).ToNot(Receive())
				},
				Entry("after a writer of the data alone hands its samples over", true),
				Entry("while the writer of the data alone stays open", false),
			)
		})
	}
})
