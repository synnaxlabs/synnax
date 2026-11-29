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
		Entry("that selects keys", enumeration.RetrieveRequest{
			Where: &serviceenumeration.Where{
				Key: &filter.Set[serviceenumeration.Key]{
					In: []serviceenumeration.Key{uuid.New(), uuid.New()},
				},
			},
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
})
