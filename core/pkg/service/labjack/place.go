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
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	v3 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v3"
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

// port returns the name of the port at at, and the model of its device.
func (p placer) port(
	ctx context.Context,
	snap gorp.Snapshot,
	kind portKind,
	at config.Point,
) (string, device.Model, error) {
	number, err := kind.parse(at.Address)
	if err != nil {
		return "", "", err
	}
	model, err := p.model(ctx, snap, at)
	if err != nil {
		return "", "", err
	}
	name := kind.name(number)
	if model != "" && !hasPort(model, kind, number) {
		return "", "", validate.Errorf("a %s has no port %s", modelName(model), name)
	}
	return name, model, nil
}

func modelName(model device.Model) string { return strings.ToUpper(string(model)) }

// setPort returns the edit that changes the port held to port, or none when they are
// equal.
func setPort(held, port string) []patch.Set {
	if held == port {
		return nil
	}
	return []patch.Set{{Path: []string{"port"}, Value: port}}
}

// read implements config.Placement for an input. A differential input takes the pair of
// its new port.
func (p placer) read(
	ctx context.Context,
	snap gorp.Snapshot,
	c *ReadConfig,
	at config.Point,
) ([]patch.Set, error) {
	ch, ok := lo.Find(c.Channels, func(ch ReadChannel) bool {
		return ch.Variant != nil && ch.Base().Key == at.Entry
	})
	if !ok {
		return nil, config.EntryNotFound(at.Entry)
	}
	var (
		kind         = portKindAnalogInput
		neg          *uint16
		thermocouple bool
	)
	switch v := ch.Variant.(type) {
	case AnalogReadChannel:
		neg = v.NegChan
	case ThermocoupleReadChannel:
		neg, thermocouple = v.NegChan, true
	case DigitalReadChannel:
		kind = portKindDigital
	}
	port, model, err := p.port(ctx, snap, kind, at)
	if err != nil {
		return nil, err
	}
	if thermocouple && model == device.ModelT4 {
		return nil, validate.Errorf("a %s reads no thermocouples", modelName(model))
	}
	sets := setPort(ch.Base().Port, port)
	if neg == nil {
		return sets, nil
	}
	if model != "" && model != device.ModelT7 {
		return nil, validate.Errorf(
			"the channel is a differential input, and the ports of a %s have no pairs",
			modelName(model),
		)
	}
	pair, ok := v3.PairOf(port)
	if !ok {
		return nil, validate.Errorf(
			"%s has no differential pair, and the channel is a differential input",
			port,
		)
	}
	if *neg != pair {
		sets = append(sets, patch.Set{Path: []string{"neg_chan"}, Value: pair})
	}
	return sets, nil
}

// write implements config.Placement for an output.
func (p placer) write(
	ctx context.Context,
	snap gorp.Snapshot,
	c *WriteConfig,
	at config.Point,
) ([]patch.Set, error) {
	ch, ok := lo.Find(c.Channels, func(ch WriteChannel) bool {
		return ch.Variant != nil && ch.Base().Key == at.Entry
	})
	if !ok {
		return nil, config.EntryNotFound(at.Entry)
	}
	kind := portKindAnalogOutput
	if _, digital := ch.Variant.(DigitalWriteChannel); digital {
		kind = portKindDigital
	}
	port, _, err := p.port(ctx, snap, kind, at)
	if err != nil {
		return nil, err
	}
	return setPort(ch.Base().Port, port), nil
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
