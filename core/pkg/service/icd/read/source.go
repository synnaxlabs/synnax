// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read

import (
	"bytes"
	"math"
	"slices"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/codec"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Group is the channels of a read that a document writes or drops together: the stored
// channels that the same multiplexor values select, the stored channels of one field
// that skips its invalid values, or one virtual channel.
type Group struct {
	// Read is the position of the read message of the group in the messages of its
	// Read.
	Read int
	// Message is the name of the ICD message of the read.
	Message string
	// Virtual is true when the group is one virtual channel, which has no time.
	Virtual bool
	// Stamped is true when the time field of the read gives the timestamps of the
	// group. Else they are the arrival time of each document.
	Stamped bool
	// Channels are the data channels of the group, in binding order. The channel of
	// the raw readings of a binding follows its own.
	Channels channel.Keys
	// DataTypes holds the data type of each channel.
	DataTypes []telem.DataType
}

// TimeKey returns the channel that stands for the time of the group: the first of
// Channels, or zero for a virtual group. Each of Channels can hold stored samples that
// the others lack.
func (g Group) TimeKey() channel.Key {
	if g.Virtual {
		return 0
	}
	return g.Channels[0]
}

// Sample is the samples that one payload gives a group.
type Sample struct {
	// Group is the position of the group in Groups.
	Group int
	// Stamp is the timestamp of the field that times the group, or zero when the group
	// is not stamped.
	Stamp telem.TimeStamp
	// Data holds one sample for each channel of the group.
	Data [][]byte
}

// Source decodes the payloads of one source, such as an MQTT topic, as reads of ICD
// messages of one format. A field that does not decode drops only its group and each
// group that it times, and the other groups of the payload still write. Source is not
// safe for concurrent use.
type Source struct {
	format  payload.Format
	decoder decoder
	groups  []group
	reads   []sourceRead
	// samples holds, for each read, the sample of each binding in the last payload.
	samples [][][]byte
	// last is the read of the last payload, whose samples the next Decode clears, or -1
	// before the first.
	last    int
	dropped []bool
	out     []Sample
}

// decoder decodes payloads that each belong to one of several messages into samples, as
// codec.JSON does.
type decoder interface {
	Decode(
		data []byte,
		samples [][][]byte,
	) (message int, ok bool, failures []codec.Failure, err error)
}

// text is a codec.Text decoder of payloads that each hold one line, with or without its
// line end. A line never fails as a whole.
type text struct{ codec *codec.Text }

func (t text) Decode(
	line []byte,
	samples [][][]byte,
) (int, bool, []codec.Failure, error) {
	line = bytes.TrimSuffix(line, []byte("\n"))
	message, ok, failures := t.codec.Decode(line, samples)
	return message, ok, failures, nil
}

type group struct {
	Group
	// selection selects each field of the group.
	selection selection
	// skips is the skip of the one field of the group, or nil for a group whose fields
	// report their invalid values.
	skips *skip
	// stamp is the position in the codec bindings of the field that times the group, or
	// -1.
	stamp int
	// bindings holds the position in the codec bindings of each channel of the group.
	bindings []int
	data     [][]byte
}

// skip is a field whose invalid values a read skips with no error.
type skip struct {
	// name is the name of the field.
	name string
	// missed is true once a payload held no valid value for the field.
	missed bool
	// valid is true once a payload held a valid value for the field.
	valid bool
	// unseen is the Unseen that describes the field, if any.
	unseen *Unseen
}

// miss records a payload with no valid value for the field.
func (s *skip) miss() {
	if !s.missed && s.unseen != nil {
		s.unseen.changed = true
	}
	s.missed = true
}

// hit records a valid value of the field.
func (s *skip) hit() {
	if !s.valid && s.unseen != nil {
		s.unseen.changed = true
	}
	s.valid = true
}

type sourceRead struct {
	// groups holds the position in Source.groups of the group of each codec binding, or
	// -1 for the binding of a time field that writes no channel.
	groups []int
	// converters holds the converter of each codec binding, or nil for a binding with
	// no scale.
	converters []*scale.Converter
	// dataTypes holds the data type that each codec binding decodes as.
	dataTypes []telem.DataType
	// first and end bound the positions in Source.groups of the groups of the read.
	first, end int
}

// newSource returns the Source of rd, a read of ic that passes Checker.Read. channels
// holds the channels of the bindings, enumerations the enumerations that the fields of
// ic link, and scaler the scales of the bindings. The fields of a message on stored
// channels make one group for each selection of multiplexor values, since a payload
// holds only the fields that its values select. A field that skips its invalid values
// makes a group of its own. The time field of a read times each of these groups. Each
// field on a virtual channel is a group of its own, with no time. A binding that saves
// its raw readings reads its field a second time, with no scale.
func newSource(
	rd Read,
	ic icd.ICD,
	channels map[channel.Key]icdv0.Channel,
	enumerations map[enumeration.Key]enumeration.Enumeration,
	scaler *scale.Scaler,
) (*Source, error) {
	s := &Source{
		reads:   make([]sourceRead, len(rd.Messages)),
		samples: make([][][]byte, len(rd.Messages)),
		last:    -1,
	}
	var messages codecMessages
	for r, rm := range rd.Messages {
		path := slices.Concat(rd.Path, []string{"messages", strconv.Itoa(r)})
		msg, ok := ic.Message(rm.Message)
		if !ok {
			panic(errors.Newf("read: message %s is not in ICD %s", rm.Message, ic.Name))
		}
		s.format = msg.Payload.Format()
		if len(rm.Bindings) == 0 {
			return nil, validate.PathedError(unbound(msg), path...)
		}
		bindings, err := s.add(r, rm, msg, channels, scaler)
		if err != nil {
			return nil, validate.PathedError(err, path...)
		}
		messages.add(msg, bindings, enumerations)
		s.samples[r] = make([][]byte, len(bindings))
	}
	most := 0
	for _, rd := range s.reads {
		most = max(most, rd.end-rd.first)
	}
	s.dropped = make([]bool, most)
	var err error
	if s.decoder, err = messages.decoder(s.format); err != nil {
		return nil, validate.PathedError(err, rd.Path...)
	}
	return s, nil
}

// codecMessages holds the messages of a read for the codec of their format.
type codecMessages struct {
	json   []codec.JSONMessage
	text   []codec.TextMessage
	binary []codec.BinaryMessage
}

// add adds msg with its bindings to the messages of its format.
func (m *codecMessages) add(
	msg icd.Message,
	bindings []codec.Binding,
	enumerations map[enumeration.Key]enumeration.Enumeration,
) {
	switch p := msg.Payload.Variant.(type) {
	case icd.JSONPayload:
		m.json = append(m.json, codec.JSONMessage{
			Name:         msg.Name,
			Payload:      p,
			Bindings:     bindings,
			Enumerations: enumerations,
		})
	case icd.TextPayload:
		m.text = append(m.text, codec.TextMessage{
			Name: msg.Name, Payload: p, Bindings: bindings,
		})
	case icd.BinaryPayload:
		m.binary = append(m.binary, codec.BinaryMessage{
			Name: msg.Name, Payload: p, Bindings: bindings,
		})
	default:
		panic(errors.Newf("read: unknown payload %T", p))
	}
}

// decoder returns the decoder of the messages of format.
func (m *codecMessages) decoder(format payload.Format) (decoder, error) {
	switch format {
	case payload.FormatJSON:
		j, err := codec.NewJSON(m.json)
		if err != nil {
			return nil, err
		}
		return j, nil
	case payload.FormatText:
		t, err := codec.NewText(m.text)
		if err != nil {
			return nil, err
		}
		return text{codec: t}, nil
	case payload.FormatBinary:
		b, err := codec.NewBinary(m.binary)
		if err != nil {
			return nil, err
		}
		return b, nil
	default:
		panic(errors.Newf("read: unknown payload format %s", format))
	}
}

// add groups the channels of the bindings of rm, read r of msg, and returns the codec
// binding of each, and one more for a time field that times a group but writes no
// channel. It returns a validation error at the path of a binding that has no channel
// for its values or its raw readings, or whose channel or scale does not exist.
func (s *Source) add(
	r int,
	rm icd.ReadMessage,
	msg icd.Message,
	channels map[channel.Key]icdv0.Channel,
	scaler *scale.Scaler,
) ([]codec.Binding, error) {
	rd := sourceRead{first: len(s.groups)}
	bindings := make([]codec.Binding, 0, len(rm.Bindings)+1)
	fields := fieldsOf(msg.Payload)
	// timeAt is the position of the first codec binding of the time field, or -1.
	timeAt := -1
	for i, b := range rm.Bindings {
		outputs, err := outputsOf(b, "field "+fields[b.Field].name, channels, scaler)
		if err != nil {
			return nil, validate.PathedError(err, "bindings", strconv.Itoa(i))
		}
		if timeAt < 0 && rm.Time != nil && *rm.Time == b.Field {
			timeAt = len(bindings)
		}
		// An invalid time drops each group that it times, so it is never skipped.
		var sk *skip
		if b.InvalidSkipped && (rm.Time == nil || *rm.Time != b.Field) {
			sk = &skip{name: fields[b.Field].name}
		}
		for _, o := range outputs {
			g := s.groupOf(rd.first, group{
				Read:      r,
				Message:   msg.Name,
				Virtual:   o.channel.Virtual,
				selection: selectionIn(msg.Payload, b.Field),
				skips:     sk,
				stamp:     -1,
			})
			grp := &s.groups[g]
			grp.Channels = append(grp.Channels, o.key)
			grp.DataTypes = append(grp.DataTypes, o.channel.DataType)
			grp.bindings = append(grp.bindings, len(bindings))
			rd.groups = append(rd.groups, g)
			rd.converters = append(rd.converters, o.converter)
			rd.dataTypes = append(rd.dataTypes, o.dataType)
			bindings = append(
				bindings, codec.Binding{Field: b.Field, DataType: o.dataType},
			)
		}
	}
	rd.end = len(s.groups)
	if rm.Time != nil {
		bindings = s.stampGroups(&rd, *rm.Time, timeAt, bindings)
	}
	for g := rd.first; g < rd.end; g++ {
		s.groups[g].data = make([][]byte, len(s.groups[g].bindings))
	}
	s.reads[r] = rd
	return bindings, nil
}

// output is a channel that a binding writes to.
type output struct {
	channel icdv0.Channel
	// dataType is the data type that the field decodes as.
	dataType telem.DataType
	// converter converts the decoded values, or is nil for values with no scale.
	converter *scale.Converter
	key       channel.Key
}

// outputsOf returns the outputs of b, a binding of the field that name names: the
// channel of its values, then the channel of its raw readings when it saves them. It
// returns a validation error at the path of the channel or scale that does not exist.
func outputsOf(
	b icd.ReadBinding,
	name string,
	channels map[channel.Key]icdv0.Channel,
	scaler *scale.Scaler,
) ([]output, error) {
	ch, err := boundChannel(b.Channel, name, channels)
	if err != nil {
		return nil, validate.PathedError(err, "channel")
	}
	values := output{key: b.Channel, channel: ch, dataType: ch.DataType}
	if b.Scale != nil {
		// A scaled field decodes as a float, whatever its channel holds.
		values.dataType = telem.Float64T
		values.converter, err = scaler.Converter(*b.Scale, ch.Name, ch.DataType)
		if err != nil {
			return nil, validate.PathedError(err, "scale")
		}
	}
	if b.Raw == nil {
		return []output{values}, nil
	}
	raw, err := rawChannel(*b.Raw, name, channels)
	if err != nil {
		return nil, validate.PathedError(err, "raw", "channel")
	}
	return []output{
		values,
		{key: b.Raw.Channel, channel: raw, dataType: raw.DataType},
	}, nil
}

// stampGroups makes the time field of rd time each stored group of rd. timeAt is the
// position in bindings of the first binding of the field, or -1 for none. It returns
// bindings, with a binding of the field added when a group needs one that is not there.
func (s *Source) stampGroups(
	rd *sourceRead,
	field icd.FieldKey,
	timeAt int,
	bindings []codec.Binding,
) []codec.Binding {
	for g := rd.first; g < rd.end; g++ {
		grp := &s.groups[g]
		if grp.Virtual {
			continue
		}
		if timeAt < 0 {
			timeAt = len(bindings)
			bindings = append(
				bindings,
				codec.Binding{Field: field, DataType: telem.TimestampT},
			)
			rd.groups = append(rd.groups, -1)
		}
		grp.Stamped, grp.stamp = true, timeAt
	}
	return bindings
}

// boundChannel returns the channel with key, which takes the values of the input that
// name names, or a validation error when key is zero or the channel does not exist.
func boundChannel(
	key channel.Key,
	name string,
	channels map[channel.Key]icdv0.Channel,
) (icdv0.Channel, error) {
	if key == 0 {
		return icdv0.Channel{}, validate.Errorf("%s has no channel", name)
	}
	ch, ok := channels[key]
	if !ok {
		return icdv0.Channel{}, validate.Errorf("channel %d does not exist", key)
	}
	return ch, nil
}

// groupOf returns the index of the group from first on that holds the stored channels
// of the selection and the skip of g. It adds g when there is none, or when g is
// virtual.
func (s *Source) groupOf(first int, g group) int {
	if !g.Virtual {
		if k := slices.IndexFunc(s.groups[first:], func(o group) bool {
			return !o.Virtual && o.skips == g.skips && o.selection.equal(g.selection)
		}); k >= 0 {
			return first + k
		}
	}
	s.groups = append(s.groups, g)
	return len(s.groups) - 1
}

// Groups returns the groups of every read, in read order and then binding order.
func (s *Source) Groups() []Group {
	return lo.Map(s.groups, func(g group, _ int) Group { return g.Group })
}

// Decode decodes data, one payload, as the read whose match rule it meets, and returns
// a sample for each group of that read whose fields all decode. ok is false when data
// meets no match rule. err is not nil when data does not decode as a whole, such as a
// document that is not JSON, meets two match rules, or holds a field that does not
// decode, which err names. samples can hold the other groups of the payload along with
// that err. A field that skips its invalid values drops its group with no err when it
// does not decode or decodes as NaN. samples is valid until the next Decode.
func (s *Source) Decode(data []byte) (samples []Sample, ok bool, err error) {
	if s.last >= 0 {
		for i := range s.samples[s.last] {
			s.samples[s.last][i] = s.samples[s.last][i][:0]
		}
	}
	r, ok, failures, err := s.decoder.Decode(data, s.samples)
	if err != nil || !ok {
		return nil, ok, err
	}
	s.last = r
	rd := &s.reads[r]
	dropped, err := s.drop(rd, failures)
	s.out = s.out[:0]
	for g := rd.first; g < rd.end; g++ {
		if dropped[g-rd.first] {
			continue
		}
		grp := &s.groups[g]
		if !grp.fill(rd, s.samples[r]) {
			continue
		}
		sample := Sample{Group: g, Data: grp.data}
		if grp.stamp >= 0 {
			sample.Stamp = telem.TimeStamp(
				telem.ByteOrder.Uint64(s.samples[r][grp.stamp]),
			)
		}
		s.out = append(s.out, sample)
	}
	return s.out, true, err
}

// drop returns whether failures drop each group of rd, in group order, and the error of
// the first failure of a field that does not skip its invalid values. The result is
// valid until the next drop.
func (s *Source) drop(
	rd *sourceRead,
	failures []codec.Failure,
) (dropped []bool, err error) {
	dropped = s.dropped[:rd.end-rd.first]
	clear(dropped)
	for _, f := range failures {
		if g := rd.groups[f.Binding]; g >= 0 {
			dropped[g-rd.first] = true
			if sk := s.groups[g].skips; sk != nil {
				sk.miss()
				continue
			}
		}
		if err == nil {
			err = f.Err
		}
		for g := rd.first; g < rd.end; g++ {
			if s.groups[g].stamp == f.Binding {
				dropped[g-rd.first] = true
			}
		}
	}
	return dropped, err
}

// fill sets the data of g, a group of rd, from samples, which holds the sample of each
// codec binding, and converts the samples that have a scale in place. It returns false
// when g does not write: a binary payload holds no sample for a field that its
// multiplexors do not select, and a skipping field can hold NaN.
func (g *group) fill(rd *sourceRead, samples [][]byte) bool {
	for j, b := range g.bindings {
		data := samples[b]
		if len(data) == 0 {
			return false
		}
		if g.skips != nil && isNaN(rd.dataTypes[b], data) {
			g.skips.miss()
			return false
		}
		if converter := rd.converters[b]; converter != nil {
			data = converter.Convert(data)
			samples[b] = data
		}
		g.data[j] = data
	}
	if g.skips != nil {
		g.skips.hit()
	}
	return true
}

// isNaN reports whether data, one sample of the data type dt, is a float NaN.
func isNaN(dt telem.DataType, data []byte) bool {
	if dt == telem.Float64T {
		return math.IsNaN(math.Float64frombits(telem.ByteOrder.Uint64(data)))
	}
	return dt == telem.Float32T && math.IsNaN(
		float64(math.Float32frombits(telem.ByteOrder.Uint32(data))),
	)
}
