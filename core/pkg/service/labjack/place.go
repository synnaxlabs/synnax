// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package labjack

import (
	"context"
	"fmt"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	v3 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/validate"
)

// placer moves the entries of the LabJack task configs.
type placer struct{ svc *Service }

// model returns the model of the device at at, or "" when it has none.
func (p placer) model(
	ctx context.Context,
	snap gorp.Snapshot,
	at config.Point,
) (device.Model, error) {
	if at.Device.IsZero() {
		return "", nil
	}
	key, err := uuid.Parse(at.Device.Key)
	if err != nil {
		return "", err
	}
	model, _, err := p.svc.modelOf(ctx, snap, &key)
	return model, err
}

// spot is where an entry goes.
type spot struct {
	number uint16
	port   string
	// from and to are the models of the device that the entry leaves and of the one it
	// goes to, or "" for no device.
	from, to device.Model
}

// changes returns whether the entry goes to a device of another model.
func (s spot) changes() bool { return s.from != "" && s.to != "" && s.from != s.to }

// check returns a validation error when the model has no such port.
func (s spot) check(kind portKind) error {
	if s.to == "" || hasPort(s.to, kind, s.number) {
		return nil
	}
	return validate.Errorf("a %s has no port %s", modelName(s.to), s.port)
}

// spot returns where an entry of the device held goes.
func (p placer) spot(
	ctx context.Context,
	snap gorp.Snapshot,
	held *device.Key,
	kind portKind,
	at config.Point,
) (s spot, err error) {
	if s.number, err = kind.parse(at.Address); err != nil {
		return spot{}, err
	}
	s.port = kind.name(s.number)
	if s.to, err = p.model(ctx, snap, at); err != nil {
		return spot{}, err
	}
	if s.from, _, err = p.svc.modelOf(ctx, snap, held); err != nil {
		return spot{}, err
	}
	return s, nil
}

func modelName(model device.Model) string { return strings.ToUpper(string(model)) }

func setField(field string, value any) patch.Set {
	return patch.Set{Path: []string{field}, Value: value}
}

// setPort returns the edit that changes the port held to port, or none when they are
// equal.
func setPort(held, port string) []patch.Set {
	if held == port {
		return nil
	}
	return []patch.Set{setField("port", port)}
}

// fitAnalog adds to fit what an analog input with the range rng needs and loses at s.
func fitAnalog(fit *config.Fit, s spot, rng float64) {
	fitRange(fit, s, rng)
	if s.changes() && s.from == device.ModelT8 {
		fit.Notes = append(fit.Notes, "not isolated from the other inputs")
	}
	if s.changes() && s.to == device.ModelT4 {
		fit.Notes = append(fit.Notes, "coarser readings (12-bit)")
	}
}

// fitRange adds to fit what the range rng of an analog input needs and loses at s.
func fitRange(fit *config.Fit, s spot, rng float64) {
	largest := t4HighVoltage
	if s.to != device.ModelT4 {
		ranges, ok := v4.Ranges[s.to]
		if !ok || rng <= ranges[0] {
			return
		}
		largest = ranges[0]
		fit.Edits = append(fit.Edits, setField("range", largest))
	} else if s.number > t4LastHighVoltage {
		reads := fmt.Sprintf("0 to %v V", t4LowVoltage)
		fit.Notes = append(fit.Notes, reads+" only")
		if rng > t4LowVoltage {
			fit.Confirm = fmt.Sprintf("%s of a T4 reads %s", s.port, reads)
		}
		return
	}
	if rng > largest {
		fit.Notes = append(
			fit.Notes, fmt.Sprintf("up to %v V, not %v V", largest, rng),
		)
	}
}

// fitPair adds to fit what a differential input with the negative input neg needs at s.
func fitPair(fit *config.Fit, s spot, neg uint16) error {
	if s.to == device.ModelT8 {
		fit.Edits = append(fit.Edits, setField("neg_chan", nil))
		fit.Notes = append(
			fit.Notes, "the minus lead goes to the minus terminal of the same input",
		)
		return nil
	}
	pair, ok := v3.PairOf(s.port)
	if !ok {
		return validate.Errorf(
			"%s has no differential pair, and the channel is a differential input",
			s.port,
		)
	}
	if neg != pair {
		fit.Edits = append(fit.Edits, setField("neg_chan", pair))
	}
	return nil
}

// airCJCSource is the cold junction source that reads the air around the device.
const airCJCSource = "TEMPERATURE_AIR_K"

// checkColdJunction returns an error when a device of model lacks source.
func checkColdJunction(model device.Model, source string) error {
	if source == airCJCSource {
		if model == device.ModelT8 {
			return config.NoAddress(
				"a T8 has no air temperature sensor for the cold junction",
			)
		}
		return nil
	}
	number, err := portKindAnalogInput.parse(source)
	if err == nil && !hasPort(model, portKindAnalogInput, number) {
		return config.NoAddress(
			"its cold junction is %s, which a %s does not have",
			source, modelName(model),
		)
	}
	// A source that is no port is the sensor of the device.
	return nil
}

// read implements config.Placement for an input. A differential input takes the pair of
// its new port.
func (p placer) read(
	ctx context.Context,
	snap gorp.Snapshot,
	c *ReadConfig,
	at config.Point,
) (config.Fit, error) {
	ch, ok := lo.Find(c.Channels, func(ch ReadChannel) bool {
		return ch.Variant != nil && ch.Base().Key == at.Entry
	})
	if !ok {
		return config.Fit{}, config.EntryNotFound(at.Entry)
	}
	kind := portKindAnalogInput
	if _, digital := ch.Variant.(DigitalReadChannel); digital {
		kind = portKindDigital
	}
	s, err := p.spot(ctx, snap, c.Device, kind, at)
	if err != nil {
		return config.Fit{}, err
	}
	var (
		neg *uint16
		rng float64
	)
	switch v := ch.Variant.(type) {
	case AnalogReadChannel:
		neg, rng = v.NegChan, v.Range
	case ThermocoupleReadChannel:
		neg = v.NegChan
		if s.to == device.ModelT4 {
			return config.Fit{}, config.NoAddress("a T4 reads no thermocouples")
		}
		if s.changes() {
			if err = checkColdJunction(s.to, v.CJCSource); err != nil {
				return config.Fit{}, err
			}
		}
	}
	if neg != nil && s.to == device.ModelT4 {
		return config.Fit{}, config.NoAddress(
			"the channel is a differential input, and a T4 has none",
		)
	}
	if err = s.check(kind); err != nil {
		return config.Fit{}, err
	}
	fit := config.Fit{Edits: setPort(ch.Base().Port, s.port)}
	if neg != nil {
		if err = fitPair(&fit, s, *neg); err != nil {
			return config.Fit{}, err
		}
	}
	if kind == portKindAnalogInput {
		fitAnalog(&fit, s, rng)
	}
	return fit, nil
}

// write implements config.Placement for an output.
func (p placer) write(
	ctx context.Context,
	snap gorp.Snapshot,
	c *WriteConfig,
	at config.Point,
) (config.Fit, error) {
	ch, ok := lo.Find(c.Channels, func(ch WriteChannel) bool {
		return ch.Variant != nil && ch.Base().Key == at.Entry
	})
	if !ok {
		return config.Fit{}, config.EntryNotFound(at.Entry)
	}
	kind := portKindAnalogOutput
	if _, digital := ch.Variant.(DigitalWriteChannel); digital {
		kind = portKindDigital
	}
	s, err := p.spot(ctx, snap, c.Device, kind, at)
	if err != nil {
		return config.Fit{}, err
	}
	if err = s.check(kind); err != nil {
		return config.Fit{}, err
	}
	fit := config.Fit{Edits: setPort(ch.Base().Port, s.port)}
	if kind == portKindAnalogOutput && s.changes() && s.from == device.ModelT8 {
		fit.Notes = append(fit.Notes, "0 to 5 V, not 0 to 10 V")
	}
	return fit, nil
}

// sameTerminal implements config.Placement.
func (p placer) sameTerminal(
	ctx context.Context,
	snap gorp.Snapshot,
	at config.Point,
) ([]string, error) {
	model, err := p.model(ctx, snap, at)
	if err != nil {
		return nil, err
	}
	return sameTerminal(model, at.Address), nil
}
