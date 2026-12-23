// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ethercat

import (
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// fitRead raises the stream rate of c so that one read fits the max_samples_per_read
// rule.
func fitRead(c *ReadConfig) {
	config.FitSamplesPerRead(
		c.SampleRate,
		&c.StreamRate,
		lo.CountBy(
			c.Channels,
			func(ch ReadChannel) bool { return !ch.Base().Disabled },
		),
	)
}

var readSamplesMigration = config.SamplesPerReadMigration(
	"v63_ethercat_read_samples_per_read",
	fitRead,
)
