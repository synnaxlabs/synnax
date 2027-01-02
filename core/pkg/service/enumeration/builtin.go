// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package enumeration

import (
	"context"
	"slices"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/set"
)

// The keys of the built-in enumerations. A shipped key never changes, and neither does
// the name that an enumeration ships with: files name the enumeration by it.
var (
	ValveKey             = uuid.MustParse("0fdb5bf9-8929-4839-84f4-5bc0cda63344")
	NormallyOpenValveKey = uuid.MustParse("18dd0627-e014-4c38-9fc8-cd077bdf3888")
	PumpKey              = uuid.MustParse("21709d6c-c7a8-41ca-89d0-6e946236491e")
	SwitchKey            = uuid.MustParse("d396f0f9-46ba-45a3-b9b5-36fc8b610625")
	LineContentsKey      = uuid.MustParse("9378b5d6-2281-49e9-ba44-98eff63d2cec")
	LightKey             = uuid.MustParse("ed3c515d-10eb-468a-95bf-15b6204bb5f2")
)

func isBuiltin(key Key) bool { return slices.Contains(builtinKeys(), key) }

func builtinKeys() []Key {
	return lo.Map(Builtins(), func(e Enumeration, _ int) Key { return e.Key })
}

// shippedEntry is an entry of a built-in enumeration, with no color.
type shippedEntry struct{ key, name string }

// twoState returns a built-in enumeration whose entries hold the values 0 and 1.
func twoState(key Key, name string, zero, one shippedEntry) Enumeration {
	return Enumeration{
		Key:  key,
		Name: name,
		Entries: []Entry{
			{Key: zero.key, Value: 0, Name: zero.name},
			{Key: one.key, Value: 1, Name: one.name},
		},
	}
}

// Builtins returns the enumerations that the Core ships, with their shipped values. A
// stored built-in can differ from its shipped values, because users can edit it. The
// handles are empty: a Core gives each built-in a free one when it stores it.
func Builtins() []Enumeration {
	var (
		closed  = shippedEntry{"closed", "Closed"}
		open    = shippedEntry{"open", "Open"}
		off     = shippedEntry{"off", "Off"}
		on      = shippedEntry{"on", "On"}
		stopped = shippedEntry{"stopped", "Stopped"}
		running = shippedEntry{"running", "Running"}
	)
	return []Enumeration{
		twoState(ValveKey, "Valve", closed, open),
		twoState(NormallyOpenValveKey, "Normally open valve", open, closed),
		twoState(PumpKey, "Pump", stopped, running),
		twoState(SwitchKey, "Switch", off, on),
		twoState(LightKey, "Light", off, on),
		{
			Key:  LineContentsKey,
			Name: "Line contents",
			Entries: []Entry{
				{Key: "empty", Value: 0, Name: "Empty"},
				{Key: "gas", Value: 1, Name: "Gas"},
				{Key: "liquid", Value: 2, Name: "Liquid"},
				{Key: "two_phase", Value: 3, Name: "Two phase"},
			},
		},
	}
}

// builtinsByName returns the key of each built-in enumeration by its shipped name.
func builtinsByName() map[string]string {
	return lo.SliceToMap(Builtins(), func(e Enumeration) (string, string) {
		return e.Name, e.Key.String()
	})
}

// createBuiltins creates each built-in enumeration that is missing, with its shipped
// values, and never changes one that exists.
func (s *Service) createBuiltins(ctx context.Context, db *gorp.DB) error {
	return db.WithTx(ctx, func(tx gorp.Tx) error {
		var existing []Enumeration
		if err := s.NewRetrieve().
			Where(MatchKeys(builtinKeys()...)).
			SkipMissingKeys().
			Entries(&existing).
			Exec(ctx, tx); err != nil {
			return err
		}
		stored := set.New(
			lo.Map(existing, func(e Enumeration, _ int) Key { return e.Key })...,
		)
		missing := lo.Reject(Builtins(), func(e Enumeration, _ int) bool {
			return stored.Contains(e.Key)
		})
		return s.NewWriter(tx).WithRenameIfTaken(true).CreateMany(ctx, missing)
	})
}
