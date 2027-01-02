// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read

import (
	"context"
	"slices"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/codec"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// SlotRead is a Read with what a deploy needs to make its channels.
type SlotRead struct {
	Read
	// Keys is Path with the key of each list entry in place of its position.
	Keys []string
	// Prefix starts the name of each channel that the deploy makes for the read.
	Prefix string
	// Disabled is whether the task skips the read.
	Disabled bool
}

// Slots returns the slot of each binding of reads, and after it the slot of its raw
// readings when it saves them. It leaves out a binding of a field that its ICD, read
// through snap, does not hold.
func (r Resolver) Slots(
	ctx context.Context,
	snap gorp.Snapshot,
	reads []SlotRead,
) ([]config.Slot, error) {
	n := namedBy(lo.Map(reads, func(rd SlotRead, _ int) Read { return rd.Read }), nil)
	icds, err := r.holdICDs(ctx, snap, n.icds, nil)
	if err != nil {
		return nil, err
	}
	var channels map[channel.Key]icdv0.Channel
	if len(n.channels) > 0 {
		if channels, err = r.channels(ctx, snap, lo.Uniq(n.channels)); err != nil {
			return nil, err
		}
	}
	var slots []config.Slot
	for _, rd := range reads {
		if ic, ok := icds[rd.ICD]; ok {
			slots = append(slots, rd.slots(ic, channels)...)
		}
	}
	return slots, nil
}

// boundField is a binding of a read whose field its message holds.
type boundField struct {
	field
	binding icd.ReadBinding
	// at is the position of the binding in its message.
	at int
}

// accepts returns the data types of the channels that b can write.
func (b boundField) accepts() []telem.DataType {
	check := b.check
	if b.binding.Scale != nil {
		check = b.checkScaled
	}
	return lo.Filter(codec.ChannelTypes(), func(dt telem.DataType, _ int) bool {
		return check(dt, "") == nil
	})
}

// bindingsOf returns the bindings of rm whose fields msg holds, in order.
func bindingsOf(msg icd.Message, rm icd.ReadMessage) []boundField {
	fields := fieldsOf(msg.Payload)
	return lo.FilterMap(rm.Bindings, func(b icd.ReadBinding, j int) (boundField, bool) {
		f, ok := fields[b.Field]
		return boundField{field: f, binding: b, at: j}, ok
	})
}

// slots returns the slots of rd, a read of ic. channels holds the channels that the
// bindings hold.
func (rd SlotRead) slots(
	ic icd.ICD,
	channels map[channel.Key]icdv0.Channel,
) []config.Slot {
	// messages takes the keys of the new channels, one call of Set after another.
	messages := slices.Clone(rd.Messages)
	dropped := make(set.Set[position])
	bound := make([][]boundField, len(messages))
	for i, rm := range messages {
		messages[i].Bindings = slices.Clone(rm.Bindings)
		if msg, ok := ic.Message(rm.Message); ok {
			bound[i] = bindingsOf(msg, rm)
		}
	}
	var slots []config.Slot
	for i, rm := range messages {
		msg, ok := ic.Message(rm.Message)
		if !ok {
			continue
		}
		clashes := namesBut(bound, i)
		virtual := !stores(rm, bound[i], channels)
		for _, b := range bound[i] {
			s := rd.slot(i, b, msg)
			s.Virtual = virtual
			s.Exclusive = !rd.VirtualShared || !channels[b.binding.Channel].Virtual
			s.Name, s.Default = b.binding.Name, rd.Prefix+"_"
			name := channel.EscapeName(b.name)
			if kind := kindOf(msg); kind != "" && clashes.Contains(name) {
				s.Default += channel.EscapeName(kind) + "_"
			}
			s.Default += name
			s.Set = func(key channel.Key) ([]string, any) {
				messages[i].Bindings[b.at].Channel = key
				return rd.messagesPath(), messages
			}
			s.Drop = func() ([]string, any) {
				dropped.Add(position{message: i, binding: b.at})
				if left := without(rd.Messages, dropped); len(left) > 0 {
					return rd.messagesPath(), left
				}
				return rd.messagesPath(), nil
			}
			slots = append(slots, s)
			if b.binding.Raw == nil {
				continue
			}
			raw := s.Raw(b.binding.Raw.Channel)
			raw.Set = func(key channel.Key) ([]string, any) {
				saved := *b.binding.Raw
				saved.Channel = key
				messages[i].Bindings[b.at].Raw = &saved
				return rd.messagesPath(), messages
			}
			slots = append(slots, raw)
		}
	}
	return slots
}

// position is the place of a binding in the messages of a read.
type position struct{ message, binding int }

// without returns messages without the bindings in dropped, and without the messages
// that have no binding left. A deploy refuses a message that reads no field, so such a
// message leaves even when it holds fields that a person switched off.
func without(messages []icd.ReadMessage, dropped set.Set[position]) []icd.ReadMessage {
	return lo.FilterMap(
		messages,
		func(m icd.ReadMessage, i int) (icd.ReadMessage, bool) {
			m.Bindings = lo.Filter(m.Bindings, func(_ icd.ReadBinding, j int) bool {
				return !dropped.Contains(position{message: i, binding: j})
			})
			return m, len(m.Bindings) > 0
		},
	)
}

// slot returns the slot of b, a binding of message i, with what b and its field alone
// decide.
func (rd SlotRead) slot(i int, b boundField, msg icd.Message) config.Slot {
	accepts, dataType := b.accepts(), codec.DefaultType(b.kind, b.scaled)
	if len(accepts) == 0 {
		// The check of the deploy refuses a scale that the field cannot take.
		b.binding.Scale = nil
		accepts = b.accepts()
	}
	if b.binding.Scale != nil {
		accepts, dataType = config.FloatTypes(), telem.Float64T
	}
	if dt := b.binding.DataType; dt != nil && slices.Contains(accepts, *dt) {
		dataType = *dt
	}
	entry := "field " + b.name + " of message " + msg.Name
	if rd.Name != "" {
		entry += " (" + rd.Name + ")"
	}
	return config.Slot{
		Path:         bindingIn(rd.Keys, i, b.at, "channel"),
		Position:     bindingIn(rd.Path, i, b.at, "channel"),
		NamePosition: bindingIn(rd.Path, i, b.at, "name"),
		Channel:      b.binding.Channel,
		DataType:     dataType,
		Accepts:      accepts,
		Entry:        entry,
		Disabled:     rd.Disabled,
		Scale:        b.binding.Scale,
		Unit:         b.unit,
	}
}

// Slots returns the slot of t, and after it the slot of its raw readings when it saves
// them. s holds what the caller knows of the first one: its name, its data type, its
// entry, and whether it is disabled. keys is the Path of t with the key of each list
// entry in place of its position, and takes is as in Checker.Tag.
func (t Tag) Slots(
	s config.Slot,
	keys []string,
	takes func(telem.DataType) bool,
) []config.Slot {
	s.Path = slices.Concat(keys, []string{"channel"})
	s.Position = slices.Concat(t.Path, []string{"channel"})
	s.Channel = t.Channel
	s.Virtual = s.DataType.IsVariable()
	s.Accepts = lo.Filter(codec.ChannelTypes(), func(dt telem.DataType, _ int) bool {
		return takes(dt)
	})
	s.Scale = t.Scale
	s = s.Input()
	if t.Raw == nil {
		return []config.Slot{s}
	}
	return []config.Slot{s, s.Raw(t.Raw.Channel)}
}

// messagesPath returns the path of the messages of rd in its config.
func (rd SlotRead) messagesPath() []string {
	return append(slices.Clone(rd.Keys), "messages")
}

// bindingIn returns the path of field of binding j of message i under base.
func bindingIn(base []string, i, j int, field string) []string {
	return append(
		slices.Clone(base),
		"messages", strconv.Itoa(i), "bindings", strconv.Itoa(j), field,
	)
}

// namesBut returns the escaped name of each field in bound but those of message i.
func namesBut(bound [][]boundField, i int) set.Set[string] {
	names := make(set.Set[string])
	for j, fields := range bound {
		if j == i {
			continue
		}
		for _, f := range fields {
			names.Add(channel.EscapeName(f.name))
		}
	}
	return names
}

// stores returns whether a new channel of rm stores its samples: rm has a time, a field
// of it already has a stored channel, or it has a new field whose samples have a fixed
// size.
func stores(
	rm icd.ReadMessage,
	bound []boundField,
	channels map[channel.Key]icdv0.Channel,
) bool {
	return rm.Time != nil || slices.ContainsFunc(bound, func(b boundField) bool {
		if ch, ok := channels[b.binding.Channel]; ok {
			return !ch.Virtual
		}
		return b.binding.Scale != nil ||
			!codec.DefaultType(b.kind, b.scaled).IsVariable()
	})
}

// kindOf returns what tells msg from the other messages of its ICD: the name of the
// field that only a JSON message of its kind holds, the name of a text or a binary
// message, or nothing.
func kindOf(msg icd.Message) string {
	p, ok := msg.Payload.Variant.(icd.JSONPayload)
	if !ok {
		return msg.Name
	}
	if p.Match == nil {
		return ""
	}
	present, ok := p.Match.Variant.(icd.PresentJSONMatch)
	if !ok {
		return ""
	}
	return icdv0.FieldName(make(set.Set[string]), "", present.Pointer)
}
