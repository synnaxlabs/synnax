// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package held changes files that another program can hold for a moment.
package held

import "time"

// Config sets when and how often Retry tries again.
type Config struct {
	// Held reports whether an error means that another program holds the file.
	//
	// [REQUIRED]
	Held func(error) bool
	// Retries is how many times Retry calls the operation after the first call.
	//
	// [REQUIRED]
	Retries int
	// Interval is the time between two calls.
	//
	// [REQUIRED]
	Interval time.Duration
}

// Retry calls op until it returns no error that is Held, or until it used all Retries.
// It returns the last result of op.
func Retry(cfg Config, op func() error) error {
	err := op()
	for range cfg.Retries {
		if err == nil || !cfg.Held(err) {
			break
		}
		time.Sleep(cfg.Interval)
		err = op()
	}
	return err
}
