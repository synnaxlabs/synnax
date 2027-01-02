// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/search"
	"github.com/synnaxlabs/x/validate"
)

// ResourceID returns the resource ID of the calculation with key.
func ResourceID(k Key) resource.ID {
	return resource.ID{Type: resource.TypeCalculation, Key: k.String()}
}

// Resources returns the resource.Provider of calculations. A calculation has the name
// of its output channel. Search and List leave out every calculation, because a user
// finds a calculation through its output channel.
func (s *Service) Resources() resource.Provider { return provider{svc: s} }

type provider struct{ svc *Service }

// Search implements resource.Provider. It matches no calculation.
func (provider) Search(
	context.Context,
	gorp.Snapshot,
	search.Query[resource.ID],
) (search.Result[resource.ID], error) {
	return search.Result[resource.ID]{}, nil
}

// Retrieve implements resource.Provider.
func (p provider) Retrieve(
	ctx context.Context,
	snap gorp.Snapshot,
	ids []resource.ID,
) ([]resource.Resource, error) {
	calcs, err := p.svc.calculationsOf(ctx, snap, ids)
	if err != nil {
		return nil, err
	}
	if len(calcs) == 0 {
		return []resource.Resource{}, nil
	}
	outputs, err := p.outputs(ctx, snap, calcs)
	if err != nil {
		return nil, err
	}
	return lo.Map(calcs, func(c Calculation, _ int) resource.Resource {
		return resource.Resource{
			ID: ResourceID(c.Key), Name: channel.DisplayName(outputs[c.Output]),
		}
	}), nil
}

// outputs returns the output channel of each of calcs by its key.
func (p provider) outputs(
	ctx context.Context,
	snap gorp.Snapshot,
	calcs []Calculation,
) (map[channel.Key]channel.Channel, error) {
	var outputs []channel.Channel
	if err := p.svc.channels.NewRetrieve().
		Where(channel.MatchKeys(lo.Map(calcs, func(c Calculation, _ int) channel.Key {
			return c.Output
		})...)).
		Entries(&outputs).
		Exec(ctx, snap); errors.Skip(err, query.ErrNotFound) != nil {
		return nil, err
	}
	return lo.KeyBy(outputs, channel.Channel.Key), nil
}

// List implements resource.Provider. It lists no calculation.
func (provider) List(
	context.Context,
	gorp.Snapshot,
	int,
	func(resource.ID) bool,
) ([]resource.Resource, error) {
	return []resource.Resource{}, nil
}

// Placed implements resource.Provider. It returns each calculation with the group and
// the project of its output. The Core keeps a calculation when it keeps the output.
func (p provider) Placed(
	ctx context.Context,
	snap gorp.Snapshot,
) ([]resource.Placed, error) {
	var calcs []Calculation
	if err := p.svc.NewRetrieve().Entries(&calcs).Exec(ctx, snap); err != nil {
		return nil, err
	}
	outputs, err := p.outputs(ctx, snap, calcs)
	if err != nil {
		return nil, err
	}
	return lo.Map(calcs, func(c Calculation, _ int) resource.Placed {
		output := outputs[c.Output]
		r := resource.Placed{
			ID:       ResourceID(c.Key),
			Name:     output.Handle,
			Internal: p.svc.channels.IsInternal(output),
		}
		if output.Group != nil {
			r.Places = append(r.Places, group.ResourceID(*output.Group))
		}
		if output.Project != nil {
			r.Places = append(r.Places, project.ResourceID(*output.Project))
		}
		return r
	}), nil
}

// Denial implements resource.Denial for calculations. A subject reads a calculation
// only when it can retrieve the calculation, its output, and each channel that it reads
// (Denied). An ID that names no calculation needs only itself.
func (s *Service) Denial(
	ctx context.Context,
	snap gorp.Snapshot,
	ids []resource.ID,
	allowed func(resource.ID) bool,
) error {
	calcs, err := s.calculationsOf(ctx, snap, ids)
	if err != nil {
		return err
	}
	byID := lo.KeyBy(
		calcs,
		func(c Calculation) resource.ID { return ResourceID(c.Key) },
	)
	for _, id := range ids {
		c, ok := byID[id]
		if !ok {
			if !allowed(id) {
				return resource.DeniedError{ID: id, Refused: id}
			}
			continue
		}
		if refused, denied := s.Denied(c, allowed); denied {
			return resource.DeniedError{ID: id, Refused: refused}
		}
	}
	return nil
}

// calculationsOf returns the calculations that ids name, and leaves out each ID that
// names none. An ID with a key that is not a calculation key is a validation error.
func (s *Service) calculationsOf(
	ctx context.Context,
	snap gorp.Snapshot,
	ids []resource.ID,
) ([]Calculation, error) {
	keys, err := lo.MapErr(ids, func(id resource.ID, _ int) (Key, error) {
		k, err := resource.ParseUUIDKey(id)
		if err != nil {
			return Key{}, err
		}
		if ResourceID(k) != id {
			return Key{}, errors.Wrapf(
				validate.ErrValidation,
				"invalid calculation key %q",
				id.Key,
			)
		}
		return k, nil
	})
	if err != nil {
		return nil, err
	}
	var calcs []Calculation
	if err = gorp.BindValues(s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Calculation](keys...)), &calcs).
		Exec(ctx, snap); errors.Skip(err, query.ErrNotFound) != nil {
		return nil, err
	}
	return calcs, nil
}
