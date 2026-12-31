// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd

import (
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/x/set"
)

// merge returns existing with its messages replaced by imported. An imported message
// that matches an existing message by name keeps the existing key, its replies, its
// reply time, and its HTTP request, which no import format states, and each of its
// fields keeps the key of the existing field with its name. Each existing message and
// field matches once, so repeated names match in order. All other values come from
// imported, and existing messages and fields that imported does not hold are dropped,
// with each reply to a dropped message. Field identifiers and multiplexor references
// within an imported message are rewritten to the kept keys. merge does not modify its
// arguments.
func merge(existing ICD, imported []Message) ICD {
	old := make(map[string][]Message, len(existing.Messages))
	for _, m := range existing.Messages {
		old[m.Name] = append(old[m.Name], m)
	}
	messages := make([]Message, len(imported))
	kept := make(set.Set[MessageKey], len(imported))
	for i, m := range imported {
		if matches := old[m.Name]; len(matches) > 0 {
			old[m.Name] = matches[1:]
			m.Key = matches[0].Key
			m.Replies = matches[0].Replies
			m.ReplyTime = matches[0].ReplyTime
			m.HTTP = matches[0].HTTP
			m = remap(m, keepFieldKeys(&m.Payload, matches[0].Payload))
		}
		messages[i] = m
		kept.Add(m.Key)
	}
	for i, m := range messages {
		if len(m.Replies) > 0 {
			messages[i].Replies = lo.Filter(m.Replies, func(r MessageKey, _ int) bool {
				return kept.Contains(r)
			})
		}
	}
	existing.Messages = messages
	return existing
}

// keepFieldKeys gives each field of p named like a field of old that field's key. It
// returns the key that each replaced key became.
func keepFieldKeys(p *Payload, old Payload) map[FieldKey]FieldKey {
	keys := make(map[FieldKey]FieldKey)
	byName := make(map[string][]FieldKey)
	for _, b := range old.FieldBases() {
		byName[b.Name] = append(byName[b.Name], b.Key)
	}
	p.UpdateFieldBases(func(b *BaseField) {
		if matches := byName[b.Name]; len(matches) > 0 {
			byName[b.Name] = matches[1:]
			keys[b.Key] = matches[0]
			b.Key = matches[0]
		}
	})
	return keys
}

// remap rewrites the field identifier and the multiplexor references of m through the
// given key map.
func remap(
	m Message,
	fieldKeys map[FieldKey]FieldKey,
) Message {
	p, ok := m.Payload.Variant.(BinaryPayload)
	if !ok {
		return m
	}
	if p.Identifier != nil {
		if id, ok := p.Identifier.Variant.(FieldIdentifier); ok {
			if key, ok := fieldKeys[id.Field]; ok {
				id.Field = key
				p.Identifier = &Identifier{Variant: id}
			}
		}
	}
	p.Fields = slices.Clone(p.Fields)
	for i, f := range p.Fields {
		if f.Variant == nil {
			continue
		}
		base := f.Base()
		if base.Multiplexor == nil {
			continue
		}
		if key, ok := fieldKeys[*base.Multiplexor]; ok {
			base.Multiplexor = &key
			p.Fields[i].SetBase(base)
		}
	}
	m.Payload.Variant = p
	return m
}
