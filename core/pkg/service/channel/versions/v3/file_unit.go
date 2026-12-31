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
	"strconv"

	"github.com/synnaxlabs/x/errors"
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

// UsesOf returns the entries that units, the field "units" of a file, stand for. It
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
				"units", strconv.Itoa(i), "unit",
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
