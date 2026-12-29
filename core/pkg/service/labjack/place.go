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
	"regexp"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	v3 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/validate"
)

// portKind is the letters that start the name of each port of one kind.
type portKind string

const (
	portKindAnalogInput  portKind = "AIN"
	portKindAnalogOutput portKind = "DAC"
	portKindDigital      portKind = "DIO"
)

var portNumber = regexp.MustCompile(`^\d+$`)

// check returns a validation error when port is not of kind k.
func (k portKind) check(port string) error {
	n := len(k)
	if len(port) > n && port[:n] == string(k) && portNumber.MatchString(port[n:]) {
		return nil
	}
	return validate.Errorf(
		"%q is not one of the %s ports that the channel can use",
		port,
		k,
	)
}

// name returns port with the letters of k in front when it is a number alone.
func (k portKind) name(port string) string {
	if portNumber.MatchString(port) {
		return string(k) + port
	}
	return port
}

// setPort returns the edit that changes the port held to port, or none when they are
// equal.
func setPort(kind portKind, held, port string) ([]patch.Set, error) {
	port = kind.name(port)
	if held == port {
		return nil, nil
	}
	if err := kind.check(port); err != nil {
		return nil, err
	}
	return []patch.Set{{Path: []string{"port"}, Value: port}}, nil
}

// placeRead implements config.Placement for an input. A differential input takes the
// pair of its new port.
func placeRead(
	_ context.Context,
	_ gorp.Snapshot,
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
		kind = portKindAnalogInput
		neg  *uint16
	)
	switch v := ch.Variant.(type) {
	case AnalogReadChannel:
		neg = v.NegChan
	case ThermocoupleReadChannel:
		neg = v.NegChan
	case DigitalReadChannel:
		kind = portKindDigital
	}
	sets, err := setPort(kind, ch.Base().Port, at.Address)
	if err != nil || len(sets) == 0 || neg == nil {
		return sets, err
	}
	pair, ok := v3.PairOf(kind.name(at.Address))
	if !ok {
		return nil, validate.Errorf(
			"%s has no differential pair, and the channel is a differential input",
			at.Address,
		)
	}
	return append(sets, patch.Set{Path: []string{"neg_chan"}, Value: pair}), nil
}

// placeWrite implements config.Placement for an output.
func placeWrite(
	_ context.Context,
	_ gorp.Snapshot,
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
	return setPort(kind, ch.Base().Port, at.Address)
}
