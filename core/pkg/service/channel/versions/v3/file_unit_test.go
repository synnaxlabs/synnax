// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v3_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v3 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/x/jsonschema"
)

var _ = Describe("FileUnitsSchema", func() {
	It("Should describe the fields of a FileUnit", func() {
		Expect(v3.UnitsField).To(Equal("units"))
		unit := v3.FileUnitsSchema().Items
		Expect(unit.Required).To(ConsistOf("channel", "unit"))
		Expect(unit.AdditionalProperties.Never).To(BeTrue())
		Expect(unit.Properties).To(HaveLen(2))
		Expect(unit.Properties["channel"].Types).To(ConsistOf(
			jsonschema.TypeString, jsonschema.TypeInteger,
		))
		Expect(unit.Properties["unit"].Types).To(ConsistOf(jsonschema.TypeString))
		Expect(unit.Properties["unit"].Const).To(BeNil())
	})
})
