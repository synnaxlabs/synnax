// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retention

import (
	"context"
	"maps"
	"reflect"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
)

// CoverageTable is the table that holds what each rule covered in the last day. An
// entry
// has the key of its rule.
const CoverageTable = "retention_coverage"

// Grace is how long a person has to correct a mistake before a rule deletes for it: a
// new or shorter rule, and data that loses its range, its label, or its folder.
const Grace = 24 * telem.Hour

// startFrom returns when a rule that a person saves now starts to delete.
func startFrom(clock xtime.Clock) telem.TimeStamp {
	return telem.NewTimeStamp(clock.Now()).Add(Grace)
}

// openCoverages opens the table that holds what each rule covered in the last day. An
// entry goes with its rule.
func openCoverages(
	ctx context.Context,
	db *gorp.DB,
	ins alamos.Instrumentation,
) (*gorp.Table[Key, *Coverage], error) {
	return gorp.OpenTable(ctx, gorp.TableConfig[Key, *Coverage]{
		DB:              db,
		Name:            CoverageTable,
		Instrumentation: ins,
		References: []gorp.Reference[Key, *Coverage]{
			gorp.NewKeyReference(gorp.KeyReferenceConfig[Key, *Coverage, Key]{
				Name:     "rule",
				Table:    tableName,
				OnDelete: gorp.Cascade,
				Kind:     gorp.Place,
				Targets:  func(c *Coverage) []Key { return []Key{c.Rule} },
			}),
		},
	})
}

// Coverage returns what the rule with the given key covered in the last day, as seen by
// snap. A rule that has lost it starts to delete 24 hours from now, so a lost record
// never causes a delete.
func (s *Service) Coverage(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
) (Coverage, error) {
	c, err := s.storedCoverage(ctx, snap, key)
	if errors.Is(err, query.ErrNotFound) {
		return Coverage{Rule: key, Starts: startFrom(s.clock)}, nil
	}
	return c, err
}

func (s *Service) storedCoverage(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
) (c Coverage, err error) {
	err = gorp.BindValue(
		s.coverages.NewRetrieve().Where(gorp.MatchKeys[Key, *Coverage](key)),
		&c,
	).Exec(ctx, snap)
	return c, err
}

// SetCoverage stores what a pass found for a rule and returns what is stored. Only a
// save of the rule moves its start, so the stored start wins over that of c. A record
// that did not change is not written again. SetCoverage returns an error when the rule
// does not exist.
func (w Writer) SetCoverage(ctx context.Context, c Coverage) (Coverage, error) {
	stored, err := w.svc.storedCoverage(ctx, w.tx, c.Rule)
	switch {
	case err == nil:
		c.Starts = stored.Starts
		if equalCoverages(stored, c) {
			return c, nil
		}
	case !errors.Is(err, query.ErrNotFound):
		return Coverage{}, err
	}
	if err = w.setCoverage(ctx, c); err != nil {
		return Coverage{}, err
	}
	return c, nil
}

func (w Writer) setCoverage(ctx context.Context, c Coverage) error {
	return w.svc.coverages.NewCreate().Entry(&c).Exec(ctx, w.tx)
}

func equalCoverages(a, b Coverage) bool {
	return a.Starts == b.Starts &&
		lo.FromPtr(a.Held) == lo.FromPtr(b.Held) &&
		maps.Equal(a.Channels, b.Channels) &&
		slices.EqualFunc(a.Kept, b.Kept, func(a, b Kept) bool {
			return reflect.DeepEqual(a, b)
		})
}

// restart sets the rule with the given key to start 24 hours from now.
func (w Writer) restart(ctx context.Context, key Key) error {
	c, err := w.svc.Coverage(ctx, w.tx, key)
	if err != nil {
		return err
	}
	c.Starts = startFrom(w.svc.clock)
	return w.setCoverage(ctx, c)
}
