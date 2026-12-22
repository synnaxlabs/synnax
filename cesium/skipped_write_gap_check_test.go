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
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: a data sample after a write that skipped the data channel",
	func() {
		for fsName, openFS := range FileSystems {
			Context("FS: "+fsName, func() {
				var (
					db        *cesium.DB
					stopRun   func()
					fs        xfs.FS
					idx, data cesium.ChannelKey
				)
				BeforeEach(func() {
					DeferCleanup(func() { db, fs = nil, nil })
				})
				BeforeEach(func(ctx SpecContext) {
					fs = openFS()
					db = openDBOnFS(ctx, fs)
					DeferCleanup(
						func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) },
					)
					stopRun = StartRun(db.Run)
					idx, data = GenerateChannelKey(), GenerateChannelKey()
				})
				at := func(ctx SpecContext, s telem.TimeStamp) []int64 {
					GinkgoHelper()
					tr := (s * telem.SecondTS).Range((s + 1) * telem.SecondTS)
					series := MustSucceed(db.Read(ctx, tr, data)).Get(data)
					values := make([]int64, 0, series.Len())
					for _, s := range series.Series {
						values = append(values, s.Unmarshal[int64]()...)
					}
					return values
				}
				expectStored := func(ctx SpecContext) {
					GinkgoHelper()
					Expect(at(ctx, 10)).To(Equal([]int64{10}))
					Expect(at(ctx, 11)).To(BeEmpty())
					Expect(at(ctx, 12)).To(Equal([]int64{12}))
				}
				DescribeTable(
					"Should store the data sample of a writer of both channels at the stamp "+
						"that the same write gives it",
					func(ctx SpecContext, commitBetween bool) {
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{idx, data},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
							Types: testutil.Types(
								testutil.Channel{
									Key:      idx,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								testutil.Channel{
									Key:      data,
									Index:    idx,
									DataType: telem.Int64T,
								},
							),
						}))
						write := func(s telem.TimeStamp, skip func(cesium.ChannelKey) bool) {
							GinkgoHelper()
							MustSucceed2(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{idx, data},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(s),
									telem.NewSeriesV(int64(s)),
								},
							), skip))
						}
						write(10, nil)
						write(11, func(k cesium.ChannelKey) bool { return k == data })
						if commitBetween {
							MustSucceed2(w.Commit(ctx, nil))
						}
						write(12, nil)
						MustSucceed2(w.Commit(ctx, nil))
						Expect(w.Close(ctx)).To(Succeed())
						expectStored(ctx)
						stopRun()
						Expect(db.Close(ctx)).To(Succeed())
						db = openDBOnFS(ctx, fs)
						stopRun = StartRun(db.Run)
						expectStored(ctx)
					},
					Entry("when it commits after the later write", false),
					Entry("when it commits before and after the later write", true),
				)
			})
		}
	},
)
