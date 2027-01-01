// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import "context"

// Resolver resolves the records of channels, which live above the distribution layer.
// The service-layer channel service implements it, and the framer's SetChannelResolver
// registers it.
type Resolver interface {
	// Resolve returns the record of each channel in keys that has one.
	Resolve(ctx context.Context, keys Keys) (map[Key]Channel, error)
}
