// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ni

import (
	"reflect"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
)

// fitAnalogRead raises the stream rate of c so that one read fits the
// max_samples_per_read rule.
func fitAnalogRead(c *AnalogReadConfig) {
	config.FitSamplesPerRead(
		c.SampleRate,
		&c.StreamRate,
		lo.CountBy(c.Channels, func(ch AIChannel) bool { return !aiDisabled(ch) }),
	)
}

// fitCounterRead raises the stream rate of c so that one read fits the
// max_samples_per_read rule.
func fitCounterRead(c *CounterReadConfig) {
	config.FitSamplesPerRead(
		c.SampleRate,
		&c.StreamRate,
		lo.CountBy(c.Channels, func(ch CIChannel) bool { return !ch.Base().Disabled }),
	)
}

// fitDigitalRead raises the stream rate of c so that one read fits the
// max_samples_per_read rule.
func fitDigitalRead(c *DigitalReadConfig) {
	config.FitSamplesPerRead(
		c.SampleRate,
		&c.StreamRate,
		lo.CountBy(c.Channels, func(ch DIChannel) bool { return !ch.Disabled }),
	)
}

// aiDisabled reports whether ch is disabled. Every analog input variant has a Disabled
// field, but the built-in temperature variant does not embed BaseAIChannel, so the
// union has no Base accessor.
func aiDisabled(ch AIChannel) bool {
	v := reflect.ValueOf(ch.Variant)
	if v.Kind() != reflect.Struct {
		return false
	}
	disabled := v.FieldByName("Disabled")
	if !disabled.IsValid() {
		panic(errors.Newf("analog input variant %T has no Disabled field", ch.Variant))
	}
	return disabled.Bool()
}

var (
	analogReadSamplesMigration = config.SamplesPerReadMigration(
		"v63_ni_analog_read_samples_per_read",
		fitAnalogRead,
	)
	counterReadSamplesMigration = config.SamplesPerReadMigration(
		"v63_ni_counter_read_samples_per_read",
		fitCounterRead,
	)
	digitalReadSamplesMigration = config.SamplesPerReadMigration(
		"v63_ni_digital_read_samples_per_read",
		fitDigitalRead,
	)
)
