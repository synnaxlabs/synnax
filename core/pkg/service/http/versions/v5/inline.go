// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5

import (
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"math"
	"slices"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	servicechannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v0"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	icdv1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	xjson "github.com/synnaxlabs/x/json"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// ResolvedRead is what ResolveReadConfig makes beside the config that it changes.
type ResolvedRead struct {
	// ICD holds the staged fields.
	ICD icdv1.ICD
	// Further holds one config for each further time of an endpoint. The first holds
	// the second time of each endpoint that has one, the next holds the third, and so
	// on. Each has the settings of the changed config, no key, and only those
	// endpoints.
	Further []ReadConfig
}

// ResolveReadConfig moves the staged requests and fields of cfg into a new ICD named
// name. Each staged endpoint gets a request message, named after its method and path,
// as liftRequest makes it, and a JSON reply message named after the request with
// " response". The request goes before its reply in the ICD. Each endpoint sends its
// request and reads its reply. ResolveReadConfig returns the ICD, which the caller must
// create, and false when cfg holds no inline fields. A field takes the kind of its
// channel, read through snap with channels. A field binds no channel when it is
// disabled, when its channel does not exist, or when an earlier field writes that
// channel. A field that writes an index channel becomes the time field of the fields on
// the data channels of that index, and then binds no channel. The other fields take the
// time of arrival. If the channel of the index field of the endpoint does not exist,
// that field gives the time of each field whose index channel no field writes, and it
// binds no channel beside another enabled field. A read has one time, so cfg keeps the
// fields of one, and the configs in Further take the fields of the others, in the order
// that config.SplitTimes gives. A field that writes an index channel takes no fill
// value. Any other fill value becomes the default of its field, and an optional float
// field with no fill value takes the default NaN. A number or boolean field with enum
// values then gets states through intern, as icdv1.InternStates gives them. An endpoint
// whose staged fields are all disabled becomes disabled, but not one whose fields only
// lose their channels. note receives the path and each change. ResolveReadConfig
// returns an error when a staged endpoint is not an endpoint of cfg.
func ResolveReadConfig(
	ctx context.Context,
	snap gorp.Snapshot,
	channels icdv0.Channels,
	name string,
	cfg *ReadConfig,
	intern icdv1.Intern,
	note func(path, change string),
) (ResolvedRead, bool, error) {
	if cfg.Inline == nil {
		return ResolvedRead{}, false, nil
	}
	staged := cfg.Inline.Endpoints
	found, err := channels.Of(
		ctx,
		snap,
		lo.FlatMap(staged, func(e InlineEndpoint, _ int) []icdv0.InlineField {
			return lo.Map(e.Fields, toInline)
		}),
	)
	if err != nil {
		return ResolvedRead{}, false, err
	}
	l := newReadLift(cfg, found, name, note)
	for i, e := range staged {
		if err := l.lift(ctx, i, e); err != nil {
			return ResolvedRead{}, false, err
		}
	}
	ic, err := icdv1.MigrateICD(ctx, l.replies)
	if err != nil {
		return ResolvedRead{}, false, err
	}
	liftFills(ic, l.replies, staged, l.inline, l.paths, l.timed, note)
	if err := icdv1.InternStates(
		ctx,
		&ic,
		l.replies,
		l.paths,
		intern,
		note,
	); err != nil {
		return ResolvedRead{}, false, err
	}
	replies := ic.Messages
	ic.Messages = make([]icdv1.Message, 0, 2*len(replies))
	for i, reply := range replies {
		ic.Messages = append(ic.Messages, l.requests[i], reply)
	}
	cfg.Inline = nil
	return ResolvedRead{
		ICD: ic,
		Further: lo.Map(l.further, func(eps []ReadEndpoint, _ int) ReadConfig {
			next := *cfg
			next.Key, next.Endpoints = uuid.Nil(), eps
			return next
		}),
	}, true, nil
}

// readLift lifts the staged endpoints of cfg for ResolveReadConfig.
type readLift struct {
	cfg   *ReadConfig
	found map[channel.Key]icdv0.Channel
	note  func(path, change string)
	// replies holds the reply message of each staged endpoint.
	replies icdv0.ICD
	// requests, paths, timed, and inline hold the request message, the path, the keys
	// of the fields that can give a time, and the fields of each staged endpoint.
	requests []icdv1.Message
	paths    []string
	timed    []set.Set[string]
	inline   [][]icdv0.InlineField
	// names holds the message names, and texts the texts of liftRequest.
	names set.Set[string]
	texts map[string]string
	// claimed holds the field that writes each channel.
	claimed map[channel.Key]string
	// further holds the endpoints of each config of ResolvedRead.Further.
	further [][]ReadEndpoint
}

// newReadLift returns the readLift of cfg, whose replies are the messages of a new ICD
// named name.
func newReadLift(
	cfg *ReadConfig,
	found map[channel.Key]icdv0.Channel,
	name string,
	note func(path, change string),
) *readLift {
	n := len(cfg.Inline.Endpoints)
	return &readLift{
		cfg:   cfg,
		found: found,
		note:  note,
		replies: icdv0.ICD{
			Key:      uuid.New(),
			Name:     name,
			Messages: make([]icdv0.Message, n),
		},
		requests: make([]icdv1.Message, n),
		paths:    make([]string, n),
		timed:    make([]set.Set[string], n),
		inline:   make([][]icdv0.InlineField, n),
		names:    make(set.Set[string]),
		texts:    make(map[string]string),
		claimed:  make(map[channel.Key]string),
	}
}

// lift lifts e, staged endpoint i, into its endpoint of the config.
func (l *readLift) lift(ctx context.Context, i int, e InlineEndpoint) error {
	at, err := stagedIndex(l.cfg.Endpoints, e.Key, func(ep ReadEndpoint) string {
		return ep.Key
	})
	if err != nil {
		return err
	}
	ep := &l.cfg.Endpoints[at]
	l.paths[i] = "endpoints." + strconv.Itoa(at)
	fields, index, times := readFields(e, l.found, l.claimed, l.paths[i], l.note)
	l.timed[i] = times
	l.inline[i] = fields
	msg, read, off := icdv0.LiftMessage(fields, index, l.found, l.paths[i], l.note)
	r := stagedRequest{
		method:      e.Method,
		path:        e.Path,
		headers:     e.Headers,
		queryParams: e.QueryParams,
		body:        e.Body,
	}
	if err = r.prepareRead(l.paths[i], l.note); err != nil {
		return err
	}
	requestName := icdv0.UniqueName(l.names, r.requestName())
	msg.Name = icdv0.UniqueName(l.names, r.requestName()+" response")
	l.replies.Messages[i] = msg
	var request icdv1.WriteMessage
	l.requests[i], request = liftRequest(
		r,
		msg.Key,
		requestName,
		l.paths[i],
		l.texts,
		l.note,
	)
	ep.Request = &request
	ep.ICD = new(l.replies.Key)
	return l.split(ctx, i, ep, read, off, index, e)
}

// split sets the messages of ep, the lift of e, staged endpoint i, to the first time of
// read, whose index field is index, and adds the other times to further. off holds the
// bindings of the disabled fields of e.
func (l *readLift) split(
	ctx context.Context,
	i int,
	ep *ReadEndpoint,
	read icdv0.ReadMessage,
	off []icdv0.ReadBinding,
	index string,
	e InlineEndpoint,
) error {
	path := l.paths[i]
	reads, err := splitTimes(ctx, read, off, l.found)
	if err != nil {
		return err
	}
	if read.Index != nil && reads[0].Time == nil {
		l.note(path+".index", "field "+index+" gives no time, because no other "+
			"field writes a channel on its index channel")
	}
	for _, rm := range reads {
		l.noteNewTimes(path, l.replies.Messages[i], read, rm)
	}
	ep.Messages = reads[:1]
	if !ep.Disabled && len(e.Fields) > 0 &&
		lo.EveryBy(e.Fields, func(f ReadField) bool { return f.Disabled }) {
		ep.Disabled = true
		l.note(path, "was disabled, because each of its fields is disabled")
	}
	for j, read := range reads[1:] {
		if j == len(l.further) {
			l.further = append(l.further, nil)
		}
		next := *ep
		next.Messages = []icdv1.ReadMessage{read}
		l.further[j] = append(l.further[j], next)
	}
	return nil
}

// noteNewTimes notes each disabled field of rm, a part of read, the read of msg at
// path, that takes the time of the time field of rm when it is enabled, where the
// Driver gave its time before.
func (l *readLift) noteNewTimes(
	path string,
	msg icdv0.Message,
	read icdv0.ReadMessage,
	rm icdv1.ReadMessage,
) {
	if rm.Time == nil {
		return
	}
	at, ok := lo.Find(read.Bindings, func(b icdv0.ReadBinding) bool {
		return b.Field == *rm.Time
	})
	if !ok {
		return
	}
	names := make(map[icdv0.FieldKey]string)
	if p, ok := msg.Payload.Variant.(icdv0.JSONPayload); ok {
		for _, f := range p.Fields {
			names[f.Base().Key] = f.Base().Name
		}
	}
	for _, b := range rm.DisabledBindings {
		ch := l.found[b.Channel]
		if ch.Index || ch.IndexKey == 0 || ch.IndexKey == at.Channel {
			continue
		}
		l.note(path, "field "+names[b.Field]+" keeps channel "+ch.Name+
			". When it is enabled, field "+names[*rm.Time]+
			" gives its time, which the Driver gave before")
	}
}

// splitTimes returns one read of the message of read, lifted to v1, for each part that
// config.SplitTimes makes of its bindings, with the index facts in found. The part of
// the index field of read leads. An index field whose channel found lacks gives the
// time of each binding whose index channel no field writes. off holds the bindings of
// the disabled fields, which give no time and which their part keeps disabled.
func splitTimes(
	ctx context.Context,
	read icdv0.ReadMessage,
	off []icdv0.ReadBinding,
	found map[channel.Key]icdv0.Channel,
) ([]icdv1.ReadMessage, error) {
	first := slices.IndexFunc(read.Bindings, func(b icdv0.ReadBinding) bool {
		return read.Index != nil && *read.Index == b.Field
	})
	missing := false
	if first >= 0 {
		_, exists := found[read.Bindings[first].Channel]
		missing = !exists
	}
	all := slices.Concat(read.Bindings, off)
	parts := config.SplitTimes(
		timedEntries(all, len(read.Bindings), found, first, missing),
		first,
	)
	reads := make([]icdv1.ReadMessage, len(parts))
	for i, p := range parts {
		next := icdv0.ReadMessage{
			Message:  read.Message,
			Bindings: []icdv0.ReadBinding{},
		}
		var nextOff []icdv0.ReadBinding
		switch {
		case p.Time >= 0:
			next.Index = new(read.Bindings[p.Time].Field)
		case missing:
			next.Index = read.Index
		}
		for _, at := range p.Entries {
			if at < len(read.Bindings) {
				next.Bindings = append(next.Bindings, all[at])
			} else {
				nextOff = append(nextOff, all[at])
			}
		}
		var err error
		if reads[i], err = icdv1.LiftReadMessage(
			ctx,
			next,
			nextOff,
			found,
		); err != nil {
			return nil, err
		}
	}
	return reads, nil
}

// timedEntries returns the entry of each of bindings, of which the first enabled ones
// are enabled, with the index facts in found. When missing is true, the binding at
// position first writes an index channel that found lacks. That channel then times each
// binding whose index channel no enabled binding writes.
func timedEntries(
	bindings []icdv0.ReadBinding,
	enabled int,
	found map[channel.Key]icdv0.Channel,
	first int,
	missing bool,
) []config.TimedEntry {
	written := make(set.Set[channel.Key])
	for _, b := range bindings[:enabled] {
		if found[b.Channel].Index {
			written.Add(b.Channel)
		}
	}
	// standIn is the key of the missing index channel, one that no field writes.
	standIn := channel.Key(1)
	for written.Contains(standIn) {
		standIn++
	}
	return lo.Map(bindings, func(b icdv0.ReadBinding, i int) config.TimedEntry {
		ch, ok := found[b.Channel]
		var fact servicechannel.IndexFact
		switch {
		case missing && i == first:
			fact.Key, fact.Index, fact.IsIndex = standIn, standIn, true
		case missing && !ch.Index && !written.Contains(ch.IndexKey):
			fact.Key, fact.Index = b.Channel, standIn
		case ok:
			fact.Key, fact.Index, fact.IsIndex = b.Channel, ch.IndexKey, ch.Index
		}
		return config.TimedEntry{Fact: fact, Disabled: i >= enabled}
	})
}

// readFields returns the fields of e to lift, the key of its index field, and the keys
// of each field that can give a time: those that write an index channel in found, and
// the enabled field that e names as its index if found lacks its channel. The index
// field is one of them, preferring the field that e names. A field binds no channel
// when claimed holds an earlier field that writes it. readFields adds each field it
// binds to claimed, and note receives each change at path.
func readFields(
	e InlineEndpoint,
	found map[channel.Key]icdv0.Channel,
	claimed map[channel.Key]string,
	path string,
	note func(path, change string),
) ([]icdv0.InlineField, string, set.Set[string]) {
	fields := lo.Map(e.Fields, toInline)
	index := ""
	missing := false
	times := make(set.Set[string])
	for j := range fields {
		f := &fields[j]
		if f.Disabled {
			continue
		}
		ch, exists := found[f.Channel]
		if !exists {
			missing = missing || (e.Index != "" && f.Key == e.Index)
			continue
		}
		at := path + ".fields." + strconv.Itoa(j)
		if other, ok := claimed[f.Channel]; ok {
			f.Disabled = true
			note(at, "was disabled, because "+other+" also writes channel "+
				strconv.FormatUint(uint64(f.Channel), 10))
			continue
		}
		claimed[f.Channel] = at
		if !ch.Index {
			continue
		}
		times.Add(f.Key)
		if index == "" || f.Key == e.Index {
			index = f.Key
		}
	}
	if missing {
		index = e.Index
		times.Add(index)
	}
	switch index {
	case e.Index:
	case "":
		note(path+".index", "index field "+e.Index+
			" was dropped, because it writes no index channel")
	default:
		note(path+".index", "field "+index+
			" became the index, because it writes an index channel")
	}
	return fields, index, times
}

// liftFills turns the fill value of each field of staged into the default of its field
// in ic, whose messages hold the endpoints of staged in order, at paths. ic is old
// lifted to v1, and a fill value reads through the enum labels of its field in old. It
// drops the fill value of each field that timed names for each endpoint, and lifts
// each optional field with no fill value through liftOptional. inline holds the fields
// that readFields returns for each endpoint. note receives the path of each fill value
// that it drops, and of each field that a read decodes but liftOptional gives no
// default.
func liftFills(
	ic icdv1.ICD,
	old icdv0.ICD,
	staged []InlineEndpoint,
	inline [][]icdv0.InlineField,
	paths []string,
	timed []set.Set[string],
	note func(path, change string),
) {
	for i, e := range staged {
		p, ok := ic.Messages[i].Payload.Variant.(icdv1.JSONPayload)
		oldPayload, oldOK := old.Messages[i].Payload.Variant.(icdv0.JSONPayload)
		if !ok || !oldOK {
			panic("lifted message " + ic.Messages[i].Name + " is not a JSON message")
		}
		for j, f := range e.Fields {
			at := paths[i] + ".fields." + strconv.Itoa(j)
			switch {
			case f.FillValue == nil:
				if f.Optional && !liftOptional(&p.Fields[j]) && !inline[i][j].Disabled {
					note(
						at,
						"has no default, because it is optional with no fill value "+
							"and is not a float. A read skips each document that has no "+
							"value for it",
					)
				}
			case timed[i].Contains(f.Key):
				note(at, "fill value was dropped, because an index field takes no "+
					"default")
			default:
				err := liftFill(&p.Fields[j], oldPayload.Fields[j], *f.FillValue)
				if err != nil {
					note(at, "fill value was dropped: "+err.Error())
				}
			}
		}
	}
}

// liftOptional gives field, an optional field with no fill value, the default NaN, as a
// read before ICDs wrote NaN for its missing value. It returns false and changes
// nothing when field is not a float field, as only a float holds NaN.
func liftOptional(field *icdv1.JSONField) bool {
	v, ok := field.Variant.(icdv1.FloatJSONField)
	if !ok {
		return false
	}
	v.Default = new(payload.Float(math.NaN()))
	field.Variant = v
	return true
}

func toInline(f ReadField, _ int) icdv0.InlineField {
	return icdv0.InlineField{
		Key:        f.Key,
		Name:       f.Name,
		Disabled:   f.Disabled,
		Channel:    f.Channel,
		Pointer:    f.Pointer,
		DataType:   f.DataType,
		TimeFormat: f.TimeFormat,
		EnumValues: f.EnumValues,
	}
}

// liftFill sets the default of field, old lifted to v1, to fill, read as a response
// value through the enum labels and the time format of old. It returns an error when
// fill does not convert to the kind of field, or when it is an infinite float, which no
// default holds.
func liftFill(field *icdv1.JSONField, old icdv0.JSONField, fill any) error {
	raw, err := json.Marshal(fill)
	if err != nil {
		return err
	}
	d, err := xjson.NewDecoder(fillField(old))
	if err != nil {
		return err
	}
	sample, err := d.Append(nil, raw)
	if err != nil {
		return err
	}
	v := withDefault(*field, sample)
	if f, ok := v.(icdv1.FloatJSONField); ok && math.IsInf(float64(*f.Default), 0) {
		return errors.New("default cannot be infinite")
	}
	field.Variant = v
	return nil
}

// fillField returns the decoder field that reads a fill value into the kind of field.
func fillField(field icdv0.JSONField) xjson.Field {
	switch v := field.Variant.(type) {
	case icdv0.FloatJSONField:
		return xjson.Field{
			DataType: telem.Float64T,
			Enums: lo.Map(v.EnumValues, func(e payload.FloatEntry, _ int) xjson.Enum {
				return xjson.NewEnum(e.Label, float64(e.Value))
			}),
		}
	case icdv0.IntegerJSONField:
		return xjson.Field{
			DataType: telem.Int64T,
			Enums: lo.Map(v.EnumValues, func(e payload.IntegerEntry, _ int) xjson.Enum {
				return xjson.NewEnum(e.Label, int64(e.Value))
			}),
		}
	case icdv0.UnsignedJSONField:
		return xjson.Field{
			DataType: telem.Uint64T,
			Enums: lo.Map(
				v.EnumValues,
				func(e payload.UnsignedEntry, _ int) xjson.Enum {
					return xjson.NewEnum(e.Label, uint64(e.Value))
				},
			),
		}
	case icdv0.BooleanJSONField:
		return xjson.Field{
			DataType: telem.BooleanT,
			Enums: lo.Map(v.EnumValues, func(e payload.BooleanEntry, _ int) xjson.Enum {
				return xjson.NewEnum(e.Label, boolSample(e.Value))
			}),
		}
	case icdv0.StringJSONField:
		return xjson.Field{DataType: telem.StringT}
	case icdv0.TimestampJSONField:
		return xjson.Field{DataType: telem.TimestampT, TimeFormat: v.TimeFormat}
	case icdv0.JSONJSONField:
		return xjson.Field{DataType: telem.JSONT}
	case icdv0.UUIDJSONField:
		return xjson.Field{DataType: telem.UUIDT}
	case icdv0.BytesJSONField:
		return xjson.Field{DataType: telem.BytesT}
	default:
		panic("no default for JSON field " + field.Base().Name)
	}
}

// withDefault returns the variant of field with sample, as fillField reads it, for its
// default.
func withDefault(field icdv1.JSONField, sample []byte) icdv1.JSONFieldVariant {
	switch v := field.Variant.(type) {
	case icdv1.FloatJSONField:
		v.Default = new(payload.Float(math.Float64frombits(fixed(sample))))
		return v
	case icdv1.IntegerJSONField:
		v.Default = new(payload.Integer(int64(fixed(sample))))
		return v
	case icdv1.UnsignedJSONField:
		v.Default = new(payload.Unsigned(fixed(sample)))
		return v
	case icdv1.BooleanJSONField:
		v.Default = new(sample[0] != 0)
		return v
	case icdv1.StringJSONField:
		v.Default = new(string(variable(sample)))
		return v
	case icdv1.TimestampJSONField:
		v.Default = &icdv1.TimestampDefault{
			Variant: icdv1.ConstantTimestampDefault{
				Value: telem.TimeStamp(fixed(sample)),
			},
		}
		return v
	case icdv1.JSONJSONField:
		v.Default = new(string(variable(sample)))
		return v
	case icdv1.UUIDJSONField:
		v.Default = &icdv1.UUIDDefault{
			Variant: icdv1.ConstantUUIDDefault{Value: uuid.UUID(sample)},
		}
		return v
	case icdv1.BytesJSONField:
		v.Default = new(base64.StdEncoding.EncodeToString(variable(sample)))
		return v
	default:
		panic("no default for JSON field " + field.Base().Name)
	}
}

// boolSample returns v as a numeric sample, 1 for true.
func boolSample(v bool) uint8 {
	if v {
		return 1
	}
	return 0
}

// fixed returns the 8-byte sample s as a uint64.
func fixed(s []byte) uint64 { return telem.ByteOrder.Uint64(s) }

// variable returns the variable-density sample s without its length.
func variable(s []byte) []byte {
	b, _ := telem.UnmarshalVariableSample(s)
	return b
}
