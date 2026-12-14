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
	"math/rand/v2"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Handoff", func() {
	var (
		db          *cesium.DB
		syncs       *atomic.Int64
		clock, data cesium.ChannelKey
	)
	BeforeEach(func() { DeferCleanup(func() { db = nil }) })
	create := func(ctx SpecContext) {
		GinkgoHelper()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key:      clock,
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{
				Key:      data,
				Index:    clock,
				DataType: telem.Int64T,
			},
		)).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) {
		syncs = &atomic.Int64{}
		db = mustOpenDBOnFS(
			ctx,
			segmentSyncFS{FS: fs.NewMem(), syncs: syncs},
			cesium.WithPointerLog(),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		)
		clock, data = GenerateChannelKey(), GenerateChannelKey()
		create(ctx)
	})
	config := func(keys ...cesium.ChannelKey) cesium.WriterConfig {
		return cesium.WriterConfig{
			Channels: keys,
			Clock:    clock,
			Start:    10 * telem.SecondTS,
		}
	}
	// openFirst opens a writer of the clock and the data, and writes four samples at
	// seconds 10 to 13 with no commit.
	openFirst := func(ctx SpecContext) *cesium.Writer {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, config(clock, data)))
		mustWrite(ctx, w, telem.MultiFrame(
			[]cesium.ChannelKey{clock, data},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12, 13),
				telem.NewSeriesV[int64](1, 2, 3, 4),
			},
		))
		return w
	}
	stored := func(ctx SpecContext, key cesium.ChannelKey) int64 {
		GinkgoHelper()
		return MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).Len()
	}
	// committedFirst opens a writer of keys, which holds the clock, and commits the
	// samples of openFirst for them.
	committedFirst := func(ctx SpecContext, keys ...cesium.ChannelKey) *cesium.Writer {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, config(keys...)))
		series := []telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12, 13)}
		if len(keys) > 1 {
			series = append(series, telem.NewSeriesV[int64](1, 2, 3, 4))
		}
		mustWrite(ctx, w, telem.MultiFrame(keys, series))
		MustSucceed2(w.Commit(ctx, nil))
		return w
	}
	// next is the config of keys that starts after the samples of committedFirst.
	next := func(keys ...cesium.ChannelKey) cesium.WriterConfig {
		cfg := config(keys...)
		cfg.Start = 13*telem.SecondTS + 1
		return cfg
	}
	DescribeTable(
		"Should start a new stretch after a handoff",
		func(ctx SpecContext, open func(SpecContext) *cesium.Writer) {
			w := MustSucceed(db.Handoff(ctx, open(ctx), next(clock)))
			mustWrite(
				ctx,
				w,
				telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(14)),
			)
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
			series := MustSucceed(
				db.Read(ctx, telem.TimeRangeMax, clock),
			).Get(clock).
				Series
			Expect(series).To(HaveLen(2))
			Expect(series[1].Alignment.DomainIndex()).
				ToNot(Equal(series[0].Alignment.DomainIndex()))
		},
		Entry("from a writer that committed", func(ctx SpecContext) *cesium.Writer {
			return committedFirst(ctx, clock)
		}),
		Entry(
			"from a writer that wrote nothing after a clean close",
			func(ctx SpecContext) *cesium.Writer {
				Expect(committedFirst(ctx, clock).Close()).To(Succeed())
				return MustSucceed(db.OpenWriter(ctx, next(clock)))
			},
		),
		Entry("from a writer of other keys", func(ctx SpecContext) *cesium.Writer {
			return committedFirst(ctx, clock, data)
		}),
	)

	It("Should hand a writer on in place to a writer of its keys, with no sync",
		func(ctx SpecContext) {
			first := committedFirst(ctx, clock)
			cfg := next(clock)
			cfg.EnableAutoCommit = new(true)
			w := MustSucceed(db.Handoff(ctx, first, cfg))
			Expect(w).To(BeIdenticalTo(first))
			Expect(syncs.Load()).To(BeZero())
			mustWrite(ctx, w, telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(14)))
			Expect(stored(ctx, clock)).To(Equal(int64(5)))
			Expect(w.Close()).To(Succeed())
		})

	DescribeTable("Should close a writer and open the next at a handoff that changes",
		func(
			ctx SpecContext,
			change func(SpecContext) (*cesium.Writer, cesium.WriterConfig),
		) {
			first, cfg := change(ctx)
			w := MustSucceed(db.Handoff(ctx, first, cfg))
			Expect(w).ToNot(BeIdenticalTo(first))
			Expect(syncs.Load()).To(BeNumerically(">", 0))
			Expect(first.Write(ctx, telem.Frame[cesium.ChannelKey]{}, nil)).Error().
				To(MatchError(cesium.ErrWriterClosed))
			Expect(w.Close()).To(Succeed())
		},
		Entry("its keys", func(ctx SpecContext) (*cesium.Writer, cesium.WriterConfig) {
			return committedFirst(ctx, clock), next(clock, data)
		}),
		Entry(
			"its keys to as many others",
			func(ctx SpecContext) (*cesium.Writer, cesium.WriterConfig) {
				other := GenerateChannelKey()
				Expect(db.CreateChannel(ctx, cesium.Channel{
					Key:      other,
					Index:    clock,
					DataType: telem.Int64T,
				})).To(Succeed())
				return committedFirst(ctx, clock, data), next(clock, other)
			},
		),
		Entry("its bound", func(ctx SpecContext) (*cesium.Writer, cesium.WriterConfig) {
			cfg := next(clock)
			cfg.Bounded = true
			return committedFirst(ctx, clock), cfg
		}),
	)

	It("Should hand an unstored writer on in place", func(ctx SpecContext) {
		cfg := config(clock)
		cfg.Unstored = true
		first := MustSucceed(db.OpenWriter(ctx, cfg))
		mustWrite(ctx, first, telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(10)))
		MustSucceed2(first.Commit(ctx, nil))
		Expect(db.Handoff(ctx, first, cfg)).To(BeIdenticalTo(first))
		Expect(first.Close()).To(Succeed())
	})

	It("Should go on after an in-place handoff as a writer that opened at its start",
		func(ctx SpecContext) {
			cfg := config(clock)
			cfg.Start = 20 * telem.SecondTS
			w := MustSucceed(db.Handoff(ctx, committedFirst(ctx, clock), cfg))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(20 * telem.SecondTS))
			mustWrite(ctx, w, telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(30)))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
			cfg.Start = 31 * telem.SecondTS
			last := MustSucceed(db.OpenWriter(ctx, cfg))
			mustWrite(ctx, last, telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(31)))
			MustSucceed2(last.Commit(ctx, nil))
			Expect(last.Close()).To(Succeed())
			series := MustSucceed(db.Read(ctx, telem.TimeRangeMax, clock)).
				Get(clock).Series
			Expect(series).To(HaveLen(3))
			Expect(series[2].Alignment.DomainIndex()).
				ToNot(Equal(series[1].Alignment.DomainIndex()))
		})

	It("Should drop the samples of a key that the last commit held", func(
		ctx SpecContext,
	) {
		w := openFirst(ctx)
		_, skipped := MustSucceed2(w.Commit(ctx, func(k cesium.ChannelKey) bool {
			return k == data
		}))
		Expect(skipped).To(BeTrue())
		Expect(MustSucceed(db.Handoff(ctx, w, next(clock))).Close()).To(Succeed())
		Expect(stored(ctx, clock)).To(Equal(int64(4)))
		Expect(stored(ctx, data)).To(BeZero())
	})

	It("Should store the samples of a held key after an in-place handoff to a start "+
		"before them", func(ctx SpecContext) {
		// The commit seals the segment of the clock at the cap. Its stamps would
		// otherwise keep the writer from a move to an earlier start.
		db = mustOpenDBOnFS(
			ctx,
			fs.NewMem(),
			cesium.WithPointerLog(),
			cesium.WithFileSizeCap(16),
		)
		create(ctx)
		w := openFirst(ctx)
		_, skipped := MustSucceed2(w.Commit(ctx, func(k cesium.ChannelKey) bool {
			return k == data
		}))
		Expect(skipped).To(BeTrue())
		cfg := config(clock, data)
		cfg.Start = 5 * telem.SecondTS
		Expect(db.Handoff(ctx, w, cfg)).To(BeIdenticalTo(w))
		mustWrite(ctx, w, telem.MultiFrame(
			[]cesium.ChannelKey{clock, data},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(5, 6),
				telem.NewSeriesV[int64](5, 6),
			},
		))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
		Expect(stored(ctx, clock)).To(Equal(int64(6)))
		Expect(stored(ctx, data)).To(Equal(int64(6)))
	})

	It(
		"Should refuse a handoff that starts in data another writer stored",
		func(ctx SpecContext) {
			other := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{clock},
				Clock:    clock,
				Start:    30 * telem.SecondTS,
			}))
			mustWrite(
				ctx,
				other,
				telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(30, 31)),
			)
			MustSucceed2(other.Commit(ctx, nil))
			Expect(other.Close()).To(Succeed())
			cfg := config(clock)
			cfg.Start = 30 * telem.SecondTS
			Expect(db.Handoff(ctx, committedFirst(ctx, clock), cfg)).
				Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("inside its stored data")),
					Not(beMarked(cesium.ErrHandoffRefused)),
				))
			Expect(stored(ctx, clock)).To(Equal(int64(6)))
		},
	)

	It("Should hand off before data that another writer stored",
		func(ctx SpecContext) {
			other := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{clock},
				Clock:    clock,
				Start:    30 * telem.SecondTS,
			}))
			mustWrite(ctx, other, telem.UnaryFrame(
				clock,
				telem.NewSeriesSecondsTSV(30, 31),
			))
			MustSucceed2(other.Commit(ctx, nil))
			Expect(other.Close()).To(Succeed())
			first := committedFirst(ctx, clock)
			w := MustSucceed(db.Handoff(ctx, first, next(clock)))
			Expect(w.Close()).To(Succeed())
		})

	It("Should refuse a handoff that changes whether the writer stores samples",
		func(ctx SpecContext) {
			cfg := next(clock)
			cfg.Unstored = true
			Expect(db.Handoff(ctx, committedFirst(ctx, clock), cfg)).Error().
				To(MatchError(ContainSubstring("keeps whether it stores samples")))
			Expect(stored(ctx, clock)).To(Equal(int64(4)))
		})

	It("Should refuse a writer with nothing to move that starts in stored data", func(
		ctx SpecContext,
	) {
		first := openFirst(ctx)
		MustSucceed2(first.Commit(ctx, nil))
		Expect(db.Handoff(ctx, first, config(clock))).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("inside its stored data")),
				Not(beMarked(cesium.ErrHandoffRefused)),
			))
		Expect(stored(ctx, clock)).To(Equal(int64(4)))
	})

	It("Should refuse a handoff to a writer that does not write the clock", func(
		ctx SpecContext,
	) {
		first := openFirst(ctx)
		Expect(db.Handoff(ctx, first, config(data))).Error().
			To(MatchError(validate.ErrValidation))
		Expect(first.Write(ctx, telem.Frame[cesium.ChannelKey]{}, nil)).Error().
			To(MatchError(cesium.ErrWriterClosed))
	})

	It("Should refuse to move uncommitted samples, and drop them", func(
		ctx SpecContext,
	) {
		Expect(
			db.Handoff(ctx, openFirst(ctx), config(clock)),
		).Error().
			To(
				SatisfyAll(
					MatchError(errors.ErrUnsupported),
					MatchError(ContainSubstring(
						"dropped the uncommitted samples of clock",
					)),
					beMarked(cesium.ErrHandoffRefused),
				),
			)
		Expect(stored(ctx, clock)).To(BeZero())
		Expect(stored(ctx, data)).To(BeZero())
	})

	It("Should refuse a writer that failed, and close it", func(ctx SpecContext) {
		first := MustSucceed(db.OpenWriter(ctx, config(clock, data)))
		outOfOrder := MatchError(ContainSubstring("index out of order"))
		Expect(first.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{clock, data},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(11, 10),
				telem.NewSeriesV[int64](1, 2),
			},
		), nil)).Error().To(outOfOrder)
		Expect(db.Handoff(ctx, first, config(clock))).Error().
			To(SatisfyAll(outOfOrder, beMarked(cesium.ErrHandoffRefused)))
		w := MustSucceed(db.OpenWriter(ctx, config(clock)))
		Expect(w.Close()).To(Succeed())
	})

	It("Should open the next writer when there is nothing to move", func(
		ctx SpecContext,
	) {
		first := openFirst(ctx)
		MustSucceed2(first.Commit(ctx, nil))
		cfg := config(clock)
		cfg.Start = 13*telem.SecondTS + 1
		w := MustSucceed(db.Handoff(ctx, first, cfg))
		mustWrite(ctx, w, telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(14)))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(14*telem.SecondTS + 1))
		Expect(w.Close()).To(Succeed())
		Expect(stored(ctx, clock)).To(Equal(int64(5)))
		Expect(stored(ctx, data)).To(Equal(int64(4)))
	})

	It("Should fail on the old layout, and close the writer", func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, fs.NewMem())
		create(ctx)
		first := openFirst(ctx)
		Expect(db.Handoff(ctx, first, config(clock))).Error().
			To(SatisfyAll(
				MatchError(errors.ErrUnsupported),
				MatchError(ContainSubstring("the old layout hands off no writer")),
				beMarked(cesium.ErrHandoffRefused),
			))
		Expect(first.Write(ctx, telem.Frame[cesium.ChannelKey]{}, nil)).Error().
			To(MatchError(cesium.ErrWriterClosed))
		Expect(stored(ctx, clock)).To(BeZero())
	})
})
