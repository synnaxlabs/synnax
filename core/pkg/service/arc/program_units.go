// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc

import (
	"cmp"
	"context"
	"slices"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/unit"
	"github.com/synnaxlabs/x/validate"
)

// programText is one text of a program: the automation, or a module that it imports.
type programText struct {
	// module is the import path of the module, or empty for the automation.
	module string
	// units are the units that the record of the text names for its channels.
	units []channel.UnitUse
	// channels are the channels that the text itself uses.
	channels []channel.Key
}

func (t programText) name() string {
	if t.module == "" {
		return "the automation"
	}
	return "the module " + strconv.Quote(t.module)
}

// namedChannels is a symbol.Resolver that records each channel that it finds.
type namedChannels struct {
	symbol.Resolver
	keys set.Set[channel.Key]
}

// Resolve implements symbol.Resolver.
func (n *namedChannels) Resolve(
	ctx context.Context,
	name string,
) (*symbol.Symbol, error) {
	return n.record(n.Resolver.Resolve(ctx, name))
}

// ResolveKey implements symbol.Resolver.
func (n *namedChannels) ResolveKey(
	ctx context.Context,
	key uint32,
) (*symbol.Symbol, error) {
	return n.record(n.Resolver.ResolveKey(ctx, key))
}

func (n *namedChannels) record(
	sym *symbol.Symbol,
	err error,
) (*symbol.Symbol, error) {
	if err == nil && sym != nil && sym.Kind == symbol.KindChannel {
		n.keys.Add(channel.Key(sym.ID))
	}
	return sym, err
}

// named returns the channels of held that are in keys.
func named(keys set.Set[channel.Key], held []types.Channels) []channel.Key {
	reads, writes := channelKeys(held)
	return slices.DeleteFunc(slices.Concat(reads, writes), func(k channel.Key) bool {
		return !keys.Contains(k)
	})
}

// programUnits is the unit that a program takes each of its channels in.
type programUnits struct {
	// all holds each channel of the program once.
	all []channel.UnitUse
	// later holds the entries of all whose unit is not the first one of the channel.
	later []channel.UnitUse
	// conflict is the reason that the program has no one unit for a channel, or nil.
	conflict error
}

// takenUnit is the unit that a text of a program takes a channel in.
type takenUnit struct {
	text string
	by   programText
	key  channel.UnitKey
}

func (u takenUnit) String() string {
	if u.text == "" {
		return "without its unit in " + u.by.name()
	}
	return "in " + u.text + " in " + u.by.name()
}

// readUnits returns the unit that the program of texts takes each channel of keys in,
// as snap holds them. The first of texts is the one of the program itself, and gives
// the unit of a channel that no text uses. One stream feeds the whole program, so two
// texts that take a channel in different units are a conflict.
func (s *Service) readUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []channel.Key,
	texts []programText,
) (programUnits, error) {
	channels, err := s.retrieveChannels(ctx, snap, keys)
	if err != nil {
		return programUnits{}, err
	}
	units := programUnits{all: make([]channel.UnitUse, 0, len(channels))}
	for _, ch := range channels {
		var first *takenUnit
		for _, t := range texts {
			if !slices.Contains(t.channels, ch.Key()) {
				continue
			}
			key, text := channel.UnitOf(ch, t.units)
			taken := takenUnit{text: text, by: t, key: key}
			if first == nil {
				first = &taken
			} else if units.conflict == nil && first.differs(taken) {
				units.conflict = validate.Errorf(
					"channel %q is %s, but %s. A program takes each channel in one unit",
					ch.Handle,
					*first,
					taken,
				)
			}
		}
		if first == nil {
			key, _ := channel.UnitOf(ch, texts[0].units)
			first = &takenUnit{key: key}
		}
		use := channel.UnitUse{Channel: ch.Key(), Unit: first.key}
		units.all = append(units.all, use)
		if !channel.IsFirstUnit(ch, first.key) {
			units.later = append(units.later, use)
		}
	}
	return units, nil
}

// retrieveChannels returns the channels of keys that snap holds, each one once, in the
// order of their keys.
func (s *Service) retrieveChannels(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []channel.Key,
) ([]channel.Channel, error) {
	var channels []channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(lo.Uniq(keys)...)).
		SkipMissingKeys().
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	slices.SortFunc(channels, func(a, b channel.Channel) int {
		return cmp.Compare(a.Key(), b.Key())
	})
	return channels, nil
}

// differs reports whether the numbers of u and other can differ.
func (u takenUnit) differs(other takenUnit) bool {
	return u.key != other.key &&
		(u.text == "" || unit.Normalize(u.text) != unit.Normalize(other.text))
}

// checkedUnits returns what readUnits returns, and records the read in lookups.
func (s *Service) checkedUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	keys []channel.Key,
	texts []programText,
) (programUnits, error) {
	units, err := s.readUnits(ctx, snap, keys, texts)
	if err != nil {
		return programUnits{}, err
	}
	lookups.Record(func(ctx context.Context, snap gorp.Snapshot) (bool, error) {
		again, err := s.readUnits(ctx, snap, keys, texts)
		return units.same(again), err
	})
	return units, nil
}

func (u programUnits) same(other programUnits) bool {
	return slices.Equal(u.all, other.all) && slices.Equal(u.later, other.later) &&
		(u.conflict == nil) == (other.conflict == nil)
}
