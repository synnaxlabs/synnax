// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package channel stores the channels of the Core and creates, renames, and deletes
// them. Other services and the API layer use it to look up channels.
package channel

import (
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Keys is a slice of Key with convenience methods for deduplication, grouping by
// leaseholder, and conversion to storage keys. Re-exported from [channel.Keys].
type Keys = channel.Keys

// KeysFromUint32 reinterprets a []uint32 as Keys without copying the underlying
// memory. Re-exported from [channel.KeysFromUint32].
var KeysFromUint32 = channel.KeysFromUint32

// ParseKey attempts to parse the string representation of a Key into a Key.
func ParseKey(s string) (Key, error) {
	k, err := strconv.ParseUint(s, 10, 32)
	if err != nil {
		return Key(0), errors.Wrapf(
			validate.ErrValidation, "%s is not a valid channel key", s,
		)
	}
	return Key(k), nil
}

// KeysFromChannels returns a slice of Keys from a slice of Channel(s).
func KeysFromChannels(channels []Channel) Keys {
	return lo.Map(channels, func(ch Channel, _ int) Key { return ch.Key() })
}

// VirtualKeys returns the keys of the virtual channels of channels, the only channels
// that a calculation can write. It returns nil, with no allocation, when none is
// virtual.
func VirtualKeys(channels []Channel) Keys {
	n := 0
	for _, ch := range channels {
		if ch.Virtual {
			n++
		}
	}
	if n == 0 {
		return nil
	}
	keys := make(Keys, 0, n)
	for _, ch := range channels {
		if ch.Virtual {
			keys = append(keys, ch.Key())
		}
	}
	return keys
}

// namesOf returns the names of the channels.
func namesOf(channels []Channel) []string {
	return lo.Map(channels, func(channel Channel, _ int) string { return channel.Name })
}
