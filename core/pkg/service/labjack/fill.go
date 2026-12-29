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
	"maps"
	"slices"
	"strconv"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	v3 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v3"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/task/versions"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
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

// portFiller gives the entries of the stored tasks the channels that the port maps of
// their devices hold.
type portFiller struct {
	devices map[legacy.Key]legacyProperties
	// types holds the data type of each channel in the maps that exists.
	types map[channel.Key]telem.DataType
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
	f := portFiller{
		devices: make(map[legacy.Key]legacyProperties, len(devices)),
		types:   make(map[channel.Key]telem.DataType),
	}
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
	keys.Remove(0)
	if len(keys) == 0 {
		return nil
	}
	var found []channel.Channel
	if err := channels.NewRetrieve().
		Where(channel.MatchKeys(keys.Slice()...)).
		SkipMissingKeys().
		Entries(&found).
		Exec(ctx, tx); err != nil {
		return err
	}
	for _, ch := range found {
		f.types[ch.Key()] = ch.DataType
	}
	if err := config.RewriteStored(ctx, tx, f.fillRead); err != nil {
		return err
	}
	return config.RewriteStored(ctx, tx, f.fillWrite)
}

// take sets held to key when held is zero, key exists with one of the data types of
// accepts, and used does not hold it. An enabled entry adds its channel to used. It
// reports whether it set held.
func (f portFiller) take(
	held *channel.Key,
	key channel.Key,
	accepts []telem.DataType,
	disabled bool,
	used set.Set[channel.Key],
) bool {
	if *held != 0 || !slices.Contains(accepts, f.types[key]) ||
		!disabled && used.Contains(key) {
		return false
	}
	*held = key
	if !disabled {
		used.Add(key)
	}
	return true
}

// disableReplaced calls taskversions.DisableReplaced for the stored write tasks.
func disableReplaced(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
) error {
	return taskversions.DisableReplaced(
		ctx, tx, ins,
		func(c *v3.WriteConfig) []taskversions.Output {
			outputs := make([]taskversions.Output, len(c.Channels))
			for i, ch := range c.Channels {
				b := ch.Base()
				outputs[i] = taskversions.Output{
					Name: b.Port, Command: b.CmdChannel, Disabled: b.Disabled,
				}
			}
			return outputs
		},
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
		key, accepts := ports.AI.Channels[b.Port], analogTypes
		if _, digital := ch.Variant.(v3.DigitalReadChannel); digital {
			key, accepts = ports.DI.Channels[lineOf(b.Port)], digitalTypes
		}
		if f.take(&b.Channel, key, accepts, b.Disabled, used) {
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
		pair, accepts := ports.AO.Channels[b.Port], analogTypes
		if _, digital := ch.Variant.(v3.DigitalWriteChannel); digital {
			pair = ports.DO.Channels[lineOf(b.Port)]
			accepts = append(slices.Clone(digitalTypes), telem.BooleanT)
		}
		// An output takes the state of the map only together with the command.
		if f.take(&b.CmdChannel, pair.Command, accepts, b.Disabled, used) {
			f.take(&b.StateChannel, pair.State, accepts, b.Disabled, used)
			ch.SetBase(b)
			filled = true
		}
	}
	return filled
}
