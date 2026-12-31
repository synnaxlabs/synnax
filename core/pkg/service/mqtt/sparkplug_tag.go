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
	"iter"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/sparkplug"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// tagScope is an edge node, or one device of it when device is not empty.
type tagScope struct {
	node   sparkplug.NodeID
	device string
}

func (s tagScope) String() string {
	if s.device == "" {
		return "edge node " + s.node.String()
	}
	return "device " + s.node.String() + "/" + s.device
}

// holds reports whether the tag id belongs to s. An edge node holds the tags of its
// devices.
func (s tagScope) holds(id tagID) bool {
	return id.node == s.node && (s.device == "" || id.device == s.device)
}

func (s tagScope) validate() error {
	if err := s.node.Validate(); err != nil {
		return err
	}
	if s.device == "" {
		return nil
	}
	return sparkplug.ValidateID("device", s.device)
}

// tagID identifies one Sparkplug B tag on a broker.
type tagID struct {
	tagScope
	name string
}

func (t tagID) String() string {
	id := t.node.String()
	if t.device != "" {
		id += "/" + t.device
	}
	return "tag " + id + "/" + t.name
}

func (t tagID) validate() error {
	if err := t.tagScope.validate(); err != nil {
		return err
	}
	// A tag name is not a topic level, so it can hold a slash.
	if t.name == "" {
		return validate.Errorf("the tag name is empty")
	}
	return nil
}

// readTag is one Sparkplug B read entry, ready to convert values into samples.
type readTag struct {
	tagID
	channel channel.Key
	// virtual is true when the Core does not store channel.
	virtual  bool
	dataType telem.DataType
	// converter scales the values of the tag. It is nil for a tag with no scale.
	converter *scale.Converter
	// raw takes the values before the scale. It is nil for a tag that does not save
	// them.
	raw *rawReadings
}

// rawReadings is the channel that takes the raw readings of a tag.
type rawReadings struct {
	channel channel.Key
	// virtual is true when the Core does not store channel.
	virtual  bool
	dataType telem.DataType
}

// newReadTag validates entry, which bound binds.
func newReadTag(entry SparkplugReadEntry, bound read.BoundTag) (readTag, error) {
	t := readTag{
		node:      sparkplug.NodeID{Group: entry.Group, EdgeNode: entry.EdgeNode},
		device:    entry.Device,
		name:      entry.Tag,
		channel:   entry.Channel,
		virtual:   bound.Channel.Virtual,
		dataType:  bound.Channel.DataType,
		converter: bound.Converter,
	}
	if bound.Raw != nil {
		t.raw = &rawReadings{
			channel:  entry.Raw.Channel,
			virtual:  bound.Raw.Virtual,
			dataType: bound.Raw.DataType,
		}
	}
	if err := t.validate(); err != nil {
		return readTag{}, err
	}
	return t, nil
}

// appendSample appends v, a value of the tag, to dst, an empty buffer, as one sample of
// its channel.
func (t readTag) appendSample(dst []byte, v sparkplug.Value) ([]byte, error) {
	if t.converter == nil {
		return sparkplug.AppendSample(dst, t.dataType, v)
	}
	reading, err := sparkplug.AppendSample(dst, telem.Float64T, v)
	if err != nil {
		return nil, err
	}
	return t.converter.Convert(reading), nil
}

// timed returns the channels of the tag that share its times: its own channel, and the
// channel of its raw readings when the Core stores it.
func (t readTag) timed() channel.Keys {
	if t.raw == nil || t.raw.virtual {
		return channel.Keys{t.channel}
	}
	return channel.Keys{t.channel, t.raw.channel}
}

// timeKey returns the channel whose stored samples hold the times of the tag: its own
// channel, or zero for a virtual channel, which has no time.
func (t readTag) timeKey() channel.Key {
	if t.virtual {
		return 0
	}
	return t.channel
}

// takesTags reports whether a channel of type dt can take the values of a tag of some
// data type.
func takesTags(dt telem.DataType) bool {
	for t := sparkplug.Int8; t.Supported(); t++ {
		if sparkplug.Compatible(dt, t) {
			return true
		}
	}
	return false
}

// sparkplugTypes maps the config form of a Sparkplug B data type to its wire form.
var sparkplugTypes = map[SparkplugDataType]sparkplug.DataType{
	SparkplugDataTypeInt8:     sparkplug.Int8,
	SparkplugDataTypeInt16:    sparkplug.Int16,
	SparkplugDataTypeInt32:    sparkplug.Int32,
	SparkplugDataTypeInt64:    sparkplug.Int64,
	SparkplugDataTypeUint8:    sparkplug.UInt8,
	SparkplugDataTypeUint16:   sparkplug.UInt16,
	SparkplugDataTypeUint32:   sparkplug.UInt32,
	SparkplugDataTypeUint64:   sparkplug.UInt64,
	SparkplugDataTypeFloat:    sparkplug.Float,
	SparkplugDataTypeDouble:   sparkplug.Double,
	SparkplugDataTypeBoolean:  sparkplug.Boolean,
	SparkplugDataTypeString:   sparkplug.String,
	SparkplugDataTypeDateTime: sparkplug.DateTime,
}

// commandTarget is one Sparkplug B write target: it sends the samples of a command
// channel as commands for one tag.
type commandTarget struct {
	tagID
	sparkplugType sparkplug.DataType
	channel       channel.Key
}

var _ target = commandTarget{}

// commandChannel returns the command channel of t, or false when t has none.
func commandChannel(t SparkplugWriteTarget) (channel.Key, bool) {
	c, ok := t.Command.Variant.(ChannelWriteCommand)
	return c.Channel, ok
}

// newCommandTarget validates cfg against ch, its command channel.
func newCommandTarget(
	cfg SparkplugWriteTarget,
	ch icdv0.Channel,
) (commandTarget, error) {
	t := commandTarget{
		node:   sparkplug.NodeID{Group: cfg.Group, EdgeNode: cfg.EdgeNode},
		device: cfg.Device,
		name:   cfg.Tag,
	}
	t.channel, _ = commandChannel(cfg)
	if err := t.validate(); err != nil {
		return commandTarget{}, err
	}
	var ok bool
	if t.sparkplugType, ok = sparkplugTypes[cfg.TagType]; !ok {
		return commandTarget{}, errors.Wrapf(
			validate.ErrValidation,
			"%s: unknown Sparkplug B data type %s", t, cfg.TagType,
		)
	}
	if !sparkplug.Compatible(ch.DataType, t.sparkplugType) {
		return commandTarget{}, errors.Wrapf(
			validate.ErrValidation,
			"%s: channel %s of type %s cannot be sent as %s",
			t, ch.Name, ch.DataType, t.sparkplugType,
		)
	}
	return t, nil
}

// publications implements target.
func (t commandTarget) publications(
	fr framer.Frame,
	skips *driver.Skips,
) iter.Seq[publication] {
	return func(yield func(publication) bool) {
		for key, series := range fr.Entries() {
			if key != t.channel {
				continue
			}
			for i := range int(series.Len()) {
				skips.Read()
				pub, err := t.publication(series, i)
				if err != nil {
					skip(skips, t, err)
					continue
				}
				if !yield(pub) {
					return
				}
			}
		}
	}
}

// reset implements target.
func (commandTarget) reset() {}

// publication returns the command for sample i of series. Sparkplug B sends every
// command at quality of service 0 and not retained.
func (t commandTarget) publication(series telem.Series, i int) (publication, error) {
	v, err := sparkplug.ValueAt(series, i)
	if err != nil {
		return publication{}, err
	}
	pub, err := sparkplug.EncodeCommand(
		t.node,
		t.device,
		sparkplug.Metric{Name: t.name, DataType: t.sparkplugType, Value: v},
		telem.Now(),
	)
	if err != nil {
		return publication{}, err
	}
	return publication{
		topic:    pub.Topic,
		payload:  pub.Payload,
		qos:      pub.QoS,
		retained: pub.Retained,
	}, nil
}
