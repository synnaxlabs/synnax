// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"fmt"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	xcontrol "github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// observeControl subscribes to db's control updates and returns a channel receiving
// them. Sends are non-blocking, since handlers run under the DB's lock.
func observeControl(
	db *testDB,
) (<-chan controlUpdate, observe.Disconnect) {
	updates := make(chan controlUpdate, 100)
	return updates, db.OnControlUpdate(
		func(u controlUpdate) {
			select {
			case updates <- u:
			default:
			}
		},
	)
}

var _ = Describe("Control moved from Cesium", func() {
	for fsName, openFS := range FileSystems {
		Context("FS:"+fsName, Ordered, func() {
			var fs fs.FS

			BeforeAll(func() {
				ShouldNotLeakGoroutines()
				fs = openFS()
			})
			Describe("Persist only writers", func() {
				var (
					db     *testDB
					dataCh cesium.ChannelKey
					keys   []cesium.ChannelKey
				)
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					db = mustOpenDBOnFS(ctx, fs)
				})
				BeforeEach(func(ctx SpecContext) {
					dataCh = db.createStored(ctx, telem.Int64T)
					keys = []cesium.ChannelKey{dataCh}
				})
				openLive := func(
					ctx SpecContext,
					authority xcontrol.Authority,
				) *storageWriter {
					GinkgoHelper()
					return MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: xcontrol.Subject{Key: "live", Name: "Live"},
						Start:          10 * telem.SecondTS,
						Channels:       keys,
						Authorities:    []xcontrol.Authority{authority},
					}))
				}
				persistConfig := func(start telem.TimeStamp) storageConfig {
					return storageConfig{
						ControlSubject: xcontrol.Subject{
							Key:  "backfill",
							Name: "Backfill",
						},
						Start:    start,
						Channels: keys,
						Mode:     writer.ModePersistOnly,
						Authorities: []xcontrol.Authority{
							xcontrol.AuthorityAbsolute,
						},
					}
				}
				It(
					"Should fill a gap before the session of a live writer",
					func(ctx SpecContext) {
						live := openLive(ctx, 1)
						MustSucceed(live.Write(ctx, live.frame(keys, 10, 11)))
						MustSucceed(live.Commit(ctx))
						w := MustSucceed(
							db.OpenWriter(ctx, persistConfig(1*telem.SecondTS)),
						)
						MustSucceed(w.Write(ctx, w.frame(keys, 1, 2, 3)))
						MustSucceed(w.Commit(ctx))
						Expect(w.Close()).To(Succeed())
						MustSucceed(live.Write(ctx, live.frame(keys, 12)))
						MustSucceed(live.Commit(ctx))
						Expect(live.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, dataCh))
						Expect(f.Get(dataCh).Series).To(HaveLen(2))
						Expect(f.Get(dataCh).Series[0]).
							To(MatchSeriesDataV[int64](1, 2, 3))
						Expect(f.Get(dataCh).Series[1]).
							To(MatchSeriesDataV[int64](10, 11, 12))
					},
				)
				It(
					"Should not take control from a live writer at any authority",
					func(ctx SpecContext) {
						live := openLive(ctx, 1)
						Expect(db.OpenWriter(ctx, persistConfig(15*telem.SecondTS))).
							Error().To(And(
							MatchError(xcontrol.ErrUnauthorized),
							MatchError(ContainSubstring(
								"because writer [Live]<live> holds it",
							)),
						))
						MustSucceed(live.Write(ctx, live.frame(keys, 10)))
						MustSucceed(live.Commit(ctx))
						Expect(live.Close()).To(Succeed())
					},
				)
				It(
					"Should stop at a commit that reaches a live writer, and keep it writing",
					func(ctx SpecContext) {
						live := openLive(ctx, 1)
						w := MustSucceed(
							db.OpenWriter(ctx, persistConfig(1*telem.SecondTS)),
						)
						MustSucceed(w.Write(ctx, w.frame(keys, 1, 10)))
						Expect(w.Commit(ctx)).Error().To(And(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring(fmt.Sprintf(
								"cannot write to time range %v because writer "+
									"[Live]<live> holds it",
								(10*telem.SecondTS).Range(10*telem.SecondTS+1),
							))),
						))
						Expect(w.Close()).To(MatchError(validate.ErrValidation))
						MustSucceed(live.Write(ctx, live.frame(keys, 10, 11)))
						MustSucceed(live.Commit(ctx))
						Expect(live.Close()).To(Succeed())
					},
				)
				It("Should stay out of the control state", func(ctx SpecContext) {
					updates, disconnect := observeControl(db)
					defer disconnect()
					w := MustSucceed(
						db.OpenWriter(ctx, persistConfig(1*telem.SecondTS)),
					)
					MustSucceed(w.Write(ctx, w.frame(keys, 1, 2)))
					MustSucceed(w.Commit(ctx))
					Expect(db.ControlStates().Transfers).To(BeEmpty())
					Expect(w.Close()).To(Succeed())
					Consistently(updates).ShouldNot(Receive())
				})
				It(
					"Should leave a live writer as the holder of the channel",
					func(ctx SpecContext) {
						live := openLive(ctx, 1)
						updates, disconnect := observeControl(db)
						defer disconnect()
						w := MustSucceed(
							db.OpenWriter(ctx, persistConfig(1*telem.SecondTS)),
						)
						MustSucceed(w.Write(ctx, w.frame(keys, 1, 2)))
						MustSucceed(w.Commit(ctx))
						Expect(w.Close()).To(Succeed())
						Consistently(updates).ShouldNot(Receive())
						u := db.ControlStates()
						Expect(u.Transfers).To(HaveLen(1))
						Expect(u.Transfers[0].To.Subject.Key).To(Equal("live"))
						Expect(live.Close()).To(Succeed())
					},
				)
				It(
					"Should let a streaming writer take over next to an open persist writer",
					func(ctx SpecContext) {
						live := openLive(ctx, 1)
						w := MustSucceed(
							db.OpenWriter(ctx, persistConfig(1*telem.SecondTS)),
						)
						operator := MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: xcontrol.Subject{
								Key:  "operator",
								Name: "Operator",
							},
							Start:    1 * telem.SecondTS,
							Channels: keys,
							Authorities: []xcontrol.Authority{
								xcontrol.AuthorityAbsolute,
							},
						}))
						expectUnauthorized(live.Write(ctx, live.frame(keys, 20)))
						MustSucceed(operator.Write(ctx, operator.frame(keys, 21, 22)))
						MustSucceed(operator.Commit(ctx))
						MustSucceed(w.Write(ctx, w.frame(keys, 1, 30)))
						Expect(w.Commit(ctx)).Error().To(And(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring(
								"because writer [Operator]<operator> holds it",
							)),
						))
						Expect(w.Close()).To(MatchError(validate.ErrValidation))
						Expect(operator.Close()).To(Succeed())
						Expect(live.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, dataCh))
						Expect(f.Get(dataCh).Series).To(HaveLen(1))
						Expect(f.Get(dataCh).Series[0]).
							To(MatchSeriesDataV[int64](21, 22))
					},
				)
				It(
					"Should keep a streaming writer in contention behind a live writer",
					func(ctx SpecContext) {
						live := openLive(ctx, xcontrol.AuthorityAbsolute)
						cfg := persistConfig(1 * telem.SecondTS)
						cfg.Mode = writer.ModePersistStream
						cfg.Authorities = []xcontrol.Authority{1}
						w := MustSucceed(db.OpenWriter(ctx, cfg))
						expectUnauthorized(w.Write(ctx, w.frame(keys, 1, 2)))
						Expect(w.Close()).To(Succeed())
						Expect(live.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, dataCh))
						Expect(f.Get(dataCh).Series).To(BeEmpty())
					},
				)
				It(
					"Should leave a virtual channel to the live writer that holds it",
					func(ctx SpecContext) {
						cmd := GenerateChannelKey()
						Expect(
							db.CreateChannel(ctx, virtualChannel(cmd)),
						).To(Succeed())
						live := MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: xcontrol.Subject{Key: "live", Name: "Live"},
							Start:          1 * telem.SecondTS,
							Channels:       []cesium.ChannelKey{cmd},
							Authorities:    []xcontrol.Authority{1},
						}))
						cfg := persistConfig(1 * telem.SecondTS)
						cfg.Channels = append(slices.Clone(keys), cmd)
						w := MustSucceed(db.OpenWriter(ctx, cfg))
						MustSucceed(w.Write(
							ctx,
							w.frame(keys, 1).Append(cmd, telem.NewSeriesV[int64](2)),
						))
						MustSucceed(w.Commit(ctx))
						MustSucceed(live.Write(ctx, telem.UnaryFrame(
							cmd,
							telem.NewSeriesV[int64](3),
						)))
						Expect(w.Close()).To(Succeed())
						Expect(live.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, dataCh))
						Expect(f.Get(dataCh).Series).To(HaveLen(1))
						Expect(f.Get(dataCh).Series[0]).
							To(MatchSeriesDataV[int64](1))
					},
				)
			})

			Describe("Commit without control", func() {
				var (
					db *testDB
					ch cesium.ChannelKey
				)
				open := func(
					ctx SpecContext,
					key string,
					authority xcontrol.Authority,
					keys ...cesium.ChannelKey,
				) *storageWriter {
					GinkgoHelper()
					return MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: xcontrol.Subject{Key: key, Name: "test_writer"},
						Start:          10 * telem.SecondTS,
						Channels:       keys,
						Authorities:    []xcontrol.Authority{authority},
					}))
				}
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					db = mustOpenDBOnFS(ctx, fs)
				})
				BeforeEach(
					func(ctx SpecContext) { ch = db.createStored(ctx, telem.Int64T) },
				)

				It(
					"Should report a commit without control",
					func(ctx SpecContext) {
						low := open(ctx, "low", 1, ch)
						MustSucceed(
							low.Write(ctx, low.frame([]cesium.ChannelKey{ch}, 10, 11)),
						)
						Expect(
							MustSucceed(low.Commit(ctx)),
						).To(Equal(11*telem.SecondTS + 1))
						MustSucceed(
							low.Write(ctx, low.frame([]cesium.ChannelKey{ch}, 12, 13)),
						)
						high := open(ctx, "high", 2, ch)
						Expect(low.Commit(ctx)).Error().
							To(MatchError(xcontrol.ErrUnauthorized))
						Expect(high.Close()).To(Succeed())
						MustSucceed(
							low.Write(ctx, low.frame([]cesium.ChannelKey{ch}, 14)),
						)
						Expect(
							MustSucceed(low.Commit(ctx)),
						).To(Equal(14*telem.SecondTS + 1))
						Expect(low.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, ch))
						Expect(f.Get(ch).Len()).To(Equal(int64(5)))
					},
				)
				It(
					"Should report a commit after a rejected write",
					func(ctx SpecContext) {
						low := open(ctx, "low", 1, ch)
						MustSucceed(
							low.Write(ctx, low.frame([]cesium.ChannelKey{ch}, 10)),
						)
						MustSucceed(low.Commit(ctx))
						high := open(ctx, "high", 2, ch)
						expectUnauthorized(
							low.Write(ctx, low.frame([]cesium.ChannelKey{ch}, 11)),
						)
						Expect(
							MustSucceed(low.Commit(ctx)),
						).To(Equal(10*telem.SecondTS + 1))
						Expect(high.Close()).To(Succeed())
						Expect(low.Close()).To(Succeed())
					},
				)
				It(
					"Should report a refused write once and keep the end of a commit with control",
					func(ctx SpecContext) {
						low := MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: xcontrol.Subject{Key: "low", Name: "low"},
							Start:          10 * telem.SecondTS,
							Channels:       []cesium.ChannelKey{ch},
							Authorities:    []xcontrol.Authority{1},
						}))
						MustSucceed(
							low.Write(ctx, low.frame([]cesium.ChannelKey{ch}, 10)),
						)
						MustSucceed(low.Commit(ctx))
						high := open(ctx, "high", 2, ch)
						expectUnauthorized(
							low.Write(ctx, low.frame([]cesium.ChannelKey{ch}, 11)),
						)
						Expect(low.SetAuthority(storageConfig{
							Authorities: []xcontrol.Authority{1},
						})).To(Succeed())
						Expect(high.Close()).To(Succeed())
						MustSucceed(
							low.Write(ctx, low.frame([]cesium.ChannelKey{ch}, 12)),
						)
						Expect(
							MustSucceed(low.Commit(ctx)),
						).To(Equal(12*telem.SecondTS + 1))
						MustSucceed(
							low.Write(ctx, low.frame([]cesium.ChannelKey{ch}, 13)),
						)
						Expect(
							MustSucceed(low.Commit(ctx)),
						).To(Equal(13*telem.SecondTS + 1))
						Expect(low.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, ch))
						Expect(f.Get(ch).Len()).To(Equal(int64(3)))
					},
				)
				It(
					"Should report commits on a virtual channel without control",
					func(ctx SpecContext) {
						cmd := GenerateChannelKey()
						Expect(
							db.CreateChannel(ctx, virtualChannel(cmd)),
						).To(Succeed())
						fr := telem.UnaryFrame(cmd, telem.NewSeriesV[int64](1))
						low := open(ctx, "low", 1, cmd)
						MustSucceed(low.Write(ctx, fr))
						MustSucceed(low.Commit(ctx))
						high := open(ctx, "high", 2, cmd)
						expectUnauthorized(low.Write(ctx, fr))
						Expect(MustSucceed(low.Commit(ctx))).To(BeZero())
						Expect(high.Close()).To(Succeed())
						MustSucceed(low.Write(ctx, fr))
						MustSucceed(low.Commit(ctx))
						Expect(low.Close()).To(Succeed())
					},
				)
				It(
					"Should return an error from a one-shot write without control",
					func(ctx SpecContext) {
						high := open(ctx, "high", xcontrol.AuthorityAbsolute, ch)
						Expect(db.writeSeconds(ctx, []cesium.ChannelKey{ch}, 10)).
							To(MatchError(xcontrol.ErrUnauthorized))
						Expect(high.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, ch))
						Expect(f.HasData()).To(BeFalse())
					},
				)
				It(
					"Should not report control of a channel the writer never wrote to",
					func(ctx SpecContext) {
						controlled := db.createStored(ctx, telem.Int64T)
						low := open(ctx, "low", 1, controlled, ch)
						high := open(ctx, "high", 2, ch)
						MustSucceed(
							low.Write(
								ctx,
								low.frame([]cesium.ChannelKey{controlled}, 10),
							),
						)
						Expect(
							MustSucceed(low.Commit(ctx)),
						).To(Equal(10*telem.SecondTS + 1))
						Expect(high.Close()).To(Succeed())
						Expect(low.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, controlled))
						Expect(f.HasData()).To(BeTrue())
					},
				)
				It(
					"Should still commit the time groups under control",
					func(ctx SpecContext) {
						// Groups commit in map order, so this tries both orders.
						for range 64 {
							controlled := db.createStored(ctx, telem.Int64T)
							keys := []cesium.ChannelKey{controlled, ch}
							low := MustSucceed(db.OpenWriter(ctx, storageConfig{
								ControlSubject: xcontrol.Subject{
									Key:  "low",
									Name: "low",
								},
								Start:    10 * telem.SecondTS,
								Channels: keys,
								TimeGroups: [][]cesium.ChannelKey{
									{controlled},
									{ch},
								},
								Authorities: []xcontrol.Authority{1},
							}))
							MustSucceed(low.Write(ctx, low.frame(keys, 10)))
							high := open(ctx, "high", 2, ch)
							Expect(low.Commit(ctx)).Error().
								To(MatchError(xcontrol.ErrUnauthorized))
							Expect(high.Close()).To(Succeed())
							Expect(low.Close()).To(Succeed())
							f := MustSucceed(
								db.Read(ctx, telem.TimeRangeMax, controlled),
							)
							Expect(f.HasData()).To(BeTrue())
						}
					},
				)
			})

			Describe("Samples written before control moved", func() {
				var (
					db          *testDB
					src, d1, d2 cesium.ChannelKey
				)
				open := func(
					ctx SpecContext,
					key string,
					authority xcontrol.Authority,
					keys ...cesium.ChannelKey,
				) *storageWriter {
					GinkgoHelper()
					return MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: xcontrol.Subject{Key: key, Name: key},
						Start:          10 * telem.SecondTS,
						Channels:       keys,
						Authorities:    []xcontrol.Authority{authority},
					}))
				}
				// openOf opens a writer of keys that takes its time from src.
				openOf := func(
					ctx SpecContext,
					key string,
					authority xcontrol.Authority,
					keys ...cesium.ChannelKey,
				) *storageWriter {
					GinkgoHelper()
					return MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: xcontrol.Subject{Key: key, Name: key},
						Start:          10 * telem.SecondTS,
						Channels:       keys,
						TimeOf:         src,
						Authorities:    []xcontrol.Authority{authority},
					}))
				}
				stamp := func(ctx SpecContext, seconds ...telem.TimeStamp) {
					GinkgoHelper()
					Expect(db.writeSeconds(ctx, []cesium.ChannelKey{src}, seconds...)).
						To(Succeed())
				}
				data := func(
					d1Values, d2Values []int64,
				) telem.Frame[cesium.ChannelKey] {
					return telem.MultiFrame(
						[]cesium.ChannelKey{d1, d2},
						[]telem.Series{
							telem.NewSeries(d1Values),
							telem.NewSeries(d2Values),
						},
					)
				}
				read := func(
					ctx SpecContext,
					tr telem.TimeRange,
					key cesium.ChannelKey,
				) []telem.Series {
					GinkgoHelper()
					return MustSucceed(db.Read(ctx, tr, key)).Get(key).Series
				}
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					db = mustOpenDBOnFS(ctx, fs)
				})
				BeforeEach(func(ctx SpecContext) {
					src = db.createStored(ctx, telem.Int64T)
					d1 = db.createStored(ctx, telem.Int64T)
					d2 = db.createStored(ctx, telem.Int64T)
				})

				DescribeTable(
					"Should store nothing at close for a writer whose control moved "+
						"with no handoff",
					func(
						ctx SpecContext,
						move func(SpecContext) (low, high *storageWriter),
					) {
						low, high := move(ctx)
						Expect(low.Close()).To(Succeed())
						Expect(high.Close()).To(Succeed())
						Expect(read(ctx, telem.TimeRangeMax, d1)).To(BeEmpty())
						Expect(read(ctx, telem.TimeRangeMax, d2)).To(BeEmpty())
					},
					Entry(
						"partial move",
						func(ctx SpecContext) (*storageWriter, *storageWriter) {
							GinkgoHelper()
							stamp(ctx, 10, 11, 12)
							low := openOf(ctx, "low", 1, d1, d2)
							MustSucceed(low.Write(
								ctx,
								data([]int64{1, 2, 3}, []int64{4, 5, 6}),
							))
							return low, open(ctx, "high", 2, d1)
						},
					),
					Entry(
						"whole move",
						func(ctx SpecContext) (*storageWriter, *storageWriter) {
							GinkgoHelper()
							stamp(ctx, 10, 11)
							low := openOf(ctx, "low", 1, d1)
							MustSucceed(low.Write(
								ctx,
								telem.UnaryFrame(d1, telem.NewSeriesV[int64](1, 2, 3)),
							))
							return low, open(ctx, "high", 2, d1)
						},
					),
				)
				It(
					"Should keep the channels in control of a refused commit, and "+
						"drop at close a channel whose control moved with no handoff",
					func(ctx SpecContext) {
						stamp(ctx, 10, 11, 12)
						low := openOf(ctx, "low", 1, d1, d2)
						MustSucceed(
							low.Write(ctx, data([]int64{1, 2, 3}, []int64{4, 5, 6})),
						)
						high := open(ctx, "high", 2, d1)
						Expect(low.Commit(ctx)).Error().
							To(MatchError(xcontrol.ErrUnauthorized))
						Expect(low.Close()).To(Succeed())
						Expect(high.Close()).To(Succeed())
						Expect(read(ctx, telem.TimeRangeMax, d1)).To(BeEmpty())
						Expect(read(ctx, telem.TimeRangeMax, d2)).
							To(ConsistOf(MatchSeriesDataV[int64](4, 5, 6)))
					},
				)
				It(
					"Should keep a data channel whose control moved through its last "+
						"commit, and drop its later samples",
					func(ctx SpecContext) {
						keys := []cesium.ChannelKey{d1, d2}
						low := open(ctx, "low", 1, keys...)
						MustSucceed(
							low.Write(ctx, low.frame(keys, 10, 11)),
						)
						Expect(MustSucceed(low.Commit(ctx))).
							To(Equal(11*telem.SecondTS + 1))
						MustSucceed(
							low.Write(ctx, low.frame(keys, 12)),
						)
						high := open(ctx, "high", 2, d1)
						Expect(low.Commit(ctx)).Error().
							To(MatchError(xcontrol.ErrUnauthorized))
						Expect(low.Close()).To(Succeed())
						Expect(high.Close()).To(Succeed())
						Expect(read(ctx, telem.TimeRangeMax, d1)).
							To(ConsistOf(MatchSeriesDataV[int64](10, 11)))
					},
				)
				It(
					"Should drop at close a moved channel that waits for the "+
						"uncommitted stamps of its writer",
					func(ctx SpecContext) {
						keys := []cesium.ChannelKey{d1, d2}
						low := open(ctx, "low", 1, keys...)
						MustSucceed(
							low.Write(ctx, low.frame(keys, 10, 11)),
						)
						high := open(ctx, "high", 2, d1)
						Expect(low.Close()).To(Succeed())
						Expect(high.Close()).To(Succeed())
						Expect(read(ctx, telem.TimeRangeMax, d2)).To(BeEmpty())
						Expect(read(ctx, telem.TimeRangeMax, d1)).To(BeEmpty())
					},
				)
				DescribeTable(
					"Should store nothing at close on a channel that the writer never "+
						"controlled, when its holder closes in control with no commit",
					func(ctx SpecContext, holderStamps bool) {
						var holder *storageWriter
						if holderStamps {
							holder = open(ctx, "holder", 2, d1)
							MustSucceed(holder.Write(
								ctx,
								holder.frame([]cesium.ChannelKey{d1}, 10, 11),
							))
						} else {
							stamp(ctx, 10, 11)
							holder = openOf(ctx, "holder", 2, d1)
							MustSucceed(holder.Write(
								ctx,
								telem.UnaryFrame(d1, telem.NewSeriesV[int64](1, 2)),
							))
						}
						low := open(ctx, "low", 1, d1)
						Expect(low.Close()).To(Succeed())
						Expect(holder.Close()).To(Succeed())
						Expect(read(ctx, telem.TimeRangeMax, d1)).To(BeEmpty())
					},
					Entry("with the time of the holder stored", false),
					Entry("with stamps that the holder did not commit", true),
				)
			})

			Describe("Nominal", func() {
				var db *testDB
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					db = mustOpenDBOnFS(ctx, fs)
				})

				Describe("Single Channel, Two Writer Contention", func() {
					It(
						"Should correctly manage control authority between two writers",
						func(ctx SpecContext) {
							dataChKey := db.createStored(ctx, telem.Int64T)
							keys := []cesium.ChannelKey{dataChKey}
							start := telem.SecondTS * 10
							By("Opening the first writer")
							w1 := MustSucceed(db.OpenWriter(ctx, storageConfig{
								ControlSubject: xcontrol.Subject{Name: "Writer One"},
								Start:          start,
								Channels:       keys,
								Authorities: []xcontrol.Authority{
									xcontrol.AuthorityAbsolute - 2,
								},
								ErrOnUnauthorized: new(false),
							}))
							By("Opening the second writer")
							w2 := MustSucceed(db.OpenWriter(ctx, storageConfig{
								Start:          start,
								ControlSubject: xcontrol.Subject{Name: "Writer Two"},
								Channels:       keys,
								Authorities: []xcontrol.Authority{
									xcontrol.AuthorityAbsolute - 2,
								},
								ErrOnUnauthorized: new(false),
							}))
							updates, disconnect := observeControl(db)
							defer disconnect()

							By("Writing to the first writer")
							MustSucceed(w1.Write(ctx, w1.frame(keys, 10, 11, 12)))
							MustSucceed(w1.Commit(ctx))

							By("Failing to write to the second writer")
							w2Frame := w2.frame(keys, 13, 14, 15)

							expectUnauthorized(w2.Write(ctx, w2Frame))

							Expect(w2.SetAuthority(storageConfig{
								Authorities: []xcontrol.Authority{
									xcontrol.AuthorityAbsolute - 1,
								},
								ControlSubject: testSubject,
							})).To(Succeed())

							By("Propagating the control transfer")
							Eventually(ctx, updates).Should(Receive())

							By("Writing to the second writer")
							MustSucceed(w2.Write(ctx, w2Frame))

							By("Committing the second writer")
							Expect(
								MustSucceed(w2.Commit(ctx)),
							).To(Equal(telem.SecondTS*15 + 1))

							By("Shutting down the writers")
							Expect(w1.Close()).To(Succeed())
							Expect(w2.Close()).To(Succeed())

							By("Reading the data")
							f := MustSucceed(db.Read(
								ctx,
								start.SpanRange(10*telem.Second),
								dataChKey,
							))
							Expect(f.Get(dataChKey).Series).To(ConsistOf(
								MatchSeriesDataV[int64](10, 11, 12),
								MatchSeriesDataV[int64](13, 14, 15),
							))
						},
					)
				})

				Describe("Refused open", func() {
					It(
						"Should refuse a held virtual channel and free the rest",
						func(ctx SpecContext) {
							var (
								freeKey = GenerateChannelKey()
								heldKey = GenerateChannelKey()
							)
							Expect(db.CreateChannel(
								ctx,
								cesiumtestutil.Channel{
									Key:      freeKey,
									DataType: telem.Uint8T,
									Virtual:  true,
								},
								cesiumtestutil.Channel{
									Key:      heldKey,
									DataType: telem.Uint8T,
									Virtual:  true,
								},
							)).To(Succeed())
							MustOpen(
								db.OpenWriter(ctx, storageConfig{
									ControlSubject: xcontrol.Subject{Name: "Holder"},
									Channels:       []cesium.ChannelKey{heldKey},
									Authorities: []xcontrol.Authority{
										xcontrol.AuthorityAbsolute,
									},
								}),
							)
							Expect(db.OpenWriter(ctx, storageConfig{
								ControlSubject: xcontrol.Subject{Name: "Refused"},
								Channels: []cesium.ChannelKey{
									freeKey,
									heldKey,
								},
								Authorities:       []xcontrol.Authority{100},
								ErrOnUnauthorized: new(true),
							})).Error().To(SatisfyAll(
								MatchError(xcontrol.ErrUnauthorized),
								MatchError(func(err error) bool {
									chErr, ok := errors.AsType[channel.Error](err)
									return ok && chErr.Key == channel.Key(heldKey)
								}, "a channel error of the held channel"),
							))
							MustOpen(db.OpenWriter(ctx, storageConfig{
								ControlSubject:    xcontrol.Subject{Name: "Next"},
								Channels:          []cesium.ChannelKey{freeKey},
								Authorities:       []xcontrol.Authority{1},
								ErrOnUnauthorized: new(true),
							}))
						},
					)
				})

				It(
					"Should write a stored channel once its authority alone is raised",
					func(ctx SpecContext) {
						cmd := db.createStored(ctx, telem.Int64T)
						keys := []cesium.ChannelKey{cmd}
						open := func(
							name string,
							authority xcontrol.Authority,
						) *storageWriter {
							GinkgoHelper()
							return MustOpen(db.OpenWriter(ctx, storageConfig{
								Channels:          keys,
								Authorities:       []xcontrol.Authority{authority},
								Start:             10 * telem.SecondTS,
								ErrOnUnauthorized: new(false),
								ControlSubject: xcontrol.Subject{
									Key:  name,
									Name: name,
								},
							}))
						}
						seq, operator := open("seq_1", 0), open("operator_1", 1)
						expectUnauthorized(seq.Write(ctx, seq.frame(keys, 10)))
						Expect(seq.SetAuthority(storageConfig{
							Channels:       keys,
							Authorities:    []xcontrol.Authority{210},
							ControlSubject: testSubject,
						})).To(Succeed())
						MustSucceed(seq.Write(ctx, seq.frame(keys, 10)))
						expectUnauthorized(
							operator.Write(ctx, operator.frame(keys, 11)),
						)
					},
				)

				Describe("Mismatched Authorization", func() {
					var (
						dataChKey, virtualChKey cesium.ChannelKey
						w1                      *storageWriter
						w2                      *storageWriter
						controlUpdates          <-chan controlUpdate
						disconnectControl       observe.Disconnect
					)
					BeforeEach(func(ctx SpecContext) {
						dataChKey = db.createStored(ctx, telem.Int64T)
						virtualChKey = GenerateChannelKey()
						Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
							Key:      virtualChKey,
							DataType: telem.Uint8T,
							Virtual:  true,
						})).To(Succeed())
						start := telem.SecondTS * 10
						By("Opening the first writer")
						w1 = MustOpen(db.OpenWriter(ctx, storageConfig{
							ControlSubject: xcontrol.Subject{Name: "Writer One"},
							Start:          start,
							Channels: []cesium.ChannelKey{
								virtualChKey,
								dataChKey,
							},
							Authorities:       []xcontrol.Authority{100},
							ErrOnUnauthorized: new(false),
						}))
						By("Opening the second writer")
						w2 = MustOpen(db.OpenWriter(ctx, storageConfig{
							Start:          start,
							ControlSubject: xcontrol.Subject{Name: "Writer Two"},
							Channels: []cesium.ChannelKey{
								dataChKey,
							},
							Authorities:       []xcontrol.Authority{0},
							ErrOnUnauthorized: new(false),
						}))
						controlUpdates, disconnectControl = observeControl(db)
						DeferCleanup(disconnectControl)
					})

					// Set up:
					// Writer 1: Virtual Channel, Persisted Channel
					// Writer 2: Persisted Channel
					//
					// Writer 1 starts of at authority 100 on all channels
					// Writer 1 writes - confirm successful receive
					// Writer 2 starts off at authority 0 on all channels
					// Writer 2 changes to authority 200
					// Writer 1 writes to virtual channel (no persisted) - confirm
					// successful write
					Specify(
						"One Virtual, One Persisted, Different Authorities, Partial Contention",
						func(ctx SpecContext) {
							By("Writing to the first writer")
							fr := MustSucceed(w1.Write(ctx, w1.frame(
								[]cesium.ChannelKey{dataChKey},
								11,
							).Append(virtualChKey, telem.NewSeriesV[uint8](1))))
							Expect(fr.Count()).To(Equal(3))

							Expect(w2.SetAuthority(storageConfig{
								Authorities: []xcontrol.Authority{200},
							})).To(Succeed())

							By("By propagating the control transfer")
							Eventually(ctx, controlUpdates).Should(Receive())

							By("Writing to the first writer")
							r := MustSucceed(w1.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{virtualChKey},
								[]telem.Series{telem.NewSeriesV[uint8](1)},
							)))
							Expect(r.Count()).To(Equal(1))
						},
					)

					It(
						"Should stream partially successful writes",
						func(ctx SpecContext) {
							Expect(w2.SetAuthority(storageConfig{
								Authorities: []xcontrol.Authority{200},
							})).To(Succeed())
							r, err := w1.Write(ctx, w1.frame(
								[]cesium.ChannelKey{dataChKey},
								11,
							).Append(virtualChKey, telem.NewSeriesV[uint8](1)))
							Expect(err).To(MatchError(xcontrol.ErrUnauthorized))
							Expect(r.Count()).To(Equal(1))
							Expect(
								r.Get(virtualChKey).Series[0],
							).To(MatchSeriesDataV[uint8](1))
						},
					)
				})

				Describe("ControlStates", func() {
					It(
						"Should report the leading control state of every channel",
						func(ctx SpecContext) {
							k1, k2, k3 := GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
							Expect(db.CreateChannel(
								ctx,
								cesiumtestutil.Channel{
									Key:      k1,
									Virtual:  true,
									DataType: telem.StringT,
								},
								cesiumtestutil.Channel{
									Key:      k2,
									DataType: telem.Int64T,
								},
								cesiumtestutil.Channel{
									Key:      k3,
									DataType: telem.Int64T,
								},
							)).To(Succeed())
							w1 := MustSucceed(db.OpenWriter(ctx, storageConfig{
								Start:    0,
								Channels: []cesium.ChannelKey{k1, k2},
								ControlSubject: xcontrol.Subject{
									Key:  "1111",
									Name: "writer1",
								},
								Authorities: []xcontrol.Authority{
									xcontrol.AuthorityAbsolute - 1,
								},
							}))
							w2 := MustSucceed(db.OpenWriter(ctx, storageConfig{
								Start:    2,
								Channels: []cesium.ChannelKey{k2, k3},
								ControlSubject: xcontrol.Subject{
									Key:  "2222",
									Name: "writer2",
								},
								Authorities: []xcontrol.Authority{
									xcontrol.AuthorityAbsolute,
								},
							}))

							t := db.ControlStates().Transfers
							Expect(t).To(HaveLen(3))
							names := lo.Map(
								t,
								func(
									t xcontrol.Transfer[cesium.ChannelKey],
									_ int,
								) string {
									return t.To.Subject.Name
								},
							)
							Expect(names).To(ConsistOf("writer1", "writer2", "writer2"))

							Expect(w1.Close()).To(Succeed())
							Expect(w2.Close()).To(Succeed())
						},
					)
				})

				Describe("OnControlUpdate", func() {
					It("Should notify handlers of acquires and releases", func(
						ctx SpecContext,
					) {
						k := GenerateChannelKey()
						Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
							Key:      k,
							Virtual:  true,
							DataType: telem.StringT,
						})).To(Succeed())
						updates, disconnect := observeControl(db)
						w := MustSucceed(db.OpenWriter(ctx, storageConfig{
							Start:    0,
							Channels: []cesium.ChannelKey{k},
							ControlSubject: xcontrol.Subject{
								Key:  "3333",
								Name: "boulder",
							},
						}))
						var acquire controlUpdate
						Eventually(ctx, updates).Should(Receive(&acquire))
						Expect(acquire.Transfers).To(HaveLen(1))
						Expect(acquire.Transfers[0].From).To(BeNil())
						Expect(
							acquire.Transfers[0].To.Subject.Name,
						).To(Equal("boulder"))

						Expect(w.Close()).To(Succeed())
						var release controlUpdate
						Eventually(ctx, updates).Should(Receive(&release))
						Expect(release.Transfers).To(HaveLen(1))
						Expect(release.Transfers[0].To).To(BeNil())
						Expect(
							release.Transfers[0].From.Subject.Name,
						).To(Equal("boulder"))

						disconnect()
						w2 := MustSucceed(db.OpenWriter(ctx, storageConfig{
							Start:    0,
							Channels: []cesium.ChannelKey{k},
							ControlSubject: xcontrol.Subject{
								Key:  "4444",
								Name: "denver",
							},
						}))
						Expect(w2.Close()).To(Succeed())
						Consistently(updates).ShouldNot(Receive())
					})
				})
			})
		})
	}
})
