// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package opcua

import (
	"context"
	"maps"
	"slices"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	device "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	v2 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/task/versions"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unit"
)

// nodeFiller gives the entries of the stored tasks the channels that the node maps of
// their devices hold.
type nodeFiller struct {
	config.Filler
	devices map[device.Key]legacyProperties
	// held holds the data type of each channel that an entry of a read task holds.
	held map[channel.Key]telem.DataType
	// reads and writes hold the node IDs that the tasks of each device name.
	reads, writes map[device.Key]set.Set[string]
}

// fillFromNodes gives each entry of a stored OPC UA task that holds no channel the one
// that the node map of its device holds for its node. It keeps every channel that an
// entry holds. It leaves an entry with no channel when the channel of the map does not
// exist or does not fit the node, and when an enabled entry of the task uses it. It
// gives no entry an index channel, since the time node of a task needs none.
func fillFromNodes(
	ctx context.Context,
	tx gorp.Tx,
	channels *channel.Service,
	devices []device.Device,
) error {
	f := nodeFiller{
		devices: make(map[device.Key]legacyProperties, len(devices)),
		reads:   make(map[device.Key]set.Set[string]),
		writes:  make(map[device.Key]set.Set[string]),
	}
	var bound []channel.Key
	for _, d := range devices {
		var p legacyProperties
		if err := device.Decode(d, &p); err != nil {
			// The cutover drops the device and reports it.
			continue
		}
		f.devices[d.Key] = p
		bound = slices.AppendSeq(bound, maps.Values(p.Read.Channels))
		for _, field := range p.Read.Fields {
			bound = append(bound, field.Channel)
		}
		bound = slices.AppendSeq(bound, maps.Values(p.Write.Channels))
	}
	facts, err := channel.IndexFactsOf(ctx, tx, bound)
	if err != nil {
		return err
	}
	keys := make(set.Set[channel.Key], len(facts))
	for key, fact := range facts {
		if !fact.IsIndex {
			keys.Add(key)
		}
	}
	if f.Filler, err = config.NewFiller(ctx, tx, channels, keys); err != nil {
		return err
	}
	if keys, err = f.readNodes(ctx, tx); err != nil {
		return err
	}
	if f.held, err = config.ChannelTypes(ctx, tx, channels, keys); err != nil {
		return err
	}
	if err = config.RewriteStored(ctx, tx, f.fillRead); err != nil {
		return err
	}
	return config.RewriteStored(ctx, tx, f.fillWrite)
}

func outputsOf(channels []WriteChannel) []taskversions.Output {
	outputs := make([]taskversions.Output, len(channels))
	for i, ch := range channels {
		outputs[i] = taskversions.Output{
			Name: ch.NodeID, Command: ch.CmdChannel, Disabled: ch.Disabled,
		}
	}
	return outputs
}

// disableReplaced calls taskversions.DisableReplaced for the stored write tasks.
func disableReplaced(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
) error {
	return taskversions.DisableReplaced(
		ctx, tx, ins,
		func(c *v2.WriteConfig) []taskversions.Output {
			outputs := make([]taskversions.Output, len(c.Channels))
			for i, ch := range c.Channels {
				outputs[i] = taskversions.Output{
					Name: ch.NodeID, Command: ch.CmdChannel, Disabled: ch.Disabled,
				}
			}
			return outputs
		},
		func(c *v2.WriteConfig, i int) { c.Channels[i].Disabled = true },
	)
}

// readNodes collects the node IDs that the stored tasks name, and returns the channels
// that the entries of the read tasks hold.
func (f nodeFiller) readNodes(
	ctx context.Context,
	tx gorp.Tx,
) (set.Set[channel.Key], error) {
	var reads []v2.ReadConfig
	if err := gorp.BindValues(
		gorp.NewRetrieve[uuid.UUID, *v2.ReadConfig](), &reads,
	).Exec(ctx, tx); err != nil {
		return nil, err
	}
	var writes []v2.WriteConfig
	if err := gorp.BindValues(
		gorp.NewRetrieve[uuid.UUID, *v2.WriteConfig](), &writes,
	).Exec(ctx, tx); err != nil {
		return nil, err
	}
	held := make(set.Set[channel.Key])
	add := func(nodes map[device.Key]set.Set[string], dev device.Key, node string) {
		if nodes[dev] == nil {
			nodes[dev] = make(set.Set[string])
		}
		nodes[dev].Add(node)
	}
	for _, c := range reads {
		for _, ch := range c.Channels {
			add(f.reads, c.Device, ch.NodeID)
			held.Add(ch.Channel)
		}
	}
	for _, c := range writes {
		for _, ch := range c.Channels {
			add(f.writes, c.Device, ch.NodeID)
		}
	}
	return held, nil
}

// clearType takes the data type off an entry that holds the channel key when a deploy
// would refuse the channel for it, and returns whether it did. The entry then has the
// type of its channel, as the Driver of 0.62 used it.
func (f nodeFiller) clearType(dt *telem.DataType, key channel.Key) bool {
	held, ok := f.held[key]
	if !ok || *dt == "" || slices.Contains(nodeTypes(*dt), held) ||
		unit.Measures(*dt) && unit.Measures(held) {
		return false
	}
	*dt = ""
	return true
}

func (f nodeFiller) fillRead(c *v2.ReadConfig) bool {
	read := f.devices[c.Device].Read
	mapped := config.Mapped(read.Channels, f.reads[c.Device])
	used := make(set.Set[channel.Key])
	for _, ch := range c.Channels {
		if !ch.Disabled {
			used.Add(ch.Channel)
		}
	}
	filled := false
	for i := range c.Channels {
		ch := &c.Channels[i]
		var key channel.Key
		if ch.Field == "" {
			key = mapped(ch.NodeID)
		} else {
			for _, field := range read.Fields {
				if field.NodeID == ch.NodeID && field.Field == ch.Field {
					key = field.Channel
				}
			}
		}
		if f.clearType(&ch.DataType, ch.Channel) ||
			f.Take(&ch.Channel, key, nodeTypes(ch.DataType), ch.Disabled, used) {
			filled = true
		}
	}
	return filled
}

func (f nodeFiller) fillWrite(c *v2.WriteConfig) bool {
	mapped := config.Mapped(f.devices[c.Device].Write.Channels, f.writes[c.Device])
	used := make(set.Set[channel.Key])
	for _, ch := range c.Channels {
		if !ch.Disabled {
			used.Add(ch.CmdChannel)
		}
	}
	filled := false
	for i := range c.Channels {
		ch := &c.Channels[i]
		if f.Take(
			&ch.CmdChannel,
			mapped(ch.NodeID),
			nodeTypes(ch.DataType),
			ch.Disabled,
			used,
		) {
			filled = true
		}
	}
	return filled
}
