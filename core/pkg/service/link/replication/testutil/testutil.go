// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil stores replication rules for specs.
package testutil

import (
	"context"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Store makes svc take each rule as the newest order of its policy, and sets the rule
// to the stored one. A rule with no policy gets a new one. Store returns an error
// wrapping validate.ErrValidation when svc refuses an order.
func Store(
	ctx context.Context,
	svc *replication.Service,
	tx gorp.Tx,
	rules ...*replication.Rule,
) error {
	for _, r := range rules {
		if err := store(ctx, svc, tx, r); err != nil {
			return err
		}
	}
	return nil
}

func store(
	ctx context.Context,
	svc *replication.Service,
	tx gorp.Tx,
	r *replication.Rule,
) error {
	if r.Policy == uuid.Nil() {
		r.Policy = uuid.New()
	}
	saved := telem.Now()
	answers, err := svc.NewWriter(tx).Take(ctx, replication.Orders{
		Link: r.Link,
		Orders: []replication.Order{{
			Policy: r.Policy,
			Saved:  saved,
			Rule: &replication.OrderRule{
				Everything: r.Everything,
				Targets:    r.Targets,
				Except:     r.Except,
				Samples:    r.Samples,
			},
		}},
		Allow: func(replication.Rule) (bool, error) { return true, nil },
	})
	if err != nil {
		return err
	}
	if refused, ok := answers[0].Result.Variant.(replication.RefusedResult); ok {
		return errors.Wrap(validate.ErrValidation, refused.Reason)
	}
	var stored []replication.Rule
	if err = svc.NewRetrieve().
		Where(replication.MatchLinks(r.Link)).
		Entries(&stored).
		Exec(ctx, tx); err != nil {
		return err
	}
	taken, ok := lo.Find(stored, func(o replication.Rule) bool {
		return o.Policy == r.Policy
	})
	if !ok {
		return errors.Newf("the order gave no rule: %v", answers[0].Result.Variant)
	}
	*r = taken
	// The next order of the policy needs a later time, also on a coarse clock.
	for telem.Now() <= saved {
	}
	return nil
}
