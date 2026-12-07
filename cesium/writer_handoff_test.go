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
		clock, data cesium.ChannelKey
	)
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
		db = mustOpenDBOnFS(
			ctx,
			fs.NewMem(),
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
	DescribeTable("Should go on with the stretch of the clock after a handoff only "+
		"when the next write starts within 3 steps of its last stamp", func(
		ctx SpecContext,
		at telem.TimeStamp,
		continues bool,
	) {
		first := committedFirst(ctx, clock)
		w := MustSucceed(db.Handoff(ctx, first, next(clock)))
		mustWrite(ctx, w, telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(at)))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
		of := make(map[telem.TimeStamp]telem.Alignment)
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, clock))
		for _, s := range fr.Get(clock).Series {
			for i, stamp := range s.Unmarshal[telem.TimeStamp]() {
				of[stamp] = s.Alignment.AddSamples(uint32(i))
			}
		}
		last, written := of[13*telem.SecondTS], of[at*telem.SecondTS]
		if continues {
			Expect(written).To(Equal(last.AddSamples(1)))
			return
		}
		Expect(written.SampleIndex()).To(BeZero())
		Expect(written.DomainIndex()).ToNot(Equal(last.DomainIndex()))
	},
		Entry("within 3 steps", telem.TimeStamp(14), true),
		Entry("past 3 steps", telem.TimeStamp(20), false),
	)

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
