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
// Domain finds the number of samples between two timestamps, and the stamp and the
// domain of a sample, in an index whose cursors a domain.Source opens.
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
