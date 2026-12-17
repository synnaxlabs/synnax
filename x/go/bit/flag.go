// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package bit reads and sets single bit flags in a byte and bits in a fixed 128-bit
// mask.
package bit

import "github.com/synnaxlabs/x/types"

// FlagPos is the position of a bit flag within its parent byte.
type FlagPos int

// Get returns true if the bit at the flag position is 1, and false if it is 0.
func (f FlagPos) Get(b byte) bool {
	return ((b >> f) & 1) == 1
}

// Set returns b with the bit at the flag position set to value.
func (f FlagPos) Set(b byte, value bool) byte {
	mask := ^(byte(1) << f)
	b &= mask
	v := types.BoolToUint8(value) << f
	return b | v
}
