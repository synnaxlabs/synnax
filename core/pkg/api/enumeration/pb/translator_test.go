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
	"github.com/synnaxlabs/synnax/pkg/api/enumeration"
	"github.com/synnaxlabs/synnax/pkg/api/enumeration/pb"
	serviceenumeration "github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/x/filter"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Translator", func() {
	DescribeTable(
		"Should round trip a retrieve request",
		func(req enumeration.RetrieveRequest) {
			translated := MustSucceed(pb.RetrieveRequestToPB(req))
			Expect(pb.RetrieveRequestFromPB(translated)).To(Equal(req))
		},
		Entry("that selects every enumeration", enumeration.RetrieveRequest{}),
		Entry("that filters, searches, orders, and pages", enumeration.RetrieveRequest{
			Where: &serviceenumeration.Where{
				Or: []serviceenumeration.Where{
					{Key: &filter.Set[serviceenumeration.Key]{Eq: new(uuid.New())}},
					{Key: &filter.Set[serviceenumeration.Key]{
						In: []serviceenumeration.Key{uuid.New(), uuid.New()},
					}},
				},
				And: []serviceenumeration.Where{
					{Name: &filter.String{Contains: new("Break")}},
				},
				Not: &serviceenumeration.Where{Name: &filter.String{Eq: new("Valve")}},
			},
			SearchTerm: "breaker",
			Order: &enumeration.Order{
				Field:      enumeration.OrderFieldName,
				Descending: true,
			},
			After:       &enumeration.Cursor{Key: uuid.New(), Name: new("Breaker")},
			Limit:       new(uint32(10)),
			IncludeUses: true,
		}),
	)

	It("Should round trip a retrieve response", func() {
		res := enumeration.RetrieveResponse{
			Enumerations: []serviceenumeration.Enumeration{{
				Key:     uuid.New(),
				Name:    "Breaker",
				Entries: []serviceenumeration.Entry{{Key: "closed", Name: "Closed"}},
			}},
		}
		translated := MustSucceed(pb.RetrieveResponseToPB(res))
		Expect(pb.RetrieveResponseFromPB(translated)).To(Equal(res))
	})

	DescribeTable("Should reject a cursor key that is not a UUID",
		func(check func()) { check() },
		Entry("in a cursor", func() {
			Expect(pb.CursorFromPB(&pb.Cursor{Key: "breaker"})).Error().
				To(MatchError("invalid uuid"))
		}),
		Entry("in a retrieve request", func() {
			Expect(pb.RetrieveRequestFromPB(&pb.RetrieveRequest{
				After: &pb.Cursor{Key: "breaker"},
			})).Error().To(MatchError("invalid uuid"))
		}),
	)

	DescribeTable("Should reject an order field that it does not know",
		func(check func()) { check() },
		Entry("to protobuf", func() {
			Expect(pb.OrderToPB(enumeration.Order{Field: "color"})).Error().
				To(MatchError("unrecognized enumeration.OrderField value: color"))
		}),
		Entry("from protobuf", func() {
			Expect(pb.OrderFromPB(&pb.Order{Field: pb.OrderField(7)})).Error().
				To(MatchError("unrecognized OrderField value: 7"))
		}),
	)
})
