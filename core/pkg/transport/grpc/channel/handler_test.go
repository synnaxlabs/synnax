// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/synnax/pkg/api/channel/pb"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	grpcchannel "github.com/synnaxlabs/synnax/pkg/transport/grpc/channel"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

var _ = Describe("Create", func() {
	It("Should reject a virtual channel from a v0.62 client", func(ctx SpecContext) {
		var received []channel.CreateRequest
		transport.ChannelCreate.BindHandler(func(
			_ context.Context,
			req channel.CreateRequest,
		) (channel.CreateResponse, error) {
			received = append(received, req)
			return channel.CreateResponse{}, nil
		})
		// v0.62 sent virtual on field 7 and left out an exclusive concurrency.
		ch := protowire.AppendTag(nil, 2, protowire.BytesType)
		ch = protowire.AppendString(ch, "pressure")
		ch = protowire.AppendTag(ch, 4, protowire.BytesType)
		ch = protowire.AppendString(ch, "float32")
		ch = protowire.AppendTag(ch, 7, protowire.VarintType)
		ch = protowire.AppendVarint(ch, 1)
		b := protowire.AppendTag(nil, 1, protowire.BytesType)
		b = protowire.AppendBytes(b, ch)
		var decoded grpcchannel.CreateRequest
		Expect(proto.Unmarshal(b, &decoded)).To(Succeed())
		client := grpcchannel.NewChannelCreateServiceClient(conn)
		Expect(client.Exec(ctx, &decoded)).Error().To(MatchError(SatisfyAll(
			ContainSubstring("unrecognized Concurrency value: CONCURRENCY_UNSPECIFIED"),
			ContainSubstring(`"path":["channels"`),
		)))
		Expect(received).To(BeEmpty())
	})
})

var _ = Describe("Retrieve", func() {
	var (
		client   grpcchannel.ChannelRetrieveServiceClient
		received channel.RetrieveRequest
		response channel.RetrieveResponse
	)

	BeforeEach(func() {
		client = grpcchannel.NewChannelRetrieveServiceClient(conn)
		received = channel.RetrieveRequest{}
		response = channel.RetrieveResponse{}
		transport.ChannelRetrieve.BindHandler(func(
			_ context.Context,
			req channel.RetrieveRequest,
		) (channel.RetrieveResponse, error) {
			received = req
			return response, nil
		})
	})

	It("Should decode a filter tree", func(ctx SpecContext) {
		req := channel.RetrieveRequest{
			Where: &svcchannel.Where{
				Or: []svcchannel.Where{
					{Key: &filter.Set[svcchannel.Key]{In: []svcchannel.Key{1048577}}},
					{Handle: &filter.String{Regex: new("^pressure")}},
				},
				Not: &svcchannel.Where{
					DataType: &filter.Set[telem.DataType]{
						In: []telem.DataType{telem.StringT},
					},
				},
				Leaseholder: &filter.Set[node.Key]{Eq: new(node.Key(1))},
				Virtual:     new(false),
			},
			SearchTerm: "pressure",
			Limit:      new(uint32(10)),
		}
		MustSucceed(client.Exec(ctx, &grpcchannel.RetrieveRequest{
			Request: MustSucceed(pb.RetrieveRequestToPB(req)),
		}))
		Expect(received).To(Equal(req))
	})

	It("Should reject a request that sends the reserved keys field", func(
		ctx SpecContext,
	) {
		b := protowire.AppendTag(nil, 2, protowire.VarintType)
		b = protowire.AppendVarint(b, 1048577)
		var decoded grpcchannel.RetrieveRequest
		Expect(proto.Unmarshal(b, &decoded)).To(Succeed())
		Expect(client.Exec(ctx, &decoded)).Error().To(MatchError(ContainSubstring(
			"sy.validation---grpc.channel.RetrieveRequest has unknown fields",
		)))
	})

	It("Should reject a request that sends the reserved range key field", func(
		ctx SpecContext,
	) {
		b := protowire.AppendTag(nil, 6, protowire.BytesType)
		b = protowire.AppendString(b, "a3c0b7a6-0a52-4a8e-9f2f-6c1f0e4a9d10")
		var decoded grpcchannel.RetrieveRequest
		Expect(proto.Unmarshal(b, &decoded)).To(Succeed())
		Expect(client.Exec(ctx, &decoded)).Error().To(MatchError(ContainSubstring(
			"sy.validation---grpc.channel.RetrieveRequest has unknown fields",
		)))
	})

	It("Should reject an unknown field inside the request", func(ctx SpecContext) {
		inner := protowire.AppendTag(nil, 99, protowire.VarintType)
		inner = protowire.AppendVarint(inner, 1)
		b := protowire.AppendTag(nil, 5, protowire.BytesType)
		b = protowire.AppendBytes(b, inner)
		var decoded grpcchannel.RetrieveRequest
		Expect(proto.Unmarshal(b, &decoded)).To(Succeed())
		Expect(client.Exec(ctx, &decoded)).Error().To(MatchError(ContainSubstring(
			"sy.validation---api.channel.pb.RetrieveRequest has unknown fields",
		)))
	})

	It("Should encode a calculated channel with its calculation", func(
		ctx SpecContext,
	) {
		ch := channel.Channel{
			Key:         1048577,
			Handle:        "pressure",
			DataType:    telem.Float32T,
			Virtual:     true,
			Calculated:  true,
			Calculation: new(uuid.MustParse("6f1c2c4e-1a9b-4b8e-8d3f-2a7c5e9b0d14")),
		}
		response = channel.RetrieveResponse{Channels: []channel.Channel{ch}}
		res := MustSucceed(pb.RetrieveResponseFromPB(
			MustSucceed(client.Exec(ctx, &grpcchannel.RetrieveRequest{
				Request: &pb.RetrieveRequest{},
			})),
		))
		Expect(res.Channels).To(Equal([]channel.Channel{ch}))
	})
})
