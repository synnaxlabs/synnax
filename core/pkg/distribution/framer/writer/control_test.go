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
					idxCh  cesium.ChannelKey
					dataCh cesium.ChannelKey
					keys   []cesium.ChannelKey
				)
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					db = mustOpenDBOnFS(ctx, fs)
				})
				BeforeEach(func(ctx SpecContext) {
					idxCh, dataCh = GenerateChannelKey(), GenerateChannelKey()
					keys = []cesium.ChannelKey{idxCh, dataCh}
					Expect(db.CreateChannel(
						ctx,
						cesiumtestutil.Channel{
							Key:      idxCh,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						cesiumtestutil.Channel{
							Key:      dataCh,
							DataType: telem.Int16T,
							Index:    idxCh,
						},
					)).To(Succeed())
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
				frame := func(seconds ...telem.TimeStamp) telem.Frame[cesium.ChannelKey] {
					values := make([]int16, len(seconds))
					for i, s := range seconds {
						seconds[i] = s * telem.SecondTS
						values[i] = int16(s)
					}
					return telem.MultiFrame(keys, []telem.Series{
						telem.NewSeries(seconds),
						telem.NewSeries(values),
					})
				}
				It(
					"Should fill a gap before the session of a live writer",
					func(ctx SpecContext) {
						live := openLive(ctx, 1)
						MustSucceed(live.Write(ctx, frame(10, 11)))
						MustSucceed(live.Commit(ctx))
						w := MustSucceed(
							db.OpenWriter(ctx, persistConfig(1*telem.SecondTS)),
						)
						MustSucceed(w.Write(ctx, frame(1, 2, 3)))
						MustSucceed(w.Commit(ctx))
						Expect(w.Close()).To(Succeed())
						MustSucceed(live.Write(ctx, frame(12)))
						MustSucceed(live.Commit(ctx))
						Expect(live.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, dataCh))
						Expect(f.Get(dataCh).Series).To(HaveLen(2))
						Expect(f.Get(dataCh).Series[0]).
							To(MatchSeriesDataV[int16](1, 2, 3))
						Expect(f.Get(dataCh).Series[1]).
							To(MatchSeriesDataV[int16](10, 11, 12))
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
						MustSucceed(live.Write(ctx, frame(10)))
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
						MustSucceed(w.Write(ctx, frame(1, 10)))
						Expect(w.Commit(ctx)).Error().To(And(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring(fmt.Sprintf(
								"cannot write to time range %v because writer "+
									"[Live]<live> holds it",
								(10*telem.SecondTS).Range(10*telem.SecondTS+1),
							))),
						))
						Expect(w.Close()).To(MatchError(validate.ErrValidation))
						MustSucceed(live.Write(ctx, frame(10, 11)))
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
					MustSucceed(w.Write(ctx, frame(1, 2)))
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
						MustSucceed(w.Write(ctx, frame(1, 2)))
						MustSucceed(w.Commit(ctx))
						Expect(w.Close()).To(Succeed())
						Consistently(updates).ShouldNot(Receive())
						u := db.ControlStates()
						Expect(u.Transfers).To(HaveLen(2))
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
						expectUnauthorized(live.Write(ctx, frame(20)))
						MustSucceed(operator.Write(ctx, frame(21, 22)))
						MustSucceed(operator.Commit(ctx))
						MustSucceed(w.Write(ctx, frame(1, 30)))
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
							To(MatchSeriesDataV[int16](21, 22))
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
						expectUnauthorized(w.Write(ctx, frame(1, 2)))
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
						cfg.Channels = append(keys, cmd)
						w := MustSucceed(db.OpenWriter(ctx, cfg))
						MustSucceed(
							w.Write(ctx, telem.MultiFrame(cfg.Channels, []telem.Series{
								telem.NewSeriesV(1 * telem.SecondTS),
								telem.NewSeriesV[int16](1),
								telem.NewSeriesV[int64](2),
							})),
						)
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
							To(MatchSeriesDataV[int16](1))
					},
				)
			})

			Describe("Commit without control", func() {
				var (
					db  *testDB
					idx cesium.ChannelKey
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
				createIndex := func(ctx SpecContext) cesium.ChannelKey {
					GinkgoHelper()
					key := GenerateChannelKey()
					Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
						Key:      key,
						DataType: telem.TimestampT,
						IsIndex:  true,
					})).To(Succeed())
					return key
				}
				frame := func(seconds ...telem.TimeStamp) telem.Frame[cesium.ChannelKey] {
					return telem.UnaryFrame(idx, telem.NewSeriesSecondsTSV(seconds...))
				}
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					db = mustOpenDBOnFS(ctx, fs)
				})
				BeforeEach(func(ctx SpecContext) { idx = createIndex(ctx) })

				It(
					"Should report a commit without control",
					func(ctx SpecContext) {
						low := open(ctx, "low", 1, idx)
						MustSucceed(low.Write(ctx, frame(10, 11)))
						Expect(
							MustSucceed(low.Commit(ctx)),
						).To(Equal(11*telem.SecondTS + 1))
						MustSucceed(low.Write(ctx, frame(12, 13)))
						high := open(ctx, "high", 2, idx)
						Expect(low.Commit(ctx)).Error().
							To(MatchError(xcontrol.ErrUnauthorized))
						Expect(high.Close()).To(Succeed())
						MustSucceed(low.Write(ctx, frame(14)))
						Expect(
							MustSucceed(low.Commit(ctx)),
						).To(Equal(14*telem.SecondTS + 1))
						Expect(low.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx))
						Expect(f.Get(idx).Len()).To(Equal(int64(5)))
					},
				)
				It(
					"Should report a commit after a rejected write",
					func(ctx SpecContext) {
						low := open(ctx, "low", 1, idx)
						MustSucceed(low.Write(ctx, frame(10)))
						MustSucceed(low.Commit(ctx))
						high := open(ctx, "high", 2, idx)
						expectUnauthorized(low.Write(ctx, frame(11)))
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
							Channels:       []cesium.ChannelKey{idx},
							Authorities:    []xcontrol.Authority{1},
						}))
						MustSucceed(low.Write(ctx, frame(10)))
						MustSucceed(low.Commit(ctx))
						high := open(ctx, "high", 2, idx)
						expectUnauthorized(low.Write(ctx, frame(11)))
						Expect(low.SetAuthority(storageConfig{
							Authorities: []xcontrol.Authority{1},
						})).To(Succeed())
						Expect(high.Close()).To(Succeed())
						MustSucceed(low.Write(ctx, frame(12)))
						Expect(
							MustSucceed(low.Commit(ctx)),
						).To(Equal(12*telem.SecondTS + 1))
						MustSucceed(low.Write(ctx, frame(13)))
						Expect(
							MustSucceed(low.Commit(ctx)),
						).To(Equal(13*telem.SecondTS + 1))
						Expect(low.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx))
						Expect(f.Get(idx).Len()).To(Equal(int64(3)))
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
						high := open(ctx, "high", xcontrol.AuthorityAbsolute, idx)
						Expect(db.Write(ctx, 10*telem.SecondTS, frame(10))).
							To(MatchError(xcontrol.ErrUnauthorized))
						Expect(high.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx))
						Expect(f.HasData()).To(BeFalse())
					},
				)
				It(
					"Should not report control of a channel the writer never wrote to",
					func(ctx SpecContext) {
						controlled := createIndex(ctx)
						low := open(ctx, "low", 1, controlled, idx)
						high := open(ctx, "high", 2, idx)
						MustSucceed(low.Write(ctx, telem.UnaryFrame(
							controlled,
							telem.NewSeriesSecondsTSV(10),
						)))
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
					"Should still commit the indexes under control",
					func(ctx SpecContext) {
						// Indexes commit in map order, so this tries both orders.
						for range 64 {
							controlled := createIndex(ctx)
							keys := []cesium.ChannelKey{controlled, idx}
							low := open(ctx, "low", 1, keys...)
							MustSucceed(
								low.Write(ctx, telem.MultiFrame(keys, []telem.Series{
									telem.NewSeriesSecondsTSV(10),
									telem.NewSeriesSecondsTSV(10),
								})),
							)
							high := open(ctx, "high", 2, idx)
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
					idx, d1, d2 cesium.ChannelKey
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
				stamp := func(ctx SpecContext, seconds ...telem.TimeStamp) {
					GinkgoHelper()
					clock := open(ctx, "clock", xcontrol.AuthorityAbsolute, idx)
					MustSucceed(clock.Write(
						ctx,
						telem.UnaryFrame(idx, telem.NewSeriesSecondsTSV(seconds...)),
					))
					MustSucceed(clock.Commit(ctx))
					Expect(clock.Close()).To(Succeed())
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
					idx, d1, d2 = GenerateChannelKey(),
						GenerateChannelKey(),
						GenerateChannelKey()
					Expect(db.CreateChannel(
						ctx,
						cesiumtestutil.Channel{
							Key:      idx,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						cesiumtestutil.Channel{
							Key:      d1,
							DataType: telem.Int64T,
							Index:    idx,
						},
						cesiumtestutil.Channel{
							Key:      d2,
							DataType: telem.Int64T,
							Index:    idx,
						},
					)).To(Succeed())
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
							low := open(ctx, "low", 1, d1, d2)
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
							low := open(ctx, "low", 1, d1)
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
						low := open(ctx, "low", 1, d1, d2)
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
						keys := []cesium.ChannelKey{idx, d1}
						low := open(ctx, "low", 1, keys...)
						MustSucceed(
							low.Write(ctx, telem.MultiFrame(keys, []telem.Series{
								telem.NewSeriesSecondsTSV(10, 11),
								telem.NewSeriesV[int64](1, 2),
							})),
						)
						Expect(MustSucceed(low.Commit(ctx))).
							To(Equal(11*telem.SecondTS + 1))
						MustSucceed(
							low.Write(ctx, telem.MultiFrame(keys, []telem.Series{
								telem.NewSeriesSecondsTSV(12),
								telem.NewSeriesV[int64](3),
							})),
						)
						high := open(ctx, "high", 2, d1)
						Expect(low.Commit(ctx)).Error().
							To(MatchError(xcontrol.ErrUnauthorized))
						Expect(low.Close()).To(Succeed())
						Expect(high.Close()).To(Succeed())
						Expect(read(ctx, telem.TimeRangeMax, d1)).
							To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
					},
				)
				It(
					"Should drop at close a moved channel that waits for the "+
						"uncommitted stamps of its writer",
					func(ctx SpecContext) {
						keys := []cesium.ChannelKey{idx, d1}
						low := open(ctx, "low", 1, keys...)
						MustSucceed(
							low.Write(ctx, telem.MultiFrame(keys, []telem.Series{
								telem.NewSeriesSecondsTSV(10, 11),
								telem.NewSeriesV[int64](1, 2),
							})),
						)
						high := open(ctx, "high", 2, d1)
						Expect(low.Close()).To(Succeed())
						Expect(high.Close()).To(Succeed())
						Expect(read(ctx, telem.TimeRangeMax, idx)).To(BeEmpty())
						Expect(read(ctx, telem.TimeRangeMax, d1)).To(BeEmpty())
					},
				)
				DescribeTable(
					"Should store nothing at close on a channel that the writer never "+
						"controlled, when its holder closes in control with no commit",
					func(ctx SpecContext, holderStamps, onClock bool) {
						holderKeys := []cesium.ChannelKey{d1}
						written := telem.UnaryFrame(d1, telem.NewSeriesV[int64](1, 2))
						if holderStamps {
							holderKeys = []cesium.ChannelKey{idx, d1}
							written = telem.MultiFrame(holderKeys, []telem.Series{
								telem.NewSeriesSecondsTSV(10, 11),
								telem.NewSeriesV[int64](1, 2),
							})
						} else {
							stamp(ctx, 10, 11)
						}
						never := d1
						if onClock {
							never = idx
						}
						holder := open(ctx, "holder", 2, holderKeys...)
						MustSucceed(holder.Write(ctx, written))
						low := open(ctx, "low", 1, never)
						Expect(low.Close()).To(Succeed())
						Expect(holder.Close()).To(Succeed())
						Expect(read(ctx, telem.TimeRangeMax, never)).To(BeEmpty())
						Expect(read(ctx, telem.TimeRangeMax, d1)).To(BeEmpty())
					},
					Entry("on a data channel", false, false),
					Entry(
						"on a data channel whose stamps the holder did not commit",
						true,
						false,
					),
					Entry("on the clock", true, true),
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
							var (
								indexChKey = GenerateChannelKey()
								dataChKey  = GenerateChannelKey()
							)
							Expect(db.CreateChannel(
								ctx,
								cesiumtestutil.Channel{
									Key:      indexChKey,
									DataType: telem.TimestampT,
									IsIndex:  true,
								},
								cesiumtestutil.Channel{
									Key:      dataChKey,
									DataType: telem.Int16T,
									Index:    indexChKey,
								},
							)).To(Succeed())
							start := telem.SecondTS * 10
							By("Opening the first writer")
							w1 := MustSucceed(db.OpenWriter(ctx, storageConfig{
								ControlSubject: xcontrol.Subject{Name: "Writer One"},
								Start:          start,
								Channels: []cesium.ChannelKey{
									indexChKey,
									dataChKey,
								},
								Authorities: []xcontrol.Authority{
									xcontrol.AuthorityAbsolute - 2,
								},
								ErrOnUnauthorized: new(false),
							}))
							By("Opening the second writer")
							w2 := MustSucceed(db.OpenWriter(ctx, storageConfig{
								Start:          start,
								ControlSubject: xcontrol.Subject{Name: "Writer Two"},
								Channels: []cesium.ChannelKey{
									indexChKey,
									dataChKey,
								},
								Authorities: []xcontrol.Authority{
									xcontrol.AuthorityAbsolute - 2,
								},
								ErrOnUnauthorized: new(false),
							}))
							updates, disconnect := observeControl(db)
							defer disconnect()

							By("Writing to the first writer")
							MustSucceed(w1.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{indexChKey, dataChKey},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(10, 11, 12),
									telem.NewSeriesV[int16](1, 2, 3),
								},
							)))
							MustSucceed(w1.Commit(ctx))

							By("Failing to write to the second writer")
							w2Frame := telem.MultiFrame(
								[]cesium.ChannelKey{indexChKey, dataChKey},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(13, 14, 15),
									telem.NewSeriesV[int16](4, 5, 6),
								},
							)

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
								MatchSeriesDataV[int16](1, 2, 3),
								MatchSeriesDataV[int16](4, 5, 6),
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

				// A writer that writes both a data channel and its index must
				// gain control of the index when SetAuthority names only the
				// data channel, since a data sample cannot be written without
				// its timestamp.
				Describe("SetAuthority index propagation", func() {
					It(
						"Should raise an explicitly written index when its data channel is raised",
						func(ctx SpecContext) {
							var (
								idx = GenerateChannelKey()
								cmd = GenerateChannelKey()
							)
							Expect(db.CreateChannel(
								ctx,
								cesiumtestutil.Channel{
									Key:      idx,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesiumtestutil.Channel{
									Key:      cmd,
									Index:    idx,
									DataType: telem.Uint8T,
								},
							)).To(Succeed())

							seq := MustOpen(db.OpenWriter(ctx, storageConfig{
								Channels: []cesium.ChannelKey{idx, cmd},
								Authorities: []xcontrol.Authority{
									xcontrol.Authority(0),
								},
								Start:             10 * telem.SecondTS,
								ErrOnUnauthorized: new(false),
								ControlSubject: xcontrol.Subject{
									Key:  "seq_1",
									Name: "seq_1",
								},
							}))
							operator := MustOpen(db.OpenWriter(
								ctx,
								storageConfig{
									Channels: []cesium.ChannelKey{idx, cmd},
									Authorities: []xcontrol.Authority{
										xcontrol.Authority(1),
									},
									Start:             10 * telem.SecondTS,
									ErrOnUnauthorized: new(false),
									ControlSubject: xcontrol.Subject{
										Key:  "operator_1",
										Name: "operator_1",
									},
								},
							))

							seqFrame := telem.MultiFrame(
								[]cesium.ChannelKey{idx, cmd},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(10),
									telem.NewSeriesV[uint8](1),
								},
							)
							expectUnauthorized(seq.Write(ctx, seqFrame))

							Expect(seq.SetAuthority(storageConfig{
								Channels: []cesium.ChannelKey{cmd},
								Authorities: []xcontrol.Authority{
									xcontrol.Authority(210),
								},
								ControlSubject: testSubject,
							})).To(Succeed())

							MustSucceed(seq.Write(ctx, seqFrame))
							expectUnauthorized(operator.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{idx, cmd},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(11),
									telem.NewSeriesV[uint8](0),
								},
							)))
						},
					)

					It(
						"Should track the max across data channels sharing an explicit index",
						func(ctx SpecContext) {
							var (
								idx  = GenerateChannelKey()
								cmdA = GenerateChannelKey()
								cmdB = GenerateChannelKey()
							)
							Expect(db.CreateChannel(
								ctx,
								cesiumtestutil.Channel{
									Key:      idx,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesiumtestutil.Channel{
									Key:      cmdA,
									Index:    idx,
									DataType: telem.Uint8T,
								},
								cesiumtestutil.Channel{
									Key:      cmdB,
									Index:    idx,
									DataType: telem.Uint8T,
								},
							)).To(Succeed())

							seq := MustOpen(db.OpenWriter(ctx, storageConfig{
								Channels: []cesium.ChannelKey{idx, cmdA, cmdB},
								Authorities: []xcontrol.Authority{
									xcontrol.Authority(0),
								},
								Start:             10 * telem.SecondTS,
								ErrOnUnauthorized: new(false),
								ControlSubject: xcontrol.Subject{
									Key:  "seq_2",
									Name: "seq_2",
								},
							}))
							operator := MustOpen(db.OpenWriter(
								ctx,
								storageConfig{
									Channels: []cesium.ChannelKey{idx},
									Authorities: []xcontrol.Authority{
										xcontrol.Authority(1),
									},
									Start:             10 * telem.SecondTS,
									ErrOnUnauthorized: new(false),
									ControlSubject: xcontrol.Subject{
										Key:  "operator_2",
										Name: "operator_2",
									},
								},
							))

							MustSucceed(operator.Write(ctx, telem.UnaryFrame(
								idx, telem.NewSeriesSecondsTSV(10),
							)))

							Expect(seq.SetAuthority(storageConfig{
								Channels: []cesium.ChannelKey{cmdA},
								Authorities: []xcontrol.Authority{
									xcontrol.Authority(210),
								},
								ControlSubject: testSubject,
							})).To(Succeed())
							expectUnauthorized(operator.Write(ctx, telem.UnaryFrame(
								idx, telem.NewSeriesSecondsTSV(11),
							)))

							Expect(seq.SetAuthority(storageConfig{
								Channels: []cesium.ChannelKey{cmdA},
								Authorities: []xcontrol.Authority{
									xcontrol.Authority(0),
								},
								ControlSubject: testSubject,
							})).To(Succeed())
							MustSucceed(operator.Write(ctx, telem.UnaryFrame(
								idx, telem.NewSeriesSecondsTSV(12),
							)))
						},
					)

					It(
						"Should propagate one call across channels with shared and own indexes",
						func(ctx SpecContext) {
							var (
								sharedIdx = GenerateChannelKey()
								cmdA      = GenerateChannelKey()
								cmdB      = GenerateChannelKey()
								ownIdx    = GenerateChannelKey()
								cmdC      = GenerateChannelKey()
							)
							Expect(db.CreateChannel(
								ctx,
								cesiumtestutil.Channel{
									Key:      sharedIdx,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesiumtestutil.Channel{
									Key:      cmdA,
									Index:    sharedIdx,
									DataType: telem.Uint8T,
								},
								cesiumtestutil.Channel{
									Key:      cmdB,
									Index:    sharedIdx,
									DataType: telem.Uint8T,
								},
								cesiumtestutil.Channel{
									Key:      ownIdx,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesiumtestutil.Channel{
									Key:      cmdC,
									Index:    ownIdx,
									DataType: telem.Uint8T,
								},
							)).To(Succeed())

							seq := MustOpen(db.OpenWriter(ctx, storageConfig{
								Channels: []cesium.ChannelKey{
									sharedIdx, cmdA, cmdB, ownIdx, cmdC,
								},
								Authorities: []xcontrol.Authority{
									xcontrol.Authority(0),
								},
								Start:             10 * telem.SecondTS,
								ErrOnUnauthorized: new(false),
								ControlSubject: xcontrol.Subject{
									Key:  "seq_4",
									Name: "seq_4",
								},
							}))
							operator := MustOpen(db.OpenWriter(
								ctx,
								storageConfig{
									Channels: []cesium.ChannelKey{sharedIdx, ownIdx},
									Authorities: []xcontrol.Authority{
										xcontrol.Authority(1),
									},
									Start:             10 * telem.SecondTS,
									ErrOnUnauthorized: new(false),
									ControlSubject: xcontrol.Subject{
										Key:  "operator_4",
										Name: "operator_4",
									},
								},
							))

							MustSucceed(operator.Write(ctx, telem.UnaryFrame(
								sharedIdx, telem.NewSeriesSecondsTSV(10),
							)))
							MustSucceed(operator.Write(ctx, telem.UnaryFrame(
								ownIdx, telem.NewSeriesSecondsTSV(10),
							)))

							Expect(seq.SetAuthority(storageConfig{
								Channels: []cesium.ChannelKey{cmdA, cmdC},
								Authorities: []xcontrol.Authority{
									xcontrol.Authority(210),
									xcontrol.Authority(150),
								},
								ControlSubject: testSubject,
							})).To(Succeed())
							expectUnauthorized(operator.Write(ctx, telem.UnaryFrame(
								sharedIdx, telem.NewSeriesSecondsTSV(11),
							)))
							expectUnauthorized(operator.Write(ctx, telem.UnaryFrame(
								ownIdx, telem.NewSeriesSecondsTSV(11),
							)))

							Expect(seq.SetAuthority(storageConfig{
								Channels: []cesium.ChannelKey{cmdA},
								Authorities: []xcontrol.Authority{
									xcontrol.Authority(0),
								},
								ControlSubject: testSubject,
							})).To(Succeed())
							MustSucceed(operator.Write(ctx, telem.UnaryFrame(
								sharedIdx, telem.NewSeriesSecondsTSV(12),
							)))
							expectUnauthorized(operator.Write(ctx, telem.UnaryFrame(
								ownIdx, telem.NewSeriesSecondsTSV(12),
							)))

							Expect(seq.SetAuthority(storageConfig{
								Channels: []cesium.ChannelKey{cmdC},
								Authorities: []xcontrol.Authority{
									xcontrol.Authority(0),
								},
								ControlSubject: testSubject,
							})).To(Succeed())
							MustSucceed(operator.Write(ctx, telem.UnaryFrame(
								ownIdx, telem.NewSeriesSecondsTSV(13),
							)))
						},
					)

					It(
						"Should leave the index alone when explicitly named in the same call",
						func(ctx SpecContext) {
							var (
								idx = GenerateChannelKey()
								cmd = GenerateChannelKey()
							)
							Expect(db.CreateChannel(
								ctx,
								cesiumtestutil.Channel{
									Key:      idx,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesiumtestutil.Channel{
									Key:      cmd,
									Index:    idx,
									DataType: telem.Uint8T,
								},
							)).To(Succeed())

							seq := MustOpen(db.OpenWriter(ctx, storageConfig{
								Channels: []cesium.ChannelKey{idx, cmd},
								Authorities: []xcontrol.Authority{
									xcontrol.Authority(0),
								},
								Start:             10 * telem.SecondTS,
								ErrOnUnauthorized: new(false),
								ControlSubject: xcontrol.Subject{
									Key:  "seq_3",
									Name: "seq_3",
								},
							}))
							MustOpen(db.OpenWriter(ctx, storageConfig{
								Channels: []cesium.ChannelKey{idx, cmd},
								Authorities: []xcontrol.Authority{
									xcontrol.Authority(50),
								},
								Start:             10 * telem.SecondTS,
								ErrOnUnauthorized: new(false),
								ControlSubject: xcontrol.Subject{
									Key:  "operator_3",
									Name: "operator_3",
								},
							}))

							Expect(seq.SetAuthority(storageConfig{
								Channels: []cesium.ChannelKey{cmd, idx},
								Authorities: []xcontrol.Authority{
									xcontrol.Authority(210),
									xcontrol.Authority(5),
								},
								ControlSubject: testSubject,
							})).To(Succeed())

							expectUnauthorized(seq.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{idx, cmd},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(10),
									telem.NewSeriesV[uint8](1),
								},
							)))
						},
					)

					It(
						"Should leave an index alone when the call names no data channel of it",
						func(ctx SpecContext) {
							var (
								idxA = GenerateChannelKey()
								cmdA = GenerateChannelKey()
								idxB = GenerateChannelKey()
								cmdB = GenerateChannelKey()
							)
							Expect(db.CreateChannel(
								ctx,
								cesiumtestutil.Channel{
									Key:      idxA,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesiumtestutil.Channel{
									Key:      cmdA,
									Index:    idxA,
									DataType: telem.Uint8T,
								},
								cesiumtestutil.Channel{
									Key:      idxB,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesiumtestutil.Channel{
									Key:      cmdB,
									Index:    idxB,
									DataType: telem.Uint8T,
								},
							)).To(Succeed())

							seq := MustOpen(db.OpenWriter(ctx, storageConfig{
								Channels: []cesium.ChannelKey{idxA, cmdA, idxB, cmdB},
								Authorities: []xcontrol.Authority{
									xcontrol.Authority(0),
								},
								Start:             10 * telem.SecondTS,
								ErrOnUnauthorized: new(false),
								ControlSubject: xcontrol.Subject{
									Key:  "seq_5",
									Name: "seq_5",
								},
							}))
							operator := MustOpen(db.OpenWriter(
								ctx,
								storageConfig{
									Channels: []cesium.ChannelKey{idxB},
									Authorities: []xcontrol.Authority{
										xcontrol.Authority(1),
									},
									Start:             10 * telem.SecondTS,
									ErrOnUnauthorized: new(false),
									ControlSubject: xcontrol.Subject{
										Key:  "operator_5",
										Name: "operator_5",
									},
								},
							))
							MustSucceed(operator.Write(ctx, telem.UnaryFrame(
								idxB, telem.NewSeriesSecondsTSV(10),
							)))

							Expect(seq.SetAuthority(storageConfig{
								Channels: []cesium.ChannelKey{idxB},
								Authorities: []xcontrol.Authority{
									xcontrol.Authority(210),
								},
								ControlSubject: testSubject,
							})).To(Succeed())
							expectUnauthorized(operator.Write(ctx, telem.UnaryFrame(
								idxB, telem.NewSeriesSecondsTSV(11),
							)))

							Expect(seq.SetAuthority(storageConfig{
								Channels: []cesium.ChannelKey{cmdA},
								Authorities: []xcontrol.Authority{
									xcontrol.Authority(100),
								},
								ControlSubject: testSubject,
							})).To(Succeed())
							expectUnauthorized(operator.Write(ctx, telem.UnaryFrame(
								idxB, telem.NewSeriesSecondsTSV(12),
							)))
						},
					)
				})

				Describe("Mismatched Authorization", func() {
					var (
						indexChKey, dataChKey, virtualChKey cesium.ChannelKey
						w1                                  *storageWriter
						w2                                  *storageWriter
						controlUpdates                      <-chan controlUpdate
						disconnectControl                   observe.Disconnect
					)
					BeforeEach(func(ctx SpecContext) {
						indexChKey = GenerateChannelKey()
						dataChKey = GenerateChannelKey()
						virtualChKey = GenerateChannelKey()
						Expect(db.CreateChannel(
							ctx,
							cesiumtestutil.Channel{
								Key:      indexChKey,
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
							cesiumtestutil.Channel{
								Key:      dataChKey,
								DataType: telem.Int16T,
								Index:    indexChKey,
							},
							cesiumtestutil.Channel{
								Key:      virtualChKey,
								DataType: telem.Uint8T,
								Virtual:  true,
							},
						)).To(Succeed())
						start := telem.SecondTS * 10
						By("Opening the first writer")
						w1 = MustOpen(db.OpenWriter(ctx, storageConfig{
							ControlSubject: xcontrol.Subject{Name: "Writer One"},
							Start:          start,
							Channels: []cesium.ChannelKey{
								virtualChKey,
								indexChKey,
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
								indexChKey,
								dataChKey,
							},
							Authorities:       []xcontrol.Authority{0},
							ErrOnUnauthorized: new(false),
						}))
						controlUpdates, disconnectControl = observeControl(db)
						DeferCleanup(disconnectControl)
					})

					// Set up:
					// Writer 1: Virtual Channel, Persisted Channel, Persisted Channel
					// Index
					// Writer 2: Persisted Channel, Persisted Channel Index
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
							fr := MustSucceed(w1.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{
									virtualChKey,
									indexChKey,
									dataChKey,
								},
								[]telem.Series{
									telem.NewSeriesV[uint8](1),
									telem.NewSeriesSecondsTSV(11),
									telem.NewSeriesV[int16](2),
								},
							)))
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
							r, err := w1.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{
									virtualChKey,
									indexChKey,
									dataChKey,
								},
								[]telem.Series{
									telem.NewSeriesV[uint8](1),
									telem.NewSeriesSecondsTSV(11),
									telem.NewSeriesV[int16](2),
								},
							))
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
									DataType: telem.TimestampT,
									IsIndex:  true,
								},
								cesiumtestutil.Channel{
									Key:      k3,
									DataType: telem.Int64T,
									Index:    k2,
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
