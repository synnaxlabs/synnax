// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package enumeration_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/enumeration"
	"github.com/synnaxlabs/synnax/pkg/api/enumeration/pb"
	svcenumeration "github.com/synnaxlabs/synnax/pkg/service/enumeration"
	enumerationpb "github.com/synnaxlabs/synnax/pkg/service/enumeration/pb"
	grpcenumeration "github.com/synnaxlabs/synnax/pkg/transport/grpc/enumeration"
	"github.com/synnaxlabs/x/filter"
	. "github.com/synnaxlabs/x/testutil"
)

var valveStates = svcenumeration.Enumeration{
	Key:  uuid.New(),
	Name: "Valve states",
	Entries: []svcenumeration.Entry{
		{Key: "closed", Value: 0, Name: "Closed"},
		{Key: "tripped", Value: 2, Name: "Tripped", Abnormal: true},
	},
}

var _ = Describe("Handler", func() {
	BeforeEach(func() {
		transport.EnumerationRetrieve.BindHandler(func(
			context.Context,
			enumeration.RetrieveRequest,
		) (enumeration.RetrieveResponse, error) {
			return enumeration.RetrieveResponse{}, nil
		})
	})

	It("Should retrieve enumerations by key", func(ctx SpecContext) {
		var received enumeration.RetrieveRequest
		transport.EnumerationRetrieve.BindHandler(func(
			_ context.Context,
			req enumeration.RetrieveRequest,
		) (enumeration.RetrieveResponse, error) {
			received = req
			return enumeration.RetrieveResponse{
				Enumerations: []svcenumeration.Enumeration{valveStates},
			}, nil
		})
		where := MustSucceed(enumerationpb.WhereToPB(svcenumeration.Where{
			Key: &filter.Set[svcenumeration.Key]{Eq: &valveStates.Key},
		}))
		res := MustSucceed(
			grpcenumeration.NewEnumerationRetrieveServiceClient(conn).Exec(
				ctx,
				&pb.RetrieveRequest{Where: where},
			),
		)
		Expect(*received.Where.Key.Eq).To(Equal(valveStates.Key))
		Expect(enumerationpb.EnumerationsFromPB(res.Enumerations)).To(Equal(
			[]svcenumeration.Enumeration{valveStates},
		))
	})

	It("Should reject a retrieve whose key is not a UUID", func(ctx SpecContext) {
		Expect(grpcenumeration.NewEnumerationRetrieveServiceClient(conn).Exec(
			ctx,
			&pb.RetrieveRequest{Where: &enumerationpb.Where{
				Key: &enumerationpb.UuidSet{Eq: new("not-a-uuid")},
			}},
		)).Error().To(MatchError(ContainSubstring("invalid uuid")))
	})
})
