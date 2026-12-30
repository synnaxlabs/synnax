// Copyright 2026 Synnax Labs, Inc.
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
	"fmt"
	"maps"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/search"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig struct {
	// Providers searches and retrieves the records of each type.
	//
	// [REQUIRED]
	Providers map[Type]Provider
	// Denied decides the retrieve of the records of each type whose read needs other
	// resources than the record itself. Each type needs a Provider.
	//
	// [OPTIONAL] - A type with no entry needs only the record.
	Denied map[Type]Denial
}

// Denial returns a DeniedError for the first of ids that a subject cannot read: allowed
// refuses the record itself, or another resource that the read of the record needs. It
// returns nil when allowed admits each of ids. Each ID has the type of the entry.
// Denial reads through snap.
type Denial func(
	ctx context.Context,
	snap gorp.Snapshot,
	ids []ID,
	allowed func(ID) bool,
) error

// DeniedError is the error of Service.Retrieve for a record that a subject cannot read.
type DeniedError struct {
	// ID is the record that the subject named.
	ID ID
	// Refused is the resource that the subject cannot retrieve: ID, or another resource
	// that the read of ID needs.
	Refused ID
}

// Error implements error.
func (e DeniedError) Error() string {
	return fmt.Sprintf("cannot read %s: cannot retrieve %s", e.ID, e.Refused)
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Providers = override.Nil(c.Providers, other.Providers)
	c.Denied = override.Nil(c.Denied, other.Denied)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("providers", c.Providers)
	for t, p := range c.Providers {
		v.NotNil(fmt.Sprintf("providers.%s", t), p)
	}
	for t, d := range c.Denied {
		field := fmt.Sprintf("denied.%s", t)
		v.NotNil(field, d)
		_, ok := c.Providers[t]
		v.Ternaryf(field, !ok, "no provider for type %q", t)
	}
	return v.Error()
}

// Service searches and retrieves records of every type that it has a Provider for.
type Service struct {
	cfg ServiceConfig
	// types holds the type of each Provider in sorted order, so Search ranks equal
	// matches the same way on every call.
	types []Type
}

// NewService opens a Service with the given configuration.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg, types: slices.Sorted(maps.Keys(cfg.Providers))}, nil
}

const (
	// defaultSearchLimit is the number of resources that Search returns when a
	// SearchQuery sets no Limit.
	defaultSearchLimit = 100
	maxSearchLimit     = 1000
)

// SearchQuery selects the resources that Service.Search returns.
type SearchQuery struct {
	// Term is the text that a resource must match. An empty term matches every
	// resource.
	Term string
	// Types limits the search to resources of these types. Empty searches every type.
	Types []Type
	// Limit is the maximum number of resources to return, at most 1000. Zero returns
	// at most 100.
	Limit int
	// Except, when non-nil, leaves out the resources whose IDs it returns true for.
	// Search still fills each page with the resources that remain.
	Except func(ID) bool
}

// Search returns the resources that match q, closest match first. For an empty term,
// it lists the resources in order of type, then in the order of each Provider. Search
// reads through snap. A limit out of bounds, or a type with no Provider, is a
// validation error.
func (s *Service) Search(
	ctx context.Context,
	snap gorp.Snapshot,
	q SearchQuery,
) ([]Resource, error) {
	res, err := s.SearchRanked(ctx, snap, q)
	return res.Resources, err
}

// Ranked is the answer to a search, with what a caller needs to merge it with the
// answer
// of another Core to the same query.
type Ranked struct {
	// Resources holds the matches, closest match first.
	Resources []Resource
	// Ranks holds the rank of each of Resources. A lower rank is a closer match. It is
	// empty for an empty term, which has no ranks.
	Ranks []uint32
	// Complete is true when some name matches every word of the term. Every one of
	// Resources then matches every word.
	Complete bool
}

// SearchRanked returns what Search returns, with the rank of each match.
func (s *Service) SearchRanked(
	ctx context.Context,
	snap gorp.Snapshot,
	q SearchQuery,
) (Ranked, error) {
	v := validate.New()
	v.GreaterThanEq("limit", q.Limit, 0)
	v.LessThanEq("limit", q.Limit, maxSearchLimit)
	for _, t := range q.Types {
		s.validateType(v, "types", t)
	}
	if err := v.Error(); err != nil {
		return Ranked{}, err
	}
	limit := q.Limit
	if limit == 0 {
		limit = defaultSearchLimit
	}
	if q.Term == "" {
		resources, err := s.list(ctx, snap, q, limit)
		return Ranked{Resources: resources}, err
	}
	results := make([]search.Result[ID], 0, len(s.types))
	for _, t := range s.types {
		if len(q.Types) > 0 && !slices.Contains(q.Types, t) {
			continue
		}
		res, err := s.cfg.Providers[t].Search(ctx, snap, search.Query[ID]{
			Term:   q.Term,
			Except: q.Except,
			Limit:  limit,
		})
		if err != nil {
			return Ranked{}, err
		}
		results = append(results, res)
	}
	merged := search.Merge(limit, results...)
	resources, err := s.retrieve(ctx, snap, merged.Keys)
	if err != nil {
		return Ranked{}, err
	}
	rankOf := make(map[ID]uint32, len(merged.Keys))
	for i, rank := range merged.Ranks() {
		rankOf[merged.Keys[i]] = rank
	}
	ranks := make([]uint32, len(resources))
	for i, r := range resources {
		ranks[i] = rankOf[r.ID]
	}
	return Ranked{Resources: resources, Ranks: ranks, Complete: merged.Complete()}, nil
}

func (s *Service) list(
	ctx context.Context,
	snap gorp.Snapshot,
	q SearchQuery,
	limit int,
) ([]Resource, error) {
	resources := make([]Resource, 0, limit)
	for _, t := range s.types {
		if len(resources) >= limit {
			break
		}
		if len(q.Types) > 0 && !slices.Contains(q.Types, t) {
			continue
		}
		res, err := s.cfg.Providers[t].List(
			ctx,
			snap,
			limit-len(resources),
			q.Except,
		)
		if err != nil {
			return nil, err
		}
		resources = append(resources, res...)
	}
	return resources, nil
}

// Provides reports whether the Service can search and retrieve records of type t.
func (s *Service) Provides(t Type) bool {
	_, ok := s.cfg.Providers[t]
	return ok
}

// Retrieve returns the resources that ids name, in the order of ids. It leaves out each
// ID that names no resource, and returns each resource once. When allowed refuses a
// record of ids, or another resource that the read of the record needs
// (ServiceConfig.Denied), Retrieve returns a DeniedError and no resource. Retrieve
// reads through snap. An ID of a type with no Provider is a validation error.
func (s *Service) Retrieve(
	ctx context.Context,
	snap gorp.Snapshot,
	allowed func(ID) bool,
	ids ...ID,
) ([]Resource, error) {
	v := validate.New()
	for _, id := range ids {
		s.validateType(v, "ids", id.Type)
	}
	if err := v.Error(); err != nil {
		return nil, err
	}
	if err := s.Refuse(ctx, snap, allowed, ids); err != nil {
		return nil, err
	}
	return s.retrieve(ctx, snap, ids)
}

// Names returns the name of each of ids as snap sees it, in the order of ids, with an
// empty name for an ID that names no resource. It reads each record with no subject, so
// its names must not reach one. An ID of a type with no Provider is a validation error.
func (s *Service) Names(
	ctx context.Context,
	snap gorp.Snapshot,
	ids []ID,
) ([]string, error) {
	found, err := s.Retrieve(ctx, snap, func(ID) bool { return true }, ids...)
	if err != nil {
		return nil, err
	}
	byID := make(map[ID]string, len(found))
	for _, r := range found {
		byID[r.ID] = r.Name
	}
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = byID[id]
	}
	return names, nil
}

// Refuse returns the DeniedError of the first record of ids that a subject cannot read:
// allowed refuses the record, or another resource that the read of the record needs
// (ServiceConfig.Denied). It returns nil when the subject can read each of ids. It
// checks the types with no Denial in the order of ids, then the others in the order of
// their types. Refuse reads through snap.
func (s *Service) Refuse(
	ctx context.Context,
	snap gorp.Snapshot,
	allowed func(ID) bool,
	ids []ID,
) error {
	byType := make(map[Type][]ID)
	for _, id := range ids {
		if _, ok := s.cfg.Denied[id.Type]; ok {
			byType[id.Type] = append(byType[id.Type], id)
		} else if !allowed(id) {
			return DeniedError{ID: id, Refused: id}
		}
	}
	for _, t := range s.types {
		typeIDs, ok := byType[t]
		if !ok {
			continue
		}
		if err := s.cfg.Denied[t](ctx, snap, typeIDs, allowed); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) validateType(v *validate.Validator, field string, t Type) {
	_, ok := s.cfg.Providers[t]
	v.Ternaryf(field, !ok, "unknown resource type %q", t)
}

// retrieve panics when an ID has a type with no Provider, because its callers pass only
// IDs whose types they have validated or that a Provider returned.
func (s *Service) retrieve(
	ctx context.Context,
	snap gorp.Snapshot,
	ids []ID,
) ([]Resource, error) {
	byType := make(map[Type][]ID)
	seen := make(set.Set[ID], len(ids))
	for _, id := range ids {
		if seen.Contains(id) {
			continue
		}
		seen.Add(id)
		byType[id.Type] = append(byType[id.Type], id)
	}
	found := make(map[ID]Resource, len(seen))
	for t, typeIDs := range byType {
		p, ok := s.cfg.Providers[t]
		if !ok {
			panic(fmt.Sprintf("[resource] - no provider for type %s", t))
		}
		res, err := p.Retrieve(ctx, snap, typeIDs)
		if err != nil {
			return nil, err
		}
		for _, r := range res {
			found[r.ID] = r
		}
	}
	resources := make([]Resource, 0, len(found))
	for _, id := range ids {
		if r, ok := found[id]; ok {
			resources = append(resources, r)
			delete(found, id)
		}
	}
	return resources, nil
}
