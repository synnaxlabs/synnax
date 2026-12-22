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
	"github.com/synnaxlabs/cesium/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: commits of a stored writer behind the end of a commit of a "+
	"stream-only writer, across a file switch", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			DescribeTable(
				"Should store each sample that the stored writer writes behind the end "+
					"of the stream-only commit",
				func(ctx SpecContext, opts ...cesium.Option) {
					db := mustOpenDBOnFS(ctx, openFS(), opts...)
					index, data := GenerateChannelKey(), GenerateChannelKey()
					types := testutil.Types(
						testutil.Channel{
							Key:      index,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						testutil.Channel{
							Key:      data,
							Index:    index,
							DataType: telem.Int64T,
						},
					)
					open := func(unstored bool) *cesium.Writer {
						GinkgoHelper()
						return MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{index, data},
							Clock:    index,
							Start:    10 * telem.SecondTS,
							Unstored: unstored,
							Types:    types,
						}))
					}
					write := func(w *cesium.Writer, stamp telem.TimeStamp, v int64) {
						GinkgoHelper()
						MustSucceed2(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{index, data},
							[]telem.Series{
								telem.NewSeriesV(stamp),
								telem.NewSeriesV(v),
							},
						), nil))
					}
					commit := func(w *cesium.Writer) telem.TimeStamp {
						GinkgoHelper()
						end, skipped := MustSucceed2(w.Commit(ctx, nil))
						Expect(skipped).To(BeFalse())
						return end
					}
					s, u := open(false), open(true)
					By("Writing 10 s through the stored writer")
					write(s, 10*telem.SecondTS, 1)
					By("Committing 12 s through the stream-only writer")
					write(u, 12*telem.SecondTS, 9)
					Expect(commit(u)).To(Equal(12*telem.SecondTS + 1))
					By("Committing 11 s through the stored writer")
					write(s, 11*telem.SecondTS, 2)
					Expect(commit(s)).To(Equal(11*telem.SecondTS + 1))
					By("Committing 11.5 s through the stored writer")
					half := 11*telem.SecondTS + 500*telem.MillisecondTS
					write(s, half, 3)
					Expect(commit(s)).To(Equal(half + 1))
					Expect(s.Close(ctx)).To(Succeed())
					Expect(u.Close(ctx)).To(Succeed())
					stored := func(key cesium.ChannelKey) []telem.Series {
						GinkgoHelper()
						return MustSucceed(
							db.Read(ctx, telem.TimeRangeMax, key),
						).Get(key).Series
					}
					values := make([]int64, 0, 3)
					for _, ser := range stored(data) {
						values = append(values, ser.Unmarshal[int64]()...)
					}
					Expect(values).To(Equal([]int64{1, 2, 3}))
					stamps := make([]telem.TimeStamp, 0, 3)
					for _, ser := range stored(index) {
						stamps = append(stamps, ser.Unmarshal[telem.TimeStamp]()...)
					}
					Expect(stamps).To(Equal([]telem.TimeStamp{
						10 * telem.SecondTS,
						11 * telem.SecondTS,
						half,
					}))
				},
				Entry("with the default file size"),
				Entry("on the pointer log", cesium.WithPointerLog()),
				Entry(
					"on the pointer log, with a file switch at the commit of 11 s",
					cesium.WithPointerLog(),
					cesium.WithFileSizeCap(10*telem.Byte),
				),
			)
		})
	}
})
