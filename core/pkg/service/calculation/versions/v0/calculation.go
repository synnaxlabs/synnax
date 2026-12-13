// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the version 0 format of a stored calculation, which is the current
// format.
package v0

import (
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ gorp.Entry[Key] = Calculation{}

// GorpKey implements gorp.Entry.
func (c Calculation) GorpKey() Key { return c.Key }

// ResourceID returns the resource ID of the calculation.
func (c Calculation) ResourceID() resource.ID {
	return resource.ID{Type: resource.TypeCalculation, Key: c.Key.String()}
}
