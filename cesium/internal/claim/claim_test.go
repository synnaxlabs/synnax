// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package claim_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("HeldError", func() {
	var (
		tr      = (10 * telem.SecondTS).Range(20 * telem.SecondTS)
		refused = (15 * telem.SecondTS).Range(30 * telem.SecondTS)
		reached = (15 * telem.SecondTS).Range(20 * telem.SecondTS)
	)

	It("Should hold the claim, its holders, and the part of the refused range that it "+
		"reaches", func() {
		err := claim.NewHeldError(tr, refused, []any{"a", "b"}, false)
		Expect(err.TimeRange).To(Equal(tr))
		Expect(err.Holders).To(ConsistOf("a", "b"))
		Expect(err.Reached).To(Equal(reached))
	})

	It("Should match ErrHeld alone for an open or a hold", func() {
		Expect(claim.NewHeldError(tr, refused, nil, false)).To(SatisfyAll(
			MatchError(claim.ErrHeld),
			Not(MatchError(validate.ErrValidation)),
			MatchError(fmt.Sprintf("time range %v: held by another writer", reached)),
		))
	})

	It("Should also match ErrValidation for a resize", func() {
		Expect(claim.NewHeldError(tr, refused, nil, true)).To(SatisfyAll(
			MatchError(claim.ErrHeld),
			MatchError(validate.ErrValidation),
			MatchError(fmt.Sprintf(
				"time range %v: held by another writer: validation error",
				reached,
			)),
		))
	})
})
