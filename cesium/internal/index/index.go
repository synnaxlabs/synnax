// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package index provides functionality for efficient queries of time series on top of a
// data source.
//
// Domain finds the number of samples between two timestamps, and the timestamp at a
// number of samples from a starting timestamp, in an index stored in a domain
// database.
package index

import (
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// ErrDiscontinuous is returned if the index has discontinuities across an evaluated
// time range. It wraps validate.ErrValidation, so callers can match either the specific
// discontinuity or the general validation shape.
var ErrDiscontinuous = errors.Wrap(validate.ErrValidation, "discontinuous")

func newDiscontinuousTRError(tr telem.TimeRange) error {
	return errors.Wrapf(
		ErrDiscontinuous,
		"the time range %s is not continuous in the index",
		tr,
	)
}

// NewDiscontinuousOffsetError returns an error that wraps ErrDiscontinuous for a lookup
// of the sample at offset in an index that holds domainLen samples from its start.
func NewDiscontinuousOffsetError(offset, domainLen int64) error {
	return errors.Wrapf(
		ErrDiscontinuous,
		"failed to resolve position %d in continuous index of length %d",
		offset,
		domainLen,
	)
}

// NewDiscontinuousStampError is returned when a timestamp cannot be resolved to an
// exact sample in the index, whether because no domain contains it or because it falls
// between two samples.
func NewDiscontinuousStampError(stamp telem.TimeStamp) error {
	return errors.Wrapf(
		ErrDiscontinuous,
		"the timestamp %s does not exist in the index",
		stamp,
	)
}

// continuousPolicy is a type alias for a boolean that indicates whether a domain
// Distance or Stamp lookup must require a continuous set of samples. Used to improve
// readability.
type continuousPolicy = bool

const (
	// AllowDiscontinuous allows a lookup to span across multiple domains that
	// do not contain continuous samples i.e. at some point in the future a caller
	// can insert samples between the two domains without needing to delete first.
	AllowDiscontinuous continuousPolicy = false
	// MustBeContinuous requires that a lookup span only continuous domains i.e. there
	// is a guarantee that new samples cannot be inserted between the domains.
	MustBeContinuous continuousPolicy = true
)
