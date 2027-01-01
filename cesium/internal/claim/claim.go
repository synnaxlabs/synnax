// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package claim holds the refusal of a time range of a channel that another writer
// holds.
package claim

import (
	"fmt"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// ErrHeld marks the refusal of a writer, a commit, or a delete that reaches a time
// range that another writer or a delete holds.
var ErrHeld = errors.New("held by another writer")

// HeldError refuses a writer, a commit, or a delete that reaches the claim of another
// writer or of a delete, or samples of another writer that are not durable yet. It
// matches ErrHeld, and a refused commit also matches validate.ErrValidation.
type HeldError struct {
	// TimeRange is the time range that the claim or the samples hold.
	TimeRange telem.TimeRange
	// Holders holds the WriterConfig.Holder of the writer that holds TimeRange. It is
	// empty for the claim of a delete, or for samples that no writer holds.
	Holders []any
	// Reached is the part of the refused time range that TimeRange holds.
	Reached telem.TimeRange
	resize  bool
}

// NewHeldError returns the refusal of refused, which reaches timeRange that holders
// hold. With resize set, as for a commit, the refusal also matches
// validate.ErrValidation.
func NewHeldError(
	timeRange, refused telem.TimeRange,
	holders []any,
	resize bool,
) HeldError {
	return HeldError{
		TimeRange: timeRange,
		Holders:   holders,
		Reached:   refused.Intersection(timeRange),
		resize:    resize,
	}
}

func (e HeldError) Error() string {
	if e.resize {
		return fmt.Sprintf(
			"time range %v: %v: %v",
			e.Reached,
			ErrHeld,
			validate.ErrValidation,
		)
	}
	return fmt.Sprintf("time range %v: %v", e.Reached, ErrHeld)
}

func (e HeldError) Unwrap() []error {
	if e.resize {
		return []error{ErrHeld, validate.ErrValidation}
	}
	return []error{ErrHeld}
}
