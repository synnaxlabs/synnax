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
	"github.com/synnaxlabs/synnax/pkg/api/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/api/ethercat/master/pb"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Translator", func() {
	DescribeTable(
		"Should round trip a retrieve request",
		func(req master.RetrieveRequest) {
			translated := MustSucceed(pb.RetrieveRequestToPB(req))
			Expect(pb.RetrieveRequestFromPB(translated)).To(Equal(req))
		},
		Entry("that selects every master", master.RetrieveRequest{}),
		Entry("that sorts by name and resumes past a name", master.RetrieveRequest{
			Order: &master.Order{Field: master.OrderFieldName, Descending: true},
			After: &master.Cursor{Key: uuid.New(), Name: new("Bus")},
			Limit: new(uint32(10)),
		}),
	)

	It("Should reject an unspecified order field", func() {
		Expect(pb.OrderFromPB(&pb.Order{})).Error().
			To(MatchError(ContainSubstring("unrecognized OrderField value")))
	})
})
