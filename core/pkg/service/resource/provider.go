// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resource

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/search"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Provider searches the records of one type and retrieves them by ID.
type Provider interface {
	// Search returns the IDs of the records whose text matches q, closest match first.
	// Search reads through snap.
	Search(
		ctx context.Context,
		snap gorp.Snapshot,
		q search.Query[ID],
	) (search.Result[ID], error)
	// Retrieve returns the records that ids name. It leaves out each ID that names no
	// record. Every ID has the type of the Provider.
	Retrieve(ctx context.Context, snap gorp.Snapshot, ids []ID) ([]Resource, error)
	// List returns at most limit records, in the same order on every call. It leaves
	// out the records whose IDs except returns true for, and still returns limit
	// records when that many remain. A nil except leaves out nothing.
	List(
		ctx context.Context,
		snap gorp.Snapshot,
		limit int,
		except func(ID) bool,
	) ([]Resource, error)
	// Placed returns every record that has a place in the tree of the configuration,
	// with its places. That is each record that List can return, a calculation, which
	// sits where its output does, and a retention rule, which sits in its target.
	Placed(ctx context.Context, snap gorp.Snapshot) ([]Placed, error)
}

// Placed is a record with its places. Its Name is the one that files and text find it
// by, which is the handle for a channel.
type Placed struct {
	Resource
	// Places are the records that say where the record sits, such as its group and its
	// project.
	Places []ID
	// Internal reports that the Core or the Driver keeps the record, such as a built-in
	// role, so it is no part of the configuration that people keep in files.
	Internal bool
}

// TableProviderConfig is the configuration for a TableProvider.
type TableProviderConfig[K gorp.Key, E gorp.Entry[K]] struct {
	// Table stores the records.
	Table *gorp.Table[K, E]
	// Search ranks the records for a search term.
	Search *gorp.SearchIndex[K, E]
	// ID returns the resource ID of the record with a key.
	ID func(K) ID
	// Key parses the key of the record that a resource ID names.
	Key func(ID) (K, error)
	// Name returns the name of a record.
	Name func(E) string
	// PlacedName returns the Placed.Name of a record. Nil means Name.
	PlacedName func(E) string
	// Hidden returns whether Search and List leave a record out. Search checks only the
	// records of the keys it returns, so Hidden holds only for an index with no
	// secondary text. Nil hides nothing.
	Hidden func(E) bool
	// Internal returns the Placed.Internal of a record. Nil means that no record is
	// internal.
	Internal func(E) bool
	// HiddenKey returns whether Search and List leave out the record with a key. Search
	// leaves the key out before it ranks, so the key never shapes a result. Nil hides
	// nothing.
	HiddenKey func(K) bool
}

// TableProvider is a Provider for the records of one Gorp table.
type TableProvider[K gorp.Key, E gorp.Entry[K]] struct {
	cfg TableProviderConfig[K, E]
}

// NewTableProvider returns a TableProvider with the given configuration.
func NewTableProvider[K gorp.Key, E gorp.Entry[K]](
	cfg TableProviderConfig[K, E],
) *TableProvider[K, E] {
	return &TableProvider[K, E]{cfg: cfg}
}

// Search implements Provider. It still returns q.Limit matches when that many records
// are not hidden.
func (p *TableProvider[K, E]) Search(
	ctx context.Context,
	snap gorp.Snapshot,
	q search.Query[ID],
) (search.Result[ID], error) {
	hidden := make(set.Set[K])
	for {
		res, err := p.cfg.Search.Search(ctx, snap, search.Query[K]{
			Term: q.Term,
			Except: func(key K) bool {
				return hidden.Contains(key) || p.hiddenKey(key) ||
					(q.Except != nil && q.Except(p.cfg.ID(key)))
			},
			Limit: q.Limit,
		})
		if err != nil {
			return search.Result[ID]{}, err
		}
		if p.cfg.Hidden == nil {
			return search.MapKeys(res, p.cfg.ID), nil
		}
		// The index can still hold a key whose record a commit just deleted.
		var entries []E
		if err := p.cfg.Table.NewRetrieve().
			Where(gorp.MatchKeys[K, E](res.Keys...)).
			SkipMissingKeys().
			Entries(&entries).
			Exec(ctx, snap); err != nil {
			return search.Result[ID]{}, err
		}
		n := len(hidden)
		for _, e := range entries {
			if p.cfg.Hidden(e) {
				hidden.Add(e.GorpKey())
			}
		}
		if len(hidden) == n {
			return search.MapKeys(res, p.cfg.ID), nil
		}
	}
}

// Retrieve implements Provider. It returns the error of the configured Key for an ID
// with a malformed key, and a validation error for a key that ID does not give back
// unchanged.
func (p *TableProvider[K, E]) Retrieve(
	ctx context.Context,
	snap gorp.Snapshot,
	ids []ID,
) ([]Resource, error) {
	keys, err := lo.MapErr(ids, func(id ID, _ int) (K, error) {
		var zero K
		k, err := p.cfg.Key(id)
		if err != nil {
			return zero, err
		}
		if p.cfg.ID(k) != id {
			return zero, errors.Wrapf(
				validate.ErrValidation,
				"invalid %s key %q",
				id.Type,
				id.Key,
			)
		}
		return k, nil
	})
	if err != nil {
		return nil, err
	}
	var entries []E
	if err = p.cfg.Table.NewRetrieve().
		Where(gorp.MatchKeys[K, E](keys...)).
		Entries(&entries).
		Exec(ctx, snap); errors.Skip(err, query.ErrNotFound) != nil {
		return nil, err
	}
	return p.resources(entries), nil
}

// List implements Provider. It lists the records in the order of their keys.
func (p *TableProvider[K, E]) List(
	ctx context.Context,
	snap gorp.Snapshot,
	limit int,
	except func(ID) bool,
) ([]Resource, error) {
	q := p.cfg.Table.NewRetrieve().Limit(limit)
	if except != nil || p.cfg.Hidden != nil || p.cfg.HiddenKey != nil {
		q = q.Where(gorp.Match(func(_ gorp.Context, e E) (bool, error) {
			return !p.hidden(e) &&
				(except == nil || !except(p.cfg.ID(e.GorpKey()))), nil
		}))
	}
	var entries []E
	if err := q.Entries(&entries).Exec(ctx, snap); err != nil {
		return nil, err
	}
	return p.resources(entries), nil
}

// Placed implements Provider. It returns the records in the order of their keys.
func (p *TableProvider[K, E]) Placed(
	ctx context.Context,
	snap gorp.Snapshot,
) ([]Placed, error) {
	var entries []E
	if err := p.cfg.Table.NewRetrieve().Entries(&entries).Exec(ctx, snap); err != nil {
		return nil, err
	}
	name := p.cfg.PlacedName
	if name == nil {
		name = p.cfg.Name
	}
	placed := make([]Placed, 0, len(entries))
	for _, e := range entries {
		if p.hidden(e) {
			continue
		}
		r := Placed{
			ID:       p.cfg.ID(e.GorpKey()),
			Name:     name(e),
			Internal: p.cfg.Internal != nil && p.cfg.Internal(e),
		}
		for _, l := range p.cfg.Table.LinksIn(e) {
			if l.Kind == gorp.Place {
				r.Places = append(r.Places, targetID(l.Target))
			}
		}
		placed = append(placed, r)
	}
	return placed, nil
}

// hidden returns whether List leaves e out.
func (p *TableProvider[K, E]) hidden(e E) bool {
	return p.hiddenKey(e.GorpKey()) || (p.cfg.Hidden != nil && p.cfg.Hidden(e))
}

func (p *TableProvider[K, E]) hiddenKey(key K) bool {
	return p.cfg.HiddenKey != nil && p.cfg.HiddenKey(key)
}

func (p *TableProvider[K, E]) resources(entries []E) []Resource {
	return lo.Map(entries, func(e E, _ int) Resource {
		return Resource{ID: p.cfg.ID(e.GorpKey()), Name: p.cfg.Name(e)}
	})
}
