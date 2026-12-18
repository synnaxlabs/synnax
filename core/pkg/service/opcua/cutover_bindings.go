// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package opcua

import (
	"context"
	"maps"
	"slices"
	"strings"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/versions"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/versions/legacy"
	v2 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v3"
	configlegacy "github.com/synnaxlabs/synnax/pkg/service/task/config/legacy"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/task/versions"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// legacyField binds a member of the structure value of a node to a channel.
type legacyField struct {
	NodeID  string      `json:"node_id"`
	Field   string      `json:"field"`
	Channel channel.Key `json:"channel"`
}

// legacyRead holds the read bindings of a legacy OPC UA device. The Console wrote each
// key of Channels, a node ID, in snake case, so a key alone loses the case of its node.
type legacyRead struct {
	Channels map[string]channel.Key `json:"channels"`
	Fields   []legacyField          `json:"fields"`
}

type legacyWrite struct {
	Channels map[string]channel.Key `json:"channels"`
}

// binding is a read or write binding of a legacy device, before the move looks up its
// channel.
type binding struct {
	node, field string
	channel     channel.Key
	write       bool
}

func legacyBindings(p legacyProperties, nodes map[slot][]string) []binding {
	out := make(
		[]binding,
		0,
		len(p.Read.Channels)+len(p.Read.Fields)+len(p.Write.Channels),
	)
	for _, key := range slices.Sorted(maps.Keys(p.Read.Channels)) {
		ch := p.Read.Channels[key]
		out = append(
			out,
			binding{node: nodeOf(key, nodes[slot{channel: ch}]), channel: ch},
		)
	}
	for _, f := range p.Read.Fields {
		out = append(out, binding{node: f.NodeID, field: f.Field, channel: f.Channel})
	}
	for _, key := range slices.Sorted(maps.Keys(p.Write.Channels)) {
		ch := p.Write.Channels[key]
		out = append(out, binding{
			node:    nodeOf(key, nodes[slot{write: true, channel: ch}]),
			channel: ch,
			write:   true,
		})
	}
	return out
}

// slot is a channel that the reads or the writes of a device bind.
type slot struct {
	write   bool
	channel channel.Key
}

// taskNodes returns the node IDs that the channels of the OPC UA read and write tasks
// bind, by the server key that the move gives each device, and by slot. It leaves out
// reads of a structure field.
func taskNodes(
	ctx context.Context,
	tx gorp.Tx,
) (map[server.Key]map[slot][]string, error) {
	reads, writes, err := taskConfigs(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := make(map[server.Key]map[slot][]string)
	add := func(srv *server.Key, s slot, node string) {
		if srv == nil || node == "" {
			return
		}
		dev := *srv
		if out[dev] == nil {
			out[dev] = make(map[slot][]string)
		}
		if !slices.Contains(out[dev][s], node) {
			out[dev][s] = append(out[dev][s], node)
		}
	}
	for _, cfg := range reads {
		for _, ch := range cfg.Channels {
			if ch.Field == "" {
				add(cfg.Device, slot{channel: ch.Channel}, ch.NodeID)
			}
		}
	}
	for _, cfg := range writes {
		for _, ch := range cfg.Channels {
			add(cfg.Device, slot{write: true, channel: ch.CmdChannel}, ch.NodeID)
		}
	}
	return out, nil
}

// taskConfigs returns the configs of the OPC UA read and write tasks that are not
// snapshots. Before the task migration moves the configs into their tables, it decodes
// each inline config as its table decodes a legacy config, and skips one that does not
// decode: the task migration quarantines it.
func taskConfigs(
	ctx context.Context,
	tx gorp.Tx,
) ([]ReadConfig, []WriteConfig, error) {
	tasks, err := taskversions.Unmigrated(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	snapshots := make(set.Set[uuid.UUID])
	reads := make([]ReadConfig, 0, len(tasks))
	writes := make([]WriteConfig, 0, len(tasks))
	for _, t := range tasks {
		if t.Snapshot {
			snapshots.Add(t.Key)
			continue
		}
		switch t.Type {
		case "opc_read":
			c, ok := decodeLegacy(ctx, legacy.Read, versions.ReadConfigLadder, t.Config)
			if ok {
				reads = append(reads, c)
			}
		case "opc_write":
			c, ok := decodeLegacy(
				ctx, configlegacy.Rewrite{}, versions.WriteConfigLadder, t.Config,
			)
			if ok {
				writes = append(writes, c)
			}
		}
	}
	// The stored configs hold legacy device keys until the v3 migrations run, after the
	// move.
	var (
		storedReads  []v2.ReadConfig
		storedWrites []v2.WriteConfig
	)
	if err := gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *v2.ReadConfig]().
		Where(gorp.Match(func(_ gorp.Context, c *v2.ReadConfig) (bool, error) {
			return !snapshots.Contains(c.Key), nil
		})), &storedReads).
		Exec(ctx, tx); err != nil {
		return nil, nil, err
	}
	if err := gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *v2.WriteConfig]().
		Where(gorp.Match(func(_ gorp.Context, c *v2.WriteConfig) (bool, error) {
			return !snapshots.Contains(c.Key), nil
		})), &storedWrites).
		Exec(ctx, tx); err != nil {
		return nil, nil, err
	}
	for _, c := range storedReads {
		next, err := v3.MigrateReadConfig(ctx, c)
		if err != nil {
			return nil, nil, err
		}
		reads = append(reads, next)
	}
	for _, c := range storedWrites {
		next, err := v3.MigrateWriteConfig(ctx, c)
		if err != nil {
			return nil, nil, err
		}
		writes = append(writes, next)
	}
	return reads, writes, nil
}

func decodeLegacy[E any](
	ctx context.Context,
	rewrite configlegacy.Rewrite,
	ladder imex.Ladder[E],
	data msgpack.EncodedJSON,
) (E, bool) {
	if rewrite.Validate != nil && rewrite.Validate(data) != nil {
		var zero E
		return zero, false
	}
	e, err := ladder.Decode(ctx, ladder.First, rewrite.Apply(data))
	return e, err == nil
}

// nodeOf returns the node ID of the channel map key, given the nodes that tasks bind to
// its channel. When tasks name more than one node, it prefers those whose camel case
// matches camel(key), then the smallest. With no task node it returns camel(key).
func nodeOf(key string, nodes []string) string {
	want := camel(key)
	best, bestMatch := "", false
	for _, n := range nodes {
		match := camel(n) == want
		if best == "" || (match && !bestMatch) || (match == bestMatch && n < best) {
			best, bestMatch = n, match
		}
	}
	if best == "" {
		return want
	}
	return best
}

// camel returns the node ID that the Console read back from the snake case key s.
func camel(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '_' && i+1 < len(s) && s[i+1] >= 'a' && s[i+1] <= 'z' {
			b.WriteByte(s[i+1] - 'a' + 'A')
			i++
			continue
		}
		b.WriteByte(s[i])
	}
	c := b.String()
	if len(c) > 0 && isUpper(c[0]) && (len(c) == 1 || !isUpper(c[1])) {
		return string(c[0]-'A'+'a') + c[1:]
	}
	return c
}

func isUpper(c byte) bool { return c >= 'A' && c <= 'Z' }

// bind adds the bindings of the legacy device d to the server stored under key. A read
// takes the index of its channel. A binding whose node ID names its namespace by index
// waits in the unresolved list. It drops, with a warning, a binding to a missing
// channel, a read of a channel with no index, a second binding to one channel, and a
// binding that the server refuses.
func (m move) bind(
	ctx context.Context,
	d device.Device,
	p legacyProperties,
	key server.Key,
) error {
	bindings := legacyBindings(p, m.nodes[device.TypedKey(d.Key)])
	indexes, err := m.indexes(ctx, bindings)
	if err != nil {
		return err
	}
	reads, writes, unresolved := set.Set[channel.Key]{}, set.Set[channel.Key]{},
		set.Set[channel.Key]{}
	w := m.svc.Servers.NewWriter(m.tx)
	for _, b := range bindings {
		index, ok := indexes[b.channel]
		// The unresolved list keys reads and writes alike, by channel.
		bound := []set.Set[channel.Key]{reads}
		if b.write {
			bound[0] = writes
		}
		if b.list() == "unresolved" {
			bound = append(bound, unresolved)
		}
		var reason string
		switch {
		case !ok:
			reason = "the channel does not exist"
		case !b.write && index == 0:
			reason = "the channel has no index"
		case slices.ContainsFunc(bound, func(s set.Set[channel.Key]) bool {
			return s.Contains(b.channel)
		}):
			reason = "another binding has the channel"
		}
		if reason == "" {
			_, err = w.Apply(ctx, key, b.action(index))
			if err == nil {
				for _, s := range bound {
					s.Add(b.channel)
				}
				continue
			}
			if !errors.Is(err, validate.ErrValidation) {
				return err
			}
			reason = err.Error()
		}
		m.ins.L.Warn(
			"dropped a binding of an OPC UA device",
			zap.String("key", d.Key),
			zap.String("name", d.Name),
			zap.String("node", b.node),
			zap.Stringer("channel", b.channel),
			zap.String("reason", reason),
		)
	}
	return nil
}

// indexes returns the index of the channel of each binding, keyed by channel. A
// missing channel has no entry.
func (m move) indexes(
	ctx context.Context,
	bindings []binding,
) (map[channel.Key]channel.Key, error) {
	keys := make([]channel.Key, len(bindings))
	for i, b := range bindings {
		keys[i] = b.channel
	}
	var chs []channel.Channel
	if err := m.cfg.Channel.NewRetrieve().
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

// action returns the insert of b into the reads, writes, or unresolved list of a
// server, with index as the index of a read.
func (b binding) action(index channel.Key) server.Action {
	value := map[string]any{
		"key":     b.channel.String(),
		"node":    b.node,
		"channel": b.channel,
	}
	if !b.write {
		value["field"] = b.field
		value["index"] = index
	}
	list := b.list()
	if list == "unresolved" {
		value["kind"] = "write"
		if !b.write {
			value["kind"] = "read"
		}
	}
	return server.NewInsertAction(server.InsertPayload{
		Path:  []string{list},
		Value: value,
	})
}

// list returns the list of a server that b goes in. A binding whose node ID names its
// namespace by index goes in the unresolved list.
func (b binding) list() string {
	node := strings.ToLower(b.node)
	if strings.HasPrefix(node, "ns=") && !strings.HasPrefix(node, "ns=0;") {
		return "unresolved"
	}
	if b.write {
		return "writes"
	}
	return "reads"
}
