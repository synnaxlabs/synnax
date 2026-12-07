// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package math provides extended math functionality.
package math

import "github.com/synnaxlabs/x/types"

const (
	// MaxUint20 is the maximum value of a 20-bit unsigned integer.
	MaxUint20 types.Uint20 = 2<<19 - 1
	// MaxUint12 is the maximum value of a 12-bit unsigned integer.
	MaxUint12 types.Uint12 = 2<<11 - 1
)
