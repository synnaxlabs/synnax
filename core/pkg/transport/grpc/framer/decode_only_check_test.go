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
	"io"
	"net"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	grpcframer "github.com/synnaxlabs/synnax/pkg/transport/grpc/framer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// decodeOnlyResolver counts its lookups and finds no channel.
type decodeOnlyResolver struct{ calls int }

var _ codec.ChannelResolver = (*decodeOnlyResolver)(nil)

func (r *decodeOnlyResolver) RetrieveDataTypes(
	context.Context,
	channel.Keys,
) ([]telem.DataType, error) {
	r.calls++
	return nil, nil
}

func (r *decodeOnlyResolver) RetrieveName(context.Context, channel.Key) string {
	return ""
}

var _ = Describe("Check: a gRPC writer open with a decode-only codec", func() {
	It("Should take an open that names channels that do not exist with no lookup, "+
		"and decode the frames of the open's channels after a set authority command",
		func(ctx SpecContext) {
			var (
				first  = channel.Key(51)
				second = channel.Key(52)
				keys   = channel.Keys{first, second}
				res    = &decodeOnlyResolver{}
				t      = &api.Transport{}
				srv    = grpc.NewServer()
				got    = make(chan framer.WriterRequest, 3)
			)
			grpcframer.New(t, res, errors.NewCodec(), alamos.Instrumentation{}).
				BindTo(srv)
			t.FrameWriter.BindHandler(func(
				_ context.Context,
				stream freighter.ServerStream[framer.WriterRequest, framer.WriterResponse],
			) error {
				for {
					req, err := stream.Receive()
					if err != nil {
						return errors.Skip(err, io.EOF)
					}
					got <- req
				}
			})
			lis := MustSucceed(net.Listen("tcp", "localhost:0"))
			go func() {
				defer GinkgoRecover()
				Expect(srv.Serve(lis)).To(Succeed())
			}()
			DeferCleanup(srv.Stop)
			conn := MustSucceed(grpc.NewClient(
				lis.Addr().String(),
				grpc.WithTransportCredentials(insecure.NewCredentials()),
			))
			DeferCleanup(conn.Close)
			client := MustSucceed(
				grpcframer.NewFrameWriterServiceClient(conn).Exec(ctx),
			)
			enc := codec.NewStatic(keys, []telem.DataType{telem.Int16T, telem.StringT})
			fr := frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesV[int16](3, 4),
				telem.NewSeriesV("x", "yz"),
			})
			for _, req := range []*grpcframer.WriterRequest{
				{
					Command: int32(framer.WriterCommandOpen),
					Config:  &grpcframer.WriterConfig{Keys: keys.Uint32()},
				},
				{
					Command: int32(framer.WriterCommandSetAuthority),
					Config: &grpcframer.WriterConfig{
						Keys:        channel.Keys{second}.Uint32(),
						Authorities: []uint32{100},
					},
				},
				{
					Command: int32(framer.WriterCommandWrite),
					Buffer:  MustSucceed(enc.Encode(ctx, fr)),
				},
			} {
				Expect(client.Send(req)).To(Succeed())
			}
			Expect(client.CloseSend()).To(Succeed())
			var open, authority, write framer.WriterRequest
			Eventually(got).Should(Receive(&open))
			Expect(open.Config.Keys).To(Equal(keys))
			Eventually(got).Should(Receive(&authority))
			Expect(authority.Command).To(Equal(framer.WriterCommandSetAuthority))
			Eventually(got).Should(Receive(&write))
			Expect(write.Frame.Get(first).Series[0]).
				To(MatchSeriesData(SeriesAt(fr, 0)))
			Expect(write.Frame.Get(second).Series[0]).
				To(MatchSeriesData(SeriesAt(fr, 1)))
			Expect(res.calls).To(BeZero())
		})
})
