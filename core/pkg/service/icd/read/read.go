// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package read checks and hashes the reads of ICD messages that task configs hold,
// against their ICDs and channels, and decodes the documents of reads into samples.
package read

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/codec"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Read is a read of messages of an ICD, at a path of a task config.
type Read struct {
	// Path is the path of the read in its config.
	Path []string
	// Name names the read in an error, such as topic "plant/x", or is empty for a read
	// with no name.
	Name string
	// ICD is the key of the ICD that holds the messages.
	ICD icd.Key
	// Messages are the messages to read and the channel of each field.
	Messages []icd.ReadMessage
	// Framed is true when the task splits a byte stream into messages with the framing
	// of the ICD, so an edit to the framing changes the hash.
	Framed bool
}

// Resolver checks and hashes reads against the ICDs and the channels that they name.
type Resolver struct {
	icds     *icd.Service
	channels icdv0.Channels
}

// NewResolver returns a Resolver that retrieves ICDs from icds and channels with
// channels.
func NewResolver(icds *icd.Service, channels icdv0.Channels) Resolver {
	return Resolver{icds: icds, channels: channels}
}

// NewChecker returns the Checker of reads and of tags, the channels that Tag takes
// beyond the bindings of reads. It holds each ICD from icds or else retrieved through
// snap, the enumerations that their fields link from enumerations or else retrieved
// through snap, and the channels of the bindings and the tags. icds and enumerations
// hold what a write has yet to create. Read and Tag skip an ICD or a channel that does
// not exist, which the reference check of the write reports.
func (r Resolver) NewChecker(
	ctx context.Context,
	snap gorp.Snapshot,
	reads []Read,
	tags []channel.Key,
	icds map[icd.Key]icd.ICD,
	enumerations []enumeration.Enumeration,
) (Checker, error) {
	c := Checker{
		icds:    make(map[icd.Key]icd.ICD, len(icds)),
		written: make(map[channel.Key]string),
	}
	maps.Copy(c.icds, icds)
	var (
		icdKeys     []icd.Key
		channelKeys = slices.Clone(tags)
	)
	for _, rd := range reads {
		if _, ok := c.icds[rd.ICD]; !ok {
			icdKeys = append(icdKeys, rd.ICD)
		}
		for _, m := range rd.Messages {
			for _, b := range m.Bindings {
				if b.Channel != 0 {
					channelKeys = append(channelKeys, b.Channel)
				}
			}
		}
	}
	if len(icdKeys) > 0 {
		found, err := r.icds.NewRetrieve().
			Where(icd.MatchKeys(lo.Uniq(icdKeys)...)).
			SkipMissingKeys().
			ByKey(ctx, snap)
		if err != nil {
			return Checker{}, err
		}
		maps.Copy(c.icds, found)
	}
	var err error
	if len(channelKeys) > 0 {
		if c.channels, err = r.channels(ctx, snap, lo.Uniq(channelKeys)); err != nil {
			return Checker{}, err
		}
	}
	held := slices.Collect(maps.Values(c.icds))
	found, err := r.icds.Enumerations(ctx, snap, held...)
	if err != nil {
		return Checker{}, err
	}
	c.enumerations = lo.Assign(
		found,
		lo.KeyBy(enumerations, func(en enumeration.Enumeration) enumeration.Key {
			return en.Key
		}),
	)
	return c, nil
}

// Hash writes to h the payload of each ICD message that reads read, retrieved through
// snap, so an edit to the format of one changes the hash. A read of a message that its
// ICD lacks writes only that the message is absent. Hash returns query.ErrNotFound when
// an ICD of reads does not exist.
func (r Resolver) Hash(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	reads []Read,
) error {
	if len(reads) == 0 {
		return nil
	}
	keys := lo.Uniq(lo.Map(reads, func(rd Read, _ int) icd.Key { return rd.ICD }))
	icds, err := r.icds.NewRetrieve().Where(icd.MatchKeys(keys...)).ByKey(ctx, snap)
	if err != nil {
		return err
	}
	enumerations, err := r.icds.Enumerations(
		ctx, snap, slices.Collect(maps.Values(icds))...,
	)
	if err != nil {
		return err
	}
	for _, rd := range reads {
		if rd.Framed {
			if err = icd.HashFraming(h, icds[rd.ICD]); err != nil {
				return err
			}
		}
		for _, rm := range rd.Messages {
			err = icd.HashMessage(h, icds[rd.ICD], rm.Message, enumerations)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// HashChannels writes to h the data type of the channel of each binding of reads, read
// through snap, so a change to the data type of a bound channel changes the hash. A
// binding of a channel that a client has yet to create writes nothing.
func (r Resolver) HashChannels(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	reads []Read,
) error {
	var keys []channel.Key
	for _, rd := range reads {
		for _, rm := range rd.Messages {
			for _, b := range rm.Bindings {
				if b.Channel != 0 {
					keys = append(keys, b.Channel)
				}
			}
		}
	}
	return icd.HashChannelTypes(ctx, snap, h, r.channels, keys)
}

// Check checks each of reads, in order, against its ICD, from icds or else retrieved
// through snap, and its channels, and claims the channels that each read writes.
// enumerations holds the enumerations that a write has yet to create, as in NewChecker.
// The framed reads share one stream, so they must then frame it the same way, read each
// message once, and read messages of one format. It checks each read fully, and returns
// the first validation error that keep, when not nil, does not go on past.
func (r Resolver) Check(
	ctx context.Context,
	snap gorp.Snapshot,
	reads []Read,
	icds map[icd.Key]icd.ICD,
	enumerations []enumeration.Enumeration,
	keep func(err error) bool,
) error {
	c, err := r.NewChecker(ctx, snap, reads, nil, icds, enumerations)
	if err != nil {
		return err
	}
	return c.Check(reads, keep)
}

// Check checks each of reads as Resolver.Check does, with the ICDs and channels that c
// holds.
func (c Checker) Check(reads []Read, keep func(err error) bool) error {
	stream := make([]Read, 0, len(reads))
	for _, rd := range reads {
		if err := c.Read(rd, keep); err != nil {
			return err
		}
		if _, held := c.icds[rd.ICD]; rd.Framed && held {
			stream = append(stream, rd)
		}
	}
	for _, rd := range reads {
		if err := c.claimIndexes(rd, keep); err != nil {
			return err
		}
	}
	return c.checkStream(stream, keep)
}

// pass returns nil when keep, when not nil, goes on past err, and else err.
func pass(keep func(error) bool, err error) error {
	if err == nil || (keep != nil && keep(err)) {
		return nil
	}
	return err
}

// checkStream returns a validation error when reads, which share one stream, frame the
// stream differently, read one message twice, or read messages of different formats,
// unless keep goes on past it. It leaves out a message that its ICD lacks, which Read
// reports. A message name includes its ICD when reads have more than one.
func (c Checker) checkStream(reads []Read, keep func(error) bool) error {
	if len(reads) == 0 {
		return nil
	}
	if err := c.checkFraming(reads, keep); err != nil {
		return err
	}
	first := c.icds[reads[0].ICD]
	several := slices.ContainsFunc(reads, func(rd Read) bool {
		return rd.ICD != first.Key
	})
	type message struct {
		icd icd.Key
		key icd.MessageKey
	}
	var (
		seen        = make(set.Set[message])
		firstName   string
		firstFormat payload.Format
	)
	for _, rd := range reads {
		ic := c.icds[rd.ICD]
		for j, rm := range rd.Messages {
			path := slices.Concat(
				rd.Path,
				[]string{"messages", strconv.Itoa(j), "message"},
			)
			msg, ok := ic.Message(rm.Message)
			if !ok {
				continue
			}
			name := msg.Name
			if several {
				name += " of ICD " + ic.Name
			}
			read := message{icd: ic.Key, key: rm.Message}
			if seen.Contains(read) {
				if err := pass(keep, validate.PathedError(
					validate.Errorf("message %s is read twice", name),
					path...,
				)); err != nil {
					return err
				}
			}
			seen.Add(read)
			if format := msg.Payload.Format(); firstFormat == "" {
				firstName, firstFormat = name, format
			} else if format != firstFormat {
				if err := pass(keep, validate.PathedError(validate.Errorf(
					"messages %s and %s have different formats", firstName, name,
				), path...)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// checkFraming returns a validation error when the ICD of a read of reads frames the
// stream differently than the ICD of the first read, unless keep goes on past it.
func (c Checker) checkFraming(reads []Read, keep func(error) bool) error {
	first := c.icds[reads[0].ICD]
	for _, rd := range reads {
		ic := c.icds[rd.ICD]
		if reflect.DeepEqual(ic.Framing, first.Framing) {
			continue
		}
		if err := pass(keep, validate.PathedError(validate.Errorf(
			"ICDs %s and %s frame the stream differently", first.Name, ic.Name,
		), slices.Concat(rd.Path, []string{"icd"})...)); err != nil {
			return err
		}
	}
	return nil
}

// Checker checks the reads of one task config. Read passes a read of an ICD or a
// binding to a channel that it does not hold, which the reference check of the write
// reports. It is not safe for concurrent use.
type Checker struct {
	icds     map[icd.Key]icd.ICD
	channels map[channel.Key]icdv0.Channel
	// enumerations holds the enumerations that the fields of icds link.
	enumerations map[enumeration.Key]enumeration.Enumeration
	// written holds the path of the binding or tag that writes to each channel.
	written map[channel.Key]string
}

// Read checks each message of rd against its ICD and the channels of its bindings, and
// claims each channel of a binding. It checks rd fully, and returns the first
// validation error that keep, when not nil, does not go on past, at the path of its
// problem, such as two messages of different formats.
func (c Checker) Read(rd Read, keep func(error) bool) error {
	ic, ok := c.icds[rd.ICD]
	if !ok {
		return nil
	}
	var first *icd.Message
	for j, rm := range rd.Messages {
		path := slices.Concat(rd.Path, []string{"messages", strconv.Itoa(j)})
		msg, found, err := c.message(rm, ic, rd.Name, path, keep)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		if first == nil {
			first = &msg
		} else if msg.Payload.Format() != first.Payload.Format() {
			if err = pass(keep, validate.PathedError(validate.Errorf(
				"messages %s and %s have different formats", first.Name, msg.Name,
			), slices.Concat(path, []string{"message"})...)); err != nil {
				return err
			}
		}
	}
	return nil
}

// claim takes key for the binding or tag at path. It returns a validation error when
// another binding or tag of the config already writes to key.
func (c Checker) claim(key channel.Key, path []string) error {
	if other, ok := c.written[key]; ok {
		return validate.PathedError(
			validate.Errorf("channel %d is also written by %s", key, other),
			path...,
		)
	}
	c.written[key] = strings.Join(path, ".")
	return nil
}

// Tag checks key, the channel of the tag at path, and claims it. takes reports whether
// a channel of a data type can take the values of the tag. Tag returns a validation
// error when key is an index channel or cannot take the values of the tag, or when
// another binding or tag already writes to key.
func (c Checker) Tag(
	key channel.Key,
	path []string,
	takes func(telem.DataType) bool,
) error {
	if ch, ok := c.channels[key]; ok {
		if ch.Index {
			return validate.PathedError(
				validate.Errorf("channel %s is an index channel", ch.Name),
				path...,
			)
		}
		if !takes(ch.DataType) {
			return validate.PathedError(validate.Errorf(
				"channel %s of data type %s cannot take the values of a tag",
				ch.Name, ch.DataType,
			), path...)
		}
	}
	return c.claim(key, path)
}

// Bind returns the Source of rd, a read that passes Read and is not framed, and claims
// each index channel whose timestamps rd writes. Run Bind after Read and Tag of the
// whole config, so that a claim error is at the path of the message that does not bind
// the index channel. Bind returns a validation error at the path of the problem when
// the ICD of rd or the channel of a binding does not exist, a binding has no channel,
// rd reads no messages, it reads no fields of a message, or the decoder cannot tell two
// messages apart.
func (c Checker) Bind(rd Read) (*Source, error) {
	ic, ok := c.icds[rd.ICD]
	if !ok {
		return nil, validate.PathedError(
			validate.Errorf("ICD %s does not exist", rd.ICD),
			slices.Concat(rd.Path, []string{"icd"})...,
		)
	}
	if len(rd.Messages) == 0 {
		err := validate.Errorf("reads no messages")
		if rd.Name != "" {
			err = errors.Wrap(err, rd.Name)
		}
		return nil, validate.PathedError(err, rd.Path...)
	}
	if err := c.claimIndexes(rd, nil); err != nil {
		return nil, err
	}
	return newSource(rd, ic, c.channels, c.enumerations)
}

// claimIndexes claims, for each message of rd, each index channel of its bound channels
// that no binding of the message writes, since the task writes its timestamps. It
// returns the first claim error that keep, when not nil, does not go on past.
func (c Checker) claimIndexes(rd Read, keep func(error) bool) error {
	for j, rm := range rd.Messages {
		path := slices.Concat(rd.Path, []string{"messages", strconv.Itoa(j)})
		var (
			// indexes holds each index channel of the bound channels, in binding order.
			indexes []channel.Key
			bound   = make(set.Set[channel.Key], len(rm.Bindings))
		)
		for _, b := range rm.Bindings {
			bound.Add(b.Channel)
			ch, ok := c.channels[b.Channel]
			if ok && ch.IndexKey != 0 && !slices.Contains(indexes, ch.IndexKey) {
				indexes = append(indexes, ch.IndexKey)
			}
		}
		for _, key := range indexes {
			if bound.Contains(key) {
				continue
			}
			if err := pass(keep, c.claim(key, path)); err != nil {
				return err
			}
		}
	}
	return nil
}

// Channel returns the channel of key, or false when c does not hold it.
func (c Checker) Channel(key channel.Key) (icdv0.Channel, bool) {
	ch, ok := c.channels[key]
	return ch, ok
}

// ClaimIndex claims the index channel of key, a channel of the tag at path whose
// timestamps the task writes. Tags whose paths share prefix may share one index
// channel. ClaimIndex does nothing for a channel that does not exist or has no index
// channel. It returns a validation error at path when a binding or a tag outside
// prefix already writes to the index channel.
func (c Checker) ClaimIndex(key channel.Key, prefix, path []string) error {
	ch, ok := c.channels[key]
	if !ok || ch.IndexKey == 0 {
		return nil
	}
	if other, ok := c.written[ch.IndexKey]; ok && other == strings.Join(prefix, ".") {
		return nil
	}
	if err := c.claim(ch.IndexKey, path); err != nil {
		return err
	}
	c.written[ch.IndexKey] = strings.Join(prefix, ".")
	return nil
}

// BindTag returns the channel of the tag at path, and claims its index channel, whose
// timestamps the task writes. Run it after Tag. It returns a validation error at path
// when the channel does not exist or another binding or tag already writes to its index
// channel.
func (c Checker) BindTag(key channel.Key, path []string) (icdv0.Channel, error) {
	ch, ok := c.channels[key]
	if !ok {
		return icdv0.Channel{}, validate.PathedError(
			validate.Errorf("channel %d does not exist", key),
			path...,
		)
	}
	if ch.IndexKey != 0 {
		if err := c.claim(ch.IndexKey, path); err != nil {
			return icdv0.Channel{}, err
		}
	}
	return ch, nil
}

// message checks rm, at path, against its message in ic and the channels of its
// bindings, claims each channel of a binding, and returns the message, or false when ic
// lacks it. name names the read of rm in the error of a message that ic does not have.
// It returns the first validation error that keep, when not nil, does not go on past.
func (c Checker) message(
	rm icd.ReadMessage,
	ic icd.ICD,
	name string,
	path []string,
	keep func(error) bool,
) (icd.Message, bool, error) {
	at := func(err error, segments ...string) error {
		return pass(keep, validate.PathedError(err, slices.Concat(path, segments)...))
	}
	msg, ok := ic.Message(rm.Message)
	if !ok {
		err := validate.Errorf("the ICD %s does not have the message", ic.Name)
		if name != "" {
			err = errors.Wrap(err, name)
		}
		if err = at(err, "message"); err != nil {
			return icd.Message{}, false, err
		}
		for j, b := range rm.Bindings {
			if _, ok = c.channels[b.Channel]; !ok {
				continue
			}
			bindingPath := slices.Concat(path, []string{"bindings", strconv.Itoa(j)})
			if err := c.claimBinding(b, bindingPath, keep); err != nil {
				return icd.Message{}, false, err
			}
		}
		return icd.Message{}, false, nil
	}
	fields := fieldsOf(msg.Payload)
	if rm.Time != nil {
		if err := checkTime(*rm.Time, fields, msg.Name); err != nil {
			if err = at(err, "time"); err != nil {
				return icd.Message{}, false, err
			}
		}
	}
	for j, b := range rm.Bindings {
		bindingPath := slices.Concat(path, []string{"bindings", strconv.Itoa(j)})
		f, ok := fields[b.Field]
		if !ok {
			if err := at(validate.Errorf(
				"field %s does not exist in message %s", b.Field, msg.Name,
			), "bindings", strconv.Itoa(j), "field"); err != nil {
				return icd.Message{}, false, err
			}
			if _, ok = c.channels[b.Channel]; !ok {
				continue
			}
			if err := c.claimBinding(b, bindingPath, keep); err != nil {
				return icd.Message{}, false, err
			}
			continue
		}
		if err := c.checkBinding(b, f, bindingPath, keep); err != nil {
			return icd.Message{}, false, err
		}
	}
	if p, ok := msg.Payload.Variant.(icd.BinaryPayload); ok {
		if err := c.checkSelections(rm, p, path, keep); err != nil {
			return icd.Message{}, false, err
		}
	}
	return msg, true, nil
}

// claimBinding claims the channel of b, the binding at path, and returns the claim
// error, unless keep, when not nil, goes on past it.
func (c Checker) claimBinding(
	b icd.ReadBinding,
	path []string,
	keep func(error) bool,
) error {
	return pass(keep, c.claim(b.Channel, slices.Concat(path, []string{"channel"})))
}

// checkSelections returns a validation error at the path of a binding of rm whose
// channel shares an index channel with the channel of an earlier binding, when
// different multiplexor values of p select their fields, unless keep, when not nil,
// goes on past it. A payload would then write the index and one channel without the
// other.
func (c Checker) checkSelections(
	rm icd.ReadMessage,
	p icd.BinaryPayload,
	path []string,
	keep func(error) bool,
) error {
	type selected struct {
		name string
		sel  selection
	}
	fields := make(map[icd.FieldKey]selected, len(p.Fields))
	for _, f := range p.Fields {
		fields[f.Base().Key] = selected{name: f.Base().Name, sel: selectionOf(f)}
	}
	first := make(map[channel.Key]selected, len(rm.Bindings))
	for j, b := range rm.Bindings {
		ch, ok := c.channels[b.Channel]
		if !ok || ch.IndexKey == 0 {
			continue
		}
		f := fields[b.Field]
		seen, ok := first[ch.IndexKey]
		if !ok {
			first[ch.IndexKey] = f
			continue
		}
		if seen.sel.equal(f.sel) {
			continue
		}
		if err := pass(keep, validate.PathedError(validate.Errorf(
			"fields %s and %s write to one index channel, but different multiplexor "+
				"values select them",
			seen.name,
			f.name,
		), slices.Concat(path, []string{"bindings", strconv.Itoa(j)})...)); err != nil {
			return err
		}
	}
	return nil
}

// selection is the multiplexor of a binary field and the sorted values of it that
// select the field. It is zero for a field that each payload holds: one with no
// multiplexor, or with a default.
type selection struct {
	multiplexor icd.FieldKey
	values      []int32
}

func selectionOf(f icd.BinaryField) selection {
	b := f.Base()
	if b.Multiplexor == nil || defaulted(f) {
		return selection{}
	}
	return selection{
		multiplexor: *b.Multiplexor,
		values:      slices.Sorted(slices.Values(b.MultiplexValues)),
	}
}

// selectionIn returns the selection of the field key of p. It is zero for a payload
// that is not binary, which has no multiplexors.
func selectionIn(p icd.Payload, key icd.FieldKey) selection {
	b, ok := p.Variant.(icd.BinaryPayload)
	if !ok {
		return selection{}
	}
	for _, f := range b.Fields {
		if f.Base().Key == key {
			return selectionOf(f)
		}
	}
	return selection{}
}

func (s selection) equal(o selection) bool {
	return s.multiplexor == o.multiplexor && slices.Equal(s.values, o.values)
}

func defaulted(f icd.BinaryField) bool {
	switch v := f.Variant.(type) {
	case icd.FloatBinaryField:
		return v.Default != nil
	case icd.IntegerBinaryField:
		return v.Default != nil
	case icd.UnsignedBinaryField:
		return v.Default != nil
	default:
		panic(errors.Newf("read: unknown binary field variant %T", v))
	}
}

// checkTime checks key, the time field of a read, against fields, the fields of the
// message named message.
func checkTime(key icd.FieldKey, fields map[icd.FieldKey]field, message string) error {
	f, ok := fields[key]
	switch {
	case !ok:
		return validate.Errorf(
			"the time field %s does not exist in message %s", key, message,
		)
	case f.kind != payload.KindTimestamp:
		return validate.Errorf("the time field %s must be a timestamp field", f.name)
	case f.defaulted:
		return validate.Errorf(
			"the time field %s cannot take a constant default", f.name,
		)
	}
	return nil
}

// checkBinding checks b, at path, against f, the field it binds, and its channel, and
// claims the channel. It returns the first validation error that keep, when not nil,
// does not go on past.
func (c Checker) checkBinding(
	b icd.ReadBinding,
	f field,
	path []string,
	keep func(error) bool,
) error {
	at := func(err error, segment string) error {
		return pass(
			keep,
			validate.PathedError(err, slices.Concat(path, []string{segment})...),
		)
	}
	name := f.name
	if err := icd.CheckScale(f.scale); err != nil {
		if err = at(errors.Wrapf(err, "field %s", name), "field"); err != nil {
			return err
		}
	} else if f.unplaced {
		if err = at(validate.Errorf(
			"bytes field %s requires a JSON pointer", name,
		), "field"); err != nil {
			return err
		}
	}
	if b.DataType != nil {
		if err := f.check(*b.DataType, "data type "+string(*b.DataType)); err != nil {
			if err = at(err, "data_type"); err != nil {
				return err
			}
		}
	}
	ch, ok := c.channels[b.Channel]
	if !ok {
		return nil
	}
	if err := checkChannel(f, ch); err != nil {
		if err = at(err, "channel"); err != nil {
			return err
		}
	}
	return c.claimBinding(b, path, keep)
}

// checkChannel returns a validation error when f cannot read into ch. A field on an
// index channel gives the time of its channels, so it cannot take a constant default.
func checkChannel(f field, ch icdv0.Channel) error {
	target := "channel " + ch.Name + " of data type " + string(ch.DataType)
	if err := f.check(ch.DataType, target); err != nil {
		return err
	}
	if ch.Index && f.defaulted {
		return validate.Errorf(
			"field %s writes to an index channel, so it cannot take a constant "+
				"default",
			f.name,
		)
	}
	return nil
}

// field is the part of a message field that a read checks.
type field struct {
	name string
	kind payload.Kind
	// defaulted is true for a timestamp field with a constant default, which cannot
	// give a time. A now default is the time of a send, so a read ignores it.
	defaulted bool
	// unplaced is true for a JSON bytes field with no pointer, which a read cannot
	// find.
	unplaced bool
	scale    float64
	// scaled is true for a field with a scale or an offset, which decodes only into a
	// float channel.
	scaled bool
	// bitLength is the width of a binary field, and zero for other fields.
	bitLength uint8
}

// check returns a validation error when f cannot decode into target, a channel of data
// type dt.
func (f field) check(dt telem.DataType, target string) error {
	if !codec.Converts(f.kind, dt, f.scaled) {
		noun := "field"
		if f.scaled {
			noun = "scaled field"
		}
		return validate.Errorf(
			"%s %s of kind %s cannot read into %s", noun, f.name, f.kind, target,
		)
	}
	k, _ := payload.KindOf(dt)
	if f.bitLength == 0 || (k != payload.KindInteger && k != payload.KindUnsigned) {
		return nil
	}
	// A signed channel takes one more bit for the sign of an unsigned field.
	needed := int(f.bitLength)
	if k == payload.KindInteger && f.kind == payload.KindUnsigned {
		needed++
	}
	if needed > int(dt.Density())*8 {
		return validate.Errorf(
			"field %s of kind %d-bit %s cannot read into %s",
			f.name, f.bitLength, f.kind, target,
		)
	}
	return nil
}

// fieldsOf returns the fields of p by key. A text field decodes as a float.
func fieldsOf(p icd.Payload) map[icd.FieldKey]field {
	fields := make(map[icd.FieldKey]field)
	switch v := p.Variant.(type) {
	case icd.JSONPayload:
		for _, f := range v.Fields {
			b := f.Base()
			var defaulted bool
			if ts, ok := f.Variant.(icd.TimestampJSONField); ok && ts.Default != nil {
				_, defaulted = ts.Default.Variant.(icd.ConstantTimestampDefault)
			}
			fields[b.Key] = field{
				name:      b.Name,
				kind:      f.Type(),
				defaulted: defaulted,
				unplaced:  f.Type() == payload.KindBytes && b.Pointer == "",
				scale:     b.Scale,
				scaled:    b.Scale != 1 || b.Offset != 0,
			}
		}
	case icd.BinaryPayload:
		for _, f := range v.Fields {
			b := f.Base()
			fields[b.Key] = field{
				name:      b.Name,
				kind:      payload.Kind(f.Kind()),
				scale:     b.Scale,
				scaled:    b.Scale != 1 || b.Offset != 0,
				bitLength: b.BitLength,
			}
		}
	case icd.TextPayload:
		for _, f := range v.Fields {
			b := f.Base()
			fields[b.Key] = field{name: b.Name, kind: payload.KindFloat, scale: b.Scale}
		}
	default:
		panic(errors.Newf("read: unknown payload variant %T", v))
	}
	return fields
}
