// Copyright 2027 Synnax Labs, Inc.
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
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	v3 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v3"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/task/versions"
	"github.com/synnaxlabs/x/set"
)

// terminals maps the name of each group of digital terminals to the number of its first
// DIO line. A task can name a line by its terminal, but the port map of its device
// names it DIO.
var terminals = map[string]int{"FIO": 0, "EIO": 8, "CIO": 16, "MIO": 20}

// lineOf returns the DIO name of the digital terminal port, or port when it is none.
func lineOf(port string) string {
	if len(port) < 4 {
		return port
	}
	first, ok := terminals[port[:3]]
	n, err := strconv.Atoi(port[3:])
	if !ok || err != nil {
		return port
	}
	return "DIO" + strconv.Itoa(first+n)
}

// namesOf returns the other names of port: the terminal of a DIO line, or the DIO line
// of a digital terminal.
func namesOf(port string) []string {
	if line := lineOf(port); line != port {
		return []string{line}
	}
	number, isLine := strings.CutPrefix(port, "DIO")
	line, err := strconv.Atoi(number)
	if !isLine || err != nil || line < 0 {
		return nil
	}
	terminal, first := "", -1
	for name, start := range terminals {
		if start <= line && start > first {
			terminal, first = name, start
		}
	}
	return []string{terminal + strconv.Itoa(line-first)}
}

// portFiller gives the entries of the stored tasks the channels that the port maps of
// their devices hold.
type portFiller struct {
	config.Filler
	devices map[legacy.Key]legacyProperties
}

// fillFromPorts gives each entry of a stored LabJack task that holds no channel the one
// that the port map of its device holds at its port. It keeps every channel that an
// entry holds. It leaves an entry with no channel when the channel of the map does not
// exist or does not fit the port, and when an enabled entry of the task uses it.
func fillFromPorts(
	ctx context.Context,
	tx gorp.Tx,
	channels *channel.Service,
	devices []legacy.Device,
) error {
	f := portFiller{devices: make(map[legacy.Key]legacyProperties, len(devices))}
	keys := make(set.Set[channel.Key])
	for _, d := range devices {
		var p legacyProperties
		if err := legacy.Decode(d, &p); err != nil {
			// The cutover drops the device and reports it.
			continue
		}
		f.devices[d.Key] = p
		for _, inputs := range []map[string]channel.Key{p.AI.Channels, p.DI.Channels} {
			keys.Add(slices.Collect(maps.Values(inputs))...)
		}
		for _, outputs := range []map[string]legacyPair{p.AO.Channels, p.DO.Channels} {
			for _, pair := range outputs {
				keys.Add(pair.Command, pair.State)
			}
		}
	}
	var err error
	if f.Filler, err = config.NewFiller(ctx, tx, channels, keys); err != nil {
		return err
	}
	if err = config.RewriteStored(ctx, tx, f.fillRead); err != nil {
		return err
	}
	return config.RewriteStored(ctx, tx, f.fillWrite)
}

func outputsOf[C interface{ Base() BaseWriteChannel }](
	channels []C,
) []taskversions.Output {
	outputs := make([]taskversions.Output, len(channels))
	for i, ch := range channels {
		b := ch.Base()
		outputs[i] = taskversions.Output{
			Name: b.Port, Command: b.CmdChannel, Disabled: b.Disabled,
		}
	}
	return outputs
}

// disableReplaced calls DisableReplaced for the stored write tasks.
func disableReplaced(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
) error {
	return taskversions.DisableReplaced(
		ctx, tx, ins,
		func(c *v3.WriteConfig) []taskversions.Output { return outputsOf(c.Channels) },
		func(c *v3.WriteConfig, i int) {
			b := c.Channels[i].Base()
			b.Disabled = true
			c.Channels[i].SetBase(b)
		},
	)
}

func (f portFiller) fillRead(c *v3.ReadConfig) bool {
	ports := f.devices[c.Device]
	used := make(set.Set[channel.Key])
	for _, ch := range c.Channels {
		if b := ch.Base(); !b.Disabled {
			used.Add(b.Channel)
		}
	}
	filled := false
	for i := range c.Channels {
		ch := &c.Channels[i]
		if ch.Variant == nil {
			continue
		}
		b := ch.Base()
		key, accepts := ports.AI.Channels[b.Port], config.AnalogTypes()
		if _, digital := ch.Variant.(v3.DigitalReadChannel); digital {
			key, accepts = ports.DI.Channels[lineOf(b.Port)], config.DigitalTypes()
		}
		if f.Take(&b.Channel, key, accepts, b.Disabled, used) {
			ch.SetBase(b)
			filled = true
		}
	}
	return filled
}

func (f portFiller) fillWrite(c *v3.WriteConfig) bool {
	ports := f.devices[c.Device]
	used := make(set.Set[channel.Key])
	for _, ch := range c.Channels {
		if b := ch.Base(); !b.Disabled {
			used.Add(b.CmdChannel, b.StateChannel)
		}
	}
	filled := false
	for i := range c.Channels {
		ch := &c.Channels[i]
		if ch.Variant == nil {
			continue
		}
		b := ch.Base()
		pair, accepts := ports.AO.Channels[b.Port], config.AnalogTypes()
		if _, digital := ch.Variant.(v3.DigitalWriteChannel); digital {
			pair, accepts = ports.DO.Channels[lineOf(b.Port)], config.SwitchTypes()
		}
		if f.TakeOutput(
			&b.CmdChannel, &b.StateChannel, pair.Command, pair.State,
			accepts, b.Disabled, used,
		) {
			ch.SetBase(b)
			filled = true
		}
	}
	return filled
}
