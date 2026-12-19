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
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// mustWrite writes fr to w with no skip and returns the written frame.
func mustWrite(ctx context.Context, w *cesium.Writer, fr cesium.Frame) cesium.Frame {
	GinkgoHelper()
	written, _ := MustSucceed2(w.Write(ctx, fr, nil))
	return written
}

// write writes fr to db from start with one writer for each clock of fr, commits, and
// closes the writers.
func write(
	ctx context.Context,
	db *cesium.DB,
	start telem.TimeStamp,
	fr cesium.Frame,
) error {
	byClock := make(map[cesium.ChannelKey][]cesium.ChannelKey)
	var clocks []cesium.ChannelKey
	for _, key := range fr.KeysSlice() {
		ch, err := db.RetrieveChannel(ctx, key)
		if err != nil {
			return err
		}
		clock := ch.Clock()
		if _, ok := byClock[clock]; !ok {
			clocks = append(clocks, clock)
		}
		byClock[clock] = append(byClock[clock], key)
	}
	for _, clock := range clocks {
		keys := byClock[clock]
		w, err := db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    clock,
			Start:    start,
		})
		if err != nil {
			return err
		}
		if _, _, err = w.Write(ctx, fr.KeepKeys(set.New(keys...)), nil); err == nil {
			_, _, err = w.Commit(ctx, nil)
		}
		if err = errors.Join(err, w.Close(ctx)); err != nil {
			return err
		}
	}
	return nil
}

// clockWriters writes frames across several clocks with one writer for each, as the
// framer does.
type clockWriters struct {
	writers []*cesium.Writer
	keys    []set.Set[cesium.ChannelKey]
}

// openClocks opens one writer from start for each clock of keys in db.
func openClocks(
	ctx context.Context,
	db *cesium.DB,
	start telem.TimeStamp,
	keys ...cesium.ChannelKey,
) *clockWriters {
	GinkgoHelper()
	byClock := make(map[cesium.ChannelKey][]cesium.ChannelKey)
	var clocks []cesium.ChannelKey
	for _, key := range keys {
		ch := MustSucceed(db.RetrieveChannel(ctx, key))
		clock := ch.Clock()
		if _, ok := byClock[clock]; !ok {
			clocks = append(clocks, clock)
		}
		byClock[clock] = append(byClock[clock], key)
	}
	c := &clockWriters{}
	for _, clock := range clocks {
		c.writers = append(
			c.writers,
			MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: byClock[clock],
				Clock:    clock,
				Start:    start,
			})),
		)
		c.keys = append(c.keys, set.New(byClock[clock]...))
	}
	return c
}

// Write writes the series of fr through the writer of each clock.
func (c *clockWriters) Write(ctx context.Context, fr cesium.Frame) error {
	for i, w := range c.writers {
		part := fr.KeepKeys(c.keys[i])
		if part.Empty() {
			continue
		}
		if _, _, err := w.Write(ctx, part, nil); err != nil {
			return err
		}
	}
	return nil
}

// Commit commits each writer and returns the latest end.
func (c *clockWriters) Commit(ctx context.Context) (telem.TimeStamp, error) {
	var end telem.TimeStamp
	for _, w := range c.writers {
		e, _, err := w.Commit(ctx, nil)
		if err != nil {
			return 0, err
		}
		end = max(end, e)
	}
	return end, nil
}

// Close closes each writer.
func (c *clockWriters) Close(ctx context.Context) error {
	var err error
	for _, w := range c.writers {
		err = errors.Join(err, w.Close(ctx))
	}
	return err
}

// writeSeries writes series to the channel key of db from start.
func writeSeries(
	ctx context.Context,
	db *cesium.DB,
	key cesium.ChannelKey,
	start telem.TimeStamp,
	series telem.Series,
) error {
	return write(ctx, db, start, telem.UnaryFrame(key, series))
}

// mustCommit commits w with no skip and returns the end of the commit.
func mustCommit(ctx context.Context, w *cesium.Writer) telem.TimeStamp {
	GinkgoHelper()
	end, _ := MustSucceed2(w.Commit(ctx, nil))
	return end
}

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
			// layoutDB returns db for the old layout, and for the pointer log a new
			// database with opts in a new directory of fs. The end of the spec closes
			// the database and removes its directory.
			layoutDB := func(
				ctx SpecContext,
				pointerLog bool,
				opts ...cesium.Option,
			) *cesium.DB {
				GinkgoHelper()
				if !pointerLog {
					return db
				}
				dir := "pointer-log-" + strconv.Itoa(int(GenerateChannelKey()))
				DeferCleanup(func() { Expect(fs.Remove(dir)).To(Succeed()) })
				return mustOpenDBOnFS(
					ctx,
					MustSucceed(fs.Sub(dir)),
					append(opts, cesium.WithPointerLog())...,
				)
			}

			Describe("Happy Path", func() {
				Context("Indexed", func() {
					Specify("Basic Write", func(ctx SpecContext) {
						var (
							basic1      = GenerateChannelKey()
							basic1Index = GenerateChannelKey()
						)
						By("Creating a channel")
						createWithIndex(ctx, db, basic1Index, basic1, telem.Int64T)
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{basic1, basic1Index},
							Clock:    basic1Index,
							Start:    10 * telem.SecondTS,
						}))

						By("Writing data to the channel")
						mustWrite(ctx, w, telem.MultiFrame(
							[]cesium.ChannelKey{basic1Index, basic1},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11, 12, 13),
								telem.NewSeriesV[int64](1, 2, 3, 4),
							},
						))
						end := mustCommit(ctx, w)
						Expect(end).To(Equal(13*telem.SecondTS + 1))
						Expect(w.Close(ctx)).To(Succeed())

						By("Reading the data back")
						frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, basic1))
						Expect(
							SeriesAt(frame, 0).TimeRange,
						).To(Equal((10 * telem.SecondTS).Range(13*telem.SecondTS + 1)))
						tsFrame := MustSucceed(
							db.Read(ctx, telem.TimeRangeMax, basic1Index),
						)
						Expect(
							SeriesAt(tsFrame, 0).TimeRange,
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
									DataType: telem.TimestampT,
									IsIndex:  true,
								},
							)).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{key},
								Clock:    key,
								Start:    10 * telem.SecondTS,
							}))

							d := telem.NewSeriesSecondsTSV(10, 11, 12)
							f := mustWrite(ctx, w, telem.MultiFrame(
								[]cesium.ChannelKey{key},
								[]telem.Series{d},
							))
							Expect(f.Count()).To(Equal(1))
							d.Alignment = telem.NewAlignment(telem.LeadingDomain+1, 0)
							d.TimeRange = (10 * telem.SecondTS).Range(
								12*telem.SecondTS + 1,
							)
							Expect(SeriesAt(f, 0)).To(Equal(d))
							Expect(w.Close(ctx)).To(Succeed())
						},
					)

					DescribeTableSubtree("Time Range Stamping", func(pointerLog bool) {
						var db *cesium.DB
						BeforeEach(
							func(ctx SpecContext) { db = layoutDB(ctx, pointerLog) },
						)
						It(
							"Should stamp written series with the index series' time range",
							func(ctx SpecContext) {
								idx := GenerateChannelKey()
								data := GenerateChannelKey()
								createWithIndex(ctx, db, idx, data, telem.Float32T)
								w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Channels: []cesium.ChannelKey{idx, data},
									Clock:    idx,
									Start:    10 * telem.SecondTS,
								}))
								res := mustWrite(ctx, w, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11, 12),
										telem.NewSeriesV[float32](1, 2, 3),
									},
								))
								expected := (10 * telem.SecondTS).Range(
									12*telem.SecondTS + 1,
								)
								Expect(
									res.Get(idx).Series[0].TimeRange,
								).To(Equal(expected))
								Expect(
									res.Get(data).Series[0].TimeRange,
								).To(Equal(expected))
								Expect(w.Close(ctx)).To(Succeed())
							},
						)

						It(
							"Should leave series unstamped when the frame does not carry the index",
							func(ctx SpecContext) {
								idx := GenerateChannelKey()
								data := GenerateChannelKey()
								createWithIndex(ctx, db, idx, data, telem.Float32T)
								idxW := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{idx},
										Clock:    idx,
										Start:    10 * telem.SecondTS,
									}),
								)
								mustWrite(ctx, idxW, telem.MultiFrame(
									[]cesium.ChannelKey{idx},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11, 12),
									},
								))
								mustCommit(ctx, idxW)
								Expect(idxW.Close(ctx)).To(Succeed())
								w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Channels: []cesium.ChannelKey{data},
									Clock:    idx,
									Start:    10 * telem.SecondTS,
								}))
								res := mustWrite(ctx, w, telem.MultiFrame(
									[]cesium.ChannelKey{data},
									[]telem.Series{telem.NewSeriesV[float32](1, 2, 3)},
								))
								Expect(res.Get(data).Series[0].TimeRange).To(
									Equal(telem.TimeRangeZero),
								)
								Expect(w.Close(ctx)).To(Succeed())
							},
						)
					}, Entry("old layout", false), Entry("pointer log", true))

					Context("Disjoint Domain Alignment", func() {
						It(
							"Should keep streaming alignment values consistent even when the index has more domains than the data channel",
							func(ctx SpecContext) {
								var (
									basic1      = GenerateChannelKey()
									basic1Index = GenerateChannelKey()
								)

								By("Creating an index and a data channel")
								createWithIndex(
									ctx,
									db,
									basic1Index,
									basic1,
									telem.Int64T,
								)

								By("Writing to the Index Channel")
								w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Channels: []cesium.ChannelKey{basic1Index},
									Clock:    basic1Index,
									Start:    10 * telem.SecondTS,
								}))
								fIdx := mustWrite(ctx, w, telem.MultiFrame(
									[]cesium.ChannelKey{basic1Index},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11, 12, 13),
									},
								))
								end := mustCommit(ctx, w)
								Expect(w.Close(ctx)).To(Succeed())
								Expect(end).To(Equal(13*telem.SecondTS + 1))
								Expect(fIdx.Count()).To(Equal(1))

								By("Co-writing the index and data channels")
								w = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Channels: []cesium.ChannelKey{basic1, basic1Index},
									Clock:    basic1Index,
									Start:    14 * telem.SecondTS,
								}))
								f := mustWrite(ctx, w, telem.MultiFrame(
									[]cesium.ChannelKey{basic1, basic1Index},
									[]telem.Series{
										telem.NewSeriesV[int64](1, 2),
										telem.NewSeriesSecondsTSV(14, 15),
									},
								))
								Expect(f.Count()).To(Equal(2))
								basic1Alignment := SeriesAt(f, 0).Alignment
								basicIndex1Alignment := SeriesAt(f, 1).Alignment
								Expect(basicIndex1Alignment).To(Equal(basic1Alignment))
								Expect(w.Close(ctx)).To(Succeed())
							},
						)
					})

					DescribeTableSubtree("Index-less Data Write Alignment", func(
						pointerLog bool,
					) {
						var db *cesium.DB
						BeforeEach(
							func(ctx SpecContext) { db = layoutDB(ctx, pointerLog) },
						)
						// alignments returns the alignment and length of each series.
						alignments := func(series []telem.Series) [][2]uint64 {
							out := make([][2]uint64, len(series))
							for i, s := range series {
								out[i] = [2]uint64{uint64(s.Alignment), uint64(s.Len())}
							}
							return out
						}
						// The old layout streams a write without its index in a leading
						// domain, so only the pointer log streams the alignment of a
						// read.
						if pointerLog {
							DescribeTable(
								"Should stream each series of a data-only write with the "+
									"alignment that a read returns",
								func(ctx SpecContext, crossing bool) {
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
									stamps := func(seconds ...telem.TimeStamp) {
										GinkgoHelper()
										w := MustSucceed(
											db.OpenWriter(ctx, cesium.WriterConfig{
												Channels: []cesium.ChannelKey{idx},
												Clock:    idx,
												Start:    seconds[0] * telem.SecondTS,
											}),
										)
										mustWrite(ctx, w, telem.UnaryFrame(
											idx,
											telem.NewSeriesSecondsTSV(seconds...),
										))
										mustCommit(ctx, w)
										Expect(w.Close(ctx)).To(Succeed())
									}
									// A gap of 1.5 steps or more breaks the stretch,
									// so the second session starts a new one.
									if crossing {
										stamps(10, 11)
										stamps(20, 21)
									} else {
										stamps(10, 11, 12, 13)
									}
									w := MustSucceed(
										db.OpenWriter(ctx, cesium.WriterConfig{
											Channels: []cesium.ChannelKey{data},
											Clock:    idx,
											Start:    10 * telem.SecondTS,
										}),
									)
									streamed := mustWrite(ctx, w, telem.UnaryFrame(
										data,
										telem.NewSeriesV[int64](1, 2, 3, 4),
									)).Get(data).Series
									mustCommit(ctx, w)
									Expect(w.Close(ctx)).To(Succeed())
									read := MustSucceed(
										db.Read(ctx, telem.TimeRangeMax, data),
									).Get(data).Series
									Expect(
										alignments(streamed),
									).To(Equal(alignments(read)))
									if crossing {
										Expect(
											streamed,
										).To(HaveLen(2), "one series per run")
									}
								},
								Entry("within one run", false),
								Entry("across the end of a run", true),
							)
						}

						It(
							"Should keep streamed alignment monotonic when a data channel is written without its index",
							func(ctx SpecContext) {
								var (
									idx  = GenerateChannelKey()
									data = GenerateChannelKey()
								)
								By("Creating an index and a data channel")
								createWithIndex(ctx, db, idx, data, telem.Int64T)

								By(
									"Writing the index and data together to seed the index's alignment authority",
								)
								wA := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{idx, data},
										Clock:    idx,
										Start:    10 * telem.SecondTS,
									}),
								)
								fA := mustWrite(ctx, wA, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11),
										telem.NewSeriesV[int64](1, 2),
									},
								))
								mustCommit(ctx, wA)
								Expect(wA.Close(ctx)).To(Succeed())
								Expect(fA.Count()).To(Equal(2))

								By(
									"Writing index-only samples to push the index domain further ahead",
								)
								wB := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{idx},
										Clock:    idx,
										Start:    20 * telem.SecondTS,
									}),
								)
								fB := mustWrite(ctx, wB, telem.MultiFrame(
									[]cesium.ChannelKey{idx},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(20, 21, 22, 23),
									},
								))
								mustCommit(ctx, wB)
								Expect(wB.Close(ctx)).To(Succeed())
								idxDomain := fB.Get(idx).Series[0].Alignment

								By("Writing the data channel alone, without its index")
								wC := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{data},
										Clock:    idx,
										Start:    20 * telem.SecondTS,
									}),
								)
								fC := mustWrite(ctx, wC, telem.MultiFrame(
									[]cesium.ChannelKey{data},
									[]telem.Series{telem.NewSeriesV[int64](5, 6)},
								))
								dataDomain := fC.Get(data).Series[0].Alignment

								if pointerLog {
									Expect(dataDomain).To(Equal(idxDomain),
										"data written without its index takes the "+
											"alignment of the stamp at its start")
								} else {
									Expect(
										dataDomain.DomainIndex(),
									).To(BeNumerically(">", idxDomain.DomainIndex()),
										"a data channel written without its index must draw a domain from the "+
											"index's authority, not regress onto its own counter")
								}
								Expect(wC.Close(ctx)).To(Succeed())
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
								createWithIndex(ctx, db, idx, data, telem.Int64T)

								By("Seeding the index and data channels together")
								wSeed := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{idx, data},
										Clock:    idx,
										Start:    10 * telem.SecondTS,
									}),
								)
								fSeed := mustWrite(ctx, wSeed, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11),
										telem.NewSeriesV[int64](1, 2),
									},
								))
								mustCommit(ctx, wSeed)
								Expect(wSeed.Close(ctx)).To(Succeed())
								Expect(
									fSeed.Get(data).Series[0],
								).To(MatchSeriesDataV[int64](1, 2))

								By("Extending the index to cover the index-less writes")
								wIdx := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{idx},
										Clock:    idx,
										Start:    12 * telem.SecondTS,
									}),
								)
								mustWrite(ctx, wIdx, telem.MultiFrame(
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
								))
								mustCommit(ctx, wIdx)
								Expect(wIdx.Close(ctx)).To(Succeed())

								By(
									"Running repeated index-less sessions on the data channel",
								)
								var lastRogue telem.Alignment
								for i := range 4 {
									wR := MustSucceed(
										db.OpenWriter(ctx, cesium.WriterConfig{
											Channels: []cesium.ChannelKey{data},
											Clock:    idx,
											Start: telem.TimeStamp(
												13+i,
											) * telem.SecondTS,
										}),
									)
									f := mustWrite(ctx, wR, telem.MultiFrame(
										[]cesium.ChannelKey{data},
										[]telem.Series{telem.NewSeriesV(int64(i))},
									))
									a := f.Get(data).Series[0].Alignment
									Expect(a).To(BeNumerically(">", lastRogue),
										"each index-less session must stream above the previous one")
									lastRogue = a
									Expect(wR.Close(ctx)).To(Succeed())
								}

								By("Resuming index and data co-writes")
								wF := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{idx, data},
										Clock:    idx,
										Start:    30 * telem.SecondTS,
									}),
								)
								fF := mustWrite(ctx, wF, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(30, 31),
										telem.NewSeriesV[int64](9, 10),
									},
								))
								Expect(
									fF.Get(data).Series[0].Alignment,
								).To(BeNumerically(">", lastRogue),
									"a co-write resumed after index-less sessions must stay above their alignments")
								Expect(wF.Close(ctx)).To(Succeed())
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
								createWithIndex(ctx, db, idx, data, telem.Int64T)

								By("Co-writing the index and data channels")
								wA := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{idx, data},
										Clock:    idx,
										Start:    10 * telem.SecondTS,
									}),
								)
								fA := mustWrite(ctx, wA, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11, 12),
										telem.NewSeriesV[int64](1, 2, 3),
									},
								))
								seed := fA.Get(data).Series[0].Alignment
								mustCommit(ctx, wA)
								Expect(wA.Close(ctx)).To(Succeed())

								By("Extending the index")
								wIdx := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{idx},
										Clock:    idx,
										Start:    13 * telem.SecondTS,
									}),
								)
								mustWrite(ctx, wIdx, telem.MultiFrame(
									[]cesium.ChannelKey{idx},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(13, 14, 15),
									},
								))
								mustCommit(ctx, wIdx)
								Expect(wIdx.Close(ctx)).To(Succeed())

								By("Writing the data channel without its index")
								wR := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{data},
										Clock:    idx,
										Start:    13 * telem.SecondTS,
									}),
								)
								fR := mustWrite(ctx, wR, telem.MultiFrame(
									[]cesium.ChannelKey{data},
									[]telem.Series{telem.NewSeriesV[int64](4)},
								))
								Expect(
									fR.Get(data).Series[0].Alignment,
								).To(BeNumerically(">", seed),
									"an index-less session must stream above the channel's previous alignment")
								Expect(wR.Close(ctx)).To(Succeed())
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
								createWithIndex(ctx, db, idx, data, telem.Int64T)

								By(
									"Writing the data channel first, before any index data exists",
								)
								wR := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{data},
										Clock:    idx,
										Start:    10 * telem.SecondTS,
									}),
								)
								fR := mustWrite(ctx, wR, telem.MultiFrame(
									[]cesium.ChannelKey{data},
									[]telem.Series{telem.NewSeriesV[int64](1)},
								))
								first := fR.Get(data).Series[0].Alignment
								Expect(wR.Close(ctx)).To(Succeed())

								By("Co-writing the index and data channels afterward")
								wF := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{idx, data},
										Clock:    idx,
										Start:    20 * telem.SecondTS,
									}),
								)
								fF := mustWrite(ctx, wF, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(20, 21),
										telem.NewSeriesV[int64](2, 3),
									},
								))
								later := fF.Get(data).Series[0].Alignment
								if pointerLog {
									Expect(first.DomainIndex()).To(
										BeNumerically(">=", telem.LeadingDomain),
										"data with no stored stamp takes a number of data "+
											"that is not stored",
									)
									Expect(later.DomainIndex()).To(
										BeNumerically("<", telem.LeadingDomain),
										"the co-write takes a stored number",
									)
								} else {
									Expect(later).To(BeNumerically(">", first),
										"a co-write after a virgin index-less session must stream above it")
								}
								Expect(wF.Close(ctx)).To(Succeed())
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

								By("Co-writing the index and both data channels")
								wSeed := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{idx, d1, d2},
										Clock:    idx,
										Start:    10 * telem.SecondTS,
									}),
								)
								fS := mustWrite(ctx, wSeed, telem.MultiFrame(
									[]cesium.ChannelKey{idx, d1, d2},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11),
										telem.NewSeriesV[int64](1, 2),
										telem.NewSeriesV[int64](1, 2),
									},
								))
								seed1 := fS.Get(d1).Series[0].Alignment
								seed2 := fS.Get(d2).Series[0].Alignment
								mustCommit(ctx, wSeed)
								Expect(wSeed.Close(ctx)).To(Succeed())

								By("Extending the index")
								wIdx := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{idx},
										Clock:    idx,
										Start:    12 * telem.SecondTS,
									}),
								)
								mustWrite(ctx, wIdx, telem.MultiFrame(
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
								))
								mustCommit(ctx, wIdx)
								Expect(wIdx.Close(ctx)).To(Succeed())

								By("Writing both data channels without the index")
								w1 := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{d1, d2},
										Clock:    idx,
										Start:    13 * telem.SecondTS,
									}),
								)
								f1 := mustWrite(ctx, w1, telem.MultiFrame(
									[]cesium.ChannelKey{d1, d2},
									[]telem.Series{
										telem.NewSeriesV[int64](3),
										telem.NewSeriesV[int64](3),
									},
								))
								a1 := f1.Get(d1).Series[0].Alignment
								b1 := f1.Get(d2).Series[0].Alignment
								Expect(a1).To(Equal(b1),
									"sibling data channels in one index-less writer must share a domain")
								Expect(a1).To(BeNumerically(">", seed1))
								Expect(b1).To(BeNumerically(">", seed2))
								Expect(w1.Close(ctx)).To(Succeed())

								By("Writing them again in a second index-less session")
								w2 := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{d1, d2},
										Clock:    idx,
										Start:    15 * telem.SecondTS,
									}),
								)
								f2 := mustWrite(ctx, w2, telem.MultiFrame(
									[]cesium.ChannelKey{d1, d2},
									[]telem.Series{
										telem.NewSeriesV[int64](4),
										telem.NewSeriesV[int64](4),
									},
								))
								a2 := f2.Get(d1).Series[0].Alignment
								b2 := f2.Get(d2).Series[0].Alignment
								Expect(a2).To(Equal(b2))
								Expect(a2).To(BeNumerically(">", a1),
									"a later index-less session must stream above the previous one")
								Expect(w2.Close(ctx)).To(Succeed())
							},
						)

						It(
							"Should align a co-written index and data channel while an index-less writer holds the data channel open",
							func(ctx SpecContext) {
								var (
									idx  = GenerateChannelKey()
									data = GenerateChannelKey()
								)
								createWithIndex(ctx, db, idx, data, telem.Int64T)

								By(
									"Opening an index-less writer on the data channel and leaving it open",
								)
								wData := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{data},
										Clock:    idx,
										Start:    10 * telem.SecondTS,
									}),
								)
								defer func() { Expect(wData.Close(ctx)).To(Succeed()) }()

								By(
									"Opening a co-writer over both channels, which joins the data channel's region",
								)
								both := cesium.WriterConfig{
									Channels: []cesium.ChannelKey{idx, data},
									Clock:    idx,
									Start:    10 * telem.SecondTS,
								}
								if pointerLog {
									Expect(
										db.OpenWriter(ctx, both),
									).Error().
										To(SatisfyAll(
											MatchError(claim.ErrHeld),
											MatchError(ContainSubstring(
												"reaches the claim of another writer",
											)),
										), "the framer, not Cesium, joins a second writer "+
											"to the region")
									return
								}
								wBoth := MustSucceed(db.OpenWriter(ctx, both))
								fr := mustWrite(ctx, wBoth, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11, 12),
										telem.NewSeriesV[int64](1, 2, 3),
									},
								))
								mustCommit(ctx, wBoth)

								Expect(fr.Get(idx).Series[0].Alignment).
									To(Equal(fr.Get(data).Series[0].Alignment),
										"an index and the data written alongside it must share an alignment "+
											"even when another writer opened the data channel's claim")
								Expect(wBoth.Close(ctx)).To(Succeed())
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
										IsIndex:  true,
										DataType: telem.TimestampT,
									},
									cesium.Channel{
										Key:      d0,
										Index:    idx,
										DataType: telem.Int64T,
									},
									cesium.Channel{
										Key:      d1,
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
											Clock: idx,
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
											mustWrite(ctx, w, telem.MultiFrame(
												[]cesium.ChannelKey{idx, d0, d1},
												[]telem.Series{
													telem.NewSeriesV(stamps...),
													telem.NewSeriesV(ints...),
													telem.NewSeriesV(floats...),
												},
											)),
										)
									}
									mustCommit(ctx, w)
									Expect(w.Close(ctx)).To(Succeed())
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
										IsIndex:  true,
										DataType: telem.TimestampT,
									},
									cesium.Channel{
										Key:      d0,
										Index:    idx,
										DataType: telem.Int64T,
									},
									cesium.Channel{
										Key:      d1,
										Index:    idx,
										DataType: telem.Int64T,
									},
								)).To(Succeed())

								o := newAlignmentObserver()

								By(
									"Opening two groups that share one index and its claim",
								)
								wA := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{idx, d0},
										Clock:    idx,
										Start:    10 * telem.SecondTS,
									}),
								)
								second := cesium.WriterConfig{
									Channels: []cesium.ChannelKey{idx, d1},
									Clock:    idx,
									Start:    10 * telem.SecondTS,
								}
								if pointerLog {
									Expect(
										db.OpenWriter(ctx, second),
									).Error().
										To(SatisfyAll(
											MatchError(claim.ErrHeld),
											MatchError(ContainSubstring(
												"reaches the claim of another writer",
											)),
										), "the framer keeps one Cesium writer per clock")
									Expect(wA.Close(ctx)).To(Succeed())
									return
								}
								wB := MustSucceed(db.OpenWriter(ctx, second))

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
									return mustWrite(ctx, w, telem.MultiFrame(
										[]cesium.ChannelKey{idx, data},
										[]telem.Series{
											telem.NewSeriesV(stamps...),
											telem.NewSeriesV(ints...),
										},
									))
								}

								By(
									"Advancing the index under the second group",
								)
								o.observe(write(wB, d1, 3))
								o.observe(write(wB, d1, 4))
								mustCommit(ctx, wB)
								Expect(wB.Close(ctx)).To(Succeed())

								By(
									"Writing the same index region from the first group",
								)
								o.observe(write(wA, d0, 2))
								mustCommit(ctx, wA)
								Expect(wA.Close(ctx)).To(Succeed())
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
										IsIndex:  true,
										DataType: telem.TimestampT,
									},
									cesium.Channel{
										Key:      d0,
										Index:    idx,
										DataType: telem.Int64T,
									},
									cesium.Channel{
										Key:      d1,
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
										Clock:    idx,
										Start:    10 * telem.SecondTS,
									}),
								)
								wData := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{d1},
										Clock:    idx,
										Start:    10 * telem.SecondTS,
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
										idxFrames[i] = mustWrite(
											ctx,
											wIdx,
											telem.MultiFrame(
												[]cesium.ChannelKey{idx, d0},
												[]telem.Series{
													telem.NewSeriesV(ts),
													telem.NewSeriesV(int64(i)),
												},
											),
										)
										mustCommit(ctx, wIdx)
									}
								}()
								go func() {
									defer GinkgoRecover()
									defer wg.Done()
									for i := range writes {
										dataFrames[i] = mustWrite(
											ctx,
											wData,
											telem.MultiFrame(
												[]cesium.ChannelKey{d1},
												[]telem.Series{
													telem.NewSeriesV(int64(i)),
												},
											),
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
								Expect(wData.Close(ctx)).To(Succeed())
								mustCommit(ctx, wIdx)
								Expect(wIdx.Close(ctx)).To(Succeed())
							},
						)

						It(
							"Should store none of the samples that join an advanced region "+
								"where the index does not stamp them, and report it once",
							func(ctx SpecContext) {
								var (
									idx     = GenerateChannelKey()
									data    = GenerateChannelKey()
									reports = make(chan error, 4)
								)
								opts := []cesium.Option{cesium.WithErrorHandler(
									func(err error) { reports <- err },
								)}
								dir := "advanced"
								if pointerLog {
									dir = "advanced-pointer-log"
									opts = append(opts, cesium.WithPointerLog())
								}
								adb := mustOpenDBOnFS(
									ctx,
									MustSucceed(fs.Sub(dir)),
									opts...,
								)
								createWithIndex(ctx, adb, idx, data, telem.Int64T)

								By(
									"Filling the index and the data channel from a co-writer",
								)
								wBoth := MustSucceed(
									adb.OpenWriter(ctx, cesium.WriterConfig{
										Channels: []cesium.ChannelKey{idx, data},
										Clock:    idx,
										Start:    10 * telem.SecondTS,
									}),
								)
								mustWrite(ctx, wBoth, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14),
										telem.NewSeriesV[int64](1, 2, 3, 4, 5),
									},
								))
								mustCommit(ctx, wBoth)

								By(
									"Joining the data channel's advanced region from a later start",
								)
								join := cesium.WriterConfig{
									Channels: []cesium.ChannelKey{data},
									Clock:    idx,
									Start:    13 * telem.SecondTS,
								}
								if pointerLog {
									Expect(
										adb.OpenWriter(ctx, join),
									).Error().
										To(SatisfyAll(
											MatchError(validate.ErrValidation),
											MatchError(
												ContainSubstring(
													"inside its stored data",
												),
											),
										), "the framer, not Cesium, joins a second writer "+
											"to the region")
									Expect(wBoth.Close(ctx)).To(Succeed())
									return
								}
								wData := MustSucceed(adb.OpenWriter(ctx, join))
								dataFrame := func(values ...int64) cesium.Frame {
									return telem.MultiFrame(
										[]cesium.ChannelKey{data},
										[]telem.Series{telem.NewSeriesV(values...)},
									)
								}
								mustWrite(ctx, wData, dataFrame(6, 7))

								By(
									"Committing none of the samples of the writer, with one report",
								)
								MustSucceed2(wData.Commit(ctx, nil))
								MustSucceed2(wData.Write(ctx, dataFrame(8), nil))
								MustSucceed2(wData.Commit(ctx, nil))
								Expect(wData.Close(ctx)).To(Succeed())
								Expect(wBoth.Close(ctx)).To(Succeed())
								Expect(
									reports,
								).To(Receive(MatchError(index.ErrDiscontinuous)))
								Expect(reports).ToNot(Receive())

								By("Reading the data of the co-writer at its stamps")
								read := func(tr telem.TimeRange) []int64 {
									GinkgoHelper()
									var out []int64
									fr := MustSucceed(adb.Read(ctx, tr, data))
									for _, s := range fr.Get(data).Series {
										out = append(out, s.Unmarshal[int64]()...)
									}
									return out
								}
								Expect(
									read(telem.TimeRangeMax),
								).To(Equal([]int64{1, 2, 3, 4, 5}))
								Expect(read(telem.NewRangeSeconds(13, 15))).
									To(Equal([]int64{4, 5}))
							},
						)
						It(
							"Should resolve a commit end from its own samples when joining a "+
								"region at the stamps of its start",
							func(ctx SpecContext) {
								var (
									idx  = GenerateChannelKey()
									data = GenerateChannelKey()
								)
								createWithIndex(ctx, db, idx, data, telem.Int64T)
								open := func(
									key cesium.ChannelKey,
									start telem.TimeStamp,
								) *cesium.Writer {
									return MustSucceed(
										db.OpenWriter(ctx, cesium.WriterConfig{
											Channels: []cesium.ChannelKey{key},
											Clock:    idx,
											Start:    start * telem.SecondTS,
										}),
									)
								}
								dataFrame := func(values ...int64) cesium.Frame {
									return telem.UnaryFrame(
										data,
										telem.NewSeriesV(values...),
									)
								}
								wIdx := open(idx, 10)
								mustWrite(ctx, wIdx, telem.UnaryFrame(
									idx,
									telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
								))
								Expect(
									mustCommit(ctx, wIdx),
								).To(Equal(15*telem.SecondTS + 1))
								wFirst := open(data, 10)
								mustWrite(ctx, wFirst, dataFrame(1, 2, 3))
								Expect(
									mustCommit(ctx, wFirst),
								).To(Equal(12*telem.SecondTS + 1))
								if pointerLog {
									Expect(
										db.OpenWriter(ctx, cesium.WriterConfig{
											Channels: []cesium.ChannelKey{data},
											Clock:    idx,
											Start:    13 * telem.SecondTS,
										}),
									).Error().
										To(SatisfyAll(
											MatchError(claim.ErrHeld),
											MatchError(ContainSubstring(
												"reaches the claim of another writer",
											)),
										), "the framer, not Cesium, joins a second writer "+
											"to the region")
									Expect(wIdx.Close(ctx)).To(Succeed())
									Expect(wFirst.Close(ctx)).To(Succeed())
									return
								}
								wData := open(data, 13)
								mustWrite(ctx, wData, dataFrame(6, 7))
								Expect(
									mustCommit(ctx, wData),
								).To(Equal(14*telem.SecondTS + 1))
								Expect(wData.Close(ctx)).To(Succeed())
								Expect(wFirst.Close(ctx)).To(Succeed())
								Expect(wIdx.Close(ctx)).To(Succeed())
								fr := MustSucceed(
									db.Read(ctx, telem.NewRangeSeconds(13, 15), data),
								)
								Expect(fr.Get(data).Series).To(HaveLen(1))
								Expect(fr.Get(data).Series[0].Unmarshal[int64]()).
									To(Equal([]int64{6, 7}))
							},
						)
					}, Entry("old layout", false), Entry("pointer log", true))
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
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Key:      basic1,
								Index:    basicIdx1,
								DataType: telem.Int64T,
							},
							cesium.Channel{
								Key:      basicIdx2,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Key:      basic2,
								Index:    basicIdx2,
								DataType: telem.Int64T,
							},
						)).To(Succeed())

						open := func(idx, data cesium.ChannelKey) *cesium.Writer {
							return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{data, idx},
								Clock:    idx,
								Start:    10 * telem.SecondTS,
							}))
						}
						w1, w2 := open(basicIdx1, basic1), open(basicIdx2, basic2)

						By("Writing data to the first index")
						mustWrite(ctx, w1, telem.MultiFrame(
							[]cesium.ChannelKey{basicIdx1, basic1},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11, 12, 13),
								telem.NewSeriesV[int64](1, 2, 3, 4),
							},
						))

						By("Writing more data to the second index")
						mustWrite(ctx, w2, telem.MultiFrame(
							[]cesium.ChannelKey{basicIdx2, basic2},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14),
								telem.NewSeriesV[int64](1, 2, 3, 4, 5),
							},
						))
						Expect(mustCommit(ctx, w1)).To(Equal(13*telem.SecondTS + 1))
						Expect(mustCommit(ctx, w2)).To(Equal(14*telem.SecondTS + 1))
						Expect(w1.Close(ctx)).To(Succeed())
						Expect(w2.Close(ctx)).To(Succeed())
					})
				})

				Context("Index and Data", func() {
					It("Should write properly", func(ctx SpecContext) {
						var (
							index1 = GenerateChannelKey()
							data1  = GenerateChannelKey()
						)
						By("Creating a channel")
						createWithIndex(ctx, db, index1, data1, telem.Int64T)
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{index1, data1},
							Clock:    index1,
							Start:    10 * telem.SecondTS,
						}))

						By("Writing data")
						mustWrite(ctx, w, telem.MultiFrame(
							[]cesium.ChannelKey{index1, data1},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11, 13),
								telem.NewSeriesV[int64](10, 11, 13),
							},
						))
						end := mustCommit(ctx, w)
						Expect(end).To(Equal(13*telem.SecondTS + +1*telem.NanosecondTS))

						mustWrite(ctx, w, telem.MultiFrame(
							[]cesium.ChannelKey{index1, data1},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(17),
								telem.NewSeriesV[int64](17),
							},
						))
						end = mustCommit(ctx, w)
						Expect(end).To(Equal(17*telem.SecondTS + 1))
						Expect(w.Close(ctx)).To(Succeed())

						By("Checking that the data is correct")
						f := MustSucceed(
							db.Read(ctx, telem.TimeRangeMax, index1, data1),
						)
						Expect(
							SeriesAt(f, 0).Data,
						).To(Equal(telem.NewSeriesSecondsTSV(10, 11, 13, 17).Data))
						Expect(
							SeriesAt(f, 1).Data,
						).To(Equal(telem.NewSeriesV[int64](10, 11, 13, 17).Data))
					})
					It("Should not write an empty frame", func(ctx SpecContext) {
						var (
							idx  = GenerateChannelKey()
							data = GenerateChannelKey()
						)
						By("Creating a channel")
						createWithIndex(ctx, db, idx, data, telem.Int64T)
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{idx, data},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
						}))

						By("Writing data")
						mustWrite(ctx, w, telem.MultiFrame(
							[]cesium.ChannelKey{idx, data},
							[]telem.Series{
								{DataType: "int64"},
								{DataType: "int64"},
							},
						))
						end := mustCommit(ctx, w)
						Expect(end).To(Equal(10 * telem.SecondTS))

						Expect(w.Close(ctx)).To(Succeed())
					})

					// expectData expects the samples 1, 2, and 3 of data in one series.
					expectData := func(ctx SpecContext, data cesium.ChannelKey) {
						GinkgoHelper()
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
						Expect(f.Get(data).Series).To(HaveLen(1))
						Expect(SeriesAt(f, 0).Data).To(
							Equal(telem.NewSeriesV[int64](1, 2, 3).Data),
						)
					}
					// expectNoData expects no stored samples of data.
					expectNoData := func(ctx SpecContext, data cesium.ChannelKey) {
						GinkgoHelper()
						Expect(MustSucceed(
							db.Read(ctx, telem.TimeRangeMax, data),
						).Get(data).Series).To(BeEmpty())
					}
					// expectStored expects values in one series of data that ends at
					// end.
					expectStored := func(
						ctx SpecContext,
						data cesium.ChannelKey,
						end telem.TimeStamp,
						values ...int64,
					) {
						GinkgoHelper()
						series := MustSucceed(
							db.Read(ctx, telem.TimeRangeMax, data),
						).Get(data).Series
						Expect(series).To(HaveLen(1))
						Expect(series[0]).To(MatchSeriesDataV(values...))
						Expect(series[0].TimeRange.End).To(Equal(end))
					}
					// openBehindClock opens a writer of an index and a writer of its
					// data alone at 10s, and writes the stamps 10s to 12s and the
					// samples 1 to 3 with no commit of the index.
					openBehindClock := func(
						ctx SpecContext,
						autoCommit bool,
					) (data cesium.ChannelKey, iw, dw *cesium.Writer) {
						GinkgoHelper()
						idx := GenerateChannelKey()
						data = GenerateChannelKey()
						createWithIndex(ctx, db, idx, data, telem.Int64T)
						iw = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{idx},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
						}))
						dw = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels:         []cesium.ChannelKey{data},
							Clock:            idx,
							Start:            10 * telem.SecondTS,
							EnableAutoCommit: new(autoCommit),
						}))
						mustWrite(ctx, iw, telem.MultiFrame(
							[]cesium.ChannelKey{idx},
							[]telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12)},
						))
						mustWrite(ctx, dw, telem.MultiFrame(
							[]cesium.ChannelKey{data},
							[]telem.Series{telem.NewSeriesV[int64](1, 2, 3)},
						))
						return data, iw, dw
					}

					// openTriple creates an index and two of its data channels a and b,
					// and opens a writer of the index and a writer of a and b at 10 s.
					openTriple := func(ctx SpecContext) (
						idx, a, b cesium.ChannelKey,
						iw, dw *cesium.Writer,
					) {
						GinkgoHelper()
						idx = GenerateChannelKey()
						a, b = GenerateChannelKey(), GenerateChannelKey()
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      idx,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{Key: a, Index: idx, DataType: telem.Int64T},
							cesium.Channel{Key: b, Index: idx, DataType: telem.Int64T},
						)).To(Succeed())
						iw = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{idx},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
						}))
						dw = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{a, b},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
						}))
						return idx, a, b, iw, dw
					}
					mustStamp := func(
						ctx SpecContext,
						iw *cesium.Writer,
						idx cesium.ChannelKey,
						seconds ...telem.TimeStamp,
					) {
						GinkgoHelper()
						mustWrite(ctx, iw, telem.UnaryFrame(
							idx,
							telem.NewSeriesSecondsTSV(seconds...),
						))
					}
					// mustSkipB writes v to a and b with a skip of b.
					mustSkipB := func(
						ctx SpecContext,
						dw *cesium.Writer,
						a, b cesium.ChannelKey,
						v int64,
					) {
						GinkgoHelper()
						fr := telem.MultiFrame(
							[]cesium.ChannelKey{a, b},
							[]telem.Series{telem.NewSeriesV(v), telem.NewSeriesV(v)},
						)
						_, skipped := MustSucceed2(
							dw.Write(ctx, fr, set.New(b).Contains),
						)
						Expect(skipped).To(BeTrue())
					}
					// openPairBehindClock opens a writer of an index that writes the
					// stamps 10s to 13s with no commit, and a writer of two of its data
					// channels, a and b, that each hold the samples 1 to 3.
					openPairBehindClock := func(
						ctx SpecContext,
					) (a, b cesium.ChannelKey, iw, dw *cesium.Writer) {
						GinkgoHelper()
						idx := GenerateChannelKey()
						a, b = GenerateChannelKey(), GenerateChannelKey()
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      idx,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{Key: a, Index: idx, DataType: telem.Int64T},
							cesium.Channel{Key: b, Index: idx, DataType: telem.Int64T},
						)).To(Succeed())
						iw = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{idx},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
						}))
						dw = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{a, b},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
						}))
						mustWrite(ctx, iw, telem.MultiFrame(
							[]cesium.ChannelKey{idx},
							[]telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12, 13)},
						))
						mustWrite(ctx, dw, telem.MultiFrame(
							[]cesium.ChannelKey{a, b},
							[]telem.Series{
								telem.NewSeriesV[int64](1, 2, 3),
								telem.NewSeriesV[int64](1, 2, 3),
							},
						))
						return a, b, iw, dw
					}

					DescribeTable(
						"Should hold the samples of a commit until the clock commits "+
							"their stamps",
						func(ctx SpecContext, committed int, later bool) {
							var (
								idx     = GenerateChannelKey()
								data    = GenerateChannelKey()
								seconds = []telem.TimeStamp{10, 11, 12}
							)
							createWithIndex(ctx, db, idx, data, telem.Int64T)
							if later {
								Expect(
									write(ctx, db, 20*telem.SecondTS, telem.MultiFrame(
										[]cesium.ChannelKey{idx},
										[]telem.Series{
											telem.NewSeriesSecondsTSV(20, 21),
										},
									)),
								).To(Succeed())
							}
							iw := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{idx},
								Clock:    idx,
								Start:    10 * telem.SecondTS,
							}))
							dw := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{data},
								Clock:    idx,
								Start:    10 * telem.SecondTS,
							}))
							if committed > 0 {
								mustWrite(ctx, iw, telem.MultiFrame(
									[]cesium.ChannelKey{idx},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(
											slices.Clone(seconds[:committed])...,
										),
									},
								))
								Expect(mustCommit(ctx, iw)).To(
									Equal(seconds[committed-1]*telem.SecondTS + 1),
								)
							}
							mustWrite(ctx, iw, telem.MultiFrame(
								[]cesium.ChannelKey{idx},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(
										slices.Clone(seconds[committed:])...,
									),
								},
							))
							mustWrite(ctx, dw, telem.MultiFrame(
								[]cesium.ChannelKey{data},
								[]telem.Series{telem.NewSeriesV[int64](1, 2, 3)},
							))
							if committed == 0 {
								Expect(
									mustCommit(ctx, dw),
								).To(Equal(10 * telem.SecondTS))
								expectNoData(ctx, data)
							} else {
								end := seconds[committed-1]*telem.SecondTS + 1
								Expect(mustCommit(ctx, dw)).To(Equal(end))
								expectStored(ctx, data, end, 1, 2)
							}

							Expect(mustCommit(ctx, iw)).To(Equal(12*telem.SecondTS + 1))
							Expect(mustCommit(ctx, dw)).To(Equal(12*telem.SecondTS + 1))
							Expect(dw.Close(ctx)).To(Succeed())
							Expect(iw.Close(ctx)).To(Succeed())
							expectData(ctx, data)
						},
						Entry("when the clock has committed no stamps", 0, false),
						Entry(
							"when the clock has committed only some stamps",
							2,
							false,
						),
						Entry(
							"when a later domain follows the committed stamps",
							2,
							true,
						),
					)

					It(
						"Should commit a held commit at Close once the clock stamps it",
						func(
							ctx SpecContext,
						) {
							data, iw, dw := openBehindClock(ctx, false)
							Expect(mustCommit(ctx, dw)).To(Equal(10 * telem.SecondTS))
							Expect(mustCommit(ctx, iw)).To(Equal(12*telem.SecondTS + 1))
							Expect(dw.Close(ctx)).To(Succeed())
							Expect(iw.Close(ctx)).To(Succeed())
							expectData(ctx, data)
						},
					)

					It(
						"Should keep a held commit through EndDomain",
						func(ctx SpecContext) {
							data, iw, dw := openBehindClock(ctx, false)
							Expect(mustCommit(ctx, dw)).To(Equal(10 * telem.SecondTS))
							Expect(dw.EndDomain(ctx, nil)).To(BeFalse())
							Expect(mustCommit(ctx, iw)).To(Equal(12*telem.SecondTS + 1))
							Expect(mustCommit(ctx, dw)).To(Equal(12*telem.SecondTS + 1))
							Expect(dw.Close(ctx)).To(Succeed())
							Expect(iw.Close(ctx)).To(Succeed())
							expectData(ctx, data)
						},
					)

					It("Should hold an auto-commit until the clock stamps it", func(
						ctx SpecContext,
					) {
						data, iw, dw := openBehindClock(ctx, true)
						expectNoData(ctx, data)
						Expect(mustCommit(ctx, iw)).To(Equal(12*telem.SecondTS + 1))
						Expect(mustCommit(ctx, dw)).To(Equal(12*telem.SecondTS + 1))
						Expect(dw.Close(ctx)).To(Succeed())
						Expect(iw.Close(ctx)).To(Succeed())
						expectData(ctx, data)
					})

					// layoutReports returns the database of a layout and the channel
					// that receives the errors that a pointer log database reports.
					layoutReports := func(
						ctx SpecContext,
						pointerLog bool,
					) (*cesium.DB, chan error) {
						GinkgoHelper()
						reports := make(chan error, 64)
						return layoutDB(
							ctx,
							pointerLog,
							cesium.WithErrorHandler(func(err error) { reports <- err }),
						), reports
					}

					DescribeTable(
						"Should hold a one-sample commit until the clock stamps it",
						func(ctx SpecContext, pointerLog bool) {
							db, reports := layoutReports(ctx, pointerLog)
							idx, data := GenerateChannelKey(), GenerateChannelKey()
							createWithIndex(ctx, db, idx, data, telem.Int64T)
							dw := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{data},
								Clock:    idx,
								Start:    10 * telem.SecondTS,
							}))
							mustWrite(ctx, dw, telem.MultiFrame(
								[]cesium.ChannelKey{data},
								[]telem.Series{telem.NewSeriesV[int64](1)},
							))
							Expect(mustCommit(ctx, dw)).To(Equal(10 * telem.SecondTS))
							Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{idx},
								[]telem.Series{telem.NewSeriesSecondsTSV(10)},
							))).To(Succeed())
							stored := func() []telem.Series {
								GinkgoHelper()
								return MustSucceed(
									db.Read(ctx, telem.TimeRangeMax, data),
								).Get(data).Series
							}
							// With no writer of the clock at the write, the pointer log
							// places the sample at no stamp, and never stores it.
							if pointerLog {
								Expect(
									mustCommit(ctx, dw),
								).To(Equal(10 * telem.SecondTS))
								Expect(dw.Close(ctx)).To(Succeed())
								Expect(reports).To(Receive(SatisfyAll(
									MatchError(index.ErrDiscontinuous),
									MatchError(
										ContainSubstring("dropped 1 of the samples"),
									),
								)))
								Expect(reports).ToNot(Receive())
								Expect(stored()).To(BeEmpty())
								return
							}
							Expect(mustCommit(ctx, dw)).To(Equal(10*telem.SecondTS + 1))
							Expect(dw.Close(ctx)).To(Succeed())
							Expect(stored()).To(ConsistOf(MatchSeriesDataV[int64](1)))
						},
						Entry("old layout", false),
						Entry("pointer log", true),
					)

					DescribeTable(
						"Should hold a one-sample commit until an open writer of the "+
							"clock stamps it",
						func(ctx SpecContext, pointerLog bool) {
							db, reports := layoutReports(ctx, pointerLog)
							idx, data := GenerateChannelKey(), GenerateChannelKey()
							createWithIndex(ctx, db, idx, data, telem.Int64T)
							iw := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{idx},
								Clock:    idx,
								Start:    9 * telem.SecondTS,
							}))
							stamp := func(seconds telem.TimeStamp) {
								GinkgoHelper()
								mustWrite(ctx, iw, telem.MultiFrame(
									[]cesium.ChannelKey{idx},
									[]telem.Series{telem.NewSeriesSecondsTSV(seconds)},
								))
								Expect(mustCommit(ctx, iw)).
									To(Equal(seconds*telem.SecondTS + 1))
							}
							stamp(9)
							dw := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{data},
								Clock:    idx,
								Start:    10 * telem.SecondTS,
							}))
							written := mustWrite(ctx, dw, telem.MultiFrame(
								[]cesium.ChannelKey{data},
								[]telem.Series{telem.NewSeriesV[int64](1)},
							)).Get(data).Series[0]
							Expect(mustCommit(ctx, dw)).To(Equal(10 * telem.SecondTS))
							stamp(10)
							Expect(mustCommit(ctx, dw)).To(Equal(10*telem.SecondTS + 1))
							Expect(iw.Close(ctx)).To(Succeed())
							Expect(dw.Close(ctx)).To(Succeed())
							Expect(reports).ToNot(Receive())
							stored := MustSucceed(
								db.Read(ctx, telem.TimeRangeMax, data),
							).Get(data).Series
							Expect(stored).To(ConsistOf(MatchSeriesDataV[int64](1)))
							// The old layout streams in a coordinate system of its own,
							// apart from the alignments that it stores.
							if pointerLog {
								Expect(stored[0].Alignment).To(Equal(written.Alignment))
							}
						},
						Entry("old layout", false),
						Entry("pointer log", true),
					)

					It(
						"Should store the held samples at the second commit after a "+
							"write that skips every channel",
						func(ctx SpecContext) {
							data, iw, dw := openBehindClock(ctx, false)
							Expect(mustCommit(ctx, dw)).To(Equal(10 * telem.SecondTS))
							skipAll := func(cesium.ChannelKey) bool { return true }
							_, skipped := MustSucceed2(dw.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{data},
								[]telem.Series{telem.NewSeriesV[int64](4)},
							), skipAll))
							Expect(skipped).To(BeTrue())
							Expect(mustCommit(ctx, iw)).To(Equal(12*telem.SecondTS + 1))
							Expect(mustCommit(ctx, dw)).To(Equal(10 * telem.SecondTS))
							Expect(mustCommit(ctx, dw)).To(Equal(12*telem.SecondTS + 1))
							Expect(dw.Close(ctx)).To(Succeed())
							Expect(iw.Close(ctx)).To(Succeed())
							expectData(ctx, data)
						},
					)

					It(
						"Should store at Close the samples that a held commit asked "+
							"for after a write that skips some of its channels",
						func(ctx SpecContext) {
							a, b, iw, dw := openPairBehindClock(ctx)
							Expect(mustCommit(ctx, dw)).To(Equal(10 * telem.SecondTS))
							_, skipped := MustSucceed2(dw.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{a, b},
								[]telem.Series{
									telem.NewSeriesV[int64](4),
									telem.NewSeriesV[int64](4),
								},
							), set.New(b).Contains))
							Expect(skipped).To(BeTrue())
							Expect(mustCommit(ctx, iw)).To(Equal(13*telem.SecondTS + 1))
							Expect(dw.Close(ctx)).To(Succeed())
							Expect(iw.Close(ctx)).To(Succeed())
							expectStored(ctx, a, 12*telem.SecondTS+1, 1, 2, 3)
							expectStored(ctx, b, 12*telem.SecondTS+1, 1, 2, 3)
						},
					)

					DescribeTable(
						"Should store each channel that a held commit skipped when a "+
							"later commit has control",
						func(ctx SpecContext, holdAgain, atClose bool) {
							a, b, iw, dw := openPairBehindClock(ctx)
							lost := set.New(b)
							end, skipped := MustSucceed2(dw.Commit(ctx, lost.Contains))
							Expect(end).To(BeZero())
							Expect(skipped).To(BeTrue())
							if holdAgain {
								end, skipped = MustSucceed2(dw.Commit(ctx, nil))
								Expect(end).To(Equal(10 * telem.SecondTS))
								Expect(skipped).To(BeFalse())
							}
							Expect(mustCommit(ctx, iw)).To(Equal(13*telem.SecondTS + 1))
							if !atClose {
								end, skipped = MustSucceed2(dw.Commit(ctx, nil))
								Expect(end).To(Equal(12*telem.SecondTS + 1))
								Expect(skipped).To(BeFalse())
							}
							Expect(dw.Close(ctx)).To(Succeed())
							Expect(iw.Close(ctx)).To(Succeed())
							expectData(ctx, a)
							expectData(ctx, b)
						},
						Entry("once the clock stamps the samples", false, false),
						Entry("after a second held commit", true, false),
						Entry("at Close after a second held commit", true, true),
					)

					DescribeTable(
						"Should store only the channels that a held commit promised "+
							"while skip holds the others",
						func(ctx SpecContext, commitLater bool) {
							a, b, iw, dw := openPairBehindClock(ctx)
							lost := set.New(b)
							end, skipped := MustSucceed2(dw.Commit(ctx, lost.Contains))
							Expect(end).To(BeZero())
							Expect(skipped).To(BeTrue())
							Expect(mustCommit(ctx, iw)).To(Equal(13*telem.SecondTS + 1))
							if commitLater {
								end, skipped = MustSucceed2(
									dw.Commit(ctx, set.New(a, b).Contains),
								)
								Expect(end).To(BeZero())
								Expect(skipped).To(BeTrue())
							}
							Expect(dw.Close(ctx)).To(Succeed())
							Expect(iw.Close(ctx)).To(Succeed())
							expectData(ctx, a)
							expectNoData(ctx, b)
						},
						Entry("at Close", false),
						Entry("at a later commit", true),
					)

					DescribeTable(
						"Should store at a later commit with control the samples of a "+
							"held commit that skip held",
						func(ctx SpecContext, writeSkipped bool) {
							a, b, iw, dw := openPairBehindClock(ctx)
							lost := set.New(a, b)
							want := telem.NewSeriesV[int64](1, 2, 3)
							end := 12*telem.SecondTS + 1
							if writeSkipped {
								fr := telem.MultiFrame(
									[]cesium.ChannelKey{a, b},
									[]telem.Series{
										telem.NewSeriesV[int64](4),
										telem.NewSeriesV[int64](4),
									},
								)
								_, skipped := MustSucceed2(
									dw.Write(ctx, fr, set.New(b).Contains),
								)
								Expect(skipped).To(BeTrue())
								lost.Remove(b)
								want = telem.NewSeriesV[int64](1, 2, 3, 4)
								end = 13*telem.SecondTS + 1
							}
							_, skipped := MustSucceed2(dw.Commit(ctx, lost.Contains))
							Expect(skipped).To(BeTrue())
							Expect(mustCommit(ctx, iw)).To(Equal(13*telem.SecondTS + 1))
							Expect(mustCommit(ctx, dw)).To(Equal(end))
							Expect(dw.Close(ctx)).To(Succeed())
							Expect(iw.Close(ctx)).To(Succeed())
							Expect(
								SeriesAt(
									MustSucceed(db.Read(ctx, telem.TimeRangeMax, a)),
									0,
								).
									Data,
							).To(Equal(want.Data))
							expectData(ctx, b)
							bEnd := SeriesAt(
								MustSucceed(db.Read(ctx, telem.TimeRangeMax, b)),
								0,
							).
								TimeRange.End
							Expect(bEnd).To(Equal(12*telem.SecondTS + 1))
						},
						Entry("for every channel", false),
						Entry("after a write that skips one channel", true),
					)

					DescribeTable(
						"Should store each channel through the samples that a write "+
							"adds after a held commit",
						func(ctx SpecContext, holdAgain bool) {
							a, b, iw, dw := openPairBehindClock(ctx)
							lost := set.New(b)
							_, skipped := MustSucceed2(dw.Commit(ctx, lost.Contains))
							Expect(skipped).To(BeTrue())
							mustWrite(ctx, dw, telem.MultiFrame(
								[]cesium.ChannelKey{a, b},
								[]telem.Series{
									telem.NewSeriesV[int64](4),
									telem.NewSeriesV[int64](4),
								},
							))
							if holdAgain {
								end := mustCommit(ctx, dw)
								Expect(end).To(Equal(10 * telem.SecondTS))
							}
							Expect(mustCommit(ctx, iw)).To(Equal(13*telem.SecondTS + 1))
							if !holdAgain {
								end := mustCommit(ctx, dw)
								Expect(end).To(Equal(13*telem.SecondTS + 1))
							}
							Expect(dw.Close(ctx)).To(Succeed())
							Expect(iw.Close(ctx)).To(Succeed())
							for _, key := range []cesium.ChannelKey{a, b} {
								f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
								Expect(f.Get(key).Series).To(HaveLen(1))
								Expect(SeriesAt(f, 0)).To(
									MatchSeriesDataV[int64](1, 2, 3, 4),
								)
							}
						},
						Entry("at a later commit", false),
						Entry("at Close after a second held commit", true),
					)

					DescribeTable(
						"Should store the samples that a held commit promised for a "+
							"channel when a later write skips it",
						func(ctx SpecContext, skipLater, stampFirst bool) {
							a, b, iw, dw := openPairBehindClock(ctx)
							stamped := 13*telem.SecondTS + 1
							_, skipped := MustSucceed2(
								dw.Commit(ctx, set.New(b).Contains),
							)
							Expect(skipped).To(BeTrue())
							_, skipped = MustSucceed2(dw.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{a, b},
								[]telem.Series{
									telem.NewSeriesV[int64](4),
									telem.NewSeriesV[int64](4),
								},
							), set.New(a).Contains))
							Expect(skipped).To(BeTrue())
							if stampFirst {
								Expect(mustCommit(ctx, iw)).To(Equal(stamped))
							}
							if skipLater {
								end, skipped := MustSucceed2(
									dw.Commit(ctx, set.New(a).Contains),
								)
								Expect(skipped).To(BeFalse())
								Expect(end).To(Equal(lo.Ternary(
									stampFirst,
									stamped,
									10*telem.SecondTS,
								)))
							}
							if !stampFirst {
								Expect(mustCommit(ctx, iw)).To(Equal(stamped))
							}
							if skipLater && !stampFirst {
								Expect(mustCommit(ctx, dw)).To(Equal(stamped))
							}
							Expect(dw.Close(ctx)).To(Succeed())
							Expect(iw.Close(ctx)).To(Succeed())
							f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, a))
							Expect(f.Get(a).Series).To(HaveLen(1))
							Expect(SeriesAt(f, 0)).To(MatchSeriesDataV[int64](1, 2, 3))
							Expect(SeriesAt(f, 0).TimeRange.End).
								To(Equal(12*telem.SecondTS + 1))
							if !skipLater {
								expectNoData(ctx, b)
								return
							}
							f = MustSucceed(db.Read(ctx, telem.TimeRangeMax, b))
							Expect(f.Get(b).Series).To(HaveLen(1))
							Expect(SeriesAt(f, 0)).
								To(MatchSeriesDataV[int64](1, 2, 3, 4))
						},
						Entry("at Close", false, false),
						Entry(
							"at a later commit that skips the channel while the clock "+
								"lags",
							true,
							false,
						),
						Entry(
							"at a later commit that skips the channel once the clock "+
								"stamps",
							true,
							true,
						),
					)

					DescribeTable(
						"Should store the earlier samples of the channel that a write "+
							"skipped through their own end",
						func(ctx SpecContext, held, commitLater bool) {
							a, b, iw, dw := openPairBehindClock(ctx)
							_, skipped := MustSucceed2(dw.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{a, b},
								[]telem.Series{
									telem.NewSeriesV[int64](4),
									telem.NewSeriesV[int64](4),
								},
							), set.New(b).Contains))
							Expect(skipped).To(BeTrue())
							if held {
								Expect(mustCommit(ctx, dw)).To(
									Equal(10 * telem.SecondTS),
								)
							}
							Expect(mustCommit(ctx, iw)).To(Equal(13*telem.SecondTS + 1))
							if commitLater {
								Expect(mustCommit(ctx, dw)).To(
									Equal(13*telem.SecondTS + 1),
								)
							}
							Expect(dw.Close(ctx)).To(Succeed())
							Expect(iw.Close(ctx)).To(Succeed())
							f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, a))
							Expect(f.Get(a).Series).To(HaveLen(1))
							Expect(SeriesAt(f, 0).Data).To(
								Equal(telem.NewSeriesV[int64](1, 2, 3, 4).Data),
							)
							expectData(ctx, b)
							bEnd := SeriesAt(
								MustSucceed(db.Read(ctx, telem.TimeRangeMax, b)),
								0,
							).
								TimeRange.End
							Expect(bEnd).To(Equal(12*telem.SecondTS + 1))
						},
						Entry("at a prompt commit", false, true),
						Entry("at a later commit after a held commit", true, true),
						Entry("at Close after a held commit", true, false),
					)

					It(
						"Should store at Close a held channel that a held commit "+
							"promised once the clock stamps its own samples, before it "+
							"stamps a later sample of the writer",
						func(ctx SpecContext) {
							idx, a, b, iw, dw := openTriple(ctx)
							mustStamp(ctx, iw, idx, 10, 11, 12)
							mustWrite(ctx, dw, telem.MultiFrame(
								[]cesium.ChannelKey{a, b},
								[]telem.Series{
									telem.NewSeriesV[int64](1, 2, 3),
									telem.NewSeriesV[int64](1, 2, 3),
								},
							))
							mustSkipB(ctx, dw, a, b, 4)
							end, skipped := MustSucceed2(
								dw.Commit(ctx, set.New(a).Contains),
							)
							Expect(skipped).To(BeTrue())
							Expect(end).To(BeZero())
							Expect(mustCommit(ctx, iw)).To(Equal(12*telem.SecondTS + 1))
							Expect(dw.Close(ctx)).To(Succeed())
							Expect(iw.Close(ctx)).To(Succeed())
							expectNoData(ctx, a)
							f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, b))
							Expect(f.Get(b).Series).To(HaveLen(1))
							Expect(SeriesAt(f, 0)).To(MatchSeriesDataV[int64](1, 2, 3))
							Expect(SeriesAt(f, 0).TimeRange.End).
								To(Equal(12*telem.SecondTS + 1))
						},
					)

					It(
						"Should refuse a commit while the writer lacks a skipped "+
							"channel that a stamped commit did not store",
						func(ctx SpecContext) {
							a, b, iw, dw := openPairBehindClock(ctx)
							idx := MustSucceed(db.RetrieveChannel(ctx, a)).Index
							skipB := set.New(b).Contains
							write := func(v int64) {
								GinkgoHelper()
								fr := telem.MultiFrame(
									[]cesium.ChannelKey{a, b},
									[]telem.Series{
										telem.NewSeriesV(v),
										telem.NewSeriesV(v),
									},
								)
								_, skipped := MustSucceed2(dw.Write(ctx, fr, skipB))
								Expect(skipped).To(BeTrue())
							}
							write(4)
							Expect(mustCommit(ctx, iw)).To(Equal(13*telem.SecondTS + 1))
							end, skipped := MustSucceed2(dw.Commit(ctx, skipB))
							Expect(skipped).To(BeTrue())
							Expect(end).To(BeZero())
							write(5)
							end, skipped = MustSucceed2(dw.Commit(ctx, skipB))
							Expect(skipped).To(BeTrue())
							Expect(end).To(BeZero())
							Expect(mustCommit(ctx, dw)).To(Equal(13*telem.SecondTS + 1))
							mustWrite(ctx, iw, telem.MultiFrame(
								[]cesium.ChannelKey{idx},
								[]telem.Series{telem.NewSeriesSecondsTSV(14)},
							))
							Expect(mustCommit(ctx, iw)).To(Equal(14*telem.SecondTS + 1))
							Expect(dw.Close(ctx)).To(Succeed())
							Expect(iw.Close(ctx)).To(Succeed())
							f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, a))
							Expect(f.Get(a).Len()).To(Equal(int64(5)))
							f = MustSucceed(db.Read(ctx, telem.TimeRangeMax, b))
							Expect(f.Get(b).Series).To(HaveLen(1))
							Expect(SeriesAt(f, 0)).To(MatchSeriesDataV[int64](1, 2, 3))
							Expect(SeriesAt(f, 0).TimeRange.End).
								To(Equal(12*telem.SecondTS + 1))
						},
					)

					DescribeTable(
						"Should leave at a commit that waits for the clock a skipped "+
							"channel with no samples of the writer left to commit",
						func(
							ctx SpecContext,
							open func(
								SpecContext,
							) (*cesium.Writer, cesium.ChannelKey, telem.TimeStamp),
						) {
							dw, b, end := open(ctx)
							for range 2 {
								committed, refused := MustSucceed2(
									dw.Commit(ctx, set.New(b).Contains),
								)
								Expect(refused).To(BeFalse())
								Expect(committed).To(Equal(end))
							}
						},
						Entry(
							"when no write landed in it",
							func(
								ctx SpecContext,
							) (*cesium.Writer, cesium.ChannelKey, telem.TimeStamp) {
								GinkgoHelper()
								idx, a, b, iw, dw := openTriple(ctx)
								mustSkipB(ctx, dw, a, b, 1)
								DeferCleanup(func(ctx SpecContext) {
									mustStamp(ctx, iw, idx, 10)
									Expect(mustCommit(ctx, iw)).
										To(Equal(10*telem.SecondTS + 1))
									Expect(dw.Close(ctx)).To(Succeed())
									Expect(iw.Close(ctx)).To(Succeed())
								})
								return dw, b, 10 * telem.SecondTS
							},
						),
						Entry(
							"when a commit of the writer stored its samples",
							func(
								ctx SpecContext,
							) (*cesium.Writer, cesium.ChannelKey, telem.TimeStamp) {
								GinkgoHelper()
								idx, a, b, iw, dw := openTriple(ctx)
								mustStamp(ctx, iw, idx, 10, 11, 12)
								Expect(mustCommit(ctx, iw)).
									To(Equal(12*telem.SecondTS + 1))
								mustWrite(ctx, dw, telem.MultiFrame(
									[]cesium.ChannelKey{a, b},
									[]telem.Series{
										telem.NewSeriesV[int64](1, 2, 3),
										telem.NewSeriesV[int64](1, 2, 3),
									},
								))
								Expect(mustCommit(ctx, dw)).
									To(Equal(12*telem.SecondTS + 1))
								mustSkipB(ctx, dw, a, b, 4)
								mustStamp(ctx, iw, idx, 13)
								DeferCleanup(func(ctx SpecContext) {
									Expect(mustCommit(ctx, iw)).
										To(Equal(13*telem.SecondTS + 1))
									Expect(dw.Close(ctx)).To(Succeed())
									Expect(iw.Close(ctx)).To(Succeed())
								})
								return dw, b, 12*telem.SecondTS + 1
							},
						),
						Entry(
							"when another writer's commit stored its samples",
							func(
								ctx SpecContext,
							) (*cesium.Writer, cesium.ChannelKey, telem.TimeStamp) {
								GinkgoHelper()
								idx, a, b, iw, dw := openTriple(ctx)
								mustStamp(ctx, iw, idx, 10, 11, 12, 13)
								mustWrite(ctx, dw, telem.MultiFrame(
									[]cesium.ChannelKey{a, b},
									[]telem.Series{
										telem.NewSeriesV[int64](1, 2, 3),
										telem.NewSeriesV[int64](1, 2, 3),
									},
								))
								mustSkipB(ctx, dw, a, b, 4)
								mustSkipB(ctx, dw, a, b, 5)
								Expect(mustCommit(ctx, iw)).
									To(Equal(13*telem.SecondTS + 1))
								other := MustSucceed(db.OpenWriter(
									ctx,
									cesium.WriterConfig{
										Channels: []cesium.ChannelKey{b},
										Clock:    idx,
										Start:    13 * telem.SecondTS,
									},
								))
								mustWrite(ctx, other, telem.UnaryFrame(
									b,
									telem.NewSeriesV[int64](100),
								))
								Expect(mustCommit(ctx, other)).
									To(Equal(13*telem.SecondTS + 1))
								Expect(other.Close(ctx)).To(Succeed())
								DeferCleanup(func(ctx SpecContext) {
									mustStamp(ctx, iw, idx, 14)
									Expect(mustCommit(ctx, iw)).
										To(Equal(14*telem.SecondTS + 1))
									Expect(dw.Close(ctx)).To(Succeed())
									Expect(iw.Close(ctx)).To(Succeed())
								})
								return dw, b, 13*telem.SecondTS + 1
							},
						),
					)

					It(
						"Should store at Close only the samples that the held commit "+
							"asked for when the writer wrote after it",
						func(ctx SpecContext) {
							idx, data := GenerateChannelKey(), GenerateChannelKey()
							createWithIndex(ctx, db, idx, data, telem.Int64T)
							dw := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{data},
								Clock:    idx,
								Start:    10 * telem.SecondTS,
							}))
							mustWrite(ctx, dw, telem.MultiFrame(
								[]cesium.ChannelKey{data},
								[]telem.Series{telem.NewSeriesV[int64](1)},
							))
							Expect(mustCommit(ctx, dw)).To(Equal(10 * telem.SecondTS))
							mustWrite(ctx, dw, telem.MultiFrame(
								[]cesium.ChannelKey{data},
								[]telem.Series{telem.NewSeriesV[int64](2)},
							))
							Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{idx},
								[]telem.Series{telem.NewSeriesSecondsTSV(10, 11)},
							))).To(Succeed())
							Expect(dw.Close(ctx)).To(Succeed())
							expectStored(ctx, data, 10*telem.SecondTS+1, 1)
						},
					)

					It(
						"Should store none of the held samples when a write broke "+
							"the writer",
						func(ctx SpecContext) {
							data, iw, dw := openBehindClock(ctx, false)
							Expect(mustCommit(ctx, dw)).To(Equal(10 * telem.SecondTS))
							Expect(dw.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{data},
								[]telem.Series{telem.NewSeriesV[float32](4)},
							), nil)).Error().To(MatchError(validate.ErrValidation))
							Expect(mustCommit(ctx, iw)).To(Equal(12*telem.SecondTS + 1))
							Expect(dw.Close(ctx)).To(MatchError(validate.ErrValidation))
							Expect(iw.Close(ctx)).To(Succeed())
							expectNoData(ctx, data)
						},
					)
				})

				DescribeTableSubtree("Variable Channels", func(pointerLog bool) {
					var db *cesium.DB
					BeforeEach(func(ctx SpecContext) { db = layoutDB(ctx, pointerLog) })
					Specify("Exclusively variable", func(ctx SpecContext) {
						var (
							idx     = GenerateChannelKey()
							strChan = GenerateChannelKey()
						)
						createWithIndex(ctx, db, idx, strChan, telem.StringT)
						Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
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
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Key:      fixed,
									Index:    idx,
									DataType: telem.Float64T,
								},
								cesium.Channel{
									Key:      variable,
									Index:    idx,
									DataType: telem.StringT,
								},
							)).To(Succeed())
							Expect(write(ctx, db, 20*telem.SecondTS, telem.MultiFrame(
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
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Key:      strCh,
									Index:    idx,
									DataType: telem.StringT,
								},
								cesium.Channel{
									Key:      jsonCh,
									Index:    idx,
									DataType: telem.JSONT,
								},
							)).To(Succeed())
							jsonSeries := MustSucceed(telem.NewJSONSeriesV(
								map[string]any{"id": float64(1)},
								map[string]any{"id": float64(2)},
							))
							Expect(write(ctx, db, 30*telem.SecondTS, telem.MultiFrame(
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
						createWithIndex(ctx, db, idx, data, telem.StringT)
						Expect(write(ctx, db, 40*telem.SecondTS, telem.MultiFrame(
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
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Key:      data,
									Index:    idx,
									DataType: telem.StringT,
								},
							)).To(Succeed())
							Expect(
								write(ctx, subDB, 50*telem.SecondTS, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(50, 51, 52),
										telem.NewSeriesV("p1", "p2", "p3"),
									},
								)),
							).To(Succeed())
							Expect(subDB.Close(ctx)).To(Succeed())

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
							Expect(subDB.Close(ctx)).To(Succeed())
						},
					)
					Specify(
						"Commit without index in writer frame",
						func(ctx SpecContext) {
							var (
								idx  = GenerateChannelKey()
								data = GenerateChannelKey()
							)
							createWithIndex(ctx, db, idx, data, telem.StringT)
							Expect(write(ctx, db, 60*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{idx},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(60, 61, 62, 63),
								},
							))).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{data},
								Clock:    idx,
								Start:    60 * telem.SecondTS,
							}))
							mustWrite(ctx, w, telem.MultiFrame(
								[]cesium.ChannelKey{data},
								[]telem.Series{telem.NewSeriesV("x", "y")},
							))
							end := mustCommit(ctx, w)
							Expect(end).To(Equal(61*telem.SecondTS + 1))
							Expect(w.Close(ctx)).To(Succeed())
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
							createWithIndex(ctx, db, idx, data, telem.Int64T)
							Expect(write(ctx, db, 70*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{idx},
								[]telem.Series{telem.NewSeriesSecondsTSV(70, 71, 72)},
							))).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{data},
								Clock:    idx,
								Start:    70*telem.SecondTS + 500*telem.MillisecondTS,
							}))
							discontinuous := SatisfyAll(
								MatchError(index.ErrDiscontinuous),
								MatchError(validate.ErrValidation),
								MatchError(
									ContainSubstring("does not exist in the index"),
								),
							)
							mustWrite(ctx, w, telem.MultiFrame(
								[]cesium.ChannelKey{data},
								[]telem.Series{telem.NewSeriesV[int64](1)},
							))
							Expect(w.Commit(ctx, nil)).Error().To(discontinuous)
							Expect(w.Commit(ctx, nil)).Error().To(discontinuous)
							Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
						},
					)
					DescribeTable(
						"Multi-sample commit without index whose start is not an index sample",
						func(
							ctx SpecContext,
							start telem.TimeStamp,
							message, logMessage string,
						) {
							var (
								idx  = GenerateChannelKey()
								data = GenerateChannelKey()
							)
							createWithIndex(ctx, db, idx, data, telem.Int64T)
							Expect(write(ctx, db, 80*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{idx},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(80, 81, 82, 83),
								},
							))).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{data},
								Clock:    idx,
								Start:    start,
							}))
							discontinuous := SatisfyAll(
								MatchError(index.ErrDiscontinuous),
								MatchError(validate.ErrValidation),
								MatchError(ContainSubstring(
									lo.Ternary(pointerLog, logMessage, message),
								)),
							)
							mustWrite(ctx, w, telem.MultiFrame(
								[]cesium.ChannelKey{data},
								[]telem.Series{telem.NewSeriesV[int64](1, 2)},
							))
							Expect(w.Commit(ctx, nil)).Error().To(discontinuous)
							Expect(w.Commit(ctx, nil)).Error().To(discontinuous)
							Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
						},
						Entry(
							"inside the index",
							80*telem.SecondTS+500*telem.MillisecondTS,
							"does not exist in the index",
							"does not exist in the index",
						),
						// The pointer log first finds that no stamp equals the start.
						Entry(
							"with samples past the end of the index",
							82*telem.SecondTS+500*telem.MillisecondTS,
							"failed to resolve position",
							"does not exist in the index",
						),
					)
				}, Entry("old layout", false), Entry("pointer log", true))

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
									Key:      index1,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Key:      basic1,
									Index:    index1,
									DataType: telem.Int64T,
								},
								cesium.Channel{
									Key:      index2,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Key:      basic2,
									Index:    index2,
									DataType: telem.Int64T,
								},
								cesium.Channel{
									Key:      basic3,
									Index:    index2,
									DataType: telem.Uint32T,
								},
							)).To(Succeed())
						})
						It(
							"Should commit the writes of every channel",
							func(ctx SpecContext) {
								ws := openClocks(
									ctx,
									db,
									10*telem.SecondTS,
									index1,
									basic1,
									index2,
									basic2,
									basic3,
								)

								By("Writing telemetry")
								Expect(ws.Write(ctx, telem.MultiFrame(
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
								))).To(Succeed())
								MustSucceed(ws.Commit(ctx))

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
								Expect(ws.Write(ctx, telem.MultiFrame(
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
								))).To(Succeed())
								MustSucceed(ws.Commit(ctx))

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
								Expect(ws.Close(ctx)).To(Succeed())
							},
						)

						It(
							"Should block subsequent writes if a previous write encounters a commit error",
							func(ctx SpecContext) {
								ws := openClocks(
									ctx,
									db,
									10*telem.SecondTS,
									index1,
									basic1,
									index2,
									basic2,
									basic3,
								)

								By("Writing telemetry")
								Expect(ws.Write(ctx, telem.MultiFrame(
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
								))).To(Succeed())
								MustSucceed(ws.Commit(ctx))
								Expect(ws.Close(ctx)).To(Succeed())

								By(
									"Writing telemetry that would collide with previous domains",
								)
								w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Channels: []cesium.ChannelKey{index1, basic1},
									Clock:    index1,
									Start:    9 * telem.SecondTS,
								}))
								mustWrite(ctx, w, telem.MultiFrame(
									[]cesium.ChannelKey{index1, basic1},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(9, 10, 11),
										telem.NewSeriesV[int64](99, 100, 101),
									},
								))
								Expect(w.Commit(ctx, nil)).Error().
									To(MatchError(validate.ErrValidation))

								By("Checking that more writes to the writer would fail")
								Eventually(func() error {
									_, _, err := w.Write(ctx, cesium.Frame{}, nil)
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
								err := w.Close(ctx)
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
									Channels: []cesium.ChannelKey{index1},
									Clock:    index1,
									Start:    start,
									Bounded:  true,
								}))
								mustWrite(ctx, w, telem.MultiFrame(
									[]cesium.ChannelKey{index1},
									[]telem.Series{
										telem.NewSeries(stamps),
									},
								))
								mustCommit(ctx, w)
								Expect(w.Close(ctx)).To(Succeed())

								w = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Channels: []cesium.ChannelKey{basic1},
									Clock:    index1,
									Start:    start,
									Bounded:  true,
								}))
								mustWrite(ctx, w, telem.MultiFrame(
									[]cesium.ChannelKey{basic1},
									[]telem.Series{
										telem.NewSeries(data),
									},
								))
								mustCommit(ctx, w)
								Expect(w.Close(ctx)).To(Succeed())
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
										Channels: []cesium.ChannelKey{index1, basic1},
										Clock:    index1,
										Start:    10 * telem.SecondTS,
									}),
								)
							}
							writeAndCommit := func(ctx SpecContext, w *cesium.Writer) {
								GinkgoHelper()
								mustWrite(ctx, w, telem.MultiFrame(
									[]cesium.ChannelKey{index1, basic1},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 12),
										telem.NewSeriesV[int64](100, 102),
									},
								))
								mustCommit(ctx, w)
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
									Expect(w.Close(ctx)).To(Succeed())
									expectPersisted()
								},
							)

							It(
								"Should persist the index on Sync",
								func(ctx SpecContext) {
									w := DeferCloseContext(open(ctx))
									writeAndCommit(ctx, w)
									Expect(w.Sync(ctx)).To(Succeed())
									expectPersisted()
								},
							)

							It(
								"Should not persist the index on Commit alone",
								func(ctx SpecContext) {
									w := DeferCloseContext(open(ctx))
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
						"Alignment holds across a rollover and a second writer of the domain",
						func(ctx SpecContext) {
							db2 = MustOpenContext(cesium.Open(ctx, "size-capped-db",
								cesium.WithFS(fs),
								cesium.WithFileSizeCap(40*telem.Byte),
								cesium.WithInstrumentation(PanicLogger()),
							))
							StartRun(db2.Run)
							Expect(db2.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      index,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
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
								o.observe(mustWrite(ctx, w, telem.MultiFrame(
									[]cesium.ChannelKey{index, basic},
									[]telem.Series{
										telem.NewSeriesV(stamps...),
										telem.NewSeriesV(ints...),
									},
								)))
								mustCommit(ctx, w)
							}

							By("Writing past the file cap so the domain rolls over")
							first := MustSucceed(
								db2.OpenWriter(ctx, cesium.WriterConfig{
									Channels: []cesium.ChannelKey{index, basic},
									Clock:    index,
									Start:    10 * telem.SecondTS,
								}),
							)
							write(first)
							write(first)

							By(
								"Writing from a second writer mid-domain",
							)
							second := MustSucceed(
								db2.OpenWriter(ctx, cesium.WriterConfig{
									Channels: []cesium.ChannelKey{index, basic},
									Clock:    index,
									Start:    10 * telem.SecondTS,
								}),
							)
							write(second)
							write(second)

							Expect(o.paired).To(BeNumerically(">", 0),
								"the observer never saw a multi-channel frame, so it asserted nothing")
							Expect(second.Close(ctx)).To(Succeed())
							Expect(first.Close(ctx)).To(Succeed())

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
						db2 = MustOpenContext(cesium.Open(ctx, "size-capped-db",
							cesium.WithFS(fs),
							cesium.WithFileSizeCap(40*telem.Byte),
							cesium.WithInstrumentation(PanicLogger()),
						))
						StartRun(db2.Run)

						Expect(db2.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      index,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Key:      basic,
								Index:    index,
								DataType: telem.Int64T,
							},
						)).To(Succeed())

						w := MustSucceed(db2.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{index, basic},
							Clock:    index,
							Start:    10 * telem.SecondTS,
						}))

						By("Writing data to the channel")
						mustWrite(ctx, w, telem.MultiFrame(
							[]cesium.ChannelKey{index, basic},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
								telem.NewSeriesV[int64](100, 101, 102, 103, 104, 105),
							},
						))
						mustCommit(ctx, w)

						mustWrite(ctx, w, telem.MultiFrame(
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
						))
						mustCommit(ctx, w)

						mustWrite(ctx, w, telem.MultiFrame(
							[]cesium.ChannelKey{index, basic},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(30, 31, 33),
								telem.NewSeriesV[int64](300, 301, 303),
							},
						))
						mustCommit(ctx, w)
						Expect(w.Close(ctx)).To(Succeed())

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
							db2 = MustOpenContext(cesium.Open(ctx, "size-capped-db",
								cesium.WithFS(fs),
								cesium.WithFileSizeCap(80*telem.Byte),
								cesium.WithInstrumentation(PanicLogger()),
							))
							stopDB2 := StartRun(db2.Run)

							Expect(db2.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      index,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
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
								Start: 10 * telem.SecondTS,
								Clock: index,
							}))

							By("Writing data to the channel")
							mustWrite(ctx, w, telem.MultiFrame(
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
							))
							mustCommit(ctx, w)
							Expect(w.Close(ctx)).To(Succeed())

							w = MustSucceed(db2.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{
									index,
									basic,
								},
								Start: 17 * telem.SecondTS,
								Clock: index,
							}))

							// This should still go to file 1.
							mustWrite(ctx, w, telem.MultiFrame(
								[]cesium.ChannelKey{index, basic},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(17),
									telem.NewSeriesV[int64](107),
								},
							))
							mustCommit(ctx, w)

							// This should still go to file 1.
							mustWrite(ctx, w, telem.MultiFrame(
								[]cesium.ChannelKey{index, basic},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(18, 19),
									telem.NewSeriesV[int64](108, 109),
								},
							))
							mustCommit(ctx, w)

							mustWrite(ctx, w, telem.MultiFrame(
								[]cesium.ChannelKey{index, basic},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(20, 21, 22, 23, 24),
									telem.NewSeriesV[int64](200, 201, 202, 203, 204),
								},
							))
							mustCommit(ctx, w)
							Expect(w.Close(ctx)).To(Succeed())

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
							Expect(db2.Close(ctx)).To(Succeed())

							db2 = MustOpenContext(cesium.Open(ctx, "size-capped-db",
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
								Start: 30 * telem.SecondTS,
								Clock: index,
							}))

							mustWrite(ctx, w, telem.MultiFrame(
								[]cesium.ChannelKey{index, basic},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(30, 31),
									telem.NewSeriesV[int64](300, 301),
								},
							))
							mustCommit(ctx, w)
							Expect(w.Close(ctx)).To(Succeed())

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
							db2 = MustOpenContext(cesium.Open(ctx, "size-capped-db",
								cesium.WithFS(fs),
								cesium.WithFileSizeCap(40*telem.Byte),
								cesium.WithInstrumentation(PanicLogger()),
							))
							StartRun(db2.Run)

							Expect(db2.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      index,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Key:      basic,
									Index:    index,
									DataType: telem.Int64T,
								},
							)).To(Succeed())

							w := MustSucceed(db2.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{index, basic},
								Clock:    index,
								Start:    10 * telem.SecondTS,
							}))

							By("Writing data to the channel")
							mustWrite(ctx, w, telem.MultiFrame(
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
							))

							mustWrite(ctx, w, telem.MultiFrame(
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
							))

							mustCommit(ctx, w)

							mustWrite(ctx, w, telem.MultiFrame(
								[]cesium.ChannelKey{index, basic},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(30, 31, 33),
									telem.NewSeriesV[int64](300, 301, 303),
								},
							))
							mustCommit(ctx, w)
							Expect(w.Close(ctx)).To(Succeed())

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
							db2 = MustOpenContext(cesium.Open(ctx, "size-capped-db",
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
									Key:      index,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Key:      basic,
									Index:    index,
									DataType: telem.Int64T,
								},
								cesium.Channel{
									Key:      index2,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Key:      basic2,
									Index:    index2,
									DataType: telem.Int64T,
								},
							)).To(Succeed())

							ws := openClocks(
								ctx,
								db2,
								10*telem.SecondTS,
								index,
								basic,
								index2,
								basic2,
							)

							Expect(ws.Write(ctx, telem.MultiFrame(
								[]channel.Key{index, basic, index2, basic2},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
									telem.NewSeriesV[int64](10, 11, 12, 13, 14, 15),
									telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
									telem.NewSeriesV[int64](10, 11, 12, 13, 14, 15),
								},
							))).To(Succeed())
							MustSucceed(ws.Commit(ctx))

							By(
								"Asserting that only writing to two channels will not fail",
							)
							Expect(ws.Write(ctx, telem.MultiFrame(
								[]channel.Key{index, basic},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(16, 17, 18),
									telem.NewSeriesV[int64](16, 17, 18),
								},
							))).To(Succeed())
							MustSucceed(ws.Commit(ctx))
							Expect(ws.Close(ctx)).To(Succeed())
						},
					)
					DescribeTable(
						"Should move the samples past the stamps of the index to the "+
							"next file at a file switch, and read every sample back",
						func(ctx SpecContext, sample func(i int) telem.Series) {
							db2 = MustOpenContext(cesium.Open(ctx, "size-capped-db",
								cesium.WithFS(fs),
								cesium.WithFileSizeCap(40*telem.Byte),
								cesium.WithInstrumentation(PanicLogger()),
							))
							StartRun(db2.Run)
							Expect(db2.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      index,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Key:      basic,
									Index:    index,
									DataType: sample(0).DataType,
								},
							)).To(Succeed())
							open := func(key cesium.ChannelKey) *cesium.Writer {
								GinkgoHelper()
								return MustSucceed(
									db2.OpenWriter(ctx, cesium.WriterConfig{
										Start:    10 * telem.SecondTS,
										Clock:    index,
										Channels: []cesium.ChannelKey{key},
									}),
								)
							}
							idx, data := open(index), open(basic)
							const rounds = 16
							expected := sample(0).Data
							mustWrite(ctx, data, telem.UnaryFrame(basic, sample(0)))
							for i := range rounds {
								mustWrite(ctx, idx, telem.UnaryFrame(
									index,
									telem.NewSeriesSecondsTSV(telem.TimeStamp(10+i)),
								))
								mustCommit(ctx, idx)
								if i < rounds-1 {
									next := sample(i + 1)
									expected = append(expected, next.Data...)
									mustWrite(ctx, data, telem.UnaryFrame(basic, next))
								}
								mustCommit(ctx, data)
							}
							Expect(data.Close(ctx)).To(Succeed())
							Expect(idx.Close(ctx)).To(Succeed())
							fr := MustSucceed(db2.Read(ctx, telem.TimeRangeMax, basic))
							Expect(fr.Count()).To(BeNumerically(">", 1))
							Expect(fr.Get(basic).Data()).To(Equal(expected))
						},
						Entry("fixed density", func(i int) telem.Series {
							return telem.NewSeriesV(int64(i))
						}),
						Entry("variable density", func(i int) telem.Series {
							return telem.NewSeriesV(strings.Repeat("v", i%3+1))
						}),
					)
				})
			})

			Describe("Unstored", func() {
				It("Should not persist data", func(ctx SpecContext) {
					var (
						basic1      = GenerateChannelKey()
						basic1Index = GenerateChannelKey()
					)
					By("Creating a channel")
					createWithIndex(ctx, db, basic1Index, basic1, telem.Int64T)
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{basic1, basic1Index},
						Clock:    basic1Index,
						Start:    10 * telem.SecondTS,
						Unstored: true,
					}))

					By("Writing data to the channel")
					mustWrite(ctx, w, telem.MultiFrame(
						[]cesium.ChannelKey{basic1Index, basic1},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11, 12, 13),
							telem.NewSeriesV[int64](1, 2, 3, 4),
						},
					))
					end := mustCommit(ctx, w)
					Expect(end).To(Equal(13*telem.SecondTS + 1))

					By("Reading the data back")
					frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, basic1))
					Expect(frame.Count()).To(Equal(0))
					tsFrame := MustSucceed(
						db.Read(ctx, telem.TimeRangeMax, basic1Index),
					)
					Expect(tsFrame.Count()).To(Equal(0))
					Expect(w.Close(ctx)).To(Succeed())
				})

				It(
					"Should commit through the stamp of the last sample of a writer of the "+
						"data alone",
					func(ctx SpecContext) {
						var (
							data  = GenerateChannelKey()
							clock = GenerateChannelKey()
						)
						createWithIndex(ctx, db, clock, data, telem.Int64T)
						c := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{clock},
							Clock:    clock,
							Start:    10 * telem.SecondTS,
						}))
						mustWrite(ctx, c, telem.MultiFrame(
							[]cesium.ChannelKey{clock},
							[]telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12, 13)},
						))
						Expect(mustCommit(ctx, c)).To(Equal(13*telem.SecondTS + 1))
						Expect(c.Close(ctx)).To(Succeed())
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{data},
							Clock:    clock,
							Start:    10 * telem.SecondTS,
							Unstored: true,
						}))
						mustWrite(ctx, w, telem.MultiFrame(
							[]cesium.ChannelKey{data},
							[]telem.Series{telem.NewSeriesV[int64](1, 2, 3)},
						))
						Expect(mustCommit(ctx, w)).To(Equal(12*telem.SecondTS + 1))
						Expect(
							MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Count(),
						).
							To(Equal(0))
						Expect(w.Close(ctx)).To(Succeed())
					},
				)

				It("Should commit at its start when the clock holds no stamps", func(
					ctx SpecContext,
				) {
					idx, data := GenerateChannelKey(), GenerateChannelKey()
					createWithIndex(ctx, db, idx, data, telem.Int64T)
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Clock:    idx,
						Channels: []cesium.ChannelKey{data},
						Start:    10 * telem.SecondTS,
						Unstored: true,
					}))
					for range 2 {
						written := mustWrite(
							ctx,
							w,
							telem.UnaryFrame(data, telem.NewSeriesV[int64](1, 2, 3)),
						)
						Expect(written.Get(data).Series).To(HaveLen(1))
						Expect(mustCommit(ctx, w)).To(Equal(10 * telem.SecondTS))
					}
					Expect(w.Close(ctx)).To(Succeed())
					Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Count()).
						To(BeZero())
				})

				It("Should commit one sample at its start when the clock holds no "+
					"stamps", func(ctx SpecContext) {
					idx, data := GenerateChannelKey(), GenerateChannelKey()
					createWithIndex(ctx, db, idx, data, telem.Int64T)
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Clock:    idx,
						Channels: []cesium.ChannelKey{data},
						Start:    10 * telem.SecondTS,
						Unstored: true,
					}))
					mustWrite(
						ctx,
						w,
						telem.UnaryFrame(data, telem.NewSeriesV[int64](1)),
					)
					Expect(mustCommit(ctx, w)).To(Equal(10 * telem.SecondTS))
					Expect(w.Close(ctx)).To(Succeed())
				})

				It("Should commit at its start when its start is not a stamp of the "+
					"clock", func(ctx SpecContext) {
					idx, data := GenerateChannelKey(), GenerateChannelKey()
					createWithIndex(ctx, db, idx, data, telem.Int64T)
					Expect(write(ctx, db, 10*telem.SecondTS, telem.UnaryFrame(
						idx,
						telem.NewSeriesSecondsTSV(10, 11),
					))).To(Succeed())
					start := 10*telem.SecondTS + 500*telem.MillisecondTS
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Clock:    idx,
						Channels: []cesium.ChannelKey{data},
						Start:    start,
						Unstored: true,
					}))
					mustWrite(
						ctx,
						w,
						telem.UnaryFrame(data, telem.NewSeriesV[int64](1)),
					)
					Expect(mustCommit(ctx, w)).To(Equal(start))
					Expect(w.Close(ctx)).To(Succeed())
					Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Count()).
						To(BeZero())
				})

				It("Should commit where its last commit ended when the clock holds no "+
					"stamp for its last sample", func(ctx SpecContext) {
					idx, data := GenerateChannelKey(), GenerateChannelKey()
					createWithIndex(ctx, db, idx, data, telem.Int64T)
					Expect(write(ctx, db, 10*telem.SecondTS, telem.UnaryFrame(
						idx,
						telem.NewSeriesSecondsTSV(10, 11),
					))).To(Succeed())
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Clock:    idx,
						Channels: []cesium.ChannelKey{data},
						Start:    10 * telem.SecondTS,
						Unstored: true,
					}))
					mustWrite(
						ctx,
						w,
						telem.UnaryFrame(data, telem.NewSeriesV[int64](1, 2)),
					)
					Expect(mustCommit(ctx, w)).To(Equal(11*telem.SecondTS + 1))
					mustWrite(
						ctx,
						w,
						telem.UnaryFrame(data, telem.NewSeriesV[int64](3)),
					)
					Expect(mustCommit(ctx, w)).To(Equal(11*telem.SecondTS + 1))
					Expect(w.Close(ctx)).To(Succeed())
					Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Count()).
						To(BeZero())
				})
			})

			Describe("Domain start", func() {
				createPair := func(ctx SpecContext) (idx, data cesium.ChannelKey) {
					GinkgoHelper()
					idx, data = GenerateChannelKey(), GenerateChannelKey()
					createWithIndex(ctx, db, idx, data, telem.Int64T)
					return idx, data
				}
				writePair := func(
					ctx context.Context,
					w *cesium.Writer,
					idx, data cesium.ChannelKey,
					ts telem.Series,
					values ...int64,
				) error {
					_, _, err := w.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{idx, data},
						[]telem.Series{ts, telem.NewSeriesV(values...)},
					), nil)
					return err
				}
				It(
					"Should start the domains of each index at its own first timestamp",
					func(ctx SpecContext) {
						idx1, data1 := createPair(ctx)
						idx2, data2 := createPair(ctx)
						open := func(idx, data cesium.ChannelKey) *cesium.Writer {
							return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{idx, data},
								Clock:    idx,
								Start:    105 * telem.SecondTS,
							}))
						}
						w1, w2 := open(idx1, data1), open(idx2, data2)
						Expect(writePair(
							ctx,
							w1,
							idx1,
							data1,
							telem.NewSeriesSecondsTSV(105, 106),
							1,
							2,
						)).To(Succeed())
						Expect(writePair(
							ctx,
							w2,
							idx2,
							data2,
							telem.NewSeriesSecondsTSV(103, 104),
							3,
							4,
						)).To(Succeed())
						Expect(mustCommit(ctx, w1)).To(Equal(106*telem.SecondTS + 1))
						Expect(mustCommit(ctx, w2)).To(Equal(104*telem.SecondTS + 1))
						Expect(w1.Close(ctx)).To(Succeed())
						Expect(w2.Close(ctx)).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data2))
						Expect(SeriesAt(f, 0)).To(MatchSeriesData(
							telem.NewSeriesV[int64](3, 4),
						))
						Expect(SeriesAt(f, 0).TimeRange).To(Equal(
							(103 * telem.SecondTS).Range(104*telem.SecondTS + 1),
						))
					},
				)
				It(
					"Should start a domain after stored data when Start is zero",
					func(ctx SpecContext) {
						idx, data := createPair(ctx)
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{idx, data},
							Clock:    idx,
							Start:    1 * telem.SecondTS,
						}))
						Expect(writePair(
							ctx, w, idx, data, telem.NewSeriesSecondsTSV(1, 2), 1, 2,
						)).To(Succeed())
						mustCommit(ctx, w)
						Expect(w.Close(ctx)).To(Succeed())
						w = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{idx, data},
							Clock:    idx,
						}))
						Expect(writePair(
							ctx, w, idx, data, telem.NewSeriesSecondsTSV(3, 4), 3, 4,
						)).To(Succeed())
						Expect(
							mustCommit(ctx, w),
						).To(Equal(4*telem.SecondTS + 1))
						Expect(w.Close(ctx)).To(Succeed())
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
						idx, data := createPair(ctx)
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{idx, data},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
						}))
						Expect(writePair(
							ctx, w, idx, data, telem.NewSeriesSecondsTSV(1, 2), 1, 2,
						)).To(Succeed())
						mustCommit(ctx, w)
						Expect(db.DeleteTimeRange(
							ctx,
							[]cesium.ChannelKey{data},
							(0 * telem.SecondTS).Range(3*telem.SecondTS),
						)).To(matchHeld(
							data,
							(1 * telem.SecondTS).Range(3*telem.SecondTS),
						))
						Expect(writePair(
							ctx, w, idx, data, telem.NewSeriesSecondsTSV(4), 3,
						)).To(Succeed())
						Expect(
							mustCommit(ctx, w),
						).To(Equal(4*telem.SecondTS + 1))
						Expect(w.Close(ctx)).To(Succeed())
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
						idx, data = createPair(ctx)
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{idx, data},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
						}))
						Expect(writePair(
							ctx, w, idx, data, telem.NewSeriesSecondsTSV(10, 15), 1, 2,
						)).To(Succeed())
						mustCommit(ctx, w)
						Expect(w.Close(ctx)).To(Succeed())
					})
					It(
						"Should fail to open when stored data holds a non-zero Start",
						func(ctx SpecContext) {
							Expect(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{idx, data},
								Clock:    idx,
								Start:    12 * telem.SecondTS,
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
								Channels: []cesium.ChannelKey{idx, data},
								Clock:    idx,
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
							Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
						},
					)
				})
				It(
					"Should not open a group that writes data without its index when Start is zero",
					func(ctx SpecContext) {
						idx, data := createPair(ctx)
						Expect(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{data},
							Clock:    idx,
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
				It(
					"Should not open a writer whose clock is not an index",
					func(ctx SpecContext) {
						idx, data := createPair(ctx)
						Expect(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{idx, data},
							Clock:    data,
							Start:    10 * telem.SecondTS,
						})).Error().To(And(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring(
								"channel <%d>: writer clock is not an index",
								data,
							)),
						))
					},
				)
				It(
					"Should release the clock of a writer when another clock times one of its "+
						"channels",
					func(ctx SpecContext) {
						idx, _ := createPair(ctx)
						_, other := createPair(ctx)
						Expect(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{idx, other},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
						})).Error().To(And(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring(
								"channel <%d>: channel is not timed by the writer clock <%d>",
								other,
								idx,
							)),
						))
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{idx},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
						}))
						Expect(w.Close(ctx)).To(Succeed())
					},
				)
				It("Should not open a writer with no clock", func(ctx SpecContext) {
					idx, data := createPair(ctx)
					Expect(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{idx, data},
						Start:    10 * telem.SecondTS,
					})).Error().To(And(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("clock: must be set")),
					))
				})
				It(
					"Should return the series of another clock unwritten",
					func(ctx SpecContext) {
						idx, data := createPair(ctx)
						otherIdx, otherData := createPair(ctx)
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{idx, data},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
						}))
						written := mustWrite(ctx, w, telem.MultiFrame(
							[]cesium.ChannelKey{idx, data, otherIdx, otherData},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11),
								telem.NewSeriesV[int64](1, 2),
								telem.NewSeriesSecondsTSV(10),
								telem.NewSeriesV[int64](3),
							},
						))
						Expect(written.Get(otherData).Series[0]).
							To(MatchSeriesDataV[int64](3))
						Expect(mustCommit(ctx, w)).To(Equal(11*telem.SecondTS + 1))
						Expect(w.Close(ctx)).To(Succeed())
						Expect(MustSucceed(
							db.Read(ctx, telem.TimeRangeMax, otherData),
						).Count()).To(BeZero())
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
					createWithIndex(ctx, db, i, d, dataType)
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
					channels []cesium.ChannelKey,
					start telem.TimeStamp,
				) cesium.WriterConfig {
					// Every key of a writer shares the clock of its first key.
					first := MustSucceed(
						db.RetrieveChannel(context.Background(), channels[0]),
					)
					return cesium.WriterConfig{
						Channels: channels,
						Clock:    first.Clock(),
						Start:    start,
					}
				}
				openLive := func(ctx SpecContext) *cesium.Writer {
					GinkgoHelper()
					return MustSucceed(db.OpenWriter(
						ctx,
						config(keys, 10*telem.SecondTS),
					))
				}
				backfill := func(
					channels []cesium.ChannelKey,
					start telem.TimeStamp,
				) cesium.WriterConfig {
					cfg := config(channels, start)
					cfg.Bounded = true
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
						mustWrite(ctx, live, frame(10, 11))
						mustCommit(ctx, live)
						Expect(live.EndDomain(ctx, nil)).To(BeFalse())
						mustWrite(ctx, live, frame(20, 21))
						mustCommit(ctx, live)
						w := MustSucceed(
							db.OpenWriter(ctx, backfill(keys, 12*telem.SecondTS)),
						)
						mustWrite(ctx, w, frame(12, 13))
						mustCommit(ctx, w)
						Expect(w.Close(ctx)).To(Succeed())
						mustWrite(ctx, live, frame(22))
						mustCommit(ctx, live)
						Expect(live.Close(ctx)).To(Succeed())
						series := read(ctx, data).Series
						Expect(series).To(HaveLen(3))
						Expect(series[0]).To(MatchSeriesDataV[int64](10, 11))
						Expect(series[1]).To(MatchSeriesDataV[int64](12, 13))
						Expect(series[2]).To(MatchSeriesDataV[int64](20, 21, 22))
					},
				)
				DescribeTable(
					"Should end a domain whose samples a later commit of a "+
						"stream-only writer stored",
					func(ctx SpecContext, committed bool) {
						live := openLive(ctx)
						mustWrite(ctx, live, frame(10))
						if committed {
							Expect(mustCommit(ctx, live)).
								To(Equal(10*telem.SecondTS + 1))
						}
						cfg := config(keys, 10*telem.SecondTS)
						cfg.Unstored = true
						stream := MustSucceed(db.OpenWriter(ctx, cfg))
						mustWrite(ctx, stream, frame(11))
						Expect(mustCommit(ctx, stream)).To(Equal(11*telem.SecondTS + 1))
						Expect(stream.Close(ctx)).To(Succeed())
						Expect(live.EndDomain(ctx, nil)).To(BeFalse())
						mustWrite(ctx, live, frame(20))
						Expect(mustCommit(ctx, live)).To(Equal(20*telem.SecondTS + 1))
						Expect(live.Close(ctx)).To(Succeed())
						series := read(ctx, data).Series
						Expect(series).To(HaveLen(2))
						Expect(series[0]).To(MatchSeriesDataV[int64](10))
						Expect(series[1]).To(MatchSeriesDataV[int64](20))
					},
					Entry("with no commit of its own", false),
					Entry("after a commit of its own", true),
				)
				It(
					"Should keep the samples of a domain that another writer started "+
						"after it ended the domain of the writer",
					func(ctx SpecContext) {
						first := openLive(ctx)
						mustWrite(ctx, first, frame(10))
						second := openLive(ctx)
						Expect(second.EndDomain(ctx, nil)).To(BeFalse())
						mustWrite(ctx, second, frame(20))
						Expect(first.EndDomain(ctx, nil)).To(BeFalse())
						Expect(first.Close(ctx)).To(Succeed())
						mustCommit(ctx, second)
						Expect(second.Close(ctx)).To(Succeed())
						series := read(ctx, data).Series
						Expect(series).To(HaveLen(2))
						Expect(series[0]).To(MatchSeriesDataV[int64](10))
						Expect(series[1]).To(MatchSeriesDataV[int64](20))
					},
				)
				It(
					"Should keep a data channel aligned with its index",
					func(ctx SpecContext) {
						live := openLive(ctx)
						mustWrite(ctx, live, frame(10, 11))
						Expect(live.EndDomain(ctx, nil)).To(BeFalse())
						mustWrite(ctx, live, frame(20, 21, 22))
						mustCommit(ctx, live)
						Expect(live.Close(ctx)).To(Succeed())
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
						first := mustWrite(ctx, live, frame(10, 11))
						Expect(live.EndDomain(ctx, nil)).To(BeFalse())
						second := mustWrite(ctx, live, frame(20))
						before := first.Get(idx).Series[0].Alignment
						after := second.Get(idx).Series[0].Alignment
						Expect(
							after.DomainIndex(),
						).To(BeNumerically(">", before.DomainIndex()))
						Expect(after.SampleIndex()).To(BeZero())
						Expect(
							second.Get(data).Series[0].Alignment,
						).To(Equal(after))
						Expect(live.Close(ctx)).To(Succeed())
					},
				)
				It(
					"Should free time only on the index that ended",
					func(ctx SpecContext) {
						idx2, data2 := createPair(ctx, telem.Int64T)
						live := openLive(ctx)
						live2 := MustSucceed(db.OpenWriter(
							ctx,
							config(
								[]cesium.ChannelKey{idx2, data2},
								10*telem.SecondTS,
							),
						))
						mustWrite(ctx, live, frame(10, 11))
						mustWrite(ctx, live2, frameOf(idx2, data2, 10, 11))
						mustCommit(ctx, live)
						mustCommit(ctx, live2)
						Expect(live.EndDomain(ctx, nil)).To(BeFalse())
						mustWrite(ctx, live, frame(20, 21))
						mustWrite(ctx, live2, frameOf(idx2, data2, 20, 21))
						mustCommit(ctx, live)
						mustCommit(ctx, live2)
						w := MustSucceed(
							db.OpenWriter(ctx, backfill(keys, 12*telem.SecondTS)),
						)
						Expect(w.Close(ctx)).To(Succeed())
						Expect(db.OpenWriter(
							ctx,
							backfill(
								[]cesium.ChannelKey{idx2, data2},
								12*telem.SecondTS,
							),
						)).Error().To(matchHeld(idx2, (12 * telem.SecondTS).SpanRange(1)))
						Expect(live.Close(ctx)).To(Succeed())
						Expect(live2.Close(ctx)).To(Succeed())
						Expect(read(ctx, data).Series).To(HaveLen(2))
						Expect(read(ctx, data2).Series).To(HaveLen(1))
					},
				)
				openManual := func(ctx SpecContext) *cesium.Writer {
					GinkgoHelper()
					cfg := config(keys, 10*telem.SecondTS)
					return MustSucceed(db.OpenWriter(ctx, cfg))
				}
				It("Should commit samples before it ends", func(ctx SpecContext) {
					live := openManual(ctx)
					mustWrite(ctx, live, frame(10, 11))
					Expect(live.EndDomain(ctx, nil)).To(BeFalse())
					Expect(live.Close(ctx)).To(Succeed())
					Expect(read(ctx, data).Series[0]).
						To(MatchSeriesDataV[int64](10, 11))
				})
				It(
					"Should commit the samples that a skipped index held back",
					func(ctx SpecContext) {
						live := openManual(ctx)
						mustWrite(ctx, live, frame(10, 11))
						skipIdx := func(k cesium.ChannelKey) bool { return k == idx }
						_, skipped := MustSucceed2(live.Write(ctx, frame(12), skipIdx))
						Expect(skipped).To(BeTrue())
						Expect(live.EndDomain(ctx, nil)).To(BeFalse())
						Expect(live.Close(ctx)).To(Succeed())
						Expect(read(ctx, data).Len()).To(Equal(int64(2)))
					},
				)
				It(
					"Should keep the last commit end until the next write",
					func(ctx SpecContext) {
						live := openManual(ctx)
						mustWrite(ctx, live, frame(10, 11))
						Expect(live.EndDomain(ctx, nil)).To(BeFalse())
						Expect(
							mustCommit(ctx, live),
						).To(Equal(11*telem.SecondTS + 1))
						Expect(live.Close(ctx)).To(Succeed())
					},
				)
				It(
					"Should end an index next to a persist writer on its data channel",
					func(ctx SpecContext) {
						live := openLive(ctx)
						cfg := config([]cesium.ChannelKey{data}, 1*telem.SecondTS)
						cfg.Bounded = true
						fill := MustSucceed(db.OpenWriter(ctx, cfg))
						mustWrite(ctx, live, frame(10, 11))
						Expect(live.EndDomain(ctx, nil)).To(BeFalse())
						Expect(fill.Close(ctx)).To(Succeed())
						Expect(live.Close(ctx)).To(Succeed())
					},
				)
				It("Should report a commit that fails", func(ctx SpecContext) {
					live := openLive(ctx)
					cfg := backfill(keys, 1*telem.SecondTS)
					w := MustSucceed(db.OpenWriter(ctx, cfg))
					mustWrite(ctx, w, frame(1, 30))
					Expect(w.EndDomain(ctx, nil)).Error().To(And(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(
							": held by another writer: validation error",
						)),
					))
					Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
					Expect(live.Close(ctx)).To(Succeed())
				})
				It(
					"Should commit the index and end nothing when skip holds a data "+
						"channel",
					func(ctx SpecContext) {
						live := openManual(ctx)
						mustWrite(ctx, live, frame(10, 11))
						skipData := func(k cesium.ChannelKey) bool { return k == data }
						Expect(live.EndDomain(ctx, skipData)).To(BeTrue())
						Expect(read(ctx, idx).Len()).To(Equal(int64(2)))
						Expect(read(ctx, data).Len()).To(BeZero())
						mustWrite(ctx, live, frame(12))
						mustCommit(ctx, live)
						Expect(live.Close(ctx)).To(Succeed())
						for _, key := range keys {
							series := read(ctx, key).Series
							Expect(series).To(HaveLen(1))
							Expect(series[0].Len()).To(Equal(int64(3)))
						}
					},
				)
				It(
					"Should commit the data that skip held at a later end of the "+
						"domain",
					func(ctx SpecContext) {
						live := openManual(ctx)
						mustWrite(ctx, live, frame(10, 11))
						skipData := func(k cesium.ChannelKey) bool { return k == data }
						Expect(live.EndDomain(ctx, skipData)).To(BeTrue())
						Expect(live.EndDomain(ctx, nil)).To(BeFalse())
						for _, key := range keys {
							Expect(read(ctx, key).Len()).To(Equal(int64(2)))
						}
						Expect(live.Close(ctx)).To(Succeed())
					},
				)
				It("Should end a domain only once", func(ctx SpecContext) {
					live := openLive(ctx)
					mustWrite(ctx, live, frame(10, 11))
					Expect(live.EndDomain(ctx, nil)).To(BeFalse())
					Expect(live.EndDomain(ctx, nil)).To(BeFalse())
					mustWrite(ctx, live, frame(20))
					mustCommit(ctx, live)
					Expect(live.Close(ctx)).To(Succeed())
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
							[]cesium.ChannelKey{idx2, text},
							10*telem.SecondTS,
						)))
						mustWrite(ctx, live, textFrame([]string{"a", "bb"}, 10, 11))
						Expect(live.EndDomain(ctx, nil)).To(BeFalse())
						mustWrite(ctx, live, textFrame([]string{"ccc"}, 20))
						mustCommit(ctx, live)
						Expect(live.Close(ctx)).To(Succeed())
						series := read(ctx, text).Series
						Expect(series).To(HaveLen(2))
						Expect(series[0]).To(MatchSeriesDataV("a", "bb"))
						Expect(series[1]).To(MatchSeriesDataV("ccc"))
					},
				)
				It(
					"Should start a new domain for a writer after another writer of its "+
						"domain ends it",
					func(ctx SpecContext) {
						first := openLive(ctx)
						mustWrite(ctx, first, frame(10, 11))
						mustCommit(ctx, first)
						second := MustSucceed(db.OpenWriter(
							ctx,
							config(keys, 10*telem.SecondTS),
						))
						mustWrite(ctx, second, frame(12))
						Expect(second.EndDomain(ctx, nil)).To(BeFalse())
						Expect(second.Close(ctx)).To(Succeed())
						mustWrite(ctx, first, frame(20, 21))
						mustCommit(ctx, first)
						Expect(first.Close(ctx)).To(Succeed())
						series := read(ctx, data).Series
						Expect(series).To(HaveLen(2))
						Expect(series[0]).To(MatchSeriesDataV[int64](10, 11, 12))
						Expect(series[1]).To(MatchSeriesDataV[int64](20, 21))
					},
				)
				It(
					"Should keep the domain of a group that does not write its index",
					func(ctx SpecContext) {
						stamps := MustSucceed(db.OpenWriter(ctx, config(
							[]cesium.ChannelKey{idx},
							10*telem.SecondTS,
						)))
						mustWrite(ctx, stamps, telem.MultiFrame(
							[]cesium.ChannelKey{idx},
							[]telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12)},
						))
						mustCommit(ctx, stamps)
						Expect(stamps.Close(ctx)).To(Succeed())
						dataOnly := MustSucceed(db.OpenWriter(ctx, config(
							[]cesium.ChannelKey{data},
							10*telem.SecondTS,
						)))
						valueFrame := func(values ...int64) telem.Frame[cesium.ChannelKey] {
							return telem.MultiFrame(
								[]cesium.ChannelKey{data},
								[]telem.Series{telem.NewSeriesV(values...)},
							)
						}
						mustWrite(ctx, dataOnly, valueFrame(1, 2))
						mustCommit(ctx, dataOnly)
						Expect(dataOnly.EndDomain(ctx, nil)).To(BeFalse())
						mustWrite(ctx, dataOnly, valueFrame(3))
						mustCommit(ctx, dataOnly)
						Expect(dataOnly.Close(ctx)).To(Succeed())
						series := read(ctx, data).Series
						Expect(series).To(HaveLen(1))
						Expect(series[0]).To(MatchSeriesDataV[int64](1, 2, 3))
					},
				)
				It(
					"Should store nothing for an unstored writer",
					func(ctx SpecContext) {
						cfg := config(keys, 10*telem.SecondTS)
						cfg.Unstored = true
						w := MustSucceed(db.OpenWriter(ctx, cfg))
						mustWrite(ctx, w, frame(10, 11))
						Expect(w.EndDomain(ctx, nil)).To(BeFalse())
						Expect(w.Close(ctx)).To(Succeed())
						Expect(read(ctx, data).Series).To(BeEmpty())
					},
				)
				It(
					"Should fail when the next sample falls in the ended domain",
					func(ctx SpecContext) {
						live := openLive(ctx)
						mustWrite(ctx, live, frame(10, 12))
						Expect(live.EndDomain(ctx, nil)).To(BeFalse())
						behind := And(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring("must not be before")),
						)
						Expect(live.Write(ctx, frame(11), nil)).Error().To(behind)
						Expect(live.Close(ctx)).To(behind)
					},
				)
			})

			Describe("Open Errors", func() {
				Specify("Channel that does not exist", func(ctx SpecContext) {
					key := GenerateChannelKey()
					Expect(db.OpenWriter(
						ctx,
						cesium.WriterConfig{
							Channels: []cesium.ChannelKey{key},
							Clock:    key,
							Start:    10 * telem.SecondTS,
						},
					)).Error().To(SatisfyAll(
						MatchError(channel.ErrNotFound),
						MatchError(
							fmt.Sprintf("channel <%d>: %v", key, channel.ErrNotFound),
						),
					))
				})
				Specify(
					"Encounters channel that does not exist after already successfully creating some writers",
					func(ctx SpecContext) {
						idx := GenerateChannelKey()
						data := GenerateChannelKey()
						missing := GenerateChannelKey()

						createWithIndex(ctx, db, idx, data, telem.Int64T)

						Expect(db.OpenWriter(
							ctx,
							cesium.WriterConfig{
								Channels: []cesium.ChannelKey{idx, missing},
								Clock:    idx,
								Start:    10 * telem.SecondTS,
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
					createWithIndex(ctx, db, idx, data, telem.Float32T)
				})

				Specify("Uneven Frame", func(ctx SpecContext) {
					w := MustSucceed(
						db.OpenWriter(ctx,
							cesium.WriterConfig{
								Channels: []cesium.ChannelKey{idx, data},
								Clock:    idx,
								Start:    10 * telem.SecondTS,
							}),
					)
					Expect(w.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{idx, data},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11, 12, 13),
							telem.NewSeriesV[float32](10, 11, 12),
						},
					),
						nil,
					)).Error().To(MatchError(validate.ErrValidation))
					Expect(
						w.Commit(ctx, nil),
					).Error().
						To(MatchError(validate.ErrValidation))
					err := w.Close(ctx)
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
							DataType: telem.TimestampT,
							IsIndex:  true,
						})
						keys = append(make([]cesium.ChannelKey, 0, 11), idxKey)
					)
					for range 10 {
						k := GenerateChannelKey()
						channels = append(channels, cesium.Channel{
							Key:      k,
							DataType: telem.Float32T,
							Index:    idxKey,
						})
						keys = append(keys, k)
					}
					Expect(db.CreateChannel(ctx, channels...)).To(Succeed())
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: keys,
						Clock:    idxKey,
						Start:    10 * telem.SecondTS,
					}))
					write := func(
						stamps ...telem.TimeStamp,
					) (cesium.Frame, bool, error) {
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
						return w.Write(ctx, telem.MultiFrame(keys, series), nil)
					}
					MustSucceed2(write(10*telem.SecondTS, 11*telem.SecondTS))
					mustCommit(ctx, w)
					matchOneError := And(
						MatchError(validate.ErrValidation),
						WithTransform(func(err error) int {
							return strings.Count(err.Error(), "must not be before")
						}, Equal(1)),
					)
					Expect(write(5*telem.SecondTS, 6*telem.SecondTS)).Error().
						To(matchOneError)
					Expect(w.Commit(ctx, nil)).Error().To(matchOneError)
					Expect(w.Close(ctx)).To(matchOneError)
				})

				Context("Missing Channel", func() {
					Specify(
						"Frame With Index Channel but without Data Channel",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(
								ctx,
								cesium.WriterConfig{
									Channels: []cesium.ChannelKey{idx, data},
									Clock:    idx,
									Start:    10 * telem.SecondTS,
								},
							))
							Expect(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{idx},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(10, 11, 12, 13),
								},
							), nil)).Error().To(MatchError(validate.ErrValidation))
							Expect(
								w.Commit(ctx, nil),
							).Error().
								To(MatchError(validate.ErrValidation))
							err := w.Close(ctx)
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
									Channels: []cesium.ChannelKey{idx, data},
									Clock:    idx,
									Start:    10 * telem.SecondTS,
								},
							))
							Expect(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{data},
								[]telem.Series{
									telem.NewSeriesV[float32](10, 11, 12, 13),
								},
							), nil)).Error().To(MatchError(validate.ErrValidation))
							Expect(
								w.Commit(ctx, nil),
							).Error().
								To(MatchError(validate.ErrValidation))
							err := w.Close(ctx)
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
								DataType: telem.TimestampT,
								IsIndex:  true,
							})
							data := make([]cesium.ChannelKey, count)
							series := make([]telem.Series, count)
							for i := range count {
								data[i] = GenerateChannelKey()
								channels = append(channels, cesium.Channel{
									Key:      data[i],
									DataType: telem.Float32T,
									Index:    index,
								})
								series[i] = telem.NewSeriesV[float32](1, 2)
							}
							Expect(db.CreateChannel(ctx, channels...)).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: append([]cesium.ChannelKey{index}, data...),
								Clock:    index,
								Start:    10 * telem.SecondTS,
							}))
							Expect(w.Write(ctx, telem.MultiFrame(data, series), nil)).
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
							Expect(w.Close(ctx)).To(MatchError(ContainSubstring(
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
							Channels: []cesium.ChannelKey{idx, data},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
						},
					))
					Expect(w.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{idx, idx},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11, 12, 13),
							telem.NewSeriesSecondsTSV(14, 15, 16, 17),
						},
					), nil)).Error().To(MatchError(validate.ErrValidation))
					Expect(
						w.Commit(ctx, nil),
					).Error().
						To(MatchError(validate.ErrValidation))
					Expect(w.Close(ctx)).Error().To(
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
			})

			Describe("Index Errors", func() {
				DescribeTableSubtree("Discontinuous Index", func(pointerLog bool) {
					var (
						db *cesium.DB
						// reports receives the errors that the pointer log database
						// hands to its error handler.
						reports chan error
					)
					BeforeEach(func(ctx SpecContext) {
						reports = make(chan error, 64)
						db = layoutDB(
							ctx,
							pointerLog,
							cesium.WithErrorHandler(func(err error) { reports <- err }),
						)
					})
					// dropped matches the report of a Close that dropped n samples that
					// a commit asked to store.
					dropped := func(n int) types.GomegaMatcher {
						return SatisfyAll(
							MatchError(index.ErrDiscontinuous),
							MatchError(ContainSubstring(
								"dropped %d of the samples that a commit",
								n,
							)),
						)
					}
					var (
						disc1      = GenerateChannelKey()
						disc1Index = GenerateChannelKey()
						disc2      = GenerateChannelKey()
						disc2Index = GenerateChannelKey()
					)
					Specify("Last sample is not the index", func(ctx SpecContext) {
						createWithIndex(ctx, db, disc1Index, disc1, telem.Int64T)
						w := MustSucceed(db.OpenWriter(
							ctx,
							cesium.WriterConfig{
								Channels: []cesium.ChannelKey{disc1Index},
								Clock:    disc1Index,
								Start:    10 * telem.SecondTS,
							},
						))

						By("Writing data to the index correctly")
						mustWrite(ctx, w, telem.MultiFrame(
							[]cesium.ChannelKey{disc1Index},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11, 12, 13),
							},
						))
						mustCommit(ctx, w)
						Expect(w.Close(ctx)).To(Succeed())

						By(
							"Writing data to channel where the last sample is not the index",
						)
						w = MustSucceed(db.OpenWriter(
							ctx,
							cesium.WriterConfig{
								Channels: []cesium.ChannelKey{disc1},
								Clock:    disc1Index,
								Start:    10 * telem.SecondTS,
							},
						))
						mustWrite(ctx, w, telem.MultiFrame(
							[]cesium.ChannelKey{disc1},
							[]telem.Series{
								telem.NewSeriesV[int64](1, 2, 3, 4, 5),
							},
						))
						By("Committing the samples that the index stamps")
						end := 13*telem.SecondTS + 1
						Expect(mustCommit(ctx, w)).To(Equal(end))
						Expect(mustCommit(ctx, w)).To(Equal(end))
						Expect(w.Close(ctx)).To(Succeed())
						if pointerLog {
							Expect(reports).To(Receive(dropped(1)))
							Expect(reports).ToNot(Receive())
						}
						Expect(MustSucceed(
							db.Read(ctx, telem.TimeRangeMax, disc1),
						).Get(disc1).Series).To(ConsistOf(
							MatchSeriesDataV[int64](1, 2, 3, 4),
						))
					})
					Specify("Index not defined at all", func(ctx SpecContext) {
						createWithIndex(ctx, db, disc2Index, disc2, telem.Int64T)
						w := MustSucceed(db.OpenWriter(
							ctx,
							cesium.WriterConfig{
								Channels: []cesium.ChannelKey{disc2},
								Clock:    disc2Index,
								Start:    10 * telem.SecondTS,
							},
						))
						mustWrite(ctx, w, telem.MultiFrame(
							[]cesium.ChannelKey{disc2},
							[]telem.Series{
								telem.NewSeriesV[int64](1, 2, 3, 4, 5),
							},
						))
						Expect(mustCommit(ctx, w)).To(Equal(10 * telem.SecondTS))
						Expect(mustCommit(ctx, w)).To(Equal(10 * telem.SecondTS))
						Expect(w.Close(ctx)).To(Succeed())
						Expect(w.Close(ctx)).To(Succeed())
						if pointerLog {
							Expect(reports).To(Receive(dropped(5)))
							Expect(reports).ToNot(Receive())
						}
						Expect(MustSucceed(
							db.Read(ctx, telem.TimeRangeMax, disc2),
						).Get(disc2).Series).To(BeEmpty())
					})
				}, Entry("old layout", false), Entry("pointer log", true))
				Context("Index Behind Written Data", func() {
					var (
						idx, data cesium.ChannelKey
						keys      []cesium.ChannelKey
					)
					BeforeEach(func(ctx SpecContext) {
						idx, data = GenerateChannelKey(), GenerateChannelKey()
						keys = []cesium.ChannelKey{idx, data}
						createWithIndex(ctx, db, idx, data, telem.Int64T)
					})
					open := func(ctx SpecContext, start telem.TimeStamp) *cesium.Writer {
						GinkgoHelper()
						return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: keys,
							Start:    start,
							Clock:    idx,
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
						Expect(SeriesAt(f, 0)).To(MatchSeriesData(
							telem.NewSeriesSecondsTSV(slices.Clone(stamps)...),
						))
					}
					It(
						"Should reject a backfill behind the data of a live writer",
						func(ctx SpecContext) {
							live := open(ctx, 100*telem.SecondTS)
							mustWrite(ctx, live, frame(100, 101))
							mustCommit(ctx, live)
							backfill := open(ctx, 10*telem.SecondTS)
							Expect(
								backfill.Write(ctx, frame(10, 11), nil),
							).Error().
								To(behind)
							Expect(backfill.Close(ctx)).To(behind)
							mustWrite(ctx, live, frame(102, 103))
							mustCommit(ctx, live)
							Expect(live.Close(ctx)).To(Succeed())
							expectStored(ctx, 100, 101, 102, 103)
						},
					)
					It("Should allow equal timestamps", func(ctx SpecContext) {
						w := open(ctx, 10*telem.SecondTS)
						mustWrite(ctx, w, frame(10, 10))
						mustWrite(ctx, w, frame(10, 11))
						mustCommit(ctx, w)
						Expect(w.Close(ctx)).To(Succeed())
						expectStored(ctx, 10, 10, 10, 11)
					})
					DescribeTable(
						"Should reject a single writer whose index goes back",
						func(ctx SpecContext, prior, rejected []telem.TimeStamp) {
							w := open(ctx, 10*telem.SecondTS)
							if len(prior) > 0 {
								mustWrite(ctx, w, frame(prior...))
								mustCommit(ctx, w)
							}
							Expect(
								w.Write(ctx, frame(rejected...), nil),
							).Error().
								To(behind)
							Expect(w.Close(ctx)).To(behind)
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
							Key:      dtErrKey,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
					)).To(Succeed())
					w := MustSucceed(db.OpenWriter(
						ctx,
						cesium.WriterConfig{
							Channels: []cesium.ChannelKey{dtErrKey},
							Clock:    dtErrKey,
							Start:    10 * telem.SecondTS,
						},
					))
					Expect(w.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{dtErrKey},
						[]telem.Series{
							telem.NewSeriesV[uint16](1, 2, 3, 4, 5),
						},
					), nil)).Error().To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(
							"channel <%d>: invalid data type, expected timestamp, got "+
								"uint16",
							dtErrKey,
						)),
					))
					Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
				})
			})

			Describe("Regressions", func() {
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
								Key:      index1,
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
							cesium.Channel{
								Key:      data1,
								DataType: telem.Int64T,
								Index:    index1,
							},
							cesium.Channel{
								Key:      data2,
								DataType: telem.Uint8T,
								Index:    index1,
							},
							cesium.Channel{
								Key:      data3,
								DataType: telem.Float32T,
								Index:    index1,
							},
						)).To(Succeed())

						now := telem.Now()
						start := now
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{index1, data1, data2, data3},
							Clock:    index1,
							Start:    now,
						}))

						var sampleCount int64 = 1e4
						for i := range sampleCount {
							now = telem.Now()
							mustWrite(ctx, w, telem.MultiFrame(
								[]cesium.ChannelKey{index1, data1, data2, data3},
								[]telem.Series{
									telem.NewSeriesV(now),
									telem.NewSeriesV(i),
									telem.NewSeriesV(uint8(i)),
									telem.NewSeriesV(float32(i)),
								},
							))
							mustCommit(ctx, w)
						}
						Expect(w.Close(ctx)).To(Succeed())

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
										DataType: telem.TimestampT,
										IsIndex:  true,
									},
								),
							).To(Succeed())
							w := MustSucceed(
								db.OpenWriter(
									ctx,
									cesium.WriterConfig{
										Channels: []channel.Key{key},
										Clock:    key,
										Start:    10 * telem.SecondTS,
									},
								),
							)
							Expect(w.Close(ctx)).To(Succeed())
							Expect(w.Close(ctx)).To(Succeed())
							Expect(
								w.Write(
									ctx,
									telem.UnaryFrame(
										key,
										telem.NewSeriesV[int64](1, 2, 3),
									),
									nil,
								),
							).Error().
								To(MatchError(cesium.ErrWriterClosed))
							Expect(
								w.Commit(ctx, nil),
							).Error().
								To(MatchError(cesium.ErrWriterClosed))
						},
					)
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
									DataType: telem.TimestampT,
									IsIndex:  true,
								},
							),
						).To(Succeed())
						w := MustSucceed(
							db.OpenWriter(
								ctx,
								cesium.WriterConfig{
									Channels: []channel.Key{k},
									Clock:    k,
									Start:    10 * telem.SecondTS,
								},
							),
						)
						Expect(w.Close(ctx)).To(Succeed())
						Expect(w.Close(ctx)).To(Succeed())
						Expect(
							w.Write(
								ctx,
								telem.UnaryFrame(k, telem.NewSeriesV[int64](1, 2, 3)),
								nil,
							),
						).Error().
							To(MatchError(cesium.ErrWriterClosed))
						Expect(
							w.Commit(ctx, nil),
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
									Key:      key,
									DataType: telem.TimestampT,
									IsIndex:  true,
								},
							),
						).To(Succeed())
						Expect(subDB.Close(ctx)).To(Succeed())
						Expect(subDB.OpenWriter(
							ctx,
							cesium.WriterConfig{
								Start:    0,
								Channels: []cesium.ChannelKey{key},
								Clock:    key,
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
								Key:      key,
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
						),
					).To(Succeed())
					Expect(subDB.Close(ctx)).To(Succeed())
					Expect(write(
						ctx, subDB,
						0,
						telem.MultiFrame(
							[]cesium.ChannelKey{key},
							[]telem.Series{telem.NewSeriesV[int64](1, 2, 3)},
						),
					)).To(MatchError(cesium.ErrDBClosed))
					Expect(writeSeries(
						ctx, subDB,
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
				Channels: keys,
				Start:    start,
				Clock:    indexKey,
			}))
			mustWrite(ctx, w, telem.MultiFrame(keys, series))
			mustCommit(ctx, w)
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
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
		BeforeEach(func() {
			DeferCleanup(func() { db, onPersist, persistErr = nil, nil, nil })
		})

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
			createWithIndex(ctx, db, indexKey, dataKey, telem.Int64T)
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

		openWriter := func(ctx context.Context) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Start:    10 * telem.SecondTS,
				Clock:    indexKey,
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
			w := openWriter(ctx)
			for i := range 3 {
				mustWrite(ctx, w, frame(10+i))
				mustCommit(ctx, w)
				Expect(w.Sync(ctx)).To(Succeed())
			}
			Expect(w.Close(ctx)).To(Succeed())
			Expect(len(counts)).To(BeNumerically(">=", 6))
			for _, c := range counts {
				Expect(c[0]).To(Equal(c[1]))
			}
			Expect(count(ctx, indexKey)).To(Equal(int64(3)))
			Expect(count(ctx, dataKey)).To(Equal(int64(3)))
		})

		It("Should show the index and data together across two writers of one domain",
			func(ctx SpecContext) {
				var counts [][2]int64
				onPersist = func() {
					counts = append(counts, [2]int64{
						count(ctx, indexKey),
						count(ctx, dataKey),
					})
				}
				first := openWriter(ctx)
				mustWrite(ctx, first, frame(10))
				mustCommit(ctx, first)
				Expect(first.Sync(ctx)).To(Succeed())
				// second commits to the domain that first wrote.
				second := openWriter(ctx)
				mustWrite(ctx, second, frame(11))
				mustCommit(ctx, second)
				Expect(second.Sync(ctx)).To(Succeed())
				Expect(count(ctx, indexKey)).To(Equal(int64(2)))
				Expect(count(ctx, dataKey)).To(Equal(int64(2)))
				Expect(second.Close(ctx)).To(Succeed())
				// first commits to the same domain again.
				mustWrite(ctx, first, frame(12))
				mustCommit(ctx, first)
				Expect(first.Sync(ctx)).To(Succeed())
				Expect(first.Close(ctx)).To(Succeed())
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
				w := openWriter(ctx)
				mustWrite(ctx, w, frame(10))
				mustCommit(ctx, w)
				Expect(w.Sync(ctx)).To(MatchError(errPersist))
				// The commit published what it committed, so nothing waits on a
				// publish.
				Expect(count(ctx, indexKey)).To(Equal(int64(1)))
				Expect(count(ctx, dataKey)).To(Equal(int64(1)))
				Expect(w.Close(ctx)).To(MatchError(errPersist))
				Expect(count(ctx, indexKey)).To(Equal(int64(1)))
				Expect(count(ctx, dataKey)).To(Equal(int64(1)))
			})

		It("Should never show an index sample before its data to a concurrent reader",
			func(ctx SpecContext) {
				const writes = 2000
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Start:    10 * telem.SecondTS,
					Clock:    indexKey,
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
					mustWrite(ctx, w, frame(10+i))
					mustCommit(ctx, w)
				}
				close(done)
				wg.Wait()
				Expect(w.Close(ctx)).To(Succeed())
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
// to stored state. Consumers compare alignments only inside one domain index, so a step
// to another domain index, down included, starts another stretch.
type alignmentObserver struct {
	// upper records, per channel and domain index, the alignment one past the last
	// observed sample.
	upper map[cesium.ChannelKey]map[uint32]telem.Alignment
	// paired counts the sibling comparisons made, guarding against a spec that streams
	// only single-channel frames and therefore asserts nothing.
	paired int
}

func newAlignmentObserver() *alignmentObserver {
	return &alignmentObserver{
		upper: make(map[cesium.ChannelKey]map[uint32]telem.Alignment),
	}
}

// observe asserts that every channel in fr carries the same alignment and that no
// channel regressed below what has already been observed for it in the same domain
// index.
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
		domains, ok := o.upper[key]
		if !ok {
			domains = make(map[uint32]telem.Alignment)
			o.upper[key] = domains
		}
		domain := ser.Alignment.DomainIndex()
		if prev, ok := domains[domain]; ok {
			Expect(ser.Alignment).To(BeNumerically(">=", prev),
				"channel %d regressed from %v to %v", key, prev, ser.Alignment)
		}
		domains[domain] = ser.AlignmentBounds().Upper
	}
}

var _ = Describe("Writer on each layout", func() {
	DescribeTable(
		"Should return the start of a writer from a commit before its first write",
		func(ctx SpecContext, opts ...cesium.Option) {
			db := mustOpenDBOnFS(ctx, fs.NewMem(), opts...)
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			createWithIndex(ctx, db, idx, data, telem.Int64T)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock:    idx,
				Channels: []cesium.ChannelKey{idx, data},
				Start:    10 * telem.SecondTS,
			}))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(10 * telem.SecondTS))
			Expect(w.Close(ctx)).To(Succeed())
		},
		Entry("on the old layout"),
		Entry("on the pointer log", cesium.WithPointerLog()),
	)

	DescribeTable("Should write through a writer that lists a key twice, and free the "+
		"key at its close",
		func(ctx SpecContext, clock bool, opts ...cesium.Option) {
			db := DeferCloseContext(openDBOnFS(ctx, fs.NewMem(), opts...))
			stop := StartRun(db.Run)
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			createWithIndex(ctx, db, idx, data, telem.Int64T)
			listed := []cesium.ChannelKey{idx, data, data}
			if clock {
				listed = []cesium.ChannelKey{data, idx, idx}
			}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock:    idx,
				Channels: listed,
				Start:    10 * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{idx, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](1, 2),
				},
			), nil))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
			Expect(w.Close(ctx)).To(Succeed())
			values := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data)
			Expect(values.Series).To(HaveLen(1))
			Expect(values.Series[0]).To(MatchSeriesDataV[int64](1, 2))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		},
		Entry("a data key on the old layout", false),
		Entry("the clock on the old layout", true),
		Entry("a data key on the pointer log", false, cesium.WithPointerLog()),
		Entry("the clock on the pointer log", true, cesium.WithPointerLog()),
	)
})

var _ = Describe("Writer commit at the stamp of its last commit", func() {
	var (
		db        *cesium.DB
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
	)
	BeforeEach(func() {
		DeferCleanup(func() { db = nil })
	})
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, fs.NewMem())
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		createWithIndex(ctx, db, idx, data, telem.Int64T)
		keys = []cesium.ChannelKey{idx, data}
	})
	frame := func(s telem.TimeStamp, v int64) cesium.Frame {
		return telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(s),
			telem.NewSeriesV(v),
		})
	}
	open := func(ctx SpecContext) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    20 * telem.SecondTS,
		}))
	}
	read := func(ctx SpecContext) ([]telem.TimeStamp, []int64) {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
		stamps := make([]telem.TimeStamp, 0, fr.Get(idx).Len())
		values := make([]int64, 0, fr.Get(data).Len())
		for _, s := range fr.Get(idx).Series {
			stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
		}
		for _, s := range fr.Get(data).Series {
			values = append(values, s.Unmarshal[int64]()...)
		}
		return stamps, values
	}

	It("Should commit the samples it wrote at that stamp", func(ctx SpecContext) {
		w := open(ctx)
		mustWrite(ctx, w, frame(20, 1))
		Expect(mustCommit(ctx, w)).To(Equal(20*telem.SecondTS + 1))
		mustWrite(ctx, w, frame(20, 2))
		Expect(mustCommit(ctx, w)).To(Equal(20*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(Succeed())
		stamps, values := read(ctx)
		Expect(
			stamps,
		).To(Equal([]telem.TimeStamp{20 * telem.SecondTS, 20 * telem.SecondTS}))
		Expect(values).To(Equal([]int64{1, 2}))
	})

	It(
		"Should commit the data that a skipped index held back at that stamp",
		func(ctx SpecContext) {
			w := open(ctx)
			mustWrite(ctx, w, frame(20, 1))
			Expect(mustCommit(ctx, w)).To(Equal(20*telem.SecondTS + 1))
			mustWrite(ctx, w, frame(20, 2))
			skipIdx := func(k cesium.ChannelKey) bool { return k == idx }
			_, skipped := MustSucceed2(w.Write(ctx, frame(21, 3), skipIdx))
			Expect(skipped).To(BeTrue())
			MustSucceed2(w.Commit(ctx, nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			stamps, values := read(ctx)
			Expect(
				stamps,
			).To(Equal([]telem.TimeStamp{20 * telem.SecondTS, 20 * telem.SecondTS}))
			Expect(values).To(Equal([]int64{1, 2}))
		},
	)
})

var _ = Describe("Writer commit over another writer's commit", func() {
	var (
		db        *cesium.DB
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
	)
	BeforeEach(func() {
		DeferCleanup(func() { db = nil })
	})
	create := func(ctx SpecContext, opts ...cesium.Option) {
		GinkgoHelper()
		db = mustOpenDBOnFS(ctx, fs.NewMem(), opts...)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		createWithIndex(ctx, db, idx, data, telem.Int64T)
		keys = []cesium.ChannelKey{idx, data}
	}
	frame := func(s telem.TimeStamp) cesium.Frame {
		return telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(s),
			telem.NewSeriesV(int64(s)),
		})
	}
	open := func(ctx SpecContext, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    start * telem.SecondTS,
		}))
	}
	read := func(ctx SpecContext, tr telem.TimeRange) ([]telem.TimeStamp, []int64) {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, tr, keys...))
		stamps := make([]telem.TimeStamp, 0, fr.Get(idx).Len())
		values := make([]int64, 0, fr.Get(data).Len())
		for _, s := range fr.Get(idx).Series {
			stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
		}
		for _, s := range fr.Get(data).Series {
			values = append(values, s.Unmarshal[int64]()...)
		}
		return stamps, values
	}

	DescribeTable(
		"Should leave a commit that another writer's commit stored",
		func(ctx SpecContext, opts ...cesium.Option) {
			create(ctx, opts...)
			w1 := open(ctx, 10)
			mustWrite(ctx, w1, frame(10))
			w2 := open(ctx, 20)
			mustWrite(ctx, w2, frame(20))
			Expect(mustCommit(ctx, w2)).To(Equal(20*telem.SecondTS + 1))
			mustWrite(ctx, w2, frame(21))
			Expect(mustCommit(ctx, w1)).To(Equal(10*telem.SecondTS + 1))
			Expect(mustCommit(ctx, w2)).To(Equal(21*telem.SecondTS + 1))
			Expect(w1.Close(ctx)).To(Succeed())
			Expect(w2.Close(ctx)).To(Succeed())
			stamps, values := read(ctx, telem.TimeRangeMax)
			Expect(stamps).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS,
				20 * telem.SecondTS,
				21 * telem.SecondTS,
			}))
			Expect(values).To(Equal([]int64{10, 20, 21}))
		},
		Entry("when the shared domain's last commit reaches the end"),
		Entry(
			"when the shared domain rolled over to a file that starts after the end",
			cesium.WithFileSizeCap(8*telem.Byte),
		),
	)

	It(
		"Should commit the samples that another writer's commit stored with an earlier end",
		func(ctx SpecContext) {
			create(ctx)
			w1 := open(ctx, 5)
			mustWrite(ctx, w1, frame(5))
			w2 := open(ctx, 10)
			mustWrite(ctx, w2, frame(10))
			Expect(mustCommit(ctx, w1)).To(Equal(5*telem.SecondTS + 1))
			Expect(mustCommit(ctx, w2)).To(Equal(10*telem.SecondTS + 1))
			stamps, values := read(ctx, (6 * telem.SecondTS).Range(11*telem.SecondTS))
			Expect(stamps).To(Equal([]telem.TimeStamp{10 * telem.SecondTS}))
			Expect(values).To(Equal([]int64{10}))
			Expect(w1.Close(ctx)).To(Succeed())
			Expect(w2.Close(ctx)).To(Succeed())
		},
	)
})

// matchDiscontinuous matches an error that wraps index.ErrDiscontinuous and holds msg.
func matchDiscontinuous(msg string) OmegaMatcher {
	return SatisfyAll(
		MatchError(index.ErrDiscontinuous),
		MatchError(ContainSubstring(msg)),
	)
}

var _ = Describe("Writer Commit on a shared claim", func() {
	var (
		db          *cesium.DB
		index, data cesium.ChannelKey
		// reports receives the errors that the writers of db report.
		reports chan error
	)
	BeforeEach(func() {
		DeferCleanup(func() { db, reports = nil, nil })
	})
	BeforeEach(func(ctx SpecContext) {
		reports = make(chan error, 64)
		db = mustOpenDBOnFS(
			ctx,
			fs.NewMem(),
			cesium.WithErrorHandler(func(err error) { reports <- err }),
		)
		index, data = GenerateChannelKey(), GenerateChannelKey()
		createWithIndex(ctx, db, index, data, telem.Int64T)
	})
	config := func(start telem.TimeStamp) cesium.WriterConfig {
		return cesium.WriterConfig{
			Channels: []cesium.ChannelKey{index, data},
			Clock:    index,
			Start:    start,
		}
	}
	frameAt := func(seconds ...telem.TimeStamp) cesium.Frame {
		values := make([]int64, len(seconds))
		for i, s := range seconds {
			values[i] = int64(s)
		}
		return telem.MultiFrame([]cesium.ChannelKey{index, data}, []telem.Series{
			telem.NewSeriesSecondsTSV(seconds...),
			telem.NewSeriesV(values...),
		})
	}
	// span returns the time range of the one series that key stores.
	span := func(ctx context.Context, key cesium.ChannelKey) telem.TimeRange {
		GinkgoHelper()
		series := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)
		Expect(series.Series).To(HaveLen(1))
		return series.Series[0].TimeRange
	}
	values := func(
		ctx context.Context,
		tr telem.TimeRange,
		key cesium.ChannelKey,
	) []int64 {
		GinkgoHelper()
		series := MustSucceed(db.Read(ctx, tr, key)).Get(key)
		out := make([]int64, 0, series.Len())
		for _, s := range series.Series {
			out = append(out, s.Unmarshal[int64]()...)
		}
		return out
	}
	// backfill writes key alone at the stamps 2s and 3s that another holder wrote, and
	// commits.
	backfill := func(ctx context.Context, key cesium.ChannelKey) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{key},
			Clock:    index,
			Start:    2 * telem.SecondTS,
		}))
		mustWrite(ctx, w, telem.UnaryFrame(key, telem.NewSeriesV[int64](20, 30)))
		Expect(mustCommit(ctx, w)).To(Equal(3*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(Succeed())
	}

	It(
		"Should leave the data that another holder wrote to its own commit when a third "+
			"holder's commit stored the index",
		func(ctx SpecContext) {
			a := MustSucceed(db.OpenWriter(ctx, config(1*telem.SecondTS)))
			b := MustSucceed(db.OpenWriter(ctx, config(2*telem.SecondTS)))
			c := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index},
				Clock:    index,
				Start:    4 * telem.SecondTS,
			}))
			mustWrite(ctx, a, frameAt(1))
			mustWrite(ctx, b, frameAt(2))
			mustWrite(ctx, c, telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(4)))
			Expect(mustCommit(ctx, c)).To(Equal(4*telem.SecondTS + 1))
			Expect(mustCommit(ctx, a)).To(Equal(1*telem.SecondTS + 1))
			fr := MustSucceed(db.Read(ctx, telem.NewRangeSeconds(2, 3), data))
			Expect(fr.Get(data).Len()).To(BeZero())
			Expect(mustCommit(ctx, b)).To(Equal(2*telem.SecondTS + 1))
			fr = MustSucceed(db.Read(ctx, telem.NewRangeSeconds(2, 3), data))
			Expect(fr.Get(data).Len()).To(Equal(int64(1)))
			Expect(c.Close(ctx)).To(Succeed())
			Expect(b.Close(ctx)).To(Succeed())
			Expect(a.Close(ctx)).To(Succeed())
		},
	)

	It("Should store the data channel of each holder at the stamps of its samples",
		func(ctx SpecContext) {
			y, z := GenerateChannelKey(), GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: y, Index: index, DataType: telem.Int64T},
				cesium.Channel{Key: z, Index: index, DataType: telem.Int64T},
			)).To(Succeed())
			open := func(key cesium.ChannelKey, start telem.TimeStamp) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{index, key},
					Clock:    index,
					Start:    start,
				}))
			}
			a, b := open(y, 1*telem.SecondTS), open(z, 2*telem.SecondTS)
			mustWrite(ctx, a, telem.MultiFrame(
				[]cesium.ChannelKey{index, y},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(1),
					telem.NewSeriesV[int64](1),
				},
			))
			mustWrite(ctx, b, telem.MultiFrame(
				[]cesium.ChannelKey{index, z},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(2, 3),
					telem.NewSeriesV[int64](2, 3),
				},
			))
			Expect(mustCommit(ctx, a)).To(Equal(1*telem.SecondTS + 1))
			Expect(mustCommit(ctx, b)).To(Equal(3*telem.SecondTS + 1))
			Expect(b.Close(ctx)).To(Succeed())
			Expect(a.Close(ctx)).To(Succeed())
			Expect(values(ctx, telem.TimeRangeMax, y)).To(Equal([]int64{1}))
			Expect(values(ctx, telem.NewRangeSeconds(1, 2), y)).To(Equal([]int64{1}))
			Expect(values(ctx, telem.NewRangeSeconds(2, 4), y)).To(BeEmpty())
			Expect(values(ctx, telem.NewRangeSeconds(0, 3), y)).To(Equal([]int64{1}))
			Expect(values(ctx, telem.TimeRangeMax, z)).To(Equal([]int64{2, 3}))
			Expect(values(ctx, telem.NewRangeSeconds(2, 4), z)).To(Equal([]int64{2, 3}))
			Expect(values(ctx, telem.NewRangeSeconds(3, 4), z)).To(Equal([]int64{3}))
			Expect(
				span(ctx, y),
			).To(Equal((1 * telem.SecondTS).Range(1*telem.SecondTS + 1)))
			Expect(
				span(ctx, z),
			).To(Equal((2 * telem.SecondTS).Range(3*telem.SecondTS + 1)))
			backfill(ctx, y)
			Expect(values(ctx, telem.TimeRangeMax, y)).To(Equal([]int64{1, 20, 30}))
			Expect(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index},
				Clock:    index,
				Start:    2 * telem.SecondTS,
			})).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"cannot open writer because there is already data",
				)),
			))
		})

	It("Should end a holder's data channel at its own samples beside a holder that "+
		"writes only the index",
		func(ctx SpecContext) {
			a := MustSucceed(db.OpenWriter(ctx, config(1*telem.SecondTS)))
			b := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index},
				Clock:    index,
				Start:    2 * telem.SecondTS,
			}))
			mustWrite(ctx, a, frameAt(1))
			mustWrite(ctx, b, telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(2, 3)))
			Expect(mustCommit(ctx, a)).To(Equal(1*telem.SecondTS + 1))
			Expect(mustCommit(ctx, b)).To(Equal(3*telem.SecondTS + 1))
			Expect(b.Close(ctx)).To(Succeed())
			Expect(a.Close(ctx)).To(Succeed())
			Expect(span(ctx, index)).
				To(Equal((1 * telem.SecondTS).Range(3*telem.SecondTS + 1)))
			Expect(span(ctx, data)).
				To(Equal((1 * telem.SecondTS).Range(1*telem.SecondTS + 1)))
			backfill(ctx, data)
			Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{1, 20, 30}))
		})

	It("Should keep the end of the last commit when another holder ended the domain "+
		"of the samples that a skipped index held back",
		func(ctx SpecContext) {
			a := MustSucceed(db.OpenWriter(ctx, config(10*telem.SecondTS)))
			b := MustSucceed(db.OpenWriter(ctx, config(10*telem.SecondTS)))
			mustWrite(ctx, a, frameAt(10, 11))
			Expect(mustCommit(ctx, a)).To(Equal(11*telem.SecondTS + 1))
			mustWrite(ctx, a, frameAt(12))
			skipIndex := func(k cesium.ChannelKey) bool { return k == index }
			end, skipped := MustSucceed2(a.Commit(ctx, skipIndex))
			Expect(skipped).To(BeTrue())
			Expect(end).To(BeZero())
			mustWrite(ctx, b, frameAt(13))
			Expect(MustSucceed(b.EndDomain(ctx, nil))).To(BeFalse())
			Expect(mustCommit(ctx, a)).To(Equal(11*telem.SecondTS + 1))
			Expect(mustCommit(ctx, a)).To(Equal(11*telem.SecondTS + 1))
			Expect(a.Close(ctx)).To(Succeed())
			Expect(b.Close(ctx)).To(Succeed())
			Expect(values(ctx, telem.TimeRangeMax, data)).
				To(Equal([]int64{10, 11, 12, 13}))
			Expect(reports).ToNot(Receive())
		})

	It("Should store the held sample of a closed writer at a commit with no new "+
		"samples of another holder, once the index stamps it",
		func(ctx SpecContext) {
			a := MustSucceed(db.OpenWriter(ctx, config(10*telem.SecondTS)))
			mustWrite(ctx, a, frameAt(10, 11, 12))
			Expect(mustCommit(ctx, a)).To(Equal(12*telem.SecondTS + 1))
			d := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{data},
				Clock:    index,
				Start:    13 * telem.SecondTS,
			}))
			mustWrite(ctx, d, telem.UnaryFrame(data, telem.NewSeriesV[int64](130)))
			MustSucceed2(d.Commit(ctx, nil))
			Expect(d.Close(ctx)).To(Succeed())
			c := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index},
				Clock:    index,
				Start:    13 * telem.SecondTS,
			}))
			mustWrite(ctx, c, telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(13)))
			Expect(mustCommit(ctx, c)).To(Equal(13*telem.SecondTS + 1))
			Expect(values(ctx, telem.NewRangeSeconds(13, 14), data)).To(BeEmpty())
			end, skipped := MustSucceed2(a.Commit(ctx, nil))
			Expect(skipped).To(BeFalse())
			Expect(end).To(Equal(12*telem.SecondTS + 1))
			Expect(values(ctx, telem.NewRangeSeconds(13, 14), data)).
				To(Equal([]int64{130}))
			Expect(c.Close(ctx)).To(Succeed())
			Expect(a.Close(ctx)).To(Succeed())
			Expect(reports).ToNot(Receive())
		})

	It("Should store the held sample of a closed writer at a commit of a holder that "+
		"wrote nothing, once the index stamps it",
		func(ctx SpecContext) {
			a := MustSucceed(db.OpenWriter(ctx, config(10*telem.SecondTS)))
			c := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index},
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			mustWrite(ctx, c, telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(10)))
			Expect(mustCommit(ctx, c)).To(Equal(10*telem.SecondTS + 1))
			d := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{data},
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			mustWrite(ctx, d, telem.UnaryFrame(data, telem.NewSeriesV[int64](100, 110)))
			MustSucceed2(d.Commit(ctx, nil))
			Expect(d.Close(ctx)).To(Succeed())
			mustWrite(ctx, c, telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(11)))
			Expect(mustCommit(ctx, c)).To(Equal(11*telem.SecondTS + 1))
			Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{100}))
			end, skipped := MustSucceed2(a.Commit(ctx, nil))
			Expect(skipped).To(BeFalse())
			Expect(end).To(Equal(10 * telem.SecondTS))
			Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{100, 110}))
			Expect(c.Close(ctx)).To(Succeed())
			Expect(a.Close(ctx)).To(Succeed())
			Expect(reports).ToNot(Receive())
		})

	It("Should end a holder's data channel inside its index domain when another "+
		"holder ended the domain",
		func(ctx SpecContext) {
			y, z := GenerateChannelKey(), GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: y, Index: index, DataType: telem.Int64T},
				cesium.Channel{Key: z, Index: index, DataType: telem.Int64T},
			)).To(Succeed())
			open := func(key cesium.ChannelKey, start telem.TimeStamp) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{index, key},
					Clock:    index,
					Start:    start,
				}))
			}
			a, b := open(y, 1*telem.SecondTS), open(z, 2*telem.SecondTS)
			mustWrite(ctx, a, telem.MultiFrame(
				[]cesium.ChannelKey{index, y},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(1),
					telem.NewSeriesV[int64](1),
				},
			))
			mustWrite(ctx, b, telem.MultiFrame(
				[]cesium.ChannelKey{index, z},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(2, 3),
					telem.NewSeriesV[int64](2, 3),
				},
			))
			Expect(mustCommit(ctx, b)).To(Equal(3*telem.SecondTS + 1))
			Expect(MustSucceed(b.EndDomain(ctx, nil))).To(BeFalse())
			mustWrite(ctx, b, telem.MultiFrame(
				[]cesium.ChannelKey{index, z},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(5),
					telem.NewSeriesV[int64](5),
				},
			))
			Expect(mustCommit(ctx, b)).To(Equal(5*telem.SecondTS + 1))
			Expect(mustCommit(ctx, a)).To(Equal(1*telem.SecondTS + 1))
			Expect(b.Close(ctx)).To(Succeed())
			Expect(a.Close(ctx)).To(Succeed())
			fr := MustSucceed(db.Read(ctx, telem.NewRangeSeconds(0, 4), y))
			Expect(fr.Get(y).Len()).To(Equal(int64(1)))
		})

	It(
		"Should store only the data that the index stamps at a commit, and the data of a "+
			"writer of the data alone once the index stamps it",
		func(ctx SpecContext) {
			s := MustSucceed(db.OpenWriter(ctx, config(10*telem.SecondTS)))
			d := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{data},
				Clock:    index,
				Start:    12 * telem.SecondTS,
			}))
			mustWrite(ctx, s, frameAt(10, 11))
			mustWrite(ctx, d, telem.UnaryFrame(data, telem.NewSeriesV[int64](120)))
			Expect(mustCommit(ctx, s)).To(Equal(11*telem.SecondTS + 1))
			Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{10, 11}))
			c := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index},
				Clock:    index,
				Start:    12 * telem.SecondTS,
			}))
			mustWrite(ctx, c, telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(12)))
			Expect(mustCommit(ctx, c)).To(Equal(12*telem.SecondTS + 1))
			Expect(mustCommit(ctx, d)).To(Equal(12*telem.SecondTS + 1))
			Expect(c.Close(ctx)).To(Succeed())
			Expect(d.Close(ctx)).To(Succeed())
			Expect(s.Close(ctx)).To(Succeed())
			Expect(values(ctx, telem.TimeRangeMax, data)).
				To(Equal([]int64{10, 11, 120}))
			Expect(values(ctx, telem.NewRangeSeconds(12, 13), data)).
				To(Equal([]int64{120}))
		},
	)

	// stampIndex writes the stamps of each group to the index through its own writer,
	// starting at the first stamp, and commits. Each writer stays open until the spec
	// ends.
	stampIndex := func(ctx SpecContext, groups ...[]telem.TimeStamp) {
		GinkgoHelper()
		for _, stamps := range groups {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index},
				Clock:    index,
				Start:    stamps[0] * telem.SecondTS,
			}))
			DeferCleanup(func() { Expect(w.Close(ctx)).To(Succeed()) })
			end := stamps[len(stamps)-1]*telem.SecondTS + 1
			mustWrite(
				ctx,
				w,
				telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(stamps...)),
			)
			Expect(mustCommit(ctx, w)).To(Equal(end))
		}
	}
	// dataAt opens a writer of the data channel alone from start.
	dataAt := func(ctx SpecContext, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{data},
			Clock:    index,
			Start:    start,
		}))
	}
	dataFrame := func(values ...int64) cesium.Frame {
		return telem.UnaryFrame(data, telem.NewSeriesV(values...))
	}

	DescribeTable("Should drop the writes of a writer of the data alone that joins a "+
		"shared domain at stamps that are not its own, with one report, and commit the "+
		"domain through its last sample at the drop",
		func(
			ctx SpecContext,
			dStart, eStart telem.TimeStamp,
			first []int64,
			end, eEnd telem.TimeStamp,
		) {
			stampIndex(
				ctx,
				[]telem.TimeStamp{10, 11, 12},
				[]telem.TimeStamp{20, 21, 22},
			)
			d, e := dataAt(ctx, dStart), dataAt(ctx, eStart)
			mustWrite(ctx, d, dataFrame(first...))
			dropped := mustWrite(ctx, e, dataFrame(999)).Get(data).Series
			Expect(dropped).To(HaveLen(1))
			Expect(dropped[0]).To(MatchSeriesDataV[int64](999))
			mustWrite(ctx, d, dataFrame(1000))
			Expect(mustCommit(ctx, d)).To(Equal(end))
			Expect(mustCommit(ctx, e)).To(Equal(eEnd))
			Expect(e.Close(ctx)).To(Succeed())
			Expect(d.Close(ctx)).To(Succeed())
			Expect(reports).To(Receive(matchDiscontinuous("dropped the samples")))
			Expect(reports).ToNot(Receive())
			Expect(values(ctx, telem.TimeRangeMax, data)).
				To(Equal(append(first, 1000)))
			Expect(values(ctx, (end - 1).Range(end), data)).To(Equal([]int64{1000}))
		},
		Entry(
			"from a start before the domain, where the index stamps samples",
			20*telem.SecondTS,
			10*telem.SecondTS,
			[]int64{200},
			21*telem.SecondTS+1,
			20*telem.SecondTS+1,
		),
		Entry(
			"from a start before the domain, where the index stamps no sample",
			20*telem.SecondTS,
			15*telem.SecondTS,
			[]int64{200},
			21*telem.SecondTS+1,
			20*telem.SecondTS+1,
		),
		Entry(
			"from a start between two stamps before the domain",
			12*telem.SecondTS,
			10*telem.SecondTS+500*telem.MillisecondTS,
			[]int64{120},
			20*telem.SecondTS+1,
			12*telem.SecondTS+1,
		),
		Entry(
			"from a start after the stamp of the next position",
			10*telem.SecondTS,
			15*telem.SecondTS,
			[]int64{100},
			11*telem.SecondTS+1,
			10*telem.SecondTS+1,
		),
		Entry(
			"from a start between two stamps in the domain",
			10*telem.SecondTS,
			15*telem.SecondTS,
			[]int64{100, 110, 120},
			20*telem.SecondTS+1,
			12*telem.SecondTS+1,
		),
	)

	It("Should stream a dropped write at an alignment that no stored sample takes",
		func(ctx SpecContext) {
			c := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index},
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			mustWrite(
				ctx,
				c,
				telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(10, 11)),
			)
			d, x := dataAt(ctx, 11*telem.SecondTS), dataAt(ctx, 10*telem.SecondTS)
			stored := mustWrite(ctx, d, dataFrame(1)).Get(data).Series[0].Alignment
			dropped := mustWrite(ctx, x, dataFrame(5)).Get(data).Series[0].Alignment
			Expect(dropped.DomainIndex()).ToNot(Equal(stored.DomainIndex()))
			Expect(mustWrite(ctx, d, dataFrame(2)).Get(data).Series[0].Alignment).
				To(Equal(stored.AddSamples(1)))
			Expect(x.Close(ctx)).To(Succeed())
			Expect(d.Close(ctx)).To(Succeed())
			Expect(c.Close(ctx)).To(Succeed())
			Expect(reports).To(Receive(matchDiscontinuous("dropped the samples")))
			Expect(reports).ToNot(Receive())
		})

	It("Should stream each later dropped write of a writer at the next alignment of "+
		"the domain of its first drop",
		func(ctx SpecContext) {
			low := MustSucceed(db.OpenWriter(ctx, config(11*telem.SecondTS)))
			lowFirst := mustWrite(ctx, low, frameAt(11)).Get(data).Series[0].Alignment
			high := dataAt(ctx, 10*telem.SecondTS)
			first := mustWrite(ctx, high, dataFrame(2)).Get(data).Series[0].Alignment
			second := mustWrite(ctx, high, dataFrame(3)).Get(data).Series[0].Alignment
			Expect(first.DomainIndex()).ToNot(Equal(lowFirst.DomainIndex()))
			Expect(second).To(Equal(first.AddSamples(1)))
			Expect(mustWrite(ctx, low, frameAt(12)).Get(data).Series[0].Alignment).
				To(Equal(lowFirst.AddSamples(1)))
			Expect(mustCommit(ctx, low)).To(Equal(12*telem.SecondTS + 1))
			Expect(high.Close(ctx)).To(Succeed())
			Expect(low.Close(ctx)).To(Succeed())
			Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{11, 12}))
			Expect(reports).To(Receive(matchDiscontinuous("dropped the samples")))
			Expect(reports).ToNot(Receive())
		})

	DescribeTable("Should store the samples of the first of two writers of the data "+
		"alone from the same start, and drop the samples of the second with one report",
		func(ctx SpecContext, clockOpen, firstCommitsFirst bool) {
			clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index},
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			mustWrite(
				ctx,
				clock,
				telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(10, 11, 12)),
			)
			Expect(mustCommit(ctx, clock)).To(Equal(12*telem.SecondTS + 1))
			if !clockOpen {
				Expect(clock.Close(ctx)).To(Succeed())
			}
			first := dataAt(ctx, 10*telem.SecondTS)
			mustWrite(ctx, first, dataFrame(1, 2, 3))
			if firstCommitsFirst {
				Expect(mustCommit(ctx, first)).To(Equal(12*telem.SecondTS + 1))
			}
			second := dataAt(ctx, 10*telem.SecondTS)
			mustWrite(ctx, second, dataFrame(7, 8, 9))
			MustSucceed2(first.Commit(ctx, nil))
			MustSucceed2(second.Commit(ctx, nil))
			Expect(first.Close(ctx)).To(Succeed())
			Expect(second.Close(ctx)).To(Succeed())
			if clockOpen {
				Expect(clock.Close(ctx)).To(Succeed())
			}
			Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{1, 2, 3}))
			Expect(values(ctx, telem.NewRangeSeconds(12, 13), data)).
				To(Equal([]int64{3}))
			Expect(reports).To(Receive(matchDiscontinuous("")))
			Expect(reports).ToNot(Receive())
		},
		Entry("with the clock open, before either commit", true, false),
		Entry("with the clock open, after the commit of the first", true, true),
		Entry("with the clock closed, before either commit", false, false),
		Entry("with the clock closed, after the commit of the first", false, true),
	)

	DescribeTable("Should store the samples of a writer of the data alone through the "+
		"commit of a writer that takes the channel from it, and drop the samples of the "+
		"taker with one report",
		func(ctx SpecContext, clockOpen, takerWritesFirst bool, report string) {
			clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index},
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			mustWrite(
				ctx,
				clock,
				telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(10, 11, 12)),
			)
			Expect(mustCommit(ctx, clock)).To(Equal(12*telem.SecondTS + 1))
			if !clockOpen {
				Expect(clock.Close(ctx)).To(Succeed())
			}
			skipData := func(k cesium.ChannelKey) bool { return k == data }
			first := dataAt(ctx, 10*telem.SecondTS)
			mustWrite(ctx, first, dataFrame(1, 2, 3))
			taker := dataAt(ctx, 10*telem.SecondTS)
			if takerWritesFirst {
				mustWrite(ctx, taker, dataFrame(7))
			}
			end, skipped := MustSucceed2(first.Commit(ctx, skipData))
			Expect(skipped).To(BeTrue())
			Expect(end).To(BeZero())
			if !takerWritesFirst {
				mustWrite(ctx, taker, dataFrame(7))
			}
			Expect(mustCommit(ctx, taker)).To(Equal(12*telem.SecondTS + 1))
			Expect(first.Close(ctx)).To(Succeed())
			Expect(taker.Close(ctx)).To(Succeed())
			if clockOpen {
				Expect(clock.Close(ctx)).To(Succeed())
			}
			Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{1, 2, 3}))
			Expect(values(ctx, telem.NewRangeSeconds(12, 13), data)).
				To(Equal([]int64{3}))
			Expect(reports).To(Receive(matchDiscontinuous(report)))
			Expect(reports).ToNot(Receive())
		},
		Entry(
			"with the clock open, when the taker writes first",
			true,
			true,
			"before the domain closed",
		),
		Entry(
			"with the clock open, after the skipped commit",
			true,
			false,
			"before the domain closed",
		),
		Entry(
			"with the clock closed, when the taker writes first",
			false,
			true,
			"dropped the samples",
		),
		Entry(
			"with the clock closed, after the skipped commit",
			false,
			false,
			"dropped the samples",
		),
	)

	It(
		"Should store the samples that a commit of a writer of the data alone held, at a "+
			"later commit after the index stamps them",
		func(ctx SpecContext) {
			clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index},
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			mustWrite(
				ctx,
				clock,
				telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(10, 11)),
			)
			Expect(mustCommit(ctx, clock)).To(Equal(11*telem.SecondTS + 1))
			w := dataAt(ctx, 10*telem.SecondTS)
			mustWrite(ctx, w, dataFrame(1, 2, 3))
			Expect(mustCommit(ctx, w)).To(Equal(11*telem.SecondTS + 1))
			Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{1, 2}))
			mustWrite(
				ctx,
				clock,
				telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(12)),
			)
			Expect(mustCommit(ctx, clock)).To(Equal(12*telem.SecondTS + 1))
			Expect(mustCommit(ctx, w)).To(Equal(12*telem.SecondTS + 1))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(clock.Close(ctx)).To(Succeed())
			Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{1, 2, 3}))
		},
	)

	DescribeTable("Should keep a data channel readable when a writer of the data "+
		"alone writes it after a commit that skipped it, and store the samples of the "+
		"first writer with one report",
		func(ctx SpecContext, finish func(ctx SpecContext, taker, w *cesium.Writer)) {
			d2 := GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: d2, Index: index, DataType: telem.Int64T},
			)).To(Succeed())
			clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index},
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			mustWrite(
				ctx,
				clock,
				telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(10, 11, 12)),
			)
			Expect(mustCommit(ctx, clock)).To(Equal(12*telem.SecondTS + 1))
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{data, d2},
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{data, d2},
				[]telem.Series{
					telem.NewSeriesV[int64](1, 2, 3),
					telem.NewSeriesV[int64](1, 2, 3),
				},
			))
			end, skipped := MustSucceed2(
				w.Commit(ctx, func(k cesium.ChannelKey) bool { return k == data }),
			)
			Expect(end).To(BeZero())
			Expect(skipped).To(BeTrue())
			taker := dataAt(ctx, 10*telem.SecondTS)
			mustWrite(ctx, taker, dataFrame(7, 8, 9))
			finish(ctx, taker, w)
			Expect(clock.Close(ctx)).To(Succeed())
			for _, key := range []cesium.ChannelKey{data, d2} {
				Expect(values(ctx, telem.TimeRangeMax, key)).
					To(Equal([]int64{1, 2, 3}))
				Expect(values(ctx, telem.NewRangeSeconds(12, 13), key)).
					To(Equal([]int64{3}))
			}
			Expect(reports).To(Receive(matchDiscontinuous("")))
			Expect(reports).ToNot(Receive())
		},
		Entry("when the writer of the data alone commits and closes first",
			func(ctx SpecContext, taker, w *cesium.Writer) {
				MustSucceed2(taker.Commit(ctx, nil))
				Expect(taker.Close(ctx)).To(Succeed())
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
			},
		),
		Entry("when the writer of the data alone commits first and closes second",
			func(ctx SpecContext, taker, w *cesium.Writer) {
				MustSucceed2(taker.Commit(ctx, nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(taker.Close(ctx)).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
			},
		),
		Entry("when the first writer commits first",
			func(ctx SpecContext, taker, w *cesium.Writer) {
				MustSucceed2(w.Commit(ctx, nil))
				MustSucceed2(taker.Commit(ctx, nil))
				Expect(taker.Close(ctx)).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
			},
		),
	)

	DescribeTable("Should store the samples of writers of the data alone that start "+
		"at the start of a shared domain, in the order of their writes",
		func(ctx SpecContext, stampedFirst bool) {
			stamp := func() { stampIndex(ctx, []telem.TimeStamp{10, 11, 12}) }
			if stampedFirst {
				stamp()
			}
			d, e := dataAt(ctx, 10*telem.SecondTS), dataAt(ctx, 10*telem.SecondTS)
			mustWrite(ctx, d, dataFrame(1))
			mustWrite(ctx, e, dataFrame(2))
			if !stampedFirst {
				stamp()
			}
			Expect(mustCommit(ctx, e)).To(Equal(11*telem.SecondTS + 1))
			Expect(mustCommit(ctx, d)).To(Equal(10*telem.SecondTS + 1))
			Expect(e.Close(ctx)).To(Succeed())
			Expect(d.Close(ctx)).To(Succeed())
			Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{1, 2}))
			Expect(values(ctx, telem.NewRangeSeconds(11, 12), data)).
				To(Equal([]int64{2}))
		},
		Entry("with the index stamped before the writes", true),
		Entry("with the index stamped after the writes", false),
	)

	It("Should store at an end of the domain the samples that another holder of the "+
		"claim wrote and did not commit",
		func(ctx SpecContext) {
			b := MustSucceed(db.OpenWriter(ctx, config(10*telem.SecondTS)))
			a := MustSucceed(db.OpenWriter(ctx, config(10*telem.SecondTS)))
			mustWrite(ctx, b, frameAt(10))
			Expect(mustCommit(ctx, b)).To(Equal(10*telem.SecondTS + 1))
			mustWrite(ctx, a, frameAt(11))
			Expect(b.EndDomain(ctx, nil)).To(BeFalse())
			Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{10, 11}))
			Expect(a.Close(ctx)).To(Succeed())
			Expect(b.Close(ctx)).To(Succeed())
			Expect(reports).ToNot(Receive())
		})

	It("Should store the samples before a join that the index stamps as other samples "+
		"once it can tell, and drop the samples past it with one report for each "+
		"writer that wrote them",
		func(ctx SpecContext) {
			c := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index},
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			mustWrite(ctx, c, telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(10)))
			Expect(mustCommit(ctx, c)).To(Equal(10*telem.SecondTS + 1))
			d, e := dataAt(ctx, 10*telem.SecondTS), dataAt(ctx, 15*telem.SecondTS)
			mustWrite(ctx, d, dataFrame(1))
			mustWrite(ctx, e, dataFrame(2))
			Expect(mustCommit(ctx, d)).To(Equal(10*telem.SecondTS + 1))
			mustWrite(ctx, d, dataFrame(3))
			mustWrite(
				ctx,
				c,
				telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(11, 20)),
			)
			Expect(mustCommit(ctx, c)).To(Equal(20*telem.SecondTS + 1))
			Expect(c.Close(ctx)).To(Succeed())
			MustSucceed2(d.Commit(ctx, nil))
			Expect(reports).
				To(Receive(matchDiscontinuous("no commit stores samples 2 to 2")))
			MustSucceed2(e.Commit(ctx, nil))
			Expect(reports).
				To(Receive(matchDiscontinuous("no commit stores samples 1 to 1")))
			Expect(d.Close(ctx)).To(Succeed())
			Expect(e.Close(ctx)).To(Succeed())
			Expect(reports).ToNot(Receive())
			Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{1}))
		})

	It("Should store the samples of a write whose stamps the index commit of its own "+
		"commit places, in that commit",
		func(ctx SpecContext) {
			c := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index},
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			mustWrite(
				ctx,
				c,
				telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(10, 11)),
			)
			a := dataAt(ctx, 11*telem.SecondTS)
			mustWrite(ctx, a, dataFrame(110))
			b := MustSucceed(db.OpenWriter(ctx, config(12*telem.SecondTS)))
			mustWrite(ctx, b, telem.MultiFrame(
				[]cesium.ChannelKey{index, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(12),
					telem.NewSeriesV[int64](120),
				},
			))
			Expect(mustCommit(ctx, b)).To(Equal(12*telem.SecondTS + 1))
			Expect(b.Close(ctx)).To(Succeed())
			Expect(values(ctx, telem.NewRangeSeconds(11, 12), data)).
				To(Equal([]int64{110}))
			Expect(values(ctx, telem.NewRangeSeconds(12, 13), data)).
				To(Equal([]int64{120}))
			Expect(a.Close(ctx)).To(Succeed())
			Expect(c.Close(ctx)).To(Succeed())
		},
	)
	It("Should leave the samples that another holder wrote past the range of a commit "+
		"to the commit of that holder",
		func(ctx SpecContext) {
			a := MustSucceed(db.OpenWriter(ctx, config(1*telem.SecondTS)))
			b := MustSucceed(db.OpenWriter(ctx, config(2*telem.SecondTS)))
			mustWrite(ctx, a, frameAt(1))
			mustWrite(ctx, b, frameAt(2, 3))
			Expect(mustCommit(ctx, a)).To(Equal(1*telem.SecondTS + 1))
			fr := MustSucceed(db.Read(ctx, telem.NewRangeSeconds(2, 4), index, data))
			Expect(fr.Get(index).Len()).To(BeZero())
			Expect(fr.Get(data).Len()).To(BeZero())
			Expect(mustCommit(ctx, b)).To(Equal(3*telem.SecondTS + 1))
			fr = MustSucceed(db.Read(ctx, telem.NewRangeSeconds(2, 4), index, data))
			Expect(fr.Get(index).Len()).To(Equal(int64(2)))
			Expect(fr.Get(data).Len()).To(Equal(int64(2)))
			Expect(b.Close(ctx)).To(Succeed())
			Expect(a.Close(ctx)).To(Succeed())
			Expect(db.OpenWriter(ctx, config(2*telem.SecondTS))).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"cannot open writer because there is already data",
				)),
			))
		})
})

var _ = Describe("Writer commit of the samples that a closed holder handed", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				db          *cesium.DB
				clock, data cesium.ChannelKey
				reports     chan error
			)
			BeforeEach(func() {
				DeferCleanup(func() { db, reports = nil, nil })
			})
			BeforeEach(func(ctx SpecContext) {
				reports = make(chan error, 64)
				db = mustOpenDBOnFS(
					ctx,
					openFS(),
					cesium.WithErrorHandler(func(err error) { reports <- err }),
				)
				clock, data = GenerateChannelKey(), GenerateChannelKey()
				createWithIndex(ctx, db, clock, data, telem.Int64T)
			})
			open := func(
				ctx context.Context,
				start telem.TimeStamp,
				autoCommit bool,
				keys ...cesium.ChannelKey,
			) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels:         keys,
					Clock:            clock,
					Start:            start,
					EnableAutoCommit: new(autoCommit),
				}))
			}
			frameAt := func(seconds ...telem.TimeStamp) cesium.Frame {
				values := make([]int64, len(seconds))
				for i, s := range seconds {
					values[i] = int64(s)
				}
				return telem.MultiFrame(
					[]cesium.ChannelKey{clock, data},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(seconds...),
						telem.NewSeriesV(values...),
					},
				)
			}
			dataFrame := func(values ...int64) cesium.Frame {
				return telem.UnaryFrame(data, telem.NewSeriesV(values...))
			}
			values := func(
				ctx context.Context,
				tr telem.TimeRange,
			) []int64 {
				GinkgoHelper()
				series := MustSucceed(db.Read(ctx, tr, data)).Get(data)
				out := make([]int64, 0, series.Len())
				for _, s := range series.Series {
					out = append(out, s.Unmarshal[int64]()...)
				}
				return out
			}
			// dropReport matches the report for the data sample of a's write at 13 s,
			// which the index stamps at the position that the handed sample holds.
			dropReport := func() OmegaMatcher {
				return And(
					MatchError(index.ErrDiscontinuous),
					MatchError(ContainSubstring("dropped the samples of the writer "+
						"from sample 4 of the domain")),
				)
			}

			DescribeTable(
				"Should store a handed sample at the commit that stamps it, so a read "+
					"right after the commit returns it",
				func(ctx SpecContext, autoCommit, wrote bool) {
					a := open(ctx, 10*telem.SecondTS, autoCommit, clock, data)
					if wrote {
						mustWrite(ctx, a, frameAt(10, 11, 12))
						if !autoCommit {
							Expect(mustCommit(ctx, a)).To(Equal(12*telem.SecondTS + 1))
						}
					} else {
						c := open(ctx, 10*telem.SecondTS, false, clock)
						mustWrite(
							ctx,
							c,
							telem.UnaryFrame(
								clock,
								telem.NewSeriesSecondsTSV(10, 11, 12),
							),
						)
						Expect(mustCommit(ctx, c)).To(Equal(12*telem.SecondTS + 1))
						Expect(c.Close(ctx)).To(Succeed())
						b := open(ctx, 10*telem.SecondTS, false, data)
						mustWrite(ctx, b, dataFrame(10, 11, 12))
						Expect(mustCommit(ctx, b)).To(Equal(12*telem.SecondTS + 1))
						Expect(b.Close(ctx)).To(Succeed())
					}
					d := open(ctx, 13*telem.SecondTS, false, data)
					mustWrite(ctx, d, dataFrame(130))
					Expect(mustCommit(ctx, d)).To(Equal(12*telem.SecondTS + 1))
					Expect(d.Close(ctx)).To(Succeed())
					mustWrite(ctx, a, frameAt(13))
					if !autoCommit {
						MustSucceed2(a.Commit(ctx, nil))
					}
					Expect(values(ctx, telem.NewRangeSeconds(13, 14))).
						To(Equal([]int64{130}))
					Expect(a.Close(ctx)).To(Succeed())
					Expect(reports).To(Receive(dropReport()))
					Expect(reports).ToNot(Receive())
				},
				Entry(
					"by a writer that wrote earlier samples of the domain",
					false,
					true,
				),
				Entry(
					"by a writer with auto commit that wrote earlier samples of the domain",
					true,
					true,
				),
				Entry(
					"by a writer whose only data write in the domain dropped",
					false,
					false,
				),
			)

			It("Should not store at the commit of a writer whose write dropped the "+
				"samples that another holder wrote after the drop",
				func(ctx SpecContext) {
					a := open(ctx, 10*telem.SecondTS, false, clock, data)
					mustWrite(ctx, a, frameAt(10, 11, 12))
					Expect(mustCommit(ctx, a)).To(Equal(12*telem.SecondTS + 1))
					o := open(ctx, 13*telem.SecondTS, false, data)
					mustWrite(ctx, o, dataFrame(130))
					mustWrite(ctx, a, frameAt(13))
					mustWrite(ctx, o, dataFrame(140))
					c := open(ctx, 14*telem.SecondTS, false, clock)
					mustWrite(
						ctx,
						c,
						telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(14)),
					)
					Expect(mustCommit(ctx, c)).To(Equal(14*telem.SecondTS + 1))
					_, skipped := MustSucceed2(a.Commit(ctx, nil))
					Expect(skipped).To(BeFalse())
					Expect(values(ctx, telem.NewRangeSeconds(13, 14))).
						To(Equal([]int64{130}))
					Expect(values(ctx, telem.NewRangeSeconds(14, 15))).To(BeEmpty())
					Expect(mustCommit(ctx, o)).To(Equal(14*telem.SecondTS + 1))
					Expect(values(ctx, telem.NewRangeSeconds(14, 15))).
						To(Equal([]int64{140}))
					Expect(o.Close(ctx)).To(Succeed())
					Expect(c.Close(ctx)).To(Succeed())
					Expect(a.Close(ctx)).To(Succeed())
					Expect(reports).To(Receive(dropReport()))
					Expect(reports).ToNot(Receive())
				})
		})
	}
})

var _ = Describe("Writer alignments with a stream-only writer", func() {
	var (
		db          *cesium.DB
		index, data cesium.ChannelKey
		// streamed holds the alignments of the series that each write returned, in
		// write order.
		streamed []telem.AlignmentBounds
	)
	BeforeEach(func() {
		DeferCleanup(func() { db = nil })
	})
	setup := func(ctx context.Context, opts ...cesium.Option) {
		GinkgoHelper()
		db = mustOpenDBOnFS(ctx, fs.NewMem(), opts...)
		index, data = GenerateChannelKey(), GenerateChannelKey()
		createWithIndex(ctx, db, index, data, telem.Int64T)
		streamed = nil
	}
	open := func(
		ctx context.Context,
		unstored bool,
		keys ...cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		return MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    index,
			Start:    10 * telem.SecondTS,
			Unstored: unstored,
		}))
	}
	// write writes the stamps and their values through w, expects the data series at
	// the alignments of the clock series, and records them.
	write := func(ctx context.Context, w *cesium.Writer, seconds ...telem.TimeStamp) {
		GinkgoHelper()
		values := make([]int64, len(seconds))
		for i, s := range seconds {
			values[i] = int64(s)
		}
		fr, _ := MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{index, data},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(seconds...),
				telem.NewSeriesV(values...),
			},
		), nil))
		clock := fr.Get(index).Series[0]
		Expect(fr.Get(data).Series[0].Alignment).To(Equal(clock.Alignment))
		streamed = append(streamed, clock.AlignmentBounds())
	}
	// writeData writes values through w, a writer of the data channel alone, and
	// records their alignments.
	writeData := func(ctx context.Context, w *cesium.Writer, values ...int64) {
		GinkgoHelper()
		fr, _ := MustSucceed2(w.Write(
			ctx,
			telem.UnaryFrame(data, telem.NewSeriesV(values...)),
			nil,
		))
		streamed = append(streamed, fr.Get(data).Series[0].AlignmentBounds())
	}
	expectUnique := func() {
		GinkgoHelper()
		for i, b := range streamed {
			for j, p := range streamed[:i] {
				Expect(b.Lower < p.Upper && p.Lower < b.Upper).To(
					BeFalse(),
					"write %d at %v repeats the alignments of write %d at %v",
					i, b, j, p,
				)
			}
		}
	}
	type turns = func(ctx context.Context, stored, unstored func() *cesium.Writer)
	streamOnlyThenStored := func(
		ctx context.Context,
		stored, unstored func() *cesium.Writer,
	) {
		s, u := stored(), unstored()
		write(ctx, u, 10, 11, 12)
		write(ctx, s, 13, 14, 15)
	}
	streamOnlyClosedThenStored := func(
		ctx context.Context,
		stored, unstored func() *cesium.Writer,
	) {
		s, u := stored(), unstored()
		write(ctx, u, 10, 11, 12)
		mustCommit(ctx, u)
		Expect(u.Close(ctx)).To(Succeed())
		write(ctx, s, 13, 14, 15)
	}
	storedThenStreamOnly := func(
		ctx context.Context,
		stored, unstored func() *cesium.Writer,
	) {
		s, u := stored(), unstored()
		write(ctx, s, 10, 11, 12)
		write(ctx, u, 13, 14, 15)
	}
	storedStreamOnlyStored := func(
		ctx context.Context,
		stored, unstored func() *cesium.Writer,
	) {
		s, u := stored(), unstored()
		write(ctx, s, 10, 11, 12)
		write(ctx, u, 13, 14, 15)
		write(ctx, s, 16, 17, 18)
	}
	DescribeTable(
		"Should stream each sample of a clock at its own alignment when a stream-only "+
			"writer and a writer that stores take turns",
		func(ctx SpecContext, t turns, opts ...cesium.Option) {
			setup(ctx, opts...)
			t(
				ctx,
				func() *cesium.Writer { return open(ctx, false, index, data) },
				func() *cesium.Writer { return open(ctx, true, index, data) },
			)
			expectUnique()
		},
		Entry("stream-only, then stored, on the old layout", streamOnlyThenStored),
		Entry(
			"stream-only, then stored, on the pointer log",
			streamOnlyThenStored,
			cesium.WithPointerLog(),
		),
		Entry(
			"stream-only and closed, then stored, on the old layout",
			streamOnlyClosedThenStored,
		),
		Entry(
			"stream-only and closed, then stored, on the pointer log",
			streamOnlyClosedThenStored,
			cesium.WithPointerLog(),
		),
		Entry("stored, then stream-only, on the old layout", storedThenStreamOnly),
		Entry(
			"stored, then stream-only, on the pointer log",
			storedThenStreamOnly,
			cesium.WithPointerLog(),
		),
		Entry(
			"stored, stream-only, then stored again, on the old layout",
			storedStreamOnlyStored,
		),
		Entry(
			"stored, stream-only, then stored again, on the pointer log",
			storedStreamOnlyStored,
			cesium.WithPointerLog(),
		),
	)

	It("Should stream the data of a stream-only writer of the data channel alone at "+
		"alignments that no stored sample of the clock takes", func(ctx SpecContext) {
		setup(ctx)
		s := open(ctx, false, index, data)
		u := open(ctx, true, data)
		write(ctx, s, 10, 11, 12)
		writeData(ctx, u, 1, 2, 3)
		write(ctx, s, 13, 14, 15)
		expectUnique()
	})

	DescribeTable(
		"Should commit and store the samples of a writer that stores through its own "+
			"stamps after a stream-only writer wrote between them",
		func(ctx SpecContext, opts ...cesium.Option) {
			setup(ctx, opts...)
			s, u := open(ctx, false, index, data), open(ctx, true, index, data)
			write(ctx, s, 10, 11, 12)
			write(ctx, u, 13, 14, 15)
			write(ctx, s, 16, 17, 18)
			Expect(mustCommit(ctx, s)).To(Equal(18*telem.SecondTS + 1))
			stored := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data)
			values := make([]int64, 0, stored.Len())
			for _, series := range stored.Series {
				values = append(values, series.Unmarshal[int64]()...)
			}
			Expect(values).To(Equal([]int64{10, 11, 12, 16, 17, 18}))
		},
		Entry("on the old layout"),
		Entry("on the pointer log", cesium.WithPointerLog()),
	)

	DescribeTable(
		"Should commit the samples of a writer that stores behind the end of a commit "+
			"of a stream-only writer",
		func(ctx SpecContext, opts ...cesium.Option) {
			setup(ctx, opts...)
			s, u := open(ctx, false, index, data), open(ctx, true, index, data)
			write(ctx, s, 10)
			write(ctx, u, 12)
			Expect(mustCommit(ctx, u)).To(Equal(12*telem.SecondTS + 1))
			write(ctx, s, 11)
			Expect(mustCommit(ctx, s)).To(Equal(11*telem.SecondTS + 1))
			stored := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data)
			Expect(stored.Series).To(HaveLen(1))
			Expect(stored.Series[0]).To(MatchSeriesDataV[int64](10, 11))
		},
		Entry("on the old layout"),
		Entry("on the pointer log", cesium.WithPointerLog()),
	)

	DescribeTable(
		"Should write the data of a writer past a gap that a skip left, behind the "+
			"end of a commit of a stream-only writer",
		func(ctx SpecContext, stamp telem.TimeStamp, opts ...cesium.Option) {
			setup(ctx, opts...)
			s, u := open(ctx, false, index, data), open(ctx, true, index, data)
			write(ctx, s, 10)
			MustSucceed2(u.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{index, data},
				[]telem.Series{telem.NewSeriesV(stamp), telem.NewSeriesV[int64](11)},
			), nil))
			Expect(mustCommit(ctx, u)).To(Equal(stamp + 1))
			MustSucceed2(s.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{index, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(11),
					telem.NewSeriesV[int64](11),
				},
			), func(k cesium.ChannelKey) bool { return k == data }))
			write(ctx, s, 12)
			Expect(mustCommit(ctx, s)).To(Equal(12*telem.SecondTS + 1))
			stored := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data)
			Expect(stored.Series).To(HaveLen(2))
			Expect(stored.Series[0]).To(MatchSeriesDataV[int64](10))
			Expect(stored.Series[1]).To(MatchSeriesDataV[int64](12))
		},
		Entry(
			"before the next stored stamp, on the old layout",
			11*telem.SecondTS+500*telem.MillisecondTS,
		),
		Entry(
			"before the next stored stamp, on the pointer log",
			11*telem.SecondTS+500*telem.MillisecondTS,
			cesium.WithPointerLog(),
		),
		Entry(
			"after the next stored stamp, on the old layout",
			12*telem.SecondTS+500*telem.MillisecondTS,
		),
		Entry(
			"after the next stored stamp, on the pointer log",
			12*telem.SecondTS+500*telem.MillisecondTS,
			cesium.WithPointerLog(),
		),
	)

	DescribeTable(
		"Should store each sample that a writer stores behind the end of a commit of "+
			"a stream-only writer, across a file switch",
		func(ctx SpecContext, opts ...cesium.Option) {
			setup(ctx, append(opts, cesium.WithFileSizeCap(10*telem.Byte))...)
			s, u := open(ctx, false, index, data), open(ctx, true, index, data)
			write(ctx, s, 10)
			write(ctx, u, 12)
			Expect(mustCommit(ctx, u)).To(Equal(12*telem.SecondTS + 1))
			write(ctx, s, 11)
			Expect(mustCommit(ctx, s)).To(Equal(11*telem.SecondTS + 1))
			half := 11*telem.SecondTS + 500*telem.MillisecondTS
			MustSucceed2(s.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{index, data},
				[]telem.Series{telem.NewSeriesV(half), telem.NewSeriesV[int64](12)},
			), nil))
			Expect(mustCommit(ctx, s)).To(Equal(half + 1))
			values := make([]int64, 0, 3)
			for _, series := range MustSucceed(
				db.Read(ctx, telem.TimeRangeMax, data),
			).Get(data).Series {
				values = append(values, series.Unmarshal[int64]()...)
			}
			Expect(values).To(Equal([]int64{10, 11, 12}))
			stamps := make([]telem.TimeStamp, 0, 3)
			for _, series := range MustSucceed(
				db.Read(ctx, telem.TimeRangeMax, index),
			).Get(index).Series {
				stamps = append(stamps, series.Unmarshal[telem.TimeStamp]()...)
			}
			Expect(stamps).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS,
				11 * telem.SecondTS,
				half,
			}))
		},
		Entry("on the old layout"),
		Entry("on the pointer log", cesium.WithPointerLog()),
	)

	DescribeTable(
		"Should leave the end of the stored samples at a commit of a stream-only "+
			"writer that holds none of them, and return the end of its own stamps",
		func(ctx SpecContext, opts ...cesium.Option) {
			setup(ctx, opts...)
			s, u := open(ctx, false, index, data), open(ctx, true, index, data)
			write(ctx, s, 10)
			Expect(mustCommit(ctx, s)).To(Equal(10*telem.SecondTS + 1))
			write(ctx, u, 12)
			Expect(mustCommit(ctx, u)).To(Equal(12*telem.SecondTS + 1))
			write(ctx, u, 13)
			Expect(mustCommit(ctx, u)).To(Equal(13*telem.SecondTS + 1))
			for _, key := range []cesium.ChannelKey{index, data} {
				stored := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)
				Expect(stored.Series).To(HaveLen(1))
				Expect(stored.Series[0].TimeRange).
					To(Equal((10 * telem.SecondTS).SpanRange(1)))
			}
		},
		Entry("on the old layout"),
		Entry("on the pointer log", cesium.WithPointerLog()),
	)

	DescribeTable(
		"Should read back the samples that a writer stored before a commit of a "+
			"stream-only writer, after its own commit",
		func(ctx SpecContext, opts ...cesium.Option) {
			setup(ctx, opts...)
			s, u := open(ctx, false, index, data), open(ctx, true, index, data)
			write(ctx, s, 10, 11)
			write(ctx, u, 12)
			Expect(mustCommit(ctx, u)).To(Equal(12*telem.SecondTS + 1))
			Expect(mustCommit(ctx, s)).To(Equal(11*telem.SecondTS + 1))
			stored := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data)
			Expect(stored.Series).To(HaveLen(1))
			Expect(stored.Series[0]).To(MatchSeriesDataV[int64](10, 11))
			Expect(stored.Series[0].TimeRange).
				To(Equal((10 * telem.SecondTS).Range(11*telem.SecondTS + 1)))
		},
		Entry("on the old layout"),
		Entry("on the pointer log", cesium.WithPointerLog()),
	)

	DescribeTable(
		"Should store the data samples behind each stamp that a commit of a "+
			"stream-only writer stores, after the writer that wrote them closes",
		func(ctx SpecContext, opts ...cesium.Option) {
			setup(ctx, opts...)
			s, u := open(ctx, false, index, data), open(ctx, true, index, data)
			write(ctx, s, 10)
			write(ctx, u, 12)
			Expect(mustCommit(ctx, u)).To(Equal(12*telem.SecondTS + 1))
			Expect(u.Close(ctx)).To(Succeed())
			Expect(s.Close(ctx)).To(Succeed())
			stamps := MustSucceed(db.Read(ctx, telem.TimeRangeMax, index)).Get(index)
			stored := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data)
			Expect(stored.Series).To(HaveLen(len(stamps.Series)))
			for i, series := range stamps.Series {
				Expect(stored.Series[i].TimeRange).To(Equal(series.TimeRange))
				Expect(stored.Series[i].Len()).To(Equal(series.Len()))
			}
		},
		Entry("on the old layout"),
		Entry("on the pointer log", cesium.WithPointerLog()),
	)
})

var _ = Describe("Writer Close without its clock", func() {
	var (
		db        *cesium.DB
		idx, data cesium.ChannelKey
		// reports receives the errors that the writers of db report.
		reports chan error
	)
	BeforeEach(func() {
		DeferCleanup(func() { db, reports = nil, nil })
	})
	BeforeEach(func(ctx SpecContext) {
		reports = make(chan error, 16)
		db = mustOpenDBOnFS(
			ctx,
			fs.NewMem(),
			cesium.WithErrorHandler(func(err error) { reports <- err }),
		)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		createWithIndex(ctx, db, idx, data, telem.Int64T)
	})
	open := func(ctx SpecContext, key cesium.ChannelKey) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{key},
			Clock:    idx,
			Start:    10 * telem.SecondTS,
		}))
	}
	writeData := func(ctx SpecContext, w *cesium.Writer, values ...int64) {
		GinkgoHelper()
		mustWrite(ctx, w, telem.UnaryFrame(data, telem.NewSeriesV(values...)))
	}
	// commitStamps writes seconds to the clock with iw, and commits.
	commitStamps := func(
		ctx SpecContext,
		iw *cesium.Writer,
		seconds ...telem.TimeStamp,
	) {
		GinkgoHelper()
		end := seconds[len(seconds)-1]*telem.SecondTS + 1
		mustWrite(ctx, iw, telem.UnaryFrame(
			idx,
			telem.NewSeriesSecondsTSV(slices.Clone(seconds)...),
		))
		Expect(mustCommit(ctx, iw)).To(Equal(end))
	}
	stored := func(ctx SpecContext) []int64 {
		GinkgoHelper()
		series := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data)
		values := make([]int64, 0, series.Len())
		for _, s := range series.Series {
			values = append(values, s.Unmarshal[int64]()...)
		}
		return values
	}

	DescribeTable(
		"Should drop the samples that the clock does not stamp with one report and "+
			"no error",
		func(
			ctx SpecContext,
			stamps []telem.TimeStamp,
			end telem.TimeStamp,
			kept []int64,
			report string,
		) {
			iw, dw := open(ctx, idx), open(ctx, data)
			if len(stamps) > 0 {
				commitStamps(ctx, iw, stamps...)
			}
			writeData(ctx, dw, 1, 2, 3, 4, 5)
			Expect(mustCommit(ctx, dw)).To(Equal(end))
			Expect(mustCommit(ctx, dw)).To(Equal(end))
			Expect(dw.Close(ctx)).To(Succeed())
			Expect(iw.Close(ctx)).To(Succeed())
			Expect(stored(ctx)).To(Equal(kept))
			Expect(reports).To(Receive(matchDiscontinuous(report)))
			Expect(reports).ToNot(Receive())
		},
		Entry(
			"when the clock stamps a part of them",
			[]telem.TimeStamp{10, 11, 12, 13},
			13*telem.SecondTS+1,
			[]int64{1, 2, 3, 4},
			"samples 4 to 4",
		),
		Entry(
			"when the clock stamps none of them",
			nil,
			10*telem.SecondTS,
			[]int64{},
			"samples 0 to 4",
		),
	)

	DescribeTable(
		"Should store at Close the samples of a held commit that the clock stamps "+
			"before Close",
		func(
			ctx SpecContext,
			stamps []telem.TimeStamp,
			kept []int64,
			report string,
		) {
			iw, dw := open(ctx, idx), open(ctx, data)
			writeData(ctx, dw, 1, 2, 3)
			Expect(mustCommit(ctx, dw)).To(Equal(10 * telem.SecondTS))
			commitStamps(ctx, iw, stamps...)
			Expect(dw.Close(ctx)).To(Succeed())
			Expect(iw.Close(ctx)).To(Succeed())
			Expect(stored(ctx)).To(Equal(kept))
			if report != "" {
				Expect(reports).To(Receive(matchDiscontinuous(report)))
			}
			Expect(reports).ToNot(Receive())
		},
		Entry(
			"with no report when the clock stamps all of them",
			[]telem.TimeStamp{10, 11, 12},
			[]int64{1, 2, 3},
			"",
		),
		Entry(
			"with one report for the rest when the clock stamps a part of them",
			[]telem.TimeStamp{10, 11},
			[]int64{1, 2},
			"samples 2 to 2",
		),
	)

	It(
		"Should store at Close the samples past a stored prefix that the clock stamps "+
			"before Close, with no report",
		func(ctx SpecContext) {
			iw, dw := open(ctx, idx), open(ctx, data)
			commitStamps(ctx, iw, 10, 11, 12, 13)
			writeData(ctx, dw, 1, 2, 3, 4, 5)
			Expect(mustCommit(ctx, dw)).To(Equal(13*telem.SecondTS + 1))
			commitStamps(ctx, iw, 14)
			Expect(dw.Close(ctx)).To(Succeed())
			Expect(iw.Close(ctx)).To(Succeed())
			Expect(stored(ctx)).To(Equal([]int64{1, 2, 3, 4, 5}))
			Expect(reports).ToNot(Receive())
		},
	)

	DescribeTable(
		"Should store at Close only the samples that the held commit asked for, "+
			"with no report",
		func(ctx SpecContext, stampedFirst bool) {
			iw, dw := open(ctx, idx), open(ctx, data)
			writeData(ctx, dw, 1, 2)
			Expect(mustCommit(ctx, dw)).To(Equal(10 * telem.SecondTS))
			writeData(ctx, dw, 3, 4)
			if stampedFirst {
				commitStamps(ctx, iw, 10, 11, 12, 13)
			}
			skipAll := func(cesium.ChannelKey) bool { return true }
			end, skipped := MustSucceed2(dw.Commit(ctx, skipAll))
			Expect(end).To(BeZero())
			Expect(skipped).To(BeTrue())
			if !stampedFirst {
				commitStamps(ctx, iw, 10, 11, 12, 13)
			}
			Expect(dw.Close(ctx)).To(Succeed())
			Expect(iw.Close(ctx)).To(Succeed())
			Expect(stored(ctx)).To(Equal([]int64{1, 2}))
			Expect(reports).ToNot(Receive())
		},
		Entry("when the clock stamps them before a commit that skips them", true),
		Entry("when the clock stamps them after a commit that skips them", false),
	)
})
