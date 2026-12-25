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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"go.uber.org/zap"
)

// fieldOf identifies a field of an ICD message.
type fieldOf struct {
	icd     icd.Key
	message icd.MessageKey
	field   icd.FieldKey
}

// bindings holds the reads, writes, and edge commands that the move gives a broker.
type bindings struct {
	reads  []broker.Read
	writes []broker.Write
	edge   []broker.EdgeCommand
	// plain holds the plain entries of the read tasks, disabled ones included.
	plain []PlainReadEntry
}

func retrieveAll[E gorp.Entry[uuid.UUID]](
	ctx context.Context,
	tx gorp.Tx,
) ([]E, error) {
	var out []E
	err := gorp.NewRetrieve[uuid.UUID, E]().Entries(&out).Exec(ctx, tx)
	return out, err
}

// taskBindings returns the bindings of the enabled entries, targets, and tags of the
// MQTT tasks, by broker. It leaves out a binding to no channel and a read of a field
// that its ICD lacks or that is not in a JSON payload.
func (s *Service) taskBindings(
	ctx context.Context,
	tx gorp.Tx,
) (map[broker.Key]*bindings, error) {
	out := make(map[broker.Key]*bindings)
	of := func(k broker.Key) *bindings {
		if out[k] == nil {
			out[k] = &bindings{}
		}
		return out[k]
	}
	reads, err := retrieveAll[*ReadConfig](ctx, tx)
	if err != nil {
		return nil, err
	}
	pointers, err := s.pointers(ctx, tx, reads)
	if err != nil {
		return nil, err
	}
	for _, cfg := range reads {
		if cfg.Device != nil {
			b := of(*cfg.Device)
			b.reads = append(b.reads, configReads(*cfg, pointers)...)
			for _, e := range cfg.Entries {
				if p, ok := e.Variant.(PlainReadEntry); ok {
					b.plain = append(b.plain, p)
				}
			}
		}
	}
	writes, err := retrieveAll[*WriteConfig](ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, cfg := range writes {
		if cfg.Device != nil {
			b := of(*cfg.Device)
			b.writes = append(b.writes, configWrites(*cfg)...)
		}
	}
	edges, err := retrieveAll[*EdgeConfig](ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, cfg := range edges {
		if cfg.Device != nil {
			b := of(*cfg.Device)
			b.edge = append(b.edge, configEdgeCommands(*cfg)...)
		}
	}
	return out, nil
}

// configReads returns the reads of the enabled entries of cfg.
func configReads(cfg ReadConfig, pointers map[fieldOf]string) []broker.Read {
	var out []broker.Read
	for _, e := range cfg.Entries {
		switch e := e.Variant.(type) {
		case PlainReadEntry:
			if !e.Disabled {
				out = append(out, plainReads(e, pointers)...)
			}
		case SparkplugReadEntry:
			if !e.Disabled && e.Channel != 0 {
				out = append(out, broker.Read{Variant: broker.SparkplugRead{
					Group:    e.Group,
					EdgeNode: e.EdgeNode,
					Device:   e.Device,
					Tag:      e.Tag,
					Channel:  e.Channel,
				}})
			}
		}
	}
	return out
}

func plainReads(e PlainReadEntry, pointers map[fieldOf]string) []broker.Read {
	var out []broker.Read
	for _, msg := range e.Messages {
		for _, b := range msg.Bindings {
			pointer, ok := pointers[fieldOf{icd: e.ICD, message: msg.Message, field: b.Field}]
			if !ok || b.Channel == 0 {
				continue
			}
			out = append(out, broker.Read{Variant: broker.PlainRead{
				Topic:   e.Topic,
				Message: msg.Message,
				Pointer: pointer,
				Channel: b.Channel,
			}})
		}
	}
	return out
}

// configWrites returns the writes of the enabled targets of cfg. A plain target gives
// one write for each field that a channel sets.
func configWrites(cfg WriteConfig) []broker.Write {
	var out []broker.Write
	for _, t := range cfg.Targets {
		switch t := t.Variant.(type) {
		case PlainWriteTarget:
			if t.Disabled {
				continue
			}
			for _, b := range t.Message.Bindings {
				cb, ok := b.Variant.(icd.ChannelWriteBinding)
				if ok && cb.Channel != 0 {
					out = append(out, broker.Write{Variant: broker.PlainWrite{
						Topic:   t.Topic,
						Field:   cb.Field,
						Channel: cb.Channel,
					}})
				}
			}
		case SparkplugWriteTarget:
			if key, ok := commandChannel(t); !t.Disabled && ok {
				out = append(out, broker.Write{Variant: broker.SparkplugWrite{
					Group:    t.Group,
					EdgeNode: t.EdgeNode,
					Device:   t.Device,
					Tag:      t.Tag,
					Channel:  key,
				}})
			}
		}
	}
	return out
}

// configEdgeCommands returns the edge commands of the enabled tags of cfg.
func configEdgeCommands(cfg EdgeConfig) []broker.EdgeCommand {
	var out []broker.EdgeCommand
	for _, t := range cfg.Tags {
		c, ok := t.Command.Variant.(ChannelEdgeCommand)
		if !t.Disabled && ok {
			out = append(out, broker.EdgeCommand{
				Group:    cfg.Group,
				EdgeNode: cfg.EdgeNode,
				Tag:      t.Name,
				Channel:  c.Channel,
			})
		}
	}
	return out
}

// pointers returns the JSON pointer of each field of the JSON messages of the ICDs that
// the enabled plain entries of cfgs name. An ICD that no longer exists has no fields.
func (s *Service) pointers(
	ctx context.Context,
	tx gorp.Tx,
	cfgs []*ReadConfig,
) (map[fieldOf]string, error) {
	keys := make(set.Set[icd.Key])
	for _, cfg := range cfgs {
		for _, e := range cfg.Entries {
			if p, ok := e.Variant.(PlainReadEntry); ok && !p.Disabled {
				keys.Add(p.ICD)
			}
		}
	}
	out := make(map[fieldOf]string)
	if len(keys) == 0 {
		return out, nil
	}
	var ics []icd.ICD
	if err := s.cfg.ICD.NewRetrieve().
		Where(icd.MatchKeys(keys.Slice()...)).
		SkipMissingKeys().
		Entries(&ics).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	for _, ic := range ics {
		for _, m := range ic.Messages {
			p, ok := m.Payload.Variant.(icd.JSONPayload)
			if !ok {
				continue
			}
			for _, f := range p.Fields {
				base := f.Base()
				out[fieldOf{icd: ic.Key, message: m.Key, field: base.Key}] = base.Pointer
			}
		}
	}
	return out, nil
}

// legacyBindings is a frozen copy of the channels that the Console made and stored in
// the properties of a legacy MQTT device: for each source, by pointer, and for each
// write target and edge tag. The key of a message is its topic and message key joined
// with "#". The key of a tag is its Sparkplug B IDs joined with "/". Before v0.62, the
// key of a topic was the topic alone. The key of a plain write target is its topic.
type legacyBindings struct {
	Read  map[string]legacySource `json:"read"`
	Write map[string]channel.Key  `json:"write"`
	Edge  map[string]channel.Key  `json:"edge"`
}

type legacySource struct {
	Channels map[string]channel.Key `json:"channels"`
	Index    channel.Key            `json:"index"`
}

// sparkplugNamespace starts the key of a tag. The device level is always there, and a
// tag can hold "/".
const sparkplugNamespace = "spBv1.0/"

// parseTag returns the group, edge node, device, and tag that key names, or false when
// it is not the key of a tag.
func parseTag(key string) ([]string, bool) {
	ids, ok := strings.CutPrefix(key, sparkplugNamespace)
	levels := strings.SplitN(ids, "/", 4)
	return levels, ok && len(levels) == 4
}

// storedBindings returns the bindings that the properties of the legacy device of m
// hold, in key order. The fields and targets that no task holds have their channels
// only there. A topic with no message belongs to the message of plain that messageOf
// returns. A plain write target stays out, since a write names the field that it sets,
// and the properties do not. It drops the properties, with a warning, when they do not
// decode.
func (m *move) storedBindings(plain []PlainReadEntry) bindings {
	var p legacyBindings
	if err := m.d.Properties.Unmarshal(&p); err != nil {
		m.ins.L.Warn(
			"dropped the stored channels of an MQTT device that do not decode",
			zap.String("key", m.d.Key),
			zap.String("name", m.d.Name),
			zap.Error(err),
		)
		return bindings{}
	}
	out := bindings{reads: storedReads(p.Read, plain)}
	for _, k := range slices.Sorted(maps.Keys(p.Write)) {
		if l, ok := parseTag(k); ok {
			out.writes = append(out.writes, broker.Write{Variant: broker.SparkplugWrite{
				Group:    l[0],
				EdgeNode: l[1],
				Device:   l[2],
				Tag:      l[3],
				Channel:  p.Write[k],
			}})
		}
	}
	for _, k := range slices.Sorted(maps.Keys(p.Edge)) {
		if l, ok := parseTag(k); ok {
			out.edge = append(out.edge, broker.EdgeCommand{
				Group: l[0], EdgeNode: l[1], Tag: l[3], Channel: p.Edge[k],
			})
		}
	}
	return out
}

func storedReads(
	sources map[string]legacySource,
	plain []PlainReadEntry,
) []broker.Read {
	var out []broker.Read
	for _, k := range slices.Sorted(maps.Keys(sources)) {
		src := sources[k]
		topic := k
		var message icd.MessageKey
		if t, msg, ok := strings.CutLast(k, "#"); ok {
			if key, err := uuid.Parse(msg); err == nil {
				topic, message = t, key
			}
		}
		if l, ok := parseTag(k); ok && message == uuid.Nil() {
			out = append(out, broker.Read{Variant: broker.SparkplugRead{
				Group:    l[0],
				EdgeNode: l[1],
				Device:   l[2],
				Tag:      l[3],
				Channel:  src.Channels[""],
			}})
			continue
		}
		if message == uuid.Nil() {
			message = messageOf(plain, topic, src)
		}
		for _, pointer := range slices.Sorted(maps.Keys(src.Channels)) {
			out = append(out, broker.Read{Variant: broker.PlainRead{
				Topic:   topic,
				Message: message,
				Pointer: pointer,
				Channel: src.Channels[pointer],
			}})
		}
	}
	return out
}

// messageOf returns the message that src, the channels stored under topic alone, belong
// to, as the v0.62.1 Console chose it: the message of an entry of plain on topic that
// binds one of them, or else the first message of the first entry. It returns a new key
// when no entry reads topic, since a later entry on topic takes the channels of any
// message.
func messageOf(plain []PlainReadEntry, topic string, src legacySource) icd.MessageKey {
	var messages []icd.ReadMessage
	for _, e := range plain {
		if e.Topic == topic {
			messages = append(messages, e.Messages...)
		}
	}
	if len(messages) == 0 {
		return uuid.New()
	}
	owned := set.New(append(lo.Values(src.Channels), src.Index)...)
	owned.Remove(0)
	owner, ok := lo.Find(messages, func(r icd.ReadMessage) bool {
		return slices.ContainsFunc(r.Bindings, func(b icd.ReadBinding) bool {
			return owned.Contains(b.Channel)
		})
	})
	if !ok {
		return messages[0].Message
	}
	return owner.Message
}

// bindingsOf returns the bindings of the tasks of the legacy device of m, then those
// that its properties store, that the broker can hold. It drops, with a warning,
// a binding of a missing channel, a read of a channel that another read has, a repeat
// of another binding, and an invalid binding. The first three drop with no warning for
// a stored binding.
func (m *move) bindingsOf(ctx context.Context, key broker.Key) (bindings, error) {
	var tasks bindings
	if b := m.bindings[key]; b != nil {
		tasks = *b
	}
	stored := m.storedBindings(tasks.plain)
	b := bindings{
		reads:  slices.Concat(tasks.reads, stored.reads),
		writes: slices.Concat(tasks.writes, stored.writes),
		edge:   slices.Concat(tasks.edge, stored.edge),
	}
	found, err := m.existing(ctx, &b)
	if err != nil {
		return bindings{}, err
	}
	return bindings{
		reads:  m.keepReads(b.reads, len(tasks.reads), found),
		writes: m.keepWrites(b.writes, len(tasks.writes), found),
		edge:   m.keepEdgeCommands(b.edge, len(tasks.edge), found),
	}, nil
}

// existing returns the channels of b that exist.
func (m *move) existing(
	ctx context.Context,
	b *bindings,
) (set.Set[channel.Key], error) {
	keys := make([]channel.Key, 0, len(b.reads)+len(b.writes)+len(b.edge))
	for _, r := range b.reads {
		keys = append(keys, readChannel(r))
	}
	for _, w := range b.writes {
		keys = append(keys, writeChannel(w))
	}
	for _, e := range b.edge {
		keys = append(keys, e.Channel)
	}
	var chs []channel.Channel
	if err := m.svc.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&chs).
		Exec(ctx, m.tx); err != nil {
		return nil, err
	}
	out := make(set.Set[channel.Key], len(chs))
	for _, ch := range chs {
		out.Add(ch.Key())
	}
	return out, nil
}

func readChannel(r broker.Read) channel.Key {
	switch r := r.Variant.(type) {
	case broker.PlainRead:
		return r.Channel
	case broker.SparkplugRead:
		return r.Channel
	default:
		panic(errors.Newf("mqtt: unknown read variant %T", r))
	}
}

func writeChannel(w broker.Write) channel.Key {
	switch w := w.Variant.(type) {
	case broker.PlainWrite:
		return w.Channel
	case broker.SparkplugWrite:
		return w.Channel
	default:
		panic(errors.Newf("mqtt: unknown write variant %T", w))
	}
}

// readID identifies a read by what it reads, apart from its channel.
type readID struct {
	topic, pointer              string
	message                     icd.MessageKey
	group, edgeNode, device, tg string
}

func idOfRead(r broker.Read) readID {
	switch v := r.Variant.(type) {
	case broker.PlainRead:
		return readID{topic: v.Topic, pointer: v.Pointer, message: v.Message}
	case broker.SparkplugRead:
		return readID{
			group:    v.Group,
			edgeNode: v.EdgeNode,
			device:   v.Device,
			tg:       v.Tag,
		}
	default:
		panic(errors.Newf("mqtt: unknown read variant %T", v))
	}
}

// keepReads returns the reads of in that the broker can hold. The first tasks of them
// come from tasks, and the others drop with no warning when a read before them covers
// them, or when their channel is missing or is an index channel that timed another
// channel.
func (m *move) keepReads(
	in []broker.Read,
	tasks int,
	found set.Set[channel.Key],
) []broker.Read {
	var (
		bound = make(set.Set[channel.Key])
		seen  = make(set.Set[readID])
		out   = make([]broker.Read, 0, len(in))
	)
	for i, r := range in {
		ch, id := readChannel(r), idOfRead(r)
		if i >= tasks &&
			(!found.Contains(ch) || bound.Contains(ch) || seen.Contains(id) ||
				m.indexes.Contains(ch)) {
			continue
		}
		check := func() error {
			if bound.Contains(ch) {
				return errors.New("another read has the channel")
			}
			return r.Validate()
		}
		if reason := dropReason(
			found.Contains(ch),
			seen.Contains(id),
			check,
		); reason != "" {
			m.drop("read", ch, reason)
			continue
		}
		bound.Add(ch)
		seen.Add(id)
		out = append(out, r)
	}
	return out
}

// writeID identifies a write by where it writes.
type writeID struct {
	topic                       string
	field                       icd.FieldKey
	group, edgeNode, device, tg string
}

func idOfWrite(w broker.Write) writeID {
	switch v := w.Variant.(type) {
	case broker.PlainWrite:
		return writeID{topic: v.Topic, field: v.Field}
	case broker.SparkplugWrite:
		return writeID{
			group:    v.Group,
			edgeNode: v.EdgeNode,
			device:   v.Device,
			tg:       v.Tag,
		}
	default:
		panic(errors.Newf("mqtt: unknown write variant %T", v))
	}
}

// keepWrites returns the writes of in that the broker can hold. The first tasks of them
// come from tasks, and the others drop with no warning when a write before them covers
// them or their channel is missing.
func (m *move) keepWrites(
	in []broker.Write,
	tasks int,
	found set.Set[channel.Key],
) []broker.Write {
	seen := make(set.Set[writeID])
	out := make([]broker.Write, 0, len(in))
	for i, w := range in {
		ch, id := writeChannel(w), idOfWrite(w)
		if i >= tasks && (!found.Contains(ch) || seen.Contains(id)) {
			continue
		}
		if reason := dropReason(
			found.Contains(ch),
			seen.Contains(id),
			w.Validate,
		); reason != "" {
			m.drop("write", ch, reason)
			continue
		}
		seen.Add(id)
		out = append(out, w)
	}
	return out
}

// keepEdgeCommands returns the commands of in that the broker can hold, as keepWrites
// returns writes.
func (m *move) keepEdgeCommands(
	in []broker.EdgeCommand,
	tasks int,
	found set.Set[channel.Key],
) []broker.EdgeCommand {
	type edgeID struct{ group, edgeNode, tag string }
	seen := make(set.Set[edgeID])
	out := make([]broker.EdgeCommand, 0, len(in))
	for i, e := range in {
		id := edgeID{group: e.Group, edgeNode: e.EdgeNode, tag: e.Tag}
		if i >= tasks && (!found.Contains(e.Channel) || seen.Contains(id)) {
			continue
		}
		if reason := dropReason(
			found.Contains(e.Channel),
			seen.Contains(id),
			e.Validate,
		); reason != "" {
			m.drop("edge command", e.Channel, reason)
			continue
		}
		seen.Add(id)
		out = append(out, e)
	}
	return out
}

// dropReason returns why the move drops a binding, or "" when it keeps it. found is
// whether the channel of the binding exists, and repeated whether another binding of
// its kind has the same ID.
func dropReason(found, repeated bool, validate func() error) string {
	switch {
	case !found:
		return "the channel does not exist"
	case repeated:
		return "another binding has the same place"
	}
	if err := validate(); err != nil {
		return err.Error()
	}
	return ""
}

func (m *move) drop(kind string, ch channel.Key, reason string) {
	m.ins.L.Warn(
		"dropped a binding of an MQTT device",
		zap.String("key", m.d.Key),
		zap.String("name", m.d.Name),
		zap.String("binding", kind),
		zap.Stringer("channel", ch),
		zap.String("reason", reason),
	)
}
