// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem

import "github.com/synnaxlabs/x/telem/versions"

const (
	// Kilohertz is a data rate of 1 kHz.
	Kilohertz Rate = versions.Kilohertz
	// Megahertz is a data rate of 1 MHz.
	Megahertz Rate = versions.Megahertz
	// MaxRate is the highest rate whose period is at least 1 ns. A higher rate rounds
	// its period down to zero.
	MaxRate = 1000 * Megahertz
)
