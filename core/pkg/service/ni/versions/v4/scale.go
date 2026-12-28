// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4

import (
	"reflect"

	v3 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v3"
	scale "github.com/synnaxlabs/synnax/pkg/service/scale/versions/v0"
	task "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
)

// Prefixes of the KV keys under which the stage migrations keep the scales of each
// config. The rest of a key is the config key as a string.
const (
	// StagedAnalogScalesKVPrefix is the prefix of the scales of analog read configs.
	StagedAnalogScalesKVPrefix = "sy_ni_analog_read_staged_scales/"
	// StagedCounterScalesKVPrefix is the prefix of the scales of counter read configs.
	StagedCounterScalesKVPrefix = "sy_ni_counter_read_staged_scales/"
)

// StageAnalogScalesMigration stages the scales of stored v3 analog read configs, which
// AnalogReadMigration drops. It must run before that migration.
var StageAnalogScalesMigration = scale.NewStageMigration[v3.AnalogReadConfig](
	"v63_ni_analog_read_stage_scales",
	StagedAnalogScalesKVPrefix,
	analogScales,
)

// StageCounterScalesMigration stages the scales of stored v3 counter read configs,
// which CounterReadMigration drops. It must run before that migration.
var StageCounterScalesMigration = scale.NewStageMigration[v3.CounterReadConfig](
	"v63_ni_counter_read_stage_scales",
	StagedCounterScalesKVPrefix,
	counterScales,
)

func analogScales(old v3.AnalogReadConfig) *scale.InlineList {
	return scalesOf(old.Channels, func(ch v3.AIChannel) any { return ch.Variant })
}

func counterScales(old v3.CounterReadConfig) *scale.InlineList {
	return scalesOf(old.Channels, func(ch v3.CIChannel) any { return ch.Variant })
}

// scalesOf returns the scales of channels, or nil when there are none.
func scalesOf[C any](channels []C, variantOf func(C) any) *scale.InlineList {
	var l scale.InlineList
	for _, ch := range channels {
		if s, ok := inputScaleOf(variantOf(ch)); ok {
			l.Scales = append(l.Scales, s.Inline)
		}
	}
	return l.OrNil()
}

// inputScale is the scale that a v3 input held.
type inputScale struct {
	scale.Inline
	// readings is the range of the input in the unit of its reading. It is not valid
	// when no range of readings has the values of the old one.
	readings spatial.ClosedBounds
}

// inputScaleOf returns the scale of variant, a v3 analog or counter input, or false
// when the input has none. The calibration of a bridge input and its custom scale
// become one scale.
func inputScaleOf(variant any) (inputScale, bool) {
	var (
		s     inputScale
		steps []step
	)
	cal, calibrated := calibrationOf(variant)
	if calibrated {
		steps = []step{cal.step}
		s.InputUnit, s.OutputUnit = string(cal.bridge.Units), cal.units
	}
	if custom, ok := customScaleOf(variant); ok {
		if calibrated {
			steps = append(steps, conversion(cal.physicalUnits, custom.input))
		} else {
			s.InputUnit = custom.input
		}
		steps = append(steps, custom.step)
		s.OutputUnit = custom.output
	} else if calibrated {
		steps = append(steps, conversion(cal.physicalUnits, cal.units))
	}
	if len(steps) == 0 {
		return inputScale{}, false
	}
	s.Channel, _ = embedded[string](variant, "Key")
	if limits, ok := embedded[v3.MinMaxVal](variant, "MinMaxVal"); ok {
		s.readings = readingsOf(steps, limits)
	}
	s.Curve = compose(steps, s.readings)
	return s, true
}

// customScale is the custom scale of a v3 input.
type customScale struct {
	step          step
	input, output string
}

func customScaleOf(variant any) (customScale, bool) {
	custom, ok := embedded[v3.CustomScale](variant, "CustomScale")
	if !ok {
		return customScale{}, false
	}
	switch c := custom.CustomScale.Variant.(type) {
	case v3.LinearScale:
		return customScale{
			step:  newStep(task.LinearScale{Slope: c.Slope, Offset: c.YIntercept}),
			input: string(c.PreScaledUnits), output: c.ScaledUnits,
		}, true
	case v3.MapScale:
		return customScale{
			step: newStep(task.MapScale{
				PreScaledMin: c.PreScaledMin,
				PreScaledMax: c.PreScaledMax,
				ScaledMin:    c.ScaledMin,
				ScaledMax:    c.ScaledMax,
			}),
			input: string(c.PreScaledUnits), output: c.ScaledUnits,
		}, true
	case v3.TableScale:
		return customScale{
			step: newStep(task.TableScale{
				PreScaledVals: c.PreScaledVals,
				ScaledVals:    c.ScaledVals,
			}),
			input: string(c.PreScaledUnits), output: c.ScaledUnits,
		}, true
	case v3.PolynomialScale:
		return customScale{
			step:  newPolynomialStep(c.ForwardCoeffs, c.ReverseCoeffs),
			input: string(c.PreScaledUnits), output: c.ScaledUnits,
		}, true
	}
	return customScale{}, false
}

// unscale returns migrated, the v4 form of old, with the units and the range of its
// reading. In v3, a scale named the units of the reading again and DAQmx used those,
// and the range was in scaled units. unscale returns migrated unchanged when old has no
// scale.
func unscale[V any](old any, migrated V) V {
	s, ok := inputScaleOf(old)
	if !ok {
		return migrated
	}
	ptr := reflect.New(reflect.TypeOf(migrated))
	ptr.Elem().Set(reflect.ValueOf(migrated))
	setUnits(ptr, s.InputUnit)
	// The range of a duty cycle input is the frequency of its signal, which no scale
	// changes.
	if _, duty := old.(v3.CIDutyCycleChannel); !duty {
		if r, ok := embeddedRange(ptr); ok {
			if r.Range = s.readings; r.Range.Validate() != nil {
				r.Range = wideRange(migrated)
			}
		}
	}
	return as[V](ptr.Elem().Interface())
}

// setUnits sets the units of the input that ptr points to, when its type has units with
// the given name.
func setUnits(ptr reflect.Value, name string) {
	field := ptr.Elem().FieldByName("Units")
	if !field.IsValid() {
		return
	}
	units := reflect.New(field.Type()).Elem()
	units.SetString(name)
	if as[interface{ IsValid() bool }](units.Interface()).IsValid() {
		field.Set(units)
	}
}

// wideRange returns a range that does not cut the signal of variant, a v4 input whose
// range has no match in the unit of its reading, or a zero range for the default of its
// type.
func wideRange(variant any) spatial.ClosedBounds {
	switch v := variant.(type) {
	case AIVoltageChannel:
		return spatial.ClosedBounds{Lower: -10, Upper: 10}
	case AIVoltageWithExcitChannel:
		if v.ScaledByExcitation {
			return spatial.ClosedBounds{Lower: -1, Upper: 1}
		}
		return spatial.ClosedBounds{Lower: -10, Upper: 10}
	case AIVoltageRMSChannel:
		return spatial.ClosedBounds{Lower: 0, Upper: 10}
	default:
		return spatial.ClosedBounds{}
	}
}
