// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pb_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apisocket "github.com/synnaxlabs/synnax/pkg/api/udp/socket"
	"github.com/synnaxlabs/synnax/pkg/api/udp/socket/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Translator", func() {
	DescribeTable("Should round trip a retrieve request",
		func(req apisocket.RetrieveRequest) {
			translated := MustSucceed(pb.RetrieveRequestToPB(req))
			Expect(pb.RetrieveRequestFromPB(translated)).To(Equal(req))
		},
		Entry("with no options", apisocket.RetrieveRequest{}),
		Entry("with every option", func() apisocket.RetrieveRequest {
			key := uuid.New()
			r := rack.NewKey(1, 2)
			return apisocket.RetrieveRequest{
				Where: &socket.Where{
					Or: []socket.Where{
						{Key: &filter.Set[socket.Key]{Eq: &key}},
						{Rack: &filter.Set[rack.Key]{Eq: &r}},
					},
					Not: &socket.Where{Name: &filter.String{Eq: new("Old")}},
				},
				SearchTerm: "flow",
				Order: &apisocket.Order{
					Field:      apisocket.OrderFieldName,
					Descending: true,
				},
				After:         &apisocket.Cursor{Key: uuid.New(), Name: new("flow")},
				Limit:         new(uint32(10)),
				IncludeStatus: true,
			}
		}()),
	)

	DescribeTable("Should round trip a retrieve response",
		func(s socket.Socket) {
			res := apisocket.RetrieveResponse{Sockets: []socket.Socket{s}, Seq: 7}
			translated := MustSucceed(pb.RetrieveResponseToPB(res))
			Expect(pb.RetrieveResponseFromPB(translated)).To(Equal(res))
		},
		Entry("with a bound host, a port, and a remote", socket.Socket{
			Key:  uuid.New(),
			Rack: rack.NewKey(1, 2),
			Name: "flow",
			Local: net.BindAddress{
				Host: new(net.IP("0.0.0.0")),
				Port: new(uint16(5031)),
			},
			Remote: &net.Endpoint{Host: "10.0.0.7", Port: 5032},
		}),
		Entry("with no local host, port, or remote", socket.Socket{
			Key:  uuid.New(),
			Rack: rack.NewKey(1, 2),
			Name: "listener",
		}),
	)

	It("Should decode a nil retrieve request as an empty one", func() {
		Expect(pb.RetrieveRequestFromPB(nil)).To(Equal(apisocket.RetrieveRequest{}))
	})

	It("Should reject an order field it does not know", func() {
		Expect(pb.OrderFieldToPB(apisocket.OrderField("rack"))).Error().
			To(MatchError(ContainSubstring("unrecognized")))
		Expect(pb.OrderFieldFromPB(pb.OrderField_ORDER_FIELD_UNSPECIFIED)).Error().
			To(MatchError(ContainSubstring("unrecognized")))
	})

	It("Should reject a cursor key that is not a UUID", func() {
		translated := MustSucceed(pb.CursorToPB(apisocket.Cursor{Key: uuid.New()}))
		translated.Key = "not-a-uuid"
		Expect(pb.CursorFromPB(translated)).Error().
			To(MatchError(ContainSubstring("invalid uuid")))
	})
})
