// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package codec_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// countingResolver resolves the data types of the channels in types and counts its
// lookups.
type countingResolver struct {
	types map[channel.Key]telem.DataType
	calls int
}

var _ codec.ChannelResolver = (*countingResolver)(nil)

func (r *countingResolver) RetrieveDataTypes(
	_ context.Context,
	keys channel.Keys,
) ([]telem.DataType, error) {
	r.calls++
	out := make([]telem.DataType, len(keys))
	for i, k := range keys {
		dt, ok := r.types[k]
		if !ok {
			return nil, query.ErrNotFound
		}
		out[i] = dt
	}
	return out, nil
}

func (r *countingResolver) RetrieveName(
	context.Context,
	channel.Key,
) string {
	return ""
}

var _ = Describe("Check: decode-only codec states", func() {
	var (
		f64Key = channel.NewKey(1, 1)
		i32Key = channel.NewKey(1, 2)
		strKey = channel.NewKey(1, 3)
		types  = map[channel.Key]telem.DataType{
			f64Key: telem.Float64T,
			i32Key: telem.Int32T,
			strKey: telem.StringT,
		}
	)

	It("Should decode the frames that a peer encodes after each update, with no "+
		"channel lookup", func(ctx SpecContext) {
		enc := codec.NewDynamic(&countingResolver{types: types})
		decRes := &countingResolver{}
		dec := codec.NewDynamic(decRes)
		Expect(dec.Initialized()).To(BeFalse())
		Expect(enc.Update(ctx, channel.Keys{f64Key, i32Key})).To(Succeed())
		Expect(dec.UpdateDecodeOnly(channel.Keys{i32Key, f64Key, f64Key})).To(Succeed())
		Expect(dec.Initialized()).To(BeTrue())
		first := frame.NewMulti(
			channel.Keys{f64Key, i32Key},
			[]telem.Series{telem.NewSeriesV(1.5, 2.5), telem.NewSeriesV[int32](7, 8)},
		)
		decoded := MustSucceed(dec.Decode(MustSucceed(enc.Encode(ctx, first))))
		Expect(decoded.Get(f64Key).Series[0]).To(MatchSeriesData(SeriesAt(first, 0)))
		Expect(decoded.Get(i32Key).Series[0]).To(MatchSeriesData(SeriesAt(first, 1)))
		Expect(enc.Update(ctx, channel.Keys{i32Key, strKey})).To(Succeed())
		Expect(dec.UpdateDecodeOnly(channel.Keys{strKey, i32Key})).To(Succeed())
		second := frame.NewUnary(strKey, telem.NewSeriesV("a", "bc"))
		decoded = MustSucceed(dec.Decode(MustSucceed(enc.Encode(ctx, second))))
		Expect(channel.Keys(decoded.KeysSlice())).To(Equal(channel.Keys{strKey}))
		Expect(SeriesAt(decoded, 0)).To(MatchSeriesData(SeriesAt(second, 0)))
		Expect(decRes.calls).To(BeZero())
	})

	It("Should decode a frame of a channel that does not exist", func(ctx SpecContext) {
		missing := channel.NewKey(1, 99)
		dec := codec.NewDynamic(&countingResolver{})
		Expect(dec.UpdateDecodeOnly(channel.Keys{missing})).To(Succeed())
		enc := codec.NewStatic(channel.Keys{missing}, []telem.DataType{telem.Int64T})
		fr := frame.NewUnary(missing, telem.NewSeriesV[int64](4))
		decoded := MustSucceed(dec.Decode(MustSucceed(enc.Encode(ctx, fr))))
		Expect(SeriesAt(decoded, 0)).To(MatchSeriesData(SeriesAt(fr, 0)))
	})

	It("Should panic on Encode while the newest state is decode-only, and count the "+
		"state in the sequence of the next Update", func(ctx SpecContext) {
		res := &countingResolver{types: types}
		c := codec.NewDynamic(res)
		Expect(c.Update(ctx, channel.Keys{f64Key})).To(Succeed())
		fr := frame.NewUnary(f64Key, telem.NewSeriesV(3.0))
		MustSucceed(c.Encode(ctx, fr))
		Expect(c.UpdateDecodeOnly(channel.Keys{f64Key})).To(Succeed())
		Expect(func() { MustSucceed(c.Encode(ctx, fr)) }).
			To(PanicWith(ContainSubstring("UpdateDecodeOnly")))
		Expect(c.Update(ctx, channel.Keys{f64Key})).To(Succeed())
		encoded := MustSucceed(c.Encode(ctx, fr))
		// A peer that took the same three updates holds the frame's state at the same
		// sequence number.
		peer := codec.NewDynamic(res)
		Expect(peer.Update(ctx, channel.Keys{i32Key})).To(Succeed())
		Expect(peer.UpdateDecodeOnly(channel.Keys{i32Key})).To(Succeed())
		Expect(peer.UpdateDecodeOnly(channel.Keys{f64Key})).To(Succeed())
		decoded := MustSucceed(peer.Decode(encoded))
		Expect(SeriesAt(decoded, 0)).To(MatchSeriesData(SeriesAt(fr, 0)))
		// A peer one update behind reads the frame against another state.
		behind := codec.NewDynamic(res)
		Expect(behind.UpdateDecodeOnly(channel.Keys{f64Key})).To(Succeed())
		Expect(behind.UpdateDecodeOnly(channel.Keys{f64Key})).To(Succeed())
		Expect(behind.Decode(encoded)).Error().To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("invalid sequence number 3")),
		))
	})
})
