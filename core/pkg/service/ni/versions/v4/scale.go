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
	// StagedOutputScalesKVPrefix is the prefix of the scales of analog write configs.
	StagedOutputScalesKVPrefix = "sy_ni_analog_write_staged_scales/"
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

// StageOutputScalesMigration stages the scales of stored v3 analog write configs, which
// AnalogWriteMigration drops. It must run before that migration.
var StageOutputScalesMigration = scale.NewStageMigration[v3.AnalogWriteConfig](
	"v63_ni_analog_write_stage_scales",
	StagedOutputScalesKVPrefix,
	outputScales,
)

func analogScales(old v3.AnalogReadConfig) *scale.InlineList {
	return scalesOf(old.Channels, func(ch v3.AIChannel) (channelScale, bool) {
		return inputScaleOf(ch.Variant)
	})
}

func counterScales(old v3.CounterReadConfig) *scale.InlineList {
	return scalesOf(old.Channels, func(ch v3.CIChannel) (channelScale, bool) {
		return inputScaleOf(ch.Variant)
	})
}

func outputScales(old v3.AnalogWriteConfig) *scale.InlineList {
	return scalesOf(old.Channels, func(ch v3.AOChannel) (channelScale, bool) {
		return outputScaleOf(ch.Variant)
	})
}

// scalesOf returns the scales of channels, or nil when there are none.
func scalesOf[C any](
	channels []C,
	scaleOf func(C) (channelScale, bool),
) *scale.InlineList {
	var l scale.InlineList
	for _, ch := range channels {
		if s, ok := scaleOf(ch); ok {
			l.Scales = append(l.Scales, s.Inline)
		}
	}
	return l.OrNil()
}

// channelScale is the scale that a v3 input or output held.
type channelScale struct {
	scale.Inline
	// readings is the range of the channel in the unit of its port. It is not valid
	// when no range has the values of the old one.
	readings spatial.ClosedBounds
}

// inputScaleOf returns the scale of variant, a v3 analog or counter input, or false
// when the input has none. The calibration of a bridge input and its custom scale
// become one scale.
func inputScaleOf(variant any) (channelScale, bool) {
	var (
		s     channelScale
		steps []step
	)
	cal, calibrated := calibrationOf(variant)
	if calibrated {
		steps = []step{cal.step}
		s.RawUnit, s.ScaledUnit = string(cal.bridge.Units), cal.units
	}
	if custom, ok := customScaleOf(variant); ok {
		if calibrated {
			steps = append(steps, conversion(cal.physicalUnits, custom.rawUnit))
		} else {
			s.RawUnit = readingUnit(variant, custom.rawUnit)
		}
		steps = append(steps, custom.step)
		s.ScaledUnit = custom.scaledUnit
	} else if calibrated {
		steps = append(steps, conversion(cal.physicalUnits, cal.units))
	}
	if len(steps) == 0 {
		return channelScale{}, false
	}
	s.Channel, _ = embedded[string](variant, "Key")
	if limits, ok := embedded[v3.MinMaxVal](variant, "MinMaxVal"); ok {
		s.readings = readingsOf(steps, limits)
	}
	s.Curve = compose(steps, s.readings)
	return s, true
}

// readingUnit returns the unit of the readings of variant, a v3 input whose custom
// scale names the unit named. DAQmx takes a voltage that it divides by its excitation
// as volts, but it is a ratio.
func readingUnit(variant any, named string) string {
	v, ok := variant.(v3.AIVoltageWithExcitChannel)
	if ok && v.ScaledByExcitation && named == string(v3.UnitsVolts) {
		return string(v3.UnitsVoltsPerVolt)
	}
	return named
}

// outputScaleOf returns the scale of variant, a v3 analog output, or false when the
// output has none.
func outputScaleOf(variant any) (channelScale, bool) {
	custom, ok := customScaleOf(variant)
	if !ok {
		return channelScale{}, false
	}
	limits, _ := embedded[v3.MinMaxVal](variant, "MinMaxVal")
	if custom.polynomial {
		// DAQmx turned a command into volts or amperes with these coefficients alone,
		// and nothing checked them against the forward ones.
		custom.step = invertedStep(custom.step.reverse, limits)
	}
	steps := []step{custom.step}
	s := channelScale{
		RawUnit:    custom.rawUnit,
		ScaledUnit: custom.scaledUnit,
		readings:   readingsOf(steps, limits),
	}
	s.Channel, _ = embedded[string](variant, "Key")
	s.Curve = compose(steps, s.readings)
	return s, true
}

// customScale is the custom scale of a v3 input or output.
type customScale struct {
	step                step
	polynomial          bool
	rawUnit, scaledUnit string
}

func customScaleOf(variant any) (customScale, bool) {
	custom, ok := embedded[v3.CustomScale](variant, "CustomScale")
	if !ok {
		return customScale{}, false
	}
	switch c := custom.CustomScale.Variant.(type) {
	case v3.LinearScale:
		return customScale{
			step:    newStep(task.LinearScale{Slope: c.Slope, Offset: c.YIntercept}),
			rawUnit: string(c.PreScaledUnits), scaledUnit: c.ScaledUnits,
		}, true
	case v3.MapScale:
		return customScale{
			step: newStep(task.MapScale{
				PreScaledMin: c.PreScaledMin,
				PreScaledMax: c.PreScaledMax,
				ScaledMin:    c.ScaledMin,
				ScaledMax:    c.ScaledMax,
			}),
			rawUnit: string(c.PreScaledUnits), scaledUnit: c.ScaledUnits,
		}, true
	case v3.TableScale:
		return customScale{
			step: newStep(task.TableScale{
				PreScaledVals: c.PreScaledVals,
				ScaledVals:    c.ScaledVals,
			}),
			rawUnit: string(c.PreScaledUnits), scaledUnit: c.ScaledUnits,
		}, true
	case v3.PolynomialScale:
		return customScale{
			step:       newPolynomialStep(c.ForwardCoeffs, c.ReverseCoeffs),
			polynomial: true,
			rawUnit:    string(c.PreScaledUnits), scaledUnit: c.ScaledUnits,
		}, true
	}
	return customScale{}, false
}

// unscale returns migrated, the v4 form of a channel whose v3 form had the scale s,
// with the units and the range of its port. In v3, a scale named the units of the port
// again and DAQmx used those, and the range was in scaled units.
func unscale[V any](s channelScale, migrated V) V {
	ptr := reflect.New(reflect.TypeOf(migrated))
	ptr.Elem().Set(reflect.ValueOf(migrated))
	setUnits(ptr, s.RawUnit)
	// The range of a duty cycle input is the frequency of its signal, which no scale
	// changes.
	if _, duty := any(migrated).(CIDutyCycleChannel); !duty {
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

// wideRange returns a range that does not cut the signal of variant, a v4 channel whose
// range has no match in the unit of its port, or a zero range for the default of its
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
