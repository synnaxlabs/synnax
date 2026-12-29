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
	"strconv"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd/codec"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/sparkplug"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// slotBroker returns the broker with key, which names the channels that a deploy makes.
func (s *Service) slotBroker(
	ctx context.Context,
	snap gorp.Snapshot,
	key *broker.Key,
) (broker.Broker, error) {
	if key == nil {
		return broker.Broker{}, validate.PathedError(
			errors.Wrap(validate.ErrValidation, "choose a broker"), "device",
		)
	}
	var b broker.Broker
	if err := s.Brokers.NewRetrieve().
		Where(broker.MatchKeys(*key)).
		Entry(&b).
		Exec(ctx, snap); err != nil {
		return broker.Broker{}, err
	}
	return b, nil
}

// readSlots returns the channel of each field that a plain entry of cfg reads, and the
// channel of each Sparkplug B entry.
func (s *Service) readSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
	reads read.Resolver,
) ([]config.Slot, error) {
	b, err := s.slotBroker(ctx, snap, cfg.Device)
	if err != nil {
		return nil, err
	}
	var slots []config.Slot
	for i, e := range cfg.Entries {
		switch entry := e.Variant.(type) {
		case PlainReadEntry:
			prefix := channel.EscapeName(b.Name) + "_" + channel.EscapeName(entry.Topic)
			ofEntry, err := reads.Slots(ctx, snap, []read.SlotRead{{
				Read:     readOf(i, entry),
				Keys:     []string{"entries", entry.Key},
				Prefix:   prefix,
				Disabled: entry.Disabled,
			}})
			if err != nil {
				return nil, err
			}
			slots = append(slots, ofEntry...)
		case SparkplugReadEntry:
			slots = append(slots, tagOf(i, entry).Slots(
				config.Slot{
					Name:     tagName(b.Name, entry),
					DataType: entry.DataType,
					Entry:    "tag " + entry.Tag,
					Disabled: entry.Disabled,
				},
				[]string{"entries", entry.Key},
				takesTags,
			)...)
		}
	}
	return slots, nil
}

// writeSlots returns the command channel of each field that a plain target of cfg
// sends,
// and the command channel of each Sparkplug B target.
func (s *Service) writeSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *WriteConfig,
) ([]config.Slot, error) {
	b, err := s.slotBroker(ctx, snap, cfg.Device)
	if err != nil {
		return nil, err
	}
	var slots []config.Slot
	for i, tg := range cfg.Targets {
		switch t := tg.Variant.(type) {
		case PlainWriteTarget:
			prefix := channel.EscapeName(b.Name) + "_" + channel.EscapeName(t.Topic)
			ofTarget, err := s.writes.writes.Slots(ctx, snap, []write.SlotWrite{{
				Write:    writeOf(i, t),
				Keys:     []string{"targets", t.Key, "message"},
				Prefix:   prefix,
				Disabled: t.Disabled,
			}})
			if err != nil {
				return nil, err
			}
			slots = append(slots, ofTarget...)
		case SparkplugWriteTarget:
			slots = append(slots, commandSlot(i, t, b.Name))
		}
	}
	return slots, nil
}

// commandSlot returns the slot of the command channel of t, the target at i of a config
// on the broker with the given name.
func commandSlot(i int, t SparkplugWriteTarget, brokerName string) config.Slot {
	name := levelsName(brokerName, t.Group, t.EdgeNode, t.Device, t.Tag) + "_cmd"
	if create, ok := t.Command.Variant.(CreateWriteCommand); ok && create.Name != "" {
		name = create.Name
	}
	key, _ := commandChannel(t)
	path := []string{"targets", t.Key, "command"}
	tagType := sparkplugTypes[t.TagType]
	accepts := lo.Filter(codec.ChannelTypes(), func(dt telem.DataType, _ int) bool {
		return sparkplug.Compatible(dt, tagType)
	})
	dataType := channelTypes[t.TagType]
	return config.Slot{
		Name:     name,
		Path:     path,
		Position: []string{"targets", strconv.Itoa(i), "command"},
		Channel:  key,
		DataType: dataType,
		Accepts:  accepts,
		Virtual:  dataType.IsVariable(),
		Entry:    "tag " + t.Tag,
		Disabled: t.Disabled,
		Set: func(key channel.Key) ([]string, any) {
			return path, WriteCommand{Variant: ChannelWriteCommand{Channel: key}}
		},
	}
}

// channelTypes maps the data type of a tag to the data type of a new channel for it.
var channelTypes = map[SparkplugDataType]telem.DataType{
	SparkplugDataTypeInt8:     telem.Int8T,
	SparkplugDataTypeInt16:    telem.Int16T,
	SparkplugDataTypeInt32:    telem.Int32T,
	SparkplugDataTypeInt64:    telem.Int64T,
	SparkplugDataTypeUint8:    telem.Uint8T,
	SparkplugDataTypeUint16:   telem.Uint16T,
	SparkplugDataTypeUint32:   telem.Uint32T,
	SparkplugDataTypeUint64:   telem.Uint64T,
	SparkplugDataTypeFloat:    telem.Float32T,
	SparkplugDataTypeDouble:   telem.Float64T,
	SparkplugDataTypeBoolean:  telem.Uint8T,
	SparkplugDataTypeString:   telem.StringT,
	SparkplugDataTypeDateTime: telem.TimestampT,
}

// tagName returns the name of the channel that a deploy makes for e, a tag on the
// broker with the given name.
func tagName(brokerName string, e SparkplugReadEntry) string {
	if e.Name != "" {
		return e.Name
	}
	return levelsName(brokerName, e.Group, e.EdgeNode, e.Device, e.Tag)
}

// levelsName joins the names of a broker and of the levels of a tag. device is empty
// for
// a tag of the edge node.
func levelsName(brokerName, group, edgeNode, device, tag string) string {
	levels := []string{brokerName, group, edgeNode, device, tag}
	return channel.EscapeName(strings.Join(lo.Compact(levels), "_"))
}
