// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package policy

import (
	"context"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// sourceOf returns what p copies from the linked Core with the cluster key core, or
// false when it copies nothing from it.
func sourceOf(p Policy, core uuid.UUID) (Source, bool) {
	s, ok := lo.Find(p.Cores, func(s Source) bool { return s.Core == core })
	if !ok && p.Every {
		return Source{Core: core, Everything: true}, true
	}
	return s, ok
}

// holds returns what at most one policy can copy from the Core of s. The zero ID stands
// for everything.
func holds(s Source) []resource.ID {
	if s.Everything {
		return append([]resource.ID{{}}, s.Targets...)
	}
	return s.Targets
}

// Orders returns what the policies, as seen by snap, ask of the Core with the cluster
// key core. It holds an order for each policy, also for one that copies nothing from
// that Core, and for each deleted one.
func (s *Service) Orders(
	ctx context.Context,
	snap gorp.Snapshot,
	core uuid.UUID,
) ([]replication.Order, error) {
	var (
		policies []Policy
		gone     []Gone
	)
	if err := s.NewRetrieve().Entries(&policies).Exec(ctx, snap); err != nil {
		return nil, err
	}
	if err := gorp.BindValues(s.gone.NewRetrieve(), &gone).Exec(ctx, snap); err != nil {
		return nil, err
	}
	orders := make([]replication.Order, 0, len(policies)+len(gone))
	for _, p := range policies {
		o := replication.Order{Policy: p.Key, Saved: p.Saved}
		if from, ok := sourceOf(p, core); ok {
			o.Rule = &replication.OrderRule{
				Everything: from.Everything,
				Targets:    from.Targets,
				Except:     from.Except,
				Samples:    p.Samples,
			}
		}
		orders = append(orders, o)
	}
	for _, g := range gone {
		orders = append(orders, replication.Order{Policy: g.Key, Saved: g.Saved})
	}
	return orders, nil
}
