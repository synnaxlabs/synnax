// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v3

import "github.com/synnaxlabs/x/jsonschema"

// UnitsField is the field of the file of a program that holds its units.
const UnitsField = "units"

// FileUnit is the unit that the numbers of a program are in for one channel, as the
// file of the program carries it. The key of a unit means nothing on another Core.
type FileUnit struct {
	// Channel is the channel.
	Channel Key `json:"channel"`
	// Unit is the text of the unit. Empty text means that the numbers are from before
	// the channel had a unit.
	Unit string `json:"unit"`
}

// FileUnitsSchema returns the schema of the field UnitsField.
func FileUnitsSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Description: "units are the units that the numbers of the program are in, at " +
			"most one for each channel. A channel that is not here keeps the unit that " +
			"the record reads it in, and a new record reads it in the unit that the " +
			"channel has now.",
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
						"numbers are from before the channel had a unit.",
					Types: jsonschema.Types{jsonschema.TypeString},
				},
			},
			Required:             []string{"channel", "unit"},
			AdditionalProperties: &jsonschema.Schema{Never: true},
		},
	}
}
