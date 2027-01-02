// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package codec_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Advance", func() {
	resolver := mapResolver{1: telem.Float32T, 2: telem.Float32T, 3: telem.Float32T}
	samples := []keyed{
		{1, telem.NewSeriesV[float32](1)},
		{2, telem.NewSeriesV[float32](2)},
		{3, telem.NewSeriesV[float32](3)},
	}

	// open returns a codec with the state of {1}, with a round trip of samples through
	// it to a codec that also holds the states of updates.
	open := func(
		ctx SpecContext,
		updates ...channel.Keys,
	) (*codec.Codec, func() framer.Frame) {
		GinkgoHelper()
		enc, dec := codec.NewDynamic(resolver), codec.NewDynamic(resolver)
		Expect(enc.Update(ctx, channel.Keys{1})).To(Succeed())
		Expect(dec.Update(ctx, channel.Keys{1})).To(Succeed())
		for _, keys := range updates {
			Expect(dec.Update(ctx, keys)).To(Succeed())
		}
		return enc, func() framer.Frame {
			GinkgoHelper()
			encoded := MustSucceed(enc.Encode(ctx, multi(samples...)))
			return MustSucceed(dec.Decode(encoded))
		}
	}
	advance := func(ctx SpecContext, c *codec.Codec, n int, keys ...channel.Key) {
		GinkgoHelper()
		c.Advance(n, keys, MustSucceed(c.Resolve(ctx, keys)))
	}

	It("Should encode under the keys of each update from its Advance on", func(
		ctx SpecContext,
	) {
		enc, roundTrip := open(ctx, channel.Keys{1, 2}, channel.Keys{1, 2, 3})
		expectSeries(roundTrip(), samples[:1]...)
		advance(ctx, enc, 1, 1, 2)
		expectSeries(roundTrip(), samples[:2]...)
		advance(ctx, enc, 2, 1, 2, 3)
		expectSeries(roundTrip(), samples...)
	})

	It(
		"Should stay in step with a decoder across the updates that it passes over",
		func(
			ctx SpecContext,
		) {
			enc, roundTrip := open(
				ctx,
				channel.Keys{2},
				channel.Keys{3},
				channel.Keys{1, 2},
			)
			advance(ctx, enc, 3, 1, 2)
			expectSeries(roundTrip(), samples[:2]...)
		},
	)

	It("Should advance before the first encode", func(ctx SpecContext) {
		enc, roundTrip := open(ctx, channel.Keys{1, 2})
		advance(ctx, enc, 1, 1, 2)
		expectSeries(roundTrip(), samples[:2]...)
	})

	It("Should keep its keys at a count at or below the last", func(ctx SpecContext) {
		enc, roundTrip := open(ctx, channel.Keys{1, 2}, channel.Keys{1, 2, 3})
		advance(ctx, enc, 2, 1, 2, 3)
		advance(ctx, enc, 2, 1)
		advance(ctx, enc, 1, 1)
		advance(ctx, enc, 0, 1)
		expectSeries(roundTrip(), samples...)
	})

	It("Should start a codec that has no keys", func(ctx SpecContext) {
		enc, dec := codec.NewDynamic(resolver), codec.NewDynamic(resolver)
		Expect(enc.Initialized()).To(BeFalse())
		advance(ctx, enc, 1, 2)
		Expect(enc.Initialized()).To(BeTrue())
		Expect(dec.Update(ctx, channel.Keys{2})).To(Succeed())
		encoded := MustSucceed(enc.Encode(ctx, multi(samples...)))
		expectSeries(MustSucceed(dec.Decode(encoded)), samples[1])
	})
})

var _ = Describe("Resolve", func() {
	It("Should return the data types of the keys in order", func(ctx SpecContext) {
		c := codec.NewDynamic(mapResolver{1: telem.Float32T, 2: telem.Int64T})
		Expect(c.Resolve(ctx, channel.Keys{2, 1})).To(Equal(
			[]telem.DataType{telem.Int64T, telem.Float32T},
		))
	})

	It("Should return the error of the channel resolver", func(ctx SpecContext) {
		failure := errors.New("no data types")
		c := codec.NewDynamic(configResolver{dataTypesErr: failure})
		Expect(c.Resolve(ctx, channel.Keys{1})).Error().To(MatchError(failure))
	})

	It("Should return an error for a key with no data type", func(ctx SpecContext) {
		c := codec.NewDynamic(configResolver{
			dataTypes: map[channel.Key]telem.DataType{1: telem.Float32T},
		})
		Expect(c.Resolve(ctx, channel.Keys{1, 2})).Error().To(And(
			MatchError(query.ErrNotFound),
			MatchError(ContainSubstring("1 data types for 2 channel keys")),
		))
	})
})
