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
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/state"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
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
// closes the writers. chs give the clock and the data type of each key of fr and of
// each clock, as the specs once gave them to a create.
func write(
	ctx context.Context,
	db *cesium.DB,
	start telem.TimeStamp,
	fr cesium.Frame,
	chs ...testutil.Channel,
) error {
	byKey := make(map[cesium.ChannelKey]testutil.Channel, len(chs))
	for _, ch := range chs {
		byKey[ch.Key] = ch
	}
	byClock := make(map[cesium.ChannelKey][]cesium.ChannelKey)
	var clocks []cesium.ChannelKey
	for _, key := range fr.KeysSlice() {
		ch, ok := byKey[key]
		if !ok {
			return errors.Newf("write has no channel for key %d", key)
		}
		clock := ch.Clock()
		if _, ok := byClock[clock]; !ok {
			clocks = append(clocks, clock)
		}
		byClock[clock] = append(byClock[clock], key)
	}
	types := testutil.Types(chs...)
	for _, clock := range clocks {
		keys := byClock[clock]
		w, err := db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Types:    types,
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

// openClocks opens one writer from start for each clock of keys in db. chs give the
// clock and the data type of each key and of each clock.
func openClocks(
	ctx context.Context,
	db *cesium.DB,
	start telem.TimeStamp,
	keys []cesium.ChannelKey,
	chs ...testutil.Channel,
) *clockWriters {
	GinkgoHelper()
	byKey := make(map[cesium.ChannelKey]testutil.Channel, len(chs))
	for _, ch := range chs {
		byKey[ch.Key] = ch
	}
	byClock := make(map[cesium.ChannelKey][]cesium.ChannelKey)
	var clocks []cesium.ChannelKey
	for _, key := range keys {
		ch, ok := byKey[key]
		Expect(ok).To(BeTrue(), "openClocks has no channel for key %d", key)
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
				Types:    testutil.Types(chs...),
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

// writeSeries writes series to the channel key of db from start. chs give the facts of
// key and of its clock, as write takes them.
func writeSeries(
	ctx context.Context,
	db *cesium.DB,
	key cesium.ChannelKey,
	start telem.TimeStamp,
	series telem.Series,
	chs ...testutil.Channel,
) error {
	return write(ctx, db, start, telem.UnaryFrame(key, series), chs...)
}

// mustCommit commits w with no skip and returns the end of the commit.
func mustCommit(ctx context.Context, w *cesium.Writer) telem.TimeStamp {
	GinkgoHelper()
	end, _ := MustSucceed2(w.Commit(ctx, nil))
	return end
}

var _ = Describe("Writer Behavior", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, Ordered, ContinueOnFailure, func() {
			var (
				db *cesium.DB
				fs fs.FS
			)
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				fs = openFS()
				db = mustOpenDBOnFS(ctx, fs)
			})
			// newDB opens a database with opts in a new directory of fs. The end of
			// the spec closes the database and removes its directory.
			newDB := func(ctx SpecContext, opts ...cesium.Option) *cesium.DB {
				GinkgoHelper()
				dir := "db-" + strconv.Itoa(int(GenerateChannelKey()))
				DeferCleanup(func() { Expect(fs.Remove(dir)).To(Succeed()) })
				return mustOpenDBOnFS(ctx, MustSucceed(fs.Sub(dir)), opts...)
			}

			Describe("Happy Path", func() {
				Context("Indexed", func() {
					Specify("Basic Write", func(ctx SpecContext) {
						var (
							basic1      = GenerateChannelKey()
							basic1Index = GenerateChannelKey()
						)
						chs := withIndex(basic1Index, basic1, telem.Int64T)
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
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
							chs := []testutil.Channel{
								{
									Key:      key,
									DataType: telem.TimestampT,
									IsIndex:  true,
								},
							}
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Types:    testutil.Types(chs...),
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
							Expect(mustCommit(ctx, w)).To(Equal(12*telem.SecondTS + 1))
							stored := MustSucceed(
								db.Read(ctx, telem.TimeRangeMax, key),
							).Get(key).Series
							Expect(stored).To(HaveLen(1))
							Expect(stored[0].Alignment.SampleIndex()).To(BeZero())
							d.Alignment = stored[0].Alignment
							d.TimeRange = (10 * telem.SecondTS).Range(
								12*telem.SecondTS + 1,
							)
							Expect(SeriesAt(f, 0)).To(Equal(d))
							Expect(w.Close(ctx)).To(Succeed())
						},
					)

					Describe("Time Range Stamping", func() {
						var db *cesium.DB
						BeforeEach(func(ctx SpecContext) { db = newDB(ctx) })
						It(
							"Should stamp written series with the index series' time range",
							func(ctx SpecContext) {
								idx := GenerateChannelKey()
								data := GenerateChannelKey()
								chs := withIndex(idx, data, telem.Float32T)
								w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Types:    testutil.Types(chs...),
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
								chs := withIndex(idx, data, telem.Float32T)
								idxW := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Types:    testutil.Types(chs...),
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
									Types:    testutil.Types(chs...),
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
					})

					Context("Disjoint Domain Alignment", func() {
						It(
							"Should keep streaming alignment values consistent even when the index has more domains than the data channel",
							func(ctx SpecContext) {
								var (
									basic1      = GenerateChannelKey()
									basic1Index = GenerateChannelKey()
								)

								chs := withIndex(basic1Index, basic1, telem.Int64T)

								By("Writing to the Index Channel")
								w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Types:    testutil.Types(chs...),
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
									Types:    testutil.Types(chs...),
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

					Describe("Index-less Data Write Alignment", func() {
						var db *cesium.DB
						BeforeEach(func(ctx SpecContext) { db = newDB(ctx) })
						// alignments returns the alignment and length of each series.
						alignments := func(series []telem.Series) [][2]uint64 {
							out := make([][2]uint64, len(series))
							for i, s := range series {
								out[i] = [2]uint64{uint64(s.Alignment), uint64(s.Len())}
							}
							return out
						}
						DescribeTable(
							"Should stream each series of a data-only write with the "+
								"alignment that a read returns",
							func(ctx SpecContext, crossing bool) {
								idx, data := GenerateChannelKey(), GenerateChannelKey()
								chs := []testutil.Channel{
									{
										Key:      idx,
										IsIndex:  true,
										DataType: telem.TimestampT,
									},
									{
										Key:      data,
										Index:    idx,
										DataType: telem.Int64T,
									},
								}
								stamps := func(seconds ...telem.TimeStamp) {
									GinkgoHelper()
									w := MustSucceed(
										db.OpenWriter(ctx, cesium.WriterConfig{
											Types:    testutil.Types(chs...),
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
										Types:    testutil.Types(chs...),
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

						It(
							"Should stream a data channel written without its index at the "+
								"alignment of the stamp at its start",
							func(ctx SpecContext) {
								var (
									idx  = GenerateChannelKey()
									data = GenerateChannelKey()
								)
								chs := withIndex(idx, data, telem.Int64T)

								By(
									"Writing the index and data together to seed the index's alignment authority",
								)
								wA := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Types:    testutil.Types(chs...),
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
										Types:    testutil.Types(chs...),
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
										Types:    testutil.Types(chs...),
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

								Expect(dataDomain).To(Equal(idxDomain),
									"data written without its index takes the "+
										"alignment of the stamp at its start")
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
								chs := withIndex(idx, data, telem.Int64T)

								By("Seeding the index and data channels together")
								wSeed := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Types:    testutil.Types(chs...),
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
										Types:    testutil.Types(chs...),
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
											Types:    testutil.Types(chs...),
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
										Types:    testutil.Types(chs...),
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
								chs := withIndex(idx, data, telem.Int64T)

								By("Co-writing the index and data channels")
								wA := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Types:    testutil.Types(chs...),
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
										Types:    testutil.Types(chs...),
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
										Types:    testutil.Types(chs...),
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
							"Should stream an index-less first write of a data channel at a "+
								"domain that is not stored, and a later co-write at a "+
								"stored one",
							func(ctx SpecContext) {
								var (
									idx  = GenerateChannelKey()
									data = GenerateChannelKey()
								)
								chs := withIndex(idx, data, telem.Int64T)

								By(
									"Writing the data channel first, before any index data exists",
								)
								wR := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Types:    testutil.Types(chs...),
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
										Types:    testutil.Types(chs...),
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
								Expect(first.DomainIndex()).To(
									BeNumerically(">=", telem.LeadingDomain),
									"data with no stored stamp takes a number of data "+
										"that is not stored",
								)
								Expect(later.DomainIndex()).To(
									BeNumerically("<", telem.LeadingDomain),
									"the co-write takes a stored number",
								)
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
								chs := []testutil.Channel{
									{
										Key:      idx,
										IsIndex:  true,
										DataType: telem.TimestampT,
									},
									{
										Key:      d1,
										Index:    idx,
										DataType: telem.Int64T,
									},
									{
										Key:      d2,
										Index:    idx,
										DataType: telem.Int64T,
									},
								}

								By("Co-writing the index and both data channels")
								wSeed := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Types:    testutil.Types(chs...),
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
										Types:    testutil.Types(chs...),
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
										Types:    testutil.Types(chs...),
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
										Types:    testutil.Types(chs...),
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
							"Should hold alignment across randomized co-written sessions",
							func(ctx SpecContext) {
								var (
									idx = GenerateChannelKey()
									d0  = GenerateChannelKey()
									d1  = GenerateChannelKey()
								)
								chs := []testutil.Channel{
									{
										Key:      idx,
										IsIndex:  true,
										DataType: telem.TimestampT,
									},
									{
										Key:      d0,
										Index:    idx,
										DataType: telem.Int64T,
									},
									{
										Key:      d1,
										Index:    idx,
										DataType: telem.Float32T,
									},
								}

								o := newAlignmentObserver()
								rng := rand.New(rand.NewPCG(alignmentSeed, 0))
								ts := 10 * telem.SecondTS
								for range 8 {
									w := MustSucceed(
										db.OpenWriter(ctx, cesium.WriterConfig{
											Types: testutil.Types(chs...),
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
							"Should hold alignment while an index-less writer runs concurrently with the index",
							func(ctx SpecContext) {
								var (
									idx = GenerateChannelKey()
									d0  = GenerateChannelKey()
									d1  = GenerateChannelKey()
								)
								chs := []testutil.Channel{
									{
										Key:      idx,
										IsIndex:  true,
										DataType: telem.TimestampT,
									},
									{
										Key:      d0,
										Index:    idx,
										DataType: telem.Int64T,
									},
									{
										Key:      d1,
										Index:    idx,
										DataType: telem.Int64T,
									},
								}

								const writes = 24
								var (
									o          = newAlignmentObserver()
									idxFrames  = make([]cesium.Frame, writes)
									dataFrames = make([]cesium.Frame, writes)
								)

								wIdx := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Types:    testutil.Types(chs...),
										Channels: []cesium.ChannelKey{idx, d0},
										Clock:    idx,
										Start:    10 * telem.SecondTS,
									}),
								)
								wData := MustSucceed(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Types:    testutil.Types(chs...),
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
								opts := []cesium.Option{
									cesium.WithErrorHandler(
										func(err error) { reports <- err },
									),
								}
								dir := "advanced-pointer-log"
								adb := mustOpenDBOnFS(
									ctx,
									MustSucceed(fs.Sub(dir)),
									opts...,
								)
								chs := withIndex(idx, data, telem.Int64T)

								By(
									"Filling the index and the data channel from a co-writer",
								)
								wBoth := MustSucceed(
									adb.OpenWriter(ctx, cesium.WriterConfig{
										Types:    testutil.Types(chs...),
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
									Types:    testutil.Types(chs...),
									Channels: []cesium.ChannelKey{data},
									Clock:    idx,
									Start:    13 * telem.SecondTS,
								}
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
								chs := withIndex(idx, data, telem.Int64T)
								open := func(
									key cesium.ChannelKey,
									start telem.TimeStamp,
								) *cesium.Writer {
									GinkgoHelper()
									return MustSucceed(
										db.OpenWriter(ctx, cesium.WriterConfig{
											Types:    testutil.Types(chs...),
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
								Expect(
									db.OpenWriter(ctx, cesium.WriterConfig{
										Types:    testutil.Types(chs...),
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
						chs := []testutil.Channel{
							{
								Key:      basicIdx1,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							{
								Key:      basic1,
								Index:    basicIdx1,
								DataType: telem.Int64T,
							},
							{
								Key:      basicIdx2,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							{
								Key:      basic2,
								Index:    basicIdx2,
								DataType: telem.Int64T,
							},
						}

						open := func(idx, data cesium.ChannelKey) *cesium.Writer {
							GinkgoHelper()
							return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Types:    testutil.Types(chs...),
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
						chs := withIndex(index1, data1, telem.Int64T)
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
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
						chs := withIndex(idx, data, telem.Int64T)
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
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
						chs := withIndex(idx, data, telem.Int64T)
						iw = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
							Channels: []cesium.ChannelKey{idx},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
						}))
						dw = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:            testutil.Types(chs...),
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
						chs := []testutil.Channel{
							{
								Key:      idx,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							{Key: a, Index: idx, DataType: telem.Int64T},
							{Key: b, Index: idx, DataType: telem.Int64T},
						}
						iw = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
							Channels: []cesium.ChannelKey{idx},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
						}))
						dw = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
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
						chs := []testutil.Channel{
							{
								Key:      idx,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							{Key: a, Index: idx, DataType: telem.Int64T},
							{Key: b, Index: idx, DataType: telem.Int64T},
						}
						iw = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
							Channels: []cesium.ChannelKey{idx},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
						}))
						dw = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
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
							chs := withIndex(idx, data, telem.Int64T)
							if later {
								Expect(
									write(ctx, db, 20*telem.SecondTS, telem.MultiFrame(
										[]cesium.ChannelKey{idx},
										[]telem.Series{
											telem.NewSeriesSecondsTSV(20, 21),
										},
									), chs...),
								).To(Succeed())
							}
							iw := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Types:    testutil.Types(chs...),
								Channels: []cesium.ChannelKey{idx},
								Clock:    idx,
								Start:    10 * telem.SecondTS,
							}))
							dw := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Types:    testutil.Types(chs...),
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
									Equal(
										slices.Max(
											seconds[:committed],
										)*telem.SecondTS + 1,
									),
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
								end := slices.Max(
									seconds[:committed],
								)*telem.SecondTS + 1
								Expect(mustCommit(ctx, dw)).To(Equal(end))
								expectStored(ctx, data, end, 1, 2)
							}

							Expect(mustCommit(ctx, iw)).To(Equal(12*telem.SecondTS + 1))
							Expect(mustCommit(ctx, dw)).To(Equal(12*telem.SecondTS + 1))
							Expect(iw.Sync(ctx)).To(Succeed())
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
							Expect(iw.Sync(ctx)).To(Succeed())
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
							Expect(iw.Sync(ctx)).To(Succeed())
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
						Expect(iw.Sync(ctx)).To(Succeed())
						Expect(dw.Close(ctx)).To(Succeed())
						Expect(iw.Close(ctx)).To(Succeed())
						expectData(ctx, data)
					})

					// newReportsDB returns a new database and the channel that
					// receives the errors that it reports.
					newReportsDB := func(ctx SpecContext) (*cesium.DB, chan error) {
						GinkgoHelper()
						reports := make(chan error, 64)
						return newDB(
							ctx,
							cesium.WithErrorHandler(func(err error) { reports <- err }),
						), reports
					}

					It(
						"Should store a one-sample commit that no writer of the clock "+
							"stamps at the write, once the clock stamps it",
						func(ctx SpecContext) {
							db, reports := newReportsDB(ctx)
							idx, data := GenerateChannelKey(), GenerateChannelKey()
							chs := withIndex(idx, data, telem.Int64T)
							dw := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Types:    testutil.Types(chs...),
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
							), chs...)).To(Succeed())
							stored := func() []telem.Series {
								GinkgoHelper()
								return MustSucceed(
									db.Read(ctx, telem.TimeRangeMax, data),
								).Get(data).Series
							}
							Expect(mustCommit(ctx, dw)).
								To(Equal(10*telem.SecondTS + 1))
							Expect(dw.Close(ctx)).To(Succeed())
							Expect(reports).ToNot(Receive())
							Expect(stored()).To(ConsistOf(MatchSeriesDataV[int64](1)))
						},
					)

					It(
						"Should hold a one-sample commit until an open writer of the "+
							"clock stamps it",
						func(ctx SpecContext) {
							db, reports := newReportsDB(ctx)
							idx, data := GenerateChannelKey(), GenerateChannelKey()
							chs := withIndex(idx, data, telem.Int64T)
							iw := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Types:    testutil.Types(chs...),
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
								Types:    testutil.Types(chs...),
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
							Expect(stored[0].Alignment).To(Equal(written.Alignment))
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
							Expect(iw.Sync(ctx)).To(Succeed())
							Expect(dw.Close(ctx)).To(Succeed())
							Expect(iw.Close(ctx)).To(Succeed())
							expectStored(ctx, a, 12*telem.SecondTS+1, 1, 2, 3)
							expectStored(ctx, b, 12*telem.SecondTS+1, 1, 2, 3)
						},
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
							Expect(iw.Sync(ctx)).To(Succeed())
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
							Expect(iw.Sync(ctx)).To(Succeed())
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
							Expect(iw.Sync(ctx)).To(Succeed())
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
									Expect(iw.Sync(ctx)).To(Succeed())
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
									Expect(iw.Sync(ctx)).To(Succeed())
									Expect(dw.Close(ctx)).To(Succeed())
									Expect(iw.Close(ctx)).To(Succeed())
								})
								return dw, b, 12*telem.SecondTS + 1
							},
						),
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

				Describe("Variable Channels", func() {
					var db *cesium.DB
					BeforeEach(func(ctx SpecContext) { db = newDB(ctx) })
					Specify("Exclusively variable", func(ctx SpecContext) {
						var (
							idx     = GenerateChannelKey()
							strChan = GenerateChannelKey()
						)
						chs := withIndex(idx, strChan, telem.StringT)
						Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
							[]cesium.ChannelKey{idx, strChan},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11, 12),
								telem.NewSeriesV("hello", "world", "foo"),
							},
						), chs...)).To(Succeed())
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
							chs := []testutil.Channel{
								{
									Key:      idx,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								{
									Key:      fixed,
									Index:    idx,
									DataType: telem.Float64T,
								},
								{
									Key:      variable,
									Index:    idx,
									DataType: telem.StringT,
								},
							}
							Expect(write(ctx, db, 20*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{idx, fixed, variable},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(20, 21, 22, 23),
									telem.NewSeriesV(1.1, 2.2, 3.3, 4.4),
									telem.NewSeriesV("a", "b", "c", "d"),
								},
							), chs...)).To(Succeed())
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
							chs := []testutil.Channel{
								{
									Key:      idx,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								{
									Key:      strCh,
									Index:    idx,
									DataType: telem.StringT,
								},
								{
									Key:      jsonCh,
									Index:    idx,
									DataType: telem.JSONT,
								},
							}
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
							), chs...)).To(Succeed())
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
						chs := withIndex(idx, data, telem.StringT)
						Expect(write(ctx, db, 40*telem.SecondTS, telem.MultiFrame(
							[]cesium.ChannelKey{idx, data},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(40, 41),
								telem.NewSeriesV("line1\nline2\nline3", "no newline"),
							},
						), chs...)).To(Succeed())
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
							stop := StartRun(subDB.Run)
							var (
								idx  = GenerateChannelKey()
								data = GenerateChannelKey()
							)
							chs := []testutil.Channel{
								{
									Key:      idx,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								{
									Key:      data,
									Index:    idx,
									DataType: telem.StringT,
								},
							}
							Expect(
								write(ctx, subDB, 50*telem.SecondTS, telem.MultiFrame(
									[]cesium.ChannelKey{idx, data},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(50, 51, 52),
										telem.NewSeriesV("p1", "p2", "p3"),
									},
								), chs...),
							).To(Succeed())
							stop()
							Expect(subDB.Close(ctx)).To(Succeed())

							subDB = openDBOnFS(ctx, subFS)
							stop = StartRun(subDB.Run)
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
							stop()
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
							chs := withIndex(idx, data, telem.StringT)
							Expect(write(ctx, db, 60*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{idx},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(60, 61, 62, 63),
								},
							), chs...)).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Types:    testutil.Types(chs...),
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
							chs := withIndex(idx, data, telem.Int64T)
							Expect(write(ctx, db, 70*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{idx},
								[]telem.Series{telem.NewSeriesSecondsTSV(70, 71, 72)},
							), chs...)).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Types:    testutil.Types(chs...),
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
							message string,
						) {
							var (
								idx  = GenerateChannelKey()
								data = GenerateChannelKey()
							)
							chs := withIndex(idx, data, telem.Int64T)
							Expect(write(ctx, db, 80*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{idx},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(80, 81, 82, 83),
								},
							), chs...)).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Types:    testutil.Types(chs...),
								Channels: []cesium.ChannelKey{data},
								Clock:    idx,
								Start:    start,
							}))
							discontinuous := SatisfyAll(
								MatchError(index.ErrDiscontinuous),
								MatchError(validate.ErrValidation),
								MatchError(ContainSubstring(
									message,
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
						),
						Entry(
							"with samples past the end of the index",
							82*telem.SecondTS+500*telem.MillisecondTS,
							"does not exist in the index",
						),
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
							chs    []testutil.Channel
						)
						BeforeEach(func(ctx SpecContext) {
							index1 = GenerateChannelKey()
							basic1 = GenerateChannelKey()
							index2 = GenerateChannelKey()
							basic2 = GenerateChannelKey()
							basic3 = GenerateChannelKey()
							chs = []testutil.Channel{
								{
									Key:      index1,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								{
									Key:      basic1,
									Index:    index1,
									DataType: telem.Int64T,
								},
								{
									Key:      index2,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								{
									Key:      basic2,
									Index:    index2,
									DataType: telem.Int64T,
								},
								{
									Key:      basic3,
									Index:    index2,
									DataType: telem.Uint32T,
								},
							}
						})
						It(
							"Should commit the writes of every channel",
							func(ctx SpecContext) {
								ws := openClocks(
									ctx,
									db,
									10*telem.SecondTS,
									[]cesium.ChannelKey{
										index1,
										basic1,
										index2,
										basic2,
										basic3,
									},
									chs...,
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
									[]cesium.ChannelKey{
										index1,
										basic1,
										index2,
										basic2,
										basic3,
									},
									chs...,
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
									Types:    testutil.Types(chs...),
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
								Expect(w.Close(ctx)).To(SatisfyAll(
									MatchError(validate.ErrValidation),
									MatchError(ContainSubstring(fmt.Sprintf(
										"overlaps its stored data from %d to %d",
										10*telem.SecondTS,
										14*telem.SecondTS,
									))),
								))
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
									Types:    testutil.Types(chs...),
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
									Types:    testutil.Types(chs...),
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

					Specify("With a commit after each write", func(ctx SpecContext) {
						db2 = MustOpenContext(cesium.Open(ctx, "size-capped-db",
							cesium.WithFS(fs),
							cesium.WithFileSizeCap(40*telem.Byte),
							cesium.WithInstrumentation(PanicLogger()),
						))
						StartRun(db2.Run)

						chs := []testutil.Channel{
							{
								Key:      index,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							{
								Key:      basic,
								Index:    index,
								DataType: telem.Int64T,
							},
						}

						w := MustSucceed(db2.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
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
						"With a commit after several writes",
						func(ctx SpecContext) {
							db2 = MustOpenContext(cesium.Open(ctx, "size-capped-db",
								cesium.WithFS(fs),
								cesium.WithFileSizeCap(40*telem.Byte),
								cesium.WithInstrumentation(PanicLogger()),
							))
							StartRun(db2.Run)

							chs := []testutil.Channel{
								{
									Key:      index,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								{
									Key:      basic,
									Index:    index,
									DataType: telem.Int64T,
								},
							}

							w := MustSucceed(db2.OpenWriter(ctx, cesium.WriterConfig{
								Types:    testutil.Types(chs...),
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

							chs := []testutil.Channel{
								{
									Key:      index,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								{
									Key:      basic,
									Index:    index,
									DataType: telem.Int64T,
								},
								{
									Key:      index2,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								{
									Key:      basic2,
									Index:    index2,
									DataType: telem.Int64T,
								},
							}

							ws := openClocks(
								ctx,
								db2,
								10*telem.SecondTS,
								[]cesium.ChannelKey{index, basic, index2, basic2},
								chs...,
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

					It(
						"Should stream one alignment per frame that never goes back "+
							"when a writer rolls past the file cap",
						func(ctx SpecContext) {
							db2 = MustOpenContext(cesium.Open(ctx, "size-capped-db",
								cesium.WithFS(fs),
								cesium.WithFileSizeCap(40*telem.Byte),
								cesium.WithInstrumentation(PanicLogger()),
							))
							StartRun(db2.Run)
							chs := []testutil.Channel{
								{
									Key:      index,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								{
									Key:      basic,
									Index:    index,
									DataType: telem.Int64T,
								},
							}
							w := MustSucceed(db2.OpenWriter(ctx, cesium.WriterConfig{
								Types:    testutil.Types(chs...),
								Channels: []cesium.ChannelKey{index, basic},
								Clock:    index,
								Start:    10 * telem.SecondTS,
							}))
							o := newAlignmentObserver()
							ts := 10 * telem.SecondTS
							for range 4 {
								stamps := make([]telem.TimeStamp, 3)
								ints := make([]int64, 3)
								for j := range 3 {
									stamps[j], ints[j] = ts, int64(ts/telem.SecondTS)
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
							Expect(o.paired).To(Equal(4))
							Expect(w.Close(ctx)).To(Succeed())
							Expect(
								MustSucceed(db2.Read(ctx, telem.TimeRangeMax, basic)).
									Count(),
							).To(BeNumerically(">", 1),
								"the file cap never sealed a segment")
						},
					)
				})
			})

			Describe("Unstored", func() {
				It("Should not persist data", func(ctx SpecContext) {
					var (
						basic1      = GenerateChannelKey()
						basic1Index = GenerateChannelKey()
					)
					chs := withIndex(basic1Index, basic1, telem.Int64T)
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Types:    testutil.Types(chs...),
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
						chs := withIndex(clock, data, telem.Int64T)
						c := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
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
							Types:    testutil.Types(chs...),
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
					chs := withIndex(idx, data, telem.Int64T)
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Types:    testutil.Types(chs...),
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
					chs := withIndex(idx, data, telem.Int64T)
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Types:    testutil.Types(chs...),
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
					chs := withIndex(idx, data, telem.Int64T)
					Expect(write(ctx, db, 10*telem.SecondTS, telem.UnaryFrame(
						idx,
						telem.NewSeriesSecondsTSV(10, 11),
					), chs...)).To(Succeed())
					start := 10*telem.SecondTS + 500*telem.MillisecondTS
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Types:    testutil.Types(chs...),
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
					chs := withIndex(idx, data, telem.Int64T)
					Expect(write(ctx, db, 10*telem.SecondTS, telem.UnaryFrame(
						idx,
						telem.NewSeriesSecondsTSV(10, 11),
					), chs...)).To(Succeed())
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Types:    testutil.Types(chs...),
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
				var chs []testutil.Channel
				BeforeEach(func() { chs = nil })
				createPair := func() (idx, data cesium.ChannelKey) {
					idx, data = GenerateChannelKey(), GenerateChannelKey()
					chs = append(chs, withIndex(idx, data, telem.Int64T)...)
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
						idx1, data1 := createPair()
						idx2, data2 := createPair()
						open := func(idx, data cesium.ChannelKey) *cesium.Writer {
							GinkgoHelper()
							return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Types:    testutil.Types(chs...),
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
						idx, data := createPair()
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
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
							Types:    testutil.Types(chs...),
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
						idx, data := createPair()
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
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
							nil,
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
							nil,
							(0 * telem.SecondTS).Range(3*telem.SecondTS),
						)).To(Succeed())
					},
				)
				Describe("Stored data", func() {
					var idx, data cesium.ChannelKey
					BeforeEach(func(ctx SpecContext) {
						idx, data = createPair()
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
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
								Types:    testutil.Types(chs...),
								Channels: []cesium.ChannelKey{idx, data},
								Clock:    idx,
								Start:    12 * telem.SecondTS,
							})).Error().To(And(
								MatchError(validate.ErrValidation),
								MatchError(state.ErrWriteConflict),
							))
						},
					)
					It(
						"Should fail the commit of a first write that stored data holds "+
							"when Start is zero, and keep the stored data",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Types:    testutil.Types(chs...),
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
							)).To(Succeed())
							overlap := And(
								MatchError(validate.ErrValidation),
								MatchError(state.ErrWriteConflict),
							)
							Expect(w.Commit(ctx, nil)).Error().To(overlap)
							Expect(w.Close(ctx)).To(overlap)
							f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
							Expect(f.Get(data).Series).To(
								ConsistOf(MatchSeriesDataV[int64](1, 2)),
							)
						},
					)
				})
				It(
					"Should not open a group that writes data without its index when Start is zero",
					func(ctx SpecContext) {
						idx, data := createPair()
						Expect(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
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
						idx, data := GenerateChannelKey(), GenerateChannelKey()
						chs := withIndex(idx, data, telem.TimestampT)
						Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
							[]cesium.ChannelKey{idx, data},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10),
								telem.NewSeriesSecondsTSV(10),
							},
						), chs...)).To(Succeed())
						Expect(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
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
						idx, _ := createPair()
						other, _ := createPair()
						Expect(writeSeries(
							ctx,
							db,
							other,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10),
							chs...,
						)).To(Succeed())
						Expect(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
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
							Types:    testutil.Types(chs...),
							Channels: []cesium.ChannelKey{idx},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
						}))
						Expect(w.Close(ctx)).To(Succeed())
					},
				)
				It("Should not open a writer with no clock", func(ctx SpecContext) {
					idx, data := createPair()
					Expect(db.OpenWriter(ctx, cesium.WriterConfig{
						Types:    testutil.Types(chs...),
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
						idx, data := createPair()
						otherIdx, otherData := createPair()
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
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
				var chs []testutil.Channel
				createPair := func(
					dataType telem.DataType,
				) (cesium.ChannelKey, cesium.ChannelKey) {
					i, d := GenerateChannelKey(), GenerateChannelKey()
					chs = append(chs, withIndex(i, d, dataType)...)
					return i, d
				}
				BeforeEach(func() {
					chs = nil
					idx, data = createPair(telem.Int64T)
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
					GinkgoHelper()
					// Every key of a writer shares the clock of its first key.
					i := slices.IndexFunc(chs, func(ch testutil.Channel) bool {
						return ch.Key == channels[0]
					})
					Expect(i).ToNot(Equal(-1))
					return cesium.WriterConfig{
						Types:    testutil.Types(chs...),
						Channels: channels,
						Clock:    chs[i].Clock(),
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
						idx2, data2 := createPair(telem.Int64T)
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
						)).Error().To(And(
							MatchError(validate.ErrValidation),
							MatchError(state.ErrWriteConflict),
						))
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
						idx2, text := createPair(telem.StringT)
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
					"Should fail the commit of a sample in the ended domain, and keep "+
						"the domain",
					func(ctx SpecContext) {
						live := openLive(ctx)
						mustWrite(ctx, live, frame(10, 12))
						Expect(live.EndDomain(ctx, nil)).To(BeFalse())
						mustWrite(ctx, live, frame(11))
						overlap := And(
							MatchError(validate.ErrValidation),
							MatchError(state.ErrWriteConflict),
						)
						Expect(live.Commit(ctx, nil)).Error().To(overlap)
						Expect(live.Close(ctx)).To(overlap)
						Expect(read(ctx, data).Series).To(
							ConsistOf(MatchSeriesDataV[int64](10, 12)),
						)
					},
				)
			})

			Describe("Open Errors", func() {
				// noType matches the refusal of a writer that gives no data type for
				// key.
				noType := func(key cesium.ChannelKey) types.GomegaMatcher {
					return SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(
							"channel <%d>: the writer gives no data type for the channel",
							key,
						)),
					)
				}
				Specify("Channel with no data type", func(ctx SpecContext) {
					key := GenerateChannelKey()
					Expect(db.OpenWriter(
						ctx,
						cesium.WriterConfig{
							Types:    testutil.Types(),
							Channels: []cesium.ChannelKey{key},
							Clock:    key,
							Start:    10 * telem.SecondTS,
						},
					)).Error().To(noType(key))
				})
				Specify(
					"Channel with no data type beside channels that have one",
					func(ctx SpecContext) {
						idx := GenerateChannelKey()
						data := GenerateChannelKey()
						missing := GenerateChannelKey()
						chs := withIndex(idx, data, telem.Int64T)
						Expect(db.OpenWriter(
							ctx,
							cesium.WriterConfig{
								Types:    testutil.Types(chs...),
								Channels: []cesium.ChannelKey{idx, missing},
								Clock:    idx,
								Start:    10 * telem.SecondTS,
							},
						)).Error().To(noType(missing))
					},
				)
			})

			Describe("Write Errors", Ordered, func() {
				var (
					idx  = GenerateChannelKey()
					data = GenerateChannelKey()
					chs  = withIndex(idx, data, telem.Float32T)
				)

				Specify("Uneven Frame", func(ctx SpecContext) {
					w := MustSucceed(
						db.OpenWriter(ctx,
							cesium.WriterConfig{
								Types:    testutil.Types(chs...),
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
						channels = append(
							make([]testutil.Channel, 0, 11),
							testutil.Channel{
								Key:      idxKey,
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
						)
						keys = append(make([]cesium.ChannelKey, 0, 11), idxKey)
					)
					for range 10 {
						k := GenerateChannelKey()
						channels = append(channels, testutil.Channel{
							Key:      k,
							DataType: telem.Float32T,
							Index:    idxKey,
						})
						keys = append(keys, k)
					}
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Types:    testutil.Types(channels...),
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
							return strings.Count(err.Error(), "must be after")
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
									Types:    testutil.Types(chs...),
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
									Types:    testutil.Types(chs...),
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
							channels := make([]testutil.Channel, 0, count+1)
							channels = append(channels, testutil.Channel{
								Key:      index,
								DataType: telem.TimestampT,
								IsIndex:  true,
							})
							data := make([]cesium.ChannelKey, count)
							series := make([]telem.Series, count)
							for i := range count {
								data[i] = GenerateChannelKey()
								channels = append(channels, testutil.Channel{
									Key:      data[i],
									DataType: telem.Float32T,
									Index:    index,
								})
								series[i] = telem.NewSeriesV[float32](1, 2)
							}
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Types:    testutil.Types(channels...),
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
							Types:    testutil.Types(chs...),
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
				Describe("Discontinuous Index", func() {
					var (
						db *cesium.DB
						// reports receives the errors that db hands to its error
						// handler.
						reports chan error
					)
					BeforeEach(func(ctx SpecContext) {
						reports = make(chan error, 64)
						db = newDB(
							ctx,
							cesium.WithErrorHandler(func(err error) { reports <- err }),
						)
					})
					// dropped matches the error of a Close that dropped n samples of
					// key that a commit asked to store.
					dropped := func(key cesium.ChannelKey, n int) types.GomegaMatcher {
						return SatisfyAll(
							MatchError(cesium.ErrSamplesDropped),
							MatchError(
								ContainSubstring("channel <%d>: count %d:", key, n),
							),
						)
					}
					var (
						disc1      = GenerateChannelKey()
						disc1Index = GenerateChannelKey()
						disc2      = GenerateChannelKey()
						disc2Index = GenerateChannelKey()
					)
					Specify("Last sample is not the index", func(ctx SpecContext) {
						chs := withIndex(disc1Index, disc1, telem.Int64T)
						w := MustSucceed(db.OpenWriter(
							ctx,
							cesium.WriterConfig{
								Types:    testutil.Types(chs...),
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
								Types:    testutil.Types(chs...),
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
						Expect(w.Close(ctx)).To(dropped(disc1, 1))
						Expect(reports).ToNot(Receive())
						Expect(MustSucceed(
							db.Read(ctx, telem.TimeRangeMax, disc1),
						).Get(disc1).Series).To(ConsistOf(
							MatchSeriesDataV[int64](1, 2, 3, 4),
						))
					})
					Specify("Index not defined at all", func(ctx SpecContext) {
						chs := withIndex(disc2Index, disc2, telem.Int64T)
						w := MustSucceed(db.OpenWriter(
							ctx,
							cesium.WriterConfig{
								Types:    testutil.Types(chs...),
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
						Expect(w.Close(ctx)).To(dropped(disc2, 5))
						Expect(w.Close(ctx)).To(dropped(disc2, 5))
						Expect(reports).ToNot(Receive())
						Expect(MustSucceed(
							db.Read(ctx, telem.TimeRangeMax, disc2),
						).Get(disc2).Series).To(BeEmpty())
					})
				})
				Context("Index Behind Written Data", func() {
					var (
						idx, data cesium.ChannelKey
						keys      []cesium.ChannelKey
						chs       []testutil.Channel
					)
					BeforeEach(func() {
						idx, data = GenerateChannelKey(), GenerateChannelKey()
						keys = []cesium.ChannelKey{idx, data}
						chs = withIndex(idx, data, telem.Int64T)
					})
					open := func(ctx SpecContext, start telem.TimeStamp) *cesium.Writer {
						GinkgoHelper()
						return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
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
						MatchError(ContainSubstring("must be after")),
					)
					expectStored := func(ctx SpecContext, stamps ...telem.TimeStamp) {
						GinkgoHelper()
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx))
						Expect(SeriesAt(f, 0)).To(MatchSeriesData(
							telem.NewSeriesSecondsTSV(slices.Clone(stamps)...),
						))
					}
					It(
						"Should refuse to open a backfill that reaches the claim of a "+
							"live writer",
						func(ctx SpecContext) {
							live := open(ctx, 100*telem.SecondTS)
							mustWrite(ctx, live, frame(100, 101))
							mustCommit(ctx, live)
							Expect(db.OpenWriter(ctx, cesium.WriterConfig{
								Types:    testutil.Types(chs...),
								Channels: keys,
								Start:    10 * telem.SecondTS,
								Clock:    idx,
							})).Error().To(matchHeld(idx, telem.TimeRange{
								Start: 100 * telem.SecondTS,
								End:   telem.TimeStampMax,
							}))
							mustWrite(ctx, live, frame(102, 103))
							mustCommit(ctx, live)
							Expect(live.Close(ctx)).To(Succeed())
							expectStored(ctx, 100, 101, 102, 103)
						},
					)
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
						Entry(
							"with an equal timestamp in one frame",
							nil,
							[]telem.TimeStamp{10, 10},
						),
						Entry(
							"in a frame that starts at the last sample",
							[]telem.TimeStamp{10, 11},
							[]telem.TimeStamp{11, 12},
						),
					)
				})
			})

			Describe("Data Type Errors", func() {
				Specify("Invalid Data Type for series", func(ctx SpecContext) {
					dtErrKey := GenerateChannelKey()
					chs := []testutil.Channel{
						{
							Key:      dtErrKey,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
					}
					w := MustSucceed(db.OpenWriter(
						ctx,
						cesium.WriterConfig{
							Types:    testutil.Types(chs...),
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
						chs := []testutil.Channel{
							{
								Key:      index1,
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
							{
								Key:      data1,
								DataType: telem.Int64T,
								Index:    index1,
							},
							{
								Key:      data2,
								DataType: telem.Uint8T,
								Index:    index1,
							},
							{
								Key:      data3,
								DataType: telem.Float32T,
								Index:    index1,
							},
						}

						now := telem.Now()
						start := now
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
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
							chs := []testutil.Channel{
								{Key: key, DataType: telem.TimestampT, IsIndex: true},
							}
							w := MustSucceed(
								db.OpenWriter(
									ctx,
									cesium.WriterConfig{
										Types:    testutil.Types(chs...),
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
						chs := []testutil.Channel{
							{Key: k, DataType: telem.TimestampT, IsIndex: true},
						}
						w := MustSucceed(
							db.OpenWriter(
								ctx,
								cesium.WriterConfig{
									Types:    testutil.Types(chs...),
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
						chs := []testutil.Channel{
							{Key: key, DataType: telem.TimestampT, IsIndex: true},
						}
						Expect(subDB.Close(ctx)).To(Succeed())
						Expect(subDB.OpenWriter(
							ctx,
							cesium.WriterConfig{
								Types:    testutil.Types(chs...),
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
					chs := []testutil.Channel{
						{Key: key, DataType: telem.TimestampT, IsIndex: true},
					}
					Expect(subDB.Close(ctx)).To(Succeed())
					Expect(write(
						ctx, subDB,
						0,
						telem.MultiFrame(
							[]cesium.ChannelKey{key},
							[]telem.Series{telem.NewSeriesV[int64](1, 2, 3)},
						),
						chs...,
					)).To(MatchError(cesium.ErrDBClosed))
					Expect(writeSeries(
						ctx, subDB,
						key,
						0,
						telem.NewSeriesV[int64](1, 2, 3),
						chs...,
					)).To(MatchError(cesium.ErrDBClosed))
					Expect(fs.Remove("closed-fs")).To(Succeed())
				})
			})
		})
	}
})

var _ = Describe("Writer commit order", func() {
	var (
		db       *cesium.DB
		indexKey cesium.ChannelKey
		dataKey  cesium.ChannelKey
		keys     []cesium.ChannelKey
		chs      []testutil.Channel
	)

	BeforeEach(func(ctx SpecContext) {
		indexKey, dataKey = GenerateChannelKey(), GenerateChannelKey()
		keys = []cesium.ChannelKey{indexKey, dataKey}
		db = mustOpenDBOnFS(ctx, fs.NewMem())
		chs = withIndex(indexKey, dataKey, telem.Int64T)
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

	It("Should never show an index sample before its data to a concurrent reader, "+
		"and show both together in one read",
		func(ctx SpecContext) {
			const writes = 2000
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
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
					f := MustSucceed(
						db.Read(ctx, telem.TimeRangeMax, indexKey, dataKey),
					)
					Expect(f.Get(dataKey).Len()).To(Equal(f.Get(indexKey).Len()))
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

var _ = Describe("Writer start and keys", func() {
	It(
		"Should return the start of a writer from a commit before its first write",
		func(ctx SpecContext) {
			db := mustOpenDBOnFS(ctx, fs.NewMem())
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			chs := withIndex(idx, data, telem.Int64T)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: []cesium.ChannelKey{idx, data},
				Start:    10 * telem.SecondTS,
			}))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(10 * telem.SecondTS))
			Expect(w.Close(ctx)).To(Succeed())
		},
	)

	DescribeTable("Should write through a writer that lists a key twice, and free the "+
		"key at its close",
		func(ctx SpecContext, clock bool) {
			db := DeferCloseContext(openDBOnFS(ctx, fs.NewMem()))
			stop := StartRun(db.Run)
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			chs := withIndex(idx, data, telem.Int64T)
			listed := []cesium.ChannelKey{idx, data, data}
			if clock {
				listed = []cesium.ChannelKey{data, idx, idx}
			}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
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
		Entry("a data key", false),
		Entry("the clock", true),
	)
})

var _ = Describe("Writer alignments with a stream-only writer", func() {
	var (
		db          *cesium.DB
		index, data cesium.ChannelKey
		chs         []testutil.Channel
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
		chs = withIndex(index, data, telem.Int64T)
		streamed = nil
	}
	open := func(
		ctx context.Context,
		unstored bool,
		keys ...cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		return MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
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
		GinkgoHelper()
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
		func(ctx SpecContext, t turns) {
			setup(ctx)
			t(
				ctx,
				func() *cesium.Writer { return open(ctx, false, index, data) },
				func() *cesium.Writer { return open(ctx, true, index, data) },
			)
			expectUnique()
		},
		Entry("stream-only, then stored", streamOnlyThenStored),
		Entry("stream-only and closed, then stored", streamOnlyClosedThenStored),
		Entry("stored, then stream-only", storedThenStreamOnly),
		Entry("stored, stream-only, then stored again", storedStreamOnlyStored),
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

	It(
		"Should commit and store the samples of a writer that stores through its own "+
			"stamps after a stream-only writer wrote between them",
		func(ctx SpecContext) {
			setup(ctx)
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
	)

	It(
		"Should commit the samples of a writer that stores behind the end of a commit "+
			"of a stream-only writer",
		func(ctx SpecContext) {
			setup(ctx)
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
	)

	DescribeTable(
		"Should write the data of a writer past a gap that a skip left, behind the "+
			"end of a commit of a stream-only writer",
		func(ctx SpecContext, stamp telem.TimeStamp) {
			setup(ctx)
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
			"before the next stored stamp",
			11*telem.SecondTS+500*telem.MillisecondTS,
		),
		Entry(
			"after the next stored stamp",
			12*telem.SecondTS+500*telem.MillisecondTS,
		),
	)

	It(
		"Should store each sample that a writer stores behind the end of a commit of "+
			"a stream-only writer, across a file switch",
		func(ctx SpecContext) {
			setup(ctx, cesium.WithFileSizeCap(10*telem.Byte))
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
	)

	It(
		"Should leave the end of the stored samples at a commit of a stream-only "+
			"writer that holds none of them, and return the end of its own stamps",
		func(ctx SpecContext) {
			setup(ctx)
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
	)

	It(
		"Should read back the samples that a writer stored before a commit of a "+
			"stream-only writer, after its own commit",
		func(ctx SpecContext) {
			setup(ctx)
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
	)

	It(
		"Should store the data samples behind each stamp that a commit of a "+
			"stream-only writer stores, after the writer that wrote them closes",
		func(ctx SpecContext) {
			setup(ctx)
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
	)
})

var _ = Describe("Writer Commit on a shared claim", func() {
	var (
		db          *cesium.DB
		index, data cesium.ChannelKey
		chs         []testutil.Channel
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
		chs = withIndex(index, data, telem.Int64T)
	})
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
	// dataAt opens a writer of the data channel alone from start.
	dataAt := func(ctx SpecContext, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Channels: []cesium.ChannelKey{data},
			Clock:    index,
			Start:    start,
		}))
	}
	dataFrame := func(values ...int64) cesium.Frame {
		return telem.UnaryFrame(data, telem.NewSeriesV(values...))
	}

	It(
		"Should store the samples that a commit of a writer of the data alone held, at a "+
			"later commit after the index stamps them",
		func(ctx SpecContext) {
			clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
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
			Expect(clock.Sync(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			Expect(clock.Close(ctx)).To(Succeed())
			Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{1, 2, 3}))
		},
	)
})
