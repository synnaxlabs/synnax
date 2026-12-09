// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"fmt"
	"os"
	"strconv"
)

const fullSweepEnv = "SYNNAX_TEST_FULL_SWEEP"

// Sweep returns the size of a sweep of a check, such as its count of run keys: n, or
// full when the environment variable SYNNAX_TEST_FULL_SWEEP is true, as
// strconv.ParseBool reads it. Nightly and Release CI set it. Sweep panics on a value
// that strconv.ParseBool refuses.
func Sweep(n, full int) int {
	value := os.Getenv(fullSweepEnv)
	if value == "" {
		return n
	}
	on, err := strconv.ParseBool(value)
	if err != nil {
		panic(fmt.Sprintf("%s: %v", fullSweepEnv, err))
	}
	if on {
		return full
	}
	return n
}
