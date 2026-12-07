// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the frozen wire format for Console log state at version 0.
// Migrations read it to upgrade stored and imported logs.
package v0

import (
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
)

// Version is the version the Console stamped on this format.
const Version imex.Version = 0

// Data is the frozen type for log data at version 0. Channels are stored as bare
// channel keys.
type Data struct {
	// Channels are the keys of the channels the log displays.
	Channels []channel.Key `json:"channels"`
}
