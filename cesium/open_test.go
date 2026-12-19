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
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"strconv"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap/zapcore"
)

var _ = Describe("Close", func() {
	It("Should fail while Run runs", func(ctx SpecContext) {
		// The cleanup closes db after Run returns, and asserts that it succeeds.
		db := DeferCloseContext(
			MustSucceed(cesium.Open(ctx, "", cesium.WithFS(fs.NewMem()))),
		)
		StartRun(db.Run)
		Expect(db.Close(ctx)).To(MatchError(cesium.ErrOpen))
	})

	It(
		"Should close the channels that a refused Close left open on the next Close",
		func(ctx SpecContext) {
			faulty := WrapFaultyFS(fs.NewMem())
			db := openDBOnFS(ctx, faulty)
			var (
				idx  = GenerateChannelKey()
				data = GenerateChannelKey()
			)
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
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Start:    10 * telem.SecondTS,
				Channels: []cesium.ChannelKey{idx, data},
				Clock:    idx,
			}))
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{idx, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](1, 2),
				},
			))
			mustCommit(ctx, w)
			Expect(db.Close(ctx)).To(MatchError(cesium.ErrOpen))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			Expect(faulty.OpenFiles()).To(BeZero())
			Expect(db.Close(ctx)).To(Succeed())
			db = mustOpenDBOnFS(ctx, faulty)
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			Expect(fr.Get(data).Series[0]).To(MatchSeriesDataV[int64](1, 2))
		},
	)
})

var _ = Describe("Run", func() {
	var db *cesium.DB
	BeforeEach(func() {
		DeferCleanup(func() { db = nil })
	})
	BeforeEach(func(ctx SpecContext) {
		db = DeferCloseContext(
			MustSucceed(cesium.Open(ctx, "", cesium.WithFS(fs.NewMem()))),
		)
	})

	It("Should fail while another Run runs", func(ctx SpecContext) {
		StartRun(db.Run)
		Expect(db.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
	})

	It("Should fail after an earlier Run returns", func(ctx SpecContext) {
		StartRun(db.Run)()
		Expect(db.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
	})

	It("Should fail after Close", func(ctx SpecContext) {
		Expect(db.Close(ctx)).To(Succeed())
		Expect(db.Run(ctx)).To(MatchError(cesium.ErrDBClosed))
	})
})

var _ = Describe("Options", func() {
	DescribeTable(
		"Should reject an invalid option",
		func(ctx SpecContext, opt cesium.Option, message string) {
			Expect(cesium.Open(ctx, "", cesium.WithFS(fs.NewMem()), opt)).Error().
				To(MatchError(ContainSubstring(message)))
		},
		Entry(
			"a non-positive chunk size",
			cesium.WithChunkSize(0),
			"chunk_size: must be positive",
		),
		Entry(
			"a negative part size",
			cesium.WithPartSize(-1),
			"part_size: must be greater than or equal to 0",
		),
	)

	DescribeTable(
		"Should move the sealed segment records of a head to a part at a switch only "+
			"when they pass the part size",
		func(ctx SpecContext, size telem.Size, moved bool) {
			mem := fs.NewMem()
			clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
			db := MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(mem), heldIdentity(mem),
				cesium.WithPointerLog(),
				cesium.WithClock(clock),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithPartSize(size),
			))
			stop := StartRun(db.Run)
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key:      1,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			Expect(write(ctx, db, telem.SecondTS, telem.UnaryFrame(
				cesium.ChannelKey(1),
				telem.NewSeries([]telem.TimeStamp{telem.SecondTS}),
			))).To(Succeed())
			switchTwice(clock, mem)
			Expect(mem.Exists("0000000000000001.part")).To(Equal(moved))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		},
		Entry("a part size of 1 byte", telem.Size(1), true),
		Entry(
			"a part size of zero, which keeps the default of 8 MiB",
			telem.Size(0),
			false,
		),
	)
})

var _ = Describe("Open", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, Ordered, func() {
			var fs fs.FS
			BeforeAll(func() {
				ShouldNotLeakGoroutines()
				fs = openFS()
			})
			Describe("Opening db on existing folder", func() {
				It(
					"Should not panic when opening a db in a directory with already existing files",
					func(ctx SpecContext) {
						s := MustSucceed(fs.Sub("sub"))
						MustSucceed(s.Sub("1234notnumeric"))
						f := MustSucceed(s.Open("123.txt", os.O_CREATE))
						Expect(f.Close()).To(Succeed())

						db := openDBOnFS(ctx, s)
						Expect(db.Close(ctx)).To(Succeed())
					},
				)

				DescribeTable(
					"Should skip and report a numeric folder whose metadata cannot be "+
						"read, delete nothing, and load the rest",
					func(ctx SpecContext, dir string, emptyMeta bool) {
						s := MustSucceed(fs.Sub(dir))
						db := openDBOnFS(ctx, s)
						key := GenerateChannelKey()
						Expect(db.CreateChannel(ctx, cesium.Channel{
							Key:      key,
							IsIndex:  true,
							DataType: telem.TimestampT,
						})).To(Succeed())
						Expect(db.Close(ctx)).To(Succeed())
						bad := MustSucceed(s.Sub("999999"))
						if emptyMeta {
							f := MustSucceed(bad.Open("meta.json", os.O_CREATE))
							Expect(f.Close()).To(Succeed())
						}
						db, errs := openReporting(ctx, s)
						MustSucceed(db.RetrieveChannel(ctx, key))
						expectSkipped(ctx, db, 999999, key)
						Expect(db.RetrieveChannels(ctx, key, 999999)).Error().
							To(beSkipped())
						Expect(errs).To(Receive(SatisfyAll(
							beMarked(cesium.ErrMetaInvalid),
							MatchError(ContainSubstring("999999")),
						)))
						Expect(errs).ToNot(Receive())
						Expect(db.Close(ctx)).To(Succeed())
						Expect(s.Exists("999999")).To(BeTrue())
					},
					Entry("an empty folder", "sub-empty", false),
					Entry("an empty metadata file", "sub-empty-meta", true),
				)

				It(
					"Should refuse a create on the key of a skipped directory, and "+
						"remove the directory on a delete of the key",
					func(ctx SpecContext) {
						s := MustSucceed(fs.Sub("skipped_delete"))
						MustSucceed(s.Sub("999999"))
						db, errs := openReporting(ctx, s)
						Expect(errs).To(Receive(beMarked(cesium.ErrMetaInvalid)))
						create := func() error {
							return db.CreateChannel(ctx, cesium.Channel{
								Key:      999999,
								IsIndex:  true,
								DataType: telem.TimestampT,
							})
						}
						Expect(create()).To(SatisfyAll(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring(
								"Open skipped a directory with its key",
							)),
						))
						Expect(db.Delete([]cesium.ChannelKey{999999})).To(Succeed())
						Eventually(s.Exists).WithArguments("999999").Should(BeFalse())
						Eventually(create).Should(Succeed())
						Expect(db.Close(ctx)).To(Succeed())
					},
				)

				It(
					"Should skip and report a channel with data whose channel file "+
						"fails its check on the pointer log, and keep its files",
					func(ctx SpecContext) {
						s := MustSucceed(fs.Sub("skipped_log"))
						db := openDBOnFS(ctx, s, cesium.WithPointerLog())
						stop := GoRun(ctx, db.Run)
						key, clock := GenerateChannelKey(), GenerateChannelKey()
						for _, k := range []cesium.ChannelKey{key, clock} {
							Expect(db.CreateChannel(ctx, cesium.Channel{
								Key:      k,
								IsIndex:  true,
								DataType: telem.TimestampT,
							})).To(Succeed())
						}
						Expect(writeSeries(
							ctx,
							db,
							key,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10, 11),
						)).To(Succeed())
						Expect(stop()).To(Succeed())
						Expect(db.Close(ctx)).To(Succeed())
						name := damageChannelFile(s, key)
						db, errs := openReporting(ctx, s, cesium.WithPointerLog())
						Expect(errs).To(Receive(beMarked(cesium.ErrMetaInvalid)))
						Expect(errs).ToNot(Receive())
						stop = GoRun(ctx, db.Run)
						expectSkipped(ctx, db, key, clock)
						Expect(stop()).To(Succeed())
						Expect(db.Close(ctx)).To(Succeed())
						Expect(s.Exists(name)).To(BeTrue())
					},
				)

				It(
					"Should skip and report a channel whose metadata names a data "+
						"channel as its index, delete nothing, and load the rest",
					func(ctx SpecContext) {
						s := MustSucceed(fs.Sub("data_index"))
						idx, data := createIndexed(ctx, s)
						db := openDBOnFS(ctx, s)
						next := GenerateChannelKey()
						Expect(db.CreateChannel(ctx, cesium.Channel{
							Key:      next,
							Index:    idx,
							DataType: telem.Int64T,
						})).To(Succeed())
						Expect(db.Close(ctx)).To(Succeed())
						setMeta(s, next, map[string]any{"index": data})
						db, errs := openReporting(ctx, s)
						MustSucceed(db.RetrieveChannel(ctx, idx))
						MustSucceed(db.RetrieveChannel(ctx, data))
						Expect(db.RetrieveChannel(ctx, next)).Error().
							To(beSkipped())
						Expect(errs).To(Receive(SatisfyAll(
							beMarked(cesium.ErrMetaInvalid),
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring(fmt.Sprintf(
								"channel <%d>: skipped",
								next,
							))),
							MatchError(ContainSubstring(fmt.Sprintf(
								"index: channel <%d>: not an index",
								data,
							))),
						)))
						Expect(errs).ToNot(Receive())
						Expect(db.Close(ctx)).To(Succeed())
						Expect(s.Exists(strconv.Itoa(int(next)))).To(BeTrue())
					},
				)

				It(
					"Should skip and report a data channel whose index is skipped, "+
						"and delete nothing",
					func(ctx SpecContext) {
						s := MustSucceed(fs.Sub("skipped_index"))
						idx, data := createIndexed(ctx, s)
						idxDir := MustSucceed(s.Sub(strconv.Itoa(int(idx))))
						Expect(idxDir.Remove("meta.json")).To(Succeed())
						db, errs := openReporting(ctx, s)
						for _, key := range []cesium.ChannelKey{idx, data} {
							Expect(db.RetrieveChannel(ctx, key)).Error().
								To(beSkipped())
						}
						var first, second error
						Expect(errs).To(Receive(&first))
						Expect(errs).To(Receive(&second))
						Expect(errs).ToNot(Receive())
						Expect([]error{first, second}).To(ConsistOf(
							SatisfyAll(
								beMarked(cesium.ErrMetaInvalid),
								MatchError(ContainSubstring(fmt.Sprintf(
									"channel <%d>: skipped",
									idx,
								))),
							),
							SatisfyAll(
								beMarked(cesium.ErrMetaInvalid),
								MatchError(ContainSubstring(fmt.Sprintf(
									"channel <%d>: skipped",
									data,
								))),
								MatchError(ContainSubstring(fmt.Sprintf(
									"index: channel <%d>: no metadata file",
									idx,
								))),
							),
						))
						Expect(db.Close(ctx)).To(Succeed())
						for _, key := range []cesium.ChannelKey{idx, data} {
							Expect(s.Exists(strconv.Itoa(int(key)))).To(BeTrue())
						}
					},
				)

				It(
					"Should skip and report a data channel whose metadata names it as "+
						"its own index",
					func(ctx SpecContext) {
						s := MustSucceed(fs.Sub("self_index"))
						idx, data := createIndexed(ctx, s)
						setMeta(s, data, map[string]any{"index": data})
						db, errs := openReporting(ctx, s)
						MustSucceed(db.RetrieveChannel(ctx, idx))
						Expect(db.RetrieveChannel(ctx, data)).Error().
							To(beSkipped())
						Expect(errs).To(Receive(SatisfyAll(
							beMarked(cesium.ErrMetaInvalid),
							MatchError(ContainSubstring(fmt.Sprintf(
								"channel <%d>: skipped",
								data,
							))),
							MatchError(ContainSubstring(fmt.Sprintf(
								"index: channel <%d>: not an index",
								data,
							))),
						)))
						Expect(errs).ToNot(Receive())
						Expect(db.Close(ctx)).To(Succeed())
						Expect(s.Exists(strconv.Itoa(int(data)))).To(BeTrue())
					},
				)

				It(
					"Should skip and report a channel directory whose metadata names "+
						"another channel, and delete nothing",
					func(ctx SpecContext) {
						s := MustSucceed(fs.Sub("other_meta"))
						idx, data := createIndexed(ctx, s)
						setMeta(s, idx, map[string]any{
							"key":       data,
							"is_index":  false,
							"index":     idx,
							"data_type": telem.Int64T,
						})
						db, errs := openReporting(ctx, s)
						for _, key := range []cesium.ChannelKey{idx, data} {
							Expect(db.RetrieveChannel(ctx, key)).Error().
								To(beSkipped())
						}
						var first, second error
						Expect(errs).To(Receive(&first))
						Expect(errs).To(Receive(&second))
						Expect(errs).ToNot(Receive())
						names := MatchError(ContainSubstring(fmt.Sprintf(
							"metadata names channel <%d> in the directory of "+
								"channel <%d>",
							data,
							idx,
						)))
						Expect([]error{first, second}).To(ConsistOf(
							SatisfyAll(beMarked(cesium.ErrMetaInvalid), names),
							SatisfyAll(
								beMarked(cesium.ErrMetaInvalid),
								names,
								MatchError(ContainSubstring(fmt.Sprintf(
									"channel <%d>: skipped",
									data,
								))),
							),
						))
						Expect(db.Close(ctx)).To(Succeed())
						for _, key := range []cesium.ChannelKey{idx, data} {
							Expect(s.Exists(strconv.Itoa(int(key)))).To(BeTrue())
						}
					},
				)

				It(
					"Should skip and report a data channel whose index directory "+
						"holds a virtual channel",
					func(ctx SpecContext) {
						s := MustSucceed(fs.Sub("virtual_index"))
						idx, data := createIndexed(ctx, s)
						setMeta(s, idx, map[string]any{
							"virtual":   true,
							"is_index":  false,
							"index":     0,
							"data_type": telem.Int64T,
						})
						db, errs := openReporting(ctx, s)
						Expect(db.RetrieveChannel(ctx, data)).Error().
							To(beSkipped())
						Expect(errs).To(Receive(SatisfyAll(
							beMarked(cesium.ErrMetaInvalid),
							MatchError(ContainSubstring(fmt.Sprintf(
								"channel <%d>: skipped",
								data,
							))),
							MatchError(ContainSubstring(fmt.Sprintf(
								"index: channel <%d>: does not exist",
								idx,
							))),
						)))
						Expect(errs).ToNot(Receive())
						Expect(db.Close(ctx)).To(Succeed())
						Expect(s.Exists(strconv.Itoa(int(data)))).To(BeTrue())
					},
				)

				It(
					"Should not error when db gets created with proper numeric folders",
					func(ctx SpecContext) {
						s := MustSucceed(fs.Sub("sub0"))
						db := openDBOnFS(ctx, s)
						key := GenerateChannelKey()

						Expect(db.CreateChannel(ctx, cesium.Channel{
							Key:      key,
							IsIndex:  true,
							DataType: telem.TimestampT,
						})).To(Succeed())
						Expect(db.Close(ctx)).To(Succeed())

						db = openDBOnFS(ctx, s)
						ch := MustSucceed(db.RetrieveChannel(ctx, key))

						Expect(ch.Key).To(Equal(key))
						Expect(ch.IsIndex).To(BeTrue())

						Expect(write(ctx, db, 1*telem.SecondTS, telem.MultiFrame(
							[]cesium.ChannelKey{key},
							[]telem.Series{telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5)},
						))).To(Succeed())

						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
						Expect(
							SeriesAt(f, 0),
						).To(MatchSeriesData(telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5)))
						Expect(db.Close(ctx)).To(Succeed())
					},
				)

				It(
					"Should not error when db is opened on existing directory",
					func(ctx SpecContext) {
						s := MustSucceed(fs.Sub("sub3"))
						db := openDBOnFS(ctx, s)
						indexKey := GenerateChannelKey()
						key := GenerateChannelKey()

						By("Opening two channels")
						Expect(db.CreateChannel(ctx, cesium.Channel{
							Key:      indexKey,
							IsIndex:  true,
							DataType: telem.TimestampT,
						})).To(Succeed())
						Expect(db.CreateChannel(ctx, cesium.Channel{
							Key:      key,
							Index:    indexKey,
							DataType: telem.Int64T,
						})).To(Succeed())
						Expect(write(ctx, db, 1*telem.SecondTS, telem.MultiFrame(
							[]cesium.ChannelKey{indexKey, key},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
								telem.NewSeriesV[int64](1, 2, 3, 4, 5),
							},
						))).To(Succeed())

						By("Closing the db")
						Expect(db.Close(ctx)).To(Succeed())

						By("Reopening the db on the file system with existing data")
						db = openDBOnFS(ctx, s)
						ch := MustSucceed(db.RetrieveChannel(ctx, key))
						Expect(ch).ToNot(BeNil())
						Expect(ch.Key).To(Equal(key))
						Expect(ch.Index).To(Equal(indexKey))
						Expect(ch.DataType).To(Equal(telem.Int64T))

						ch = MustSucceed(db.RetrieveChannel(ctx, indexKey))
						Expect(ch).ToNot(BeNil())
						Expect(ch.Key).To(Equal(indexKey))
						Expect(ch.IsIndex).To(BeTrue())
						Expect(ch.DataType).To(Equal(telem.TimestampT))

						By("Asserting that writes to the db still occurs normally")
						Expect(write(ctx, db, 11*telem.SecondTS, telem.MultiFrame(
							[]cesium.ChannelKey{key, indexKey},
							[]telem.Series{
								telem.NewSeriesV[int64](11, 12, 13, 14, 15),
								telem.NewSeriesSecondsTSV(11, 12, 13, 14, 15),
							},
						))).To(Succeed())

						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
						Expect(
							SeriesAt(f, 0).TimeRange,
						).To(Equal((1 * telem.SecondTS).Range(5*telem.SecondTS + 1)))
						Expect(
							SeriesAt(f, 0).Data,
						).To(Equal(telem.NewSeriesV[int64](1, 2, 3, 4, 5).Data))

						Expect(
							SeriesAt(f, 1).TimeRange,
						).To(Equal((11 * telem.SecondTS).Range(15*telem.SecondTS + 1)))
						Expect(
							SeriesAt(f, 1).Data,
						).To(Equal(telem.NewSeriesV[int64](11, 12, 13, 14, 15).Data))

						Expect(db.Close(ctx)).To(Succeed())
					},
				)
			})
		})
	}
})

func newStringSeries(values ...int64) telem.Series {
	strs := make([]string, len(values))
	for i, v := range values {
		strs[i] = strconv.FormatInt(v, 10)
	}
	return telem.NewSeriesV(strs...)
}

var _ = Describe("Open after a crash", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			// createCrashedFiles leaves the files of a crash between the saves of a
			// data channel and its index: the data domain at 10 s holds samples 10 to
			// 15, and the index domain holds 10 to 12. newSeries sets the data type.
			// It returns the data key.
			createCrashedFiles := func(
				ctx SpecContext,
				fs fs.FS,
				newSeries func(...int64) telem.Series,
			) cesium.ChannelKey {
				GinkgoHelper()
				db := mustOpenDBOnFS(ctx, fs)
				idx, data := GenerateChannelKey(), GenerateChannelKey()
				keys := []cesium.ChannelKey{idx, data}
				Expect(db.CreateChannel(
					ctx,
					cesium.Channel{
						Key:      idx,
						DataType: telem.TimestampT,
						IsIndex:  true,
					},
					cesium.Channel{
						Key:      data,
						DataType: newSeries().DataType,
						Index:    idx,
					},
				)).To(Succeed())
				Expect(write(ctx, db, 1*telem.SecondTS, telem.MultiFrame(
					keys,
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1, 2),
						newSeries(1, 2),
					},
				))).To(Succeed())
				w := DeferCloseContext(
					MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: keys,
						Start:    10 * telem.SecondTS,
						Clock:    idx,
					})),
				)
				mustWrite(ctx, w, telem.MultiFrame(
					keys,
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10, 11, 12),
						newSeries(10, 11, 12),
					},
				))
				mustCommit(ctx, w)
				By("Saving the domain of both channels")
				Expect(db.DeleteTimeRange(
					ctx,
					keys,
					nil,
					(1 * telem.SecondTS).Range(2*telem.SecondTS),
				)).To(Succeed())
				mustWrite(ctx, w, telem.MultiFrame(
					keys,
					[]telem.Series{
						telem.NewSeriesSecondsTSV(13, 14, 15),
						newSeries(13, 14, 15),
					},
				))
				mustCommit(ctx, w)
				By("Saving the domain of only the data channel")
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{data},
					nil,
					(2 * telem.SecondTS).Range(3*telem.SecondTS),
				)).To(Succeed())
				return data
			}

			It(
				"Should truncate data that its index has no timestamps for",
				func(ctx SpecContext) {
					fs := openFS()
					data := createCrashedFiles(ctx, fs, telem.NewSeriesV[int64])
					crashed := mustOpenDBOnFS(ctx, fs)
					f := MustSucceed(crashed.Read(
						ctx,
						(10 * telem.SecondTS).Range(16*telem.SecondTS),
						data,
					))
					Expect(f.Count()).To(Equal(1))
					Expect(SeriesAt(f, 0).TimeRange).To(Equal(
						(10 * telem.SecondTS).Range(12*telem.SecondTS + 1),
					))
					Expect(SeriesAt(f, 0)).To(
						MatchSeriesData(telem.NewSeriesV[int64](10, 11, 12)),
					)
				},
			)

			It(
				"Should open a channel untruncated when it fails to find the cut",
				func(ctx SpecContext) {
					faulty := WrapFaultyFS(openFS())
					data := createCrashedFiles(ctx, faulty, newStringSeries)
					faulty.SetOptions(WithFailReadAt("1.domain"))
					crashed := mustOpenDBOnFS(ctx, faulty)
					faulty.SetOptions()
					f := MustSucceed(crashed.Read(
						ctx,
						(10 * telem.SecondTS).Range(12*telem.SecondTS+1),
						data,
					))
					Expect(SeriesAt(f, 0)).To(
						MatchSeriesData(newStringSeries(10, 11, 12)),
					)
					Expect(crashed.Read(
						ctx,
						(10 * telem.SecondTS).Range(13*telem.SecondTS),
						data,
					)).Error().To(
						MatchError(ContainSubstring("not continuous in the index")),
					)
				},
			)

			It(
				"Should open a channel cut in memory when it fails to persist the cut",
				func(ctx SpecContext) {
					faulty := WrapFaultyFS(openFS())
					data := createCrashedFiles(ctx, faulty, telem.NewSeriesV[int64])
					faulty.SetOptions(WithFailWriteAt())
					crashed := mustOpenDBOnFS(ctx, faulty)
					faulty.SetOptions()
					f := MustSucceed(crashed.Read(
						ctx,
						(10 * telem.SecondTS).Range(16*telem.SecondTS),
						data,
					))
					Expect(f.Count()).To(Equal(1))
					Expect(SeriesAt(f, 0)).To(
						MatchSeriesData(telem.NewSeriesV[int64](10, 11, 12)),
					)
				},
			)
		})
	}
})

var _ = Describe("Open with channels that a restore set aside", func() {
	It("Should leave them in place and log nothing", func(ctx SpecContext) {
		fsys := fs.NewMem()
		key := GenerateChannelKey()
		aside := []string{cesium.OrphansDir, cesium.OrphansDir + "-1797223944"}
		for _, dir := range aside {
			MustSucceed(fsys.Sub(path.Join(dir, channelKeyToPath(key))))
		}
		ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
		db := MustOpenContext(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fsys), heldIdentity(fsys),
			cesium.WithInstrumentation(ins),
		))
		Expect(db.RetrieveChannel(ctx, key)).Error().
			To(MatchError(cesium.ErrChannelNotFound))
		Expect(logs.All()).To(BeEmpty())
		for _, dir := range aside {
			Expect(fsys.Exists(path.Join(dir, channelKeyToPath(key)))).To(BeTrue())
		}
	})
})

var _ = Describe("Open after a bad read", func() {
	It("Should read the metadata of a channel again when one read of it is damaged",
		func(ctx SpecContext) {
			disk := fs.NewMem()
			idx, data := createIndexed(ctx, disk)
			bad := &badMetaRead{dir: strconv.Itoa(int(idx)), bytes: []byte("{")}
			db, errs := openReporting(ctx, bad.wrap(disk))
			Expect(bad.done.Load()).To(BeTrue())
			Expect(db.RetrieveChannel(ctx, idx)).To(HaveField("IsIndex", BeTrue()))
			MustSucceed(db.RetrieveChannel(ctx, data))
			Expect(errs).ToNot(Receive())
			Expect(db.Close(ctx)).To(Succeed())
		})

	It("Should read the metadata of a channel again when one read of it gets the "+
		"metadata of another channel", func(ctx SpecContext) {
		disk := fs.NewMem()
		idx, data := createIndexed(ctx, disk)
		other := MustSucceed(fs.ReadFile(disk, strconv.Itoa(int(data))+"/meta.json"))
		bad := &badMetaRead{dir: strconv.Itoa(int(idx)), bytes: other}
		db, errs := openReporting(ctx, bad.wrap(disk))
		Expect(bad.done.Load()).To(BeTrue())
		Expect(db.RetrieveChannel(ctx, idx)).To(SatisfyAll(
			HaveField("Key", idx),
			HaveField("IsIndex", BeTrue()),
		))
		Expect(db.RetrieveChannel(ctx, data)).To(HaveField("Index", idx))
		Expect(errs).ToNot(Receive())
		Expect(db.Close(ctx)).To(Succeed())
	})
})

var _ = Describe("Open with a skipped channel that names a deleted index", func() {
	// createDeletedIndex writes data to an index channel and a data channel on disk,
	// deletes the index while the data channel keeps it, and makes the metadata of the
	// data channel fail its check while it still decodes, so the next Open skips it.
	createDeletedIndex := func(ctx SpecContext, disk fs.FS) (idx, data cesium.ChannelKey) {
		GinkgoHelper()
		idx, data = createIndexed(ctx, disk)
		db := openDBOnFS(ctx, disk)
		Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(10, 11),
				telem.NewSeriesV[int64](1, 2),
			},
		))).To(Succeed())
		Expect(db.Delete([]cesium.ChannelKey{idx})).To(Succeed())
		Expect(db.Close(ctx)).To(Succeed())
		setMeta(disk, data, map[string]any{"data_type": ""})
		return idx, data
	}

	It(
		"Should keep the index while the skipped channel names it",
		func(ctx SpecContext) {
			disk := fs.NewMem()
			idx, data := createDeletedIndex(ctx, disk)
			db, errs := openReporting(ctx, disk)
			Expect(errs).To(Receive(beMarked(cesium.ErrMetaInvalid)))
			// Close waits for the removals that Open started.
			Expect(db.Close(ctx)).To(Succeed())
			Expect(disk.Exists(channelKeyToPath(idx))).To(BeTrue())
			setMeta(disk, data, map[string]any{"data_type": "int64"})
			db = openDBOnFS(ctx, disk)
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			Expect(SeriesAt(fr, 0)).To(MatchSeriesData(telem.NewSeriesV[int64](1, 2)))
			Expect(db.Close(ctx)).To(Succeed())
		},
	)

	It("Should remove the index once a delete removes the skipped channel", func(
		ctx SpecContext,
	) {
		disk := fs.NewMem()
		idx, data := createDeletedIndex(ctx, disk)
		db, errs := openReporting(ctx, disk)
		Expect(errs).To(Receive(beMarked(cesium.ErrMetaInvalid)))
		Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
		Expect(db.Close(ctx)).To(Succeed())
		Expect(disk.Exists(channelKeyToPath(data))).To(BeFalse())
		Expect(disk.Exists(channelKeyToPath(idx))).To(BeFalse())
	})
})

var _ = Describe("Open after a torn index", func() {
	It("Should report the domain pointers that it drops, with the key of the channel",
		func(ctx SpecContext) {
			disk := fs.NewMem()
			idx, data := createIndexed(ctx, disk)
			db := openDBOnFS(ctx, disk)
			Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
				[]cesium.ChannelKey{idx, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](1, 2),
				},
			))).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			dir := MustSucceed(disk.Sub(channelKeyToPath(data)))
			f := MustSucceed(dir.Open("index.domain", os.O_WRONLY))
			// The zero pointer that a torn truncate leaves after the written one.
			MustSucceed(f.WriteAt(make([]byte, 26), 26))
			Expect(f.Close()).To(Succeed())
			db, errs := openReporting(ctx, disk)
			Expect(errs).To(Receive(SatisfyAll(
				HaveField("Key", data),
				beMarked(cesium.ErrTornDomains),
				MatchError(ContainSubstring("dropped 1 of 2 domain pointers")),
			)))
			Expect(errs).ToNot(Receive())
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			Expect(SeriesAt(fr, 0)).To(MatchSeriesData(telem.NewSeriesV[int64](1, 2)))
			Expect(db.Close(ctx)).To(Succeed())
		})
})

// badMetaRead serves bytes in place of the first read of the metadata file in the
// directory dir, as a damaged or misdirected read does, and sets done. The files on the
// wrapped FS do not change.
type badMetaRead struct {
	dir   string
	bytes []byte
	done  atomic.Bool
}

func (b *badMetaRead) wrap(f fs.FS) fs.FS { return badMetaFS{FS: f, read: b} }

type badMetaFS struct {
	fs.FS
	read *badMetaRead
	// in is true when the FS is the directory of read.
	in bool
}

func (f badMetaFS) Sub(name string) (fs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return badMetaFS{FS: sub, read: f.read, in: name == f.read.dir}, nil
}

func (f badMetaFS) Open(name string, flag int) (fs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !f.in || name != "meta.json" || f.read.done.Swap(true) {
		return file, err
	}
	return badFile{File: file, r: bytes.NewReader(f.read.bytes)}, nil
}

type badFile struct {
	fs.File
	r *bytes.Reader
}

func (f badFile) Read(p []byte) (int, error) { return f.r.Read(p) }

func (f badFile) ReadAt(p []byte, off int64) (int, error) { return f.r.ReadAt(p, off) }

// createIndexed creates an index channel and a data channel on it in a DB on s, then
// closes the DB.
func createIndexed(ctx SpecContext, s fs.FS) (idx, data cesium.ChannelKey) {
	GinkgoHelper()
	db := openDBOnFS(ctx, s)
	idx, data = GenerateChannelKey(), GenerateChannelKey()
	createWithIndex(ctx, db, idx, data, telem.Int64T)
	Expect(db.Close(ctx)).To(Succeed())
	return idx, data
}

// setMeta rewrites fields of the metadata of the channel key in s.
func setMeta(s fs.FS, key cesium.ChannelKey, fields map[string]any) {
	GinkgoHelper()
	dir := MustSucceed(s.Sub(strconv.Itoa(int(key))))
	r := MustSucceed(dir.Open("meta.json", os.O_RDONLY))
	var meta map[string]any
	Expect(json.Unmarshal(MustSucceed(io.ReadAll(r)), &meta)).To(Succeed())
	Expect(r.Close()).To(Succeed())
	maps.Copy(meta, fields)
	Expect(dir.Remove("meta.json")).To(Succeed())
	w := MustSucceed(dir.Open("meta.json", os.O_CREATE|os.O_RDWR))
	MustSucceed(w.Write(MustSucceed(json.Marshal(meta))))
	Expect(w.Close()).To(Succeed())
}

// damageChannelFile makes the channel file of key in s, on the pointer log layout, fail
// its check, and returns the name of the file.
func damageChannelFile(s fs.FS, key cesium.ChannelKey) string {
	GinkgoHelper()
	name := channelKeyToPath(key) + "/channel"
	f := MustSucceed(s.Open(name, os.O_RDWR))
	MustSucceed(f.WriteAt([]byte{0xFF}, 8))
	Expect(f.Close()).To(Succeed())
	return name
}

// openReporting opens a DB on s with opts and an error handler that sends each error to
// the returned channel.
func openReporting(
	ctx SpecContext,
	s fs.FS,
	opts ...cesium.Option,
) (*cesium.DB, <-chan error) {
	GinkgoHelper()
	errs := make(chan error, 4)
	opts = append(opts, cesium.WithErrorHandler(func(err error) { errs <- err }))
	return openDBOnFS(ctx, s, opts...), errs
}

// beSkipped matches the error of a call that names a key whose directory Open skipped.
func beSkipped() types.GomegaMatcher {
	return SatisfyAll(
		MatchError(cesium.ErrMetaInvalid),
		Not(MatchError(cesium.ErrChannelNotFound)),
	)
}

// expectSkipped expects each call that names key, whose directory Open skipped, to fail
// with ErrMetaInvalid. The writes name key as the clock, and as a channel of clock,
// which is an index of db.
func expectSkipped(ctx SpecContext, db *cesium.DB, key, clock cesium.ChannelKey) {
	GinkgoHelper()
	keys := []cesium.ChannelKey{key}
	Expect(db.RetrieveChannel(ctx, key)).Error().To(beSkipped())
	Expect(db.Read(ctx, telem.TimeRangeMax, key)).Error().To(beSkipped())
	Expect(db.OpenIterator(cesium.IteratorConfig{
		Bounds:   telem.TimeRangeMax,
		Channels: keys,
	})).Error().To(beSkipped())
	for _, c := range []cesium.ChannelKey{key, clock} {
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
			Start:    10 * telem.SecondTS,
			Clock:    c,
			Channels: keys,
		})).Error().To(beSkipped())
	}
	Expect(db.DeleteTimeRange(ctx, keys, nil, telem.TimeRangeMax)).To(beSkipped())
	Expect(db.CreateChannel(ctx, cesium.Channel{
		Key:      GenerateChannelKey(),
		Index:    key,
		DataType: telem.Float64T,
	})).To(beSkipped())
}

// failExists is an FS whose Exists fails on one path.
type failExists struct {
	fs.FS
	name string
}

func (f failExists) Exists(name string) (bool, error) {
	if name == f.name {
		return false, ErrFault
	}
	return f.FS.Exists(name)
}

func (f failExists) Sub(name string) (fs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil || name != "" {
		return sub, err
	}
	return failExists{FS: sub, name: f.name}, nil
}

var _ = Describe("Open that fails after a channel opens", func() {
	It("Should close the files of the channels that it opened", func(ctx SpecContext) {
		faulty := WrapFaultyFS(fs.NewMem())
		db := openDBOnFS(ctx, faulty)
		var (
			first  cesium.ChannelKey = 1001
			second cesium.ChannelKey = 1002
		)
		for _, key := range []cesium.ChannelKey{first, second} {
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key:      key,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Start:    10 * telem.SecondTS,
				Channels: []cesium.ChannelKey{key},
				Clock:    key,
			}))
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{key},
				[]telem.Series{telem.NewSeriesSecondsTSV(10, 11)},
			))
			mustCommit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
		}
		Expect(db.Close(ctx)).To(Succeed())
		Expect(faulty.OpenFiles()).To(BeZero())
		broken := failExists{FS: faulty, name: channelKeyToPath(second) + "/meta.json"}
		Expect(
			cesium.Open(ctx, "", cesium.WithFS(broken), heldIdentity(faulty)),
		).Error().
			To(MatchError(ErrFault))
		Expect(faulty.OpenFiles()).To(BeZero())
	})
})
