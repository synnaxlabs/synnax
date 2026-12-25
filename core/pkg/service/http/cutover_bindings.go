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
	"regexp"
	"slices"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	v5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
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
	// spare is true for a read that no task makes: of a disabled field, or that the
	// device stores.
	spare bool
}

// offField is a disabled field of a read endpoint from before ICDs, with its channel.
type offField struct {
	endpoint string
	pointer  string
	channel  channel.Key
}

// keepOff adds each disabled field of staged, the endpoints of the read config under
// key, that has a channel to offFields. The task binds no channel to such a field, so
// its server keeps the channel for the deploy after a person enables the field.
func (s *Service) keepOff(key uuid.UUID, staged v5.InlineRead) {
	if s.offFields == nil {
		s.offFields = make(map[uuid.UUID][]offField)
	}
	for _, e := range staged.Endpoints {
		for _, f := range e.Fields {
			if f.Disabled && f.Channel != 0 {
				s.offFields[key] = append(s.offFields[key], offField{
					endpoint: e.Key,
					pointer:  f.Pointer,
					channel:  f.Channel,
				})
			}
		}
	}
}

// offBindings returns a spare binding for each of fields, the disabled fields of cfg,
// with the request of its endpoint in icds.
func offBindings(
	cfg ReadConfig,
	fields []offField,
	icds map[icd.Key]icd.ICD,
) []binding {
	var out []binding
	for _, f := range fields {
		ep, ok := lo.Find(cfg.Endpoints, func(ep ReadEndpoint) bool {
			return ep.Key == f.endpoint
		})
		if !ok || ep.ICD == nil || ep.Request == nil {
			continue
		}
		r, ok := requestOf(icds[*ep.ICD], ep.Request.Message, ep.Request.Bindings)
		if !ok {
			continue
		}
		out = append(out, binding{
			method:  r.method,
			path:    r.path,
			query:   r.query,
			pointer: f.pointer,
			channel: f.channel,
			spare:   true,
		})
	}
	return out
}

// taskBindings returns the bindings of the enabled endpoints of the HTTP read and write
// tasks, then those of the disabled fields, by server. A binding takes the method,
// path, and query of the HTTP request of
// its ICD message, and a read field takes the pointer of its ICD field. It leaves out a
// binding to no channel, a read of a field that its ICD lacks, and an endpoint whose
// ICD lacks its request.
func (s *Service) taskBindings(
	ctx context.Context,
	tx gorp.Tx,
) (map[server.Key][]binding, error) {
	reads, writes, err := taskConfigs(ctx, tx)
	if err != nil {
		return nil, err
	}
	icds, err := s.taskICDs(ctx, tx, reads, writes)
	if err != nil {
		return nil, err
	}
	pointers := pointersOf(icds)
	out := make(map[server.Key][]binding)
	for _, cfg := range reads {
		if cfg.Device == nil {
			continue
		}
		for _, ep := range cfg.Endpoints {
			out[*cfg.Device] = append(
				out[*cfg.Device],
				readBindings(ep, icds, pointers)...,
			)
		}
	}
	for _, cfg := range writes {
		if cfg.Device == nil {
			continue
		}
		for _, ep := range cfg.Endpoints {
			out[*cfg.Device] = append(out[*cfg.Device], writeBindings(ep, icds)...)
		}
	}
	for _, cfg := range reads {
		if cfg.Device != nil {
			out[*cfg.Device] = append(
				out[*cfg.Device],
				offBindings(cfg, s.offFields[cfg.Key], icds)...,
			)
		}
	}
	return out, nil
}

// taskConfigs returns the config of each HTTP read and write task.
func taskConfigs(
	ctx context.Context,
	tx gorp.Tx,
) (reads []ReadConfig, writes []WriteConfig, err error) {
	if err = gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *ReadConfig](), &reads).
		Exec(ctx, tx); err != nil {
		return nil, nil, err
	}
	return reads, writes, gorp.BindValues(
		gorp.NewRetrieve[uuid.UUID, *WriteConfig](), &writes,
	).Exec(ctx, tx)
}

// readBindings returns the bindings of ep when it is enabled, each with the request of
// ep in icds and the pointer of its field in pointers.
func readBindings(
	ep ReadEndpoint,
	icds map[icd.Key]icd.ICD,
	pointers map[fieldOf]string,
) []binding {
	if ep.Disabled || ep.ICD == nil || ep.Request == nil {
		return nil
	}
	r, ok := requestOf(icds[*ep.ICD], ep.Request.Message, ep.Request.Bindings)
	if !ok {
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
				method:  r.method,
				path:    r.path,
				query:   r.query,
				pointer: pointer,
				channel: b.Channel,
			})
		}
	}
	return out
}

// writeBindings returns a binding for each command channel of ep when it is enabled,
// each with the request of ep in icds.
func writeBindings(ep WriteEndpoint, icds map[icd.Key]icd.ICD) []binding {
	if ep.Disabled || ep.ICD == nil || ep.Message == nil {
		return nil
	}
	r, ok := requestOf(icds[*ep.ICD], ep.Message.Message, ep.Message.Bindings)
	if !ok {
		return nil
	}
	out := make([]binding, 0, len(ep.Message.Bindings))
	for _, b := range ep.Message.Bindings {
		cb, ok := b.Variant.(icd.ChannelWriteBinding)
		if !ok || cb.Channel == 0 {
			continue
		}
		out = append(out, binding{
			method:  r.method,
			path:    r.path,
			query:   r.query,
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

// taskICDs returns the ICDs that the endpoints of reads and writes name. An ICD
// that no longer exists is absent.
func (s *Service) taskICDs(
	ctx context.Context,
	tx gorp.Tx,
	reads []ReadConfig,
	writes []WriteConfig,
) (map[icd.Key]icd.ICD, error) {
	keys := make(set.Set[icd.Key])
	for _, cfg := range reads {
		for _, ep := range cfg.Endpoints {
			if ep.ICD != nil {
				keys.Add(*ep.ICD)
			}
		}
	}
	for _, cfg := range writes {
		for _, ep := range cfg.Endpoints {
			if ep.ICD != nil {
				keys.Add(*ep.ICD)
			}
		}
	}
	return icdsOf(ctx, tx, s.cfg.ICD, keys.Slice(), nil)
}

// pointersOf returns the JSON pointer of each field of the JSON messages of icds.
func pointersOf(icds map[icd.Key]icd.ICD) map[fieldOf]string {
	out := make(map[fieldOf]string)
	for _, ic := range icds {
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
	return out
}

// bind adds the bindings of the tasks of the server stored under key to that server. It
// drops, with a warning, a binding to a missing channel, a second binding to one
// channel, and a binding that the server refuses. The first two drop with no warning
// when the binding is spare, and so does a spare one to an index channel that timed
// another channel.
func (m *move) bind(ctx context.Context, key server.Key) error {
	bindings := m.bindings[key]
	existing, err := m.existing(ctx, bindings)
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
		if b.spare && (!existing.Contains(b.channel) || bound.Contains(b.channel) ||
			m.indexes.Contains(b.channel)) {
			continue
		}
		var reason string
		switch {
		case !existing.Contains(b.channel):
			reason = "the channel does not exist"
		case bound.Contains(b.channel):
			reason = "another binding has the channel"
		}
		if reason == "" {
			var act server.Action
			if act, err = b.action(); err != nil {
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
			zap.String("path", strings.SplitN(b.path, "?", 2)[0]),
			zap.Stringer("channel", b.channel),
			zap.String("reason", reason),
		)
	}
	return nil
}

// existing returns the channels of bindings that exist.
func (m *move) existing(
	ctx context.Context,
	bindings []binding,
) (set.Set[channel.Key], error) {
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
	existing := make(set.Set[channel.Key], len(chs))
	for _, ch := range chs {
		existing.Add(ch.Key())
	}
	return existing, nil
}

// action returns the insert of b at the end of the reads or writes of a server.
func (b binding) action() (server.Action, error) {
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

// legacyReads is a frozen copy of the read properties of a legacy HTTP device: the
// channels that the Console made for each path, by pointer.
type legacyReads struct {
	Read map[string]struct {
		Channels map[string]channel.Key `json:"channels"`
	} `json:"read"`
}

var snakeBreak = regexp.MustCompile("_[a-z]")

// legacyKey returns the path or pointer that the v0.62.1 Console read from the stored
// key k. It stored the keys in snake_case and read them in camelCase.
func legacyKey(k string) string {
	return snakeBreak.ReplaceAllStringFunc(k, func(s string) string {
		return strings.ToUpper(s[1:])
	})
}

// storedReads returns a spare binding for each channel that the read properties of the
// legacy device of m hold, in key order. Its request is the first one that bound, the
// bindings of the tasks, reads from its path, or else a GET with the parameters of
// query. It drops the properties, with a warning, when they do not decode.
func (m *move) storedReads(bound []binding, query []xhttp.QueryParam) []binding {
	var p legacyReads
	if err := m.d.Properties.Unmarshal(&p); err != nil {
		m.warn("dropped the stored reads of an HTTP device that do not decode")
		return nil
	}
	var out []binding
	for _, k := range slices.Sorted(maps.Keys(p.Read)) {
		path := legacyKey(k)
		r, ok := lo.Find(bound, func(b binding) bool {
			return !b.write &&
				strings.TrimLeft(b.path, "/") == strings.TrimLeft(path, "/")
		})
		if !ok {
			r = binding{
				method: xhttp.MethodGet,
				path:   path,
				query:  lo.UniqBy(query, parameterOf),
			}
		}
		channels := p.Read[k].Channels
		for _, pointer := range slices.Sorted(maps.Keys(channels)) {
			out = append(out, binding{
				method:  r.method,
				path:    r.path,
				query:   r.query,
				pointer: legacyKey(pointer),
				channel: channels[pointer],
				spare:   true,
			})
		}
	}
	return out
}

// legacyWrites returns a write binding for each command channel of p that no binding
// in bound writes, with the parameters of query in its request. A legacy key has the
// form "METHOD /path#field".
func (m *move) legacyWrites(
	p legacyProperties,
	bound []binding,
	query []xhttp.QueryParam,
) []binding {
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
			query:   lo.UniqBy(query, parameterOf),
			channel: ch,
			field:   new(field),
			write:   true,
		})
	}
	return out
}
