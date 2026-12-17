// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package version holds Heartbeat, which tells how new the state of a process is.
package version

// Heartbeat tracks the age of a process, such as a node or a thread.
type Heartbeat struct {
	// Generation is incremented every time the process is restarted. This value is
	// typically persisted to disk in some fashion.
	Generation uint32
	// Version is incremented every time the process alters its state. This value is
	// ephemeral and is reset to 0 when the process restarts.
	Version uint32
}
