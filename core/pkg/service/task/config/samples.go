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
	"context"
	"math"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/x/telem"
)

// SamplesPerReadLimit is the most samples that one read of a read task may hold. The
// max_samples_per_read rule of each read config schema sets the same limit.
const SamplesPerReadLimit = 100_000_000

// FitSamplesPerRead raises streamRate just enough that one read of the given number of
// channels at sampleRate holds at most 100,000,000 samples, as the max_samples_per_read
// rule of a read config requires. A read holds floor(sampleRate / streamRate) samples
// of each channel, and of one channel when there are none. FitSamplesPerRead changes
// nothing while streamRate is not positive or the read already fits. It reads each rate
// as lowered to telem.MaxRate, so it gives the same result before and after the rates
// are bounded.
func FitSamplesPerRead(sampleRate telem.Rate, streamRate *telem.Rate, channels int) {
	n := float64(max(channels, 1))
	sampleRate = min(sampleRate, telem.MaxRate)
	fits := func(r telem.Rate) bool {
		return r <= 0 ||
			math.Floor(float64(sampleRate)/float64(r))*n <= SamplesPerReadLimit
	}
	if fits(min(*streamRate, telem.MaxRate)) {
		return
	}
	r := telem.Rate(float64(sampleRate) * n / SamplesPerReadLimit)
	for !fits(r) {
		r = telem.Rate(math.Nextafter(float64(r), math.Inf(1)))
	}
	*streamRate = r
}

// SamplesPerReadMigration returns a migration that runs fit on each stored config of
// type E. fit raises the stream rate of a config that an older Core stored before the
// max_samples_per_read rule, with FitSamplesPerRead.
func SamplesPerReadMigration[E gorp.Entry[uuid.UUID], PE interface {
	*E
	gorp.Entry[uuid.UUID]
}](key string, fit func(PE)) gorp.Migration {
	return migrate.NewEntry[uuid.UUID, uuid.UUID, E, E, PE, PE](
		key,
		func(_ context.Context, c E) (E, error) {
			fit(&c)
			return c, nil
		},
	)
}
