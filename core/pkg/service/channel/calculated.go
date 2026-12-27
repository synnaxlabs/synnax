// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
)

// errNoOutputs fails a query with MatchCalculated on a Service with no Outputs source.
var errNoOutputs = errors.New(
	"the channel service has no source of calculation outputs",
)

func newCalculatedFilters(
	outputs func(context.Context, gorp.Snapshot) (Keys, error),
) filterPair {
	in := gorp.MatchKeysFunc[Key, *Channel](func(ctx gorp.Context) ([]Key, error) {
		if outputs == nil {
			return nil, errNoOutputs
		}
		return outputs(ctx, ctx.Snapshot)
	})
	return filterPair{in: in, out: gorp.Not(in)}
}

func matchCalculated(r Retrieve) gorp.Filter[Key, *Channel] {
	return r.filters.calculated.in
}

func matchNotCalculated(r Retrieve) gorp.Filter[Key, *Channel] {
	return r.filters.calculated.out
}

// MatchCalculated returns a filter for the channels that calculations write when
// calculated is true, or for every other channel when it is false. A query with the
// filter fails when the Service has no Outputs source.
func MatchCalculated(calculated bool) Filter {
	if calculated {
		return matchCalculated
	}
	return matchNotCalculated
}
