// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http

import (
	"context"
	"encoding/json/v2"
	"maps"
	"slices"
	"strings"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// binding is a read field or a write endpoint of a task, before the move looks up its
// channel.
type binding struct {
	method  xhttp.Method
	path    string
	query   []xhttp.QueryParam
	pointer string
	channel channel.Key
	field   *icd.FieldKey
	write   bool
}

// taskBindings returns the bindings of the enabled endpoints of the HTTP read and write
// tasks, by server. A read field takes the pointer of its ICD field. It leaves out a
// binding to no channel and a read of a field that its ICD lacks.
func (s *Service) taskBindings(
	ctx context.Context,
	tx gorp.Tx,
) (map[server.Key][]binding, error) {
	var (
		reads  []ReadConfig
		writes []WriteConfig
	)
	if err := gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *ReadConfig](), &reads).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	if err := gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *WriteConfig](), &writes).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	pointers, err := s.pointers(ctx, tx, reads)
	if err != nil {
		return nil, err
	}
	out := make(map[server.Key][]binding)
	for _, cfg := range reads {
		if cfg.Device == nil {
			continue
		}
		for _, ep := range cfg.Endpoints {
			out[*cfg.Device] = append(out[*cfg.Device], readBindings(ep, pointers)...)
		}
	}
	for _, cfg := range writes {
		if cfg.Device == nil {
			continue
		}
		for _, ep := range cfg.Endpoints {
			out[*cfg.Device] = append(out[*cfg.Device], writeBindings(ep)...)
		}
	}
	return out, nil
}

// readBindings returns the bindings of ep when it is enabled, each with the pointer of
// its field in pointers.
func readBindings(ep ReadEndpoint, pointers map[fieldOf]string) []binding {
	if ep.Disabled || ep.ICD == nil {
		return nil
	}
	var out []binding
	for _, msg := range ep.Messages {
		for _, b := range msg.Bindings {
			pointer, ok := pointers[fieldOf{
				icd:     *ep.ICD,
				message: msg.Message,
				field:   b.Field,
			}]
			if !ok || b.Channel == 0 {
				continue
			}
			out = append(out, binding{
				method:  ep.Method,
				path:    ep.Path,
				query:   ep.QueryParams,
				pointer: pointer,
				channel: b.Channel,
			})
		}
	}
	return out
}

// writeBindings returns a binding for each command channel of ep when it is enabled.
func writeBindings(ep WriteEndpoint) []binding {
	if ep.Disabled || ep.Message == nil {
		return nil
	}
	out := make([]binding, 0, len(ep.Message.Bindings))
	for _, b := range ep.Message.Bindings {
		cb, ok := b.Variant.(icd.ChannelWriteBinding)
		if !ok || cb.Channel == 0 {
			continue
		}
		out = append(out, binding{
			method:  ep.Method,
			path:    ep.Path,
			query:   ep.QueryParams,
			channel: cb.Channel,
			field:   new(cb.Field),
			write:   true,
		})
	}
	return out
}

// fieldOf identifies a field of an ICD message.
type fieldOf struct {
	icd     icd.Key
	message icd.MessageKey
	field   icd.FieldKey
}

// pointers returns the JSON pointer of each field of the ICDs that the enabled
// endpoints of reads name. An ICD that no longer exists has no fields.
func (s *Service) pointers(
	ctx context.Context,
	tx gorp.Tx,
	reads []ReadConfig,
) (map[fieldOf]string, error) {
	keys := make(set.Set[icd.Key])
	for _, cfg := range reads {
		for _, ep := range cfg.Endpoints {
			if !ep.Disabled && ep.ICD != nil {
				keys.Add(*ep.ICD)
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

// bind adds the bindings of the tasks of the server stored under key to that server. A
// read takes the index of its channel. It drops, with a warning, a binding to a missing
// channel, a read of a channel with no index, a second binding to one channel, and a
// binding that the server refuses.
func (m *move) bind(ctx context.Context, key server.Key) error {
	bindings := m.bindings[key]
	indexes, err := m.indexes(ctx, bindings)
	if err != nil {
		return err
	}
	reads, writes := make(set.Set[channel.Key]), make(set.Set[channel.Key])
	w := m.svc.Servers.NewWriter(m.tx)
	for _, b := range bindings {
		bound := reads
		if b.write {
			bound = writes
		}
		index, ok := indexes[b.channel]
		var reason string
		switch {
		case !ok:
			reason = "the channel does not exist"
		case !b.write && index == 0:
			reason = "the channel has no index"
		case bound.Contains(b.channel):
			reason = "another binding has the channel"
		}
		if reason == "" {
			var act server.Action
			if act, err = b.action(index); err != nil {
				return err
			}
			if _, err = w.Apply(ctx, key, act); err == nil {
				bound.Add(b.channel)
				continue
			}
			if !errors.Is(err, validate.ErrValidation) {
				return err
			}
			reason = err.Error()
		}
		m.ins.L.Warn(
			"dropped a binding of an HTTP device",
			zap.String("key", m.d.Key),
			zap.String("name", m.d.Name),
			zap.String("path", b.path),
			zap.Stringer("channel", b.channel),
			zap.String("reason", reason),
		)
	}
	return nil
}

// indexes returns the index of the channel of each binding, keyed by channel. A
// missing channel has no entry.
func (m *move) indexes(
	ctx context.Context,
	bindings []binding,
) (map[channel.Key]channel.Key, error) {
	keys := make([]channel.Key, len(bindings))
	for i, b := range bindings {
		keys[i] = b.channel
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
	return indexes, nil
}

// action returns the insert of b at the end of the reads or writes of a server, with
// index as the index of a read.
func (b binding) action(index channel.Key) (server.Action, error) {
	var value any = server.Write{
		Key:     b.channel.String(),
		Request: server.Request{Method: b.method, Path: b.path, Query: b.query},
		Channel: b.channel,
		Field:   b.field,
	}
	list := "writes"
	if !b.write {
		list = "reads"
		value = server.Read{
			Key: b.channel.String(),
			Request: server.ReadRequest{
				Method: b.method,
				Path:   b.path,
				Query:  b.query,
			},
			Pointer: b.pointer,
			Index:   index,
			Channel: b.channel,
		}
	}
	// A list insert reads the key of its value only from a JSON object.
	encoded, err := json.Marshal(value)
	if err != nil {
		return server.Action{}, err
	}
	var obj map[string]any
	if err := json.Unmarshal(encoded, &obj); err != nil {
		return server.Action{}, err
	}
	return server.NewInsertAction(server.InsertPayload{
		Path:  []string{list},
		Value: obj,
		// No entry has an empty key, so the entry goes last.
		After: new(""),
	}), nil
}

// legacyWrites returns a write binding for each command channel of p that no binding
// in bound writes. A legacy key has the form "METHOD /path#field".
func (m *move) legacyWrites(p legacyProperties, bound []binding) []binding {
	taken := make(set.Set[channel.Key])
	for _, b := range bound {
		if b.write {
			taken.Add(b.channel)
		}
	}
	keys := slices.Sorted(maps.Keys(p.Write))
	out := make([]binding, 0, len(keys))
	for _, k := range keys {
		ch := p.Write[k]
		if ch == 0 || taken.Contains(ch) {
			continue
		}
		method, rest, ok := strings.Cut(k, " ")
		i := strings.LastIndex(rest, "#")
		if !ok || i < 0 {
			m.warn("dropped a command channel of an HTTP device with an invalid key")
			continue
		}
		field, err := uuid.Parse(rest[i+1:])
		if err != nil {
			m.warn("dropped a command channel of an HTTP device with an invalid field")
			continue
		}
		taken.Add(ch)
		out = append(out, binding{
			method:  xhttp.Method(method),
			path:    rest[:i],
			channel: ch,
			field:   new(field),
			write:   true,
		})
	}
	return out
}
