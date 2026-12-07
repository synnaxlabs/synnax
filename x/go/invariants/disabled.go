// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !invariants && !race

package invariants

// Enabled is true in a build with the invariants or the race tag.
const Enabled = false

// GoroutineID returns the ID of the calling goroutine. It reads the ID from a stack
// trace, so it is slow, and it returns 0 in a build without the invariants or the race
// tag.
func GoroutineID() uint64 { return 0 }
