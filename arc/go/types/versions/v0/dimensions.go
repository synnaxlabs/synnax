// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0

// Equal checks if two dimensions are identical.
func (d Dimensions) Equal(other Dimensions) bool { return d == other }

// IsZero returns true if the dimensions represent a dimensionless quantity.
func (d Dimensions) IsZero() bool { return d == Dimensions{} }
