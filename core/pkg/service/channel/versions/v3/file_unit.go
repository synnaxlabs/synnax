// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v3

import (
	"encoding/json/jsontext"
	"strconv"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/jsonschema"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// FileUnit is the unit that the numbers of a program are in for one channel, as the
// file of the program carries it. The key of a unit means nothing on another Core.
type FileUnit struct {
	// Channel is the channel.
	Channel Key `json:"channel"`
	// Unit is the text of the unit. Empty text means that the numbers are from before
	// the channel had a unit.
	Unit string `json:"unit"`
}

// UnitsField is the field of the file of a program that holds its units.
const UnitsField = "units"

// FileUnitsSchema returns the schema of the field UnitsField.
func FileUnitsSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Description: "units are the units that the numbers of the program are in, at " +
			"most one for each channel. A channel with none here has the unit of its " +
			"new samples.",
		Types: jsonschema.Types{jsonschema.TypeArray},
		Items: &jsonschema.Schema{
			Types: jsonschema.Types{jsonschema.TypeObject},
			Properties: map[string]*jsonschema.Schema{
				"channel": {
					Description: "channel is the channel.",
					Types: jsonschema.Types{
						jsonschema.TypeString, jsonschema.TypeInteger,
					},
				},
				"unit": {
					Description: "unit is the text of the unit. Empty means that the " +
						"numbers are from before the channel had a unit. This version " +
						"takes no other text.",
					Types: jsonschema.Types{jsonschema.TypeString},
					Const: jsontext.Value(`""`),
				},
			},
			Required:             []string{"channel", "unit"},
			AdditionalProperties: &jsonschema.Schema{Never: true},
		},
	}
}

// FileUnitsOf returns the form in a file of each entry of uses that ignores the unit of
// a channel, or nil for none.
func FileUnitsOf(uses []UnitUse) []FileUnit {
	var units []FileUnit
	for _, u := range uses {
		if u.Unit == UnitKey(telem.UnknownUnit) {
			units = append(units, FileUnit{Channel: u.Channel})
		}
	}
	return units
}

// UsesOf returns the entries that units, the field UnitsField of a file, stand for. It
// leaves out one whose channel has no match here. A text is a path-scoped validation
// error.
func UsesOf(units []FileUnit) ([]UnitUse, error) {
	var uses []UnitUse
	for i, u := range units {
		if u.Unit != "" {
			return nil, validate.PathedError(
				errors.Wrapf(
					validate.ErrValidation,
					"unit %q needs a newer version of Synnax", u.Unit,
				),
				UnitsField, strconv.Itoa(i), "unit",
			)
		}
		if u.Channel != 0 {
			uses = append(uses, UnitUse{
				Channel: u.Channel, Unit: UnitKey(telem.UnknownUnit),
			})
		}
	}
	return uses, nil
}
