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
	"strings"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	device "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	v2 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/set"
)

// nodeFiller gives the entries of the stored tasks the channels that the node maps of
// their devices hold.
type nodeFiller struct {
	config.Filler
	devices map[device.Key]legacyProperties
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
	if err = f.readNodes(ctx, tx); err != nil {
		return err
	}
	if err = config.RewriteStored(ctx, tx, f.fillRead); err != nil {
		return err
	}
	return config.RewriteStored(ctx, tx, f.fillWrite)
}

// readNodes collects the node IDs that the stored tasks name.
func (f nodeFiller) readNodes(ctx context.Context, tx gorp.Tx) error {
	var reads []v2.ReadConfig
	if err := gorp.BindValues(
		gorp.NewRetrieve[uuid.UUID, *v2.ReadConfig](), &reads,
	).Exec(ctx, tx); err != nil {
		return err
	}
	var writes []v2.WriteConfig
	if err := gorp.BindValues(
		gorp.NewRetrieve[uuid.UUID, *v2.WriteConfig](), &writes,
	).Exec(ctx, tx); err != nil {
		return err
	}
	add := func(nodes map[device.Key]set.Set[string], dev device.Key, node string) {
		if nodes[dev] == nil {
			nodes[dev] = make(set.Set[string])
		}
		nodes[dev].Add(node)
	}
	for _, c := range reads {
		for _, ch := range c.Channels {
			add(f.reads, c.Device, ch.NodeID)
		}
	}
	for _, c := range writes {
		for _, ch := range c.Channels {
			add(f.writes, c.Device, ch.NodeID)
		}
	}
	return nil
}

func isUpper(c byte) bool { return c >= 'A' && c <= 'Z' }

// snake returns the key under which the Console of v0.62.1 stored s in a map.
func snake(s string) string {
	var b strings.Builder
	for i := range len(s) {
		if i > 0 && isUpper(s[i]) &&
			(s[i-1] >= 'a' && s[i-1] <= 'z' || s[i-1] >= '0' && s[i-1] <= '9') {
			b.WriteByte('_')
			b.WriteByte(s[i] - 'A' + 'a')
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// mapped returns the channel that channels holds for node. The Python client stored the
// node ID as it is, and the Console its snake case. That form stands for node only when
// no task names it as a node ID of its own. nodes holds the node IDs that the tasks
// name.
func mapped(
	channels map[string]channel.Key,
	nodes set.Set[string],
	node string,
) channel.Key {
	if key, ok := channels[node]; ok {
		return key
	}
	changed := snake(node)
	if nodes.Contains(changed) {
		return 0
	}
	return channels[changed]
}

func (f nodeFiller) fillRead(c *v2.ReadConfig) bool {
	read := f.devices[c.Device].Read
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
			key = mapped(read.Channels, f.reads[c.Device], ch.NodeID)
		} else {
			for _, field := range read.Fields {
				if field.NodeID == ch.NodeID && field.Field == ch.Field {
					key = field.Channel
				}
			}
		}
		if f.Take(&ch.Channel, key, nodeTypes(ch.DataType, false), ch.Disabled, used) {
			filled = true
		}
	}
	return filled
}

func (f nodeFiller) fillWrite(c *v2.WriteConfig) bool {
	channels := f.devices[c.Device].Write.Channels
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
			mapped(channels, f.writes[c.Device], ch.NodeID),
			nodeTypes(ch.DataType, false),
			ch.Disabled,
			used,
		) {
			filled = true
		}
	}
	return filled
}
