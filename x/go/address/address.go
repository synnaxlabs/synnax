// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package address provides an opaque target that routes messages between components
// or names a dial target. It does not parse a host or a port; use x/net for that.
package address

// Address is an opaque routing or dial target.
type Address string

// String implements fmt.Stringer.
func (a Address) String() string { return string(a) }
