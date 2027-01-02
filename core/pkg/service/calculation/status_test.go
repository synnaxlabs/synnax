// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Status", func() {
	Describe("StatusFromError", func() {
		It("Should build a status with the correct fields", func() {
			key := uuid.New()
			before := telem.Now()
			st := calculation.StatusFromError(
				key,
				"my_channel",
				errors.Wrap(validate.ErrValidation, "unexpected token"),
			)
			Expect(st.Key).To(BeEmpty())
			Expect(st.Owner).To(HaveValue(Equal(calculation.ResourceID(key))))
			Expect(st.Name).To(Equal("my_channel"))
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Message).To(Equal("Failed to compile calculation"))
			Expect(st.Description).To(Equal("Unexpected token."))
			Expect(st.Time).To(BeNumerically(">=", before))
			Expect(st.Time).To(BeNumerically("<=", telem.Now()))
		})
	})
})
