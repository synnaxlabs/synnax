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
	apibus "github.com/synnaxlabs/synnax/pkg/api/can/bus"
	"github.com/synnaxlabs/synnax/pkg/api/can/bus/pb"
	"github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/x/filter"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Translator", func() {
	DescribeTable("Should round trip a retrieve request",
		func(req apibus.RetrieveRequest) {
			translated := MustSucceed(pb.RetrieveRequestToPB(req))
			Expect(pb.RetrieveRequestFromPB(translated)).To(Equal(req))
		},
		Entry("with no options", apibus.RetrieveRequest{}),
		Entry("with every option", func() apibus.RetrieveRequest {
			key := uuid.New()
			r := rack.NewKey(1, 2)
			return apibus.RetrieveRequest{
				Where: &bus.Where{
					Or: []bus.Where{
						{Key: &filter.Set[bus.Key]{Eq: &key}},
						{Rack: &filter.Set[rack.Key]{Eq: &r}},
					},
					Not: &bus.Where{Name: &filter.String{Eq: new("Old")}},
				},
				SearchTerm: "Engine",
				Order: &apibus.Order{
					Field:      apibus.OrderFieldName,
					Descending: true,
				},
				After:         &apibus.Cursor{Key: uuid.New(), Name: new("Engine")},
				Limit:         new(uint32(10)),
				IncludeStatus: true,
			}
		}()),
	)

	It("Should reject an order field that it does not know", func() {
		Expect(pb.OrderToPB(apibus.Order{Field: "rack"})).Error().
			To(MatchError(ContainSubstring("unrecognized")))
		Expect(pb.OrderFromPB(&pb.Order{Field: pb.OrderField(99)})).Error().
			To(MatchError(ContainSubstring("unrecognized")))
	})

	It("Should reject a cursor key that is not a UUID", func() {
		translated := MustSucceed(pb.CursorToPB(apibus.Cursor{Key: uuid.New()}))
		translated.Key = "not-a-uuid"
		Expect(pb.CursorFromPB(translated)).Error().
			To(MatchError(ContainSubstring("invalid uuid")))
	})
})
