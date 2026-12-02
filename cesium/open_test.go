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
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Close", func() {
	It("Should fail while Run runs", func(ctx SpecContext) {
		// The cleanup closes db after Run returns, and asserts that it succeeds.
		db := DeferClose(MustSucceed(cesium.Open(ctx, "", cesium.WithFS(fs.NewMem()))))
		StartRun(db.Run)
		Expect(db.Close()).To(MatchError(cesium.ErrOpen))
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
			}))
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{idx, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](1, 2),
				},
			))
			mustCommit(ctx, w)
			Expect(db.Close()).To(MatchError(cesium.ErrOpen))
			Expect(w.Close()).To(Succeed())
			Expect(db.Close()).To(Succeed())
			Expect(faulty.OpenFiles()).To(BeZero())
			Expect(db.Close()).To(Succeed())
			db = mustOpenDBOnFS(ctx, faulty)
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			Expect(fr.Get(data).Series[0]).To(MatchSeriesDataV[int64](1, 2))
		},
	)
})

var _ = Describe("Run", func() {
	var db *cesium.DB
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(MustSucceed(cesium.Open(ctx, "", cesium.WithFS(fs.NewMem()))))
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
		Expect(db.Close()).To(Succeed())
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
						Expect(db.Close()).To(Succeed())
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
						Expect(db.Close()).To(Succeed())
						bad := MustSucceed(s.Sub("999999"))
						if emptyMeta {
							f := MustSucceed(bad.Open("meta.json", os.O_CREATE))
							Expect(f.Close()).To(Succeed())
						}
						errs := make(chan error, 2)
						db = openDBOnFS(
							ctx,
							s,
							cesium.WithErrorHandler(func(err error) { errs <- err }),
						)
						MustSucceed(db.RetrieveChannel(ctx, key))
						Expect(db.RetrieveChannel(ctx, 999999)).Error().
							To(MatchError(cesium.ErrChannelNotFound))
						Expect(errs).To(Receive(SatisfyAll(
							beMarked(cesium.ErrMetaInvalid),
							MatchError(ContainSubstring("999999")),
						)))
						Expect(errs).ToNot(Receive())
						Expect(db.Close()).To(Succeed())
						Expect(s.Exists("999999")).To(BeTrue())
					},
					Entry("an empty folder", "sub-empty", false),
					Entry("an empty metadata file", "sub-empty-meta", true),
				)

				It(
					"Should fail to open a db whose channel metadata names a data "+
						"channel as its index",
					func(ctx SpecContext) {
						s := MustSucceed(fs.Sub("data_index"))
						db := openDBOnFS(ctx, s)
						var (
							idx  = GenerateChannelKey()
							data = GenerateChannelKey()
							next = GenerateChannelKey()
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
							cesium.Channel{
								Key:      next,
								Index:    idx,
								DataType: telem.Int64T,
							},
						)).To(Succeed())
						Expect(db.Close()).To(Succeed())
						dir := MustSucceed(s.Sub(strconv.Itoa(int(next))))
						r := MustSucceed(dir.Open("meta.json", os.O_RDONLY))
						var meta map[string]any
						encoded := MustSucceed(io.ReadAll(r))
						Expect(json.Unmarshal(encoded, &meta)).To(Succeed())
						Expect(r.Close()).To(Succeed())
						meta["index"] = data
						Expect(dir.Remove("meta.json")).To(Succeed())
						w := MustSucceed(dir.Open("meta.json", os.O_CREATE|os.O_RDWR))
						MustSucceed(w.Write(MustSucceed(json.Marshal(meta))))
						Expect(w.Close()).To(Succeed())
						Expect(cesium.Open(
							ctx,
							"",
							cesium.WithFS(s),
							cesium.WithInstrumentation(PanicLogger()),
						)).Error().To(SatisfyAll(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring(
								fmt.Sprintf("channel <%d>: not an index", data),
							)),
						))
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
						Expect(db.Close()).To(Succeed())

						db = openDBOnFS(ctx, s)
						ch := MustSucceed(db.RetrieveChannel(ctx, key))

						Expect(ch.Key).To(Equal(key))
						Expect(ch.IsIndex).To(BeTrue())

						Expect(db.Write(ctx, 1*telem.SecondTS, telem.MultiFrame(
							[]cesium.ChannelKey{key},
							[]telem.Series{telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5)},
						))).To(Succeed())

						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
						Expect(
							f.SeriesAt(0),
						).To(MatchSeriesData(telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5)))
						Expect(db.Close()).To(Succeed())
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
						Expect(db.Write(ctx, 1*telem.SecondTS, telem.MultiFrame(
							[]cesium.ChannelKey{indexKey, key},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
								telem.NewSeriesV[int64](1, 2, 3, 4, 5),
							},
						))).To(Succeed())

						By("Closing the db")
						Expect(db.Close()).To(Succeed())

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
						Expect(db.Write(ctx, 11*telem.SecondTS, telem.MultiFrame(
							[]cesium.ChannelKey{key, indexKey},
							[]telem.Series{
								telem.NewSeriesV[int64](11, 12, 13, 14, 15),
								telem.NewSeriesSecondsTSV(11, 12, 13, 14, 15),
							},
						))).To(Succeed())

						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
						Expect(
							f.SeriesAt(0).TimeRange,
						).To(Equal((1 * telem.SecondTS).Range(5*telem.SecondTS + 1)))
						Expect(
							f.SeriesAt(0).Data,
						).To(Equal(telem.NewSeriesV[int64](1, 2, 3, 4, 5).Data))

						Expect(
							f.SeriesAt(1).TimeRange,
						).To(Equal((11 * telem.SecondTS).Range(15*telem.SecondTS + 1)))
						Expect(
							f.SeriesAt(1).Data,
						).To(Equal(telem.NewSeriesV[int64](11, 12, 13, 14, 15).Data))

						Expect(db.Close()).To(Succeed())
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
				Expect(db.Write(ctx, 1*telem.SecondTS, telem.MultiFrame(
					keys,
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1, 2),
						newSeries(1, 2),
					},
				))).To(Succeed())
				w := DeferClose(MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Start:    10 * telem.SecondTS,
					Mode:     cesium.WriterModePersistStream,
				})))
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
					Expect(f.SeriesAt(0).TimeRange).To(Equal(
						(10 * telem.SecondTS).Range(12*telem.SecondTS + 1),
					))
					Expect(f.SeriesAt(0)).To(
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
					Expect(f.SeriesAt(0)).To(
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
					Expect(f.SeriesAt(0)).To(
						MatchSeriesData(telem.NewSeriesV[int64](10, 11, 12)),
					)
				},
			)
		})
	}
})
