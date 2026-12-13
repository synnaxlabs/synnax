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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter/http"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/transport/http/framer"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// lookupCounter resolves the data types of the channels in types and counts its
// lookups.
type lookupCounter struct {
	types map[channel.Key]telem.DataType
	calls int
}

var _ codec.ChannelResolver = (*lookupCounter)(nil)

func (r *lookupCounter) RetrieveDataTypes(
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

func (r *lookupCounter) RetrieveName(context.Context, channel.Key) string { return "" }

var _ = Describe("Check: a WebSocket writer open with a decode-only codec", func() {
	It("Should take an open that names a channel that does not exist with no "+
		"lookup, decode the frames after it, and encode the responses",
		func(ctx SpecContext) {
			missing := channel.NewKey(1, 77)
			serverRes := &lookupCounter{}
			server := framer.NewCodec(ctx, codec.NewDynamic(serverRes))
			inner := codec.NewDynamic(
				&lookupCounter{types: map[channel.Key]telem.DataType{
					missing: telem.Float32T,
				}},
			)
			Expect(inner.Update(ctx, channel.Keys{missing})).To(Succeed())
			client := framer.NewCodec(ctx, inner)
			open := MustSucceed(client.Encode(http.WSMessage[apiframer.WriterRequest]{
				Type: http.WSMessageTypeData,
				Payload: apiframer.WriterRequest{
					Command: apiframer.WriterCommandOpen,
					Config:  apiframer.WriterConfig{Keys: channel.Keys{missing}},
				},
			}))
			var got http.WSMessage[apiframer.WriterRequest]
			Expect(server.Decode(open, &got)).To(Succeed())
			Expect(got.Payload.Config.Keys).To(Equal(channel.Keys{missing}))
			Expect(serverRes.calls).To(BeZero())
			fr := frame.NewUnary(missing, telem.NewSeriesV[float32](1.25, 2.5))
			write := MustSucceed(client.Encode(http.WSMessage[apiframer.WriterRequest]{
				Type: http.WSMessageTypeData,
				Payload: apiframer.WriterRequest{
					Command: apiframer.WriterCommandWrite,
					Frame:   fr,
				},
			}))
			got = http.WSMessage[apiframer.WriterRequest]{}
			Expect(server.Decode(write, &got)).To(Succeed())
			Expect(got.Payload.Command).To(Equal(apiframer.WriterCommandWrite))
			Expect(SeriesAt(got.Payload.Frame, 0)).To(MatchSeriesData(SeriesAt(fr, 0)))
			res := MustSucceed(server.Encode(http.WSMessage[apiframer.WriterResponse]{
				Type: http.WSMessageTypeData,
				Payload: apiframer.WriterResponse{
					Command:    apiframer.WriterCommandWrite,
					Authorized: true,
				},
			}))
			var back http.WSMessage[apiframer.WriterResponse]
			Expect(client.Decode(res, &back)).To(Succeed())
			Expect(back.Payload.Authorized).To(BeTrue())
			Expect(serverRes.calls).To(BeZero())
		})
})
