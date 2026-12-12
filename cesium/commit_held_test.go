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
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer CommitHeld", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, Ordered, func() {
			var (
				db               *cesium.DB
				idx, data, other cesium.ChannelKey
			)
			skipData := func(k cesium.ChannelKey) bool { return k == data }
			skipIndex := func(k cesium.ChannelKey) bool { return k == idx }
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				db = mustOpenDBOnFS(ctx, openFS())
			})
			BeforeEach(func(ctx SpecContext) {
				idx, data, other = GenerateChannelKey(),
					GenerateChannelKey(),
					GenerateChannelKey()
				createWithIndex(ctx, db, idx, data, telem.Int64T)
				Expect(db.CreateChannel(ctx, cesium.Channel{
					Key:      other,
					Index:    idx,
					DataType: telem.Int64T,
				})).To(Succeed())
			})
			// openClock opens a writer of the index and keys at 10 s. The caller closes
			// it.
			openClock := func(
				ctx SpecContext,
				keys ...cesium.ChannelKey,
			) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: append([]cesium.ChannelKey{idx}, keys...),
					Clock:    idx,
					Start:    10 * telem.SecondTS,
				}))
			}
			// clockFrame returns a frame of the stamp at second s and the sample s of
			// each of keys.
			clockFrame := func(
				s telem.TimeStamp,
				keys ...cesium.ChannelKey,
			) cesium.Frame {
				series := make([]telem.Series, 0, 1+len(keys))
				series = append(series, telem.NewSeriesSecondsTSV(s))
				for range keys {
					series = append(series, telem.NewSeriesV(int64(s)))
				}
				return telem.MultiFrame(
					append([]cesium.ChannelKey{idx}, keys...),
					series,
				)
			}
			storedIn := func(
				ctx SpecContext,
				db *cesium.DB,
				key cesium.ChannelKey,
			) []int64 {
				GinkgoHelper()
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
				values := make([]int64, 0, fr.Get(key).Len())
				for _, s := range fr.Get(key).Series {
					values = append(values, s.Unmarshal[int64]()...)
				}
				return values
			}
			stored := func(ctx SpecContext, key cesium.ChannelKey) []int64 {
				GinkgoHelper()
				return storedIn(ctx, db, key)
			}
			// openReportDB opens a DB with the channels of the spec, whose error
			// handler sends each report to the returned channel.
			openReportDB := func(ctx SpecContext) (*cesium.DB, chan error) {
				GinkgoHelper()
				reports := make(chan error, 4)
				reportDB := mustOpenDBOnFS(
					ctx,
					openFS(),
					cesium.WithErrorHandler(func(err error) { reports <- err }),
				)
				createWithIndex(ctx, reportDB, idx, data, telem.Int64T)
				Expect(reportDB.CreateChannel(ctx, cesium.Channel{
					Key:      other,
					Index:    idx,
					DataType: telem.Int64T,
				})).To(Succeed())
				return reportDB, reports
			}
			stamps := func(ctx SpecContext) int64 {
				GinkgoHelper()
				return MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx)).
					Get(idx).
					Len()
			}

			It(
				"Should commit a data channel that a commit skipped through the stamp "+
					"of its last sample",
				func(ctx SpecContext) {
					clock := openClock(ctx, data, other)
					mustWrite(ctx, clock, clockFrame(10, data, other))
					Expect(mustCommit(ctx, clock)).To(Equal(10*telem.SecondTS + 1))
					mustWrite(ctx, clock, clockFrame(11, data, other))
					end, refused := MustSucceed2(clock.Commit(ctx, skipData))
					Expect(refused).To(BeTrue())
					Expect(end).To(BeZero())
					Expect(stored(ctx, data)).To(Equal([]int64{10}))
					Expect(stored(ctx, other)).To(Equal([]int64{10, 11}))
					Expect(clock.CommitHeld(ctx, []cesium.ChannelKey{data})).
						To(Succeed())
					Expect(clock.Close()).To(Succeed())
					Expect(stored(ctx, data)).To(Equal([]int64{10, 11}))
					fr := MustSucceed(db.Read(ctx, telem.NewRangeSeconds(11, 12), data))
					Expect(fr.Get(data).Series).To(HaveLen(1))
					Expect(fr.Get(data).Series[0].Unmarshal[int64]()).
						To(Equal([]int64{11}))
				},
			)

			It(
				"Should commit the clock in keys before its data channels",
				func(ctx SpecContext) {
					clock := openClock(ctx, data)
					mustWrite(ctx, clock, clockFrame(10, data))
					mustWrite(ctx, clock, clockFrame(11, data))
					end, refused := MustSucceed2(clock.Commit(ctx, skipIndex))
					Expect(refused).To(BeTrue())
					Expect(end).To(BeZero())
					Expect(stamps(ctx)).To(BeZero())
					Expect(clock.CommitHeld(
						ctx,
						[]cesium.ChannelKey{idx, data},
					)).To(Succeed())
					Expect(clock.Close()).To(Succeed())
					Expect(stamps(ctx)).To(Equal(int64(2)))
					Expect(stored(ctx, data)).To(Equal([]int64{10, 11}))
				},
			)

			It(
				"Should return a validation error for a key that the writer does not "+
					"write, and commit nothing",
				func(ctx SpecContext) {
					clock := openClock(ctx, data)
					mustWrite(ctx, clock, clockFrame(10, data))
					err := clock.CommitHeld(ctx, []cesium.ChannelKey{data, other})
					Expect(err).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(
							"the writer does not write the channel",
						)),
					))
					Expect(MustBeOk(errors.AsType[cesium.ChannelError](err)).Key).
						To(Equal(other))
					Expect(stamps(ctx)).To(BeZero())
					Expect(stored(ctx, data)).To(BeEmpty())
					Expect(mustCommit(ctx, clock)).To(Equal(10*telem.SecondTS + 1))
					Expect(clock.Close()).To(Succeed())
					Expect(stored(ctx, data)).To(Equal([]int64{10}))
				},
			)

			It(
				"Should commit nothing for a channel with no uncommitted samples",
				func(ctx SpecContext) {
					clock := openClock(ctx, data)
					Expect(clock.CommitHeld(
						ctx,
						[]cesium.ChannelKey{idx, data},
					)).To(Succeed())
					mustWrite(ctx, clock, clockFrame(10, data))
					Expect(mustCommit(ctx, clock)).To(Equal(10*telem.SecondTS + 1))
					Expect(clock.CommitHeld(
						ctx,
						[]cesium.ChannelKey{idx, data},
					)).To(Succeed())
					Expect(clock.Close()).To(Succeed())
					Expect(stamps(ctx)).To(Equal(int64(1)))
					Expect(stored(ctx, data)).To(Equal([]int64{10}))
				},
			)

			It(
				"Should leave the samples of a data channel that another holder's "+
					"commit stored",
				func(ctx SpecContext) {
					clock := openClock(ctx, data)
					mustWrite(ctx, clock, clockFrame(10, data))
					_, skipped := MustSucceed2(
						clock.Write(ctx, clockFrame(11, data), skipData),
					)
					Expect(skipped).To(BeTrue())
					values := MustOpen(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{data},
						Clock:    idx,
						Start:    11 * telem.SecondTS,
					}))
					mustWrite(ctx, values, telem.UnaryFrame(
						data,
						telem.NewSeriesV[int64](110),
					))
					end, refused := MustSucceed2(clock.Commit(ctx, skipData))
					Expect(refused).To(BeTrue())
					Expect(end).To(BeZero())
					Expect(mustCommit(ctx, values)).To(Equal(11*telem.SecondTS + 1))
					Expect(stored(ctx, data)).To(Equal([]int64{10, 110}))
					Expect(clock.CommitHeld(ctx, []cesium.ChannelKey{data})).
						To(Succeed())
					Expect(clock.Close()).To(Succeed())
					Expect(stored(ctx, data)).To(Equal([]int64{10, 110}))
				},
			)

			It(
				"Should leave the stamps of its clock that a later commit of another "+
					"holder stored",
				func(ctx SpecContext) {
					clock := openClock(ctx, data)
					mustWrite(ctx, clock, clockFrame(10, data))
					streamer := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{idx, data},
						Clock:    idx,
						Start:    10 * telem.SecondTS,
						Unstored: true,
					}))
					mustWrite(ctx, streamer, clockFrame(11, data))
					Expect(mustCommit(ctx, streamer)).To(Equal(11*telem.SecondTS + 1))
					Expect(streamer.Close()).To(Succeed())
					Expect(clock.CommitHeld(ctx, []cesium.ChannelKey{idx, data})).
						To(Succeed())
					Expect(clock.Close()).To(Succeed())
					Expect(stamps(ctx)).To(Equal(int64(1)))
					Expect(stored(ctx, data)).To(Equal([]int64{10}))
				},
			)

			DescribeTable(
				"Should leave a channel that the writer did not write, when another "+
					"holder wrote it and did not commit",
				func(ctx SpecContext, onClock bool, wantStamps int64) {
					holderKeys := []cesium.ChannelKey{data}
					written := telem.UnaryFrame(data, telem.NewSeriesV[int64](10, 11))
					unwritten := data
					if onClock {
						holderKeys = []cesium.ChannelKey{idx, data}
						written = telem.MultiFrame(holderKeys, []telem.Series{
							telem.NewSeriesSecondsTSV(10, 11),
							telem.NewSeriesV[int64](10, 11),
						})
						unwritten = idx
					} else {
						stamper := openClock(ctx)
						mustWrite(ctx, stamper, telem.UnaryFrame(
							idx,
							telem.NewSeriesSecondsTSV(10, 11),
						))
						mustCommit(ctx, stamper)
						Expect(stamper.Close()).To(Succeed())
					}
					holder := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: holderKeys,
						Clock:    idx,
						Start:    10 * telem.SecondTS,
					}))
					mustWrite(ctx, holder, written)
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{unwritten},
						Clock:    idx,
						Start:    10 * telem.SecondTS,
					}))
					Expect(w.CommitHeld(ctx, []cesium.ChannelKey{unwritten})).
						To(Succeed())
					Expect(w.Close()).To(Succeed())
					Expect(holder.Close()).To(Succeed())
					Expect(stamps(ctx)).To(Equal(wantStamps))
					Expect(stored(ctx, data)).To(BeEmpty())
				},
				Entry("on a data channel", false, int64(2)),
				Entry("on the clock", true, int64(0)),
			)

			It(
				"Should drop at Close the samples of a channel that keys leave out",
				func(ctx SpecContext) {
					clock := openClock(ctx, data, other)
					mustWrite(ctx, clock, clockFrame(10, data, other))
					end, refused := MustSucceed2(clock.Commit(
						ctx,
						func(k cesium.ChannelKey) bool { return k != idx },
					))
					Expect(refused).To(BeTrue())
					Expect(end).To(BeZero())
					Expect(clock.CommitHeld(ctx, []cesium.ChannelKey{data})).
						To(Succeed())
					Expect(clock.Close()).To(Succeed())
					Expect(stored(ctx, data)).To(Equal([]int64{10}))
					Expect(stored(ctx, other)).To(BeEmpty())
				},
			)

			It(
				"Should leave to a later commit the samples that wait for the "+
					"uncommitted stamps of the writer's own clock",
				func(ctx SpecContext) {
					clock := openClock(ctx, data, other)
					mustWrite(ctx, clock, clockFrame(10, data, other))
					_, refused := MustSucceed2(clock.Commit(ctx, skipData))
					Expect(refused).To(BeTrue())
					mustWrite(ctx, clock, clockFrame(11, data, other))
					Expect(clock.CommitHeld(ctx, []cesium.ChannelKey{data})).
						To(Succeed())
					Expect(stored(ctx, data)).To(Equal([]int64{10}))
					_, skipped := MustSucceed2(
						clock.Write(ctx, clockFrame(12, data, other), skipData),
					)
					Expect(skipped).To(BeTrue())
					Expect(mustCommit(ctx, clock)).To(Equal(12*telem.SecondTS + 1))
					Expect(clock.Close()).To(Succeed())
					Expect(stored(ctx, data)).To(Equal([]int64{10, 11}))
					Expect(stored(ctx, other)).To(Equal([]int64{10, 11, 12}))
				},
			)

			DescribeTable(
				"Should drop at Close, with no report, the samples that wait for the "+
					"uncommitted stamps of the writer's own clock, with the stamps",
				func(
					ctx SpecContext,
					committed bool,
					wantStamps, wantData types.GomegaMatcher,
				) {
					reportDB, reports := openReportDB(ctx)
					keys := []cesium.ChannelKey{idx, data}
					clock := MustSucceed(reportDB.OpenWriter(ctx, cesium.WriterConfig{
						Channels: keys,
						Clock:    idx,
						Start:    10 * telem.SecondTS,
					}))
					mustWrite(ctx, clock, clockFrame(10, data))
					if committed {
						_, refused := MustSucceed2(clock.Commit(ctx, skipData))
						Expect(refused).To(BeTrue())
						mustWrite(ctx, clock, clockFrame(11, data))
					}
					Expect(clock.CommitHeld(ctx, []cesium.ChannelKey{data})).
						To(Succeed())
					Expect(clock.Close()).To(Succeed())
					fr := MustSucceed(reportDB.Read(ctx, telem.TimeRangeMax, keys...))
					Expect(fr.Get(idx).Series).To(wantStamps)
					Expect(fr.Get(data).Series).To(wantData)
					Expect(reports).ToNot(Receive())
				},
				Entry("with no stamp committed", false, BeEmpty(), BeEmpty()),
				Entry(
					"with the first stamp committed",
					true,
					ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(10))),
					ConsistOf(MatchSeriesDataV[int64](10)),
				),
			)

			DescribeTable(
				"Should store the samples that another writer's clock stamps, with no "+
					"error, and drop the rest at Close with one report per channel",
				func(
					ctx SpecContext,
					stamped telem.Series,
					want []int64,
					report string,
				) {
					reportDB, reports := openReportDB(ctx)
					if stamped.Len() > 0 {
						clock := MustSucceed(
							reportDB.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{idx},
								Clock:    idx,
								Start:    10 * telem.SecondTS,
							}),
						)
						mustWrite(ctx, clock, telem.UnaryFrame(idx, stamped))
						mustCommit(ctx, clock)
						Expect(clock.Close()).To(Succeed())
					}
					keys := []cesium.ChannelKey{data, other}
					values := MustSucceed(reportDB.OpenWriter(ctx, cesium.WriterConfig{
						Channels: keys,
						Clock:    idx,
						Start:    10 * telem.SecondTS,
					}))
					mustWrite(ctx, values, telem.MultiFrame(keys, []telem.Series{
						telem.NewSeriesV[int64](100, 110, 120),
						telem.NewSeriesV[int64](100, 110, 120),
					}))
					Expect(values.CommitHeld(ctx, keys)).To(Succeed())
					Expect(storedIn(ctx, reportDB, data)).To(Equal(want))
					Expect(storedIn(ctx, reportDB, other)).To(Equal(want))
					Expect(values.Close()).To(Succeed())
					Expect(storedIn(ctx, reportDB, data)).To(Equal(want))
					Expect(storedIn(ctx, reportDB, other)).To(Equal(want))
					Expect(reports).To(Receive(matchDiscontinuous(report)))
					Expect(reports).To(Receive(matchDiscontinuous(report)))
					Expect(reports).ToNot(Receive())
				},
				Entry(
					"with stamps for some of the samples",
					telem.NewSeriesSecondsTSV(10, 11),
					[]int64{100, 110},
					"samples 2 to 2",
				),
				Entry("with no stamps", telem.Series{}, []int64{}, "samples 0 to 2"),
			)

			It(
				"Should store at Close the samples that another writer's clock stamps "+
					"after the held commit, while another writer holds the channel",
				func(ctx SpecContext) {
					reportDB, reports := openReportDB(ctx)
					clock := MustSucceed(reportDB.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{idx},
						Clock:    idx,
						Start:    10 * telem.SecondTS,
					}))
					mustWrite(ctx, clock, telem.UnaryFrame(
						idx,
						telem.NewSeriesSecondsTSV(10, 11),
					))
					mustCommit(ctx, clock)
					values := MustSucceed(reportDB.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{data},
						Clock:    idx,
						Start:    10 * telem.SecondTS,
					}))
					mustWrite(ctx, values, telem.UnaryFrame(
						data,
						telem.NewSeriesV[int64](100, 110, 120),
					))
					holder := MustSucceed(reportDB.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{data},
						Clock:    idx,
						Start:    10 * telem.SecondTS,
					}))
					Expect(values.CommitHeld(ctx, []cesium.ChannelKey{data})).
						To(Succeed())
					Expect(storedIn(ctx, reportDB, data)).To(Equal([]int64{100, 110}))
					mustWrite(ctx, clock, telem.UnaryFrame(
						idx,
						telem.NewSeriesSecondsTSV(12),
					))
					mustCommit(ctx, clock)
					Expect(values.Close()).To(Succeed())
					Expect(storedIn(ctx, reportDB, data)).
						To(Equal([]int64{100, 110, 120}))
					Expect(holder.Close()).To(Succeed())
					Expect(clock.Close()).To(Succeed())
					Expect(storedIn(ctx, reportDB, data)).
						To(Equal([]int64{100, 110, 120}))
					Expect(reports).ToNot(Receive())
				},
			)

			DescribeTable(
				"Should succeed on a writer that stores no samples when another "+
					"writer's clock does not stamp them yet",
				func(ctx SpecContext, stamped telem.Series) {
					if stamped.Len() > 0 {
						clock := openClock(ctx)
						mustWrite(ctx, clock, telem.UnaryFrame(idx, stamped))
						mustCommit(ctx, clock)
						Expect(clock.Close()).To(Succeed())
					}
					values := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{data},
						Clock:    idx,
						Start:    10 * telem.SecondTS,
						Unstored: true,
					}))
					mustWrite(ctx, values, telem.UnaryFrame(
						data,
						telem.NewSeriesV[int64](100, 110, 120),
					))
					Expect(values.CommitHeld(ctx, []cesium.ChannelKey{data})).
						To(Succeed())
					Expect(values.Close()).To(Succeed())
					Expect(stored(ctx, data)).To(BeEmpty())
				},
				Entry(
					"with stamps for some of the samples",
					telem.NewSeriesSecondsTSV(10, 11),
				),
				Entry("with no stamps", telem.Series{}),
			)

			It(
				"Should return the error of a data channel that fails to commit after "+
					"the clock commits, also from Close",
				func(ctx SpecContext) {
					clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{idx, data},
						Clock:    idx,
						Start:    10 * telem.SecondTS,
						Bounded:  true,
					}))
					MustOpen(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{data},
						Clock:    idx,
						Start:    12 * telem.SecondTS,
					}))
					for s := telem.TimeStamp(10); s <= 12; s++ {
						mustWrite(ctx, clock, clockFrame(s, data))
					}
					matchRefused := SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(func(err error) bool {
							_, held := errors.AsType[cesium.HeldError](err)
							ch, ok := errors.AsType[cesium.ChannelError](err)
							return held && ok && ch.Key == data
						}, "a held refusal of the data channel"),
					)
					Expect(clock.CommitHeld(
						ctx,
						[]cesium.ChannelKey{idx, data},
					)).To(matchRefused)
					Expect(clock.Close()).To(matchRefused)
					Expect(stamps(ctx)).To(Equal(int64(3)))
					Expect(stored(ctx, data)).To(BeEmpty())
				},
			)

			It(
				"Should store the stamped samples of each channel after a write that "+
					"skipped one, and drop the rest at Close with one report",
				func(ctx SpecContext) {
					reportDB, reports := openReportDB(ctx)
					clock := MustSucceed(reportDB.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{idx},
						Clock:    idx,
						Start:    10 * telem.SecondTS,
					}))
					mustWrite(ctx, clock, telem.UnaryFrame(
						idx,
						telem.NewSeriesSecondsTSV(10, 11),
					))
					mustCommit(ctx, clock)
					Expect(clock.Close()).To(Succeed())
					keys := []cesium.ChannelKey{data, other}
					values := MustSucceed(reportDB.OpenWriter(ctx, cesium.WriterConfig{
						Channels: keys,
						Clock:    idx,
						Start:    10 * telem.SecondTS,
					}))
					mustWrite(ctx, values, telem.MultiFrame(keys, []telem.Series{
						telem.NewSeriesV[int64](100, 110),
						telem.NewSeriesV[int64](100, 110),
					}))
					_, skipped := MustSucceed2(values.Write(
						ctx,
						telem.MultiFrame(keys, []telem.Series{
							telem.NewSeriesV[int64](120),
							telem.NewSeriesV[int64](120),
						}),
						func(k cesium.ChannelKey) bool { return k == other },
					))
					Expect(skipped).To(BeTrue())
					Expect(values.CommitHeld(ctx, keys)).To(Succeed())
					Expect(values.Close()).To(Succeed())
					Expect(storedIn(ctx, reportDB, data)).To(Equal([]int64{100, 110}))
					Expect(storedIn(ctx, reportDB, other)).To(Equal([]int64{100, 110}))
					Expect(reports).To(Receive(matchDiscontinuous("samples 2 to 2")))
					Expect(reports).ToNot(Receive())
				},
			)

			It(
				"Should fail when no commit of another writer's clock can stamp the "+
					"start of the writer, and store none of its samples",
				func(ctx SpecContext) {
					clock := openClock(ctx)
					mustWrite(ctx, clock, telem.UnaryFrame(
						idx,
						telem.NewSeriesSecondsTSV(10, 11, 12),
					))
					mustCommit(ctx, clock)
					Expect(clock.Close()).To(Succeed())
					values := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{data},
						Clock:    idx,
						Start:    10*telem.SecondTS + 500*telem.MillisecondTS,
					}))
					mustWrite(ctx, values, telem.UnaryFrame(
						data,
						telem.NewSeriesV[int64](100),
					))
					matchUnstampable := SatisfyAll(
						MatchError(index.ErrDiscontinuous),
						MatchError(func(err error) bool {
							ch, ok := errors.AsType[cesium.ChannelError](err)
							return ok && ch.Key == data
						}, "an error of the data channel"),
					)
					Expect(values.CommitHeld(ctx, []cesium.ChannelKey{data})).
						To(matchUnstampable)
					Expect(values.Close()).To(matchUnstampable)
					Expect(stored(ctx, data)).To(BeEmpty())
				},
			)

			It(
				"Should commit a channel that a commit held for stamps, and leave "+
					"the other channels to Close",
				func(ctx SpecContext) {
					keys := []cesium.ChannelKey{data, other}
					values := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: keys,
						Clock:    idx,
						Start:    10 * telem.SecondTS,
					}))
					mustWrite(ctx, values, telem.MultiFrame(keys, []telem.Series{
						telem.NewSeriesV[int64](100, 110, 120),
						telem.NewSeriesV[int64](100, 110, 120),
					}))
					end, refused := MustSucceed2(values.Commit(ctx, skipData))
					Expect(refused).To(BeTrue())
					Expect(end).To(BeZero())
					clock := openClock(ctx)
					mustWrite(ctx, clock, telem.UnaryFrame(
						idx,
						telem.NewSeriesSecondsTSV(10, 11, 12),
					))
					mustCommit(ctx, clock)
					Expect(clock.Close()).To(Succeed())
					Expect(stored(ctx, other)).To(BeEmpty())
					Expect(values.CommitHeld(ctx, []cesium.ChannelKey{data})).
						To(Succeed())
					Expect(stored(ctx, data)).To(Equal([]int64{100, 110, 120}))
					Expect(stored(ctx, other)).To(BeEmpty())
					Expect(values.Close()).To(Succeed())
					Expect(stored(ctx, data)).To(Equal([]int64{100, 110, 120}))
					Expect(stored(ctx, other)).To(Equal([]int64{100, 110, 120}))
				},
			)

			It(
				"Should leave a channel that it stored at a later commit with no new "+
					"samples, with no skip call",
				func(ctx SpecContext) {
					clock := openClock(ctx, data, other)
					mustWrite(ctx, clock, clockFrame(10, data, other))
					mustCommit(ctx, clock)
					mustWrite(ctx, clock, clockFrame(11, data, other))
					_, refused := MustSucceed2(clock.Commit(ctx, skipData))
					Expect(refused).To(BeTrue())
					Expect(clock.CommitHeld(ctx, []cesium.ChannelKey{data})).
						To(Succeed())
					end, refused := MustSucceed2(clock.Commit(ctx, skipData))
					Expect(refused).To(BeFalse())
					Expect(end).To(Equal(10*telem.SecondTS + 1))
					Expect(clock.Close()).To(Succeed())
					Expect(stored(ctx, data)).To(Equal([]int64{10, 11}))
					Expect(stored(ctx, other)).To(Equal([]int64{10, 11}))
				},
			)

			It(
				"Should end the promise of a held commit for a channel that it stores "+
					"after a write landed in it, so Close commits only the others",
				func(ctx SpecContext) {
					keys := []cesium.ChannelKey{data, other}
					values := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: keys,
						Clock:    idx,
						Start:    10 * telem.SecondTS,
					}))
					mustWrite(ctx, values, telem.MultiFrame(keys, []telem.Series{
						telem.NewSeriesV[int64](100, 110, 120),
						telem.NewSeriesV[int64](100, 110, 120),
					}))
					end, refused := MustSucceed2(values.Commit(ctx, nil))
					Expect(refused).To(BeFalse())
					Expect(end).To(Equal(10 * telem.SecondTS))
					_, skipped := MustSucceed2(values.Write(
						ctx,
						telem.MultiFrame(keys, []telem.Series{
							telem.NewSeriesV[int64](130),
							telem.NewSeriesV[int64](130),
						}),
						func(k cesium.ChannelKey) bool { return k == other },
					))
					Expect(skipped).To(BeTrue())
					clock := openClock(ctx)
					mustWrite(ctx, clock, telem.UnaryFrame(
						idx,
						telem.NewSeriesSecondsTSV(10, 11, 12, 13),
					))
					mustCommit(ctx, clock)
					Expect(clock.Close()).To(Succeed())
					Expect(values.CommitHeld(ctx, []cesium.ChannelKey{data})).
						To(Succeed())
					Expect(stored(ctx, data)).To(Equal([]int64{100, 110, 120, 130}))
					Expect(stored(ctx, other)).To(BeEmpty())
					Expect(values.Close()).To(Succeed())
					Expect(stored(ctx, data)).To(Equal([]int64{100, 110, 120, 130}))
					Expect(stored(ctx, other)).To(Equal([]int64{100, 110, 120}))
				},
			)

			It(
				"Should commit nothing on the pointer log layout",
				func(ctx SpecContext) {
					logDB := mustOpenDBOnFS(ctx, openFS(), cesium.WithPointerLog())
					createWithIndex(ctx, logDB, idx, data, telem.Int64T)
					clock := MustSucceed(logDB.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{idx, data},
						Clock:    idx,
						Start:    10 * telem.SecondTS,
					}))
					mustWrite(ctx, clock, clockFrame(10, data))
					Expect(clock.CommitHeld(
						ctx,
						[]cesium.ChannelKey{idx, data},
					)).To(Succeed())
					fr := MustSucceed(logDB.Read(ctx, telem.TimeRangeMax, idx, data))
					Expect(fr.Get(idx).Len()).To(BeZero())
					Expect(fr.Get(data).Len()).To(BeZero())
					Expect(clock.Close()).To(Succeed())
				},
			)
		})
	}
})
