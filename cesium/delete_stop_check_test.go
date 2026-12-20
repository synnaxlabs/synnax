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
	"slices"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xerrors "github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: a delete on the pointer log that the stop of Run cuts",
	func() {
		for fsName, makeFS := range FileSystems {
			Context("FS: "+fsName, func() {
				var (
					faults    syncFaults
					base      xfs.FS
					db        *cesium.DB
					ran       chan error
					cancel    context.CancelFunc
					live      bool
					running   bool
					runErr    error
					idx, data cesium.ChannelKey
				)
				BeforeEach(func() {
					DeferCleanup(func() { base, db, ran = nil, nil, nil })
				})
				open := func(ctx context.Context) {
					GinkgoHelper()
					db = MustSucceed(cesium.Open(
						ctx,
						"",
						cesium.WithFS(
							syncFaultFS{FS: base, faults: &faults},
						),
						heldIdentity(base),
						cesium.WithPointerLog(),
					))
					var runCtx context.Context
					runCtx, cancel = context.WithCancel(context.Background())
					ran = make(chan error, 1)
					go func() { ran <- db.Run(runCtx) }()
					live, running, runErr = true, true, nil
				}
				// stop stops Run once and returns its error.
				stop := func() error {
					GinkgoHelper()
					if running {
						running = false
						cancel()
						Eventually(ran).
							WithTimeout(10 * time.Second).
							Should(Receive(&runErr))
					}
					return runErr
				}
				BeforeEach(func(ctx SpecContext) {
					faults = syncFaults{}
					base = makeFS()
					open(ctx)
					DeferCleanup(func(ctx SpecContext) {
						if !live {
							return
						}
						faults.logFull.Store(false)
						live = false
						if err := xerrors.Join(stop(), db.Close(ctx)); err != nil {
							GinkgoWriter.Printf("cleanup: %v\n", err)
						}
					})
					idx, data = GenerateChannelKey(), GenerateChannelKey()
					createWithIndex(ctx, db, idx, data, telem.Int64T)
					keys := []cesium.ChannelKey{idx, data}
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: keys,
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
					MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
						telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
						telem.NewSeriesV[int64](10, 11, 12, 13, 14, 15),
					}), nil))
					MustSucceed2(w.Commit(ctx, nil))
					Expect(w.Close(ctx)).To(Succeed())
				})
				values := func(ctx context.Context) []int64 {
					GinkgoHelper()
					fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
					out := make([]int64, 0, 6)
					for _, s := range fr.Get(data).Series {
						out = append(out, s.Unmarshal[int64]()...)
					}
					return out
				}

				It("Should end a channel Delete that waits behind a held Delete at "+
					"the stop with an error that agrees with what the next open stores",
					func(ctx SpecContext) {
						first, other := GenerateChannelKey(), GenerateChannelKey()
						keys := []cesium.ChannelKey{idx, first, other}
						cfg := cesium.WriterConfig{
							Channels: keys,
							Clock:    idx,
							Start:    20 * telem.SecondTS,
							Types: testutil.Types(
								testutil.Channel{
									Key:      idx,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								testutil.Channel{
									Key:      first,
									Index:    idx,
									DataType: telem.Int64T,
								},
								testutil.Channel{
									Key:      other,
									Index:    idx,
									DataType: telem.Int64T,
								},
							),
						}
						w := MustSucceed(db.OpenWriter(ctx, cfg))
						fr := telem.MultiFrame(keys, []telem.Series{
							telem.NewSeriesSecondsTSV(20, 21),
							telem.NewSeriesV[int64](20, 21),
							telem.NewSeriesV[int64](20, 21),
						})
						MustSucceed2(w.Write(ctx, fr, nil))
						MustSucceed2(w.Commit(ctx, nil))
						Expect(w.Close(ctx)).To(Succeed())
						hold := &syncHold{
							held:    make(chan struct{}),
							release: make(chan struct{}),
						}
						release := sync.OnceFunc(func() { close(hold.release) })
						DeferCleanup(release)
						hold.armed.Store(true)
						faults.logHold.Store(hold)
						firstDone := make(chan error, 1)
						go func() { firstDone <- db.Delete([]cesium.ChannelKey{first}) }()
						Eventually(hold.held).Should(BeClosed())
						cancel()
						deleted := make(chan error, 1)
						go func() { deleted <- db.Delete([]cesium.ChannelKey{other}) }()
						By(
							"Holding the second Delete behind the first, which waits on the log",
						)
						Consistently(deleted).
							WithTimeout(100 * time.Millisecond).
							ShouldNot(Receive())
						release()
						var firstErr, delErr error
						Eventually(firstDone).Should(Receive(&firstErr))
						Eventually(deleted).Should(Receive(&delErr))
						Expect(stop()).To(Succeed())
						faults.logHold.Store(nil)
						live = false
						Expect(db.Close(ctx)).To(Succeed())
						open(ctx)
						kept := func(key cesium.ChannelKey) bool {
							GinkgoHelper()
							return slices.ContainsFunc(
								MustSucceed(db.Keys()),
								func(k cesium.StoredKey) bool {
									return k.Key == key && !k.Deleted
								},
							)
						}
						firstKept, otherKept := kept(first), kept(other)
						GinkgoWriter.Printf(
							"probe delete behind a held delete: first %v, kept %v; "+
								"second %v, kept %v\n",
							firstErr,
							firstKept,
							delErr,
							otherKept,
						)
						// The log writes the entries queued before its last step, so
						// the second Delete can end before the stop refuses it.
						if delErr == nil {
							Expect(otherKept).To(BeFalse())
						} else {
							Expect(delErr).To(MatchError(cesium.ErrDBClosed))
							Expect(otherKept).To(BeTrue())
						}
					})

				It("Should end a DeleteTimeRange that waits on its Tombstone at the "+
					"stop with an error that agrees with what the next open stores",
					func(ctx SpecContext) {
						hold := &syncHold{
							held:    make(chan struct{}),
							release: make(chan struct{}),
						}
						release := sync.OnceFunc(func() { close(hold.release) })
						DeferCleanup(release)
						hold.armed.Store(true)
						faults.logHold.Store(hold)
						deleted := make(chan error, 1)
						go func() {
							deleted <- db.DeleteTimeRange(
								ctx,
								[]cesium.ChannelKey{data},
								nil,
								(11 * telem.SecondTS).Range(13*telem.SecondTS),
							)
						}()
						Eventually(hold.held).Should(BeClosed())
						cancel()
						Consistently(ran).
							WithTimeout(50 * time.Millisecond).
							ShouldNot(Receive())
						release()
						Expect(stop()).To(Succeed())
						faults.logHold.Store(nil)
						var delErr error
						Eventually(deleted).Should(Receive(&delErr))
						live = false
						Expect(db.Close(ctx)).To(Succeed())
						open(ctx)
						want := []int64{10, 13, 14, 15}
						if delErr != nil {
							want = []int64{10, 11, 12, 13, 14, 15}
						}
						Expect(values(ctx)).To(
							Equal(want),
							"the samples after a DeleteTimeRange that returned %v",
							delErr,
						)
						if delErr != nil {
							Expect(delErr).To(MatchError(cesium.ErrDBClosed))
						}
					},
				)
			})
		}
	},
)
