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
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/synnaxlabs/alamos"
	device "github.com/synnaxlabs/synnax/pkg/service/labjack/device/versions/v0"
	"github.com/synnaxlabs/x/errors"
)

// Models returns the model of the device with key. found is false when no such device
// exists.
type Models func(
	ctx context.Context,
	key device.Key,
) (model device.Model, found bool, err error)

type modelsKey struct{}

type modelsValue struct {
	models   Models
	ins      alamos.Instrumentation
	deferred bool
}

// WithModels returns a copy of ctx that gives MigrateReadConfig the model of each
// device through models, and logs each channel that the migration drops or changes
// through ins.
func WithModels(
	ctx context.Context,
	models Models,
	ins alamos.Instrumentation,
) context.Context {
	return context.WithValue(ctx, modelsKey{}, modelsValue{models: models, ins: ins})
}

// WithFitDeferred returns a copy of ctx that makes MigrateReadConfig leave the channels
// as they are, for a caller that later calls FitReadConfig in the transaction that
// stores them.
func WithFitDeferred(ctx context.Context) context.Context {
	return context.WithValue(ctx, modelsKey{}, modelsValue{deferred: true})
}

// errNoModels is a defect: a caller ran MigrateReadConfig without WithModels.
var errNoModels = errors.New("labjack v4: migrating a read config needs WithModels")

// modelsOf returns the value that WithModels or WithFitDeferred put in ctx.
func modelsOf(ctx context.Context) (modelsValue, error) {
	v, ok := ctx.Value(modelsKey{}).(modelsValue)
	if !ok || (v.models == nil && !v.deferred) {
		return modelsValue{}, errNoModels
	}
	return v, nil
}

// FitReadConfig changes c as ToModel does for the model that models gives its device. A
// config with no device, or with a device that does not exist, is fitted as a T7, the
// only model with a 10 V range.
func FitReadConfig(ctx context.Context, c *ReadConfig, models Models) ([]Loss, error) {
	model := device.ModelT7
	if c.Device != nil {
		m, found, err := models(ctx, *c.Device)
		if err != nil {
			return nil, err
		}
		if found {
			model = m
		}
	}
	return ToModel(c, model), nil
}

// Ranges are the analog input ranges of each model, in Volts, widest first. A T4 has
// fixed ranges, so it has none.
var Ranges = map[device.Model][]float64{
	device.ModelT7: {10, 1, 0.1, 0.01},
	device.ModelT8: {11, 9.6, 4.8, 2.4, 1.2, 0.6, 0.3, 0.15, 0.075, 0.036, 0.018},
}

// A Loss is a change of ToModel that drops a setting of a channel.
type Loss struct {
	// Channel is the key of the channel.
	Channel string
	// Message says what changed.
	Message string
}

// ToModel changes c to the channels that a device of model reads. It sets each analog
// range to the smallest range of model that covers it, or to the largest range when
// none covers it, and to the widest range when it is not positive and finite. It drops
// each negative channel when model is not a T7, and each thermocouple channel on a T4.
// It returns the losses, for the caller to log.
func ToModel(c *ReadConfig, model device.Model) []Loss {
	var (
		ranges   = Ranges[model]
		name     = strings.ToUpper(string(model))
		losses   []Loss
		channels = c.Channels[:0]
	)
	for _, ch := range c.Channels {
		switch v := ch.Variant.(type) {
		case AnalogReadChannel:
			if model != device.ModelT7 {
				v.NegChan = nil
			}
			if len(ranges) > 0 {
				var clamped bool
				before := v.Range
				if v.Range, clamped = fitRange(v.Range, ranges); clamped {
					losses = append(losses, Loss{
						Channel: v.Key,
						Message: fmt.Sprintf(
							"lowered the range from %v V to %v V, the largest range "+
								"of a %s",
							before, v.Range, name,
						),
					})
				}
			}
			ch.Variant = v
		case ThermocoupleReadChannel:
			if model == device.ModelT4 {
				losses = append(losses, Loss{
					Channel: v.Key,
					Message: "dropped a thermocouple channel, which a T4 cannot read",
				})
				continue
			}
			if model != device.ModelT7 {
				v.NegChan = nil
			}
			ch.Variant = v
		}
		channels = append(channels, ch)
	}
	c.Channels = channels
	return losses
}

// fitRange returns the smallest of ranges, widest first, that covers rng. clamped is
// true when rng is above the widest range.
func fitRange(rng float64, ranges []float64) (fit float64, clamped bool) {
	widest := ranges[0]
	if !(rng > 0) || math.IsInf(rng, 1) {
		return widest, false
	}
	if rng > widest {
		return widest, true
	}
	fit = widest
	for _, r := range ranges {
		if r >= rng {
			fit = r
		}
	}
	return fit, false
}
