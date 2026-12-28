// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fs

import "time"

const (
	retryAttempts = 50
	retryInterval = 20 * time.Millisecond
)

// retryWhile calls op until it returns an error for which held is false, or none. After
// about one second it returns the last error.
func retryWhile(held func(error) bool, op func() error) error {
	for range retryAttempts - 1 {
		if err := op(); !held(err) {
			return err
		}
		time.Sleep(retryInterval)
	}
	return op()
}
