// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package modbus

import (
	"context"
	"regexp"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/validate"
)

// addressForm matches an address of readAddress or writeAddress: its kind, its number,
// and the bit of a register.
var addressForm = regexp.MustCompile(`^([A-Z][a-z ]*[a-z]) (\d+)(?:, bit (\d+))?$`)

// plainNumber matches an address that leaves out its kind.
var plainNumber = regexp.MustCompile(`^\d+$`)

// maxBit is the highest bit of a register.
const maxBit = 15

// setAddress returns the edits that move an entry from the address held to another
// address of the same kind.
func setAddress(held, to string) ([]patch.Set, error) {
	if held == to {
		return nil, nil
	}
	from := addressForm.FindStringSubmatch(held)
	at := addressForm.FindStringSubmatch(to)
	if plainNumber.MatchString(to) {
		at = []string{to, from[1], to, from[3]}
	}
	refused := validate.Errorf(
		"the channel cannot use %q: it has an address such as %q", to, held,
	)
	if at == nil || at[1] != from[1] || (at[3] == "") != (from[3] == "") {
		return nil, refused
	}
	address, err := strconv.ParseUint(at[2], 10, 16)
	if err != nil {
		return nil, refused
	}
	var sets []patch.Set
	if at[2] != from[2] {
		sets = append(
			sets,
			patch.Set{Path: []string{"address"}, Value: uint16(address)},
		)
	}
	if at[3] == from[3] {
		return sets, nil
	}
	bit, err := strconv.ParseUint(at[3], 10, 8)
	if err != nil || bit > maxBit {
		return nil, refused
	}
	return append(sets, patch.Set{Path: []string{"bit"}, Value: uint8(bit)}), nil
}

// placeRead implements config.Placement for an input.
func placeRead(
	_ context.Context,
	_ gorp.Snapshot,
	c *ReadConfig,
	at config.Point,
) (config.Fit, error) {
	ch, ok := lo.Find(c.Channels, func(ch ReadChannel) bool {
		return ch.Variant != nil && ch.Base().Key == at.Entry
	})
	if !ok {
		return config.Fit{}, config.EntryNotFound(at.Entry)
	}
	sets, err := setAddress(readAddress(ch), at.Address)
	return config.Fit{Edits: sets}, err
}

// placeWrite implements config.Placement for an output.
func placeWrite(
	_ context.Context,
	_ gorp.Snapshot,
	c *WriteConfig,
	at config.Point,
) (config.Fit, error) {
	ch, ok := lo.Find(c.Channels, func(ch WriteChannel) bool {
		return ch.Variant != nil && ch.Base().Key == at.Entry
	})
	if !ok {
		return config.Fit{}, config.EntryNotFound(at.Entry)
	}
	sets, err := setAddress(writeAddress(ch), at.Address)
	return config.Fit{Edits: sets}, err
}
