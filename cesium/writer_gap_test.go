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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Writer writes after another holder wrote the domain", func() {
	var (
		db           *cesium.DB
		idx, d, y, z cesium.ChannelKey
	)
	BeforeEach(func() {
		DeferCleanup(func() { db = nil })
	})
	BeforeEach(func() {
		idx, d = GenerateChannelKey(), GenerateChannelKey()
		y, z = GenerateChannelKey(), GenerateChannelKey()
	})
	create := func(ctx SpecContext) {
		GinkgoHelper()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: d, Index: idx, DataType: telem.Int64T},
			cesium.Channel{Key: y, Index: idx, DataType: telem.Int64T},
			cesium.Channel{Key: z, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
	}
	open := func(
		ctx SpecContext,
		start telem.TimeStamp,
		autoCommit bool,
		keys ...cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels:         keys,
			Clock:            idx,
			Start:            start,
			EnableAutoCommit: new(autoCommit),
		}))
	}
	values := func(
		ctx SpecContext,
		key cesium.ChannelKey,
		tr telem.TimeRange,
	) []int64 {
		GinkgoHelper()
		series := MustSucceed(db.Read(ctx, tr, key)).Get(key)
		out := make([]int64, 0, series.Len())
		for _, s := range series.Series {
			out = append(out, s.Unmarshal[int64]()...)
		}
		return out
	}
	// between returns the values of key in [from, to), in seconds.
	between := func(
		ctx SpecContext,
		key cesium.ChannelKey,
		from, to int,
	) []int64 {
		GinkgoHelper()
		return values(ctx, key, telem.NewRangeSeconds(from, to))
	}
	// indexed returns a frame of the index and key, with each value of key equal to its
	// stamp.
	indexed := func(key cesium.ChannelKey, seconds ...telem.TimeStamp) cesium.Frame {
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
	dataOf := func(vals ...int64) cesium.Frame {
		return telem.UnaryFrame(d, telem.NewSeriesV(vals...))
	}
	// yz returns a frame of y and z, with the same values in each.
	yz := func(vals ...int64) cesium.Frame {
		return telem.MultiFrame(
			[]cesium.ChannelKey{y, z},
			[]telem.Series{telem.NewSeriesV(vals...), telem.NewSeriesV(vals...)},
		)
	}
	skipZ := func(k cesium.ChannelKey) bool { return k == z }
	closeWriters := func(ctx context.Context, ws ...*cesium.Writer) {
		GinkgoHelper()
		for _, w := range ws {
			Expect(w.Close(ctx)).To(Succeed())
		}
	}

	Context("Writers of a channel without its index", func() {
		var a, b *cesium.Writer
		BeforeEach(func() {
			DeferCleanup(func() { a, b = nil, nil })
		})
		BeforeEach(func(ctx SpecContext) {
			db = mustOpenDBOnFS(ctx, fs.NewMem())
			create(ctx)
			Expect(write(ctx, db, 1*telem.SecondTS, telem.UnaryFrame(
				idx,
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8, 9, 10),
			))).To(Succeed())
			a = open(ctx, 1*telem.SecondTS, false, d)
			mustWrite(ctx, a, dataOf(101, 102))
			b = open(ctx, 5*telem.SecondTS, false, d)
			mustWrite(ctx, b, dataOf(105, 106))
		})

		It("Should store the samples of each writer at their stamps",
			func(ctx SpecContext) {
				Expect(mustCommit(ctx, b)).To(Equal(6*telem.SecondTS + 1))
				Expect(mustCommit(ctx, a)).To(Equal(2*telem.SecondTS + 1))
				closeWriters(ctx, a, b)
				Expect(between(ctx, d, 1, 3)).To(Equal([]int64{101, 102}))
				Expect(between(ctx, d, 3, 5)).To(BeEmpty())
				Expect(between(ctx, d, 5, 7)).To(Equal([]int64{105, 106}))
			},
		)

		It("Should show only the samples of the writer that committed",
			func(ctx SpecContext) {
				Expect(mustCommit(ctx, a)).To(Equal(2*telem.SecondTS + 1))
				Expect(between(ctx, d, 1, 3)).To(Equal([]int64{101, 102}))
				Expect(between(ctx, d, 3, 7)).To(BeEmpty())
				closeWriters(ctx, a, b)
			},
		)

		It("Should store a later write of a writer at its stamps after the samples of "+
			"the other writer",
			func(ctx SpecContext) {
				Expect(mustCommit(ctx, b)).To(Equal(6*telem.SecondTS + 1))
				mustWrite(ctx, a, dataOf(103))
				Expect(mustCommit(ctx, a)).To(Equal(3*telem.SecondTS + 1))
				closeWriters(ctx, a, b)
				Expect(between(ctx, d, 3, 4)).To(Equal([]int64{103}))
				Expect(between(ctx, d, 4, 5)).To(BeEmpty())
				Expect(between(ctx, d, 5, 7)).To(Equal([]int64{105, 106}))
			},
		)

		It("Should leave the commit of a writer whose samples a later write of "+
			"another writer stored",
			func(ctx SpecContext) {
				mustWrite(ctx, a, dataOf(103))
				Expect(mustCommit(ctx, b)).To(Equal(6*telem.SecondTS + 1))
				Expect(mustCommit(ctx, a)).To(Equal(3*telem.SecondTS + 1))
				closeWriters(ctx, a, b)
				Expect(
					values(ctx, d, telem.TimeRangeMax),
				).To(Equal([]int64{101, 102, 103, 105, 106}))
				Expect(between(ctx, d, 5, 7)).To(Equal([]int64{105, 106}))
			},
		)
	})

	Context("Writers of a channel ahead of its index", func() {
		var (
			a, b *cesium.Writer
			errs chan error
		)
		BeforeEach(func() {
			DeferCleanup(func() { a, b, errs = nil, nil, nil })
		})
		BeforeEach(func(ctx SpecContext) {
			errs = make(chan error, 4)
			db = mustOpenDBOnFS(
				ctx,
				fs.NewMem(),
				cesium.WithErrorHandler(func(err error) { errs <- err }),
			)
			create(ctx)
		})
		writeIndex := func(ctx SpecContext) {
			GinkgoHelper()
			Expect(write(ctx, db, 11*telem.SecondTS, telem.UnaryFrame(
				idx,
				telem.NewSeriesSecondsTSV(11, 12, 13, 14, 15, 16),
			))).To(Succeed())
		}
		writeBoth := func(ctx SpecContext) {
			GinkgoHelper()
			a = open(ctx, 11*telem.SecondTS, false, d)
			mustWrite(ctx, a, dataOf(111, 112))
			b = open(ctx, 15*telem.SecondTS, false, d)
			mustWrite(ctx, b, dataOf(115))
		}

		It("Should write at the next position of the domain and warn when the index "+
			"does not stamp the samples of the other writer yet, then drop the samples "+
			"that the index stamps as other samples with no second report",
			func(ctx SpecContext) {
				writeBoth(ctx)
				Expect(errs).To(Receive(SatisfyAll(
					MatchError(index.ErrDiscontinuous),
					MatchError(ContainSubstring((11 * telem.SecondTS).String())),
					MatchError(ContainSubstring((15 * telem.SecondTS).String())),
				)))
				writeIndex(ctx)
				Expect(mustCommit(ctx, a)).To(Equal(12*telem.SecondTS + 1))
				MustSucceed2(b.Commit(ctx, nil))
				closeWriters(ctx, a, b)
				Expect(values(ctx, d, telem.TimeRangeMax)).To(Equal([]int64{111, 112}))
				Expect(errs).ToNot(Receive())
			},
		)

		It("Should write at the next position of the domain and warn when no index "+
			"domain holds the one sample of the other writer",
			func(ctx SpecContext) {
				a = open(ctx, 11*telem.SecondTS, false, d)
				mustWrite(ctx, a, dataOf(111))
				b = open(ctx, 15*telem.SecondTS, false, d)
				mustWrite(ctx, b, dataOf(115))
				Expect(errs).To(Receive(MatchError(domain.ErrRangeNotFound)))
				closeWriters(ctx, a, b)
				Expect(errs).ToNot(Receive())
			},
		)

		It("Should write at the next position of the domain and warn when the index "+
			"does not stamp the next sample of the writer yet",
			func(ctx SpecContext) {
				Expect(write(ctx, db, 11*telem.SecondTS, telem.UnaryFrame(
					idx,
					telem.NewSeriesSecondsTSV(11, 12),
				))).To(Succeed())
				writeBoth(ctx)
				Expect(errs).ToNot(Receive())
				mustWrite(ctx, a, dataOf(113))
				Expect(errs).To(Receive(SatisfyAll(
					MatchError(index.ErrDiscontinuous),
					MatchError(ContainSubstring((11 * telem.SecondTS).String())),
				)))
				closeWriters(ctx, a, b)
				Expect(between(ctx, d, 11, 13)).To(Equal([]int64{111, 112}))
				Expect(errs).ToNot(Receive())
			},
		)

		It("Should store the samples of each writer at their stamps when the index "+
			"stamps them",
			func(ctx SpecContext) {
				writeIndex(ctx)
				writeBoth(ctx)
				Expect(mustCommit(ctx, a)).To(Equal(12*telem.SecondTS + 1))
				Expect(mustCommit(ctx, b)).To(Equal(15*telem.SecondTS + 1))
				closeWriters(ctx, a, b)
				Expect(between(ctx, d, 11, 13)).To(Equal([]int64{111, 112}))
				Expect(between(ctx, d, 13, 15)).To(BeEmpty())
				Expect(between(ctx, d, 15, 16)).To(Equal([]int64{115}))
				Expect(errs).ToNot(Receive())
			},
		)
	})

	Context("Writers of one index with different data channels", func() {
		BeforeEach(func(ctx SpecContext) {
			db = mustOpenDBOnFS(ctx, fs.NewMem())
			create(ctx)
		})

		DescribeTable("Should store a later write of a writer at its stamps after "+
			"another writer wrote the index",
			func(ctx SpecContext, autoCommit bool) {
				a := open(ctx, 1*telem.SecondTS, autoCommit, idx, y)
				b := open(ctx, 2*telem.SecondTS, autoCommit, idx, z)
				mustWrite(ctx, a, indexed(y, 1))
				mustWrite(ctx, b, indexed(z, 2, 3))
				if !autoCommit {
					Expect(mustCommit(ctx, b)).To(Equal(3*telem.SecondTS + 1))
				}
				mustWrite(ctx, a, indexed(y, 4))
				if !autoCommit {
					Expect(mustCommit(ctx, a)).To(Equal(4*telem.SecondTS + 1))
				}
				closeWriters(ctx, a, b)
				Expect(between(ctx, y, 1, 2)).To(Equal([]int64{1}))
				Expect(between(ctx, y, 2, 4)).To(BeEmpty())
				Expect(between(ctx, y, 4, 5)).To(Equal([]int64{4}))
				Expect(values(ctx, z, telem.TimeRangeMax)).To(Equal([]int64{2, 3}))
			},
			Entry("with auto commit", true),
			Entry("with the first sample of the writer uncommitted", false),
		)
	})

	It("Should commit the samples of a writer when control returns to it after a "+
		"write past a gap",
		func(ctx SpecContext) {
			db = mustOpenDBOnFS(ctx, fs.NewMem())
			create(ctx)
			w0 := open(ctx, 1*telem.SecondTS, false, idx, d)
			w1 := open(ctx, 1*telem.SecondTS, false, idx, d)
			owner := map[cesium.ChannelKey]*cesium.Writer{idx: w0, d: w0}
			skipFor := func(w *cesium.Writer) func(cesium.ChannelKey) bool {
				return func(k cesium.ChannelKey) bool { return owner[k] != w }
			}
			frame := func(second telem.TimeStamp, v int64) cesium.Frame {
				return telem.MultiFrame(
					[]cesium.ChannelKey{idx, d},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(second),
						telem.NewSeriesV(v),
					},
				)
			}
			MustSucceed2(w0.Write(ctx, frame(1, 1), skipFor(w0)))
			owner[d] = w1
			MustSucceed2(w0.Commit(ctx, skipFor(w0)))
			MustSucceed2(w0.Write(ctx, frame(2, 2), skipFor(w0)))
			owner[idx] = w1
			MustSucceed2(w1.Write(ctx, frame(3, 3), skipFor(w1)))
			owner[idx], owner[d] = w0, w0
			MustSucceed2(w1.Commit(ctx, skipFor(w1)))
			owner[idx], owner[d] = w1, w1
			end, skipped := MustSucceed2(w1.Commit(ctx, skipFor(w1)))
			Expect(end).To(Equal(3*telem.SecondTS + 1))
			Expect(skipped).To(BeFalse())
			closeWriters(ctx, w0, w1)
			Expect(values(ctx, d, telem.TimeRangeMax)).To(Equal([]int64{1, 3}))
		},
	)

	DescribeTable("Should hold the index while a write past a gap restarts the domain "+
		"of its data",
		func(ctx SpecContext, opts ...cesium.Option) {
			gfs := newGatedFS(fs.NewMem())
			db = mustOpenDBOnFS(ctx, gfs, opts...)
			create(ctx)
			a := open(ctx, 1*telem.SecondTS, false, idx, y)
			b := open(ctx, 2*telem.SecondTS, false, idx, z)
			mustWrite(ctx, a, indexed(y, 1))
			mustWrite(ctx, b, indexed(z, 2, 3))
			gate := gfs.gateFor(y)
			gate.armed.Store(true)
			DeferCleanup(gate.open)
			restarted := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				mustWrite(ctx, a, indexed(y, 4))
				close(restarted)
			}()
			Eventually(gate.entered).Should(Receive())
			wrote := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				mustWrite(ctx, b, indexed(z, 5))
				close(wrote)
			}()
			Consistently(wrote, 100*time.Millisecond).ShouldNot(BeClosed())
			gate.open()
			Eventually(restarted).Should(BeClosed())
			Eventually(wrote).Should(BeClosed())
			closeWriters(ctx, a, b)
		},
		// Each data commit then opens a new file, where the gate holds it.
		Entry("while it commits the data", cesium.WithFileSizeCap(8*telem.Byte)),
		// The end of the domain then looks for a file, where the gate holds it.
		Entry("while it ends the domain"),
	)

	It("Should keep the committed samples of a writer at their stamps after a reopen "+
		"before the writer commits",
		func(ctx SpecContext) {
			fsys := fs.NewMem()
			db = openDBOnFS(ctx, fsys)
			stop := StartRun(db.Run)
			create(ctx)
			a := open(ctx, 1*telem.SecondTS, false, idx, y)
			b := open(ctx, 2*telem.SecondTS, false, idx, z)
			mustWrite(ctx, a, indexed(y, 1))
			mustWrite(ctx, b, indexed(z, 2, 3))
			mustWrite(ctx, a, indexed(y, 4))
			closeWriters(ctx, a, b)
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			db = mustOpenDBOnFS(ctx, fsys)
			Expect(values(ctx, y, telem.TimeRangeMax)).To(Equal([]int64{1}))
			Expect(between(ctx, y, 1, 2)).To(Equal([]int64{1}))
			Expect(between(ctx, y, 2, 5)).To(BeEmpty())
		},
	)

	Context("Writers that take turns on a channel without its index", func() {
		var a, b *cesium.Writer
		BeforeEach(func() {
			DeferCleanup(func() { a, b = nil, nil })
		})
		skipAll := func(cesium.ChannelKey) bool { return true }
		BeforeEach(func(ctx SpecContext) {
			db = mustOpenDBOnFS(ctx, fs.NewMem())
			create(ctx)
			Expect(write(ctx, db, 1*telem.SecondTS, telem.UnaryFrame(
				idx,
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
			))).To(Succeed())
			a = open(ctx, 1*telem.SecondTS, false, d)
			b = open(ctx, 1*telem.SecondTS, false, d)
		})
		// skipped writes fr with w while another writer holds the channel.
		skipped := func(ctx SpecContext, w *cesium.Writer, fr cesium.Frame) {
			GinkgoHelper()
			_, ok := MustSucceed2(w.Write(ctx, fr, skipAll))
			Expect(ok).To(BeTrue())
		}

		It("Should store each turn at its stamps when every writer writes each frame",
			func(ctx SpecContext) {
				mustWrite(ctx, a, dataOf(101, 102))
				skipped(ctx, b, dataOf(201, 202))
				skipped(ctx, a, dataOf(103))
				mustWrite(ctx, b, dataOf(203))
				skipped(ctx, b, dataOf(204))
				mustWrite(ctx, a, dataOf(104))
				mustCommit(ctx, a)
				mustCommit(ctx, b)
				closeWriters(ctx, a, b)
				Expect(between(ctx, d, 1, 5)).To(Equal([]int64{101, 102, 203, 104}))
			},
		)

		It("Should store each turn at its stamps when only the holder writes",
			func(ctx SpecContext) {
				c := open(ctx, 2*telem.SecondTS, false, d)
				mustWrite(ctx, a, dataOf(101))
				mustWrite(ctx, c, dataOf(202))
				mustWrite(ctx, a, dataOf(103))
				mustCommit(ctx, a)
				mustCommit(ctx, c)
				closeWriters(ctx, a, b, c)
				Expect(between(ctx, d, 1, 4)).To(Equal([]int64{101, 202, 103}))
			},
		)
	})

	It("Should store the turns of writers without the index at their positions while "+
		"an index writer stays open",
		func(ctx SpecContext) {
			db = mustOpenDBOnFS(ctx, fs.NewMem())
			create(ctx)
			c := open(ctx, 1*telem.SecondTS, false, idx)
			mustWrite(ctx, c, telem.UnaryFrame(idx, telem.NewSeriesSecondsTSV(1, 2, 3)))
			mustCommit(ctx, c)
			a := open(ctx, 1*telem.SecondTS, false, d)
			b := open(ctx, 1*telem.SecondTS, false, d)
			mustWrite(ctx, a, dataOf(101))
			mustWrite(ctx, b, dataOf(202))
			mustWrite(ctx, a, dataOf(103))
			mustCommit(ctx, b)
			mustCommit(ctx, a)
			closeWriters(ctx, a, b, c)
			Expect(between(ctx, d, 1, 4)).To(Equal([]int64{101, 202, 103}))
		},
	)

	It("Should show the index stamps of a write that restarts a shared data domain "+
		"only once the write commits",
		func(ctx SpecContext) {
			db = mustOpenDBOnFS(ctx, fs.NewMem())
			create(ctx)
			Expect(write(ctx, db, 1*telem.SecondTS, telem.UnaryFrame(
				idx,
				telem.NewSeriesSecondsTSV(1, 2),
			))).To(Succeed())
			a := open(ctx, 1*telem.SecondTS, false, d)
			mustWrite(ctx, a, dataOf(101))
			b := open(ctx, 5*telem.SecondTS, false, idx, d)
			mustWrite(ctx, b, indexed(d, 5, 6))
			Expect(between(ctx, idx, 5, 7)).To(BeEmpty())
			Expect(mustCommit(ctx, b)).To(Equal(6*telem.SecondTS + 1))
			closeWriters(ctx, a, b)
			Expect(between(ctx, idx, 5, 7)).To(Equal([]int64{
				int64(5 * telem.SecondTS),
				int64(6 * telem.SecondTS),
			}))
			Expect(between(ctx, d, 1, 2)).To(Equal([]int64{101}))
			Expect(between(ctx, d, 5, 7)).To(Equal([]int64{5, 6}))
		},
	)

	DescribeTable(
		"Should store a write that restarts a shared data domain over a sample that the "+
			"index does not stamp at its own stamps, and show them only once it commits",
		func(ctx SpecContext, at telem.TimeStamp) {
			errs := make(chan error, 4)
			db = mustOpenDBOnFS(
				ctx,
				fs.NewMem(),
				cesium.WithErrorHandler(func(err error) { errs <- err }),
			)
			create(ctx)
			a := open(ctx, 5*telem.SecondTS, false, d)
			mustWrite(ctx, a, dataOf(101))
			b := open(ctx, 1, false, idx, d)
			mustWrite(ctx, b, indexed(d, at))
			Expect(values(ctx, idx, telem.TimeRangeMax)).To(BeEmpty())
			Expect(mustCommit(ctx, b)).To(Equal(at*telem.SecondTS + 1))
			closeWriters(ctx, a, b)
			Expect(values(ctx, idx, telem.TimeRangeMax)).
				To(Equal([]int64{int64(at * telem.SecondTS)}))
			Expect(values(ctx, d, telem.TimeRangeMax)).To(Equal([]int64{int64(at)}))
			Expect(errs).ToNot(Receive())
		},
		Entry("at the epoch", telem.TimeStamp(0)),
		Entry("before the domain", telem.TimeStamp(1)),
		Entry("just before the domain", telem.TimeStamp(4)),
		Entry("after the domain", telem.TimeStamp(6)),
	)

	It("Should refuse a write that restarts a shared data domain at the stamp of its "+
		"first sample, which the index does not stamp, and keep the error",
		func(ctx SpecContext) {
			errs := make(chan error, 4)
			db = mustOpenDBOnFS(
				ctx,
				fs.NewMem(),
				cesium.WithErrorHandler(func(err error) { errs <- err }),
			)
			create(ctx)
			a := open(ctx, 5*telem.SecondTS, false, d)
			mustWrite(ctx, a, dataOf(101))
			b := open(ctx, 1, false, idx, d)
			Expect(b.Write(ctx, indexed(d, 5), nil)).
				Error().To(MatchError(index.ErrDiscontinuous))
			Expect(b.Commit(ctx, nil)).Error().To(MatchError(index.ErrDiscontinuous))
			Expect(b.Close(ctx)).To(MatchError(index.ErrDiscontinuous))
			Expect(a.Close(ctx)).To(Succeed())
			Expect(values(ctx, idx, telem.TimeRangeMax)).To(BeEmpty())
			Expect(values(ctx, d, telem.TimeRangeMax)).To(BeEmpty())
			Expect(errs).ToNot(Receive())
		},
	)

	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			DescribeTable(
				"Should start the new domain of a later data series of a frame at the "+
					"stamp of the write after a write that skipped it",
				func(ctx SpecContext, stamps []telem.TimeStamp) {
					db = mustOpenDBOnFS(ctx, openFS())
					create(ctx)
					Expect(write(ctx, db, 10*telem.SecondTS, telem.UnaryFrame(
						idx,
						telem.NewSeriesSecondsTSV(slices.Clone(stamps)...),
					))).To(Succeed())
					w := open(ctx, 10*telem.SecondTS, false, y, z)
					mustWrite(ctx, w, yz(1, 2))
					_, skipped := MustSucceed2(w.Write(ctx, yz(3), skipZ))
					Expect(skipped).To(BeTrue())
					mustWrite(ctx, w, yz(4))
					Expect(mustCommit(ctx, w)).To(Equal(13*telem.SecondTS + 1))
					closeWriters(ctx, w)
					Expect(between(ctx, y, 10, 14)).To(Equal([]int64{1, 2, 3, 4}))
					Expect(between(ctx, z, 10, 13)).To(Equal([]int64{1, 2}))
					Expect(between(ctx, z, 13, 14)).To(Equal([]int64{4}))
				},
				Entry(
					"when the index ends at the write",
					[]telem.TimeStamp{10, 11, 12, 13},
				),
				Entry(
					"when the index stamps a later sample",
					[]telem.TimeStamp{10, 11, 12, 13, 14},
				),
			)
			DescribeTable(
				"Should start the domain of a data series that the first writes of a "+
					"frame skipped at the stamp of its own first write",
				func(ctx SpecContext, skips int) {
					db = mustOpenDBOnFS(ctx, openFS())
					create(ctx)
					stamps := make([]telem.TimeStamp, skips+1)
					for i := range stamps {
						stamps[i] = telem.TimeStamp(10 + i)
					}
					Expect(write(ctx, db, 10*telem.SecondTS, telem.UnaryFrame(
						idx,
						telem.NewSeriesSecondsTSV(stamps...),
					))).To(Succeed())
					w := open(ctx, 10*telem.SecondTS, false, y, z)
					for i := range skips {
						_, skipped := MustSucceed2(w.Write(ctx, yz(int64(i+1)), skipZ))
						Expect(skipped).To(BeTrue())
					}
					mustWrite(ctx, w, yz(int64(skips+1)))
					first := 10 + skips
					Expect(mustCommit(ctx, w)).
						To(Equal(telem.TimeStamp(first)*telem.SecondTS + 1))
					closeWriters(ctx, w)
					all := make([]int64, skips+1)
					for i := range all {
						all[i] = int64(i + 1)
					}
					Expect(between(ctx, y, 10, first+1)).To(Equal(all))
					Expect(between(ctx, z, 10, first)).To(BeEmpty())
					Expect(between(ctx, z, first, first+1)).
						To(Equal([]int64{int64(skips + 1)}))
				},
				Entry("after one write that skipped it", 1),
				Entry("after two writes that skipped it", 2),
			)
			DescribeTable(
				"Should commit a later write of a writer of data alone at its own "+
					"stamp after a holder of the index wrote a later domain",
				func(ctx SpecContext, holderEnds bool) {
					db = mustOpenDBOnFS(ctx, openFS())
					create(ctx)
					Expect(write(ctx, db, 10*telem.SecondTS, telem.UnaryFrame(
						idx,
						telem.NewSeriesSecondsTSV(10, 11, 12),
					))).To(Succeed())
					w := open(ctx, 10*telem.SecondTS, false, d)
					mustWrite(ctx, w, dataOf(1))
					Expect(mustCommit(ctx, w)).To(Equal(10*telem.SecondTS + 1))
					h := open(ctx, 20*telem.SecondTS, false, idx, d)
					mustWrite(ctx, h, indexed(d, 20))
					Expect(mustCommit(ctx, h)).To(Equal(20*telem.SecondTS + 1))
					if holderEnds {
						Expect(h.EndDomain(ctx, nil)).To(BeFalse())
					}
					closeWriters(ctx, h)
					mustWrite(ctx, w, dataOf(2))
					Expect(mustCommit(ctx, w)).To(Equal(11*telem.SecondTS + 1))
					closeWriters(ctx, w)
					Expect(between(ctx, d, 10, 12)).To(Equal([]int64{1, 2}))
					Expect(between(ctx, d, 20, 21)).To(Equal([]int64{20}))
				},
				Entry("when the holder closes", false),
				Entry("when the holder ends its domain, then closes", true),
			)
		})
	}
})
