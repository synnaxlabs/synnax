// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v3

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
