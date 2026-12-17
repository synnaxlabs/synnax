// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka

import (
	"context"
	"maps"
	"slices"
	"strings"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/x/set"
	"go.uber.org/zap"
)

// fieldOf identifies a field of an ICD message.
type fieldOf struct {
	icd     icd.Key
	message icd.MessageKey
	field   icd.FieldKey
}

// taskReads returns the reads of the enabled records of the Kafka read tasks, by
// cluster. A read takes the pointer of its ICD field and no index. It leaves out a
// binding to no channel and a read of a field that its ICD lacks.
func (s *Service) taskReads(
	ctx context.Context,
	tx gorp.Tx,
) (map[cluster.Key][]cluster.Read, error) {
	var cfgs []ReadConfig
	if err := gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *ReadConfig](), &cfgs).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	pointers, err := s.pointers(ctx, tx, cfgs)
	if err != nil {
		return nil, err
	}
	out := make(map[cluster.Key][]cluster.Read)
	for _, cfg := range cfgs {
		if cfg.Device != nil {
			out[*cfg.Device] = append(out[*cfg.Device], configReads(cfg, pointers)...)
		}
	}
	return out, nil
}

// configReads returns the reads of the enabled records of cfg, leaving out a binding to
// no channel and a read of a field that pointers lacks.
func configReads(cfg ReadConfig, pointers map[fieldOf]string) []cluster.Read {
	var out []cluster.Read
	for _, t := range cfg.Topics {
		for _, r := range t.Records {
			if r.Disabled {
				continue
			}
			var recordKey *string
			if r.RecordKey != "" {
				recordKey = new(r.RecordKey)
			}
			for _, msg := range r.Messages {
				for _, b := range msg.Bindings {
					pointer, ok := pointers[fieldOf{
						icd:     r.ICD,
						message: msg.Message,
						field:   b.Field,
					}]
					if !ok || b.Channel == 0 {
						continue
					}
					out = append(out, cluster.Read{
						Topic:     t.Name,
						RecordKey: recordKey,
						Message:   msg.Message,
						Pointer:   pointer,
						Channel:   b.Channel,
					})
				}
			}
		}
	}
	return out
}

// pointers returns the JSON pointer of each field of the ICDs that the enabled records
// of cfgs name. An ICD that no longer exists has no fields.
func (s *Service) pointers(
	ctx context.Context,
	tx gorp.Tx,
	cfgs []ReadConfig,
) (map[fieldOf]string, error) {
	keys := make(set.Set[icd.Key])
	for _, cfg := range cfgs {
		for _, t := range cfg.Topics {
			for _, r := range t.Records {
				if !r.Disabled {
					keys.Add(r.ICD)
				}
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
				k := fieldOf{icd: ic.Key, message: m.Key, field: base.Key}
				out[k] = base.Pointer
			}
		}
	}
	return out, nil
}

// readsOf returns the reads of the tasks of the legacy device of m, then the reads that
// its properties store, that the cluster can hold. A read takes the index of its
// channel. It drops, with a warning, a read of a missing channel, of a channel with no
// index, of a channel that another read has, a repeat of another read, and an invalid
// read. A stored read that a task read covers drops with no warning.
func (m *move) readsOf(ctx context.Context, key cluster.Key) ([]cluster.Read, error) {
	reads := append(slices.Clone(m.reads[key]), m.storedReads()...)
	keys := make([]channel.Key, len(reads))
	for i, r := range reads {
		keys[i] = r.Channel
	}
	var chs []channel.Channel
	if err := m.svc.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&chs).
		Exec(ctx, m.tx); err != nil {
		return nil, err
	}
	indexes := make(map[channel.Key]channel.Key, len(chs))
	for _, ch := range chs {
		indexes[ch.Key()] = ch.Index()
	}
	var (
		bound = make(set.Set[channel.Key])
		seen  = make(set.Set[readID])
		out   = make([]cluster.Read, 0, len(reads))
	)
	tasks := len(m.reads[key])
	for i, r := range reads {
		k := readID{topic: r.Topic, pointer: r.Pointer, message: r.Message}
		if r.RecordKey != nil {
			k.recordKey, k.keyed = *r.RecordKey, true
		}
		if i >= tasks && (bound.Contains(r.Channel) || seen.Contains(k)) {
			continue
		}
		index, ok := indexes[r.Channel]
		r.Index = index
		if reason := dropReason(
			r,
			ok,
			bound.Contains(r.Channel),
			seen.Contains(k),
		); reason != "" {
			m.ins.L.Warn(
				"dropped a read of a Kafka device",
				zap.String("key", m.d.Key),
				zap.String("name", m.d.Name),
				zap.String("topic", r.Topic),
				zap.Stringer("channel", r.Channel),
				zap.String("reason", reason),
			)
			continue
		}
		bound.Add(r.Channel)
		seen.Add(k)
		out = append(out, r)
	}
	return out, nil
}

// legacyReads is a frozen copy of the read properties of a legacy Kafka device: the
// channels that the Console made for each message, keyed by topic, record key, and
// message joined with "#", then by pointer.
type legacyReads struct {
	Read map[string]struct {
		Channels map[string]channel.Key `json:"channels"`
	} `json:"read"`
}

// storedReads returns the reads that the read properties of the legacy device of m
// hold, in key order. It drops, with a warning, the properties when they do not decode
// and an entry whose key does not parse. A topic holds no "#", and a message key never
// does.
func (m *move) storedReads() []cluster.Read {
	var p legacyReads
	if err := m.d.Properties.Unmarshal(&p); err != nil {
		m.ins.L.Warn(
			"dropped the stored reads of a Kafka device that do not decode",
			zap.String("key", m.d.Key),
			zap.String("name", m.d.Name),
			zap.Error(err),
		)
		return nil
	}
	var out []cluster.Read
	for _, k := range slices.Sorted(maps.Keys(p.Read)) {
		topic, rest, _ := strings.Cut(k, "#")
		recordKey, msg, _ := strings.CutLast(rest, "#")
		message, err := uuid.Parse(msg)
		if err != nil {
			m.ins.L.Warn(
				"dropped a stored read of a Kafka device whose key does not parse",
				zap.String("key", m.d.Key),
				zap.String("name", m.d.Name),
				zap.String("read", k),
			)
			continue
		}
		var rk *string
		if recordKey != "" {
			rk = new(recordKey)
		}
		channels := p.Read[k].Channels
		for _, pointer := range slices.Sorted(maps.Keys(channels)) {
			out = append(out, cluster.Read{
				Topic:     topic,
				RecordKey: rk,
				Message:   message,
				Pointer:   pointer,
				Channel:   channels[pointer],
			})
		}
	}
	return out
}

// readID identifies a read by what it reads, apart from its channel.
type readID struct {
	topic, recordKey, pointer string
	keyed                     bool
	message                   icd.MessageKey
}

// dropReason returns why the device move drops r, or "" when it keeps r. found is
// whether the channel of r exists, bound whether another read has the channel, and
// repeated whether another read reads the same pointer.
func dropReason(r cluster.Read, found, bound, repeated bool) string {
	switch {
	case !found:
		return "the channel does not exist"
	case r.Index == 0:
		return "the channel has no index"
	case bound:
		return "another read has the channel"
	case repeated:
		return "another read has the pointer"
	}
	if err := r.Validate(); err != nil {
		return err.Error()
	}
	return ""
}
