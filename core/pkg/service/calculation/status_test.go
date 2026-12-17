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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Status", func() {
	Describe("StatusFromError", func() {
		It("Should build a status with the correct fields", func() {
			before := telem.Now()
			st := calculation.StatusFromError(
				channel.Key(42),
				"my_channel",
				errors.New("unexpected token"),
			)
			Expect(st.Key).To(BeEmpty())
			Expect(st.Owner).To(HaveValue(Equal(channel.ResourceID(42))))
			Expect(st.Name).To(Equal("my_channel"))
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Message).To(Equal("Failed to compile calculation"))
			Expect(st.Description).To(Equal("unexpected token"))
			Expect(st.Time).To(BeNumerically(">=", before))
			Expect(st.Time).To(BeNumerically("<=", telem.Now()))
		})
	})
})
