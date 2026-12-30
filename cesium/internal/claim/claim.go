// Copyright 2026 Synnax Labs, Inc.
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

// ErrHeld marks the refusal of an open, a hold, or a resize that reaches a time range
// another writer holds.
var ErrHeld = errors.New("held by another writer")

// HeldError refuses an open, a hold, or a resize that reaches a region or a hold. It
// matches ErrHeld, and a refused resize also matches validate.ErrValidation.
type HeldError struct {
	// TimeRange is the time range of the region or the hold.
	TimeRange telem.TimeRange
	// Holders holds the Config.Holder of each claim of the region, in no set order. It
	// is empty for a hold.
	Holders []any
	// Reached is the part of the refused time range that TimeRange holds.
	Reached telem.TimeRange
	resize  bool
}

// NewHeldError returns the refusal of refused, which a claim of timeRange with holders
// reaches. The refusal of a resize also matches validate.ErrValidation.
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
