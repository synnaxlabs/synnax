// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the version 0 format of a named color and of a color reference, the
// first and latest one. The color package aliases its types, and the formats of other
// records embed its references.
package v0

// Inline returns the fixed color that takes the place of a reference to n when n is
// deleted. The fixed color keeps the light value of n.
func (n Named) Inline() FixedRef { return FixedRef{Value: n.Light} }
