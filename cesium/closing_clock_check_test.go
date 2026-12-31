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
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// Three sessions write: stamps writes first on a clock of its own, source writes held
// at the stamps of first and also writes second on a clock of its own, and follower
// writes data at the stamps of second. The SyncClock of each group passes over a writer
// that closed, as the Core does.
var _ = Describe(
	"Check: a session closes while the writer of its stamps closes",
	func() {
		DescribeTable("Should keep the committed samples of the session",
			func(ctx SpecContext, sourceCloses bool) {
				var (
					db = mustOpenDBOnFS(
						ctx,
						xfs.NewMem(),
						cesium.WithClockKeys((&clockLease{}).take),
					)
					first, second = GenerateChannelKey(), GenerateChannelKey()
					data, held    = GenerateChannelKey(), GenerateChannelKey()
				)
				db.SetRecordedClocks([]cesium.ChannelKey{})
				types := map[cesium.ChannelKey]telem.DataType{
					first:  telem.Int64T,
					second: telem.Int64T,
					data:   telem.Int64T,
					held:   telem.Int64T,
				}
				open := func(groups ...cesium.Group) *cesium.Writer {
					GinkgoHelper()
					return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Types:  types,
						Groups: groups,
						Start:  10 * telem.SecondTS,
					}))
				}
				store := func(w *cesium.Writer, fr cesium.Frame) {
					GinkgoHelper()
					MustSucceed2(w.Write(ctx, fr, nil))
					MustSucceed2(w.Commit(ctx, nil))
				}
				stamps := open(cesium.Group{Keys: []cesium.ChannelKey{first}})
				other := stamps.Clocks()[0]
				store(stamps, telem.MultiFrame(
					[]cesium.ChannelKey{other, first},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10, 11),
						telem.NewSeriesV[int64](1, 2),
					},
				))
				entered, resume := make(chan struct{}), make(chan struct{})
				release := sync.OnceFunc(func() { close(resume) })
				DeferCleanup(release)
				source := open(
					cesium.Group{
						TimeOf: first,
						Keys:   []cesium.ChannelKey{held},
						SyncClock: func(ctx context.Context) error {
							close(entered)
							<-resume
							return errors.Skip(
								stamps.SyncClock(ctx, other),
								cesium.ErrWriterClosed,
							)
						},
					},
					cesium.Group{Keys: []cesium.ChannelKey{second}},
				)
				clock := source.Clocks()[1]
				store(source, telem.MultiFrame(
					[]cesium.ChannelKey{clock, second, source.Clocks()[0], held},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10, 11),
						telem.NewSeriesV[int64](1, 2),
						telem.NewSeriesSecondsTSV(10, 11),
						telem.NewSeriesV[int64](1, 2),
					},
				))
				follower := open(cesium.Group{
					TimeOf: second,
					Keys:   []cesium.ChannelKey{data},
					SyncClock: func(ctx context.Context) error {
						return errors.Skip(
							source.SyncClock(ctx, clock),
							cesium.ErrWriterClosed,
						)
					},
				})
				store(follower, telem.MultiFrame(
					[]cesium.ChannelKey{follower.Clocks()[0], data},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10, 11),
						telem.NewSeriesV[int64](5, 6),
					},
				))
				closed := make(chan error, 1)
				closeSource := func() { closed <- source.Close(ctx) }
				if sourceCloses {
					go closeSource()
					Eventually(entered).Should(BeClosed())
				}
				followerErr := follower.Close(ctx)
				release()
				if !sourceCloses {
					go closeSource()
				}
				Eventually(closed).Should(Receive(Succeed()))
				Expect(stamps.Close(ctx)).To(Succeed())
				stored := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data)
				Expect(DataOf(stored)).To(
					Equal(telem.NewSeriesV[int64](5, 6).Data),
					"the close of the session returned: %v", followerErr,
				)
				Expect(followerErr).ToNot(HaveOccurred())
			},
			Entry("while that writer closes another clock first", true),
			Entry("before that writer closes", false),
		)
	},
)
