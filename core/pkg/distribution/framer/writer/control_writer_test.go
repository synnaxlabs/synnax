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
	"regexp"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer control moved from Cesium", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var db *testDB
			BeforeEach(func(ctx SpecContext) { db = mustOpenDBOnFS(ctx, openFS()) })

			It(
				"Should leave the samples of another writer uncommitted when a commit skips them",
				func(ctx SpecContext) {
					ix, x, iy, y := GenerateChannelKey(), GenerateChannelKey(),
						GenerateChannelKey(), GenerateChannelKey()
					Expect(db.CreateChannel(
						ctx,
						cesium.Channel{
							Key:      ix,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						cesium.Channel{
							Key:      x,
							Index:    ix,
							DataType: telem.Int64T,
						},
						cesium.Channel{
							Key:      iy,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						cesium.Channel{
							Key:      y,
							Index:    iy,
							DataType: telem.Int64T,
						},
					)).To(Succeed())
					keys := []cesium.ChannelKey{ix, x, iy, y}
					fr := func(values ...int64) cesium.Frame {
						stamps := make([]telem.TimeStamp, len(values))
						for i, v := range values {
							stamps[i] = telem.TimeStamp(v) * telem.SecondTS
						}
						return telem.MultiFrame(keys, []telem.Series{
							telem.NewSeries(stamps),
							telem.NewSeries(values),
							telem.NewSeries(stamps),
							telem.NewSeries(values),
						})
					}
					a := MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: control.Subject{Key: "a", Name: "a"},
						Channels:       keys,
						Start:          10 * telem.SecondTS,
						Authorities:    []control.Authority{100},
					}))
					MustSucceed(a.Write(ctx, fr(10, 11)))
					b := MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: control.Subject{Key: "b", Name: "b"},
						Channels:       keys,
						Start:          10 * telem.SecondTS,
						Authorities:    []control.Authority{50, 50, 200, 200},
					}))
					expectUnauthorized(b.Write(ctx, fr(12)))
					MustSucceed(b.Commit(ctx))
					Expect(
						MustSucceed(db.Read(ctx, telem.TimeRangeMax, x)).Get(x).Len(),
					).
						To(BeZero())
					Expect(
						MustSucceed(db.Read(ctx, telem.TimeRangeMax, y)).Get(y).Len(),
					).
						To(Equal(int64(3)))
					MustSucceed(a.Commit(ctx))
					series := MustSucceed(
						db.Read(ctx, telem.TimeRangeMax, x),
					).Get(x).
						Series
					Expect(series).To(HaveLen(1))
					Expect(series[0]).To(MatchSeriesDataV[int64](10, 11))
					Expect(b.Close()).To(Succeed())
					Expect(a.Close()).To(Succeed())
				},
			)
			It(
				"Should refuse a commit while samples remain on a channel that "+
					"another writer stored only in part",
				func(ctx SpecContext) {
					ix, x, iy, y := GenerateChannelKey(), GenerateChannelKey(),
						GenerateChannelKey(), GenerateChannelKey()
					Expect(db.CreateChannel(
						ctx,
						cesium.Channel{
							Key:      ix,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						cesium.Channel{
							Key:      x,
							Index:    ix,
							DataType: telem.Int64T,
						},
						cesium.Channel{
							Key:      iy,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						cesium.Channel{
							Key:      y,
							Index:    iy,
							DataType: telem.Int64T,
						},
					)).To(Succeed())
					keys := []cesium.ChannelKey{ix, x, iy, y}
					fr := func(values ...int64) cesium.Frame {
						stamps := make([]telem.TimeStamp, len(values))
						for i, v := range values {
							stamps[i] = telem.TimeStamp(v) * telem.SecondTS
						}
						return telem.MultiFrame(keys, []telem.Series{
							telem.NewSeries(stamps),
							telem.NewSeries(values),
							telem.NewSeries(stamps),
							telem.NewSeries(values),
						})
					}
					takeY := func(key string) *storageWriter {
						GinkgoHelper()
						return MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: control.Subject{Key: key, Name: key},
							Channels:       keys,
							Start:          10 * telem.SecondTS,
							Authorities:    []control.Authority{50, 50, 200, 200},
						}))
					}
					a := MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: control.Subject{Key: "a", Name: "a"},
						Channels:       keys,
						Start:          10 * telem.SecondTS,
						Authorities:    []control.Authority{100},
					}))
					MustSucceed(a.Write(ctx, fr(10, 11)))
					b := takeY("b")
					expectUnauthorized(b.Write(ctx, fr(12)))
					MustSucceed(b.Commit(ctx))
					Expect(b.Close()).To(Succeed())
					MustSucceed(a.Write(ctx, fr(13)))
					c := takeY("c")
					Expect(
						a.Commit(ctx),
					).Error().
						To(MatchError(control.ErrUnauthorized))
					Expect(
						MustSucceed(db.Read(ctx, telem.TimeRangeMax, y)).Get(y).Data(),
					).To(Equal(telem.NewSeriesV[int64](10, 11, 12).Data))
					Expect(c.Close()).To(Succeed())
					Expect(a.Close()).To(Succeed())
				},
			)
			It(
				"Should write nothing of a group whose index the writer does not control",
				func(ctx SpecContext) {
					idx, data := GenerateChannelKey(), GenerateChannelKey()
					Expect(db.CreateChannel(
						ctx,
						cesium.Channel{
							Key:      idx,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						cesium.Channel{
							Key:      data,
							Index:    idx,
							DataType: telem.Int64T,
						},
					)).To(Succeed())
					keys := []cesium.ChannelKey{idx, data}
					holder := MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: control.Subject{Key: "holder", Name: "holder"},
						Channels:       keys,
						Start:          10 * telem.SecondTS,
						Authorities:    []control.Authority{100},
					}))
					w := MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: control.Subject{
							Key:  "data_only",
							Name: "data_only",
						},
						Channels:    keys,
						Start:       10 * telem.SecondTS,
						Authorities: []control.Authority{50, 200},
					}))
					expectUnauthorized(
						w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
							telem.NewSeriesSecondsTSV(10, 11),
							telem.NewSeriesV[int64](1, 2),
						})),
					)
					MustSucceed(w.Commit(ctx))
					Expect(
						MustSucceed(
							db.Read(ctx, telem.TimeRangeMax, data),
						).Get(data).
							Len(),
					).
						To(BeZero())
					// The holder takes the data channel and commits. No sample of the
					// refused write may reach that commit.
					Expect(w.Close()).To(Succeed())
					MustSucceed(holder.Write(ctx, telem.MultiFrame(keys, []telem.Series{
						telem.NewSeriesSecondsTSV(12, 13),
						telem.NewSeriesV[int64](7, 8),
					})))
					MustSucceed(holder.Commit(ctx))
					Expect(
						MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data).
							Series,
					).To(HaveExactElements(MatchSeriesDataV[int64](7, 8)))
					Expect(holder.Close()).To(Succeed())
				},
			)

			Describe("Write Authority", func() {
				DescribeTable(
					"Should reject an authority count that does not match the channels",
					func(
						ctx SpecContext,
						channels func(idx, d1, d2 cesium.ChannelKey) []cesium.ChannelKey,
						authorities []control.Authority,
					) {
						idx := GenerateChannelKey()
						d1, d2 := GenerateChannelKey(), GenerateChannelKey()
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      idx,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Key:      d1,
								Index:    idx,
								DataType: telem.Int64T,
							},
							cesium.Channel{
								Key:      d2,
								Index:    idx,
								DataType: telem.Int64T,
							},
						)).To(Succeed())
						w := MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: testSubject,
							Channels:       []cesium.ChannelKey{idx, d1, d2},
							Start:          10 * telem.SecondTS,
						}))
						Expect(w.SetAuthority(storageConfig{
							Channels:    channels(idx, d1, d2),
							Authorities: authorities,
						})).To(MatchError(validate.ErrValidation))
						Expect(w.Close()).To(MatchError(validate.ErrValidation))
					},
					Entry(
						"fewer authorities than channels",
						func(idx, d1, d2 cesium.ChannelKey) []cesium.ChannelKey {
							return []cesium.ChannelKey{idx, d1, d2}
						},
						[]control.Authority{10, 200},
					),
					Entry(
						"more authorities than channels",
						func(idx, d1, d2 cesium.ChannelKey) []cesium.ChannelKey {
							return []cesium.ChannelKey{idx, d1}
						},
						[]control.Authority{10, 200, 30},
					),
					Entry(
						"several authorities with no channels",
						func(idx, d1, d2 cesium.ChannelKey) []cesium.ChannelKey {
							return nil
						},
						[]control.Authority{10, 200},
					),
				)

				It("Should set the authority of writers", func(ctx SpecContext) {
					var (
						key  = GenerateChannelKey()
						key2 = GenerateChannelKey()
					)
					By("Creating a channel")
					Expect(db.CreateChannel(
						ctx,
						cesium.Channel{
							Key:      key,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						cesium.Channel{
							Key:      key2,
							Virtual:  true,
							DataType: telem.StringT,
						},
					)).To(Succeed())
					w1 := MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: testSubject,
						Channels:       []cesium.ChannelKey{key, key2},
						Start:          10 * telem.SecondTS,
						Authorities: []control.Authority{
							control.Authority(100),
							control.Authority(110),
						},
					}))

					w2 := MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: testSubject,
						Channels:       []cesium.ChannelKey{key, key2},
						Start:          10 * telem.SecondTS,
						Authorities: []control.Authority{
							control.Authority(110),
							control.Authority(100),
						},
					}))

					expectUnauthorized(w1.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{key},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11, 12, 13),
						},
					)))

					Expect(w1.SetAuthority(storageConfig{
						Channels: []cesium.ChannelKey{key, key2},
						Authorities: []control.Authority{
							control.AuthorityAbsolute,
							control.Authority(0),
						},
					})).To(Succeed())

					expectUnauthorized(w2.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{key},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11, 12, 13),
						},
					)))

					MustSucceed(w1.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{key},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11, 12, 13),
						},
					)))

					expectUnauthorized(w1.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{key2},
						[]telem.Series{
							telem.NewSeriesV("hehe"),
						},
					)))
					Expect(w1.Close()).To(Succeed())
					Expect(w2.Close()).To(Succeed())
				})

				It(
					"Should judge a virtual write that follows a set authority "+
						"under the new authority before the set authority is "+
						"answered",
					func(ctx SpecContext) {
						var (
							idx = GenerateChannelKey()
							v   = GenerateChannelKey()
						)
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      idx,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							virtualChannel(v),
						)).To(Succeed())
						holder := MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: control.Subject{
								Key:  "holder",
								Name: "holder",
							},
							Channels:    []cesium.ChannelKey{v},
							Start:       10 * telem.SecondTS,
							Authorities: []control.Authority{150},
						}))
						keys := channel.KeysFromUint32([]cesium.ChannelKey{idx, v})
						w := MustSucceed(db.svc.NewStream(ctx, writer.Config{
							ControlSubject: testSubject,
							Keys:           keys,
							Start:          10 * telem.SecondTS,
							Authorities:    []control.Authority{100},
							Sync:           new(true),
						}))
						sCtx, cancel := signal.Isolated()
						defer cancel()
						in, out := confluencetestutil.Attach(w, 2)
						w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
						in.Inlet() <- writer.Request{
							Command: writer.CommandSetAuthority,
							Config: writer.Config{
								Authorities: []control.Authority{200},
							},
						}
						in.Inlet() <- writer.Request{
							Command: writer.CommandWrite,
							Frame: frame.NewMulti(
								channel.Keys{keys[1]},
								[]telem.Series{telem.NewSeriesV("start")},
							),
						}
						var res writer.Response
						Eventually(ctx, out.Outlet()).Should(Receive(&res))
						Expect(res.Command).To(Equal(writer.CommandSetAuthority))
						Expect(res.Authorized).To(BeTrue())
						Eventually(ctx, out.Outlet()).Should(Receive(&res))
						Expect(res.Command).To(Equal(writer.CommandWrite))
						Expect(res.Authorized).To(BeTrue())
						var rel relay.Response
						Eventually(ctx, db.writes.Outlet()).Should(Receive(&rel))
						Expect(rel.Frame.Get(keys[1]).Series).To(HaveLen(1))
						in.Close()
						Expect(sCtx.Wait()).To(Succeed())
						Expect(holder.Close()).To(Succeed())
					},
				)

				It(
					"Should answer every request after a failed set authority of a "+
						"virtual only writer with its error, and close with it",
					func(ctx SpecContext) {
						v := GenerateChannelKey()
						Expect(db.CreateChannel(ctx, virtualChannel(v))).To(Succeed())
						keys := channel.KeysFromUint32([]cesium.ChannelKey{v})
						w := MustSucceed(db.svc.NewStream(ctx, writer.Config{
							ControlSubject: testSubject,
							Keys:           keys,
							Start:          10 * telem.SecondTS,
							Authorities:    []control.Authority{100},
							Sync:           new(true),
						}))
						sCtx, cancel := signal.Isolated()
						defer cancel()
						in, out := confluencetestutil.Attach(w, 1)
						w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
						in.Inlet() <- writer.Request{
							Command: writer.CommandSetAuthority,
							Config: writer.Config{
								Keys:        keys,
								Authorities: []control.Authority{100, 200},
							},
						}
						var res writer.Response
						Eventually(ctx, out.Outlet()).Should(Receive(&res))
						Expect(res.Command).To(Equal(writer.CommandSetAuthority))
						Expect(res.Authorized).To(BeFalse())
						Expect(res.Err).To(MatchError(validate.ErrValidation))
						in.Inlet() <- writer.Request{
							Command: writer.CommandWrite,
							Frame: frame.NewMulti(
								keys,
								[]telem.Series{telem.NewSeriesV("start")},
							),
						}
						Eventually(ctx, out.Outlet()).Should(Receive(&res))
						Expect(res.Command).To(Equal(writer.CommandWrite))
						Expect(res.Authorized).To(BeTrue())
						Expect(res.Err).To(MatchError(validate.ErrValidation))
						in.Close()
						Expect(sCtx.Wait()).To(MatchError(validate.ErrValidation))
					},
				)

				It(
					"Should serialize index writes and commits across a control transfer",
					func(ctx SpecContext) {
						key := GenerateChannelKey()
						Expect(db.CreateChannel(ctx, cesium.Channel{
							Key:      key,
							IsIndex:  true,
							DataType: telem.TimestampT,
						})).To(Succeed())
						w1 := MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: testSubject,
							Channels:       []cesium.ChannelKey{key},
							Start:          10 * telem.SecondTS,
							Authorities:    []control.Authority{100},
						}))
						started := make(chan struct{})
						stopped := make(chan struct{})
						go func() {
							defer GinkgoRecover()
							defer close(stopped)
							for i := range telem.TimeStamp(1_000_000) {
								if i == 10 {
									close(started)
								}
								if _, err := w1.Write(
									ctx,
									telem.UnaryFrame(
										key,
										telem.NewSeriesV(10*telem.SecondTS+i),
									),
								); err != nil {
									Expect(
										err,
									).To(MatchError(control.ErrUnauthorized))
									return
								}
								if _, err := w1.Commit(ctx); err != nil {
									Expect(
										err,
									).To(MatchError(control.ErrUnauthorized))
									return
								}
							}
						}()
						Eventually(ctx, started).Should(BeClosed())
						w2 := MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: testSubject,
							Channels:       []cesium.ChannelKey{key},
							Start:          20 * telem.SecondTS,
							Authorities:    []control.Authority{200},
						}))
						for i := range telem.TimeStamp(10) {
							MustSucceed(w2.Write(ctx, telem.UnaryFrame(
								key,
								telem.NewSeriesV(20*telem.SecondTS+i),
							)))
							MustSucceed(w2.Commit(ctx))
						}
						Eventually(ctx, stopped).Should(BeClosed())
						Expect(w1.Close()).To(Succeed())
						Expect(w2.Close()).To(Succeed())
					},
				)

				It(
					"Should commit the samples of a writer that another writer's commit "+
						"stored, after control returns to it",
					func(ctx SpecContext) {
						key := GenerateChannelKey()
						Expect(db.CreateChannel(ctx, cesium.Channel{
							Key:      key,
							IsIndex:  true,
							DataType: telem.TimestampT,
						})).To(Succeed())
						open := func(
							start telem.TimeStamp,
							auth control.Authority,
						) *storageWriter {
							GinkgoHelper()
							return MustSucceed(db.OpenWriter(ctx, storageConfig{
								ControlSubject: testSubject,
								Channels:       []cesium.ChannelKey{key},
								Start:          start,
								Authorities:    []control.Authority{auth},
							}))
						}
						stamp := func(s telem.TimeStamp) cesium.Frame {
							return telem.UnaryFrame(key, telem.NewSeriesSecondsTSV(s))
						}
						w1 := open(10*telem.SecondTS, 100)
						MustSucceed(w1.Write(ctx, stamp(10)))
						w2 := open(20*telem.SecondTS, 200)
						MustSucceed(w2.Write(ctx, stamp(20)))
						Expect(
							MustSucceed(w2.Commit(ctx)),
						).To(Equal(20*telem.SecondTS + 1))
						Expect(w2.SetAuthority(storageConfig{
							Authorities: []control.Authority{50},
						})).To(Succeed())
						Expect(
							MustSucceed(w1.Commit(ctx)),
						).To(Equal(10*telem.SecondTS + 1))
						Expect(w1.Close()).To(Succeed())
						Expect(w2.Close()).To(Succeed())
						fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
						var stamps []telem.TimeStamp
						for _, s := range fr.Get(key).Series {
							stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
						}
						Expect(stamps).To(Equal([]telem.TimeStamp{
							10 * telem.SecondTS,
							20 * telem.SecondTS,
						}))
					},
				)

				It(
					"Should write below its start in a claim that another writer has written",
					func(ctx SpecContext) {
						key := GenerateChannelKey()
						Expect(db.CreateChannel(ctx, cesium.Channel{
							Key:      key,
							IsIndex:  true,
							DataType: telem.TimestampT,
						})).To(Succeed())
						w1 := MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: testSubject,
							Channels:       []cesium.ChannelKey{key},
							Start:          10 * telem.SecondTS,
							Authorities: []control.Authority{
								control.AuthorityAbsolute - 1,
							},
						}))
						MustSucceed(w1.Write(ctx, telem.UnaryFrame(
							key,
							telem.NewSeriesSecondsTSV(10, 11),
						)))
						w2 := MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: testSubject,
							Channels:       []cesium.ChannelKey{key},
							Start:          20 * telem.SecondTS,
							Authorities: []control.Authority{
								control.AuthorityAbsolute,
							},
						}))
						MustSucceed(w2.Write(ctx, telem.UnaryFrame(
							key,
							telem.NewSeriesSecondsTSV(12, 13),
						)))
						Expect(
							MustSucceed(w2.Commit(ctx)),
						).To(Equal(13*telem.SecondTS + 1))
						Expect(w2.Close()).To(Succeed())
						Expect(w1.Close()).To(Succeed())
						series := MustSucceed(
							db.Read(ctx, telem.TimeRangeMax, key),
						).Get(key).
							Series
						Expect(series).To(HaveLen(1))
						Expect(series[0]).To(MatchSeriesDataV[telem.TimeStamp](
							10*telem.SecondTS,
							11*telem.SecondTS,
							12*telem.SecondTS,
							13*telem.SecondTS,
						))
					},
				)

				It("Should finish writes while control moves between writers", func(
					ctx SpecContext,
				) {
					key := GenerateChannelKey()
					Expect(db.CreateChannel(ctx, cesium.Channel{
						Key:      key,
						IsIndex:  true,
						DataType: telem.TimestampT,
					})).To(Succeed())
					low := MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: testSubject,
						Channels:       []cesium.ChannelKey{key},
						Start:          10 * telem.SecondTS,
						Authorities:    []control.Authority{100},
					}))
					high := MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: testSubject,
						Channels:       []cesium.ChannelKey{key},
						Start:          10 * telem.SecondTS,
						Authorities:    []control.Authority{50},
					}))
					done := make(chan struct{})
					go func() {
						defer GinkgoRecover()
						defer close(done)
						for i := range telem.TimeStamp(200) {
							if _, err := low.Write(ctx, telem.UnaryFrame(
								key,
								telem.NewSeriesV(10*telem.SecondTS+i),
							)); err != nil {
								Expect(err).To(MatchError(control.ErrUnauthorized))
							}
						}
					}()
					for i := range 200 {
						auth := control.Authority(50)
						if i%2 == 0 {
							auth = 200
						}
						Expect(high.SetAuthority(storageConfig{
							Authorities: []control.Authority{auth},
						})).To(Succeed())
					}
					Eventually(ctx, done).Should(BeClosed())
					Expect(high.Close()).To(Succeed())
					Expect(low.Close()).To(Succeed())
				})
			})

			Describe("Error On ErrUnauthorized Open", func() {
				var (
					key cesium.ChannelKey
					w2  *storageWriter
				)
				BeforeEach(func(ctx SpecContext) {
					key = GenerateChannelKey()
					Expect(
						db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      key,
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
						),
					).To(Succeed())
					MustOpen(
						db.OpenWriter(
							ctx,
							storageConfig{
								ControlSubject: testSubject,
								Channels:       []cesium.ChannelKey{key},
								Start:          1 * telem.SecondTS,
							},
						),
					)
				})
				Context("False", func() {
					It(
						"Should refuse writes and stay open if writer is not authorized to write",
						func(ctx SpecContext) {
							w2 = MustSucceed(
								db.OpenWriter(
									ctx,
									storageConfig{
										ControlSubject: testSubject,
										Channels:       []cesium.ChannelKey{key},
										Start:          1 * telem.SecondTS,
									},
								),
							)
							Consistently(func() error {
								_, err := w2.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{key},
									[]telem.Series{telem.NewSeriesV[int64](1, 2, 3, 4)},
								))
								return err
							}).Should(MatchError(control.ErrUnauthorized))
							Expect(w2.Close()).To(Succeed())
						},
					)
				})
				Context("True", func() {
					It(
						"Should return an error if writer is not authorized to write",
						func(ctx SpecContext) {
							updates, disconnect := observeControl(db)
							defer disconnect()
							w2, err := db.OpenWriter(
								ctx,
								storageConfig{
									ControlSubject:    testSubject,
									Channels:          []cesium.ChannelKey{key},
									Start:             1 * telem.SecondTS,
									ErrOnUnauthorized: new(true),
								},
							)
							Expect(err).To(MatchError(control.ErrUnauthorized))
							Expect(w2).To(BeNil())
							Consistently(updates).ShouldNot(Receive())
						},
					)
				})
			})

			Describe("End domain", func() {
				var (
					idx, data cesium.ChannelKey
					keys      []cesium.ChannelKey
				)
				createPair := func(
					ctx SpecContext,
					dataType telem.DataType,
				) (cesium.ChannelKey, cesium.ChannelKey) {
					GinkgoHelper()
					i, d := GenerateChannelKey(), GenerateChannelKey()
					Expect(db.CreateChannel(
						ctx,
						cesium.Channel{
							Key:      i,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						cesium.Channel{
							Key:      d,
							Index:    i,
							DataType: dataType,
						},
					)).To(Succeed())
					return i, d
				}
				BeforeEach(func(ctx SpecContext) {
					idx, data = createPair(ctx, telem.Int64T)
					keys = []cesium.ChannelKey{idx, data}
				})
				frameOf := func(
					i, d cesium.ChannelKey,
					seconds ...telem.TimeStamp,
				) telem.Frame[cesium.ChannelKey] {
					stamps := make([]telem.TimeStamp, len(seconds))
					values := make([]int64, len(seconds))
					for j, s := range seconds {
						stamps[j] = s * telem.SecondTS
						values[j] = int64(s)
					}
					return telem.MultiFrame(
						[]cesium.ChannelKey{i, d},
						[]telem.Series{
							telem.NewSeries(stamps),
							telem.NewSeries(values),
						},
					)
				}
				frame := func(seconds ...telem.TimeStamp) telem.Frame[cesium.ChannelKey] {
					return frameOf(idx, data, seconds...)
				}
				config := func(
					key string,
					channels []cesium.ChannelKey,
					start telem.TimeStamp,
					authority control.Authority,
				) storageConfig {
					return storageConfig{
						ControlSubject: control.Subject{Key: key, Name: key},
						Channels:       channels,
						Start:          start,
						Authorities:    []control.Authority{authority},
					}
				}
				openLive := func(ctx SpecContext) *storageWriter {
					GinkgoHelper()
					return MustSucceed(db.OpenWriter(
						ctx,
						config("live", keys, 10*telem.SecondTS, 1),
					))
				}
				read := func(ctx SpecContext, key cesium.ChannelKey) telem.MultiSeries {
					GinkgoHelper()
					return MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)
				}

				It(
					"Should keep the samples that another writer did not commit when it "+
						"ends a domain",
					func(ctx SpecContext) {
						b := MustSucceed(db.OpenWriter(
							ctx,
							config("b", keys, 10*telem.SecondTS, 100),
						))
						MustSucceed(b.Write(ctx, frame(10)))
						MustSucceed(b.Commit(ctx))
						a := MustSucceed(db.OpenWriter(
							ctx,
							config("a", keys, 10*telem.SecondTS, 200),
						))
						MustSucceed(a.Write(ctx, frame(11)))
						Expect(a.SetAuthority(storageConfig{
							Authorities: []control.Authority{50},
						})).To(Succeed())
						Expect(b.EndDomain(ctx, idx)).To(Succeed())
						MustSucceed(b.Write(ctx, frame(20)))
						MustSucceed(b.Commit(ctx))
						Expect(a.SetAuthority(storageConfig{
							Authorities: []control.Authority{200},
						})).To(Succeed())
						MustSucceed(a.Write(ctx, frame(30)))
						MustSucceed(a.Commit(ctx))
						Expect(a.Close()).To(Succeed())
						Expect(b.Close()).To(Succeed())
						var values []int64
						for _, s := range read(ctx, data).Series {
							values = append(values, s.Unmarshal[int64]()...)
						}
						Expect(values).To(Equal([]int64{10, 11, 20, 30}))
					},
				)
				It(
					"Should keep an index while another writer holds its data channel",
					func(ctx SpecContext) {
						timestamps := MustSucceed(db.OpenWriter(ctx, config(
							"timestamps",
							[]cesium.ChannelKey{idx},
							1*telem.SecondTS,
							1,
						)))
						values := MustSucceed(db.OpenWriter(ctx, config(
							"values",
							[]cesium.ChannelKey{data},
							1*telem.SecondTS,
							1,
						)))
						MustSucceed(timestamps.Write(ctx, telem.UnaryFrame(
							idx,
							telem.NewSeriesSecondsTSV(1, 2, 3),
						)))
						MustSucceed(timestamps.Commit(ctx))
						MustSucceed(values.Write(ctx, telem.UnaryFrame(
							data,
							telem.NewSeriesV[int64](1, 2, 3),
						)))
						MustSucceed(values.Commit(ctx))
						Expect(
							timestamps.EndDomain(ctx, idx),
						).To(MatchError(control.ErrUnauthorized))
						MustSucceed(timestamps.Write(ctx, telem.UnaryFrame(
							idx,
							telem.NewSeriesSecondsTSV(10, 11),
						)))
						MustSucceed(timestamps.Commit(ctx))
						MustSucceed(values.Write(ctx, telem.UnaryFrame(
							data,
							telem.NewSeriesV[int64](4, 5),
						)))
						MustSucceed(values.Commit(ctx))
						Expect(values.Close()).To(Succeed())
						Expect(timestamps.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
						Expect(f.Get(data).Series).To(HaveLen(1))
						Expect(f.Get(data).Series[0]).
							To(MatchSeriesDataV[int64](1, 2, 3, 4, 5))
					},
				)
				It(
					"Should end no domain while another writer holds a sibling channel",
					func(ctx SpecContext) {
						sibling := GenerateChannelKey()
						Expect(db.CreateChannel(ctx, cesium.Channel{
							Key:      sibling,
							Index:    idx,
							DataType: telem.Int64T,
						})).To(Succeed())
						live := openLive(ctx)
						other := MustSucceed(db.OpenWriter(ctx, config(
							"other",
							[]cesium.ChannelKey{sibling},
							1*telem.SecondTS,
							1,
						)))
						MustSucceed(live.Write(ctx, frame(1, 2)))
						MustSucceed(live.Commit(ctx))
						Expect(
							live.EndDomain(ctx, idx),
						).To(MatchError(control.ErrUnauthorized))
						MustSucceed(live.Write(ctx, frame(10)))
						MustSucceed(live.Commit(ctx))
						Expect(other.Close()).To(Succeed())
						Expect(live.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
						Expect(f.Get(data).Series).To(HaveLen(1))
					},
				)
				It(
					"Should keep the samples of another group when it refuses an end "+
						"of domain",
					func(ctx SpecContext) {
						sibling := GenerateChannelKey()
						Expect(db.CreateChannel(ctx, cesium.Channel{
							Key:      sibling,
							Index:    idx,
							DataType: telem.Int64T,
						})).To(Succeed())
						idxB, dataB := createPair(ctx, telem.Int64T)
						stamps := MustSucceed(db.OpenWriter(ctx, config(
							"stamps",
							[]cesium.ChannelKey{idxB},
							10*telem.SecondTS,
							1,
						)))
						MustSucceed(stamps.Write(ctx, telem.UnaryFrame(
							idxB,
							telem.NewSeriesSecondsTSV(10, 11),
						)))
						MustSucceed(stamps.Commit(ctx))
						Expect(stamps.Close()).To(Succeed())
						other := MustSucceed(db.OpenWriter(ctx, config(
							"other",
							[]cesium.ChannelKey{sibling},
							1*telem.SecondTS,
							1,
						)))
						live := MustSucceed(db.OpenWriter(ctx, config(
							"live",
							[]cesium.ChannelKey{idx, data, dataB},
							10*telem.SecondTS,
							1,
						)))
						MustSucceed(live.Write(ctx, frame(10, 11).Extend(
							telem.UnaryFrame(dataB, telem.NewSeriesV[int64](1, 2)),
						)))
						Expect(
							live.EndDomain(ctx, idx),
						).To(MatchError(control.ErrUnauthorized))
						MustSucceed(live.Commit(ctx))
						Expect(read(ctx, dataB).Len()).To(Equal(int64(2)))
						Expect(other.Close()).To(Succeed())
						Expect(live.Close()).To(Succeed())
					},
				)
				It(
					"Should store the channels that the writer controls when it ends "+
						"its domain after a write that lost a sibling channel",
					func(ctx SpecContext) {
						sibling := GenerateChannelKey()
						Expect(db.CreateChannel(ctx, cesium.Channel{
							Key:      sibling,
							Index:    idx,
							DataType: telem.Int64T,
						})).To(Succeed())
						withSibling := func(seconds ...telem.TimeStamp) cesium.Frame {
							values := make([]int64, len(seconds))
							for i, s := range seconds {
								values[i] = int64(s)
							}
							return frame(seconds...).Extend(
								telem.UnaryFrame(sibling, telem.NewSeries(values)),
							)
						}
						live := MustSucceed(db.OpenWriter(ctx, config(
							"live",
							[]cesium.ChannelKey{idx, data, sibling},
							10*telem.SecondTS,
							100,
						)))
						MustSucceed(live.Write(ctx, withSibling(10, 11)))
						holder := MustSucceed(db.OpenWriter(ctx, config(
							"holder",
							[]cesium.ChannelKey{sibling},
							10*telem.SecondTS,
							200,
						)))
						expectUnauthorized(live.Write(ctx, withSibling(12, 13)))
						Expect(
							live.EndDomain(ctx, idx),
						).To(MatchError(control.ErrUnauthorized))
						Expect(read(ctx, idx).Len()).To(Equal(int64(4)))
						Expect(read(ctx, data).Data()).
							To(Equal(telem.NewSeriesV[int64](10, 11, 12, 13).Data))
						Expect(read(ctx, sibling).Len()).To(BeZero())
						Expect(holder.Close()).To(Succeed())
						Expect(live.Close()).To(Succeed())
					},
				)
				It(
					"Should end the domain of a persist only writer while a live "+
						"writer holds its data channel",
					func(ctx SpecContext) {
						live := MustSucceed(db.OpenWriter(ctx, config(
							"live",
							[]cesium.ChannelKey{data},
							100*telem.SecondTS,
							1,
						)))
						cfg := config("persist", keys, 1*telem.SecondTS, 1)
						cfg.Mode = writer.ModePersistOnly
						persist := MustSucceed(db.OpenWriter(ctx, cfg))
						MustSucceed(persist.Write(ctx, frame(1, 2)))
						MustSucceed(persist.Commit(ctx))
						Expect(persist.EndDomain(ctx, idx)).To(Succeed())
						MustSucceed(persist.Write(ctx, frame(5, 6)))
						MustSucceed(persist.Commit(ctx))
						Expect(persist.Close()).To(Succeed())
						Expect(live.Close()).To(Succeed())
						series := read(ctx, data).Series
						Expect(series).To(HaveLen(2))
						Expect(series[1]).To(MatchSeriesDataV[int64](5, 6))
					},
				)
				It(
					"Should accept the end of the index of a persist only writer of "+
						"data alone while a live writer holds its data channel",
					func(ctx SpecContext) {
						live := MustSucceed(db.OpenWriter(ctx, config(
							"live",
							[]cesium.ChannelKey{data},
							100*telem.SecondTS,
							1,
						)))
						cfg := config(
							"persist",
							[]cesium.ChannelKey{data},
							1*telem.SecondTS,
							1,
						)
						cfg.Mode = writer.ModePersistOnly
						persist := MustSucceed(db.OpenWriter(ctx, cfg))
						Expect(persist.EndDomain(ctx, idx)).To(Succeed())
						Expect(persist.Close()).To(Succeed())
						Expect(live.Close()).To(Succeed())
					},
				)
				It(
					"Should leave the domain of another writer alone",
					func(ctx SpecContext) {
						low := openLive(ctx)
						high := MustSucceed(db.OpenWriter(
							ctx,
							config("hi", keys, 10*telem.SecondTS, 2),
						))
						MustSucceed(high.Write(ctx, frame(10, 11)))
						MustSucceed(high.Commit(ctx))
						Expect(
							low.EndDomain(ctx, idx),
						).To(MatchError(control.ErrUnauthorized))
						MustSucceed(high.Write(ctx, frame(12)))
						MustSucceed(high.Commit(ctx))
						Expect(high.Close()).To(Succeed())
						Expect(low.Close()).To(Succeed())
						Expect(read(ctx, data).Series).To(HaveLen(1))
					},
				)
				It(
					"Should end no domain of an index when it lost a data channel",
					func(ctx SpecContext) {
						first, second := GenerateChannelKey(), GenerateChannelKey()
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      first,
								Index:    idx,
								DataType: telem.Int64T,
							},
							cesium.Channel{
								Key:      second,
								Index:    idx,
								DataType: telem.Int64T,
							},
						)).To(Succeed())
						all := []cesium.ChannelKey{idx, first, data, second}
						values := telem.NewSeriesV[int64](1)
						frameAt := func(at telem.TimeStamp) telem.Frame[cesium.ChannelKey] {
							return telem.MultiFrame(all, []telem.Series{
								telem.NewSeriesSecondsTSV(at),
								values,
								values,
								values,
							})
						}
						live := MustSucceed(db.OpenWriter(
							ctx,
							config("live", all, 10*telem.SecondTS, 1),
						))
						MustSucceed(live.Write(ctx, frameAt(10)))
						MustSucceed(live.Commit(ctx))
						hi := MustSucceed(db.OpenWriter(ctx, config(
							"hi",
							[]cesium.ChannelKey{data},
							10*telem.SecondTS,
							2,
						)))
						Expect(
							live.EndDomain(ctx, idx),
						).To(MatchError(control.ErrUnauthorized))
						Expect(hi.Close()).To(Succeed())
						MustSucceed(live.Write(ctx, frameAt(20)))
						MustSucceed(live.Commit(ctx))
						Expect(live.Close()).To(Succeed())
						after := (20 * telem.SecondTS).SpanRange(telem.Second)
						for _, key := range all {
							Expect(read(ctx, key).Series).To(HaveLen(1))
							Expect(read(ctx, key).Len()).To(Equal(int64(2)))
							Expect(
								MustSucceed(db.Read(ctx, after, key)).Get(key).Len(),
							).
								To(Equal(int64(1)))
						}
					},
				)
				It(
					"Should end the indexes it controls when it lost another",
					func(ctx SpecContext) {
						idx2, data2 := createPair(ctx, telem.Int64T)
						idx3, data3 := createPair(ctx, telem.Int64T)
						all := []cesium.ChannelKey{idx, data, idx2, data2, idx3, data3}
						frames := func(seconds telem.TimeStamp) telem.Frame[cesium.ChannelKey] {
							return frame(seconds).Extend(
								frameOf(idx2, data2, seconds),
								frameOf(idx3, data3, seconds),
							)
						}
						live := MustSucceed(db.OpenWriter(
							ctx,
							config("live", all, 10*telem.SecondTS, 1),
						))
						MustSucceed(live.Write(ctx, frames(10)))
						MustSucceed(live.Commit(ctx))
						hi := MustSucceed(db.OpenWriter(
							ctx,
							config("hi", keys, 10*telem.SecondTS, 2),
						))
						Expect(
							live.EndDomain(ctx, idx, idx2, idx3),
						).To(MatchError(control.ErrUnauthorized))
						Expect(hi.Close()).To(Succeed())
						MustSucceed(live.Write(ctx, frames(20)))
						MustSucceed(live.Commit(ctx))
						Expect(live.Close()).To(Succeed())
						Expect(read(ctx, idx).Series).To(HaveLen(1))
						Expect(read(ctx, idx2).Series).To(HaveLen(2))
						Expect(read(ctx, idx3).Series).To(HaveLen(2))
					},
				)
				It(
					"Should start a new domain for a writer that takes control back",
					func(ctx SpecContext) {
						low := openLive(ctx)
						MustSucceed(low.Write(ctx, frame(10, 11)))
						MustSucceed(low.Commit(ctx))
						high := MustSucceed(db.OpenWriter(
							ctx,
							config("hi", keys, 10*telem.SecondTS, 2),
						))
						MustSucceed(high.Write(ctx, frame(12)))
						Expect(high.EndDomain(ctx, idx)).To(Succeed())
						Expect(high.Close()).To(Succeed())
						MustSucceed(low.Write(ctx, frame(20, 21)))
						MustSucceed(low.Commit(ctx))
						Expect(low.Close()).To(Succeed())
						series := read(ctx, data).Series
						Expect(series).To(HaveLen(2))
						Expect(series[0]).To(MatchSeriesDataV[int64](10, 11, 12))
						Expect(series[1]).To(MatchSeriesDataV[int64](20, 21))
					},
				)
			})
		})
	}
})

// domainFile matches the name of a domain data file.
var domainFile = regexp.MustCompile(`^\d+\.domain$`)

// holdFS holds the first Stat or Open of a domain data file in the directory dir once
// armed, until release.
type holdFS struct {
	xfs.FS
	*hold
	// sub is the directory the FS is rooted at.
	sub string
}

type hold struct {
	dir     string
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func newHoldFS(dir string) *holdFS {
	return &holdFS{
		FS: xfs.NewMem(),
		hold: &hold{
			dir:     dir,
			entered: make(chan struct{}),
			release: make(chan struct{}),
		},
	}
}

func (h *hold) free() { h.once.Do(func() { close(h.release) }) }

// block blocks the first call once armed, until release.
func (h *hold) block() {
	if !h.armed.CompareAndSwap(true, false) {
		return
	}
	close(h.entered)
	select {
	case <-h.release:
	case <-time.After(10 * time.Second):
	}
}

func (f *holdFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &holdFS{FS: sub, hold: f.hold, sub: name}, nil
}

func (f *holdFS) park(name string) {
	if f.sub == f.dir && domainFile.MatchString(name) {
		f.block()
	}
}

func (f *holdFS) Stat(name string) (xfs.FileInfo, error) {
	f.park(name)
	return f.FS.Stat(name)
}

func (f *holdFS) Open(name string, flag int) (xfs.File, error) {
	f.park(name)
	return f.FS.Open(name, flag)
}

var _ = Describe("End domain while control moves", func() {
	It(
		"Should keep the domain of a group whose control moves while an earlier "+
			"group ends",
		func(ctx SpecContext) {
			idx0, data0 := GenerateChannelKey(), GenerateChannelKey()
			idx1, data1 := GenerateChannelKey(), GenerateChannelKey()
			fs := newHoldFS(strconv.Itoa(int(idx0)))
			DeferCleanup(fs.free)
			db := mustOpenDBOnFS(ctx, fs)
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx0, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data0, Index: idx0, DataType: telem.Int64T},
				cesium.Channel{Key: idx1, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data1, Index: idx1, DataType: telem.Int64T},
			)).To(Succeed())
			frameOf := func(i, d cesium.ChannelKey) cesium.Frame {
				return telem.MultiFrame(
					[]cesium.ChannelKey{i, d},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10, 11),
						telem.NewSeriesV[int64](1, 2),
					},
				)
			}
			a := MustSucceed(db.OpenWriter(ctx, storageConfig{
				ControlSubject: control.Subject{Key: "a", Name: "a"},
				Channels:       []cesium.ChannelKey{idx0, data0, idx1, data1},
				Start:          10 * telem.SecondTS,
				Authorities:    []control.Authority{10},
			}))
			b := MustSucceed(db.OpenWriter(ctx, storageConfig{
				ControlSubject: control.Subject{Key: "b", Name: "b"},
				Channels:       []cesium.ChannelKey{idx1, data1},
				Start:          10 * telem.SecondTS,
				Authorities:    []control.Authority{5},
			}))
			MustSucceed(a.Write(ctx, frameOf(idx0, data0)))
			MustSucceed(a.Commit(ctx))
			fs.armed.Store(true)
			ended := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				ended <- a.EndDomain(ctx, idx0, idx1)
			}()
			Eventually(ctx, fs.entered).Should(BeClosed())
			Expect(b.SetAuthority(storageConfig{
				Channels:    []cesium.ChannelKey{data1},
				Authorities: []control.Authority{20},
			})).To(Succeed())
			MustSucceed(b.Write(ctx, frameOf(idx1, data1)))
			Expect(ended).ToNot(Receive())
			fs.free()
			Eventually(ctx, ended).Should(Receive(MatchError(control.ErrUnauthorized)))
			visible := func() int64 {
				GinkgoHelper()
				return MustSucceed(db.Read(ctx, telem.TimeRangeMax, data1)).
					Get(data1).Len()
			}
			Expect(visible()).To(BeZero())
			MustSucceed(b.Commit(ctx))
			Expect(visible()).To(Equal(int64(2)))
			Expect(b.Close()).To(Succeed())
			Expect(a.Close()).To(Succeed())
		},
	)
})

// persistHoldFS holds the first persist of the index in the directory dir once armed,
// until release.
type persistHoldFS struct {
	xfs.FS
	*hold
	// sub is the directory the FS is rooted at.
	sub string
}

func newPersistHoldFS(dir string) *persistHoldFS {
	return &persistHoldFS{
		FS: xfs.NewMem(),
		hold: &hold{
			dir:     dir,
			entered: make(chan struct{}),
			release: make(chan struct{}),
		},
	}
}

func (f *persistHoldFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &persistHoldFS{FS: sub, hold: f.hold, sub: name}, nil
}

func (f *persistHoldFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || f.sub != f.dir || name != "index.domain" {
		return file, err
	}
	return persistHoldFile{File: file, hold: f.hold}, nil
}

// persistHoldFile holds a Truncate, which starts each persist of the index.
type persistHoldFile struct {
	xfs.File
	*hold
}

func (f persistHoldFile) Truncate(size int64) error {
	f.block()
	return f.File.Truncate(size)
}

// writeHoldFS holds the first Write to a domain data file, or the first WriteAt to a
// segment of the pointer log, in one of the directories dirs once armed, until release.
type writeHoldFS struct {
	xfs.FS
	*hold
	dirs []string
	// sub is the directory the FS is rooted at.
	sub string
}

func newWriteHoldFS(dirs ...string) *writeHoldFS {
	return &writeHoldFS{
		FS:   xfs.NewMem(),
		hold: &hold{entered: make(chan struct{}), release: make(chan struct{})},
		dirs: dirs,
	}
}

func (f *writeHoldFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &writeHoldFS{FS: sub, hold: f.hold, dirs: f.dirs, sub: name}, nil
}

func (f *writeHoldFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return file, err
	}
	m := segmentFile.FindStringSubmatch(name)
	if m != nil && slices.Contains(f.dirs, m[1]) {
		return segmentHoldFile{File: file, hold: f.hold}, nil
	}
	if !slices.Contains(f.dirs, f.sub) || !domainFile.MatchString(name) {
		return file, nil
	}
	return writeHoldFile{File: file, hold: f.hold}, nil
}

// segmentFile matches the name of a segment of the pointer log, with the directory of
// its channel as the first group.
var segmentFile = regexp.MustCompile(`^(\d+)/[0-9a-f]+\.seg$`)

// segmentHoldFile holds a WriteAt, which each write of samples to a segment makes.
type segmentHoldFile struct {
	xfs.File
	*hold
}

func (f segmentHoldFile) WriteAt(p []byte, off int64) (int, error) {
	f.block()
	return f.File.WriteAt(p, off)
}

// writeHoldFile holds a Write, which each write of samples makes.
type writeHoldFile struct {
	xfs.File
	*hold
}

func (f writeHoldFile) Write(p []byte) (int, error) {
	f.block()
	return f.File.Write(p)
}

var _ = Describe("Calls while control moves", func() {
	var idx, d1, d2 cesium.ChannelKey
	BeforeEach(func() {
		idx, d1, d2 = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
	})
	dirOf := func(key cesium.ChannelKey) string { return strconv.Itoa(int(key)) }
	openWriter := func(
		ctx SpecContext,
		db *testDB,
		name string,
		auth control.Authority,
		channels ...cesium.ChannelKey,
	) *storageWriter {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, storageConfig{
			ControlSubject: control.Subject{Key: name, Name: name},
			Channels:       channels,
			Start:          10 * telem.SecondTS,
			Authorities:    []control.Authority{auth},
		}))
	}
	openLow := func(ctx SpecContext, db *testDB) *storageWriter {
		GinkgoHelper()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: d1, Index: idx, DataType: telem.Int64T},
			cesium.Channel{Key: d2, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		return openWriter(ctx, db, "low", 2, idx, d1, d2)
	}
	frameAt := func(s telem.TimeStamp) cesium.Frame {
		return telem.MultiFrame(
			[]cesium.ChannelKey{idx, d1, d2},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(s),
				telem.NewSeriesV(int64(s)),
				telem.NewSeriesV(int64(s)),
			},
		)
	}
	// handOff raises high over channels in the background, and returns a channel that
	// closes once the handoff lands.
	handOff := func(high *storageWriter, channels ...cesium.ChannelKey) chan struct{} {
		handed := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			Expect(high.SetAuthority(storageConfig{
				Channels:    channels,
				Authorities: []control.Authority{3},
			})).To(Succeed())
			close(handed)
		}()
		return handed
	}
	expectFirstTwo := func(ctx SpecContext, db *testDB) {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx, d1, d2))
		joined := func(key cesium.ChannelKey, dt telem.DataType) telem.Series {
			return telem.Series{DataType: dt, Data: fr.Get(key).Data()}
		}
		Expect(joined(idx, telem.TimestampT)).To(
			MatchSeriesDataV(10*telem.SecondTS, 11*telem.SecondTS),
		)
		Expect(joined(d1, telem.Int64T)).To(MatchSeriesDataV[int64](10, 11))
		Expect(joined(d2, telem.Int64T)).To(MatchSeriesDataV[int64](10, 11))
	}
	// expectPaired expects each stored sample of key at the index sample of the frame
	// that wrote it. Each frame writes the seconds of its stamp to every channel.
	expectPaired := func(ctx SpecContext, db *testDB, key cesium.ChannelKey) {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx, key))
		seconds := make(map[telem.Alignment]int64)
		for _, s := range fr.Get(idx).Series {
			for i, ts := range s.Unmarshal[telem.TimeStamp]() {
				seconds[s.Alignment.AddSamples(uint32(i))] = int64(ts / telem.SecondTS)
			}
		}
		var values, stamps []int64
		for _, s := range fr.Get(key).Series {
			for i, v := range s.Unmarshal[int64]() {
				values = append(values, v)
				stamps = append(stamps, seconds[s.Alignment.AddSamples(uint32(i))])
			}
		}
		Expect(values).To(Equal(stamps))
	}

	DescribeTable(
		"Should keep each channel of a write in progress when a handoff lands",
		func(ctx SpecContext, highChannels func() []cesium.ChannelKey) {
			fs := newWriteHoldFS(dirOf(d1), dirOf(d2))
			DeferCleanup(fs.free)
			db := mustOpenDBOnFS(ctx, fs)
			low := openLow(ctx, db)
			high := openWriter(ctx, db, "high", 1, highChannels()...)
			MustSucceed(low.Write(ctx, frameAt(10)))
			MustSucceed(low.Commit(ctx))
			fs.armed.Store(true)
			written := make(chan cesium.Frame, 1)
			go func() {
				defer GinkgoRecover()
				written <- MustSucceed(low.Write(ctx, frameAt(11)))
			}()
			Eventually(ctx, fs.entered).Should(BeClosed())
			handed := handOff(high, highChannels()...)
			Eventually(ctx, handed).Should(BeClosed())
			fs.free()
			Eventually(ctx, written).Should(Receive())
			Expect(high.Close()).To(Succeed())
			MustSucceed(low.Commit(ctx))
			expectFirstTwo(ctx, db)
			Expect(low.Close()).To(Succeed())
		},
		Entry(
			"from a session that writes the index",
			func() []cesium.ChannelKey { return []cesium.ChannelKey{idx, d1, d2} },
		),
		Entry(
			"from a session that writes only data channels",
			func() []cesium.ChannelKey { return []cesium.ChannelKey{d1, d2} },
		),
	)

	It(
		"Should keep each channel of a commit in progress when a handoff lands",
		func(ctx SpecContext) {
			fs := newHoldFS(dirOf(idx))
			DeferCleanup(fs.free)
			// With files of 16 bytes, the index commit of the second sample opens a new
			// file, which the hold stops before the data channels commit.
			db := mustOpenDBOnFS(ctx, fs, cesium.WithFileSizeCap(16))
			low := openLow(ctx, db)
			high := openWriter(ctx, db, "high", 1, idx, d1, d2)
			MustSucceed(low.Write(ctx, frameAt(10)))
			MustSucceed(low.Commit(ctx))
			MustSucceed(low.Write(ctx, frameAt(11)))
			fs.armed.Store(true)
			committed := make(chan telem.TimeStamp, 1)
			go func() {
				defer GinkgoRecover()
				committed <- MustSucceed(low.Commit(ctx))
			}()
			Eventually(ctx, fs.entered).Should(BeClosed())
			handed := handOff(high, idx, d1, d2)
			Eventually(ctx, handed).Should(BeClosed())
			fs.free()
			Eventually(ctx, committed).Should(Receive())
			expectFirstTwo(ctx, db)
			Expect(high.Close()).To(Succeed())
			Expect(low.Close()).To(Succeed())
		},
	)

	It(
		"Should hold the next holder's write until a write in progress ends, and keep "+
			"each sample at its index sample",
		func(ctx SpecContext) {
			lowFS := newWriteHoldFS(dirOf(d1))
			DeferCleanup(lowFS.free)
			highFS := &writeHoldFS{
				FS: lowFS,
				hold: &hold{
					entered: make(chan struct{}),
					release: make(chan struct{}),
				},
				dirs: []string{dirOf(idx)},
			}
			DeferCleanup(highFS.free)
			db := mustOpenDBOnFS(ctx, highFS)
			low := openLow(ctx, db)
			high := openWriter(ctx, db, "high", 1, idx, d1, d2)
			MustSucceed(low.Write(ctx, frameAt(10)))
			MustSucceed(low.Commit(ctx))
			lowFS.armed.Store(true)
			lowWritten := make(chan cesium.Frame, 1)
			go func() {
				defer GinkgoRecover()
				lowWritten <- MustSucceed(low.Write(ctx, frameAt(11)))
			}()
			Eventually(ctx, lowFS.entered).Should(BeClosed())
			handed := handOff(high, idx, d1, d2)
			Eventually(ctx, handed).Should(BeClosed())
			highFS.armed.Store(true)
			highWritten := make(chan cesium.Frame, 1)
			go func() {
				defer GinkgoRecover()
				highWritten <- MustSucceed(high.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{idx, d2, d1},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(12),
						telem.NewSeriesV[int64](12),
						telem.NewSeriesV[int64](12),
					},
				)))
			}()
			Consistently(highFS.entered).ShouldNot(BeClosed())
			lowFS.free()
			Eventually(ctx, lowWritten).Should(Receive())
			Eventually(ctx, highFS.entered).Should(BeClosed())
			highFS.free()
			Eventually(ctx, highWritten).Should(Receive())
			MustSucceed(high.Commit(ctx))
			expectPaired(ctx, db, d1)
			expectPaired(ctx, db, d2)
			Expect(high.Close()).To(Succeed())
			Expect(low.Close()).To(Succeed())
		},
	)
})

// recordTransfers records the transfers on the channels of names in the order that db
// notifies them. Each reads "<name>: <from>-><to>" with subject keys, and an empty key
// for no holder.
func recordTransfers(db *testDB, names map[cesium.ChannelKey]string) func() []string {
	var (
		mu        sync.Mutex
		transfers []string
	)
	DeferCleanup(db.OnControlUpdate(func(u controlUpdate) {
		mu.Lock()
		defer mu.Unlock()
		for _, t := range u.Transfers {
			var (
				from, to string
				key      cesium.ChannelKey
			)
			if t.From != nil {
				from, key = t.From.Subject.Key, t.From.Resource
			}
			if t.To != nil {
				to, key = t.To.Subject.Key, t.To.Resource
			}
			if name, ok := names[key]; ok {
				transfers = append(transfers, name+": "+from+"->"+to)
			}
		}
	}))
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(transfers)
	}
}

var _ = Describe("Control order", func() {
	var (
		db     *testDB
		c1, c2 cesium.ChannelKey
	)
	BeforeEach(func() { c1, c2 = GenerateChannelKey(), GenerateChannelKey() })
	// openDB opens db on fs with the index channels c1 and c2.
	openDB := func(ctx SpecContext, fs xfs.FS) {
		GinkgoHelper()
		db = mustOpenDBOnFS(ctx, fs)
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: c1, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: c2, IsIndex: true, DataType: telem.TimestampT},
		)).To(Succeed())
	}
	open := func(
		ctx SpecContext,
		subject string,
		auth control.Authority,
		channels ...cesium.ChannelKey,
	) (*storageWriter, error) {
		return db.OpenWriter(ctx, storageConfig{
			ControlSubject: control.Subject{Key: subject, Name: subject},
			Channels:       channels,
			Start:          10 * telem.SecondTS,
			Authorities:    []control.Authority{auth},
		})
	}
	// write writes two samples to c1 through w and returns whether w was authorized.
	write := func(w *storageWriter) bool {
		GinkgoHelper()
		return MustSucceed(w.w.Write(frame.NewFromStorage(
			telem.UnaryFrame(c1, telem.NewSeriesSecondsTSV(10, 11)),
		)))
	}

	Context("Open", func() {
		var fs *holdFS
		BeforeEach(func(ctx SpecContext) {
			fs = newHoldFS(strconv.Itoa(int(c2)))
			openDB(ctx, fs)
			DeferCleanup(fs.free)
		})
		// openHeld opens writer a on c1 and c2 at auth, and returns once Cesium holds
		// the open on c2. The open sends the writer once the hold frees.
		openHeld := func(
			ctx SpecContext,
			auth control.Authority,
		) <-chan *storageWriter {
			GinkgoHelper()
			fs.armed.Store(true)
			opened := make(chan *storageWriter, 1)
			go func() {
				defer GinkgoRecover()
				opened <- MustSucceed(open(ctx, "a", auth, c1, c2))
			}()
			Eventually(ctx, fs.entered).Should(BeClosed())
			return opened
		}

		DescribeTable(
			"Should notify an open that waits on Cesium after a later open",
			func(ctx SpecContext, auth control.Authority, afterHeld []string) {
				transfers := recordTransfers(
					db,
					map[cesium.ChannelKey]string{c1: "c1"},
				)
				opened := openHeld(ctx, auth)
				b := MustSucceed(open(ctx, "b", 20, c1))
				afterOpen := transfers()
				fs.free()
				var a *storageWriter
				Eventually(ctx, opened).Should(Receive(&a))
				afterA := transfers()
				Expect(b.Close()).To(Succeed())
				Expect(a.Close()).To(Succeed())
				Expect(afterOpen).To(Equal([]string{"c1: ->b"}))
				Expect(afterA).To(Equal(afterHeld))
			},
			Entry("that it outranks", control.Authority(30), []string{
				"c1: ->b",
				"c1: b->a",
			}),
			Entry("that outranks it", control.Authority(10), []string{"c1: ->b"}),
		)

		It(
			"Should accept the writes of another writer while an open waits on Cesium",
			func(ctx SpecContext) {
				b := MustSucceed(open(ctx, "b", 5, c1))
				opened := openHeld(ctx, 10)
				authorized := write(b)
				fs.free()
				var a *storageWriter
				Eventually(ctx, opened).Should(Receive(&a))
				Expect(a.Close()).To(Succeed())
				Expect(b.Close()).To(Succeed())
				Expect(authorized).To(BeTrue())
			},
		)

		It(
			"Should notify nothing and close the Cesium writer when a gate refuses "+
				"the open",
			func(ctx SpecContext) {
				c := MustSucceed(open(ctx, "c", 20, c2))
				transfers := recordTransfers(
					db,
					map[cesium.ChannelKey]string{c1: "c1", c2: "c2"},
				)
				Expect(db.OpenWriter(ctx, storageConfig{
					ControlSubject:    control.Subject{Key: "a", Name: "a"},
					Channels:          []cesium.ChannelKey{c1, c2},
					Start:             10 * telem.SecondTS,
					Authorities:       []control.Authority{10},
					ErrOnUnauthorized: new(true),
				})).Error().To(MatchError(control.ErrUnauthorized))
				Expect(transfers()).To(BeEmpty())
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{c1},
					telem.TimeRangeMax,
				)).To(Succeed())
				Expect(c.Close()).To(Succeed())
			},
		)
	})

	Context("Close", func() {
		var fs *persistHoldFS
		BeforeEach(func(ctx SpecContext) {
			fs = newPersistHoldFS(strconv.Itoa(int(c1)))
			openDB(ctx, fs)
			DeferCleanup(fs.free)
		})

		It(
			"Should release control and notify it before the close persists",
			func(ctx SpecContext) {
				b := MustSucceed(open(ctx, "b", 10, c1))
				a := MustSucceed(open(ctx, "a", 20, c1))
				transfers := recordTransfers(
					db,
					map[cesium.ChannelKey]string{c1: "c1"},
				)
				fs.armed.Store(true)
				closed := make(chan error, 1)
				go func() { closed <- a.Close() }()
				Eventually(ctx, fs.entered).Should(BeClosed())
				afterRelease := transfers()
				authorized := write(b)
				fs.free()
				Eventually(ctx, closed).Should(Receive(BeNil()))
				Expect(b.Close()).To(Succeed())
				Expect(afterRelease).To(Equal([]string{"c1: a->b"}))
				Expect(authorized).To(BeTrue())
			},
		)
	})
})

var _ = Describe("Writer control on the pointer log", func() {
	DescribeTable(
		"Should keep a writer open after another writer commits its samples",
		func(ctx SpecContext, refused bool) {
			db := mustOpenLogDBOnFS(ctx, xfs.NewMem())
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
			keys := []cesium.ChannelKey{idx, data}
			fr := func(s telem.TimeStamp) telem.Frame[cesium.ChannelKey] {
				return telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(s),
					telem.NewSeriesV(int64(s)),
				})
			}
			open := func(name string, auth control.Authority) *storageWriter {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, storageConfig{
					ControlSubject: control.Subject{Key: name, Name: name},
					Channels:       keys,
					Start:          10 * telem.SecondTS,
					Authorities:    []control.Authority{auth},
				}))
			}
			low := open("low", 1)
			MustSucceed(low.Write(ctx, fr(10)))
			high := open("high", 2)
			if refused {
				expectUnauthorized(low.Write(ctx, fr(11)))
			}
			MustSucceed(high.Write(ctx, fr(12)))
			Expect(MustSucceed(high.Commit(ctx))).To(Equal(12*telem.SecondTS + 1))
			Expect(high.Close()).To(Succeed())
			Expect(MustSucceed(low.Commit(ctx))).To(Equal(10*telem.SecondTS + 1))
			MustSucceed(low.Write(ctx, fr(13)))
			Expect(MustSucceed(low.Commit(ctx))).To(Equal(13*telem.SecondTS + 1))
			Expect(low.Close()).To(Succeed())
			f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
			stamps := make([]int64, 0, f.Get(idx).Len())
			values := make([]int64, 0, f.Get(data).Len())
			for _, s := range f.Get(idx).Series {
				for _, t := range s.Unmarshal[telem.TimeStamp]() {
					stamps = append(stamps, int64(t/telem.SecondTS))
				}
			}
			for _, s := range f.Get(data).Series {
				values = append(values, s.Unmarshal[int64]()...)
			}
			Expect(stamps).To(Equal([]int64{10, 12, 13}))
			Expect(values).To(Equal(stamps))
		},
		Entry("after a refused write", true),
		Entry("with no refused write", false),
	)

	It(
		"Should end the domain of a persist only writer while a live writer holds "+
			"its data channel",
		func(ctx SpecContext) {
			db := mustOpenLogDBOnFS(ctx, xfs.NewMem())
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
			keys := []cesium.ChannelKey{idx, data}
			fr := func(seconds ...telem.TimeStamp) telem.Frame[cesium.ChannelKey] {
				values := make([]int64, len(seconds))
				for i, s := range seconds {
					values[i] = int64(s)
				}
				return telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(seconds...),
					telem.NewSeries(values),
				})
			}
			live := MustSucceed(db.OpenWriter(ctx, storageConfig{
				ControlSubject: control.Subject{Key: "live", Name: "live"},
				Channels:       []cesium.ChannelKey{data},
				Start:          100 * telem.SecondTS,
				Authorities:    []control.Authority{1},
			}))
			persist := MustSucceed(db.OpenWriter(ctx, storageConfig{
				ControlSubject: control.Subject{Key: "persist", Name: "persist"},
				Channels:       keys,
				Start:          1 * telem.SecondTS,
				Authorities:    []control.Authority{1},
				Mode:           writer.ModePersistOnly,
			}))
			MustSucceed(persist.Write(ctx, fr(1, 2)))
			MustSucceed(persist.Commit(ctx))
			Expect(persist.EndDomain(ctx, idx)).To(Succeed())
			MustSucceed(persist.Write(ctx, fr(5, 6)))
			MustSucceed(persist.Commit(ctx))
			Expect(persist.Close()).To(Succeed())
			Expect(live.Close()).To(Succeed())
			f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			series := f.Get(data).Series
			Expect(series).To(HaveLen(2))
			Expect(series[1]).To(MatchSeriesDataV[int64](5, 6))
		},
	)

	It(
		"Should fail a writer that takes its clock over stored data",
		func(ctx SpecContext) {
			db := mustOpenLogDBOnFS(ctx, xfs.NewMem())
			key := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key:      key,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			backfill := MustSucceed(
				db.DB.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{key},
					Clock:    key,
					Start:    19 * telem.SecondTS,
				}),
			)
			MustSucceed2(backfill.Write(ctx, telem.UnaryFrame(
				key,
				telem.NewSeriesSecondsTSV(19, 20, 21),
			), nil))
			MustSucceed2(backfill.Commit(ctx, nil))
			Expect(backfill.Close()).To(Succeed())
			w1 := MustSucceed(db.OpenWriter(ctx, storageConfig{
				ControlSubject: control.Subject{Key: "w1", Name: "w1"},
				Channels:       []cesium.ChannelKey{key},
				Start:          10 * telem.SecondTS,
				Authorities:    []control.Authority{control.AuthorityAbsolute},
			}))
			w2 := MustSucceed(db.OpenWriter(ctx, storageConfig{
				ControlSubject: control.Subject{Key: "w2", Name: "w2"},
				Channels:       []cesium.ChannelKey{key},
				Start:          20 * telem.SecondTS,
				Authorities: []control.Authority{
					control.AuthorityAbsolute - 1,
				},
			}))
			Expect(w1.Close()).To(Succeed())
			overlap := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("inside its stored data")),
			)
			Expect(w2.Write(ctx, telem.UnaryFrame(
				key,
				telem.NewSeriesSecondsTSV(22),
			))).Error().To(overlap)
			Expect(w2.Close()).To(overlap)
		},
	)

	It(
		"Should log a failed handoff and no drop when the writer of the next holder "+
			"opens over stored data",
		func(ctx SpecContext) {
			db, logs := mustOpenLogDBWithLogs(ctx)
			key := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key:      key,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			backfill := MustSucceed(db.DB.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{key},
				Clock:    key,
				Start:    19 * telem.SecondTS,
			}))
			MustSucceed2(backfill.Write(ctx, telem.UnaryFrame(
				key,
				telem.NewSeriesSecondsTSV(19, 20, 21),
			), nil))
			MustSucceed2(backfill.Commit(ctx, nil))
			Expect(backfill.Close()).To(Succeed())
			open := func(
				name string,
				start telem.TimeStamp,
				auth control.Authority,
			) *storageWriter {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, storageConfig{
					ControlSubject: control.Subject{Key: name, Name: name},
					Channels:       []cesium.ChannelKey{key},
					Start:          start,
					Authorities:    []control.Authority{auth},
				}))
			}
			holder := open("holder", 10*telem.SecondTS, control.AuthorityAbsolute)
			next := open("next", 20*telem.SecondTS, control.AuthorityAbsolute-1)
			Expect(holder.Close()).To(Succeed())
			overlap := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("inside its stored data")),
			)
			Expect(next.Write(ctx, telem.UnaryFrame(
				key,
				telem.NewSeriesSecondsTSV(22),
			))).Error().To(overlap)
			Expect(logs.FilterMessage(
				"dropped the uncommitted samples of a session that left a clock",
			).Len()).To(BeZero())
			failed := logs.FilterMessage(
				"failed to hand the writer of a clock to its next holder",
			).All()
			Expect(failed).To(HaveLen(1))
			Expect(failed[0].ContextMap()["error"]).
				To(ContainSubstring("inside its stored data"))
			Expect(next.Close()).To(overlap)
		},
	)

	It(
		"Should open a writer for the next holder of a clock when a failed write "+
			"broke the writer of the old holder",
		func(ctx SpecContext) {
			db := mustOpenLogDBOnFS(ctx, xfs.NewMem())
			key := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key:      key,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			open := func(name string, auth control.Authority) *storageWriter {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, storageConfig{
					ControlSubject: control.Subject{Key: name, Name: name},
					Channels:       []cesium.ChannelKey{key},
					Start:          10 * telem.SecondTS,
					Authorities:    []control.Authority{auth},
				}))
			}
			holder := open("holder", control.AuthorityAbsolute)
			next := DeferClose(open("next", control.AuthorityAbsolute-1))
			outOfOrder := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("index out of order")),
			)
			Expect(holder.Write(ctx, telem.UnaryFrame(
				key,
				telem.NewSeriesSecondsTSV(11, 10),
			))).Error().To(outOfOrder)
			Expect(holder.Close()).To(outOfOrder)
			MustSucceed(next.Write(ctx, telem.UnaryFrame(
				key,
				telem.NewSeriesSecondsTSV(10, 11),
			)))
			Expect(next.Commit(ctx)).To(Equal(11*telem.SecondTS + 1))
		},
	)

	It(
		"Should start the next holder of a clock after the clock data that a commit "+
			"stored while it skipped a data channel",
		func(ctx SpecContext) {
			db := mustOpenLogDBOnFS(ctx, xfs.NewMem())
			clock, data := GenerateChannelKey(), GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: clock, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: clock, DataType: telem.Int64T},
			)).To(Succeed())
			keys := []cesium.ChannelKey{clock, data}
			open := func(name string, auths ...control.Authority) *storageWriter {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, storageConfig{
					ControlSubject: control.Subject{Key: name, Name: name},
					Channels:       keys,
					Start:          10 * telem.SecondTS,
					Authorities:    auths,
				}))
			}
			holder := open("holder", control.AuthorityAbsolute-1)
			next := DeferClose(open("next", 100))
			MustSucceed(holder.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV[int64](1, 2, 3),
			})))
			taker := open("taker", 50, control.AuthorityAbsolute)
			Expect(holder.Commit(ctx)).Error().
				To(MatchError(control.ErrUnauthorized))
			Expect(holder.Close()).To(Succeed())
			Expect(taker.Close()).To(Succeed())
			MustSucceed(next.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(13),
				telem.NewSeriesV[int64](4),
			})))
			Expect(next.Commit(ctx)).To(Equal(13*telem.SecondTS + 1))
		},
	)

	It(
		"Should start the next holder of a clock after the clock data that a commit "+
			"stored while it skipped a data channel, when the writer closed with no "+
			"leader",
		func(ctx SpecContext) {
			db := mustOpenLogDBOnFS(ctx, xfs.NewMem())
			clock, data := GenerateChannelKey(), GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: clock, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: clock, DataType: telem.Int64T},
			)).To(Succeed())
			keys := []cesium.ChannelKey{clock, data}
			open := func(
				name string,
				mode writer.Mode,
				auths ...control.Authority,
			) *storageWriter {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, storageConfig{
					ControlSubject: control.Subject{Key: name, Name: name},
					Channels:       keys,
					Start:          10 * telem.SecondTS,
					Authorities:    auths,
					Mode:           mode,
				}))
			}
			holder := open(
				"holder",
				writer.ModePersistStream,
				control.AuthorityAbsolute-1,
			)
			MustSucceed(holder.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV[int64](1, 2, 3),
			})))
			taker := DeferClose(open(
				"taker",
				writer.ModePersistStream,
				5,
				control.AuthorityAbsolute,
			))
			Expect(holder.Commit(ctx)).Error().
				To(MatchError(control.ErrUnauthorized))
			streamer := open("streamer", writer.ModeStreamOnly, 50)
			Expect(holder.Close()).To(Succeed())
			Expect(streamer.Close()).To(Succeed())
			MustSucceed(taker.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(13),
				telem.NewSeriesV[int64](4),
			})))
			Expect(taker.Commit(ctx)).To(Equal(13*telem.SecondTS + 1))
		},
	)
})

var _ = Describe("Writers that hand control back and forth on the old layout", func() {
	var (
		db  *testDB
		idx cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, xfs.NewMem())
		idx = GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      idx,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
	})
	createData := func(ctx SpecContext) cesium.ChannelKey {
		GinkgoHelper()
		key := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      key,
			Index:    idx,
			DataType: telem.Int64T,
		})).To(Succeed())
		return key
	}
	open := func(
		ctx SpecContext,
		start telem.TimeStamp,
		auth control.Authority,
		keys ...cesium.ChannelKey,
	) *storageWriter {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, storageConfig{
			ControlSubject: testSubject,
			Channels:       keys,
			Start:          start,
			Authorities:    []control.Authority{auth},
		}))
	}
	values := func(ctx SpecContext, key cesium.ChannelKey, tr telem.TimeRange) []int64 {
		GinkgoHelper()
		series := MustSucceed(db.Read(ctx, tr, key)).Get(key)
		out := make([]int64, 0, series.Len())
		for _, s := range series.Series {
			out = append(out, s.Unmarshal[int64]()...)
		}
		return out
	}

	It("Should store the samples of each writer of a channel without its index at "+
		"their stamps",
		func(ctx SpecContext) {
			Expect(db.Write(ctx, 1*telem.SecondTS, telem.UnaryFrame(
				idx,
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8, 9, 10),
			))).To(Succeed())
			data := createData(ctx)
			w1 := open(ctx, 1*telem.SecondTS, 100, data)
			MustSucceed(w1.Write(ctx, telem.UnaryFrame(
				data,
				telem.NewSeriesV[int64](101, 102),
			)))
			w2 := open(ctx, 5*telem.SecondTS, 200, data)
			MustSucceed(w2.Write(ctx, telem.UnaryFrame(
				data,
				telem.NewSeriesV[int64](105, 106),
			)))
			MustSucceed(w2.Commit(ctx))
			Expect(w2.SetAuthority(storageConfig{
				Authorities: []control.Authority{50},
			})).To(Succeed())
			MustSucceed(w1.Commit(ctx))
			Expect(w1.Close()).To(Succeed())
			Expect(w2.Close()).To(Succeed())
			Expect(
				values(ctx, data, telem.NewRangeSeconds(1, 3)),
			).To(Equal([]int64{101, 102}))
			Expect(values(ctx, data, telem.NewRangeSeconds(3, 5))).To(BeEmpty())
			Expect(
				values(ctx, data, telem.NewRangeSeconds(5, 7)),
			).To(Equal([]int64{105, 106}))
		},
	)

	It("Should store the samples of each writer of one index at their stamps when "+
		"control of the index moves away and back",
		func(ctx SpecContext) {
			y, z := createData(ctx), createData(ctx)
			frame := func(
				key cesium.ChannelKey,
				seconds ...telem.TimeStamp,
			) cesium.Frame {
				vals := make([]int64, len(seconds))
				for i, s := range seconds {
					vals[i] = int64(s)
				}
				return telem.MultiFrame(
					[]cesium.ChannelKey{idx, key},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(seconds...),
						telem.NewSeriesV(vals...),
					},
				)
			}
			w1 := open(ctx, 1*telem.SecondTS, 100, idx, y)
			MustSucceed(w1.Write(ctx, frame(y, 1)))
			w2 := open(ctx, 2*telem.SecondTS, 200, idx, z)
			MustSucceed(w2.Write(ctx, frame(z, 2, 3)))
			MustSucceed(w2.Commit(ctx))
			Expect(w2.SetAuthority(storageConfig{
				Authorities: []control.Authority{50},
			})).To(Succeed())
			MustSucceed(w1.Write(ctx, frame(y, 4)))
			MustSucceed(w1.Commit(ctx))
			Expect(w1.Close()).To(Succeed())
			Expect(w2.Close()).To(Succeed())
			Expect(values(ctx, y, telem.NewRangeSeconds(1, 2))).To(Equal([]int64{1}))
			Expect(values(ctx, y, telem.NewRangeSeconds(2, 4))).To(BeEmpty())
			Expect(values(ctx, y, telem.NewRangeSeconds(4, 5))).To(Equal([]int64{4}))
			Expect(values(ctx, z, telem.NewRangeSeconds(2, 4))).To(Equal([]int64{2, 3}))
		},
	)
})
