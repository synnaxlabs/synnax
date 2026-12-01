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
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer Behavior", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, Ordered, func() {
			var (
				db *cesium.DB
				fs fs.FS
			)
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				fs = openFS()
				db = mustOpenDBOnFS(ctx, fs)
			})

			Describe("Happy Path", func() {
				Context("Indexed", func() {
					Specify("Basic Write", func(ctx SpecContext) {
						var (
							basic1      = GenerateChannelKey()
							basic1Index = GenerateChannelKey()
						)
						By("Creating a channel")
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      basic1Index,
								Name:     "Shakespeare",
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Key:      basic1,
								Name:     "Marlowe",
								Index:    basic1Index,
								DataType: telem.Int64T,
							},
						)).To(Succeed())
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{basic1, basic1Index},
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						}))

						By("Writing data to the channel")
						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{basic1Index, basic1},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11, 12, 13),
								telem.NewSeriesV[int64](1, 2, 3, 4),
							},
						),
						))
						end := MustSucceed(w.Commit(ctx))
						Expect(end).To(Equal(13*telem.SecondTS + 1))
						Expect(w.Close()).To(Succeed())

						By("Reading the data back")
						frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, basic1))
						Expect(
							frame.SeriesAt(0).TimeRange,
						).To(Equal((10 * telem.SecondTS).Range(13*telem.SecondTS + 1)))
						tsFrame := MustSucceed(
							db.Read(ctx, telem.TimeRangeMax, basic1Index),
						)
						Expect(
							tsFrame.SeriesAt(0).TimeRange,
						).To(Equal((10 * telem.SecondTS).Range(13*telem.SecondTS + 1)))
					})

					It(
						"Should return the written series with its alignment and time range",
						func(ctx SpecContext) {
							key := GenerateChannelKey()
							By("Creating a channel")
							Expect(db.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      key,
									Name:     "Planck",
									DataType: telem.TimestampT,
									IsIndex:  true,
								},
							)).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{key},
								Start:          10 * telem.SecondTS,
								ControlSubject: testSubject,
							}))

							d := telem.NewSeriesSecondsTSV(10, 11, 12)
							f := MustSucceed(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{key},
								[]telem.Series{d},
							)))
							Expect(f.Count()).To(Equal(1))
							d.Alignment = telem.NewAlignment(telem.LeadingDomain+1, 0)
							d.TimeRange = (10 * telem.SecondTS).Range(
								12*telem.SecondTS + 1,
							)
							Expect(f.SeriesAt(0)).To(Equal(d))
							Expect(w.Close()).To(Succeed())
						},
					)

					Context("Time Range Stamping", func() {
						It(
							"Should stamp written series with the index series' time range",
							func(ctx SpecContext) {
								idx := GenerateChannelKey()
								data := GenerateChannelKey()
								Expect(db.CreateChannel(
									ctx,
									cesium.Channel{
										Key:      idx,
										Name:     "Noether",
										DataType: telem.TimestampT,
										IsIndex:  true,
									},
									cesium.Channel{
										Key:      data,
										Name:     "Germain",
										DataType: telem.Float32T,
										Index:    idx,
									},
								)).To(Succeed())
								w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Channels:       []cesium.ChannelKey{idx, data},
									Start:          10 * telem.SecondTS,
									ControlSubject: testSubject,
								}))
								res := MustSucceed(w.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11, 12),
										telem.NewSeriesV[float32](1, 2, 3),
									},
								)))
								expected := (10 * telem.SecondTS).Range(
									12*telem.SecondTS + 1,
								)
								Expect(
									res.Get(idx).Series[0].TimeRange,
								).To(Equal(expected))
								Expect(
									res.Get(data).Series[0].TimeRange,
								).To(Equal(expected))
								Expect(w.Close()).To(Succeed())
							},
						)

						It(
							"Should leave series unstamped when the frame does not carry the index",
							func(ctx SpecContext) {
								idx := GenerateChannelKey()
								data := GenerateChannelKey()
								Expect(db.CreateChannel(
									ctx,
									cesium.Channel{
										Key:      idx,
										Name:     "Franklin",
										DataType: telem.TimestampT,
										IsIndex:  true,
									},
									cesium.Channel{
										Key:      data,
										Name:     "Meitner",
										DataType: telem.Float32T,
										Index:    idx,
									},
								)).To(Succeed())
								idxW := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels:       []cesium.ChannelKey{idx},
										Start:          10 * telem.SecondTS,
										ControlSubject: testSubject,
									}),
								)
								MustSucceed(idxW.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11, 12),
									},
								)))
								MustSucceed(idxW.Commit(ctx))
								Expect(idxW.Close()).To(Succeed())
								w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Channels:       []cesium.ChannelKey{data},
									Start:          10 * telem.SecondTS,
									ControlSubject: testSubject,
								}))
								res := MustSucceed(w.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{data},
									[]telem.Series{telem.NewSeriesV[float32](1, 2, 3)},
								)))
								Expect(res.Get(data).Series[0].TimeRange).To(
									Equal(telem.TimeRangeZero),
								)
								Expect(w.Close()).To(Succeed())
							},
						)
					})

					Context("Disjoint Domain Alignment", func() {
						It(
							"Should keep streaming alignment values consistent even when the index has more domains than the data channel",
							func(ctx SpecContext) {
								var (
									basic1      = GenerateChannelKey()
									basic1Index = GenerateChannelKey()
								)

								By("Creating an index and a data channel")
								Expect(db.CreateChannel(
									ctx,
									cesium.Channel{
										Key:      basic1Index,
										Name:     "Orwell",
										IsIndex:  true,
										DataType: telem.TimestampT,
									},
									cesium.Channel{
										Key:      basic1,
										Name:     "Huxley",
										Index:    basic1Index,
										DataType: telem.Int64T,
									},
								)).To(Succeed())

								By("Writing to the Index Channel")
								w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Channels:       []cesium.ChannelKey{basic1Index},
									Start:          10 * telem.SecondTS,
									ControlSubject: testSubject,
								}))
								fIdx := MustSucceed(w.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{basic1Index},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11, 12, 13),
									},
								)))
								end := MustSucceed(w.Commit(ctx))
								Expect(w.Close()).To(Succeed())
								Expect(end).To(Equal(13*telem.SecondTS + 1))
								Expect(fIdx.Count()).To(Equal(1))

								By("Co-writing the index and data channels")
								w = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Channels: []cesium.ChannelKey{
										basic1,
										basic1Index,
									},
									Start:          14 * telem.SecondTS,
									ControlSubject: testSubject,
								}))
								f := MustSucceed(w.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{basic1, basic1Index},
									[]telem.Series{
										telem.NewSeriesV[int64](1, 2),
										telem.NewSeriesSecondsTSV(14, 15),
									},
								)))
								Expect(f.Count()).To(Equal(2))
								basic1Alignment := f.SeriesAt(0).Alignment
								basicIndex1Alignment := f.SeriesAt(1).Alignment
								Expect(basicIndex1Alignment).To(Equal(basic1Alignment))
								Expect(w.Close()).To(Succeed())
							},
						)
					})

					Context("Index-less Data Write Alignment", func() {
						It(
							"Should keep streamed alignment monotonic when a data channel is written without its index",
							func(ctx SpecContext) {
								var (
									idx  = GenerateChannelKey()
									data = GenerateChannelKey()
								)
								By("Creating an index and a data channel")
								Expect(db.CreateChannel(
									ctx,
									cesium.Channel{
										Key:      idx,
										Name:     "Vonnegut",
										IsIndex:  true,
										DataType: telem.TimestampT,
									},
									cesium.Channel{
										Key:      data,
										Name:     "Heller",
										Index:    idx,
										DataType: telem.Int64T,
									},
								)).To(Succeed())

								By(
									"Writing the index and data together to seed the index's alignment authority",
								)
								wA := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels:       []cesium.ChannelKey{idx, data},
										Start:          10 * telem.SecondTS,
										ControlSubject: testSubject,
									}),
								)
								fA := MustSucceed(wA.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11),
										telem.NewSeriesV[int64](1, 2),
									},
								)))
								MustSucceed(wA.Commit(ctx))
								Expect(wA.Close()).To(Succeed())
								Expect(fA.Count()).To(Equal(2))

								By(
									"Writing index-only samples to push the index domain further ahead",
								)
								wB := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels:       []cesium.ChannelKey{idx},
										Start:          20 * telem.SecondTS,
										ControlSubject: testSubject,
									}),
								)
								fB := MustSucceed(wB.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(20, 21, 22, 23),
									},
								)))
								MustSucceed(wB.Commit(ctx))
								Expect(wB.Close()).To(Succeed())
								idxDomain := fB.Get(idx).Series[0].Alignment

								By("Writing the data channel alone, without its index")
								wC := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels:       []cesium.ChannelKey{data},
										Start:          20 * telem.SecondTS,
										ControlSubject: testSubject,
									}),
								)
								fC := MustSucceed(wC.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{data},
									[]telem.Series{telem.NewSeriesV[int64](5, 6)},
								)))
								dataDomain := fC.Get(data).Series[0].Alignment

								Expect(
									dataDomain.DomainIndex(),
								).To(BeNumerically(">", idxDomain.DomainIndex()),
									"a data channel written without its index must draw a domain from the "+
										"index's authority, not regress onto its own counter")
								Expect(wC.Close()).To(Succeed())
							},
						)

						It(
							"Should keep a resumed co-write above alignments from prior index-less sessions",
							func(ctx SpecContext) {
								var (
									idx  = GenerateChannelKey()
									data = GenerateChannelKey()
								)
								By("Creating an index and a data channel")
								Expect(db.CreateChannel(
									ctx,
									cesium.Channel{
										Key:      idx,
										Name:     "Bradbury",
										IsIndex:  true,
										DataType: telem.TimestampT,
									},
									cesium.Channel{
										Key:      data,
										Name:     "Orwell",
										Index:    idx,
										DataType: telem.Int64T,
									},
								)).To(Succeed())

								By("Seeding the index and data channels together")
								wSeed := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels:       []cesium.ChannelKey{idx, data},
										Start:          10 * telem.SecondTS,
										ControlSubject: testSubject,
									}),
								)
								fSeed := MustSucceed(wSeed.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11),
										telem.NewSeriesV[int64](1, 2),
									},
								)))
								MustSucceed(wSeed.Commit(ctx))
								Expect(wSeed.Close()).To(Succeed())
								Expect(
									fSeed.Get(data).Series[0],
								).To(MatchSeriesDataV[int64](1, 2))

								By("Extending the index to cover the index-less writes")
								wIdx := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels:       []cesium.ChannelKey{idx},
										Start:          12 * telem.SecondTS,
										ControlSubject: testSubject,
									}),
								)
								MustSucceed(wIdx.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(
											12,
											13,
											14,
											15,
											16,
											17,
											18,
											19,
										),
									},
								)))
								MustSucceed(wIdx.Commit(ctx))
								Expect(wIdx.Close()).To(Succeed())

								By(
									"Running repeated index-less sessions on the data channel",
								)
								var lastRogue telem.Alignment
								for i := range 4 {
									wR := MustSucceed(
										db.OpenWriter(ctx, cesium.WriterConfig{
											Channels: []cesium.ChannelKey{data},
											Start: telem.TimeStamp(
												13+i,
											) * telem.SecondTS,
											ControlSubject: testSubject,
										}),
									)
									f := MustSucceed(wR.Write(ctx, telem.MultiFrame(
										[]cesium.ChannelKey{data},
										[]telem.Series{telem.NewSeriesV(int64(i))},
									)))
									a := f.Get(data).Series[0].Alignment
									Expect(a).To(BeNumerically(">", lastRogue),
										"each index-less session must stream above the previous one")
									lastRogue = a
									Expect(wR.Close()).To(Succeed())
								}

								By("Resuming index and data co-writes")
								wF := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels:       []cesium.ChannelKey{idx, data},
										Start:          30 * telem.SecondTS,
										ControlSubject: testSubject,
									}),
								)
								fF := MustSucceed(wF.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(30, 31),
										telem.NewSeriesV[int64](9, 10),
									},
								)))
								Expect(
									fF.Get(data).Series[0].Alignment,
								).To(BeNumerically(">", lastRogue),
									"a co-write resumed after index-less sessions must stay above their alignments")
								Expect(wF.Close()).To(Succeed())
							},
						)

						It(
							"Should keep the data channel's own streamed alignment monotonic across an index-less session",
							func(ctx SpecContext) {
								var (
									idx  = GenerateChannelKey()
									data = GenerateChannelKey()
								)
								By("Creating an index and a data channel")
								Expect(db.CreateChannel(
									ctx,
									cesium.Channel{
										Key:      idx,
										Name:     "Atwood",
										IsIndex:  true,
										DataType: telem.TimestampT,
									},
									cesium.Channel{
										Key:      data,
										Name:     "Ishiguro",
										Index:    idx,
										DataType: telem.Int64T,
									},
								)).To(Succeed())

								By("Co-writing the index and data channels")
								wA := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels:       []cesium.ChannelKey{idx, data},
										Start:          10 * telem.SecondTS,
										ControlSubject: testSubject,
									}),
								)
								fA := MustSucceed(wA.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11, 12),
										telem.NewSeriesV[int64](1, 2, 3),
									},
								)))
								seed := fA.Get(data).Series[0].Alignment
								MustSucceed(wA.Commit(ctx))
								Expect(wA.Close()).To(Succeed())

								By("Extending the index")
								wIdx := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels:       []cesium.ChannelKey{idx},
										Start:          13 * telem.SecondTS,
										ControlSubject: testSubject,
									}),
								)
								MustSucceed(wIdx.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(13, 14, 15),
									},
								)))
								MustSucceed(wIdx.Commit(ctx))
								Expect(wIdx.Close()).To(Succeed())

								By("Writing the data channel without its index")
								wR := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels:       []cesium.ChannelKey{data},
										Start:          13 * telem.SecondTS,
										ControlSubject: testSubject,
									}),
								)
								fR := MustSucceed(wR.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{data},
									[]telem.Series{telem.NewSeriesV[int64](4)},
								)))
								Expect(
									fR.Get(data).Series[0].Alignment,
								).To(BeNumerically(">", seed),
									"an index-less session must stream above the channel's previous alignment")
								Expect(wR.Close()).To(Succeed())
							},
						)

						It(
							"Should keep a virgin data channel monotonic when its first write is index-less",
							func(ctx SpecContext) {
								var (
									idx  = GenerateChannelKey()
									data = GenerateChannelKey()
								)
								By("Creating an index and a data channel")
								Expect(db.CreateChannel(
									ctx,
									cesium.Channel{
										Key:      idx,
										Name:     "Camus",
										IsIndex:  true,
										DataType: telem.TimestampT,
									},
									cesium.Channel{
										Key:      data,
										Name:     "Kafka",
										Index:    idx,
										DataType: telem.Int64T,
									},
								)).To(Succeed())

								By(
									"Writing the data channel first, before any index data exists",
								)
								wR := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels:       []cesium.ChannelKey{data},
										Start:          10 * telem.SecondTS,
										ControlSubject: testSubject,
									}),
								)
								fR := MustSucceed(wR.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{data},
									[]telem.Series{telem.NewSeriesV[int64](1)},
								)))
								first := fR.Get(data).Series[0].Alignment
								Expect(wR.Close()).To(Succeed())

								By("Co-writing the index and data channels afterward")
								wF := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels:       []cesium.ChannelKey{idx, data},
										Start:          20 * telem.SecondTS,
										ControlSubject: testSubject,
									}),
								)
								fF := MustSucceed(wF.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(20, 21),
										telem.NewSeriesV[int64](2, 3),
									},
								)))
								Expect(
									fF.Get(data).Series[0].Alignment,
								).To(BeNumerically(">", first),
									"a co-write after a virgin index-less session must stream above it")
								Expect(wF.Close()).To(Succeed())
							},
						)

						It(
							"Should share one alignment authority across sibling data channels written without their index",
							func(ctx SpecContext) {
								var (
									idx = GenerateChannelKey()
									d1  = GenerateChannelKey()
									d2  = GenerateChannelKey()
								)
								By("Creating an index and two data channels")
								Expect(db.CreateChannel(
									ctx,
									cesium.Channel{
										Key:      idx,
										Name:     "Tolstoy",
										IsIndex:  true,
										DataType: telem.TimestampT,
									},
									cesium.Channel{
										Key:      d1,
										Name:     "Chekhov",
										Index:    idx,
										DataType: telem.Int64T,
									},
									cesium.Channel{
										Key:      d2,
										Name:     "Gogol",
										Index:    idx,
										DataType: telem.Int64T,
									},
								)).To(Succeed())

								By("Co-writing the index and both data channels")
								wSeed := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{
											idx,
											d1,
											d2,
										},
										Start:          10 * telem.SecondTS,
										ControlSubject: testSubject,
									}),
								)
								fS := MustSucceed(wSeed.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx, d1, d2},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11),
										telem.NewSeriesV[int64](1, 2),
										telem.NewSeriesV[int64](1, 2),
									},
								)))
								seed1 := fS.Get(d1).Series[0].Alignment
								seed2 := fS.Get(d2).Series[0].Alignment
								MustSucceed(wSeed.Commit(ctx))
								Expect(wSeed.Close()).To(Succeed())

								By("Extending the index")
								wIdx := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels:       []cesium.ChannelKey{idx},
										Start:          12 * telem.SecondTS,
										ControlSubject: testSubject,
									}),
								)
								MustSucceed(wIdx.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(
											12,
											13,
											14,
											15,
											16,
											17,
											18,
											19,
										),
									},
								)))
								MustSucceed(wIdx.Commit(ctx))
								Expect(wIdx.Close()).To(Succeed())

								By("Writing both data channels without the index")
								w1 := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels:       []cesium.ChannelKey{d1, d2},
										Start:          13 * telem.SecondTS,
										ControlSubject: testSubject,
									}),
								)
								f1 := MustSucceed(w1.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{d1, d2},
									[]telem.Series{
										telem.NewSeriesV[int64](3),
										telem.NewSeriesV[int64](3),
									},
								)))
								a1 := f1.Get(d1).Series[0].Alignment
								b1 := f1.Get(d2).Series[0].Alignment
								Expect(a1).To(Equal(b1),
									"sibling data channels in one index-less writer must share a domain")
								Expect(a1).To(BeNumerically(">", seed1))
								Expect(b1).To(BeNumerically(">", seed2))
								Expect(w1.Close()).To(Succeed())

								By("Writing them again in a second index-less session")
								w2 := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels:       []cesium.ChannelKey{d1, d2},
										Start:          15 * telem.SecondTS,
										ControlSubject: testSubject,
									}),
								)
								f2 := MustSucceed(w2.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{d1, d2},
									[]telem.Series{
										telem.NewSeriesV[int64](4),
										telem.NewSeriesV[int64](4),
									},
								)))
								a2 := f2.Get(d1).Series[0].Alignment
								b2 := f2.Get(d2).Series[0].Alignment
								Expect(a2).To(Equal(b2))
								Expect(a2).To(BeNumerically(">", a1),
									"a later index-less session must stream above the previous one")
								Expect(w2.Close()).To(Succeed())
							},
						)

						It(
							"Should align a co-written index and data channel while an index-less writer holds the data channel open",
							func(ctx SpecContext) {
								var (
									idx  = GenerateChannelKey()
									data = GenerateChannelKey()
								)
								Expect(db.CreateChannel(
									ctx,
									cesium.Channel{
										Key:      idx,
										Name:     "Borges",
										IsIndex:  true,
										DataType: telem.TimestampT,
									},
									cesium.Channel{
										Key:      data,
										Name:     "Cortazar",
										Index:    idx,
										DataType: telem.Int64T,
									},
								)).To(Succeed())

								By(
									"Opening an index-less writer on the data channel and leaving it open",
								)
								wData := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{data},
										Start:    10 * telem.SecondTS,
										ControlSubject: control.Subject{
											Key:  "index-less",
											Name: "index-less",
										},
										Authorities: []control.Authority{
											control.Authority(100),
										},
									}),
								)
								defer func() { Expect(wData.Close()).To(Succeed()) }()

								By(
									"Opening a co-writer over both channels, which joins the data channel's region",
								)
								wBoth := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{idx, data},
										Start:    10 * telem.SecondTS,
										ControlSubject: control.Subject{
											Key:  "co-writer",
											Name: "co-writer",
										},
										Authorities: []control.Authority{
											control.AuthorityAbsolute,
											control.AuthorityAbsolute,
										},
									}),
								)
								fr := MustSucceed(wBoth.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11, 12),
										telem.NewSeriesV[int64](1, 2, 3),
									},
								)))
								MustSucceed(wBoth.Commit(ctx))

								Expect(fr.Get(idx).Series[0].Alignment).
									To(Equal(fr.Get(data).Series[0].Alignment),
										"an index and the data written alongside it must share an alignment "+
											"even when the data channel's control region was opened by someone else")
								Expect(wBoth.Close()).To(Succeed())
							},
						)

						It(
							"Should hold alignment across randomized co-written sessions",
							func(ctx SpecContext) {
								var (
									idx = GenerateChannelKey()
									d0  = GenerateChannelKey()
									d1  = GenerateChannelKey()
								)
								Expect(db.CreateChannel(
									ctx,
									cesium.Channel{
										Key:      idx,
										Name:     "Le Guin",
										IsIndex:  true,
										DataType: telem.TimestampT,
									},
									cesium.Channel{
										Key:      d0,
										Name:     "Delany",
										Index:    idx,
										DataType: telem.Int64T,
									},
									cesium.Channel{
										Key:      d1,
										Name:     "Butler",
										Index:    idx,
										DataType: telem.Float32T,
									},
								)).To(Succeed())

								o := newAlignmentObserver()
								rng := rand.New(rand.NewPCG(alignmentSeed, 0))
								ts := 10 * telem.SecondTS
								for range 8 {
									w := MustSucceed(
										db.OpenWriter(ctx, cesium.WriterConfig{
											Channels: []cesium.ChannelKey{
												idx,
												d0,
												d1,
											},
											Start: ts,
											ControlSubject: control.Subject{
												Key:  "session",
												Name: "session",
											},
										}),
									)
									for range rng.IntN(4) + 1 {
										n := rng.IntN(5) + 1
										stamps := make([]telem.TimeStamp, n)
										ints := make([]int64, n)
										floats := make([]float32, n)
										for j := range n {
											stamps[j] = ts
											ints[j] = int64(j)
											floats[j] = float32(j)
											ts += telem.SecondTS
										}
										o.observe(
											MustSucceed(w.Write(ctx, telem.MultiFrame(
												[]cesium.ChannelKey{idx, d0, d1},
												[]telem.Series{
													telem.NewSeriesV(stamps...),
													telem.NewSeriesV(ints...),
													telem.NewSeriesV(floats...),
												},
											))),
										)
									}
									MustSucceed(w.Commit(ctx))
									Expect(w.Close()).To(Succeed())
									// Leave a gap so the next session opens a fresh
									// region.
									ts += telem.SecondTS
								}
								Expect(o.paired).To(BeNumerically(">", 0),
									"the observer never saw a multi-channel frame, so it asserted nothing")
							},
						)

						It(
							"Should pair each group's data with the timestamps written beside it on a shared index",
							func(ctx SpecContext) {
								var (
									idx = GenerateChannelKey()
									d0  = GenerateChannelKey()
									d1  = GenerateChannelKey()
								)
								Expect(db.CreateChannel(
									ctx,
									cesium.Channel{
										Key:      idx,
										Name:     "Lem",
										IsIndex:  true,
										DataType: telem.TimestampT,
									},
									cesium.Channel{
										Key:      d0,
										Name:     "Strugatsky",
										Index:    idx,
										DataType: telem.Int64T,
									},
									cesium.Channel{
										Key:      d1,
										Name:     "Zamyatin",
										Index:    idx,
										DataType: telem.Int64T,
									},
								)).To(Succeed())

								o := newAlignmentObserver()

								By(
									"Opening two groups that share one index and contend for its region",
								)
								wA := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{idx, d0},
										Start:    10 * telem.SecondTS,
										ControlSubject: control.Subject{
											Key:  "group-a",
											Name: "group-a",
										},
										Authorities: []control.Authority{
											control.Authority(100),
											control.Authority(100),
										},
									}),
								)
								wB := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{idx, d1},
										Start:    10 * telem.SecondTS,
										ControlSubject: control.Subject{
											Key:  "group-b",
											Name: "group-b",
										},
										Authorities: []control.Authority{
											control.Authority(200),
											control.Authority(200),
										},
									}),
								)

								ts := 10 * telem.SecondTS
								write := func(
									w *cesium.Writer,
									data cesium.ChannelKey,
									n int,
								) cesium.Frame {
									GinkgoHelper()
									stamps := make([]telem.TimeStamp, n)
									ints := make([]int64, n)
									for j := range n {
										stamps[j] = ts
										ints[j] = int64(j)
										ts += telem.SecondTS
									}
									return MustSucceed(w.Write(ctx, telem.MultiFrame(
										[]cesium.ChannelKey{idx, data},
										[]telem.Series{
											telem.NewSeriesV(stamps...),
											telem.NewSeriesV(ints...),
										},
									)))
								}

								By(
									"Advancing the index under the higher-authority group",
								)
								o.observe(write(wB, d1, 3))
								o.observe(write(wB, d1, 4))
								MustSucceed(wB.Commit(ctx))
								Expect(wB.Close()).To(Succeed())

								By(
									"Letting the other group take over the same index region",
								)
								o.observe(write(wA, d0, 2))
								MustSucceed(wA.Commit(ctx))
								Expect(wA.Close()).To(Succeed())
								Expect(o.paired).To(BeNumerically(">", 0),
									"the observer never saw a multi-channel frame, so it asserted nothing")
							},
						)

						It(
							"Should hold alignment while an index-less writer runs concurrently with the index",
							func(ctx SpecContext) {
								var (
									idx = GenerateChannelKey()
									d0  = GenerateChannelKey()
									d1  = GenerateChannelKey()
								)
								Expect(db.CreateChannel(
									ctx,
									cesium.Channel{
										Key:      idx,
										Name:     "Bulgakov",
										IsIndex:  true,
										DataType: telem.TimestampT,
									},
									cesium.Channel{
										Key:      d0,
										Name:     "Gogol",
										Index:    idx,
										DataType: telem.Int64T,
									},
									cesium.Channel{
										Key:      d1,
										Name:     "Chekhov",
										Index:    idx,
										DataType: telem.Int64T,
									},
								)).To(Succeed())

								const writes = 24
								var (
									o          = newAlignmentObserver()
									idxFrames  = make([]cesium.Frame, writes)
									dataFrames = make([]cesium.Frame, writes)
								)

								wIdx := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{idx, d0},
										Start:    10 * telem.SecondTS,
										ControlSubject: control.Subject{
											Key:  "co-writer",
											Name: "co-writer",
										},
									}),
								)
								wData := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{d1},
										Start:    10 * telem.SecondTS,
										ControlSubject: control.Subject{
											Key:  "index-less",
											Name: "index-less",
										},
									}),
								)

								By("Writing from both writers at the same time")
								var wg sync.WaitGroup
								wg.Add(2)
								go func() {
									defer GinkgoRecover()
									defer wg.Done()
									for i := range writes {
										ts := 10*telem.SecondTS + telem.TimeStamp(
											i,
										)*telem.SecondTS
										idxFrames[i] = MustSucceed(
											wIdx.Write(ctx, telem.MultiFrame(
												[]cesium.ChannelKey{idx, d0},
												[]telem.Series{
													telem.NewSeriesV(ts),
													telem.NewSeriesV(int64(i)),
												},
											)),
										)
										MustSucceed(wIdx.Commit(ctx))
									}
								}()
								go func() {
									defer GinkgoRecover()
									defer wg.Done()
									for i := range writes {
										dataFrames[i] = MustSucceed(
											wData.Write(ctx, telem.MultiFrame(
												[]cesium.ChannelKey{d1},
												[]telem.Series{
													telem.NewSeriesV(int64(i)),
												},
											)),
										)
									}
								}()
								wg.Wait()

								By("Checking every written frame held its alignment")
								for _, fr := range slices.Concat(idxFrames, dataFrames) {
									o.observe(fr)
								}
								Expect(o.paired).To(BeNumerically(">", 0),
									"the observer never saw a multi-channel frame, so it asserted nothing")
								Expect(wData.Close()).To(Succeed())
								MustSucceed(wIdx.Commit(ctx))
								Expect(wIdx.Close()).To(Succeed())
							},
						)

						It(
							"Should resolve a commit end from its own samples when joining an advanced region",
							func(ctx SpecContext) {
								var (
									idx  = GenerateChannelKey()
									data = GenerateChannelKey()
								)
								Expect(db.CreateChannel(
									ctx,
									cesium.Channel{
										Key:      idx,
										Name:     "Nabokov",
										IsIndex:  true,
										DataType: telem.TimestampT,
									},
									cesium.Channel{
										Key:      data,
										Name:     "Pushkin",
										Index:    idx,
										DataType: telem.Int64T,
									},
								)).To(Succeed())

								By(
									"Filling the index and the data channel from a co-writer",
								)
								wBoth := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{idx, data},
										Start:    10 * telem.SecondTS,
										ControlSubject: control.Subject{
											Key:  "co-writer",
											Name: "co-writer",
										},
										Authorities: []control.Authority{
											control.Authority(100),
											control.Authority(100),
										},
									}),
								)
								MustSucceed(wBoth.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14),
										telem.NewSeriesV[int64](1, 2, 3, 4, 5),
									},
								)))
								MustSucceed(wBoth.Commit(ctx))

								By(
									"Joining the data channel's advanced region from a later start",
								)
								wData := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{data},
										Start:    13 * telem.SecondTS,
										ControlSubject: control.Subject{
											Key:  "index-less",
											Name: "index-less",
										},
										Authorities: []control.Authority{
											control.Authority(200),
										},
									}),
								)
								MustSucceed(wData.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{data},
									[]telem.Series{telem.NewSeriesV[int64](6, 7)},
								)))

								By(
									"Measuring the commit end from this writer's start, not the region's",
								)
								Expect(
									MustSucceed(wData.Commit(ctx)),
								).To(Equal(14*telem.SecondTS+1),
									"two samples written from 13s must commit through 14s, regardless of "+
										"how far the region was already advanced by another writer")
								Expect(wData.Close()).To(Succeed())
								Expect(wBoth.Close()).To(Succeed())
							},
						)
					})
				})

				Context("Multiple Indexes", func() {
					Specify("Basic Writer", func(ctx SpecContext) {
						var (
							basic1    = GenerateChannelKey()
							basicIdx1 = GenerateChannelKey()
							basic2    = GenerateChannelKey()
							basicIdx2 = GenerateChannelKey()
						)
						By("Creating the channels")
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      basicIdx1,
								Name:     "Hemingway",
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Key:      basic1,
								Name:     "Fitzgerald",
								Index:    basicIdx1,
								DataType: telem.Int64T,
							},
							cesium.Channel{
								Key:      basicIdx2,
								Name:     "Steinbeck",
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Key:      basic2,
								Name:     "Faulkner",
								Index:    basicIdx2,
								DataType: telem.Int64T,
							},
						)).To(Succeed())

						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{
								basic1,
								basicIdx1,
								basic2,
								basicIdx2,
							},
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						}))

						By("Writing data to the first index")
						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{basicIdx1, basic1},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11, 12, 13),
								telem.NewSeriesV[int64](1, 2, 3, 4),
							},
						)))

						By("Writing more data to the second index")
						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{basicIdx2, basic2},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14),
								telem.NewSeriesV[int64](1, 2, 3, 4, 5),
							},
						)))
						end := MustSucceed(w.Commit(ctx))
						Expect(end).To(Equal(14*telem.SecondTS + 1))
						Expect(w.Close()).To(Succeed())
					})
				})

				Context("Index and Data", func() {
					It("Should write properly", func(ctx SpecContext) {
						var (
							index1 = GenerateChannelKey()
							data1  = GenerateChannelKey()
						)
						By("Creating a channel")
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Name:     "Bruce",
								Key:      index1,
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
							cesium.Channel{
								Name:     "Steen",
								Key:      data1,
								DataType: telem.Int64T,
								Index:    index1,
							},
						)).To(Succeed())
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{index1, data1},
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						}))

						By("Writing data")
						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{index1, data1},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11, 13),
								telem.NewSeriesV[int64](10, 11, 13),
							},
						)))
						end := MustSucceed(w.Commit(ctx))
						Expect(end).To(Equal(13*telem.SecondTS + +1*telem.NanosecondTS))

						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{index1, data1},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(17),
								telem.NewSeriesV[int64](17),
							},
						)))
						end = MustSucceed(w.Commit(ctx))
						Expect(end).To(Equal(17*telem.SecondTS + 1))
						Expect(w.Close()).To(Succeed())

						By("Checking that the data is correct")
						f := MustSucceed(
							db.Read(ctx, telem.TimeRangeMax, index1, data1),
						)
						Expect(
							f.SeriesAt(0).Data,
						).To(Equal(telem.NewSeriesSecondsTSV(10, 11, 13, 17).Data))
						Expect(
							f.SeriesAt(1).Data,
						).To(Equal(telem.NewSeriesV[int64](10, 11, 13, 17).Data))
					})
					It("Should not write an empty frame", func(ctx SpecContext) {
						var (
							idx  = GenerateChannelKey()
							data = GenerateChannelKey()
						)
						By("Creating a channel")
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Name:     "Bird",
								Key:      idx,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Name:     "Live Studio Session",
								Key:      data,
								Index:    idx,
								DataType: telem.Int64T,
							},
						)).To(Succeed())
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{idx, data},
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						}))

						By("Writing data")
						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{idx, data},
							[]telem.Series{
								{DataType: "int64"},
								{DataType: "int64"},
							},
						)))
						end := MustSucceed(w.Commit(ctx))
						Expect(end).To(Equal(10 * telem.SecondTS))

						Expect(w.Close()).To(Succeed())
					})
				})

				Context("Variable Channels", func() {
					Specify("Exclusively variable", func(ctx SpecContext) {
						var (
							idx     = GenerateChannelKey()
							strChan = GenerateChannelKey()
						)
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      idx,
								Name:     "var-idx",
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Key:      strChan,
								Name:     "var-str",
								Index:    idx,
								DataType: telem.StringT,
							},
						)).To(Succeed())
						Expect(db.Write(ctx, 10*telem.SecondTS, telem.MultiFrame(
							[]cesium.ChannelKey{idx, strChan},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11, 12),
								telem.NewSeriesV("hello", "world", "foo"),
							},
						))).To(Succeed())
						f := MustSucceed(
							db.Read(
								ctx,
								(10 * telem.SecondTS).Range(13*telem.SecondTS),
								strChan,
							),
						)
						Expect(
							f.Get(strChan).Series[0].Unmarshal[string](),
						).To(Equal([]string{"hello", "world", "foo"}))
					})
					Specify(
						"Mixed fixed and variable sharing an index",
						func(ctx SpecContext) {
							var (
								idx      = GenerateChannelKey()
								fixed    = GenerateChannelKey()
								variable = GenerateChannelKey()
							)
							Expect(db.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      idx,
									Name:     "mixed-idx",
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Key:      fixed,
									Name:     "mixed-fixed",
									Index:    idx,
									DataType: telem.Float64T,
								},
								cesium.Channel{
									Key:      variable,
									Name:     "mixed-var",
									Index:    idx,
									DataType: telem.StringT,
								},
							)).To(Succeed())
							Expect(db.Write(ctx, 20*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{idx, fixed, variable},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(20, 21, 22, 23),
									telem.NewSeriesV(1.1, 2.2, 3.3, 4.4),
									telem.NewSeriesV("a", "b", "c", "d"),
								},
							))).To(Succeed())
							f := MustSucceed(
								db.Read(
									ctx,
									(20 * telem.SecondTS).Range(24*telem.SecondTS),
									fixed,
									variable,
								),
							)
							Expect(
								f.Get(fixed).Series[0].Unmarshal[float64](),
							).To(Equal([]float64{1.1, 2.2, 3.3, 4.4}))
							Expect(
								f.Get(variable).Series[0].Unmarshal[string](),
							).To(Equal([]string{"a", "b", "c", "d"}))
						},
					)
					Specify(
						"Multiple variable channels sharing an index",
						func(ctx SpecContext) {
							var (
								idx    = GenerateChannelKey()
								strCh  = GenerateChannelKey()
								jsonCh = GenerateChannelKey()
							)
							Expect(db.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      idx,
									Name:     "multi-var-idx",
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Key:      strCh,
									Name:     "multi-str",
									Index:    idx,
									DataType: telem.StringT,
								},
								cesium.Channel{
									Key:      jsonCh,
									Name:     "multi-json",
									Index:    idx,
									DataType: telem.JSONT,
								},
							)).To(Succeed())
							jsonSeries := MustSucceed(telem.NewJSONSeriesV(
								map[string]any{"id": float64(1)},
								map[string]any{"id": float64(2)},
							))
							Expect(db.Write(ctx, 30*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{idx, strCh, jsonCh},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(30, 31),
									telem.NewSeriesV("alpha", "beta"),
									jsonSeries,
								},
							))).To(Succeed())
							f := MustSucceed(
								db.Read(
									ctx,
									(30 * telem.SecondTS).Range(32*telem.SecondTS),
									strCh,
									jsonCh,
								),
							)
							Expect(
								f.Get(strCh).Series[0].Unmarshal[string](),
							).To(Equal([]string{"alpha", "beta"}))
							Expect(f.Get(jsonCh).Series[0].Len()).To(Equal(int64(2)))
						},
					)
					Specify("Strings with embedded newlines", func(ctx SpecContext) {
						var (
							idx  = GenerateChannelKey()
							data = GenerateChannelKey()
						)
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      idx,
								Name:     "nl-idx",
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Key:      data,
								Name:     "nl-str",
								Index:    idx,
								DataType: telem.StringT,
							},
						)).To(Succeed())
						Expect(db.Write(ctx, 40*telem.SecondTS, telem.MultiFrame(
							[]cesium.ChannelKey{idx, data},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(40, 41),
								telem.NewSeriesV("line1\nline2\nline3", "no newline"),
							},
						))).To(Succeed())
						f := MustSucceed(
							db.Read(
								ctx,
								(40 * telem.SecondTS).Range(42*telem.SecondTS),
								data,
							),
						)
						Expect(
							f.Get(data).Series[0].Unmarshal[string](),
						).To(Equal(
							[]string{"line1\nline2\nline3", "no newline"},
						))
					})
					Specify(
						"Persistence across close and reopen",
						func(ctx SpecContext) {
							subFS := MustSucceed(fs.Sub("var-persist"))
							subDB := openDBOnFS(ctx, subFS)
							var (
								idx  = GenerateChannelKey()
								data = GenerateChannelKey()
							)
							Expect(subDB.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      idx,
									Name:     "persist-idx",
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Key:      data,
									Name:     "persist-str",
									Index:    idx,
									DataType: telem.StringT,
								},
							)).To(Succeed())
							Expect(subDB.Write(ctx, 50*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{idx, data},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(50, 51, 52),
									telem.NewSeriesV("p1", "p2", "p3"),
								},
							))).To(Succeed())
							Expect(subDB.Close()).To(Succeed())

							subDB = openDBOnFS(ctx, subFS)
							f := MustSucceed(
								subDB.Read(
									ctx,
									(50 * telem.SecondTS).Range(53*telem.SecondTS),
									data,
								),
							)
							Expect(
								f.Get(data).Series[0].Unmarshal[string](),
							).To(Equal([]string{"p1", "p2", "p3"}))
							Expect(subDB.Close()).To(Succeed())
						},
					)
					Specify(
						"Commit without index in writer frame",
						func(ctx SpecContext) {
							var (
								idx  = GenerateChannelKey()
								data = GenerateChannelKey()
							)
							Expect(db.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      idx,
									Name:     "no-idx-idx",
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Key:      data,
									Name:     "no-idx-var",
									Index:    idx,
									DataType: telem.StringT,
								},
							)).To(Succeed())
							Expect(db.Write(ctx, 60*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{idx},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(60, 61, 62, 63),
								},
							))).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{data},
								Start:          60 * telem.SecondTS,
								ControlSubject: testSubject,
							}))
							MustSucceed(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{data},
								[]telem.Series{telem.NewSeriesV("x", "y")},
							)))
							end := MustSucceed(w.Commit(ctx))
							Expect(end).To(Equal(61*telem.SecondTS + 1))
							Expect(w.Close()).To(Succeed())
							f := MustSucceed(
								db.Read(
									ctx,
									(60 * telem.SecondTS).Range(62*telem.SecondTS),
									data,
								),
							)
							Expect(
								f.Get(data).Series[0].Unmarshal[string](),
							).To(Equal([]string{"x", "y"}))
						},
					)
					Specify(
						"Commit without index whose start is not an index sample",
						func(ctx SpecContext) {
							var (
								idx  = GenerateChannelKey()
								data = GenerateChannelKey()
							)
							Expect(db.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      idx,
									Name:     "inexact-idx",
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Key:      data,
									Name:     "inexact-data",
									Index:    idx,
									DataType: telem.Int64T,
								},
							)).To(Succeed())
							Expect(db.Write(ctx, 70*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{idx},
								[]telem.Series{telem.NewSeriesSecondsTSV(70, 71, 72)},
							))).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{data},
								Start:          70*telem.SecondTS + 500*telem.MillisecondTS,
								ControlSubject: testSubject,
							}))
							discontinuous := SatisfyAll(
								MatchError(index.ErrDiscontinuous),
								MatchError(validate.ErrValidation),
								MatchError(
									ContainSubstring("does not exist in the index"),
								),
							)
							MustSucceed(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{data},
								[]telem.Series{telem.NewSeriesV[int64](1)},
							)))
							Expect(w.Commit(ctx)).Error().To(discontinuous)
							Expect(w.Commit(ctx)).Error().To(discontinuous)
							Expect(w.Close()).To(MatchError(validate.ErrValidation))
						},
					)
					Specify(
						"Multi-sample commit without index whose start is not an index sample",
						func(ctx SpecContext) {
							var (
								idx  = GenerateChannelKey()
								data = GenerateChannelKey()
							)
							Expect(db.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      idx,
									Name:     "inexact-multi-idx",
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Key:      data,
									Name:     "inexact-multi-data",
									Index:    idx,
									DataType: telem.Int64T,
								},
							)).To(Succeed())
							Expect(db.Write(ctx, 80*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{idx},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(80, 81, 82, 83),
								},
							))).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{data},
								Start:          80*telem.SecondTS + 500*telem.MillisecondTS,
								ControlSubject: testSubject,
							}))
							discontinuous := SatisfyAll(
								MatchError(index.ErrDiscontinuous),
								MatchError(validate.ErrValidation),
								MatchError(
									ContainSubstring("does not exist in the index"),
								),
							)
							MustSucceed(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{data},
								[]telem.Series{telem.NewSeriesV[int64](1, 2)},
							)))
							Expect(w.Commit(ctx)).Error().To(discontinuous)
							Expect(w.Commit(ctx)).Error().To(discontinuous)
							Expect(w.Close()).To(MatchError(validate.ErrValidation))
						},
					)
				})

				Describe("Commit after each write", func() {
					Describe("Indexed channels", func() {
						var (
							index1 cesium.ChannelKey
							basic1 cesium.ChannelKey
							index2 cesium.ChannelKey
							basic2 cesium.ChannelKey
							basic3 cesium.ChannelKey
						)
						BeforeEach(func(ctx SpecContext) {
							index1 = GenerateChannelKey()
							basic1 = GenerateChannelKey()
							index2 = GenerateChannelKey()
							basic2 = GenerateChannelKey()
							basic3 = GenerateChannelKey()

							By("Creating channels")
							Expect(db.CreateChannel(
								ctx,
								cesium.Channel{
									Name:     "Innerbloom",
									Key:      index1,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Name:     "Lane",
									Key:      basic1,
									Index:    index1,
									DataType: telem.Int64T,
								},
								cesium.Channel{
									Name:     "Eight",
									Key:      index2,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Name:     "Remix",
									Key:      basic2,
									Index:    index2,
									DataType: telem.Int64T,
								},
								cesium.Channel{
									Name:     "Yup",
									Key:      basic3,
									Index:    index2,
									DataType: telem.Uint32T,
								},
							)).To(Succeed())
						})
						It(
							"Should commit the earlier index groups and break the writer "+
								"when auto-commit meets a failure in a later group",
							func(ctx SpecContext) {
								Expect(index1).To(BeNumerically("<", index2))
								w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Channels: []cesium.ChannelKey{
										index1,
										basic1,
										index2,
										basic2,
										basic3,
									},
									Start:            10 * telem.SecondTS,
									EnableAutoCommit: new(true),
									ControlSubject:   testSubject,
								}))
								_, err := w.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{
										index1,
										basic1,
										index2,
										basic2,
										basic3,
									},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11, 12),
										telem.NewSeriesV[int64](1, 2, 3),
										telem.NewSeriesSecondsTSV(10, 11),
										telem.NewSeriesV[int64](4, 5, 6),
										telem.NewSeriesV[uint32](7, 8, 9),
									},
								))
								Expect(err).To(MatchError(validate.ErrValidation))
								f := MustSucceed(db.Read(
									ctx,
									telem.TimeRangeMax,
									basic1,
									basic2,
								))
								Expect(f.Get(basic1).Series).To(HaveLen(1))
								Expect(f.Get(basic1).Series[0]).
									To(MatchSeriesDataV[int64](1, 2, 3))
								Expect(f.Get(basic2).Series).To(BeEmpty())
								Expect(w.Commit(ctx)).Error().To(MatchError(err))
								Expect(w.Close()).To(MatchError(err))
							},
						)
						It(
							"Should commit the earlier index groups when DB.Write meets "+
								"a failure in a later group",
							func(ctx SpecContext) {
								Expect(index1).To(BeNumerically("<", index2))
								Expect(
									db.Write(ctx, 10*telem.SecondTS, telem.MultiFrame(
										[]cesium.ChannelKey{
											index1,
											basic1,
											index2,
											basic2,
											basic3,
										},
										[]telem.Series{
											telem.NewSeriesSecondsTSV(10, 11, 12),
											telem.NewSeriesV[int64](1, 2, 3),
											telem.NewSeriesSecondsTSV(10, 11),
											telem.NewSeriesV[int64](4, 5, 6),
											telem.NewSeriesV[uint32](7, 8, 9),
										},
									)),
								).To(MatchError(validate.ErrValidation))
								f := MustSucceed(db.Read(
									ctx,
									telem.TimeRangeMax,
									basic1,
									basic2,
								))
								Expect(f.Get(basic1).Series).To(HaveLen(1))
								Expect(f.Get(basic1).Series[0]).
									To(MatchSeriesDataV[int64](1, 2, 3))
								Expect(f.Get(basic2).Series).To(BeEmpty())
							},
						)
						It(
							"Should commit the writes of every channel",
							func(ctx SpecContext) {
								w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Channels: []cesium.ChannelKey{
										index1,
										basic1,
										index2,
										basic2,
										basic3,
									},
									Start:          10 * telem.SecondTS,
									Mode:           cesium.WriterModePersistStream,
									ControlSubject: testSubject,
								}))

								By("Writing telemetry")
								MustSucceed(w.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{
										index1,
										basic1,
										index2,
										basic2,
										basic3,
									},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 12, 13, 14),
										telem.NewSeriesV[int64](100, 102, 103, 104),
										telem.NewSeriesSecondsTSV(
											10,
											11,
											12,
											13,
											14,
											15,
										),
										telem.NewSeriesV[int64](
											100,
											101,
											102,
											103,
											104,
											105,
										),
										telem.NewSeriesV[uint32](
											100,
											101,
											102,
											103,
											104,
											105,
										),
									},
								)))
								MustSucceed(w.Commit(ctx))

								By("Reading the telemetry to assert they are committed")
								Eventually(func(g Gomega) {
									f := MustSucceed(
										db.Read(
											ctx,
											telem.TimeRangeMax,
											index1,
											basic1,
											index2,
											basic2,
											basic3,
										),
									)
									index1S := f.Get(index1)
									g.Expect(index1S.Series).To(HaveLen(1))
									g.Expect(index1S.Len()).To(Equal(int64(4)))
									g.Expect(index1S.TimeRange()).
										To(Equal((10 * telem.SecondTS).Range(14*telem.SecondTS + 1)))
									g.Expect(index1S.Data()).
										To(Equal(telem.NewSeriesSecondsTSV(10, 12, 13, 14).Data))

									basic1S := f.Get(basic1)
									g.Expect(basic1S.Series).To(HaveLen(1))
									g.Expect(basic1S.Len()).To(Equal(int64(4)))
									g.Expect(basic1S.TimeRange()).
										To(Equal((10 * telem.SecondTS).Range(14*telem.SecondTS + 1)))
									g.Expect(basic1S.Data()).
										To(Equal(telem.NewSeriesV[int64](100, 102, 103, 104).Data))

									index2S := f.Get(index2)
									g.Expect(index2S.Series).To(HaveLen(1))
									g.Expect(index2S.TimeRange()).
										To(Equal((10 * telem.SecondTS).Range(15*telem.SecondTS + 1)))
									g.Expect(index2S.Len()).To(Equal(int64(6)))
									g.Expect(index2S.Data()).
										To(Equal(telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15).Data))

									basic2S := f.Get(basic2)
									g.Expect(basic2S.Series).To(HaveLen(1))
									g.Expect(basic2S.TimeRange()).
										To(Equal((10 * telem.SecondTS).Range(15*telem.SecondTS + 1)))
									g.Expect(basic2S.Len()).To(Equal(int64(6)))
									g.Expect(basic2S.Data()).
										To(Equal(telem.NewSeriesV[int64](100, 101, 102, 103, 104, 105).Data))

									basic3S := f.Get(basic3)
									g.Expect(basic3S.Series).To(HaveLen(1))
									g.Expect(basic3S.TimeRange()).
										To(Equal((10 * telem.SecondTS).Range(15*telem.SecondTS + 1)))
									g.Expect(basic3S.Len()).To(Equal(int64(6)))
									g.Expect(basic3S.Data()).
										To(Equal(telem.NewSeriesV[uint32](100, 101, 102, 103, 104, 105).Data))
								}).Should(Succeed())

								By("Writing more telemetry")
								MustSucceed(w.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{
										index1,
										basic1,
										index2,
										basic2,
										basic3,
									},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(20, 22, 23, 24),
										telem.NewSeriesV[int64](200, 202, 203, 204),
										telem.NewSeriesSecondsTSV(
											20,
											21,
											22,
											23,
											24,
											25,
										),
										telem.NewSeriesV[int64](
											200,
											201,
											202,
											203,
											204,
											205,
										),
										telem.NewSeriesV[uint32](
											200,
											201,
											202,
											203,
											204,
											205,
										),
									},
								)))
								MustSucceed(w.Commit(ctx))

								By("Reading the telemetry to assert they are committed")
								Eventually(func(g Gomega) {
									f := MustSucceed(
										db.Read(
											ctx,
											telem.TimeRangeMax,
											index1,
											basic1,
											index2,
											basic2,
											basic3,
										),
									)
									g.Expect(f.Get(index1).Data()).
										To(Equal(telem.NewSeriesSecondsTSV(10, 12, 13, 14, 20, 22, 23, 24).Data))
									g.Expect(f.Get(basic1).Data()).
										To(Equal(telem.NewSeriesV[int64](100, 102, 103, 104, 200, 202, 203, 204).Data))
									g.Expect(f.Get(index2).Data()).
										To(Equal(telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15, 20, 21, 22, 23, 24, 25).Data))
									g.Expect(f.Get(basic2).Data()).
										To(Equal(telem.NewSeriesV[int64](100, 101, 102, 103, 104, 105, 200, 201, 202, 203, 204, 205).Data))
									g.Expect(f.Get(basic3).Data()).
										To(Equal(telem.NewSeriesV[uint32](100, 101, 102, 103, 104, 105, 200, 201, 202, 203, 204, 205).Data))
								}).Should(Succeed())

								By("Closing the writer")
								Expect(w.Close()).To(Succeed())
							},
						)

						It(
							"Should block subsequent writes if a previous write encounters a commit error",
							func(ctx SpecContext) {
								w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Channels: []cesium.ChannelKey{
										index1,
										basic1,
										index2,
										basic2,
										basic3,
									},
									Start:          10 * telem.SecondTS,
									Mode:           cesium.WriterModePersistStream,
									ControlSubject: testSubject,
								}))

								By("Writing telemetry")
								MustSucceed(w.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{
										index1,
										basic1,
										index2,
										basic2,
										basic3,
									},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 12, 13, 14),
										telem.NewSeriesV[int64](100, 102, 103, 104),
										telem.NewSeriesSecondsTSV(
											10,
											11,
											12,
											13,
											14,
											15,
										),
										telem.NewSeriesV[int64](
											100,
											101,
											102,
											103,
											104,
											105,
										),
										telem.NewSeriesV[uint32](
											100,
											101,
											102,
											103,
											104,
											105,
										),
									},
								)))
								MustSucceed(w.Commit(ctx))
								Expect(w.Close()).To(Succeed())

								By(
									"Writing telemetry that would collide with previous domains",
								)
								w = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Channels:       []cesium.ChannelKey{index1, basic1},
									Start:          9 * telem.SecondTS,
									Mode:           cesium.WriterModePersistStream,
									ControlSubject: testSubject,
								}))
								MustSucceed(w.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{index1, basic1},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(9, 10, 11),
										telem.NewSeriesV[int64](99, 100, 101),
									},
								)))
								Expect(w.Commit(ctx)).Error().
									To(MatchError(validate.ErrValidation))

								By("Checking that more writes to the writer would fail")
								Eventually(func() error {
									_, err := w.Write(ctx, cesium.Frame{})
									return err
								}, time.Minute*16+time.Second*40).Should(MatchError(validate.ErrValidation))

								By("Checking that the first commit did not succeed")
								f := MustSucceed(
									db.Read(
										ctx,
										telem.TimeRangeMax,
										index1,
										basic1,
										index2,
										basic2,
										basic3,
									),
								)

								Expect(
									f.Get(index1).Data(),
								).To(Equal(telem.NewSeriesSecondsTSV(10, 12, 13, 14).Data))
								Expect(
									f.Get(basic1).Data(),
								).To(Equal(telem.NewSeriesV[int64](100, 102, 103, 104).Data))
								Expect(
									f.Get(index2).Data(),
								).To(Equal(telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15).Data))
								Expect(
									f.Get(basic2).Data(),
								).To(Equal(telem.NewSeriesV[int64](100, 101, 102, 103, 104, 105).Data))
								Expect(
									f.Get(basic3).Data(),
								).To(Equal(telem.NewSeriesV[uint32](100, 101, 102, 103, 104, 105).Data))

								By("Closing the writer")
								err := w.Close()
								resultMatcher := ContainSubstring(
									"overlaps with existing data occupying time range %v",
									(10 * telem.SecondTS).Range(14*telem.SecondTS+1),
								)
								Expect(err).To(MatchError(validate.ErrValidation))
								Expect(err).To(MatchError(resultMatcher))
							},
						)
						It("Should work with the write method", func(ctx SpecContext) {
							start := 10 * telem.SecondTS

							for range 100 {
								stamps := make([]telem.TimeStamp, 100)
								data := make([]int64, 100)
								for j := range telem.TimeStamp(100) {
									stamps[j] = start + j*10*telem.MicrosecondTS
									data[j] = 1
								}
								w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Channels:       []cesium.ChannelKey{index1},
									Start:          start,
									Mode:           cesium.WriterModePersistOnly,
									ControlSubject: testSubject,
								}))
								MustSucceed(w.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{index1},
									[]telem.Series{
										telem.NewSeries(stamps),
									},
								)))
								MustSucceed(w.Commit(ctx))
								Expect(w.Close()).To(Succeed())

								w = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Channels:       []cesium.ChannelKey{basic1},
									Start:          start,
									Mode:           cesium.WriterModePersistOnly,
									ControlSubject: testSubject,
								}))
								MustSucceed(w.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{basic1},
									[]telem.Series{
										telem.NewSeries(data),
									},
								)))
								MustSucceed(w.Commit(ctx))
								Expect(w.Close()).To(Succeed())
								start += 2 * telem.MillisecondTS
							}

							f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, basic1))
							Expect(f.Count()).To(Equal(100))
						})

						Describe("Auto-Persist", func() {
							open := func(ctx SpecContext) *cesium.Writer {
								GinkgoHelper()
								return MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{
											index1,
											basic1,
										},
										Start:          10 * telem.SecondTS,
										Mode:           cesium.WriterModePersistStream,
										ControlSubject: testSubject,
									}),
								)
							}
							writeAndCommit := func(ctx SpecContext, w *cesium.Writer) {
								GinkgoHelper()
								MustSucceed(w.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{index1, basic1},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 12),
										telem.NewSeriesV[int64](100, 102),
									},
								)))
								MustSucceed(w.Commit(ctx))
							}
							indexPath := func(key cesium.ChannelKey) string {
								return channelKeyToPath(key) + "/index.domain"
							}
							expectPersisted := func() {
								GinkgoHelper()
								for _, key := range []cesium.ChannelKey{index1, basic1} {
									f := MustSucceed(
										fs.Open(indexPath(key), os.O_RDONLY),
									)
									buf := make([]byte, 26)
									MustSucceed(f.ReadAt(buf, 0))
									Expect(f.Close()).To(Succeed())
									Expect(
										binary.LittleEndian.Uint64(buf[:8]),
									).To(Equal(uint64(10 * telem.SecondTS)))
									Expect(
										binary.LittleEndian.Uint64(buf[8:16]),
									).To(Equal(uint64(12*telem.SecondTS + 1)))
									Expect(
										binary.LittleEndian.Uint32(buf[22:26]),
									).To(Equal(uint32(16)))
								}
							}

							It(
								"Should persist the index when the writer closes",
								func(ctx SpecContext) {
									w := open(ctx)
									writeAndCommit(ctx, w)
									Expect(w.Close()).To(Succeed())
									expectPersisted()
								},
							)

							It(
								"Should persist the index on Sync",
								func(ctx SpecContext) {
									w := DeferClose(open(ctx))
									writeAndCommit(ctx, w)
									Expect(w.Sync()).To(Succeed())
									expectPersisted()
								},
							)

							It(
								"Should not persist the index on Commit alone",
								func(ctx SpecContext) {
									w := DeferClose(open(ctx))
									writeAndCommit(ctx, w)
									f := MustSucceed(
										db.Read(ctx, telem.TimeRangeMax, basic1),
									)
									Expect(f.Get(basic1).Data()).
										To(Equal(telem.NewSeriesV[int64](100, 102).Data))
									for _, key := range []cesium.ChannelKey{index1, basic1} {
										Expect(
											MustSucceed(fs.Stat(indexPath(key))).Size(),
										).To(BeZero())
									}
								},
							)
						})
					})
				})

				Describe("Auto file cutoff", func() {
					var (
						db2          *cesium.DB
						index, basic cesium.ChannelKey
					)

					BeforeEach(func() {
						index = GenerateChannelKey()
						basic = GenerateChannelKey()
						DeferCleanup(func() {
							Expect(fs.Remove("size-capped-db")).To(Succeed())
						})
					})

					Specify(
						"Alignment holds across a rollover and a control handoff",
						func(ctx SpecContext) {
							db2 = MustOpen(cesium.Open(ctx, "size-capped-db",
								cesium.WithFS(fs),
								cesium.WithFileSizeCap(40*telem.Byte),
								cesium.WithInstrumentation(PanicLogger()),
							))
							StartRun(db2.Run)
							Expect(db2.CreateChannel(
								ctx,
								cesium.Channel{
									Name:     "Tarkovsky",
									Key:      index,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Name:     "Sokurov",
									Key:      basic,
									Index:    index,
									DataType: telem.Int64T,
								},
							)).To(Succeed())

							o := newAlignmentObserver()
							ts := 10 * telem.SecondTS
							write := func(w *cesium.Writer) {
								GinkgoHelper()
								stamps := make([]telem.TimeStamp, 3)
								ints := make([]int64, 3)
								for j := range 3 {
									stamps[j] = ts
									ints[j] = int64(j)
									ts += telem.SecondTS
								}
								o.observe(MustSucceed(w.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{index, basic},
									[]telem.Series{
										telem.NewSeriesV(stamps...),
										telem.NewSeriesV(ints...),
									},
								))))
								MustSucceed(w.Commit(ctx))
							}

							By("Writing past the file cap so the domain rolls over")
							low := MustSucceed(db2.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{index, basic},
								Start:    10 * telem.SecondTS,
								ControlSubject: control.Subject{
									Key:  "low",
									Name: "low",
								},
								Authorities: []control.Authority{
									control.Authority(100),
									control.Authority(100),
								},
							}))
							write(low)
							write(low)

							By(
								"Handing control to a higher-authority writer mid-domain",
							)
							high := MustSucceed(db2.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{index, basic},
								Start:    10 * telem.SecondTS,
								ControlSubject: control.Subject{
									Key:  "high",
									Name: "high",
								},
								Authorities: []control.Authority{
									control.Authority(200),
									control.Authority(200),
								},
							}))
							write(high)
							write(high)

							Expect(o.paired).To(BeNumerically(">", 0),
								"the observer never saw a multi-channel frame, so it asserted nothing")
							Expect(high.Close()).To(Succeed())
							Expect(low.Close()).To(Succeed())

							Expect(
								MustSucceed(
									db2.Read(ctx, telem.TimeRangeMax, index),
								).Count(),
							).
								To(BeNumerically(">", 1),
									"the file cap never forced a rollover, so this spec proved nothing about one")
						},
					)

					Specify("With a commit after each write", func(ctx SpecContext) {
						db2 = MustOpen(cesium.Open(ctx, "size-capped-db",
							cesium.WithFS(fs),
							cesium.WithFileSizeCap(40*telem.Byte),
							cesium.WithInstrumentation(PanicLogger()),
						))
						StartRun(db2.Run)

						Expect(db2.CreateChannel(
							ctx,
							cesium.Channel{
								Name:     "Massane",
								Key:      index,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Name:     "Waiting",
								Key:      basic,
								Index:    index,
								DataType: telem.Int64T,
							},
						)).To(Succeed())

						w := MustSucceed(db2.OpenWriter(ctx, cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{index, basic},
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						}))

						By("Writing data to the channel")
						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{index, basic},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
								telem.NewSeriesV[int64](100, 101, 102, 103, 104, 105),
							},
						)))
						MustSucceed(w.Commit(ctx))

						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{index, basic},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(20, 21, 22, 23, 24, 25, 26),
								telem.NewSeriesV[int64](
									200,
									201,
									202,
									203,
									204,
									205,
									206,
								),
							},
						)))
						MustSucceed(w.Commit(ctx))

						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{index, basic},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(30, 31, 33),
								telem.NewSeriesV[int64](300, 301, 303),
							},
						)))
						MustSucceed(w.Commit(ctx))
						Expect(w.Close()).To(Succeed())

						By(
							"Asserting that the first two channels now have three files while the third one has two",
							func() {
								subFS := MustSucceed(fs.Sub("size-capped-db"))
								l := MustSucceed(subFS.List(strconv.Itoa(int(index))))
								l = lo.Filter(l, func(item os.FileInfo, _ int) bool {
									return item.Name() != "index.domain" &&
										item.Name() != "counter.domain" &&
										item.Name() != "meta.json" &&
										item.Name() != "tombstone.domain"
								})
								Expect(l).To(HaveLen(3))
								Expect(
									l[0].Size(),
								).To(Equal(int64(6 * telem.Int64T.Density())))
								Expect(
									l[1].Size(),
								).To(Equal(int64(7 * telem.Int64T.Density())))
								Expect(
									l[2].Size(),
								).To(Equal(int64(3 * telem.Int64T.Density())))
								l = MustSucceed(subFS.List(strconv.Itoa(int(basic))))
								l = lo.Filter(l, func(item os.FileInfo, _ int) bool {
									return item.Name() != "index.domain" &&
										item.Name() != "counter.domain" &&
										item.Name() != "meta.json" &&
										item.Name() != "tombstone.domain"
								})
								Expect(l).To(HaveLen(3))
								Expect(
									l[0].Size(),
								).To(Equal(int64(6 * telem.Int64T.Density())))
								Expect(
									l[1].Size(),
								).To(Equal(int64(7 * telem.Int64T.Density())))
								Expect(
									l[2].Size(),
								).To(Equal(int64(3 * telem.Int64T.Density())))
							},
						)

						By("Asserting that the data is correct", func() {
							f := MustSucceed(
								db2.Read(ctx, telem.TimeRangeMax, index, basic),
							)
							indexF := f.Get(index).Series
							Expect(indexF).To(HaveLen(3))
							Expect(
								indexF[0].TimeRange,
							).To(Equal((10 * telem.SecondTS).Range(15*telem.SecondTS + 1)))
							Expect(
								indexF[1].TimeRange,
							).To(Equal((15*telem.SecondTS + 1).Range(26*telem.SecondTS + 1)))
							Expect(
								indexF[2].TimeRange,
							).To(Equal((26*telem.SecondTS + 1).Range(33*telem.SecondTS + 1)))

							basicF := f.Get(basic).Series
							Expect(basicF).To(HaveLen(3))
							Expect(
								basicF[0].TimeRange,
							).To(Equal((10 * telem.SecondTS).Range(15*telem.SecondTS + 1)))
							Expect(
								basicF[1].TimeRange,
							).To(Equal((15*telem.SecondTS + 1).Range(26*telem.SecondTS + 1)))
							Expect(
								basicF[2].TimeRange,
							).To(Equal((26*telem.SecondTS + 1).Range(33*telem.SecondTS + 1)))
						})
					})

					Specify(
						"With a commit after each write: should not commit a tiny domain",
						func(ctx SpecContext) {
							db2 = MustOpen(cesium.Open(ctx, "size-capped-db",
								cesium.WithFS(fs),
								cesium.WithFileSizeCap(80*telem.Byte),
								cesium.WithInstrumentation(PanicLogger()),
							))
							stopDB2 := StartRun(db2.Run)

							Expect(db2.CreateChannel(
								ctx,
								cesium.Channel{
									Name:     "A",
									Key:      index,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Name:     "Collection",
									Key:      basic,
									Index:    index,
									DataType: telem.Int64T,
								},
							)).To(Succeed())

							w := MustSucceed(db2.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{
									index,
									basic,
								},
								Start:          10 * telem.SecondTS,
								ControlSubject: testSubject,
							}))

							By("Writing data to the channel")
							MustSucceed(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{index, basic},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(
										10,
										11,
										12,
										13,
										14,
										15,
										16,
									),
									telem.NewSeriesV[int64](
										100,
										101,
										102,
										103,
										104,
										105,
										106,
									),
								},
							)))
							MustSucceed(w.Commit(ctx))
							Expect(w.Close()).To(Succeed())

							w = MustSucceed(db2.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{
									index,
									basic,
								},
								Start:          17 * telem.SecondTS,
								ControlSubject: testSubject,
							}))

							// This should still go to file 1.
							MustSucceed(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{index, basic},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(17),
									telem.NewSeriesV[int64](107),
								},
							)))
							MustSucceed(w.Commit(ctx))

							// This should still go to file 1.
							MustSucceed(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{index, basic},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(18, 19),
									telem.NewSeriesV[int64](108, 109),
								},
							)))
							MustSucceed(w.Commit(ctx))

							MustSucceed(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{index, basic},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(20, 21, 22, 23, 24),
									telem.NewSeriesV[int64](200, 201, 202, 203, 204),
								},
							)))
							MustSucceed(w.Commit(ctx))
							Expect(w.Close()).To(Succeed())

							subFS := MustSucceed(fs.Sub("size-capped-db"))
							By(
								"Asserting that the first two channels have 2 files, while the last channel has an oversize file",
								func() {
									l := MustSucceed(
										subFS.List(strconv.Itoa(int(index))),
									)
									l = lo.Filter(
										l,
										func(item os.FileInfo, _ int) bool {
											return item.Name() != "index.domain" &&
												item.Name() != "counter.domain" &&
												item.Name() != "meta.json" &&
												item.Name() != "tombstone.domain"
										},
									)
									Expect(l).To(HaveLen(2))
									Expect(
										l[0].Size(),
									).To(Equal(int64(10 * telem.Int64T.Density())))
									Expect(
										l[1].Size(),
									).To(Equal(int64(5 * telem.Int64T.Density())))
									l = MustSucceed(
										subFS.List(strconv.Itoa(int(basic))),
									)
									l = lo.Filter(
										l,
										func(item os.FileInfo, _ int) bool {
											return item.Name() != "index.domain" &&
												item.Name() != "counter.domain" &&
												item.Name() != "meta.json" &&
												item.Name() != "tombstone.domain"
										},
									)
									Expect(l).To(HaveLen(2))
									Expect(
										l[0].Size(),
									).To(Equal(int64(10 * telem.Int64T.Density())))
									Expect(
										l[1].Size(),
									).To(Equal(int64(5 * telem.Int64T.Density())))
								},
							)

							By("Closing an reopening the db")
							stopDB2()
							Expect(db2.Close()).To(Succeed())

							db2 = MustOpen(cesium.Open(ctx, "size-capped-db",
								cesium.WithFS(fs),
								cesium.WithFileSizeCap(64*telem.Byte),
								cesium.WithInstrumentation(PanicLogger()),
							))
							StartRun(db2.Run)

							By(
								"Asserting that upon writing to the channels, the writes go to appropriate files",
							)
							w = MustSucceed(db2.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{
									index,
									basic,
								},
								Start:          30 * telem.SecondTS,
								ControlSubject: testSubject,
							}))

							MustSucceed(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{index, basic},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(30, 31),
									telem.NewSeriesV[int64](300, 301),
								},
							)))
							MustSucceed(w.Commit(ctx))
							Expect(w.Close()).To(Succeed())

							Expect(
								MustSucceed(
									subFS.Stat(strconv.Itoa(int(basic)) + "/2.domain"),
								).Size(),
							).To(Equal(int64(7 * telem.Int64T.Density())))
							Expect(
								MustSucceed(
									subFS.Stat(strconv.Itoa(int(index)) + "/2.domain"),
								).Size(),
							).To(Equal(int64(7 * telem.TimestampT.Density())))

							By("Asserting that the data is correct")
							f := MustSucceed(
								db2.Read(ctx, telem.TimeRangeMax, index, basic),
							)
							indexF := f.Get(index).Series
							Expect(indexF).To(HaveLen(4))
							Expect(
								indexF[0].TimeRange,
							).To(Equal((10 * telem.SecondTS).Range(16*telem.SecondTS + 1)))
							Expect(
								indexF[0].Data,
							).To(Equal(telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15, 16).Data))
							Expect(
								indexF[1].TimeRange,
							).To(Equal((17 * telem.SecondTS).Range(19*telem.SecondTS + 1)))
							Expect(
								indexF[1].Data,
							).To(Equal(telem.NewSeriesSecondsTSV(17, 18, 19).Data))
							Expect(
								indexF[2].TimeRange,
							).To(Equal((19*telem.SecondTS + 1).Range(24*telem.SecondTS + 1)))
							Expect(
								indexF[2].Data,
							).To(Equal(telem.NewSeriesSecondsTSV(20, 21, 22, 23, 24).Data))
							Expect(
								indexF[3].TimeRange,
							).To(Equal((30 * telem.SecondTS).Range(31*telem.SecondTS + 1)))
							Expect(
								indexF[3].Data,
							).To(Equal(telem.NewSeriesSecondsTSV(30, 31).Data))

							basicF := f.Get(basic).Series
							Expect(basicF).To(HaveLen(4))
							Expect(
								basicF[0].TimeRange,
							).To(Equal((10 * telem.SecondTS).Range(16*telem.SecondTS + 1)))
							Expect(
								basicF[0].Data,
							).To(Equal(telem.NewSeriesV[int64](100, 101, 102, 103, 104, 105, 106).Data))
							Expect(
								basicF[1].TimeRange,
							).To(Equal((17 * telem.SecondTS).Range(19*telem.SecondTS + 1)))
							Expect(
								basicF[1].Data,
							).To(Equal(telem.NewSeriesV[int64](107, 108, 109).Data))
							Expect(
								basicF[2].TimeRange,
							).To(Equal((19*telem.SecondTS + 1).Range(24*telem.SecondTS + 1)))
							Expect(
								basicF[2].Data,
							).To(Equal(telem.NewSeriesV[int64](200, 201, 202, 203, 204).Data))
							Expect(
								basicF[3].TimeRange,
							).To(Equal((30 * telem.SecondTS).Range(31*telem.SecondTS + 1)))
							Expect(
								basicF[3].Data,
							).To(Equal(telem.NewSeriesV[int64](300, 301).Data))
						},
					)

					Specify(
						"With a commit after several writes",
						func(ctx SpecContext) {
							db2 = MustOpen(cesium.Open(ctx, "size-capped-db",
								cesium.WithFS(fs),
								cesium.WithFileSizeCap(40*telem.Byte),
								cesium.WithInstrumentation(PanicLogger()),
							))
							StartRun(db2.Run)

							Expect(db2.CreateChannel(
								ctx,
								cesium.Channel{
									Name:     "An Odd",
									Key:      index,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Name:     "Collection",
									Key:      basic,
									Index:    index,
									DataType: telem.Int64T,
								},
							)).To(Succeed())

							w := MustSucceed(db2.OpenWriter(ctx, cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{index, basic},
								Start:          10 * telem.SecondTS,
								ControlSubject: testSubject,
							}))

							By("Writing data to the channel")
							MustSucceed(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{index, basic},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
									telem.NewSeriesV[int64](
										100,
										101,
										102,
										103,
										104,
										105,
									),
								},
							)))

							MustSucceed(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{index, basic},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(
										20,
										21,
										22,
										23,
										24,
										25,
										26,
									),
									telem.NewSeriesV[int64](
										200,
										201,
										202,
										203,
										204,
										205,
										206,
									),
								},
							)))

							MustSucceed(w.Commit(ctx))

							MustSucceed(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{index, basic},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(30, 31, 33),
									telem.NewSeriesV[int64](300, 301, 303),
								},
							)))
							MustSucceed(w.Commit(ctx))
							Expect(w.Close()).To(Succeed())

							By("Asserting that all channels have two files", func() {
								subFS := MustSucceed(fs.Sub("size-capped-db"))
								l := MustSucceed(subFS.List(strconv.Itoa(int(index))))
								l = lo.Filter(l, func(item os.FileInfo, _ int) bool {
									return item.Name() != "index.domain" &&
										item.Name() != "counter.domain" &&
										item.Name() != "meta.json" &&
										item.Name() != "tombstone.domain"
								})
								Expect(l).To(HaveLen(2))
								Expect(
									l[0].Size(),
								).To(Equal(int64(13 * telem.Int64T.Density())))
								Expect(
									l[1].Size(),
								).To(Equal(int64(3 * telem.Int64T.Density())))
								l = MustSucceed(subFS.List(strconv.Itoa(int(basic))))
								l = lo.Filter(l, func(item os.FileInfo, _ int) bool {
									return item.Name() != "index.domain" &&
										item.Name() != "counter.domain" &&
										item.Name() != "meta.json" &&
										item.Name() != "tombstone.domain"
								})
								Expect(l).To(HaveLen(2))
								Expect(
									l[0].Size(),
								).To(Equal(int64(13 * telem.Int64T.Density())))
								Expect(
									l[1].Size(),
								).To(Equal(int64(3 * telem.Int64T.Density())))
							})

							By("Asserting that the data is correct", func() {
								f := MustSucceed(
									db2.Read(ctx, telem.TimeRangeMax, index, basic),
								)
								indexF := f.Get(index).Series
								Expect(indexF).To(HaveLen(2))
								Expect(
									indexF[0].TimeRange,
								).To(Equal((10 * telem.SecondTS).Range(26*telem.SecondTS + 1)))
								Expect(
									indexF[1].TimeRange,
								).To(Equal((26*telem.SecondTS + 1).Range(33*telem.SecondTS + 1)))

								basicF := f.Get(basic).Series
								Expect(basicF).To(HaveLen(2))
								Expect(
									basicF[0].TimeRange,
								).To(Equal((10 * telem.SecondTS).Range(26*telem.SecondTS + 1)))
								Expect(
									basicF[1].TimeRange,
								).To(Equal((26*telem.SecondTS + 1).Range(33*telem.SecondTS + 1)))
							})
						},
					)
					It(
						"Should not break when committing after writes to some of the channels",
						func(ctx SpecContext) {
							db2 = MustOpen(cesium.Open(ctx, "size-capped-db",
								cesium.WithFS(fs),
								cesium.WithFileSizeCap(40*telem.Byte),
								cesium.WithInstrumentation(PanicLogger()),
							))
							StartRun(db2.Run)

							var (
								index2 = GenerateChannelKey()
								basic2 = GenerateChannelKey()
							)

							Expect(db2.CreateChannel(
								ctx,
								cesium.Channel{
									Name:     "O",
									Key:      index,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Name:     "P",
									Key:      basic,
									Index:    index,
									DataType: telem.Int64T,
								},
								cesium.Channel{
									Name:     "C",
									Key:      index2,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Name:     "U",
									Key:      basic2,
									Index:    index2,
									DataType: telem.Int64T,
								},
							)).To(Succeed())

							w := MustSucceed(db2.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []channel.Key{
									index,
									basic,
									index2,
									basic2,
								},
								Start:          10 * telem.SecondTS,
								ControlSubject: testSubject,
							}))

							MustSucceed(w.Write(ctx, telem.MultiFrame(
								[]channel.Key{index, basic, index2, basic2},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
									telem.NewSeriesV[int64](10, 11, 12, 13, 14, 15),
									telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
									telem.NewSeriesV[int64](10, 11, 12, 13, 14, 15),
								},
							)))
							MustSucceed(w.Commit(ctx))

							By(
								"Asserting that only writing to two channels will not fail",
							)
							MustSucceed(w.Write(ctx, telem.MultiFrame(
								[]channel.Key{index, basic},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(16, 17, 18),
									telem.NewSeriesV[int64](16, 17, 18),
								},
							)))
							MustSucceed(w.Commit(ctx))
							Expect(w.Close()).To(Succeed())
						},
					)
				})

				Describe("Write Authority", func() {
					DescribeTable(
						"Should keep data and its index consistent when the writer loses "+
							"control of the index",
						func(
							ctx SpecContext,
							after func(ctx context.Context, w1, w2 *cesium.Writer, idx, data cesium.ChannelKey),
							idxLen, dataLen int64,
						) {
							idx, data := GenerateChannelKey(), GenerateChannelKey()
							Expect(db.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      idx,
									Name:     "Mawson",
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Key:      data,
									Name:     "Mertz",
									Index:    idx,
									DataType: telem.Int64T,
								},
							)).To(Succeed())
							w1 := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{idx, data},
								Start:          10 * telem.SecondTS,
								Authorities:    []control.Authority{100},
								ControlSubject: testSubject,
							}))
							MustSucceed(w1.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{idx, data},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(10, 11, 12, 13),
									telem.NewSeriesV[int64](1, 2, 3, 4),
								},
							)))
							w2 := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{idx},
								Start:          10 * telem.SecondTS,
								Authorities:    []control.Authority{200},
								ControlSubject: testSubject,
							}))
							Expect(
								w1.Commit(ctx),
							).Error().
								To(MatchError(control.ErrUnauthorized))
							after(ctx, w1, w2, idx, data)
							f := MustSucceed(
								db.Read(ctx, telem.TimeRangeMax, idx, data),
							)
							Expect(f.Get(idx).Len()).To(Equal(idxLen))
							Expect(f.Get(data).Len()).To(Equal(dataLen))
						},
						Entry(
							"commit the index and the data after control comes back",
							func(ctx context.Context, w1, w2 *cesium.Writer, _, _ cesium.ChannelKey) {
								Expect(w2.Close()).To(Succeed())
								MustSucceed(w1.Commit(ctx))
								Expect(w1.Close()).To(Succeed())
							},
							int64(4),
							int64(4),
						),
						Entry(
							"commit the index and the data after a refused write",
							func(ctx context.Context, w1, w2 *cesium.Writer, idx, data cesium.ChannelKey) {
								written, err := w1.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(14),
										telem.NewSeriesV[int64](5),
									},
								))
								Expect(err).To(MatchError(control.ErrUnauthorized))
								Expect(written.Empty()).To(BeTrue())
								Expect(w2.Close()).To(Succeed())
								MustSucceed(w1.Commit(ctx))
								Expect(w1.Close()).To(Succeed())
							},
							int64(4),
							int64(4),
						),
						Entry(
							"commit the data on a retry after a refused write",
							func(ctx context.Context, w1, w2 *cesium.Writer, idx, data cesium.ChannelKey) {
								written, err := w1.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(20),
										telem.NewSeriesV[int64](5),
									},
								))
								Expect(err).To(MatchError(control.ErrUnauthorized))
								Expect(written.Empty()).To(BeTrue())
								MustSucceed(w2.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx},
									[]telem.Series{telem.NewSeriesSecondsTSV(14)},
								)))
								MustSucceed(w2.Commit(ctx))
								Expect(w2.Close()).To(Succeed())
								MustSucceed(w1.Commit(ctx))
								Expect(w1.Close()).To(Succeed())
							},
							int64(5),
							int64(4),
						),
						Entry(
							"commit the data on a retry after another writer commits the index",
							func(ctx context.Context, w1, w2 *cesium.Writer, idx, _ cesium.ChannelKey) {
								MustSucceed(w2.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx},
									[]telem.Series{telem.NewSeriesSecondsTSV(14)},
								)))
								MustSucceed(w2.Commit(ctx))
								Expect(w2.Close()).To(Succeed())
								MustSucceed(w1.Commit(ctx))
								Expect(w1.Close()).To(Succeed())
							},
							int64(5),
							int64(4),
						),
						Entry(
							"commit the data with a later write",
							func(ctx context.Context, w1, w2 *cesium.Writer, idx, data cesium.ChannelKey) {
								MustSucceed(w2.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx},
									[]telem.Series{telem.NewSeriesSecondsTSV(14)},
								)))
								MustSucceed(w2.Commit(ctx))
								Expect(w2.Close()).To(Succeed())
								MustSucceed(w1.Write(ctx, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(15),
										telem.NewSeriesV[int64](5),
									},
								)))
								MustSucceed(w1.Commit(ctx))
								Expect(w1.Close()).To(Succeed())
							},
							int64(6),
							int64(5),
						),
					)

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
									Name:     "Byrd",
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Key:      d1,
									Name:     "Balchen",
									Index:    idx,
									DataType: telem.Int64T,
								},
								cesium.Channel{
									Key:      d2,
									Name:     "Siple",
									Index:    idx,
									DataType: telem.Int64T,
								},
							)).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{idx, d1, d2},
								Start:          10 * telem.SecondTS,
								ControlSubject: testSubject,
							}))
							Expect(w.SetAuthority(cesium.WriterConfig{
								Channels:       channels(idx, d1, d2),
								Authorities:    authorities,
								ControlSubject: testSubject,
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
								Name:     "John",
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Key:      key2,
								Name:     "Krakauer",
								Virtual:  true,
								DataType: telem.StringT,
							},
						)).To(Succeed())
						w1 := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{key, key2},
							Start:    10 * telem.SecondTS,
							Authorities: []control.Authority{
								control.Authority(100),
								control.Authority(110),
							},
							ControlSubject: testSubject,
						}))

						w2 := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{key, key2},
							Start:    10 * telem.SecondTS,
							Authorities: []control.Authority{
								control.Authority(110),
								control.Authority(100),
							},
							ControlSubject: testSubject,
						}))

						expectUnauthorized(w1.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{key},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11, 12, 13),
							},
						)))

						Expect(w1.SetAuthority(cesium.WriterConfig{
							Channels: []cesium.ChannelKey{key, key2},
							Authorities: []control.Authority{
								control.AuthorityAbsolute,
								control.Authority(0),
							},
							ControlSubject: testSubject,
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
						"Should serialize index writes across a control transfer",
						func(ctx SpecContext) {
							key := GenerateChannelKey()
							Expect(db.CreateChannel(ctx, cesium.Channel{
								Key:      key,
								Name:     "Shackleton",
								IsIndex:  true,
								DataType: telem.TimestampT,
							})).To(Succeed())
							w1 := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{key},
								Start:          10 * telem.SecondTS,
								Authorities:    []control.Authority{100},
								ControlSubject: testSubject,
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
								}
							}()
							Eventually(started).Should(BeClosed())
							w2 := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{key},
								Start:          20 * telem.SecondTS,
								Authorities:    []control.Authority{200},
								ControlSubject: testSubject,
							}))
							for i := range telem.TimeStamp(10) {
								MustSucceed(w2.Write(ctx, telem.UnaryFrame(
									key,
									telem.NewSeriesV(20*telem.SecondTS+i),
								)))
							}
							Eventually(stopped).Should(BeClosed())
							Expect(w1.Close()).To(Succeed())
							Expect(w2.Close()).To(Succeed())
						},
					)
				})
			})

			Describe("Stream Only Mode", func() {
				It("Should not persist data", func(ctx SpecContext) {
					var (
						basic1      = GenerateChannelKey()
						basic1Index = GenerateChannelKey()
					)
					By("Creating a channel")
					Expect(db.CreateChannel(
						ctx,
						cesium.Channel{
							Name:     "U",
							Key:      basic1Index,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						cesium.Channel{
							Name:     "A",
							Key:      basic1,
							Index:    basic1Index,
							DataType: telem.Int64T,
						},
					)).To(Succeed())
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels:       []cesium.ChannelKey{basic1, basic1Index},
						Start:          10 * telem.SecondTS,
						Mode:           cesium.WriterModeStreamOnly,
						ControlSubject: testSubject,
					}))

					By("Writing data to the channel")
					MustSucceed(w.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{basic1Index, basic1},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11, 12, 13),
							telem.NewSeriesV[int64](1, 2, 3, 4),
						},
					),
					))
					end := MustSucceed(w.Commit(ctx))
					Expect(end).To(Equal(13*telem.SecondTS + 1))

					By("Reading the data back")
					frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, basic1))
					Expect(frame.Count()).To(Equal(0))
					tsFrame := MustSucceed(
						db.Read(ctx, telem.TimeRangeMax, basic1Index),
					)
					Expect(tsFrame.Count()).To(Equal(0))
					Expect(w.Close()).To(Succeed())
				})
			})

			Describe("Domain start", func() {
				createPair := func(ctx SpecContext, name string) (idx, data cesium.ChannelKey) {
					GinkgoHelper()
					idx, data = GenerateChannelKey(), GenerateChannelKey()
					Expect(db.CreateChannel(
						ctx,
						cesium.Channel{
							Key:      idx,
							Name:     name + " index",
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						cesium.Channel{
							Key:      data,
							Name:     name,
							Index:    idx,
							DataType: telem.Int64T,
						},
					)).To(Succeed())
					return idx, data
				}
				writePair := func(
					ctx context.Context,
					w *cesium.Writer,
					idx, data cesium.ChannelKey,
					ts telem.Series,
					values ...int64,
				) error {
					_, err := w.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{idx, data},
						[]telem.Series{ts, telem.NewSeriesV(values...)},
					))
					return err
				}
				It(
					"Should start the domains of each index at its own first timestamp",
					func(ctx SpecContext) {
						idx1, data1 := createPair(ctx, "Lovelace")
						idx2, data2 := createPair(ctx, "Babbage")
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{
								idx1,
								data1,
								idx2,
								data2,
							},
							Start:          105 * telem.SecondTS,
							ControlSubject: testSubject,
						}))
						Expect(writePair(
							ctx,
							w,
							idx1,
							data1,
							telem.NewSeriesSecondsTSV(105, 106),
							1,
							2,
						)).To(Succeed())
						Expect(writePair(
							ctx,
							w,
							idx2,
							data2,
							telem.NewSeriesSecondsTSV(103, 104),
							3,
							4,
						)).To(Succeed())
						Expect(
							MustSucceed(w.Commit(ctx)),
						).To(Equal(106*telem.SecondTS + 1))
						Expect(w.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data2))
						Expect(f.SeriesAt(0)).To(MatchSeriesData(
							telem.NewSeriesV[int64](3, 4),
						))
						Expect(f.SeriesAt(0).TimeRange).To(Equal(
							(103 * telem.SecondTS).Range(104*telem.SecondTS + 1),
						))
					},
				)
				It(
					"Should start a domain after stored data when Start is zero",
					func(ctx SpecContext) {
						idx, data := createPair(ctx, "Hopper")
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{idx, data},
							Start:          1 * telem.SecondTS,
							ControlSubject: testSubject,
						}))
						Expect(writePair(
							ctx, w, idx, data, telem.NewSeriesSecondsTSV(1, 2), 1, 2,
						)).To(Succeed())
						MustSucceed(w.Commit(ctx))
						Expect(w.Close()).To(Succeed())
						w = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{idx, data},
							ControlSubject: testSubject,
						}))
						Expect(writePair(
							ctx, w, idx, data, telem.NewSeriesSecondsTSV(3, 4), 3, 4,
						)).To(Succeed())
						Expect(
							MustSucceed(w.Commit(ctx)),
						).To(Equal(4*telem.SecondTS + 1))
						Expect(w.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
						Expect(f.Get(data).Series).To(HaveLen(2))
						Expect(f.Get(data).Series[1].TimeRange).To(Equal(
							(3 * telem.SecondTS).Range(4*telem.SecondTS + 1),
						))
					},
				)
				It(
					"Should not delete the domain of an open writer before its Start",
					func(ctx SpecContext) {
						idx, data := createPair(ctx, "Franklin")
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{idx, data},
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						}))
						Expect(writePair(
							ctx, w, idx, data, telem.NewSeriesSecondsTSV(1, 2), 1, 2,
						)).To(Succeed())
						MustSucceed(w.Commit(ctx))
						Expect(db.DeleteTimeRange(
							ctx,
							[]cesium.ChannelKey{data},
							(0 * telem.SecondTS).Range(3*telem.SecondTS),
						)).To(And(
							MatchError(control.ErrUnauthorized),
							MatchError(ContainSubstring(
								"cannot access time range",
							)),
						))
						Expect(writePair(
							ctx, w, idx, data, telem.NewSeriesSecondsTSV(4), 3,
						)).To(Succeed())
						Expect(
							MustSucceed(w.Commit(ctx)),
						).To(Equal(4*telem.SecondTS + 1))
						Expect(w.Close()).To(Succeed())
						Expect(db.DeleteTimeRange(
							ctx,
							[]cesium.ChannelKey{data},
							(0 * telem.SecondTS).Range(3*telem.SecondTS),
						)).To(Succeed())
					},
				)
				Describe("Stored data", func() {
					var idx, data cesium.ChannelKey
					BeforeEach(func(ctx SpecContext) {
						idx, data = createPair(ctx, "Turing")
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{idx, data},
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						}))
						Expect(writePair(
							ctx, w, idx, data, telem.NewSeriesSecondsTSV(10, 15), 1, 2,
						)).To(Succeed())
						MustSucceed(w.Commit(ctx))
						Expect(w.Close()).To(Succeed())
					})
					It(
						"Should fail to open when stored data holds a non-zero Start",
						func(ctx SpecContext) {
							Expect(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{idx, data},
								Start:          12 * telem.SecondTS,
								ControlSubject: testSubject,
							})).Error().To(And(
								MatchError(validate.ErrValidation),
								MatchError(ContainSubstring(
									"cannot open writer because there is already data",
								)),
							))
						},
					)
					It(
						"Should fail the first write when stored data holds it and Start is zero",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{idx, data},
								ControlSubject: testSubject,
							}))
							Expect(writePair(
								ctx,
								w,
								idx,
								data,
								telem.NewSeriesSecondsTSV(12, 20),
								3,
								4,
							)).To(And(
								MatchError(validate.ErrValidation),
								MatchError(ContainSubstring(
									"cannot start writer because there is already data",
								)),
							))
							Expect(w.Close()).To(MatchError(validate.ErrValidation))
						},
					)
				})
				It(
					"Should not open a group that writes data without its index when Start is zero",
					func(ctx SpecContext) {
						idx, data := createPair(ctx, "Noether")
						Expect(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{data},
							ControlSubject: testSubject,
						})).Error().To(And(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring(
								"channel <%d>: writer needs a start to write the "+
									"channel without its index: channel <%d>: index "+
									"not written",
								data,
								idx,
							)),
						))
					},
				)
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
							Name:     "End domain index",
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						cesium.Channel{
							Key:      d,
							Name:     "End domain data",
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
				) cesium.WriterConfig {
					return cesium.WriterConfig{
						ControlSubject: control.Subject{Key: key, Name: key},
						Channels:       channels,
						Start:          start,
						Authorities:    []control.Authority{authority},
					}
				}
				openLive := func(ctx SpecContext) *cesium.Writer {
					GinkgoHelper()
					return MustSucceed(db.OpenWriter(
						ctx,
						config("live", keys, 10*telem.SecondTS, 1),
					))
				}
				backfill := func(
					channels []cesium.ChannelKey,
					start telem.TimeStamp,
				) cesium.WriterConfig {
					cfg := config(
						"backfill",
						channels,
						start,
						control.AuthorityAbsolute,
					)
					cfg.Mode = cesium.WriterModePersistOnly
					return cfg
				}
				read := func(ctx SpecContext, key cesium.ChannelKey) telem.MultiSeries {
					GinkgoHelper()
					return MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)
				}

				It(
					"Should fill an outage while a live writer holds the channel",
					func(ctx SpecContext) {
						live := openLive(ctx)
						MustSucceed(live.Write(ctx, frame(10, 11)))
						MustSucceed(live.Commit(ctx))
						Expect(live.EndDomain(ctx, idx)).To(Succeed())
						MustSucceed(live.Write(ctx, frame(20, 21)))
						MustSucceed(live.Commit(ctx))
						w := MustSucceed(
							db.OpenWriter(ctx, backfill(keys, 12*telem.SecondTS)),
						)
						MustSucceed(w.Write(ctx, frame(12, 13)))
						MustSucceed(w.Commit(ctx))
						Expect(w.Close()).To(Succeed())
						MustSucceed(live.Write(ctx, frame(22)))
						MustSucceed(live.Commit(ctx))
						Expect(live.Close()).To(Succeed())
						series := read(ctx, data).Series
						Expect(series).To(HaveLen(3))
						Expect(series[0]).To(MatchSeriesDataV[int64](10, 11))
						Expect(series[1]).To(MatchSeriesDataV[int64](12, 13))
						Expect(series[2]).To(MatchSeriesDataV[int64](20, 21, 22))
					},
				)
				It(
					"Should keep a data channel aligned with its index",
					func(ctx SpecContext) {
						live := openLive(ctx)
						MustSucceed(live.Write(ctx, frame(10, 11)))
						Expect(live.EndDomain(ctx, idx)).To(Succeed())
						MustSucceed(live.Write(ctx, frame(20, 21, 22)))
						MustSucceed(live.Commit(ctx))
						Expect(live.Close()).To(Succeed())
						stamps, values := read(ctx, idx).Series, read(ctx, data).Series
						Expect(stamps).To(HaveLen(2))
						Expect(values).To(HaveLen(2))
						Expect(stamps[0].TimeRange).To(Equal(values[0].TimeRange))
						Expect(stamps[1].TimeRange).To(Equal(values[1].TimeRange))
						Expect(stamps[0].Alignment).To(Equal(values[0].Alignment))
						Expect(stamps[1].Alignment).To(Equal(values[1].Alignment))
						Expect(stamps[1]).To(MatchSeriesDataV(
							20*telem.SecondTS,
							21*telem.SecondTS,
							22*telem.SecondTS,
						))
						Expect(values[1]).To(MatchSeriesDataV[int64](20, 21, 22))
					},
				)
				It(
					"Should stream the next samples in a new alignment domain",
					func(ctx SpecContext) {
						live := openLive(ctx)
						first := MustSucceed(live.Write(ctx, frame(10, 11)))
						Expect(live.EndDomain(ctx, idx)).To(Succeed())
						second := MustSucceed(live.Write(ctx, frame(20)))
						before := first.Get(idx).Series[0].Alignment
						after := second.Get(idx).Series[0].Alignment
						Expect(
							after.DomainIndex(),
						).To(BeNumerically(">", before.DomainIndex()))
						Expect(after.SampleIndex()).To(BeZero())
						Expect(
							second.Get(data).Series[0].Alignment,
						).To(Equal(after))
						Expect(live.Close()).To(Succeed())
					},
				)
				It(
					"Should free time only on the index that ended",
					func(ctx SpecContext) {
						idx2, data2 := createPair(ctx, telem.Int64T)
						all := []cesium.ChannelKey{idx, data, idx2, data2}
						both := func(seconds ...telem.TimeStamp) telem.Frame[cesium.ChannelKey] {
							return frameOf(idx, data, seconds...).
								Extend(frameOf(idx2, data2, seconds...))
						}
						live := MustSucceed(db.OpenWriter(
							ctx,
							config("live", all, 10*telem.SecondTS, 1),
						))
						MustSucceed(live.Write(ctx, both(10, 11)))
						MustSucceed(live.Commit(ctx))
						Expect(live.EndDomain(ctx, idx)).To(Succeed())
						MustSucceed(live.Write(ctx, both(20, 21)))
						MustSucceed(live.Commit(ctx))
						w := MustSucceed(
							db.OpenWriter(ctx, backfill(keys, 12*telem.SecondTS)),
						)
						Expect(w.Close()).To(Succeed())
						Expect(db.OpenWriter(
							ctx,
							backfill(
								[]cesium.ChannelKey{idx2, data2},
								12*telem.SecondTS,
							),
						)).Error().To(And(
							MatchError(control.ErrUnauthorized),
							MatchError(
								ContainSubstring("cannot access time range"),
							),
						))
						Expect(live.Close()).To(Succeed())
						Expect(read(ctx, data).Series).To(HaveLen(2))
						Expect(read(ctx, data2).Series).To(HaveLen(1))
					},
				)
				openManual := func(ctx SpecContext) *cesium.Writer {
					GinkgoHelper()
					cfg := config("manual", keys, 10*telem.SecondTS, 1)
					return MustSucceed(db.OpenWriter(ctx, cfg))
				}
				It("Should commit samples before it ends", func(ctx SpecContext) {
					live := openManual(ctx)
					MustSucceed(live.Write(ctx, frame(10, 11)))
					Expect(live.EndDomain(ctx, idx)).To(Succeed())
					Expect(live.Close()).To(Succeed())
					Expect(read(ctx, data).Series[0]).
						To(MatchSeriesDataV[int64](10, 11))
				})
				It(
					"Should keep the last commit end until the next write",
					func(ctx SpecContext) {
						live := openManual(ctx)
						MustSucceed(live.Write(ctx, frame(10, 11)))
						Expect(live.EndDomain(ctx, idx)).To(Succeed())
						Expect(
							MustSucceed(live.Commit(ctx)),
						).To(Equal(11*telem.SecondTS + 1))
						Expect(live.Close()).To(Succeed())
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
							Name:     "End domain sibling",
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
					"Should end an index next to a persist writer on its data channel",
					func(ctx SpecContext) {
						live := openLive(ctx)
						cfg := config(
							"backfill",
							[]cesium.ChannelKey{data},
							1*telem.SecondTS,
							control.AuthorityAbsolute,
						)
						cfg.Mode = cesium.WriterModePersistOnly
						fill := MustSucceed(db.OpenWriter(ctx, cfg))
						MustSucceed(live.Write(ctx, frame(10, 11)))
						Expect(live.EndDomain(ctx, idx)).To(Succeed())
						Expect(fill.Close()).To(Succeed())
						Expect(live.Close()).To(Succeed())
					},
				)
				It("Should report a commit that fails", func(ctx SpecContext) {
					live := openLive(ctx)
					cfg := backfill(keys, 1*telem.SecondTS)
					w := MustSucceed(db.OpenWriter(ctx, cfg))
					MustSucceed(w.Write(ctx, frame(1, 30)))
					Expect(w.EndDomain(ctx, idx)).To(And(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("cannot write to time range")),
					))
					Expect(w.Close()).To(MatchError(validate.ErrValidation))
					Expect(live.Close()).To(Succeed())
				})
				It("Should end a domain only once", func(ctx SpecContext) {
					live := openLive(ctx)
					MustSucceed(live.Write(ctx, frame(10, 11)))
					Expect(live.EndDomain(ctx, idx)).To(Succeed())
					Expect(live.EndDomain(ctx, idx)).To(Succeed())
					MustSucceed(live.Write(ctx, frame(20)))
					MustSucceed(live.Commit(ctx))
					Expect(live.Close()).To(Succeed())
					Expect(read(ctx, data).Series).To(HaveLen(2))
				})
				It(
					"Should end the domain of a variable channel",
					func(ctx SpecContext) {
						idx2, text := createPair(ctx, telem.StringT)
						textFrame := func(
							values []string,
							seconds ...telem.TimeStamp,
						) telem.Frame[cesium.ChannelKey] {
							for j := range seconds {
								seconds[j] *= telem.SecondTS
							}
							return telem.MultiFrame(
								[]cesium.ChannelKey{idx2, text},
								[]telem.Series{
									telem.NewSeries(seconds),
									telem.NewSeriesV(values...),
								},
							)
						}
						live := MustSucceed(db.OpenWriter(ctx, config(
							"live",
							[]cesium.ChannelKey{idx2, text},
							10*telem.SecondTS,
							1,
						)))
						MustSucceed(
							live.Write(ctx, textFrame([]string{"a", "bb"}, 10, 11)),
						)
						Expect(live.EndDomain(ctx, idx2)).To(Succeed())
						MustSucceed(live.Write(ctx, textFrame([]string{"ccc"}, 20)))
						MustSucceed(live.Commit(ctx))
						Expect(live.Close()).To(Succeed())
						series := read(ctx, text).Series
						Expect(series).To(HaveLen(2))
						Expect(series[0]).To(MatchSeriesDataV("a", "bb"))
						Expect(series[1]).To(MatchSeriesDataV("ccc"))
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
					"Should not end the domain of an index whose data channel "+
						"another writer holds",
					func(ctx SpecContext) {
						stamps := MustSucceed(db.OpenWriter(ctx, config(
							"stamps",
							[]cesium.ChannelKey{idx},
							10*telem.SecondTS,
							1,
						)))
						values := MustSucceed(db.OpenWriter(ctx, config(
							"values",
							[]cesium.ChannelKey{data},
							10*telem.SecondTS,
							1,
						)))
						Expect(stamps.EndDomain(ctx, idx)).To(SatisfyAll(
							MatchError(control.ErrUnauthorized),
							MatchError(ContainSubstring(
								"channel <%d>: cannot end the domain of the index: "+
									"channel <%d>: writer %v holds the channel",
								idx,
								data,
								control.Subject{Key: "values", Name: "values"},
							)),
						))
						Expect(values.Close()).To(Succeed())
						Expect(stamps.Close()).To(Succeed())
					},
				)
				It(
					"Should keep an index domain when it lost a data channel",
					func(ctx SpecContext) {
						first, second := GenerateChannelKey(), GenerateChannelKey()
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      first,
								Name:     "End domain first",
								Index:    idx,
								DataType: telem.Int64T,
							},
							cesium.Channel{
								Key:      second,
								Name:     "End domain second",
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
						Expect(read(ctx, idx).Series).To(HaveLen(1))
						Expect(read(ctx, data).Series).To(HaveLen(1))
						after := (20 * telem.SecondTS).SpanRange(telem.Second)
						for _, key := range all {
							Expect(read(ctx, key).Len()).To(Equal(int64(2)))
							Expect(
								MustSucceed(db.Read(ctx, after, key)).Get(key).Len(),
							).
								To(Equal(int64(1)))
						}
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
				It(
					"Should ignore a key the writer does not write",
					func(ctx SpecContext) {
						live := openLive(ctx)
						MustSucceed(live.Write(ctx, frame(10, 11)))
						MustSucceed(live.Commit(ctx))
						Expect(live.EndDomain(ctx, GenerateChannelKey())).To(Succeed())
						MustSucceed(live.Write(ctx, frame(12)))
						MustSucceed(live.Commit(ctx))
						Expect(live.Close()).To(Succeed())
						Expect(read(ctx, data).Series).To(HaveLen(1))
					},
				)
				It(
					"Should keep the domain of a group that does not write its index",
					func(ctx SpecContext) {
						stamps := MustSucceed(db.OpenWriter(ctx, config(
							"index",
							[]cesium.ChannelKey{idx},
							10*telem.SecondTS,
							1,
						)))
						MustSucceed(stamps.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{idx},
							[]telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12)},
						)))
						MustSucceed(stamps.Commit(ctx))
						Expect(stamps.Close()).To(Succeed())
						dataOnly := MustSucceed(db.OpenWriter(ctx, config(
							"data only",
							[]cesium.ChannelKey{data},
							10*telem.SecondTS,
							1,
						)))
						valueFrame := func(values ...int64) telem.Frame[cesium.ChannelKey] {
							return telem.MultiFrame(
								[]cesium.ChannelKey{data},
								[]telem.Series{telem.NewSeriesV(values...)},
							)
						}
						MustSucceed(dataOnly.Write(ctx, valueFrame(1, 2)))
						MustSucceed(dataOnly.Commit(ctx))
						Expect(dataOnly.EndDomain(ctx, idx)).To(Succeed())
						MustSucceed(dataOnly.Write(ctx, valueFrame(3)))
						MustSucceed(dataOnly.Commit(ctx))
						Expect(dataOnly.Close()).To(Succeed())
						series := read(ctx, data).Series
						Expect(series).To(HaveLen(1))
						Expect(series[0]).To(MatchSeriesDataV[int64](1, 2, 3))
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
				It("Should do nothing in stream only mode", func(ctx SpecContext) {
					cfg := config("stream", keys, 10*telem.SecondTS, 1)
					cfg.Mode = cesium.WriterModeStreamOnly
					w := MustSucceed(db.OpenWriter(ctx, cfg))
					MustSucceed(w.Write(ctx, frame(10, 11)))
					Expect(w.EndDomain(ctx, idx)).To(Succeed())
					Expect(w.Close()).To(Succeed())
					Expect(read(ctx, data).Series).To(BeEmpty())
				})
				It(
					"Should fail when the next sample falls in the ended domain",
					func(ctx SpecContext) {
						live := openLive(ctx)
						MustSucceed(live.Write(ctx, frame(10, 12)))
						Expect(live.EndDomain(ctx, idx)).To(Succeed())
						behind := And(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring("must not be before")),
						)
						Expect(live.Write(ctx, frame(11))).Error().To(behind)
						Expect(live.Close()).To(behind)
					},
				)
			})

			Describe("Open Errors", func() {
				Specify("Channel that does not exist", func(ctx SpecContext) {
					Expect(db.OpenWriter(
						ctx,
						cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{55000},
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						},
					)).Error().To(SatisfyAll(
						MatchError(channel.ErrNotFound),
						MatchError("channel <55000>: "+channel.ErrNotFound.Error()),
					))
				})
				Specify(
					"Encounters channel that does not exist after already successfully creating some writers",
					func(ctx SpecContext) {
						idx := GenerateChannelKey()
						data := GenerateChannelKey()

						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      idx,
								Name:     "nonexistent 1",
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
							cesium.Channel{
								Key:      data,
								Name:     "nonexistent 2",
								DataType: telem.Int64T,
								Index:    idx,
							},
						)).To(Succeed())

						Expect(db.OpenWriter(
							ctx,
							cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{idx, 88888},
								Start:          10 * telem.SecondTS,
								ControlSubject: testSubject,
							},
						)).Error().To(MatchError(channel.ErrNotFound))
					},
				)
			})

			Describe("Write Errors", Ordered, func() {
				var (
					idx  = GenerateChannelKey()
					data = GenerateChannelKey()
				)
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					Expect(db.CreateChannel(
						ctx,
						cesium.Channel{
							Key:      idx,
							Name:     "uneven 1",
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						cesium.Channel{
							Key:      data,
							Name:     "uneven 2",
							DataType: telem.Float32T,
							Index:    idx,
						},
					)).To(Succeed())
				})

				Specify("Uneven Frame", func(ctx SpecContext) {
					w := MustSucceed(
						db.OpenWriter(ctx,
							cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{idx, data},
								Start:          10 * telem.SecondTS,
								ControlSubject: testSubject,
							}),
					)
					Expect(w.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{idx, data},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11, 12, 13),
							telem.NewSeriesV[float32](10, 11, 12),
						},
					),
					)).Error().To(MatchError(validate.ErrValidation))
					Expect(w.Commit(ctx)).Error().To(MatchError(validate.ErrValidation))
					err := w.Close()
					Expect(err).To(MatchError(validate.ErrValidation))
					Expect(err).To(MatchError(ContainSubstring(
						"channel <%d>: frame must have the same length for all "+
							"series. The rest of the series in the frame have length "+
							"4, while the series for the channel has length 3.",
						data,
					)))
				})

				Specify("Index error across many channels", func(ctx SpecContext) {
					var (
						idxKey   = GenerateChannelKey()
						channels = append(make([]cesium.Channel, 0, 11), cesium.Channel{
							Key:      idxKey,
							Name:     "many idx",
							DataType: telem.TimestampT,
							IsIndex:  true,
						})
						keys = append(make([]cesium.ChannelKey, 0, 11), idxKey)
					)
					for i := range 10 {
						k := GenerateChannelKey()
						channels = append(channels, cesium.Channel{
							Key:      k,
							Name:     "many " + strconv.Itoa(i),
							DataType: telem.Float32T,
							Index:    idxKey,
						})
						keys = append(keys, k)
					}
					Expect(db.CreateChannel(ctx, channels...)).To(Succeed())
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels:       keys,
						Start:          10 * telem.SecondTS,
						ControlSubject: testSubject,
					}))
					write := func(stamps ...telem.TimeStamp) (cesium.Frame, error) {
						series := append(
							make([]telem.Series, 0, len(keys)),
							telem.NewSeriesV(stamps...),
						)
						for range keys[1:] {
							series = append(
								series,
								telem.NewSeriesV(make([]float32, len(stamps))...),
							)
						}
						return w.Write(ctx, telem.MultiFrame(keys, series))
					}
					MustSucceed(write(10*telem.SecondTS, 11*telem.SecondTS))
					MustSucceed(w.Commit(ctx))
					matchOneError := And(
						MatchError(validate.ErrValidation),
						WithTransform(func(err error) int {
							return strings.Count(err.Error(), "must not be before")
						}, Equal(1)),
					)
					Expect(write(5*telem.SecondTS, 6*telem.SecondTS)).Error().
						To(matchOneError)
					Expect(w.Commit(ctx)).Error().To(matchOneError)
					Expect(w.Close()).To(matchOneError)
				})

				Context("Missing Channel", func() {
					Specify(
						"Frame With Index Channel but without Data Channel",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(
								ctx,
								cesium.WriterConfig{
									Channels:       []cesium.ChannelKey{idx, data},
									Start:          10 * telem.SecondTS,
									ControlSubject: testSubject,
								},
							))
							Expect(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{idx},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(10, 11, 12, 13),
								},
							))).Error().To(MatchError(validate.ErrValidation))
							Expect(
								w.Commit(ctx),
							).Error().
								To(MatchError(validate.ErrValidation))
							err := w.Close()
							Expect(err).To(MatchError(validate.ErrValidation))
							Expect(err).To(MatchError(
								ContainSubstring(fmt.Sprintf(
									"channel <%d>: frame must have exactly one "+
										"series for each data channel of the index: "+
										"channel <%d>: frame has no series for the "+
										"channel: validation error",
									idx,
									data,
								)),
							))
						},
					)

					Specify(
						"Frame With Data Channel but without Index",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(
								ctx,
								cesium.WriterConfig{
									Channels:       []cesium.ChannelKey{idx, data},
									Start:          10 * telem.SecondTS,
									ControlSubject: testSubject,
								},
							))
							Expect(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{data},
								[]telem.Series{
									telem.NewSeriesV[float32](10, 11, 12, 13),
								},
							))).Error().To(MatchError(validate.ErrValidation))
							Expect(
								w.Commit(ctx),
							).Error().
								To(MatchError(validate.ErrValidation))
							err := w.Close()
							Expect(err).To(MatchError(validate.ErrValidation))
							Expect(err).To(MatchError(ContainSubstring(
								"received no data for index channel",
							)))
						},
					)

					DescribeTable(
						"Should list the data channels that need a missing index",
						func(ctx SpecContext, count int, tail string) {
							index := GenerateChannelKey()
							channels := make([]cesium.Channel, 0, count+1)
							channels = append(channels, cesium.Channel{
								Key:      index,
								Name:     "listed index",
								DataType: telem.TimestampT,
								IsIndex:  true,
							})
							data := make([]cesium.ChannelKey, count)
							series := make([]telem.Series, count)
							for i := range count {
								data[i] = GenerateChannelKey()
								channels = append(channels, cesium.Channel{
									Key:      data[i],
									Name:     "listed " + strconv.Itoa(i),
									DataType: telem.Float32T,
									Index:    index,
								})
								series[i] = telem.NewSeriesV[float32](1, 2)
							}
							Expect(db.CreateChannel(ctx, channels...)).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								ControlSubject: testSubject,
								Channels: append(
									[]cesium.ChannelKey{index},
									data...,
								),
								Start: 10 * telem.SecondTS,
							}))
							Expect(w.Write(ctx, telem.MultiFrame(data, series))).
								Error().To(MatchError(validate.ErrValidation))
							slices.Sort(data)
							lines := make([]string, 0, 9)
							lines = append(lines, fmt.Sprintf(
								"channel <%d>: received no data for index channel, "+
									"which must be provided when writing to its "+
									"data channels: validation error",
								index,
							))
							for _, k := range data[:min(count, 8)] {
								lines = append(
									lines,
									fmt.Sprintf("channel <%d>: needs the index", k),
								)
							}
							Expect(w.Close()).To(MatchError(ContainSubstring(
								strings.Join(lines, "\n") + tail,
							)))
						},
						Entry("one data channel", 1, ""),
						Entry("two data channels", 2, ""),
						Entry("nine data channels", 9, "\nand 1 more"),
					)
				})

				Specify("Frame with duplicate channels", func(ctx SpecContext) {
					w := MustSucceed(db.OpenWriter(
						ctx,
						cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{idx, data},
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						},
					))
					Expect(w.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{idx, idx},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11, 12, 13),
							telem.NewSeriesSecondsTSV(14, 15, 16, 17),
						},
					))).Error().To(MatchError(validate.ErrValidation))
					Expect(w.Commit(ctx)).Error().To(MatchError(validate.ErrValidation))
					Expect(w.Close()).Error().To(
						SatisfyAll(
							MatchError(validate.ErrValidation),
							MatchError(
								ContainSubstring(
									fmt.Sprintf(
										"channel <%d>: frame must have exactly one "+
											"series per channel, found more than one "+
											"for the channel: validation error",
										idx,
									),
								),
							),
						),
					)
				})

				Specify(
					"Frame with duplicate channels after a frame without them",
					func(ctx SpecContext) {
						otherIdx, otherData := GenerateChannelKey(), GenerateChannelKey()
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Name:     "Ross",
								Key:      otherIdx,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Name:     "Weddell",
								Key:      otherData,
								Index:    otherIdx,
								DataType: telem.Int64T,
							},
						)).To(Succeed())
						w := MustSucceed(db.OpenWriter(
							ctx,
							cesium.WriterConfig{
								Channels: []cesium.ChannelKey{
									idx,
									data,
									otherIdx,
									otherData,
								},
								Start:          10 * telem.SecondTS,
								ControlSubject: testSubject,
							},
						))
						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{otherIdx, otherData},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11),
								telem.NewSeriesV[int64](1, 2),
							},
						)))
						Expect(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{idx, idx},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11),
								telem.NewSeriesSecondsTSV(12, 13),
							},
						))).Error().To(MatchError(validate.ErrValidation))
						Expect(
							w.Commit(ctx),
						).Error().
							To(MatchError(validate.ErrValidation))
						Expect(w.Close()).To(MatchError(ContainSubstring(
							"frame must have exactly one series per channel",
						)))
					},
				)

				It(
					"Should return no end from a partly applied commit",
					func(ctx SpecContext) {
						// Indexes commit in map order, so repeat until the healthy
						// index commits before the conflicting one.
						conflict := MatchError(domain.ErrWriteConflict)
						healthyCommittedFirst := func() bool {
							GinkgoHelper()
							var (
								healthy     = GenerateChannelKey()
								conflicting = GenerateChannelKey()
								keys        = []cesium.ChannelKey{healthy, conflicting}
							)
							Expect(db.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      healthy,
									Name:     "Clark",
									DataType: telem.TimestampT,
									IsIndex:  true,
								},
								cesium.Channel{
									Key:      conflicting,
									Name:     "Lewis",
									DataType: telem.TimestampT,
									IsIndex:  true,
								},
							)).To(Succeed())
							Expect(db.WriteSeries(
								ctx,
								conflicting,
								10*telem.SecondTS,
								telem.NewSeriesSecondsTSV(10, 11),
							)).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels:       keys,
								Start:          1 * telem.SecondTS,
								ControlSubject: testSubject,
							}))
							MustSucceed(
								w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
									telem.NewSeriesSecondsTSV(1, 30),
									telem.NewSeriesSecondsTSV(1, 30),
								})),
							)
							Expect(w.Commit(ctx)).Error().To(conflict)
							Expect(w.Close()).To(conflict)
							fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, healthy))
							return fr.HasData()
						}
						Eventually(healthyCommittedFirst).Should(BeTrue())
					},
				)
			})

			Describe("Index Errors", func() {
				Context("Discontinuous Index", func() {
					var (
						disc1      = GenerateChannelKey()
						disc1Index = GenerateChannelKey()
						disc2      = GenerateChannelKey()
						disc2Index = GenerateChannelKey()
					)
					Specify("Last sample is not the index", func(ctx SpecContext) {
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Name:     "B",
								Key:      disc1Index,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Name:     "D",
								Key:      disc1,
								Index:    disc1Index,
								DataType: telem.Int64T,
							},
						)).To(Succeed())
						w := MustSucceed(db.OpenWriter(
							ctx,
							cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{disc1Index},
								Start:          10 * telem.SecondTS,
								ControlSubject: testSubject,
							},
						))

						By("Writing data to the index correctly")
						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{disc1Index},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11, 12, 13),
							},
						),
						))
						MustSucceed(w.Commit(ctx))
						Expect(w.Close()).To(Succeed())

						By(
							"Writing data to channel where the last sample is not the index",
						)
						w = MustSucceed(db.OpenWriter(
							ctx,
							cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{disc1},
								Start:          10 * telem.SecondTS,
								ControlSubject: testSubject,
							},
						))
						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{disc1},
							[]telem.Series{
								telem.NewSeriesV[int64](1, 2, 3, 4, 5),
							},
						)))
						Expect(
							w.Commit(ctx),
						).Error().
							To(MatchError(index.ErrDiscontinuous))
						Expect(
							w.Commit(ctx),
						).Error().
							To(MatchError(index.ErrDiscontinuous))
						Expect(w.Close()).To(MatchError(index.ErrDiscontinuous))
					})
					Specify("Index not defined at all", func(ctx SpecContext) {
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Name:     "Gregory",
								Key:      disc2Index,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Name:     "Alan",
								Key:      disc2,
								Index:    disc2Index,
								DataType: telem.Int64T,
							},
						)).To(Succeed())
						w := MustSucceed(db.OpenWriter(
							ctx,
							cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{disc2},
								Start:          10 * telem.SecondTS,
								ControlSubject: testSubject,
							},
						))
						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{disc2},
							[]telem.Series{
								telem.NewSeriesV[int64](1, 2, 3, 4, 5),
							},
						)))
						Expect(
							w.Commit(ctx),
						).Error().
							To(MatchError(index.ErrDiscontinuous))
						Expect(
							w.Commit(ctx),
						).Error().
							To(MatchError(index.ErrDiscontinuous))
						Expect(
							w.Close(),
						).To(MatchError(ContainSubstring("does not exist in the index")))
					})
				})
				Context("Index Behind Written Data", func() {
					var (
						idx, data cesium.ChannelKey
						keys      []cesium.ChannelKey
					)
					BeforeEach(func(ctx SpecContext) {
						idx, data = GenerateChannelKey(), GenerateChannelKey()
						keys = []cesium.ChannelKey{idx, data}
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Name:     "Ingrid",
								Key:      idx,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Name:     "Hector",
								Key:      data,
								Index:    idx,
								DataType: telem.Int64T,
							},
						)).To(Succeed())
					})
					open := func(
						ctx SpecContext,
						start telem.TimeStamp,
						subject string,
						auth control.Authority,
					) *cesium.Writer {
						GinkgoHelper()
						return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: keys,
							Start:    start,
							ControlSubject: control.Subject{
								Key:  subject,
								Name: "test_writer",
							},
							Authorities: []control.Authority{auth},
						}))
					}
					frame := func(stamps ...telem.TimeStamp) cesium.Frame {
						values := make([]int64, len(stamps))
						for i, s := range stamps {
							values[i] = int64(s)
						}
						return telem.MultiFrame(keys, []telem.Series{
							telem.NewSeriesSecondsTSV(slices.Clone(stamps)...),
							telem.NewSeriesV(values...),
						})
					}
					behind := And(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("must not be before")),
					)
					expectStored := func(ctx SpecContext, stamps ...telem.TimeStamp) {
						GinkgoHelper()
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx))
						Expect(f.SeriesAt(0)).To(MatchSeriesData(
							telem.NewSeriesSecondsTSV(slices.Clone(stamps)...),
						))
					}
					It(
						"Should reject a backfill behind the data of a live writer",
						func(ctx SpecContext) {
							live := open(ctx, 100*telem.SecondTS, "live", 100)
							MustSucceed(live.Write(ctx, frame(100, 101)))
							MustSucceed(live.Commit(ctx))
							backfill := open(ctx, 10*telem.SecondTS, "backfill", 200)
							Expect(
								backfill.Write(ctx, frame(10, 11)),
							).Error().
								To(behind)
							Expect(backfill.Close()).To(behind)
							MustSucceed(live.Write(ctx, frame(102, 103)))
							MustSucceed(live.Commit(ctx))
							Expect(live.Close()).To(Succeed())
							expectStored(ctx, 100, 101, 102, 103)
						},
					)
					It("Should allow equal timestamps", func(ctx SpecContext) {
						w := open(ctx, 10*telem.SecondTS, "writer", 100)
						MustSucceed(w.Write(ctx, frame(10, 10)))
						MustSucceed(w.Write(ctx, frame(10, 11)))
						MustSucceed(w.Commit(ctx))
						Expect(w.Close()).To(Succeed())
						expectStored(ctx, 10, 10, 10, 11)
					})
					DescribeTable(
						"Should reject a single writer whose index goes back",
						func(ctx SpecContext, prior, rejected []telem.TimeStamp) {
							w := open(ctx, 10*telem.SecondTS, "writer", 100)
							if len(prior) > 0 {
								MustSucceed(w.Write(ctx, frame(prior...)))
								MustSucceed(w.Commit(ctx))
							}
							Expect(w.Write(ctx, frame(rejected...))).Error().To(behind)
							Expect(w.Close()).To(behind)
							if len(prior) > 0 {
								expectStored(ctx, prior...)
							}
						},
						Entry(
							"in one frame",
							nil,
							[]telem.TimeStamp{10, 12, 11},
						),
						Entry(
							"in a frame that starts before the last sample",
							[]telem.TimeStamp{10, 11},
							[]telem.TimeStamp{5, 12},
						),
					)
				})
			})

			Describe("Data Type Errors", func() {
				Specify("Invalid Data Type for series", func(ctx SpecContext) {
					dtErrKey := GenerateChannelKey()
					Expect(db.CreateChannel(
						ctx,
						cesium.Channel{
							Name:     "Isakov",
							Key:      dtErrKey,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
					)).To(Succeed())
					w := MustSucceed(db.OpenWriter(
						ctx,
						cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{dtErrKey},
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						},
					))
					Expect(w.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{dtErrKey},
						[]telem.Series{
							telem.NewSeriesV[uint16](1, 2, 3, 4, 5),
						},
					))).Error().To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(
							"channel <%d>: invalid data type, expected timestamp, got "+
								"uint16",
							dtErrKey,
						)),
					))
					Expect(w.Close()).To(MatchError(validate.ErrValidation))
				})
			})

			Describe("Error On ErrUnauthorized Open", func() {
				var (
					key cesium.ChannelKey
					w2  *cesium.Writer
				)
				BeforeEach(func(ctx SpecContext) {
					key = GenerateChannelKey()
					Expect(
						db.CreateChannel(
							ctx,
							cesium.Channel{
								Name:     "We",
								Key:      key,
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
						),
					).To(Succeed())
					MustOpen(
						db.OpenWriter(
							ctx,
							cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{key},
								Start:          1 * telem.SecondTS,
								ControlSubject: testSubject,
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
									cesium.WriterConfig{
										Channels:       []cesium.ChannelKey{key},
										Start:          1 * telem.SecondTS,
										ControlSubject: testSubject,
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
							w2, err := db.OpenWriter(
								ctx,
								cesium.WriterConfig{
									Channels:          []cesium.ChannelKey{key},
									Start:             1 * telem.SecondTS,
									ErrOnUnauthorized: new(true),
									ControlSubject:    testSubject,
								},
							)
							Expect(err).To(MatchError(control.ErrUnauthorized))
							Expect(w2).To(BeNil())
						},
					)
				})
			})

			Describe("Virtual Channel", func() {
				It("Should write to virtual channel", func(ctx SpecContext) {
					virtual1 := GenerateChannelKey()
					By("Creating a channel")
					Expect(db.CreateChannel(
						ctx,
						cesium.Channel{
							Name:     "Knew",
							Key:      virtual1,
							DataType: telem.Int64T,
							Virtual:  true,
						},
					)).To(Succeed())
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels:       []cesium.ChannelKey{virtual1},
						Start:          10 * telem.SecondTS,
						ControlSubject: testSubject,
					}))

					MustSucceed(w.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{virtual1},
						[]telem.Series{telem.NewSeriesV[int64](1, 2, 3)},
					)))

					Expect(w.Close()).To(Succeed())
				})

				It("Should validate series data types on write", func(ctx SpecContext) {
					key := GenerateChannelKey()
					Expect(
						db.CreateChannel(ctx, virtualChannel(key, "validated")),
					).To(Succeed())
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels:       []cesium.ChannelKey{key},
						Start:          10 * telem.SecondTS,
						ControlSubject: testSubject,
					}))
					Expect(
						w.Write(
							ctx,
							telem.UnaryFrame(key, telem.NewSeriesV[float32](1, 2)),
						),
					).
						Error().
						To(SatisfyAll(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring("invalid data type")),
						))
					Expect(
						w.Close(),
					).To(MatchError(ContainSubstring("invalid data type")))
				})

				It(
					"Should advance a virtual channel's alignment with each write",
					func(ctx SpecContext) {
						key := GenerateChannelKey()
						Expect(
							db.CreateChannel(ctx, virtualChannel(key, "aligned")),
						).To(Succeed())
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{key},
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						}))
						res := MustSucceed(
							w.Write(
								ctx,
								telem.UnaryFrame(key, telem.NewSeriesV[int64](1, 2, 3)),
							),
						)
						Expect(
							res.SeriesAt(0).Alignment,
						).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 0)))

						res = MustSucceed(
							w.Write(
								ctx,
								telem.UnaryFrame(key, telem.NewSeriesV[int64](4, 5)),
							),
						)
						Expect(
							res.SeriesAt(0).Alignment,
						).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 3)))

						Expect(w.Close()).To(Succeed())
					},
				)

				It(
					"Should return the written series of a virtual channel with its alignment",
					func(ctx SpecContext) {
						key := GenerateChannelKey()
						Expect(
							db.CreateChannel(ctx, virtualChannel(key, "Heisenberg")),
						).To(Succeed())
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{key},
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						}))

						written := telem.NewSeriesV[int64](1, 2, 3)
						res := MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{key},
							[]telem.Series{written},
						)))
						Expect(res.Count()).To(Equal(1))
						written.Alignment = telem.NewAlignment(telem.LeadingDomain+1, 0)
						Expect(res.SeriesAt(0)).To(Equal(written))
						Expect(w.Close()).To(Succeed())
					},
				)
			})

			Describe("Regressions", func() {
				Specify(
					"A commit after each write with multiple index groups should not fail after control transfer",
					func(ctx SpecContext) {
						var (
							vlv1CmdTime = GenerateChannelKey()
							vlv1Cmd     = GenerateChannelKey()
							vlv2CmdTime = GenerateChannelKey()
							vlv2Cmd     = GenerateChannelKey()
						)

						By("Creating two valve command channels with separate indexes")
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      vlv1CmdTime,
								Name:     "vlv_1_cmd_time",
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
							cesium.Channel{
								Key:      vlv1Cmd,
								Name:     "vlv_1_cmd",
								DataType: telem.Uint8T,
								Index:    vlv1CmdTime,
							},
							cesium.Channel{
								Key:      vlv2CmdTime,
								Name:     "vlv_2_cmd_time",
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
							cesium.Channel{
								Key:      vlv2Cmd,
								Name:     "vlv_2_cmd",
								DataType: telem.Uint8T,
								Index:    vlv2CmdTime,
							},
						)).To(Succeed())

						By(
							"Opening the schematic writer on both valves",
						)
						schematic := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							ControlSubject: control.Subject{
								Name: "schematic",
								Key:  "schematic",
							},
							Channels: []cesium.ChannelKey{
								vlv1CmdTime,
								vlv1Cmd,
								vlv2CmdTime,
								vlv2Cmd,
							},
							Start: 10 * telem.SecondTS,
							Authorities: []control.Authority{
								control.Authority(100),
							},
						}))

						By("Toggling both valves from the schematic")
						MustSucceed(schematic.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{
								vlv1CmdTime,
								vlv1Cmd,
								vlv2CmdTime,
								vlv2Cmd,
							},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10),
								telem.NewSeriesV[uint8](1),
								telem.NewSeriesSecondsTSV(10),
								telem.NewSeriesV[uint8](1),
							},
						)))
						MustSucceed(schematic.Commit(ctx))

						By("Opening the arc automation writer with higher authority")
						arc := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							ControlSubject: control.Subject{
								Name: "arc",
								Key:  "arc",
							},
							Channels: []cesium.ChannelKey{
								vlv1CmdTime,
								vlv1Cmd,
								vlv2CmdTime,
								vlv2Cmd,
							},
							Start: 10 * telem.SecondTS,
							Authorities: []control.Authority{
								control.Authority(200),
							},
						}))

						By("Toggling both valves from the arc automation")
						MustSucceed(arc.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{
								vlv1CmdTime,
								vlv1Cmd,
								vlv2CmdTime,
								vlv2Cmd,
							},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(20),
								telem.NewSeriesV[uint8](0),
								telem.NewSeriesSecondsTSV(20),
								telem.NewSeriesV[uint8](0),
							},
						)))
						MustSucceed(arc.Commit(ctx))

						By("Stopping the arc automation")
						Expect(arc.Close()).To(Succeed())

						By(
							"Toggling only vlv1 from the schematic - this should not fail",
						)
						MustSucceed(schematic.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{vlv1CmdTime, vlv1Cmd},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(30),
								telem.NewSeriesV[uint8](1),
							},
						)))
						MustSucceed(schematic.Commit(ctx))

						Expect(schematic.Close()).To(Succeed())

						By("Verifying the data was written correctly")
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, vlv1Cmd))
						Expect(f.Get(vlv1Cmd).Len()).To(Equal(int64(3)))
						f = MustSucceed(db.Read(ctx, telem.TimeRangeMax, vlv2Cmd))
						Expect(f.Get(vlv2Cmd).Len()).To(Equal(int64(2)))
					},
				)

				Specify(
					"High Throughput, Single-Sample Writes, Commit After Each Write",
					func(ctx SpecContext) {
						var (
							index1 = GenerateChannelKey()
							data1  = GenerateChannelKey()
							data2  = GenerateChannelKey()
							data3  = GenerateChannelKey()
						)
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Name:     "Index 1",
								Key:      index1,
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
							cesium.Channel{
								Name:     "Data 1",
								Key:      data1,
								DataType: telem.Int64T,
								Index:    index1,
							},
							cesium.Channel{
								Name:     "Data 2",
								Key:      data2,
								DataType: telem.Uint8T,
								Index:    index1,
							},
							cesium.Channel{
								Name:     "Data 3",
								Key:      data3,
								DataType: telem.Float32T,
								Index:    index1,
							},
						)).To(Succeed())

						now := telem.Now()
						start := now
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{
								index1,
								data1,
								data2,
								data3,
							},
							Start:          now,
							ControlSubject: testSubject,
						}))

						var sampleCount int64 = 1e4
						for i := range sampleCount {
							now = telem.Now()
							MustSucceed(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{index1, data1, data2, data3},
								[]telem.Series{
									telem.NewSeriesV(now),
									telem.NewSeriesV(i),
									telem.NewSeriesV(uint8(i)),
									telem.NewSeriesV(float32(i)),
								},
							)))
							MustSucceed(w.Commit(ctx))
						}
						Expect(w.Close()).To(Succeed())

						data := MustSucceed(db.Read(
							ctx,
							telem.TimeRange{
								Start: start,
								End:   now.Add(1 * telem.Second),
							},
							index1,
							data1,
							data2,
							data3,
						))
						Expect(data.Len()).To(Equal(sampleCount))
					},
				)
			})

			Describe("Close", func() {
				Describe("Without Leaks", func() {
					It(
						"Should not allow operations on a closed writer",
						func(ctx SpecContext) {
							key := GenerateChannelKey()
							Expect(
								db.CreateChannel(
									ctx,
									cesium.Channel{
										Key:      key,
										Name:     "Close 1",
										DataType: telem.TimestampT,
										IsIndex:  true,
									},
								),
							).To(Succeed())
							w := MustSucceed(
								db.OpenWriter(
									ctx,
									cesium.WriterConfig{
										Channels:       []channel.Key{key},
										Start:          10 * telem.SecondTS,
										ControlSubject: testSubject,
									},
								),
							)
							Expect(w.Close()).To(Succeed())
							Expect(w.Close()).To(Succeed())
							Expect(
								w.Write(
									ctx,
									telem.UnaryFrame(
										key,
										telem.NewSeriesV[int64](1, 2, 3),
									),
								),
							).Error().
								To(MatchError(cesium.ErrWriterClosed))
							Expect(
								w.Commit(ctx),
							).Error().
								To(MatchError(cesium.ErrWriterClosed))
						},
					)
				})

				It("Should close properly with a control setup", func(ctx SpecContext) {
					k2, k3, k4 := GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
					Expect(
						db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      k2,
								Name:     "Close 2",
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
						),
					).To(Succeed())
					Expect(
						db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      k3,
								Name:     "Close 3",
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
						),
					).To(Succeed())
					Expect(
						db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      k4,
								Name:     "Close 4",
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
						),
					).To(Succeed())
					w := MustSucceed(
						db.OpenWriter(
							ctx,
							cesium.WriterConfig{
								Channels:       []channel.Key{k2, k3, k4},
								Start:          10 * telem.SecondTS,
								ControlSubject: testSubject,
							},
						),
					)
					Expect(w.Close()).To(Succeed())
				})

				It(
					"Should not allow operations on a closed writer",
					func(ctx SpecContext) {
						k := GenerateChannelKey()
						Expect(
							db.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      k,
									Name:     "Close 5",
									DataType: telem.TimestampT,
									IsIndex:  true,
								},
							),
						).To(Succeed())
						w := MustSucceed(
							db.OpenWriter(
								ctx,
								cesium.WriterConfig{
									Channels:       []channel.Key{k},
									Start:          10 * telem.SecondTS,
									ControlSubject: testSubject,
								},
							),
						)
						Expect(w.Close()).To(Succeed())
						Expect(w.Close()).To(Succeed())
						Expect(
							w.Write(
								ctx,
								telem.UnaryFrame(k, telem.NewSeriesV[int64](1, 2, 3)),
							),
						).Error().
							To(MatchError(cesium.ErrWriterClosed))
						Expect(
							w.Commit(ctx),
						).Error().
							To(MatchError(cesium.ErrWriterClosed))
					},
				)

				It(
					"Should not allow opening a writer on a closed db",
					func(ctx SpecContext) {
						sub := MustSucceed(fs.Sub("closed-fs"))
						key := cesium.ChannelKey(1)
						subDB := openDBOnFS(ctx, sub)
						Expect(
							subDB.CreateChannel(
								ctx,
								cesium.Channel{
									Name:     "It",
									Key:      key,
									DataType: telem.TimestampT,
									IsIndex:  true,
								},
							),
						).To(Succeed())
						Expect(subDB.Close()).To(Succeed())
						Expect(subDB.OpenWriter(
							ctx,
							cesium.WriterConfig{
								Start:          0,
								Channels:       []cesium.ChannelKey{key},
								ControlSubject: testSubject,
							},
						)).Error().To(MatchError(cesium.ErrDBClosed))

						Expect(fs.Remove("closed-fs")).To(Succeed())
					},
				)

				It("Should not allow writing from a closed db", func(ctx SpecContext) {
					sub := MustSucceed(fs.Sub("closed-fs"))
					key := cesium.ChannelKey(1)
					subDB := openDBOnFS(ctx, sub)
					Expect(
						subDB.CreateChannel(
							ctx,
							cesium.Channel{
								Name:     "Was",
								Key:      key,
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
						),
					).To(Succeed())
					Expect(subDB.Close()).To(Succeed())
					Expect(subDB.Write(
						ctx,
						0,
						telem.MultiFrame(
							[]cesium.ChannelKey{key},
							[]telem.Series{telem.NewSeriesV[int64](1, 2, 3)},
						),
					)).To(MatchError(cesium.ErrDBClosed))
					Expect(subDB.WriteSeries(
						ctx,
						key,
						0,
						telem.NewSeriesV[int64](1, 2, 3),
					)).To(MatchError(cesium.ErrDBClosed))
					Expect(fs.Remove("closed-fs")).To(Succeed())
				})
			})
		})
	}
})

var _ = Describe("Writer commit order", func() {
	It("Should keep data readable throughout a commit", func(ctx SpecContext) {
		// Channels live in a map, so a wrong order cannot pass by luck at this size.
		const (
			dataChannelCount = 7
			domainCount      = 5
		)
		var (
			db       *cesium.DB
			indexKey = GenerateChannelKey()
			dataKeys = make([]cesium.ChannelKey, dataChannelCount)
			channels = append(
				make([]cesium.Channel, 0, 1+dataChannelCount),
				cesium.Channel{
					Key:      indexKey,
					Name:     "index",
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
			)
			persistCount int
			readErrs     []error
		)
		db = mustOpenDBOnFS(ctx, persistHookFS{
			FS: FileSystems["memFS"](),
			onPersist: func() error {
				persistCount++
				_, err := db.Read(ctx, telem.TimeRangeMax, dataKeys...)
				if err != nil {
					readErrs = append(readErrs, err)
				}
				return nil
			},
		})
		for i := range dataKeys {
			dataKeys[i] = GenerateChannelKey()
			channels = append(channels, cesium.Channel{
				Key:      dataKeys[i],
				Name:     fmt.Sprintf("data-%d", i),
				Index:    indexKey,
				DataType: telem.Int64T,
			})
		}
		Expect(db.CreateChannel(ctx, channels...)).To(Succeed())
		keys := append([]cesium.ChannelKey{indexKey}, dataKeys...)
		for i := range domainCount {
			start := telem.TimeStamp(i+1) * 10 * telem.SecondTS
			series := append(
				make([]telem.Series, 0, len(keys)),
				telem.NewSeriesV(start, start+telem.SecondTS),
			)
			for range dataKeys {
				series = append(series, telem.NewSeriesV[int64](1, 2))
			}
			// Sync persists, so onPersist runs inside it.
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels:       keys,
				Start:          start,
				ControlSubject: testSubject,
			}))
			MustSucceed(w.Write(ctx, telem.MultiFrame(keys, series)))
			MustSucceed(w.Commit(ctx))
			Expect(w.Sync()).To(Succeed())
			Expect(w.Close()).To(Succeed())
			Expect(readErrs).To(BeEmpty())
		}
		Expect(persistCount).To(BeNumerically(">=", domainCount*len(keys)))
	})

	Describe("Readers", func() {
		var (
			db       *cesium.DB
			indexKey cesium.ChannelKey
			dataKey  cesium.ChannelKey
			keys     []cesium.ChannelKey
			// onPersist runs inside each pointer persist.
			onPersist func()
			// persistErr, when set, fails each pointer persist it returns an error for.
			persistErr func() error
		)

		BeforeEach(func(ctx SpecContext) {
			indexKey, dataKey = GenerateChannelKey(), GenerateChannelKey()
			keys = []cesium.ChannelKey{indexKey, dataKey}
			onPersist, persistErr = func() {}, nil
			db = mustOpenDBOnFS(ctx, persistHookFS{
				FS: FileSystems["memFS"](),
				onPersist: func() error {
					onPersist()
					if persistErr == nil {
						return nil
					}
					return persistErr()
				},
			})
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{
					Key:      indexKey,
					Name:     "index",
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesium.Channel{
					Key:      dataKey,
					Name:     "data",
					Index:    indexKey,
					DataType: telem.Int64T,
				},
			)).To(Succeed())
		})

		// count returns the number of samples of key that a reader sees.
		count := func(ctx context.Context, key cesium.ChannelKey) int64 {
			GinkgoHelper()
			return MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).Len()
		}

		// frame returns a frame with one sample at seconds.
		frame := func(seconds int) cesium.Frame {
			return telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesV(telem.TimeStamp(seconds) * telem.SecondTS),
				telem.NewSeriesV(int64(seconds)),
			})
		}

		openWriter := func(
			ctx context.Context,
			subject string,
			authority control.Authority,
		) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels:       keys,
				Start:          10 * telem.SecondTS,
				ControlSubject: control.Subject{Key: subject, Name: "test_writer"},
				Authorities:    []control.Authority{authority},
			}))
		}

		It("Should show the index and data of a write together", func(ctx SpecContext) {
			// counts holds the index and data sample counts of each read.
			var counts [][2]int64
			onPersist = func() {
				counts = append(counts, [2]int64{
					count(ctx, indexKey),
					count(ctx, dataKey),
				})
			}
			w := openWriter(ctx, "writer", control.AuthorityAbsolute)
			for i := range 3 {
				MustSucceed(w.Write(ctx, frame(10+i)))
				MustSucceed(w.Commit(ctx))
				Expect(w.Sync()).To(Succeed())
			}
			Expect(w.Close()).To(Succeed())
			Expect(len(counts)).To(BeNumerically(">=", 6))
			for _, c := range counts {
				Expect(c[0]).To(Equal(c[1]))
			}
			Expect(count(ctx, indexKey)).To(Equal(int64(3)))
			Expect(count(ctx, dataKey)).To(Equal(int64(3)))
		})

		It("Should show the index and data together across a control handoff",
			func(ctx SpecContext) {
				var counts [][2]int64
				onPersist = func() {
					counts = append(counts, [2]int64{
						count(ctx, indexKey),
						count(ctx, dataKey),
					})
				}
				low := openWriter(ctx, "low", 100)
				MustSucceed(low.Write(ctx, frame(10)))
				MustSucceed(low.Commit(ctx))
				Expect(low.Sync()).To(Succeed())
				// high takes over the domain that low wrote, and commits to it.
				high := openWriter(ctx, "high", 200)
				MustSucceed(high.Write(ctx, frame(11)))
				MustSucceed(high.Commit(ctx))
				Expect(high.Sync()).To(Succeed())
				Expect(count(ctx, indexKey)).To(Equal(int64(2)))
				Expect(count(ctx, dataKey)).To(Equal(int64(2)))
				Expect(high.Close()).To(Succeed())
				// low has control again, and commits to the same domain.
				MustSucceed(low.Write(ctx, frame(12)))
				MustSucceed(low.Commit(ctx))
				Expect(low.Sync()).To(Succeed())
				Expect(low.Close()).To(Succeed())
				Expect(len(counts)).To(BeNumerically(">=", 6))
				for _, c := range counts {
					Expect(c[0]).To(Equal(c[1]))
				}
				Expect(count(ctx, indexKey)).To(Equal(int64(3)))
				Expect(count(ctx, dataKey)).To(Equal(int64(3)))
				Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, indexKey)).Count()).
					To(Equal(1))
			})

		It("Should show the channels of a commit that fails to persist one of them",
			func(ctx SpecContext) {
				errPersist := errors.New("persist failed")
				persists := 0
				persistErr = func() error {
					persists++
					// This fails the second channel that Sync persists.
					if persists == 2 {
						return errPersist
					}
					return nil
				}
				w := openWriter(ctx, "writer", control.AuthorityAbsolute)
				MustSucceed(w.Write(ctx, frame(10)))
				MustSucceed(w.Commit(ctx))
				Expect(w.Sync()).To(MatchError(errPersist))
				// The commit published what it committed, so nothing waits on a
				// publish.
				Expect(count(ctx, indexKey)).To(Equal(int64(1)))
				Expect(count(ctx, dataKey)).To(Equal(int64(1)))
				Expect(w.Close()).To(MatchError(errPersist))
				Expect(count(ctx, indexKey)).To(Equal(int64(1)))
				Expect(count(ctx, dataKey)).To(Equal(int64(1)))
			})

		It("Should never show an index sample before its data to a concurrent reader",
			func(ctx SpecContext) {
				const writes = 2000
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels:       keys,
					Start:          10 * telem.SecondTS,
					ControlSubject: testSubject,
				}))
				var (
					wg   sync.WaitGroup
					done = make(chan struct{})
				)
				wg.Go(func() {
					defer GinkgoRecover()
					for {
						select {
						case <-done:
							return
						default:
						}
						// The index reads first, so the data of each index sample that
						// this read sees is already visible.
						indexed := count(ctx, indexKey)
						Expect(count(ctx, dataKey)).To(BeNumerically(">=", indexed))
					}
				})
				for i := range writes {
					MustSucceed(w.Write(ctx, frame(10+i)))
					MustSucceed(w.Commit(ctx))
				}
				close(done)
				wg.Wait()
				Expect(w.Close()).To(Succeed())
				Expect(count(ctx, indexKey)).To(Equal(int64(writes)))
				Expect(count(ctx, dataKey)).To(Equal(int64(writes)))
			})
	})
})

// persistHookFS calls onPersist as a channel starts to persist its domain pointers, the
// only file Cesium truncates, and fails the persist with the error of onPersist.
type persistHookFS struct {
	fs.FS
	onPersist func() error
}

func (f persistHookFS) Sub(name string) (fs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return persistHookFS{FS: sub, onPersist: f.onPersist}, nil
}

func (f persistHookFS) Open(name string, flag int) (fs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return persistHookFile{File: file, onPersist: f.onPersist}, nil
}

type persistHookFile struct {
	fs.File
	onPersist func() error
}

func (f persistHookFile) Truncate(size int64) error {
	if err := f.onPersist(); err != nil {
		return err
	}
	return f.File.Truncate(size)
}

// alignmentSeed fixes the sequence the randomized alignment specs explore. Randomized
// shapes cover far more interleavings than hand-written cases, but a live seed would
// make failures unreproducible, so the sequence is identical on every run.
const alignmentSeed = 0x5EED

// alignmentObserver checks the frames that Write returns against the invariants live
// consumers depend on. Leading alignment is a self-contained coordinate system: it is
// deliberately not comparable to the alignment the same sample resolves to once
// persisted, so every assertion here is relative to other written samples rather than
// to stored state.
type alignmentObserver struct {
	// upper records, per channel, the alignment one past the last observed sample.
	upper map[cesium.ChannelKey]telem.Alignment
	// paired counts the sibling comparisons made, guarding against a spec that streams
	// only single-channel frames and therefore asserts nothing.
	paired int
}

func newAlignmentObserver() *alignmentObserver {
	return &alignmentObserver{upper: make(map[cesium.ChannelKey]telem.Alignment)}
}

// observe asserts that every channel in fr carries the same alignment and that no
// channel regressed below what has already been observed for it.
func (o *alignmentObserver) observe(fr cesium.Frame) {
	GinkgoHelper()
	var (
		shared    telem.Alignment
		sharedSet bool
	)
	for i, key := range fr.RawKeys() {
		ser := fr.RawSeriesAt(i)
		if ser.Len() == 0 {
			continue
		}
		if sharedSet {
			o.paired++
		} else {
			shared, sharedSet = ser.Alignment, true
		}
		Expect(ser.Alignment).To(Equal(shared),
			"channel %d streamed a different alignment than its frame siblings", key)
		if prev, ok := o.upper[key]; ok {
			Expect(ser.Alignment).To(BeNumerically(">=", prev),
				"channel %d regressed from %v to %v", key, prev, ser.Alignment)
		}
		o.upper[key] = ser.AlignmentBounds().Upper
	}
}
