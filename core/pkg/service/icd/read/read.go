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

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/codec"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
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
	// VirtualShared is whether several fields can write to one virtual channel, which
	// then streams the values of each. Raw readings never share a channel.
	VirtualShared bool
}

// Tag is a tag, at a path of a task config, whose values one channel takes with no ICD.
type Tag struct {
	// Path is the path of the tag in its config.
	Path []string
	// Name names the tag in an error, such as tag plant/line1/temp.
	Name string
	// Channel is the key of the channel, or zero for a tag with no channel yet.
	Channel channel.Key
	// Scale is the key of the scale of the values, or nil for none.
	Scale *scale.Key
	// Raw says where the task saves the values before the scale, or is nil when it does
	// not.
	Raw *scale.RawReadings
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

// NewChecker returns the Checker of reads and of tags. It holds each ICD from icds or
// else retrieved through snap, the enumerations that their fields link from
// enumerations or else retrieved through snap, and the channels and the scales of the
// bindings and the tags. icds and enumerations hold what a write has yet to create.
// Read and Tag skip an ICD, a channel, or a scale that does not exist, which the
// reference check of the write reports.
func (r Resolver) NewChecker(
	ctx context.Context,
	snap gorp.Snapshot,
	reads []Read,
	tags []Tag,
	icds map[icd.Key]icd.ICD,
	enumerations []enumeration.Enumeration,
) (Checker, error) {
	n := namedBy(reads, tags)
	c := Checker{
		scaler:  new(scale.Scaler),
		written: make(map[channel.Key]string),
		raw:     make(set.Set[channel.Key]),
	}
	var err error
	if c.icds, err = r.holdICDs(ctx, snap, n.icds, icds); err != nil {
		return Checker{}, err
	}
	if len(n.channels) > 0 {
		if c.channels, err = r.channels(ctx, snap, lo.Uniq(n.channels)); err != nil {
			return Checker{}, err
		}
	}
	if len(n.scales) > 0 {
		c.scaler, err = r.icds.Scales().NewScaler(ctx, snap, n.scales)
		if err != nil {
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

// named holds the keys that reads and tags name, in order and with repeats.
type named struct {
	icds     []icd.Key
	channels []channel.Key
	scales   []scale.Key
}

// namedBy returns the keys that reads and tags name. It leaves out each channel that a
// client has yet to create.
func namedBy(reads []Read, tags []Tag) named {
	var n named
	add := func(ch channel.Key, raw *scale.RawReadings, s *scale.Key) {
		if ch != 0 {
			n.channels = append(n.channels, ch)
		}
		if raw != nil && raw.Channel != 0 {
			n.channels = append(n.channels, raw.Channel)
		}
		if s != nil {
			n.scales = append(n.scales, *s)
		}
	}
	for _, t := range tags {
		add(t.Channel, t.Raw, t.Scale)
	}
	for _, rd := range reads {
		n.icds = append(n.icds, rd.ICD)
		for _, rm := range rd.Messages {
			for _, b := range rm.Bindings {
				add(b.Channel, b.Raw, b.Scale)
			}
		}
	}
	return n
}

// holdICDs returns the ICDs of held, and each ICD of keys that held lacks, retrieved
// through snap. It leaves out an ICD that does not exist.
func (r Resolver) holdICDs(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []icd.Key,
	held map[icd.Key]icd.ICD,
) (map[icd.Key]icd.ICD, error) {
	icds := make(map[icd.Key]icd.ICD, len(held))
	maps.Copy(icds, held)
	missing := lo.Filter(lo.Uniq(keys), func(key icd.Key, _ int) bool {
		_, ok := held[key]
		return !ok
	})
	if len(missing) == 0 {
		return icds, nil
	}
	found, err := r.icds.NewRetrieve().
		Where(icd.MatchKeys(missing...)).
		SkipMissingKeys().
		ByKey(ctx, snap)
	if err != nil {
		return nil, err
	}
	maps.Copy(icds, found)
	return icds, nil
}

// Hash writes to h the payload of each ICD message that reads read, and what each scale
// of their bindings does to a reading, retrieved through snap, so an edit to either
// changes the hash. A read of a message that its ICD lacks writes only that the message
// is absent. Hash returns query.ErrNotFound when an ICD of reads does not exist.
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
	var scales []scale.Key
	for _, rd := range reads {
		if rd.Framed {
			if err := icd.HashFraming(h, icds[rd.ICD]); err != nil {
				return err
			}
		}
		for _, rm := range rd.Messages {
			err = icd.HashMessage(h, icds[rd.ICD], rm.Message, enumerations)
			if err != nil {
				return err
			}
			for _, b := range rm.Bindings {
				if b.Scale != nil {
					scales = append(scales, *b.Scale)
				}
			}
		}
	}
	return r.icds.Scales().Hash(ctx, snap, h, scales...)
}

// HashChannels writes to h the data type of each channel of each binding of reads, read
// through snap, so a change to the data type of a bound channel changes the hash. A
// channel that a client has yet to create writes nothing.
func (r Resolver) HashChannels(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	reads []Read,
) error {
	return icd.HashChannelTypes(ctx, snap, h, r.channels, namedBy(reads, nil).channels)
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
	stream := make([]Read, 0, len(reads))
	for _, rd := range reads {
		if err := c.Read(rd, keep); err != nil {
			return err
		}
		if _, held := c.icds[rd.ICD]; rd.Framed && held {
			stream = append(stream, rd)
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
	scaler       *scale.Scaler
	// written holds the name of the field or tag that writes to each channel.
	written map[channel.Key]string
	// raw holds the channels that take raw readings.
	raw set.Set[channel.Key]
	// virtualShared is VirtualShared of the read that is checked.
	virtualShared bool
}

// Read checks each message of rd against its ICD and the channels of its bindings, and
// claims each channel of a binding. It checks rd fully, and returns the first
// validation error that keep, when not nil, does not go on past, at the path of its
// problem, such as two messages of different formats.
func (c Checker) Read(rd Read, keep func(error) bool) error {
	c.virtualShared = rd.VirtualShared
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

// claim takes key for writer, the name of the field or tag at path. It returns a
// validation error when another field or tag of the config already writes to key.
func (c Checker) claim(key channel.Key, writer string, path []string) error {
	other, ok := c.written[key]
	if !ok {
		c.written[key] = writer
		return nil
	}
	target := "a channel that does not exist"
	if ch, ok := c.channels[key]; ok {
		target = "channel " + ch.Name
	}
	shared := other + " and " + writer + " both use " + target
	if other == writer {
		shared = "Two entries for " + writer + " use " + target
	}
	return validate.PathedError(
		validate.Errorf("%s. Give each its own channel.", shared), path...,
	)
}

// claimRaw takes key for the raw readings of writer, as claim does.
func (c Checker) claimRaw(key channel.Key, writer string, path []string) error {
	c.raw.Add(key)
	return c.claim(key, rawOf(writer), path)
}

// Tag checks the channels of t and claims them. takes reports whether a channel of a
// data type can take the values of the tag. Tag returns a validation error when a
// channel cannot take the values of the tag, or when another binding or tag already
// writes to it.
func (c Checker) Tag(t Tag, takes func(telem.DataType) bool) error {
	path := slices.Concat(t.Path, []string{"channel"})
	rawPath := slices.Concat(t.Path, []string{"raw", "channel"})
	if ch, ok := c.channels[t.Channel]; ok {
		if !takes(ch.DataType) {
			return validate.PathedError(validate.Errorf(
				"%s cannot take the values of a tag", describe(ch),
			), path...)
		}
		if t.Scale != nil && !holdsNumbers(ch.DataType) {
			return validate.PathedError(validate.Errorf(
				"%s cannot take scaled values", describe(ch),
			), path...)
		}
		if t.Raw != nil && !holdsNumbers(ch.DataType) {
			return validate.PathedError(validate.Errorf(
				"%s has no raw readings, because it does not hold numbers",
				describe(ch),
			), rawPath...)
		}
	}
	if err := c.claim(t.Channel, t.Name, path); err != nil {
		return err
	}
	if t.Raw == nil {
		return nil
	}
	raw, ok := c.channels[t.Raw.Channel]
	if !ok {
		return nil
	}
	if !holdsNumbers(raw.DataType) {
		return validate.PathedError(rawMisfit(describe(raw)), rawPath...)
	}
	if err := c.checkRawTime(t.Channel, raw); err != nil {
		return validate.PathedError(err, rawPath...)
	}
	return c.claimRaw(t.Raw.Channel, t.Name, rawPath)
}

// checkRawTime returns a validation error when raw stores the raw readings of the
// channel with key, and that channel is virtual, so the readings have no time.
func (c Checker) checkRawTime(key channel.Key, raw icdv0.Channel) error {
	ch, ok := c.channels[key]
	if !ok || !ch.Virtual || raw.Virtual {
		return nil
	}
	return validate.Errorf(
		"channel %s stores its samples, but channel %s is virtual, so its raw "+
			"readings have no time",
		raw.Name, ch.Name,
	)
}

// rawOf names the raw readings of writer, a field or tag, in an error.
func rawOf(writer string) string { return "raw readings of " + writer }

// describe names ch and its data type in an error.
func describe(ch icdv0.Channel) string {
	return "channel " + ch.Name + " of data type " + string(ch.DataType)
}

// rawMisfit returns the validation error of target, a channel that does not hold
// numbers, as the channel of raw readings.
func rawMisfit(target string) error {
	return validate.Errorf("%s cannot take raw readings", target)
}

// BoundTag is a tag with what it writes to.
type BoundTag struct {
	// Channel is the channel of the values.
	Channel icdv0.Channel
	// Raw is the channel of the values before the scale, or nil when the task does not
	// save them.
	Raw *icdv0.Channel
	// Converter converts the values with the scale of the tag, or is nil for a tag with
	// no scale.
	Converter *scale.Converter
}

// Scaler returns the Scaler of the sources of Bind and the converters of BindTag.
func (c Checker) Scaler() *scale.Scaler { return c.scaler }

// Bind returns the Source of rd, a read that passes Read and is not framed. It returns
// a validation error at the path of the problem when the ICD of rd or the channel of a
// binding does not exist, the scale of a binding does not exist, a binding has no
// channel, rd reads no messages, it reads no fields of a message, or the decoder cannot
// tell two messages apart.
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
	return newSource(rd, ic, c.channels, c.enumerations, c.scaler)
}

// BindTag returns the channels of t and the converter of its scale. It returns a
// validation error when one of them does not exist, or when t saves its raw readings
// but has no channel for them.
func (c Checker) BindTag(t Tag) (BoundTag, error) {
	at := func(err error, segments ...string) (BoundTag, error) {
		return BoundTag{}, validate.PathedError(
			err, slices.Concat(t.Path, segments)...,
		)
	}
	ch, ok := c.channels[t.Channel]
	if !ok {
		return at(validate.Errorf("channel %d does not exist", t.Channel), "channel")
	}
	bound := BoundTag{Channel: ch}
	if t.Raw != nil {
		raw, err := rawChannel(*t.Raw, "the tag", c.channels)
		if err != nil {
			return at(err, "raw", "channel")
		}
		bound.Raw = &raw
	}
	if t.Scale != nil {
		var err error
		bound.Converter, err = c.scaler.Converter(*t.Scale, ch.Name, ch.DataType)
		if err != nil {
			return at(err, "scale")
		}
	}
	return bound, nil
}

// rawChannel returns the channel of raw, the raw readings of the input that name names,
// or a validation error when raw has no channel or its channel does not exist.
func rawChannel(
	raw scale.RawReadings,
	name string,
	channels map[channel.Key]icdv0.Channel,
) (icdv0.Channel, error) {
	if raw.Channel == 0 {
		return icdv0.Channel{}, validate.Errorf(
			"%s saves its raw readings, but has no channel for them", name,
		)
	}
	ch, ok := channels[raw.Channel]
	if !ok {
		return icdv0.Channel{}, validate.Errorf(
			"channel %d does not exist", raw.Channel,
		)
	}
	return ch, nil
}

// message checks rm, at path, against its message in ic and the channels of its
// bindings, claims each channel of a binding, and returns the message, or false when ic
// lacks it. name names the read of rm in an error, or is empty for a read with no name.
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
		return icd.Message{}, false, c.missingMessage(rm, ic, name, path, keep)
	}
	fields := fieldsOf(msg.Payload)
	msgName := msg.Name
	if name == "" && len(c.icds) > 1 {
		msgName += " of ICD " + ic.Name
	}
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
			w := writerOf("a field that message "+msgName+" does not have", name)
			if err := c.claimBinding(b, w, bindingPath, keep); err != nil {
				return icd.Message{}, false, err
			}
			continue
		}
		w := writerOf("field "+f.name+" of message "+msgName, name)
		if err := c.checkBinding(b, f, w, bindingPath, keep); err != nil {
			return icd.Message{}, false, err
		}
	}
	if err := checkDisabled(rm, fields, path, keep); err != nil {
		return icd.Message{}, false, err
	}
	return msg, true, nil
}

// checkDisabled checks that rm, at path, disables no field of fields that it also
// enables. It returns the first validation error that keep, when not nil, does not go
// on past.
func checkDisabled(
	rm icd.ReadMessage,
	fields map[icd.FieldKey]field,
	path []string,
	keep func(error) bool,
) error {
	for j, b := range rm.DisabledBindings {
		if !lo.ContainsBy(rm.Bindings, func(on icd.ReadBinding) bool {
			return on.Field == b.Field
		}) {
			continue
		}
		if err := pass(keep, validate.PathedError(
			validate.Errorf(
				"field %s is enabled and disabled at the same time",
				fields[b.Field].name,
			),
			slices.Concat(
				path, []string{"disabled_bindings", strconv.Itoa(j), "field"},
			)...,
		)); err != nil {
			return err
		}
	}
	return nil
}

// missingMessage reports that ic lacks the message of rm, the read at path that name
// names, and claims each channel of its bindings. It returns the first validation error
// that keep, when not nil, does not go on past.
func (c Checker) missingMessage(
	rm icd.ReadMessage,
	ic icd.ICD,
	name string,
	path []string,
	keep func(error) bool,
) error {
	err := validate.Errorf("the ICD %s does not have the message", ic.Name)
	if name != "" {
		err = errors.Wrap(err, name)
	}
	err = validate.PathedError(err, slices.Concat(path, []string{"message"})...)
	if err = pass(keep, err); err != nil {
		return err
	}
	w := writerOf("a field of a message that the ICD "+ic.Name+" does not have", name)
	for j, b := range rm.Bindings {
		bindingPath := slices.Concat(path, []string{"bindings", strconv.Itoa(j)})
		if err = c.claimBinding(b, w, bindingPath, keep); err != nil {
			return err
		}
	}
	return nil
}

// writerOf names field, a field of the read that name names, in an error. A read with
// no name leaves only field.
func writerOf(field, name string) string {
	if name == "" {
		return field
	}
	return field + " (" + name + ")"
}

// claimBinding claims each channel of b, the binding at path of the field that writer
// names, that exists, and returns the first claim error that keep, when not nil, does
// not go on past.
func (c Checker) claimBinding(
	b icd.ReadBinding,
	writer string,
	path []string,
	keep func(error) bool,
) error {
	if ch, ok := c.channels[b.Channel]; ok {
		err := c.claim(b.Channel, writer, slices.Concat(path, []string{"channel"}))
		shared := ch.Virtual && c.virtualShared && !c.raw.Contains(b.Channel)
		if !shared {
			if err = pass(keep, err); err != nil {
				return err
			}
		}
	}
	if b.Raw == nil {
		return nil
	}
	if _, ok := c.channels[b.Raw.Channel]; !ok {
		return nil
	}
	return pass(
		keep,
		c.claimRaw(
			b.Raw.Channel, writer, slices.Concat(path, []string{"raw", "channel"}),
		),
	)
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

// checkBinding checks b, at path, against f, the field it binds, and its channels, and
// claims the channels for writer, the name of the field in an error. It returns the
// first validation error that keep, when not nil, does not go on past.
func (c Checker) checkBinding(
	b icd.ReadBinding,
	f field,
	writer string,
	path []string,
	keep func(error) bool,
) error {
	at := func(err error, segments ...string) error {
		return pass(keep, validate.PathedError(err, slices.Concat(path, segments)...))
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
	check := f.check
	if b.Scale != nil {
		check = f.checkScaled
	}
	// A binding that holds a channel reads into the data type of that channel.
	if b.DataType != nil && b.Channel == 0 {
		if err := check(*b.DataType, "data type "+string(*b.DataType)); err != nil {
			if err = at(err, "data_type"); err != nil {
				return err
			}
		}
	}
	if ch, ok := c.channels[b.Channel]; ok {
		if err := check(ch.DataType, describe(ch)); err != nil {
			if err = at(err, "channel"); err != nil {
				return err
			}
		}
	}
	if err := c.checkRaw(b, f); err != nil {
		if err = at(err, "raw", "channel"); err != nil {
			return err
		}
	}
	return c.claimBinding(b, writer, path, keep)
}

// checkRaw checks the channel that takes the raw readings of b, a binding of f.
func (c Checker) checkRaw(b icd.ReadBinding, f field) error {
	if b.Raw == nil {
		return nil
	}
	raw, ok := c.channels[b.Raw.Channel]
	if !ok {
		return nil
	}
	if err := f.checkRaw(raw.DataType, describe(raw)); err != nil {
		return err
	}
	return c.checkRawTime(b.Channel, raw)
}

// field is the part of a message field that a read checks.
type field struct {
	name string
	// unit is the unit of the decoded value, or empty.
	unit string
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

// checkScaled returns a validation error when f, read through the scale of a binding,
// cannot give samples to target, a channel of data type dt. Such a field decodes into a
// float, and the scaled value converts to any number.
func (f field) checkScaled(dt telem.DataType, target string) error {
	if !codec.Converts(f.kind, telem.Float64T, f.scaled) {
		return validate.Errorf(
			"field %s of kind %s cannot take a scale", f.name, f.kind,
		)
	}
	if !holdsNumbers(dt) {
		return validate.Errorf(
			"field %s with a scale cannot read into %s",
			f.name,
			target,
		)
	}
	return nil
}

// checkRaw returns a validation error when f, before the scale of a binding, cannot
// decode into target, a channel of data type dt for raw readings.
func (f field) checkRaw(dt telem.DataType, target string) error {
	if !holdsNumbers(dt) {
		return rawMisfit(target)
	}
	return f.check(dt, target)
}

// holdsNumbers reports whether a channel of data type dt can hold a scaled value.
func holdsNumbers(dt telem.DataType) bool {
	switch k, _ := payload.KindOf(dt); k {
	case payload.KindFloat, payload.KindInteger, payload.KindUnsigned:
		return true
	case payload.KindString, payload.KindBoolean, payload.KindTimestamp,
		payload.KindJSON, payload.KindUUID, payload.KindBytes:
		fallthrough
	default:
		return false
	}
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
				unit:      b.Units,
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
				unit:      b.Units,
				kind:      payload.Kind(f.Kind()),
				scale:     b.Scale,
				scaled:    b.Scale != 1 || b.Offset != 0,
				bitLength: b.BitLength,
			}
		}
	case icd.TextPayload:
		for _, f := range v.Fields {
			b := f.Base()
			fields[b.Key] = field{
				name: b.Name, unit: b.Units, kind: payload.KindFloat, scale: b.Scale,
			}
		}
	default:
		panic(errors.Newf("read: unknown payload variant %T", v))
	}
	return fields
}
