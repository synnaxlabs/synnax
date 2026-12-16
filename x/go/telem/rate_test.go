// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem_test

import (
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Rate", func() {
	DescribeTable(
		"ValidateRate",
		func(rate telem.Rate, zeroAllowed bool, msg string) {
			v := validate.New()
			Expect(
				telem.ValidateRate(v, "rate", rate, zeroAllowed),
			).To(Equal(msg != ""))
			if msg == "" {
				Expect(v.Error()).ToNot(HaveOccurred())
				return
			}
			Expect(v.Error()).To(MatchError(validate.ErrValidation))
			Expect(v.Error()).To(MatchError("rate: " + msg))
		},
		Entry("zero when zero is allowed", telem.Rate(0), true, ""),
		Entry(
			"zero when zero is not allowed",
			telem.Rate(0),
			false,
			"must be greater than 0",
		),
		Entry("1 Hz", telem.Rate(1), false, ""),
		Entry("1 GHz", telem.MaxRate, false, ""),
		Entry("1 GHz when zero is allowed", telem.MaxRate, true, ""),
		Entry(
			"just over 1 GHz",
			telem.MaxRate+1,
			false,
			"must be less than or equal to 1e+09",
		),
		Entry(
			"just over 1 GHz when zero is allowed",
			telem.MaxRate+1,
			true,
			"must be less than or equal to 1e+09",
		),
		Entry(
			"10 GHz",
			telem.Rate(1e10),
			false,
			"must be less than or equal to 1e+09",
		),
		Entry("negative", telem.Rate(-1), false, "must be greater than 0"),
		Entry(
			"negative when zero is allowed",
			telem.Rate(-1),
			true,
			"must be greater than or equal to 0",
		),
		Entry("NaN", telem.Rate(math.NaN()), false, "must be greater than 0"),
		Entry(
			"a period above the largest time span",
			telem.Rate(1e-11),
			false,
			"must have a period of at most "+telem.TimeSpanMax.String(),
		),
		Entry("a long period", telem.Rate(1e-9), false, ""),
	)
	Describe("ValidateRate with an earlier error", func() {
		var v *validate.Validator
		BeforeEach(func() {
			v = validate.New()
			v.Ternary("other", true, "is invalid")
		})
		It("Should still check the bounds", func() {
			Expect(telem.ValidateRate(v, "rate", telem.Rate(2e9), false)).To(BeTrue())
			Expect(v.Error()).To(MatchError(ContainSubstring("other: is invalid")))
			Expect(v.Error()).To(MatchError(
				ContainSubstring("rate: must be less than or equal to 1e+09"),
			))
		})
		It("Should return false for a valid rate", func() {
			Expect(telem.ValidateRate(v, "rate", telem.Rate(1), false)).To(BeFalse())
			Expect(v.Error()).To(MatchError("other: is invalid"))
		})
	})
})
