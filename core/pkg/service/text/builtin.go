// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text

import (
	"context"
	"slices"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/set"
)

// The keys of the built-in text styles. A shipped key never changes.
var (
	titleKey   = uuid.MustParse("01c4fa74-d93c-4ef1-906d-5163f7982195")
	headingKey = uuid.MustParse("d0db7361-03b0-458d-9949-a09db6eee12a")
	labelKey   = uuid.MustParse("53b88f4a-efdf-4134-8473-fe70bbf77182")
	readoutKey = uuid.MustParse("6872c917-96da-4ec1-9353-f997de10c101")
	noteKey    = uuid.MustParse("6e63e43e-025b-432c-97ff-b6c4ec14578a")
)

func isBuiltin(key Key) bool {
	return slices.ContainsFunc(Builtins(), func(s Style) bool { return s.Key == key })
}

// Builtins returns the text styles that the Core ships, with their shipped values. A
// stored built-in can differ from its shipped values, because users can edit it. The
// handles are empty: a Core gives each built-in a free one when it stores it.
func Builtins() []Style {
	return []Style{
		{Key: titleKey, Name: "Title", Size: 27, Weight: 600},
		{Key: headingKey, Name: "Heading", Size: 16, Weight: 600},
		{Key: labelKey, Name: "Label", Size: 14, Weight: 400},
		{Key: readoutKey, Name: "Readout", Size: 16, Weight: 500},
		{Key: noteKey, Name: "Note", Size: 12, Weight: 400},
	}
}

// builtinsByName returns the key of each built-in text style by its shipped name.
func builtinsByName() map[string]string {
	return lo.SliceToMap(Builtins(), func(s Style) (string, string) {
		return s.Name, s.Key.String()
	})
}

// BuiltinIDs returns the resource ID of each built-in text style.
func BuiltinIDs() []resource.ID {
	return lo.Map(Builtins(), func(s Style, _ int) resource.ID {
		return ResourceID(s.Key)
	})
}

// createBuiltins creates each built-in text style that is missing, with its shipped
// values, and never changes one that exists.
func (s *Service) createBuiltins(ctx context.Context, db *gorp.DB) error {
	return db.WithTx(ctx, func(tx gorp.Tx) error {
		builtins := Builtins()
		var existing []Style
		if err := s.NewRetrieve().
			Where(MatchKeys(lo.Map(builtins, func(s Style, _ int) Key {
				return s.Key
			})...)).
			SkipMissingKeys().
			Entries(&existing).
			Exec(ctx, tx); err != nil {
			return err
		}
		stored := set.New(
			lo.Map(existing, func(s Style, _ int) Key { return s.Key })...,
		)
		missing := lo.Reject(builtins, func(s Style, _ int) bool {
			return stored.Contains(s.Key)
		})
		return s.NewWriter(tx).WithRenameIfTaken(true).CreateMany(ctx, missing)
	})
}
