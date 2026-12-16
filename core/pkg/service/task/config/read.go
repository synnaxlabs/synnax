// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package config

import (
	"math"

	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// maxSamplesPerRead is the most samples a read task reads at once, summed across its
// channels. The Driver allocates its read buffers from this count.
const maxSamplesPerRead = 100_000_000

// ValidateReadSize adds an error at sample_rate to v when one read of a task holds more
// than maxSamplesPerRead samples. Each of the enabled channels gets sampleRate /
// streamRate samples in a read. It adds no error when streamRate is not positive.
func ValidateReadSize(
	v *validate.Validator,
	sampleRate, streamRate telem.Rate,
	channels int,
) {
	if streamRate <= 0 {
		return
	}
	perChan := math.Floor(float64(sampleRate) / float64(streamRate))
	v.Ternaryf(
		"sample_rate",
		!(perChan*float64(max(channels, 1)) <= maxSamplesPerRead),
		"must be at most %d times the stream rate, divided by the number of channels",
		maxSamplesPerRead,
	)
}
