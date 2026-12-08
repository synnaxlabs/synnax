// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import "os"

const fullSweepEnv = "SYNNAX_TEST_FULL_SWEEP"

// Sweep returns the size of a sweep of a check, such as its count of run keys: n, or
// full when the environment variable SYNNAX_TEST_FULL_SWEEP is "true". A scheduled CI
// run sets it.
func Sweep(n, full int) int {
	if os.Getenv(fullSweepEnv) == "true" {
		return full
	}
	return n
}
