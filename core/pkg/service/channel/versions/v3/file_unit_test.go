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
	"encoding/json/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v3 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/x/jsonschema"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("FileUnit", func() {
	const ignored = v3.UnitKey(telem.UnknownUnit)

	Describe("FileUnitsSchema", func() {
		It("Should describe the units that FileUnitsOf returns", func() {
			Expect(v3.UnitsField).To(Equal("units"))
			unit := v3.FileUnitsSchema().Items
			Expect(unit.Required).To(ConsistOf("channel", "unit"))
			Expect(unit.AdditionalProperties.Never).To(BeTrue())
			Expect(unit.Properties).To(HaveLen(2))
			Expect(unit.Properties["channel"].Types).To(ConsistOf(
				jsonschema.TypeString, jsonschema.TypeInteger,
			))
			Expect(json.Marshal(v3.FileUnitsOf([]v3.UnitUse{
				{Channel: 3, Unit: ignored},
			})[0].Unit)).To(MatchJSON(unit.Properties["unit"].Const))
		})
	})

	Describe("FileUnitsOf", func() {
		It("Should hold each channel whose unit is ignored, and no other", func() {
			Expect(v3.FileUnitsOf([]v3.UnitUse{
				{Channel: 3, Unit: ignored},
				{Channel: 2, Unit: 1},
				{Channel: 1, Unit: ignored},
			})).To(Equal([]v3.FileUnit{{Channel: 3}, {Channel: 1}}))
		})
		It("Should return nil for none", func() {
			Expect(v3.FileUnitsOf([]v3.UnitUse{{Channel: 2, Unit: 1}})).To(BeNil())
		})
	})

	Describe("UsesOf", func() {
		It("Should ignore the unit of each channel, less one with no match", func() {
			Expect(v3.UsesOf([]v3.FileUnit{{Channel: 3}, {}, {Channel: 1}})).
				To(Equal([]v3.UnitUse{
					{Channel: 3, Unit: ignored}, {Channel: 1, Unit: ignored},
				}))
		})
		It("Should refuse a text", func() {
			Expect(v3.UsesOf([]v3.FileUnit{{Channel: 3}, {Channel: 1, Unit: "psi"}})).
				Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					`units.1.unit: unit "psi" needs a newer version of Synnax`,
				)),
			))
		})
	})
})
