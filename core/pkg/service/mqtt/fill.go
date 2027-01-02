// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package mqtt

import (
	"context"
	"maps"
	"slices"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/codec"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/sparkplug"
	v3 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// legacyRead is a frozen copy of the channels that the Console made for one message of
// a legacy MQTT device, by JSON pointer, with their time channel.
type legacyRead struct {
	Index    channel.Key            `json:"index"`
	Channels map[string]channel.Key `json:"channels"`
}

// legacyReads is a frozen copy of the read properties of a legacy MQTT device. The key
// of a message is its topic and message key joined with "#". The v0.61 Console made no
// message key.
type legacyReads struct {
	Read map[string]legacyRead `json:"read"`
}

// legacyWrites is a frozen copy of the write properties of a legacy MQTT device: the
// command channel of each topic and of each Sparkplug B tag, by the path of the tag.
type legacyWrites struct {
	Write map[string]channel.Key `json:"write"`
}

// legacyEdge is a frozen copy of the edge properties of a legacy MQTT device: the
// command channel of each published Sparkplug B tag, by the path of the tag.
type legacyEdge struct {
	Edge map[string]channel.Key `json:"edge"`
}

// storedChannels holds the channels that the properties of a legacy device store.
type storedChannels struct {
	legacyReads
	legacyWrites
	legacyEdge
}

// tagPath returns the key under which the v0.62 Console stored the channel of a tag.
func tagPath(group, edgeNode, device, tag string) string {
	return strings.Join(
		[]string{sparkplug.Namespace, group, edgeNode, device, tag}, "/",
	)
}

// of returns the channels of rm, one of the messages that a task reads from topic. A
// topic with no message key belongs to the one of messages that binds one of its
// channels, or else to the first, unless that message has a key of its own.
func (p legacyReads) of(
	topic string,
	rm icd.ReadMessage,
	messages []icd.ReadMessage,
) legacyRead {
	if own, ok := p.Read[topic+"#"+rm.Message.String()]; ok {
		return own
	}
	src := p.Read[topic]
	held := set.New(slices.Collect(maps.Values(src.Channels))...)
	held.Remove(0)
	owner := slices.IndexFunc(messages, func(m icd.ReadMessage) bool {
		return slices.ContainsFunc(m.Bindings, func(b icd.ReadBinding) bool {
			return held.Contains(b.Channel)
		})
	})
	if messages[max(owner, 0)].Message != rm.Message {
		return legacyRead{}
	}
	return src
}

// channelFiller gives the entries of the stored tasks the channels that the properties
// of their legacy devices hold.
type channelFiller struct {
	config.Filler
	devices map[broker.Key]storedChannels
}

// newChannelFiller returns the channelFiller of devices. It leaves out each kind of
// channels of a device that does not decode, with a warning.
func (s *Service) newChannelFiller(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	devices []device.Device,
) (channelFiller, error) {
	f := channelFiller{devices: make(map[broker.Key]storedChannels, len(devices))}
	keys := make(set.Set[channel.Key])
	for _, d := range devices {
		p := storedChannels{
			legacyReads:  decodeStored[legacyReads](ins, d, "read"),
			legacyWrites: decodeStored[legacyWrites](ins, d, "write"),
			legacyEdge:   decodeStored[legacyEdge](ins, d, "edge"),
		}
		f.devices[device.TypedKey(d.Key)] = p
		for _, r := range p.Read {
			for _, ch := range r.Channels {
				if ch != r.Index {
					keys.Add(ch)
				}
			}
		}
		keys.Add(slices.Collect(maps.Values(p.Write))...)
		keys.Add(slices.Collect(maps.Values(p.Edge))...)
	}
	var err error
	f.Filler, err = config.NewFiller(ctx, tx, s.cfg.Channel, keys)
	return f, err
}

// decodeStored returns the properties P of d. It drops them, with a warning that names
// kind, when they do not decode.
func decodeStored[P any](ins alamos.Instrumentation, d device.Device, kind string) P {
	var p, none P
	if err := d.Properties.Unmarshal(&p); err != nil {
		ins.L.Warn(
			"dropped the stored channels of an MQTT device that do not decode",
			zap.String("key", d.Key),
			zap.String("name", d.Name),
			zap.String("kind", kind),
		)
		return none
	}
	return p
}

// fillTasks fills the stored read, write, and edge configs. It keeps every channel that
// an entry holds. A plain write target takes its channel in fillTargets.
func (s *Service) fillTasks(ctx context.Context, tx gorp.Tx, f channelFiller) error {
	reads, err := retrieveAll[*ReadConfig](ctx, tx)
	if err != nil {
		return err
	}
	icds, err := s.cfg.ICD.NewRetrieve().
		Where(icd.MatchKeys(plainICDs(reads)...)).
		SkipMissingKeys().
		ByKey(ctx, tx)
	if err != nil {
		return err
	}
	if err = storeEdited(ctx, tx, reads, func(c *ReadConfig) bool {
		return f.fillRead(c, icds)
	}); err != nil {
		return err
	}
	held := make(set.Set[channel.Key])
	for _, c := range reads {
		held.Add(heldByTags(c.Entries).Slice()...)
	}
	types, err := config.ChannelTypes(ctx, tx, s.cfg.Channel, held)
	if err != nil {
		return err
	}
	if err = storeEdited(ctx, tx, reads, func(c *ReadConfig) bool {
		return clearTypes(c, types)
	}); err != nil {
		return err
	}
	writes, err := retrieveAll[*WriteConfig](ctx, tx)
	if err != nil {
		return err
	}
	if err = storeEdited(ctx, tx, writes, f.fillWrite); err != nil {
		return err
	}
	edges, err := retrieveAll[*EdgeConfig](ctx, tx)
	if err != nil {
		return err
	}
	return storeEdited(ctx, tx, edges, f.fillEdge)
}

// clearTypes takes the data type off each Sparkplug B entry of c that names a float and
// holds a channel of another type, of those in types, and returns whether there is one.
// v0.62 stored float64 for an entry that named no type, and never used it.
func clearTypes(c *ReadConfig, types map[channel.Key]telem.DataType) bool {
	cleared := false
	for i, e := range c.Entries {
		tag, ok := e.Variant.(SparkplugReadEntry)
		if !ok || !slices.Contains(config.FloatTypes(), lo.FromPtr(tag.DataType)) {
			continue
		}
		held, exists := types[tag.Channel]
		if !exists || slices.Contains(config.FloatTypes(), held) {
			continue
		}
		tag.DataType = nil
		c.Entries[i].Variant, cleared = tag, true
	}
	return cleared
}

// storeEdited stores each of cfgs for which edit returns true.
func storeEdited[E gorp.Entry[uuid.UUID]](
	ctx context.Context,
	tx gorp.Tx,
	cfgs []E,
	edit func(E) bool,
) error {
	edited := lo.Filter(cfgs, func(c E, _ int) bool { return edit(c) })
	return gorp.WrapWriter[uuid.UUID, E](tx).Set(ctx, edited...)
}

// plainICDs returns the key of the ICD of each plain entry of cfgs.
func plainICDs(cfgs []*ReadConfig) []icd.Key {
	return lo.Uniq(lo.FlatMap(cfgs, func(c *ReadConfig, _ int) []icd.Key {
		return lo.FilterMap(c.Entries, func(e ReadEntry, _ int) (icd.Key, bool) {
			p, ok := e.Variant.(PlainReadEntry)
			return p.ICD, ok
		})
	}))
}

// fillRead gives the fields of the plain entries and the tags of c their channels, as
// read.Fill does for a message.
func (f channelFiller) fillRead(c *ReadConfig, icds map[icd.Key]icd.ICD) bool {
	if c.Device == nil {
		return false
	}
	var (
		stored   = f.devices[*c.Device]
		used     = usedByReads(c.Entries)
		messages = make(map[string][]icd.ReadMessage)
		filled   = false
	)
	for _, e := range c.Entries {
		if p, ok := e.Variant.(PlainReadEntry); ok {
			messages[p.Topic] = append(messages[p.Topic], p.Messages...)
		}
	}
	readTypes := lo.Filter(codec.ChannelTypes(), func(dt telem.DataType, _ int) bool {
		return takesTags(dt)
	})
	for i, e := range c.Entries {
		switch e := e.Variant.(type) {
		case PlainReadEntry:
			if f.fillPlain(e, icds[e.ICD], stored, messages[e.Topic], used) {
				filled = true
			}
		case SparkplugReadEntry:
			path := tagPath(e.Group, e.EdgeNode, e.Device, e.Tag)
			// A tag is one value, which the Console stored under the empty pointer.
			ch := stored.Read[path].Channels[""]
			if f.Take(&e.Channel, ch, readTypes, e.Disabled, used) {
				c.Entries[i].Variant, filled = e, true
			}
		}
	}
	return filled
}

// usedByReads returns the channels that the enabled entries of a read hold.
func usedByReads(entries []ReadEntry) set.Set[channel.Key] {
	used := make(set.Set[channel.Key])
	for _, e := range entries {
		switch e := e.Variant.(type) {
		case PlainReadEntry:
			if e.Disabled {
				continue
			}
			for _, rm := range e.Messages {
				for _, b := range rm.Bindings {
					used.Add(b.Channel)
				}
			}
		case SparkplugReadEntry:
			if !e.Disabled {
				used.Add(e.Channel)
			}
		}
	}
	return used
}

// fillPlain fills the messages of e, which reads ic, in place. topic holds the messages
// of each entry on the topic of e.
func (f channelFiller) fillPlain(
	e PlainReadEntry,
	ic icd.ICD,
	stored storedChannels,
	topic []icd.ReadMessage,
	used set.Set[channel.Key],
) bool {
	filled := false
	for j := range e.Messages {
		rm := &e.Messages[j]
		msg, ok := ic.Message(rm.Message)
		if !ok {
			continue
		}
		src := stored.of(e.Topic, *rm, topic)
		held := func(pointer string) channel.Key {
			if ch := src.Channels[pointer]; ch != src.Index {
				return ch
			}
			return 0
		}
		if read.Fill(rm, msg, held, f.Filler, e.Disabled, used) {
			filled = true
		}
	}
	return filled
}

// tagTypes returns the data types of the channels that a tag of type t fits.
func tagTypes(t SparkplugDataType) []telem.DataType {
	wire := sparkplugTypes[t]
	return lo.Filter(codec.ChannelTypes(), func(dt telem.DataType, _ int) bool {
		return sparkplug.Compatible(dt, wire)
	})
}

// fillWrite gives the commands of the tags of c their channels. Targets can share a
// command channel, so no channel is in use.
func (f channelFiller) fillWrite(c *WriteConfig) bool {
	if c.Device == nil {
		return false
	}
	stored, filled := f.devices[*c.Device].Write, false
	for i, tg := range c.Targets {
		t, ok := tg.Variant.(SparkplugWriteTarget)
		if !ok {
			continue
		}
		key, _ := commandChannel(t)
		ch := stored[tagPath(t.Group, t.EdgeNode, t.Device, t.Tag)]
		used := make(set.Set[channel.Key])
		if f.Take(&key, ch, tagTypes(t.TagType), t.Disabled, used) {
			t.Command.Variant = ChannelWriteCommand{Channel: key}
			c.Targets[i].Variant, filled = t, true
		}
	}
	return filled
}

// fillEdge gives the tags of c that take a command by name the channels of their
// commands. A tag with no command stays so, since it works without one.
func (f channelFiller) fillEdge(c *EdgeConfig) bool {
	if c.Device == nil {
		return false
	}
	stored, used, filled := f.devices[*c.Device].Edge, make(set.Set[channel.Key]), false
	for _, t := range c.Tags {
		if cmd, ok := t.Command.Variant.(ChannelEdgeCommand); ok && !t.Disabled {
			used.Add(cmd.Channel)
		}
	}
	for i := range c.Tags {
		t := &c.Tags[i]
		if _, ok := t.Command.Variant.(CreateEdgeCommand); !ok {
			continue
		}
		var key channel.Key
		ch := stored[tagPath(c.Group, c.EdgeNode, "", t.Name)]
		if f.Take(&key, ch, tagTypes(t.TagType), t.Disabled, used) {
			t.Command.Variant, filled = ChannelEdgeCommand{Channel: key}, true
		}
	}
	return filled
}

// fillTargets gives the staged plain targets of a write config of the device with key
// dev their command channels, which targets can share.
func (f channelFiller) fillTargets(dev *broker.Key, targets []v3.InlineTarget) {
	if dev == nil {
		return
	}
	stored := f.devices[*dev].Write
	for i := range targets {
		t := &targets[i]
		f.Take(
			&t.Channel.Channel,
			stored[t.Topic],
			codec.ChannelTypes(),
			t.Disabled,
			make(set.Set[channel.Key]),
		)
	}
}
