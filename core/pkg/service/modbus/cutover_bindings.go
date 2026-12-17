// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package modbus

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/versions"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/versions/legacy"
	configlegacy "github.com/synnaxlabs/synnax/pkg/service/task/config/legacy"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/task/versions"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// location is a comparable form of the value that a binding reads or writes.
type location struct {
	write    bool
	table    server.LocationType
	address  uint16
	value    server.ValueType
	dataType telem.NumericDataType
	bit      uint8
}

// taskOverride holds the byte order and string length that a task channel gives its
// value.
type taskOverride struct {
	bytesSwapped, wordsSwapped *bool
	length                     uint16
}

func (o taskOverride) equal(other taskOverride) bool {
	eq := func(a, b *bool) bool {
		return (a == nil) == (b == nil) && (a == nil || *a == *b)
	}
	return eq(o.bytesSwapped, other.bytesSwapped) &&
		eq(o.wordsSwapped, other.wordsSwapped) &&
		o.length == other.length
}

type prefix struct {
	name  string
	table server.LocationType
	value server.ValueType
}

// The 0.59 to 0.62 Console and Python client name each channel map key by these
// prefixes, then the address, then the data type or bit.
var (
	readPrefixes = []prefix{
		{"coil-input", server.CoilLocationType, ""},
		{"discrete-input", server.DiscreteInputLocationType, ""},
		{"holding-register-input", holding, server.WholeValueType},
		{"register-input", input, server.WholeValueType},
		{"holding-register-bit-input", holding, server.BitValueType},
		{"register-bit-input", input, server.BitValueType},
	}
	writePrefixes = []prefix{
		{"coil-output", server.CoilLocationType, ""},
		{"holding-register-output", holding, server.WholeValueType},
		{"holding-register-bit-output", holding, server.BitValueType},
	}
)

const (
	holding = server.HoldingRegisterLocationType
	input   = server.InputRegisterLocationType
)

// parseKey returns the location that the channel map key names. typed is false for a
// whole register value whose key has no data type. ok is false when key does not parse.
func parseKey(key string, write bool) (loc location, typed, ok bool) {
	prefixes := readPrefixes
	if write {
		prefixes = writePrefixes
	}
	key = strings.ReplaceAll(key, "_", "-")
	for _, p := range prefixes {
		rest, found := strings.CutPrefix(key, p.name+"-")
		if !found {
			continue
		}
		parts := strings.Split(rest, "-")
		addr, err := strconv.ParseUint(parts[0], 10, 16)
		if err != nil || len(parts) > 2 {
			return loc, false, false
		}
		loc = location{
			write:   write,
			table:   p.table,
			address: uint16(addr),
			value:   p.value,
		}
		switch {
		case p.value == "":
			return loc, true, len(parts) == 1
		case len(parts) == 1:
			return loc, false, p.value == server.WholeValueType
		case p.value == server.BitValueType:
			bit, err := strconv.ParseUint(parts[1], 10, 8)
			loc.bit = uint8(bit)
			return loc, true, err == nil
		case parts[1] == "string":
			loc.value = server.StringValueType
			return loc, true, !write
		default:
			loc.dataType = telem.NumericDataType(parts[1])
			return loc, true, loc.dataType.IsValid()
		}
	}
	return loc, false, false
}

// overrideSet holds the overrides that the task channels of one value give it.
type overrideSet struct{ enabled, disabled []taskOverride }

// used returns the overrides of the enabled task channels, or of the disabled ones when
// no enabled channel names the value.
func (s overrideSet) used() []taskOverride {
	if len(s.enabled) > 0 {
		return s.enabled
	}
	return s.disabled
}

// taskOverrides returns the overrides that each Modbus read and write task channel
// gives its value, by server and location.
func taskOverrides(
	ctx context.Context,
	tx gorp.Tx,
) (map[server.Key]map[location]overrideSet, error) {
	reads, writes, err := taskConfigs(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := make(map[server.Key]map[location]overrideSet)
	add := func(srv *server.Key, loc location, o taskOverride, disabled bool) {
		if srv == nil {
			return
		}
		if out[*srv] == nil {
			out[*srv] = make(map[location]overrideSet)
		}
		s := out[*srv][loc]
		if disabled {
			s.disabled = append(s.disabled, o)
		} else {
			s.enabled = append(s.enabled, o)
		}
		out[*srv][loc] = s
	}
	for _, cfg := range reads {
		for _, ch := range cfg.Channels {
			if loc, o, disabled, ok := readOverride(ch); ok {
				add(cfg.Device, loc, o, disabled)
			}
		}
	}
	for _, cfg := range writes {
		for _, ch := range cfg.Channels {
			if loc, o, disabled, ok := writeOverride(ch); ok {
				add(cfg.Device, loc, o, disabled)
			}
		}
	}
	return out, nil
}

// taskConfigs returns the configs of the Modbus read and write tasks that are not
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
		case "modbus_read":
			c, ok := decodeLegacy(ctx, legacy.Read, versions.ReadConfigLadder, t.Config)
			if ok {
				reads = append(reads, c)
			}
		case "modbus_write":
			c, ok := decodeLegacy(
				ctx, legacy.Write, versions.WriteConfigLadder, t.Config,
			)
			if ok {
				writes = append(writes, c)
			}
		}
	}
	var (
		storedReads  []ReadConfig
		storedWrites []WriteConfig
	)
	if err := gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *ReadConfig]().
		Where(gorp.Match(func(_ gorp.Context, c *ReadConfig) (bool, error) {
			return !snapshots.Contains(c.Key), nil
		})), &storedReads).
		Exec(ctx, tx); err != nil {
		return nil, nil, err
	}
	if err := gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *WriteConfig]().
		Where(gorp.Match(func(_ gorp.Context, c *WriteConfig) (bool, error) {
			return !snapshots.Contains(c.Key), nil
		})), &storedWrites).
		Exec(ctx, tx); err != nil {
		return nil, nil, err
	}
	return append(reads, storedReads...), append(writes, storedWrites...), nil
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

func wholeLocation(t server.LocationType, addr uint16, v RegisterValue) location {
	return location{
		table:    t,
		address:  addr,
		value:    server.WholeValueType,
		dataType: telem.NumericDataType(v.DataType),
	}
}

func bitLocation(t server.LocationType, addr uint16, bit uint8) location {
	return location{table: t, address: addr, value: server.BitValueType, bit: bit}
}

func readOverride(ch ReadChannel) (loc location, o taskOverride, disabled, ok bool) {
	str := func(t server.LocationType, addr uint16) location {
		return location{table: t, address: addr, value: server.StringValueType}
	}
	switch v := ch.Variant.(type) {
	case CoilReadChannel:
		return location{table: server.CoilLocationType, address: v.Address},
			o, v.Disabled, true
	case DiscreteInputReadChannel:
		return location{table: server.DiscreteInputLocationType, address: v.Address},
			o, v.Disabled, true
	case HoldingRegisterBitReadChannel:
		return bitLocation(holding, v.Address, v.Bit), o, v.Disabled, true
	case InputRegisterBitReadChannel:
		return bitLocation(input, v.Address, v.Bit), o, v.Disabled, true
	case HoldingRegisterReadChannel:
		return wholeLocation(holding, v.Address, v.RegisterValue),
			taskOverride{bytesSwapped: v.BytesSwapped, wordsSwapped: v.WordsSwapped},
			v.Disabled, true
	case InputRegisterReadChannel:
		return wholeLocation(input, v.Address, v.RegisterValue),
			taskOverride{bytesSwapped: v.BytesSwapped, wordsSwapped: v.WordsSwapped},
			v.Disabled, true
	case HoldingRegisterStringReadChannel:
		return str(holding, v.Address),
			taskOverride{bytesSwapped: v.BytesSwapped, length: v.Length},
			v.Disabled, true
	case InputRegisterStringReadChannel:
		return str(input, v.Address),
			taskOverride{bytesSwapped: v.BytesSwapped, length: v.Length},
			v.Disabled, true
	}
	return loc, o, false, false
}

func writeOverride(ch WriteChannel) (loc location, o taskOverride, disabled, ok bool) {
	switch v := ch.Variant.(type) {
	case CoilWriteChannel:
		loc = location{table: server.CoilLocationType, address: v.Address}
		disabled = v.Disabled
	case HoldingRegisterWriteChannel:
		loc = wholeLocation(holding, v.Address, v.RegisterValue)
		o = taskOverride{bytesSwapped: v.BytesSwapped, wordsSwapped: v.WordsSwapped}
		disabled = v.Disabled
	case HoldingRegisterBitWriteChannel:
		loc = bitLocation(holding, v.Address, v.Bit)
		disabled = v.Disabled
	default:
		return loc, o, false, false
	}
	loc.write = true
	return loc, o, disabled, true
}

// binding is a channel map entry of a legacy device.
type binding struct {
	key     string
	loc     location
	typed   bool
	channel channel.Key
}

// bind adds the channel maps of the legacy device d, with properties p, to the server
// stored under key as bindings. A read takes the index of its channel. A binding that
// does not give one valid value drops with a warning.
func (m move) bind(
	ctx context.Context,
	d device.Device,
	p legacyProperties,
	key server.Key,
) error {
	bindings := m.parse(d, p)
	chs, err := m.channels(ctx, bindings)
	if err != nil {
		return err
	}
	kept, order := m.slot(d, key, bindings, chs)
	return m.apply(ctx, d, key, chs, kept, order)
}

// parse returns the bindings of the channel maps of d whose keys name a location.
func (m move) parse(d device.Device, p legacyProperties) []binding {
	var bindings []binding
	for _, write := range []bool{false, true} {
		entries := p.Read.Channels
		if write {
			entries = p.Write.Channels
		}
		for _, k := range slices.Sorted(maps.Keys(entries)) {
			b := binding{key: k, channel: entries[k]}
			var ok bool
			if b.loc, b.typed, ok = parseKey(k, write); !ok {
				m.drop(d, b, "the key does not name a location")
				continue
			}
			bindings = append(bindings, b)
		}
	}
	return bindings
}

// slot keeps the binding of the highest rank for each slot, and returns the slots in
// the order to apply them.
func (m move) slot(
	d device.Device,
	key server.Key,
	bindings []binding,
	chs map[channel.Key]channel.Channel,
) (map[location]binding, []location) {
	// One write sets each address, so writes share a slot across data types.
	kept := make(map[location]binding, len(bindings))
	var order []location
	for _, b := range bindings {
		ch, ok := chs[b.channel]
		if !ok {
			m.drop(d, b, "the channel does not exist")
			continue
		}
		if !b.typed {
			b.loc.dataType = m.taskDataType(key, b.loc)
			if b.loc.dataType == "" {
				b.loc.dataType = telem.NumericDataType(ch.DataType)
			}
			if !b.loc.dataType.IsValid() {
				m.drop(d, b, "the channel does not hold numbers")
				continue
			}
		}
		slot := b.loc
		if slot.write {
			slot.dataType = ""
		}
		prev, found := kept[slot]
		if found && m.rank(key, prev) >= m.rank(key, b) {
			m.drop(d, b, "another key names the address")
			continue
		}
		if found {
			m.drop(d, prev, "another key names the address")
		} else {
			order = append(order, slot)
		}
		kept[slot] = b
	}
	// A server refuses a slot that overlaps one it holds, so the higher rank goes
	// first.
	slices.SortStableFunc(order, func(a, b location) int {
		return m.rank(key, kept[b]) - m.rank(key, kept[a])
	})
	return kept, order
}

// apply adds the kept bindings to the server stored under key, in order. A binding
// that the server refuses drops with a warning.
func (m move) apply(
	ctx context.Context,
	d device.Device,
	key server.Key,
	chs map[channel.Key]channel.Channel,
	kept map[location]binding,
	order []location,
) error {
	w := m.svc.Servers.NewWriter(m.tx)
	var cfg server.Server
	for _, loc := range order {
		b := kept[loc]
		next, reason := m.add(key, cfg, b, chs[b.channel].Index())
		if reason == "" {
			set := server.SetPayload{Path: []string{"reads"}, Value: next.Reads}
			if b.loc.write {
				set = server.SetPayload{Path: []string{"writes"}, Value: next.Writes}
			}
			err := w.Apply(ctx, key, server.NewSetAction(set))
			if err == nil {
				cfg = next
				continue
			}
			if !errors.Is(err, validate.ErrValidation) {
				return err
			}
			reason = err.Error()
		}
		m.drop(d, b, reason)
	}
	return nil
}

// taskDataType returns the data type that the task channels at the table and address
// of loc give it, enabled ones first. It returns "" when none do or they disagree.
func (m move) taskDataType(srv server.Key, loc location) telem.NumericDataType {
	enabled := set.Set[telem.NumericDataType]{}
	disabled := set.Set[telem.NumericDataType]{}
	for l, s := range m.overrides[srv] {
		want := loc
		want.dataType = l.dataType
		if l != want {
			continue
		}
		if len(s.enabled) > 0 {
			enabled.Add(l.dataType)
		} else {
			disabled.Add(l.dataType)
		}
	}
	types := enabled
	if len(types) == 0 {
		types = disabled
	}
	if len(types) != 1 {
		return ""
	}
	return slices.Collect(maps.Keys(types))[0]
}

// rank orders the keys that name one slot. A key whose value an enabled task channel
// names wins, then one that a disabled task channel names, then a key with a data type.
func (m move) rank(srv server.Key, b binding) int {
	r := 0
	switch s := m.overrides[srv][b.loc]; {
	case len(s.enabled) > 0:
		r += 4
	case len(s.disabled) > 0:
		r += 2
	}
	if b.typed {
		r++
	}
	return r
}

func (m move) channels(
	ctx context.Context,
	bindings []binding,
) (map[channel.Key]channel.Channel, error) {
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
	out := make(map[channel.Key]channel.Channel, len(chs))
	for _, ch := range chs {
		out[ch.Key()] = ch
	}
	return out, nil
}

// add returns cfg with b added, or a reason that b cannot be added.
func (m move) add(
	srv server.Key,
	cfg server.Server,
	b binding,
	index channel.Key,
) (server.Server, string) {
	var o taskOverride
	overrides := m.overrides[srv][b.loc].used()
	disagree := len(overrides) > 0 && slices.ContainsFunc(
		overrides[1:],
		func(x taskOverride) bool { return !x.equal(overrides[0]) },
	)
	switch {
	case disagree:
		return cfg, "the task channels of the value disagree"
	case len(overrides) > 0:
		o = overrides[0]
	case b.loc.value == server.StringValueType:
		return cfg, "no task channel gives the length of the string"
	}
	if b.loc.write {
		cfg.Writes = append(slices.Clip(cfg.Writes), b.write(o))
		return cfg, ""
	}
	if index == 0 {
		return cfg, "the channel has no index"
	}
	cfg.Reads = append(slices.Clip(cfg.Reads), server.Read{
		Key:      b.channel.String(),
		Location: b.location(o),
		Index:    index,
		Channel:  b.channel,
	})
	return cfg, ""
}

func (m move) drop(d device.Device, b binding, reason string) {
	m.ins.L.Warn(
		"dropped a binding of a Modbus device",
		zap.String("key", d.Key),
		zap.String("name", d.Name),
		zap.String("binding", b.key),
		zap.Stringer("channel", b.channel),
		zap.String("reason", reason),
	)
}

func (b binding) number(o taskOverride) server.Number {
	return server.Number{
		DataType:     b.loc.dataType,
		BytesSwapped: o.bytesSwapped,
		WordsSwapped: o.wordsSwapped,
	}
}

func (b binding) location(o taskOverride) server.Location {
	base := server.BaseLocation{Address: b.loc.address}
	var value server.Value
	switch b.loc.value {
	case "":
		// A coil or a discrete input holds no value.
	case server.BitValueType:
		value.Variant = server.BitValue{Bit: b.loc.bit}
	case server.StringValueType:
		value.Variant = server.StringValue{
			Length:       o.length,
			BytesSwapped: o.bytesSwapped,
		}
	case server.WholeValueType:
		value.Variant = server.WholeValue{Number: b.number(o)}
	default:
		panic("unknown Modbus value type " + string(b.loc.value))
	}
	switch b.loc.table {
	case server.CoilLocationType:
		return server.Location{Variant: server.CoilLocation{BaseLocation: base}}
	case server.DiscreteInputLocationType:
		return server.Location{
			Variant: server.DiscreteInputLocation{BaseLocation: base},
		}
	case server.HoldingRegisterLocationType:
		return server.Location{Variant: server.HoldingRegisterLocation{
			BaseLocation: base,
			Value:        value,
		}}
	case server.InputRegisterLocationType:
		return server.Location{Variant: server.InputRegisterLocation{
			BaseLocation: base,
			Value:        value,
		}}
	default:
		panic("unknown Modbus location type " + string(b.loc.table))
	}
}

func (b binding) write(o taskOverride) server.Write {
	base := server.BaseLocation{Address: b.loc.address}
	out := server.Write{Key: b.channel.String(), Channel: b.channel}
	if b.loc.table == server.CoilLocationType {
		out.Location.Variant = server.CoilWriteLocation{BaseLocation: base}
		return out
	}
	var value server.WriteValue
	if b.loc.value == server.BitValueType {
		value.Variant = server.BitWriteValue{
			Bit: b.loc.bit,
		}
	} else {
		value.Variant = server.WholeWriteValue{Number: b.number(o)}
	}
	out.Location.Variant = server.HoldingRegisterWriteLocation{
		BaseLocation: base,
		Value:        value,
	}
	return out
}
