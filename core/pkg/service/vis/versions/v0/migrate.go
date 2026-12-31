// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the version 0 format of the settings that visualizations share, such
// as when their data counts as stale. It is the current format.
package v0

import telem "github.com/synnaxlabs/x/telem/versions/v0"

// MigrateStalenessTimeout lifts a staleness timeout that a stable release stored before
// v0, which raises the default from 5 to 30 seconds. Those releases stored the default
// like a chosen timeout, so each timeout of 5 seconds becomes the new default. Every
// other timeout stays.
func MigrateStalenessTimeout(old telem.TimeSpan) telem.TimeSpan {
	if old != 5*telem.Second {
		return old
	}
	var cfg StalenessConfig
	cfg.SetDefaults()
	return cfg.StalenessTimeout
}
