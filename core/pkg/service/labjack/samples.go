// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package labjack

import "github.com/synnaxlabs/synnax/pkg/service/task/config"

// fitRead raises the stream rate of c so that one read fits the max_samples_per_read
// rule and the register count of the Core. It counts each enabled channel and one CJC
// register for each enabled thermocouple, which is never less than readRegisters on any
// model.
func fitRead(c *ReadConfig) {
	registers := 0
	for _, ch := range c.Channels {
		if ch.Base().Disabled {
			continue
		}
		registers++
		if _, ok := ch.Variant.(ThermocoupleReadChannel); ok {
			registers++
		}
	}
	config.FitSamplesPerRead(c.SampleRate, &c.StreamRate, registers)
}

var readSamplesMigration = config.SamplesPerReadMigration(
	"v63_labjack_read_samples_per_read",
	fitRead,
)
