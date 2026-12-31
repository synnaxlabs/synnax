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
	apiserver "github.com/synnaxlabs/synnax/pkg/api/websocket/server"
	"github.com/synnaxlabs/synnax/pkg/api/websocket/server/pb"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/websocket/server"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Translator", func() {
	DescribeTable("Should round trip a retrieve request",
		func(req apiserver.RetrieveRequest) {
			translated := MustSucceed(pb.RetrieveRequestToPB(req))
			Expect(pb.RetrieveRequestFromPB(translated)).To(Equal(req))
		},
		Entry("with no options", apiserver.RetrieveRequest{}),
		Entry("with every option", func() apiserver.RetrieveRequest {
			key := uuid.New()
			r := rack.NewKey(1, 2)
			return apiserver.RetrieveRequest{
				Where: &server.Where{
					Or: []server.Where{
						{Key: &filter.Set[server.Key]{Eq: &key}},
						{Rack: &filter.Set[rack.Key]{Eq: &r}},
					},
					Not: &server.Where{Name: &filter.String{Eq: new("Old")}},
				},
				SearchTerm: "Feed",
				Order: &apiserver.Order{
					Field:      apiserver.OrderFieldName,
					Descending: true,
				},
				After:         &apiserver.Cursor{Key: uuid.New(), Name: new("Feed")},
				Limit:         new(uint32(10)),
				IncludeStatus: true,
			}
		}()),
	)

	It("Should round trip a retrieve response", func() {
		res := apiserver.RetrieveResponse{
			Servers: []server.Server{
				{
					Key:       uuid.New(),
					Rack:      rack.NewKey(1, 2),
					Name:      "Feed",
					Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
					Address: net.Address{
						Host: "feed.local",
						Port: new(uint16(8080)),
					},
					Path:  "/stream",
					Query: []http.QueryParam{},
					Auth: auth.Auth{
						Variant: auth.BearerAuth{Token: uuid.New()},
					},
					Headers:        []http.Header{},
					MaxMessageSize: 16777216,
				},
			},
			Seq: 7,
		}
		translated := MustSucceed(pb.RetrieveResponseToPB(res))
		Expect(pb.RetrieveResponseFromPB(translated)).To(Equal(res))
	})

	It("Should decode a nil retrieve request as an empty one", func() {
		Expect(pb.RetrieveRequestFromPB(nil)).To(Equal(apiserver.RetrieveRequest{}))
	})

	It("Should reject an order field it does not know", func() {
		Expect(pb.OrderFieldToPB(apiserver.OrderField("rack"))).Error().
			To(MatchError(ContainSubstring("unrecognized")))
		Expect(pb.OrderFieldFromPB(pb.OrderField_ORDER_FIELD_UNSPECIFIED)).Error().
			To(MatchError(ContainSubstring("unrecognized")))
	})

	It("Should reject a cursor key that is not a UUID", func() {
		translated := MustSucceed(pb.CursorToPB(apiserver.Cursor{Key: uuid.New()}))
		translated.Key = "not-a-uuid"
		Expect(pb.CursorFromPB(translated)).Error().
			To(MatchError(ContainSubstring("invalid uuid")))
	})
})
