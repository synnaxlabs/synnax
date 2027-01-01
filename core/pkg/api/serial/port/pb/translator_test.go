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
	apiport "github.com/synnaxlabs/synnax/pkg/api/serial/port"
	"github.com/synnaxlabs/synnax/pkg/api/serial/port/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port"
	"github.com/synnaxlabs/x/filter"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Translator", func() {
	DescribeTable("Should round trip a retrieve request",
		func(req apiport.RetrieveRequest) {
			translated := MustSucceed(pb.RetrieveRequestToPB(req))
			Expect(pb.RetrieveRequestFromPB(translated)).To(Equal(req))
		},
		Entry("with no options", apiport.RetrieveRequest{}),
		Entry("with every option", func() apiport.RetrieveRequest {
			key := uuid.New()
			r := rack.NewKey(1, 2)
			return apiport.RetrieveRequest{
				Where: &port.Where{
					Or: []port.Where{
						{Key: &filter.Set[port.Key]{Eq: &key}},
						{Rack: &filter.Set[rack.Key]{Eq: &r}},
					},
					Not: &port.Where{Name: &filter.String{Eq: new("Old")}},
				},
				SearchTerm: "GPS",
				Order: &apiport.Order{
					Field:      apiport.OrderFieldName,
					Descending: true,
				},
				After:         &apiport.Cursor{Key: uuid.New(), Name: new("GPS")},
				Limit:         new(uint32(10)),
				IncludeStatus: true,
			}
		}()),
	)

	It("Should reject an order field that it does not know", func() {
		Expect(pb.OrderToPB(apiport.Order{Field: "rack"})).Error().
			To(MatchError(ContainSubstring("unrecognized")))
		Expect(pb.OrderFromPB(&pb.Order{Field: pb.OrderField(99)})).Error().
			To(MatchError(ContainSubstring("unrecognized")))
	})

	It("Should reject a cursor key that is not a UUID", func() {
		translated := MustSucceed(pb.CursorToPB(apiport.Cursor{Key: uuid.New()}))
		translated.Key = "not-a-uuid"
		Expect(pb.CursorFromPB(translated)).Error().
			To(MatchError(ContainSubstring("invalid uuid")))
	})
})
