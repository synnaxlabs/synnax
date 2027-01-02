// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	grpcframer "github.com/synnaxlabs/synnax/pkg/transport/grpc/framer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("gRPC frames across key updates", func() {
	It("Should keep the keys of the frames in step across updates that add a "+
		"channel, remove it, and name no keys", func(ctx SpecContext) {
		a := createVirtualChannel(ctx, telem.Int64T)
		b := createVirtualChannel(ctx, telem.Int64T)
		both := slices.Concat(a, b)
		series := func(values ...int64) []telem.Series {
			out := make([]telem.Series, len(values))
			for i, v := range values {
				out[i] = telem.NewSeriesV(v)
			}
			return out
		}
		// The first response counts the update that adds b and the one that removes it,
		// the second counts no new update and still holds b, and the third also counts
		// the one that adds b again. No response counts the update with no keys.
		serve(
			transport.FrameStreamer,
			5,
			framer.StreamerResponse{
				Frame:     frame.NewMulti(a, series(1)),
				KeyUpdate: keyUpdate(2, a),
			},
			framer.StreamerResponse{
				Frame:     frame.NewMulti(both, series(2, 9)),
				KeyUpdate: keyUpdate(2, a),
			},
			framer.StreamerResponse{
				Frame:     frame.NewMulti(both, series(3, 4)),
				KeyUpdate: keyUpdate(3, both),
			},
		)
		res := exchange(
			MustSucceed(grpcframer.NewFrameStreamerServiceClient(conn).Exec(ctx)),
			3,
			&grpcframer.StreamerRequest{Keys: a.Uint32()},
			&grpcframer.StreamerRequest{Keys: both.Uint32()},
			&grpcframer.StreamerRequest{Keys: a.Uint32()},
			&grpcframer.StreamerRequest{},
			&grpcframer.StreamerRequest{Keys: both.Uint32()},
		)
		// A client advances its keys only on a request that names keys.
		dec := newClientCodec(ctx, a)
		for _, keys := range []channel.Keys{both, a, both} {
			Expect(dec.Update(ctx, keys)).To(Succeed())
		}
		first := MustSucceed(dec.Decode(res[0].Buffer))
		Expect(channel.Keys(first.KeysSlice())).To(Equal(a))
		Expect(SeriesAt(first, 0)).To(MatchSeriesData(telem.NewSeriesV[int64](1)))
		second := MustSucceed(dec.Decode(res[1].Buffer))
		Expect(channel.Keys(second.KeysSlice())).To(Equal(a))
		Expect(SeriesAt(second, 0)).To(MatchSeriesData(telem.NewSeriesV[int64](2)))
		third := MustSucceed(dec.Decode(res[2].Buffer))
		Expect(channel.Keys(third.KeysSlice())).To(Equal(both))
		Expect(third.Get(a[0]).Series[0]).
			To(MatchSeriesData(telem.NewSeriesV[int64](3)))
		Expect(third.Get(b[0]).Series[0]).
			To(MatchSeriesData(telem.NewSeriesV[int64](4)))
	}, SpecTimeout(10*time.Second))
})
