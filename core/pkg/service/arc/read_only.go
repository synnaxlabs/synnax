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
	"context"
	"regexp"

	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// timeOf matches an expression that calls time.of.
var timeOf = regexp.MustCompile(`\btime\s*\.\s*of\s*\(`)

// readOnlyTimes resolves channels as its Resolver does, and marks as read-only each one
// whose calculation calls time.of, since that channel keeps the time of another one. An
// Arc of v0.62 can write the channel of any other calculation, so those stay writable.
type readOnlyTimes struct {
	symbol.Resolver
	calculations *calculation.Service
	snap         gorp.Snapshot
}

// Resolve implements symbol.Resolver.
func (r readOnlyTimes) Resolve(
	ctx context.Context,
	name string,
) (*symbol.Symbol, error) {
	sym, err := r.Resolver.Resolve(ctx, name)
	if err != nil {
		return nil, err
	}
	return r.mark(ctx, sym)
}

// ResolveKey implements symbol.Resolver.
func (r readOnlyTimes) ResolveKey(
	ctx context.Context,
	key uint32,
) (*symbol.Symbol, error) {
	sym, err := r.Resolver.ResolveKey(ctx, key)
	if err != nil {
		return nil, err
	}
	return r.mark(ctx, sym)
}

func (r readOnlyTimes) mark(
	ctx context.Context,
	sym *symbol.Symbol,
) (*symbol.Symbol, error) {
	if !types.Equal(sym.Type, types.Chan(types.TimeStamp())) {
		return sym, nil
	}
	var c calculation.Calculation
	if err := r.calculations.NewRetrieve().
		Where(calculation.MatchOutputs(channel.Key(sym.ID))).
		Entry(&c).
		Exec(ctx, r.snap); err != nil {
		return sym, errors.Skip(err, query.ErrNotFound)
	}
	if !timeOf.MatchString(c.Expression) {
		return sym, nil
	}
	marked := *sym
	marked.Type = types.ReadChan(types.TimeStamp())
	return &marked, nil
}
