// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package domain

import "github.com/synnaxlabs/x/telem"

// IteratorConfig is the configuration for opening a new cursor.
type IteratorConfig struct {
	// Bounds represent the interval of time that the cursor will be able to access.
	// Any domains whose Bounds overlap with the cursor's Bounds will be accessible.
	//
	// [REQUIRED]
	Bounds telem.TimeRange
}

// IterRange generates an IteratorConfig that iterates over the provided time domain.
func IterRange(tr telem.TimeRange) IteratorConfig { return IteratorConfig{Bounds: tr} }
